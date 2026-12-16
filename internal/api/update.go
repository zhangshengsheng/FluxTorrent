package api

// 新版本提示：查询本 fork 在 GitHub 上最新的正式 release，与运行中的 Version
// 比较，给 UI 一个"有新版本"的提示。
//
// 设计约束：
//   - 请求路径基本不等待网络：GET /api/version 返回缓存快照，过期时后台刷新；
//     只有"从未检查过"的第一次请求会短暂等待（上限 2s），让首屏就能看到提示。
//   - 检查是惰性的：首次访问该接口才启动，测试与从未打开 UI 的部署不产生外部请求。
//   - 失败是静默的：离线、被墙、GitHub 限流都只让 updateAvailable 保持 false，
//     并在缓存里记下原因，绝不影响下载/做种等任何功能。
//   - FT_UPDATE_CHECK=0/false/off/no 可整体关闭（air-gapped 部署）。
//   - 版本比较失败（例如本地构建是 "dev"）时不提示，避免误报。

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	updateRepo   = "zhangshengsheng/FluxTorrent"
	updateAPIURL = "https://api.github.com/repos/" + updateRepo + "/releases/latest"
	// updateTTL is how long a successful check is reused: GitHub's anonymous
	// API allows 60 requests/hour, and a release does not appear that often.
	updateTTL = 6 * time.Hour
	// updateErrorTTL retries sooner after a failure (a temporary outage), while
	// still never hammering GitHub from a broken deployment.
	updateErrorTTL = 30 * time.Minute
	updateTimeout  = 5 * time.Second
	// updateFirstWait bounds how long the very first query waits for the check,
	// so a first page load shows the notice without stalling on a dead network.
	updateFirstWait = 2 * time.Second
)

// UpdateStatus is the body of GET /api/version.
type UpdateStatus struct {
	Current string `json:"current"`
	Latest  string `json:"latest,omitempty"`
	// UpdateAvailable is true only when Latest parses as a strictly newer
	// version than Current.
	UpdateAvailable bool   `json:"updateAvailable"`
	URL             string `json:"url,omitempty"`
	PublishedAt     string `json:"publishedAt,omitempty"`
	// CheckedAt is when the check last ran (attempt or success), unix seconds.
	// 0 means it has never run.
	CheckedAt int64 `json:"checkedAt,omitempty"`
	// Disabled reports that FT_UPDATE_CHECK turned the check off.
	Disabled bool `json:"disabled,omitempty"`
	// Error is the last failure, kept for diagnostics only.
	Error string `json:"error,omitempty"`
}

type updateChecker struct {
	client *http.Client

	mu       sync.Mutex
	status   UpdateStatus
	expires  time.Time
	inflight bool
}

func newUpdateChecker() *updateChecker {
	return &updateChecker{
		client: &http.Client{Timeout: updateTimeout},
		status: UpdateStatus{Current: Version},
	}
}

// updateCheckDisabled reports FT_UPDATE_CHECK=0/false/off/no.
func updateCheckDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FT_UPDATE_CHECK"))) {
	case "0", "false", "off", "no":
		return true
	}
	return false
}

// snapshot returns the cached status, kicking off a background refresh when it
// has expired. On the very first query it waits briefly for that refresh, so
// the UI shows the notice immediately instead of one poll later; every later
// query returns straight from cache and never touches the network.
func (c *updateChecker) snapshot() UpdateStatus {
	if updateCheckDisabled() {
		return UpdateStatus{Current: Version, Disabled: true}
	}

	c.mu.Lock()
	st := c.status
	stale := time.Now().After(c.expires)
	first := c.status.CheckedAt == 0 && !c.inflight
	c.mu.Unlock()

	if !stale {
		return st
	}
	if first {
		done := make(chan struct{})
		go func() {
			c.refresh()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(updateFirstWait):
			// Offline or slow: answer with what we have and let a later poll
			// pick up the result. Nothing here is worth stalling a request on.
		}
		c.mu.Lock()
		st = c.status
		c.mu.Unlock()
		return st
	}
	go c.refresh()
	return st
}

// refresh fetches the latest release and updates the cache. Concurrent callers
// collapse into one request.
func (c *updateChecker) refresh() {
	c.mu.Lock()
	if c.inflight {
		c.mu.Unlock()
		return
	}
	c.inflight = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.inflight = false
		c.mu.Unlock()
	}()

	st, ttl := c.fetch()
	// CheckedAt records the attempt, not just the success: an unreachable
	// network must not make every later request wait for the first-check window.
	st.CheckedAt = time.Now().Unix()
	c.mu.Lock()
	c.status = st
	c.expires = time.Now().Add(ttl)
	c.mu.Unlock()
}

// fetch performs one check, returning the status to cache and how long it stays
// valid.
func (c *updateChecker) fetch() (UpdateStatus, time.Duration) {
	st := UpdateStatus{Current: Version}
	req, err := http.NewRequest(http.MethodGet, updateAPIURL, nil)
	if err != nil {
		st.Error = err.Error()
		return st, updateErrorTTL
	}
	// GitHub rejects requests without a User-Agent.
	req.Header.Set("User-Agent", "FluxTorrent/"+Version)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.client.Do(req)
	if err != nil {
		st.Error = err.Error()
		return st, updateErrorTTL
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// 404 means this fork has no published release yet: not an error worth
		// retrying sooner, and certainly not an update.
		st.Error = "github: HTTP " + strconv.Itoa(resp.StatusCode)
		return st, updateErrorTTL
	}

	var rel struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		st.Error = err.Error()
		return st, updateErrorTTL
	}

	st.Latest = strings.TrimSpace(rel.TagName)
	st.URL = rel.HTMLURL
	st.PublishedAt = rel.PublishedAt
	st.UpdateAvailable = versionLess(Version, st.Latest)
	return st, updateTTL
}

// versionLess reports whether running is strictly older than latest. Both are
// "1.2.3"-style, optionally prefixed with "v"; a pre-release/build suffix is
// ignored. Unparsable versions compare as "not older", so a dev build never
// nags.
func versionLess(running, latest string) bool {
	a, okA := parseVersion(running)
	b, okB := parseVersion(latest)
	if !okA || !okB {
		return false
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// parseVersion splits "v1.2.3-rc1" into [1 2 3].
func parseVersion(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i] // drop pre-release / build metadata
	}
	if v == "" {
		return nil, false
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, len(out) > 0
}

// getVersion reports the running version and whether a newer release exists.
func (s *Server) getVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.updater.snapshot())
}
