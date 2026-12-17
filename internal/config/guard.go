package config

// 反吸血与激进连接封禁（Guard）配置、持久化模型与默认值。
//
// 本文件只描述配置与持久化结构，检测/策略/执行逻辑在 engine/guard*.go。
// 存储复用现有 bbolt 数据库（避免引入 SQLite：Android 构建依赖 nosqlite
// 标签下的纯 Go 存储路径），所有记录仍为事务写入、重启后可恢复。

import (
	"encoding/json"
	"sort"
	"strings"

	bolt "go.etcd.io/bbolt"
)

// Guard 运行模式。
const (
	GuardModeObserve    = "observe"
	GuardModeAggressive = "aggressive"
	GuardModeStrict     = "strict"
)

// 封禁对象层级（与需求规格 5.1 一致）。
const (
	GuardTargetSession       = "session"
	GuardTargetPeerKey       = "peer_key"
	GuardTargetIPTorrent     = "ip_torrent"
	GuardTargetNetworkPrefix = "network_prefix"
)

// 封禁来源与状态。
const (
	GuardSourceAuto   = "auto"
	GuardSourceManual = "manual"

	GuardBanActive     = "active"
	GuardBanExpired    = "expired"
	GuardBanReleased   = "released"
	GuardBanRolledBack = "rolled_back"
)

// 证据严重程度。
const (
	GuardSeverityWeak   = "weak"
	GuardSeverityMedium = "medium"
	GuardSeverityStrong = "strong"
)

// Guard 是 Settings 中的反吸血配置节（JSON 字段沿用项目其余配置的 camelCase）。
type Guard struct {
	Enabled              bool   `json:"enabled"`
	Mode                 string `json:"mode"` // observe | aggressive | strict
	FirstRunObserveHours int    `json:"firstRunObserveHours"`
	FirstRunAt           int64  `json:"firstRunAt"` // 首次启用时刻；0 表示尚未开始
	// ObserveAllowBytes 是观察模式（含首次观察期）下每个 Peer 身份累计可从本节点
	// 下载的字节上限；超过后立即断开且不再放行（默认 100 MiB）。
	ObserveAllowBytes int64           `json:"observeAllowBytes"`
	Rules             GuardRules      `json:"rules"`
	Actions           GuardActions    `json:"actions"`
	Identity          GuardIdentity   `json:"identity"`
	Protection        GuardProtection `json:"protection"`
	Storage           GuardStorage    `json:"storage"`
	// Whitelist 为人工白名单：IP、CIDR，或客户端名/PeerID 的不区分大小写子串。
	Whitelist []string `json:"whitelist"`
	// MaliciousFingerprints 为本地维护的已知恶意指纹：客户端名/PeerID 子串。
	MaliciousFingerprints []string `json:"maliciousFingerprints"`
}

// GuardRules 是各检测规则的阈值开关。
type GuardRules struct {
	ExcessiveUpload       GuardExcessiveUpload       `json:"excessiveUpload"`
	DuplicatePieceRequest GuardDuplicatePieceRequest `json:"duplicatePieceRequest"`
	ProgressRewind        GuardProgressRewind        `json:"progressRewind"`
	ProgressLag           GuardProgressLag           `json:"progressLag"`
	UploadImbalance       GuardUploadImbalance       `json:"uploadImbalance"`
	ReconnectAbuse        GuardReconnectAbuse        `json:"reconnectAbuse"`
	ClientFingerprint     GuardClientFingerprint     `json:"clientFingerprint"`
	KnownMalicious        GuardKnownMalicious        `json:"knownMalicious"`
	ProtocolAnomaly       GuardProtocolAnomaly       `json:"protocolAnomaly"`
}

type GuardExcessiveUpload struct {
	Enabled     bool    `json:"enabled"`
	RatioWarn   float64 `json:"ratioWarn"`
	RatioBan    float64 `json:"ratioBan"`
	RatioSevere float64 `json:"ratioSevere"`
	MinBytes    int64   `json:"minBytes"`
}

type GuardDuplicatePieceRequest struct {
	Enabled            bool `json:"enabled"`
	MinUniquePieces    int  `json:"minUniquePieces"`
	MinRepeatsPerPiece int  `json:"minRepeatsPerPiece"`
	BanHours           int  `json:"banHours"`
}

type GuardProgressRewind struct {
	Enabled       bool    `json:"enabled"`
	MinPieceCount int     `json:"minPieceCount"`
	MinLossRatio  float64 `json:"minLossRatio"`
	BanHours      int     `json:"banHours"`
}

type GuardProgressLag struct {
	Enabled            bool `json:"enabled"`
	GraceSeconds       int  `json:"graceSeconds"`
	MinMissingPieces   int  `json:"minMissingPieces"`
	ProbeBeforeLongBan bool `json:"probeBeforeLongBan"`
}

type GuardUploadImbalance struct {
	Enabled                  bool  `json:"enabled"`
	MinObservationSeconds    int   `json:"minObservationSeconds"`
	MinDownloadBytes         int64 `json:"minDownloadBytes"`
	RequireUploadOpportunity bool  `json:"requireUploadOpportunity"`
}

type GuardReconnectAbuse struct {
	Enabled       bool `json:"enabled"`
	WindowSeconds int  `json:"windowSeconds"`
	MaxReconnects int  `json:"maxReconnects"`
}

type GuardClientFingerprint struct {
	Enabled            bool `json:"enabled"`
	BanOnMismatchAlone bool `json:"banOnMismatchAlone"`
}

type GuardKnownMalicious struct {
	Enabled bool `json:"enabled"`
}

type GuardProtocolAnomaly struct {
	Enabled bool `json:"enabled"`
}

type GuardActions struct {
	ThrottleKiB          int   `json:"throttleKiB"`
	BanHours             []int `json:"banHours"`
	LongTermAfterStrikes int   `json:"longTermAfterStrikes"`
	LongTermHours        int   `json:"longTermHours"`
	AutoUnban            bool  `json:"autoUnban"`
}

type GuardIdentity struct {
	IPv4Grouping           string `json:"ipv4Grouping"`
	IPv6Prefix             int    `json:"ipv6Prefix"`
	CrossPeerIDCorrelation bool   `json:"crossPeerIdCorrelation"`
}

type GuardProtection struct {
	AutoCIDRBan                 bool `json:"autoCidrBan"`
	CIDRBanRequiresConfirmation bool `json:"cidrBanRequiresConfirmation"`
	WhitelistEnabled            bool `json:"whitelistEnabled"`
	AllowManualUnban            bool `json:"allowManualUnban"`
	BlacklistOverWhitelist      bool `json:"blacklistOverWhitelist"`
}

type GuardStorage struct {
	PersistPeerHistory bool `json:"persistPeerHistory"`
	PersistBans        bool `json:"persistBans"`
	EventRetentionDays int  `json:"eventRetentionDays"`
}

// GuardEvidence 是一条结构化异常证据（对应 peer_evidence）。
type GuardEvidence struct {
	ID          string         `json:"id"`
	SessionID   string         `json:"sessionId,omitempty"`
	TorrentID   string         `json:"torrentId"`
	TorrentName string         `json:"torrentName,omitempty"`
	IP          string         `json:"ip"`
	Port        int            `json:"port,omitempty"`
	PeerID      string         `json:"peerId,omitempty"` // 完整 PeerID（hex）
	ClientName  string         `json:"clientName,omitempty"`
	RuleID      string         `json:"ruleId"`
	Severity    string         `json:"severity"`
	Score       int            `json:"score"`
	Details     map[string]any `json:"details,omitempty"`
	CreatedAt   int64          `json:"createdAt"`
	RuleVersion string         `json:"ruleVersion"`
}

// GuardBan 是一条封禁/处罚记录（对应 peer_bans）。
type GuardBan struct {
	ID             string   `json:"id"`
	TorrentID      string   `json:"torrentId,omitempty"`
	TorrentName    string   `json:"torrentName,omitempty"`
	TargetType     string   `json:"targetType"` // session | peer_key | ip_torrent | network_prefix
	TargetValue    string   `json:"targetValue"`
	Reason         string   `json:"reason"`
	RuleID         string   `json:"ruleId,omitempty"`
	EvidenceIDs    []string `json:"evidenceIds"`
	CreatedAt      int64    `json:"createdAt"`
	ExpiresAt      int64    `json:"expiresAt,omitempty"` // 0 表示永久
	IsPermanent    bool     `json:"isPermanent"`
	Source         string   `json:"source"` // auto | manual
	Status         string   `json:"status"` // active | expired | released | rolled_back
	ReleasedAt     int64    `json:"releasedAt,omitempty"`
	ReleasedBy     string   `json:"releasedBy,omitempty"`
	Executed       bool     `json:"executed"`
	ExecutionError string   `json:"executionError,omitempty"`
	Strike         int      `json:"strike,omitempty"`
	PeerIDPrefix   string   `json:"peerIdPrefix,omitempty"`
}

// GuardSession 是一次已结束的 Peer 会话记录（对应 peer_sessions）。
type GuardSession struct {
	SessionID        string   `json:"sessionId"`
	TorrentID        string   `json:"torrentId"`
	TorrentName      string   `json:"torrentName,omitempty"`
	PeerID           string   `json:"peerId,omitempty"`
	ClientName       string   `json:"clientName,omitempty"`
	IP               string   `json:"ip"`
	Port             int      `json:"port,omitempty"`
	ConnectedAt      int64    `json:"connectedAt"`
	DisconnectedAt   int64    `json:"disconnectedAt"`
	UploadedBytes    int64    `json:"uploadedBytes"`
	DownloadedBytes  int64    `json:"downloadedBytes"`
	FinalProgress    float64  `json:"finalProgress"`
	DisconnectReason string   `json:"disconnectReason,omitempty"`
	RiskScore        int      `json:"riskScore"`
	Rules            []string `json:"rules,omitempty"`
}

// GuardHistory 是按 Torrent + IP 聚合的历史进度与流量（对应 peer_history）。
type GuardHistory struct {
	HistoryKey           string `json:"historyKey"`
	TorrentID            string `json:"torrentId"`
	IP                   string `json:"ip"`
	MaxPieceSet          []byte `json:"maxPieceSet,omitempty"` // roaring 位图压缩字节
	TotalUploadedBytes   int64  `json:"totalUploadedBytes"`
	TotalDownloadedBytes int64  `json:"totalDownloadedBytes"`
	StrikeCount          int    `json:"strikeCount"`
	LastSeen             int64  `json:"lastSeen"`
	LastPeerID           string `json:"lastPeerId,omitempty"`
}

func defaultGuard() Guard {
	return Guard{
		Enabled:              true,
		Mode:                 GuardModeAggressive,
		FirstRunObserveHours: 24,
		ObserveAllowBytes:    100 << 20,
		Rules: GuardRules{
			ExcessiveUpload:       GuardExcessiveUpload{Enabled: true, RatioWarn: 1.5, RatioBan: 2.0, RatioSevere: 3.0, MinBytes: 64 << 20},
			DuplicatePieceRequest: GuardDuplicatePieceRequest{Enabled: true, MinUniquePieces: 2, MinRepeatsPerPiece: 2, BanHours: 1},
			ProgressRewind:        GuardProgressRewind{Enabled: true, MinPieceCount: 10, MinLossRatio: 0.07, BanHours: 1},
			ProgressLag:           GuardProgressLag{Enabled: true, GraceSeconds: 120, MinMissingPieces: 3, ProbeBeforeLongBan: true},
			UploadImbalance:       GuardUploadImbalance{Enabled: true, MinObservationSeconds: 600, MinDownloadBytes: 64 << 20, RequireUploadOpportunity: true},
			ReconnectAbuse:        GuardReconnectAbuse{Enabled: true, WindowSeconds: 300, MaxReconnects: 10},
			ClientFingerprint:     GuardClientFingerprint{Enabled: true, BanOnMismatchAlone: false},
			KnownMalicious:        GuardKnownMalicious{Enabled: true},
			ProtocolAnomaly:       GuardProtocolAnomaly{Enabled: true},
		},
		Actions: GuardActions{
			ThrottleKiB:          64,
			BanHours:             []int{1, 24, 168, 720},
			LongTermAfterStrikes: 5,
			LongTermHours:        2160,
			AutoUnban:            true,
		},
		Identity: GuardIdentity{IPv4Grouping: "single_ip", IPv6Prefix: 64, CrossPeerIDCorrelation: true},
		Protection: GuardProtection{
			AutoCIDRBan:                 false,
			CIDRBanRequiresConfirmation: true,
			WhitelistEnabled:            true,
			AllowManualUnban:            true,
		},
		Storage:               GuardStorage{PersistPeerHistory: true, PersistBans: true, EventRetentionDays: 90},
		Whitelist:             []string{},
		MaliciousFingerprints: []string{},
	}
}

func normalizeGuard(g *Guard) {
	// 旧配置没有 guard 键时，反序列化后可能是全零值：回落为默认配置（启用）。
	if g.Mode == "" && !g.Enabled && g.FirstRunObserveHours == 0 &&
		g.Rules == (GuardRules{}) && g.Actions.ThrottleKiB == 0 && len(g.Actions.BanHours) == 0 {
		*g = defaultGuard()
		return
	}
	switch g.Mode {
	case GuardModeObserve, GuardModeAggressive, GuardModeStrict:
	default:
		g.Mode = GuardModeAggressive
	}
	if g.FirstRunObserveHours < 0 {
		g.FirstRunObserveHours = 0
	}
	if g.FirstRunObserveHours > 720 {
		g.FirstRunObserveHours = 720
	}
	if g.ObserveAllowBytes <= 0 {
		g.ObserveAllowBytes = 100 << 20
	}
	if g.ObserveAllowBytes > 1<<40 {
		g.ObserveAllowBytes = 1 << 40
	}

	ru := &g.Rules.ExcessiveUpload
	if ru.MinBytes < 0 {
		ru.MinBytes = 0
	}
	if ru.RatioWarn <= 0 {
		ru.RatioWarn = 1.5
	}
	if ru.RatioBan < ru.RatioWarn {
		ru.RatioBan = ru.RatioWarn
	}
	if ru.RatioSevere < ru.RatioBan {
		ru.RatioSevere = ru.RatioBan
	}
	dp := &g.Rules.DuplicatePieceRequest
	if dp.MinUniquePieces < 1 {
		dp.MinUniquePieces = 2
	}
	if dp.MinRepeatsPerPiece < 1 {
		dp.MinRepeatsPerPiece = 2
	}
	if dp.BanHours < 1 {
		dp.BanHours = 1
	}
	pr := &g.Rules.ProgressRewind
	if pr.MinPieceCount < 1 {
		pr.MinPieceCount = 10
	}
	if pr.MinLossRatio <= 0 || pr.MinLossRatio > 1 {
		pr.MinLossRatio = 0.07
	}
	if pr.BanHours < 1 {
		pr.BanHours = 1
	}
	pl := &g.Rules.ProgressLag
	if pl.GraceSeconds < 1 {
		pl.GraceSeconds = 120
	}
	if pl.MinMissingPieces < 1 {
		pl.MinMissingPieces = 3
	}
	ui := &g.Rules.UploadImbalance
	if ui.MinObservationSeconds < 1 {
		ui.MinObservationSeconds = 600
	}
	if ui.MinDownloadBytes < 0 {
		ui.MinDownloadBytes = 0
	}
	ra := &g.Rules.ReconnectAbuse
	if ra.WindowSeconds < 1 {
		ra.WindowSeconds = 300
	}
	if ra.MaxReconnects < 1 {
		ra.MaxReconnects = 10
	}

	a := &g.Actions
	if a.ThrottleKiB < 1 {
		a.ThrottleKiB = 64
	}
	if len(a.BanHours) == 0 {
		a.BanHours = []int{1, 24, 168, 720}
	}
	hours := make([]int, 0, len(a.BanHours))
	for _, h := range a.BanHours {
		if h > 0 {
			if h > 87600 {
				h = 87600
			}
			hours = append(hours, h)
		}
		if len(hours) == 10 {
			break
		}
	}
	if len(hours) == 0 {
		hours = []int{1, 24, 168, 720}
	}
	a.BanHours = hours
	if a.LongTermAfterStrikes < 1 {
		a.LongTermAfterStrikes = 5
	}
	if a.LongTermHours < 1 {
		a.LongTermHours = 2160
	}
	if a.LongTermHours > 87600 {
		a.LongTermHours = 87600
	}

	id := &g.Identity
	if id.IPv4Grouping != "single_ip" && id.IPv4Grouping != "cidr" && id.IPv4Grouping != "prefix24" {
		id.IPv4Grouping = "single_ip"
	}
	if id.IPv6Prefix < 1 || id.IPv6Prefix > 128 {
		id.IPv6Prefix = 64
	}

	if g.Storage.EventRetentionDays < 1 {
		g.Storage.EventRetentionDays = 90
	}
	if g.Storage.EventRetentionDays > 3650 {
		g.Storage.EventRetentionDays = 3650
	}

	g.Whitelist = normalizeGuardList(g.Whitelist, 200, 128, false)
	g.MaliciousFingerprints = normalizeGuardList(g.MaliciousFingerprints, 100, 64, true)
}

func normalizeGuardList(in []string, maxEntries, maxLen int, lower bool) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if lower {
			s = strings.ToLower(s)
		}
		if s == "" || len(s) > maxLen || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		if len(out) == maxEntries {
			break
		}
	}
	return out
}

// EffectiveGuardMode 返回考虑首次部署观察期后的实际模式。
func (g Guard) EffectiveMode(now int64) string {
	if !g.Enabled {
		return "disabled"
	}
	if g.FirstRunObserveHours > 0 && g.FirstRunAt > 0 &&
		now < g.FirstRunAt+int64(g.FirstRunObserveHours)*3600 {
		return GuardModeObserve
	}
	return g.Mode
}

// --- 持久化（bbolt buckets，复用 config.Store 的数据库） ---

var (
	bGuardEvidence = []byte("guard_evidence")
	bGuardBans     = []byte("guard_bans")
	bGuardHistory  = []byte("guard_history")
	bGuardSessions = []byte("guard_sessions")
)

func (s *Store) SaveGuardSession(rec GuardSession) error {
	out, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardSessions).Put([]byte(rec.SessionID), out)
	})
}

func (s *Store) GuardSessions(limit int) ([]GuardSession, error) {
	var out []GuardSession
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardSessions).ForEach(func(_, v []byte) error {
			var rec GuardSession
			if json.Unmarshal(v, &rec) == nil {
				out = append(out, rec)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectedAt > out[j].ConnectedAt })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []GuardSession{}
	}
	return out, err
}

func (s *Store) SaveGuardEvidence(ev GuardEvidence) error {
	out, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardEvidence).Put([]byte(ev.ID), out)
	})
}

// GuardEvidenceList 返回证据（按时间倒序），limit<=0 表示不限制。
func (s *Store) GuardEvidenceList(limit int) ([]GuardEvidence, error) {
	var out []GuardEvidence
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardEvidence).ForEach(func(_, v []byte) error {
			var ev GuardEvidence
			if json.Unmarshal(v, &ev) == nil {
				out = append(out, ev)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []GuardEvidence{}
	}
	return out, err
}

// PruneGuardEvidence 清理超过保留期或超出条数上限的旧证据。
// 仍被任何封禁记录引用的证据不删除（NFR-012）。
func (s *Store) PruneGuardEvidence(cutoff int64, maxEntries int) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bGuardEvidence)
		referenced := map[string]bool{}
		_ = tx.Bucket(bGuardBans).ForEach(func(_, v []byte) error {
			var ban GuardBan
			if json.Unmarshal(v, &ban) == nil {
				for _, id := range ban.EvidenceIDs {
					referenced[id] = true
				}
			}
			return nil
		})
		type entry struct {
			id      string
			created int64
		}
		var all []entry
		_ = b.ForEach(func(k, v []byte) error {
			var ev GuardEvidence
			if json.Unmarshal(v, &ev) == nil {
				all = append(all, entry{id: string(k), created: ev.CreatedAt})
			}
			return nil
		})
		sort.Slice(all, func(i, j int) bool { return all[i].created < all[j].created })
		remove := len(all) - maxEntries
		if remove < 0 {
			remove = 0
		}
		for i, e := range all {
			if referenced[e.id] {
				continue
			}
			if i < remove || (cutoff > 0 && e.created < cutoff) {
				if err := b.Delete([]byte(e.id)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) SaveGuardBan(ban GuardBan) error {
	out, err := json.Marshal(ban)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardBans).Put([]byte(ban.ID), out)
	})
}

func (s *Store) GuardBans() ([]GuardBan, error) {
	var out []GuardBan
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardBans).ForEach(func(_, v []byte) error {
			var ban GuardBan
			if json.Unmarshal(v, &ban) == nil {
				out = append(out, ban)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	if out == nil {
		out = []GuardBan{}
	}
	return out, err
}

func (s *Store) SaveGuardHistory(h GuardHistory) error {
	out, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardHistory).Put([]byte(h.HistoryKey), out)
	})
}

func (s *Store) GuardHistories() ([]GuardHistory, error) {
	var out []GuardHistory
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuardHistory).ForEach(func(_, v []byte) error {
			var h GuardHistory
			if json.Unmarshal(v, &h) == nil {
				out = append(out, h)
			}
			return nil
		})
	})
	if out == nil {
		out = []GuardHistory{}
	}
	return out, err
}
