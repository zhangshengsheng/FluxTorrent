package engine

// 客户端黑名单 + 来访客户端记录：拒绝为特定 BT 客户端做种。
//
// net.clientBlacklist 是客户端名 / PeerID 的不区分大小写子串列表（默认
// ["gopeed"]，显式 [] 表示关闭）。enforcer 周期扫描所有活动 torrent 的
// PeerConn：客户端名（BEP10 扩展握手的 v 字段，如 "Gopeed/1.6"）或 PeerID
// （BEP20，如 -GO1000-）命中黑名单时，立即断开该连接，并把对端 IP 加入
// 运行时 IP 封禁列表——anacrolix 在入站 accept（rejectAccepted）和出站拨号
// （addPeer/badPeerIPPort）前都会查 IPBlocklist，所以被封 IP 无法立刻重连。
//
// 扫描同时把每个来访客户端记入注册表（GET /api/clients 可查），供用户从中
// 挑选要拉黑的目标。连接存活期内每轮扫描计一次，短于扫描间隔的连接可能漏记。
//
// 底层自保护（硬编码，任何配置绕不过）：与自身 PeerID 相同的连接一律跳过，
// 既不记录也不断开/封禁——FluxTorrent 永远不会封掉自己。注意无法按客户端
// 名保护：我们以 qBittorrent/4.3.9 身份出现，该名字被所有 qBittorrent 用户
// 共享，拉黑 "qbittorrent" 是用户对其他客户端的合法选择。
//
// 扩展握手完成前（连接建立的最初几秒）客户端名尚不可知，这段窗口内可能已有
// 少量上传，首次识别后由 IP 封禁兜底。封禁是进程内状态：黑名单变更或清空自动
// 解封，重启即清零。配置每轮从 store 读取，修改即时生效、无需重启。

import (
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/iplist"
)

const blacklistTickInterval = 5 * time.Second

// ipBanList 是可动态增删的 iplist.Ranger：Lookup 命中即封禁。
type ipBanList struct {
	mu  sync.RWMutex
	ips map[string]iplist.Range
}

func newIPBanList() *ipBanList {
	return &ipBanList{ips: map[string]iplist.Range{}}
}

// banKey 归一化 IP 作为 map 键：v4（含 v4-mapped）统一为点分形式，避免
// 同一地址因 v4/v6 两种表示而绕过封禁。
func banKey(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.To16().String()
}

func (b *ipBanList) add(ip net.IP) {
	if ip == nil {
		return
	}
	key := banKey(ip)
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.ips[key]; ok {
		return
	}
	b.ips[key] = iplist.Range{
		First: ip, Last: ip,
		Description: "client blacklist",
	}
	log.Printf("client-blacklist: banned peer IP %s", key)
}

func (b *ipBanList) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ips = map[string]iplist.Range{}
}

// list 返回当前被动态封禁的 IP（已排序快照）。
func (b *ipBanList) list() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]string, 0, len(b.ips))
	for k := range b.ips {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (b *ipBanList) Lookup(ip net.IP) (iplist.Range, bool) {
	if ip == nil {
		return iplist.Range{}, false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	r, ok := b.ips[banKey(ip)]
	return r, ok
}

func (b *ipBanList) NumRanges() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.ips)
}

// startClientBlacklist launches the periodic enforcement loop.
func (e *Engine) startClientBlacklist() {
	go func() {
		t := time.NewTicker(blacklistTickInterval)
		defer t.Stop()
		for range t.C {
			e.enforceClientBlacklist()
		}
	}()
}

// enforceClientBlacklist disconnects peers whose client name or peer id matches
// the configured blacklist, and bans their IPs so they cannot reconnect. Every
// other connecting client is recorded in the seen-clients registry.
func (e *Engine) enforceClientBlacklist() {
	blacklist := e.store.Get().Net.ClientBlacklist
	// 黑名单变更（含清空）时解除所有旧封禁：改回或清空配置即完全复原。
	// 仅 enforcer 协程读写该签名，无需加锁。
	if sig := strings.Join(blacklist, "\n"); sig != e.blacklistSig {
		e.blacklistSig = sig
		e.bans.reset()
	}

	e.mu.Lock()
	ts := make([]*torrent.Torrent, 0, len(e.managed))
	for _, m := range e.managed {
		ts = append(ts, m.t)
	}
	e.mu.Unlock()

	for _, t := range ts {
		for _, pc := range t.PeerConns() {
			pid := string(pc.PeerID[:])
			// 底层自保护：与自身 PeerID 相同的连接就是 FluxTorrent 自己
			// （回环/复制联机），绝不记录，更不断开或封禁。
			if pid == e.selfPeerID {
				continue
			}
			name, _ := pc.PeerClientName.Load().(string)
			if ip := remoteIP(pc); ip != nil {
				e.seen.record(name, pid, banKey(ip))
			} else {
				e.seen.record(name, pid, "")
			}
			// 黑名单为空：只记录不拦截。
			if len(blacklist) == 0 {
				continue
			}
			pattern := matchBlacklist(blacklist, name, pid)
			if pattern == "" {
				continue
			}
			log.Printf("client-blacklist: dropping peer (client %q, id %q, torrent %s, matched %q)",
				name, pid, t.InfoHash().HexString(), pattern)
			ip := remoteIP(pc)
			if ip != nil {
				e.bans.add(ip)
			}
			// DET-009：把客户端黑名单命中记录进 Guard 证据，便于审计与状态展示。
			if e.guard != nil {
				e.guard.recordBlacklistHit(pc, t.InfoHash().HexString(), t.Name(), ip, name, pattern)
			}
			_ = pc.Close() // 已关闭的连接是幂等 no-op
		}
	}
}

// matchBlacklist returns the first pattern that matches the client name or the
// peer id (both are case-insensitive substrings), or "" for no match.
func matchBlacklist(blacklist []string, clientName, peerID string) string {
	needle := strings.ToLower(clientName + " " + peerID)
	for _, pattern := range blacklist {
		if pattern != "" && strings.Contains(needle, pattern) {
			return pattern
		}
	}
	return ""
}

// remoteIP extracts the peer's IP from its remote address, or nil.
func remoteIP(pc *torrent.PeerConn) net.IP {
	if pc.RemoteAddr == nil {
		return nil
	}
	s := pc.RemoteAddr.String()
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		host = s
	}
	return net.ParseIP(host)
}

// --- 来访客户端注册表（GET /api/clients） ---

// maxSeenIPsPerClient caps the remembered IPs per client: enough to recognize
// a returning client, small enough that a swarm can't bloat the list.
const maxSeenIPsPerClient = 8

// SeenClient 描述一个连接过我们的客户端。
type SeenClient struct {
	// ClientName 是 BEP10 扩展握手的 v 字段（如 "Gopeed/1.6.0"），可能为空。
	ClientName string `json:"clientName"`
	// PeerIDPrefix 是 BEP20 PeerID 的可打印前缀（如 "-GO1000-"）。
	PeerIDPrefix string `json:"peerIdPrefix"`
	// IPs 是观察到的对端 IP（v4 为点分形式），最多 maxSeenIPsPerClient 个。
	IPs []string `json:"ips"`
	// Conns 是累计观察次数（连接存活期间每轮扫描计一次，约 5s 一计）。
	Conns int64 `json:"connections"`
	// FirstSeen / LastSeen 是首次/最近观察到该客户端的 unix 时间。
	FirstSeen int64 `json:"firstSeen"`
	LastSeen  int64 `json:"lastSeen"`
}

// clientRegistry 记录所有连接过我们的客户端（进程内状态，重启清零）。
type clientRegistry struct {
	mu      sync.Mutex
	clients map[string]*SeenClient
}

func newClientRegistry() *clientRegistry {
	return &clientRegistry{clients: map[string]*SeenClient{}}
}

// peerIDPrefix returns the printable prefix (up to 8 chars) of a BEP20 peer id,
// e.g. "-GO1000-"; empty when the id has no printable leading run.
func peerIDPrefix(pid string) string {
	end := 0
	for end < len(pid) && end < 8 && pid[end] >= 0x20 && pid[end] < 0x7f {
		end++
	}
	return pid[:end]
}

// record observes one connected peer. Keyed by client name when known, else by
// the peer-id prefix; peers with neither are not recorded (nothing to show).
func (r *clientRegistry) record(clientName, peerID, ip string) {
	name := strings.TrimSpace(clientName)
	prefix := peerIDPrefix(peerID)
	var key string
	switch {
	case name != "":
		key = "v:" + name
	case prefix != "":
		key = "p:" + prefix
	default:
		return
	}

	now := time.Now().Unix()
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.clients[key]
	if !ok {
		c = &SeenClient{ClientName: name, PeerIDPrefix: prefix}
		r.clients[key] = c
	}
	if ip != "" && len(c.IPs) < maxSeenIPsPerClient && !containsString(c.IPs, ip) {
		c.IPs = append(c.IPs, ip)
	}
	c.Conns++
	c.LastSeen = now
	if c.FirstSeen == 0 {
		c.FirstSeen = now
	}
}

func containsString(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// list returns a snapshot, most recently seen first.
func (r *clientRegistry) list() []SeenClient {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]SeenClient, 0, len(r.clients))
	for _, c := range r.clients {
		cp := *c
		cp.IPs = append([]string(nil), c.IPs...)
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen > out[j].LastSeen })
	return out
}

// SeenClients returns every client observed connecting to us, most recent first.
func (e *Engine) SeenClients() []SeenClient {
	return e.seen.list()
}

// LiveClient 是此刻仍在连接中的一个 peer（GET /api/clients/live）。
type LiveClient struct {
	ClientName string `json:"clientName"`
	PeerID     string `json:"peerId"`
	Address    string `json:"address"`
	Torrent    string `json:"torrent"`
	Seeder     bool   `json:"seeder"`
	DownKbps   int64  `json:"downKbps"`
}

// maxLiveClients 限制快照大小：热门种子的连接数可能上百，设置页只需要一个代表集。
const maxLiveClients = 200

// LiveClients 返回当前仍打开的 peer 连接。
func (e *Engine) LiveClients() []LiveClient {
	e.mu.Lock()
	ms := make([]*managed, 0, len(e.managed))
	for _, m := range e.managed {
		ms = append(ms, m)
	}
	e.mu.Unlock()

	out := make([]LiveClient, 0, 32)
	for _, m := range ms {
		conns := m.t.PeerConns()
		if len(conns) == 0 {
			continue
		}
		numPieces := 0
		if m.t.Info() != nil {
			numPieces = m.t.NumPieces()
		}
		name := m.t.Name()
		for _, pc := range conns {
			pid := string(pc.PeerID[:])
			// 与自身 PeerID 相同的连接就是 FluxTorrent 自己：不列出，也不能被禁止。
			if pid == e.selfPeerID {
				continue
			}
			client, _ := pc.PeerClientName.Load().(string)
			addr := ""
			if pc.RemoteAddr != nil {
				addr = pc.RemoteAddr.String()
			}
			seeder := false
			if numPieces > 0 {
				if pp := pc.PeerPieces(); pp != nil && int(pp.GetCardinality()) >= numPieces {
					seeder = true
				}
			}
			out = append(out, LiveClient{
				ClientName: strings.TrimSpace(client),
				PeerID:     peerIDPrefix(pid),
				Address:    addr,
				Torrent:    name,
				Seeder:     seeder,
				DownKbps:   int64(pc.DownloadRate() * 8 / 1000),
			})
			if len(out) >= maxLiveClients {
				return out
			}
		}
	}
	return out
}
