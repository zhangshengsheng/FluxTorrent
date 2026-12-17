package engine

// 自动反吸血与激进连接封禁（Guard）运行时。
//
// 设计对应《BT 自动反吸血与激进连接封禁系统需求规格书 v1.0》：
//   - collector：内核回调（CompletedHandshake / ReadMessage / PeerConnClosed）
//     只做轻量拷贝并写入有界事件队列；周期扫描通过 PeerConn.Stats() 获取真实
//     入库/出库字节（BytesReadUsefulData / BytesWrittenData）。
//   - analyzer：在独立协程里把事件与快照转换成结构化证据（DET-001..010）。
//   - policy：按观察/激进/严格模式、风险分与白名单决定动作。
//   - enforcement：统一经 Policy 后执行断开、短时隔离、临时封禁、CIDR 封禁。
//
// 说明（能力边界，不伪造数据）：
//   - anacrolix 不暴露逐块“发送成功”回调，BytesWrittenData / ChunksWritten 在
//     写入发送缓冲区时递增，因此 DET-004（完整发送后进度滞后）标记为
//     unsupported，不产生证据；其余规则均可基于真实协议消息与流量实现。
//   - 本节点永远不封禁自己：与自身 PeerID 相同的连接在读消息/统计/执行封禁
//     的所有路径上都被硬编码跳过。

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/iplist"
	pp "github.com/anacrolix/torrent/peer_protocol"

	"github.com/zhangshengsheng/FluxTorrent/internal/config"
)

const (
	guardTickInterval        = time.Second
	guardEventQueueSize      = 8192
	guardEventDrainMax       = 4096
	guardRuleVersion         = "1.0"
	guardRiskTTL             = int64(3600) // 风险分保留窗口（秒）
	guardHistoryFlushEvery   = 15 * time.Second
	guardEvidenceMax         = 5000
	guardPruneEvery          = time.Hour
	guardMaxRequestChunkLen  = 4 << 20
	guardBannedHistoryWindow = 30 * 24 * 3600 // 递增封禁统计窗口：30 天
)

// --- 公共快照类型（API 返回） ---

// GuardStatus 是 GET /api/guard/status 的返回。
type GuardStatus struct {
	Enabled        bool              `json:"enabled"`
	Mode           string            `json:"mode"`
	EffectiveMode  string            `json:"effectiveMode"`
	FirstRunUntil  int64             `json:"firstRunUntil,omitempty"`
	Observing      bool              `json:"observing"`
	OnlinePeers    int               `json:"onlinePeers"`
	RiskPeers      int               `json:"riskPeers"`
	ActiveBans     int               `json:"activeBans"`
	AutoBansToday  int               `json:"autoBansToday"`
	RestoredToday  int               `json:"restoredToday"`
	RuleHits       map[string]int64  `json:"ruleHits"`
	RecentActions  []config.GuardBan `json:"recentActions"`
	Capabilities   map[string]string `json:"capabilities"`
	WhitelistCount int               `json:"whitelistCount"`
	DroppedEvents  int64             `json:"droppedEvents"`
}

// GuardPeer 是当前在线 peer 的检测快照（GET /api/guard/peers）。
type GuardPeer struct {
	SessionID       string   `json:"sessionId"`
	TorrentID       string   `json:"torrentId"`
	TorrentName     string   `json:"torrentName,omitempty"`
	IP              string   `json:"ip"`
	Port            int      `json:"port,omitempty"`
	PeerID          string   `json:"peerId,omitempty"` // 完整 PeerID（hex）
	PeerIDPrefix    string   `json:"peerIdPrefix,omitempty"`
	ClientName      string   `json:"clientName,omitempty"`
	ConnectedAt     int64    `json:"connectedAt"`
	DurationSec     int64    `json:"durationSec"`
	UploadedBytes   int64    `json:"uploadedBytes"`   // 本节点发给对方的有效数据
	DownloadedBytes int64    `json:"downloadedBytes"` // 从对方收到的有效数据
	Progress        float64  `json:"progress"`
	RiskScore       int      `json:"riskScore"`
	Rules           []string `json:"rules"`
	Status          string   `json:"status"` // ok | throttled | choked | banned
	ActiveBanID     string   `json:"activeBanId,omitempty"`
	BanExpiresAt    int64    `json:"banExpiresAt,omitempty"`
	BanReason       string   `json:"banReason,omitempty"`
}

// BlockedIP 是当前生效的 IP / CIDR 封禁条目（GET /api/guard/blocked-ips）。
type BlockedIP struct {
	Value     string `json:"value"`  // IP 或 CIDR
	Kind      string `json:"kind"`   // ip | cidr
	Source    string `json:"source"` // clientBlacklist | auto | manual
	Reason    string `json:"reason,omitempty"`
	TorrentID string `json:"torrentId,omitempty"`
	BanID     string `json:"banId,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"` // 0 表示不过期/随黑名单变化
}

// GuardBanInput 是 POST /api/guard/bans 的请求体。
type GuardBanInput struct {
	TorrentID     string `json:"torrentId"`
	TargetType    string `json:"targetType"`
	TargetValue   string `json:"targetValue"`
	Reason        string `json:"reason"`
	Hours         int    `json:"hours"`
	Permanent     bool   `json:"permanent"`
	CIDRConfirmed bool   `json:"cidrConfirmed"`
}

// --- 运行时内部状态 ---

type guardEvent struct {
	pc     *torrent.PeerConn
	kind   pp.MessageType
	index  int
	begin  int
	length int
	at     int64
}

type guardSession struct {
	ID           string
	pc           *torrent.PeerConn
	TorrentID    string
	TorrentName  string
	Length       int64
	NumPieces    int
	PeerIDHex    string
	PeerIDPrefix string
	PeerIDRaw    string
	ClientName   string
	IP           string
	Port         int
	ConnectedAt  time.Time
	EndedAt      time.Time
	ended        bool
	introduced   bool
	identityKey  string

	// 声明与进度
	claims        *roaring.Bitmap
	claimsInit    bool
	rewindChecked bool
	maxPieces     *roaring.Bitmap

	// 流量（deltas 累计）
	lastUpload   int64
	lastDownload int64
	uploaded     int64
	downloaded   int64

	// 上传机会 / 重复请求 / 协议异常
	requestSeen    bool
	ownedReqCount  map[int]int
	ownedReqLast   map[int]int64
	ownedChunkLast map[uint64]int64
	ownedReqPieces []int
	anomalies      int
	anomalyLevel   int

	// 已触发的一次性规则 / 等级
	excessiveLevel int
	fired          map[string]bool
}

type guardIdentity struct {
	Key        string
	TorrentID  string
	PeerIDHex  string
	IP         string
	Uploaded   int64
	Downloaded int64
	LastUpdate int64
}

type guardRisk struct {
	RuleScores map[string]int
	Score      int
	UpdatedAt  int64
}

type guardPendingEvidence struct {
	ev          config.GuardEvidence
	identityKey string
	strong      bool
	score       int
}

type guardPeerSnap struct {
	pc           *torrent.PeerConn
	torrentID    string
	torrentName  string
	length       int64
	numPieces    int
	rawPeerID    string
	peerIDHex    string
	peerIDPrefix string
	clientName   string
	ip           string
	port         int
	statsUpload  int64
	statsDown    int64
	claims       *roaring.Bitmap
	hasWanted    bool
}

type guard struct {
	e     *Engine
	store *config.Store

	selfRaw string
	selfHex string

	mu           sync.Mutex
	sessions     map[*torrent.PeerConn]*guardSession
	identities   map[string]*guardIdentity
	risks        map[string]*guardRisk
	bans         map[string]*config.GuardBan
	history      map[string]*config.GuardHistory
	historyBits  map[string]*roaring.Bitmap
	historyDirty map[string]bool
	connTimes    map[string][]int64
	ruleHits     map[string]int64

	events  chan guardEvent
	dropped atomic.Int64

	cidr *guardRangeList

	stop     chan struct{}
	stopOnce sync.Once

	lastHistoryFlush time.Time
	lastPrune        time.Time
}

func newGuardID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b)
}

func newGuard(store *config.Store, selfPeerID string) *guard {
	g := &guard{
		store:            store,
		selfRaw:          selfPeerID,
		selfHex:          strings.ToLower(hex.EncodeToString([]byte(selfPeerID))),
		sessions:         map[*torrent.PeerConn]*guardSession{},
		identities:       map[string]*guardIdentity{},
		risks:            map[string]*guardRisk{},
		bans:             map[string]*config.GuardBan{},
		history:          map[string]*config.GuardHistory{},
		historyBits:      map[string]*roaring.Bitmap{},
		historyDirty:     map[string]bool{},
		connTimes:        map[string][]int64{},
		ruleHits:         map[string]int64{},
		events:           make(chan guardEvent, guardEventQueueSize),
		cidr:             newGuardRangeList(),
		stop:             make(chan struct{}),
		lastHistoryFlush: time.Now(),
		lastPrune:        time.Now(),
	}

	cfg := store.Get()
	now := time.Now().Unix()
	// 首次启用：记录观察期起点（默认 24h 观察期，用户显式切换模式可跳过）。
	if cfg.Guard.Enabled && cfg.Guard.FirstRunAt == 0 && cfg.Guard.FirstRunObserveHours > 0 {
		cfg.Guard.FirstRunAt = now
		if err := store.Put(cfg); err != nil {
			log.Printf("guard: persist first-run time: %v", err)
		}
	}
	if cfg.Guard.Storage.PersistBans {
		if bans, err := store.GuardBans(); err == nil {
			for i := range bans {
				b := bans[i]
				g.bans[b.ID] = &b
			}
		} else {
			log.Printf("guard: load bans: %v", err)
		}
	}
	if cfg.Guard.Storage.PersistPeerHistory {
		if hs, err := store.GuardHistories(); err == nil {
			for i := range hs {
				h := hs[i]
				g.history[h.HistoryKey] = &h
				if bm, ok := decodeBitmap(h.MaxPieceSet); ok {
					g.historyBits[h.HistoryKey] = bm
				}
			}
		} else {
			log.Printf("guard: load history: %v", err)
		}
	}
	g.refreshCIDRLocked()
	return g
}

func (g *guard) start(e *Engine) {
	g.e = e
	go g.run()
}

func (g *guard) stopLoop() {
	g.stopOnce.Do(func() {
		close(g.stop)
		// 退出前落盘尚未写入的历史进度。
		g.flushHistory(time.Now().Add(guardHistoryFlushEvery), g.store.Get())
	})
}

// --- 内核回调（只做轻量操作，不阻塞数据面） ---

func (g *guard) onCompletedHandshake(pc *torrent.PeerConn, ih torrent.InfoHash) {
	if pc == nil {
		return
	}
	raw := string(pc.PeerID[:])
	if raw == g.selfRaw {
		return
	}
	ip, port := parsePeerAddr(pc.RemoteAddr)
	now := time.Now()
	g.mu.Lock()
	if _, ok := g.sessions[pc]; !ok {
		g.sessions[pc] = &guardSession{
			ID:             newGuardID(),
			pc:             pc,
			TorrentID:      strings.ToLower(ih.HexString()),
			PeerIDRaw:      raw,
			PeerIDHex:      strings.ToLower(hex.EncodeToString(pc.PeerID[:])),
			PeerIDPrefix:   peerIDPrefix(raw),
			IP:             ip,
			Port:           port,
			ConnectedAt:    now,
			ownedReqCount:  map[int]int{},
			ownedReqLast:   map[int]int64{},
			ownedChunkLast: map[uint64]int64{},
			fired:          map[string]bool{},
		}
	}
	g.mu.Unlock()
}

func (g *guard) onReadMessage(pc *torrent.PeerConn, msg *pp.Message) {
	if pc == nil || msg == nil {
		return
	}
	switch msg.Type {
	case pp.Bitfield, pp.Have, pp.HaveAll, pp.HaveNone:
		g.mu.Lock()
		if st := g.sessions[pc]; st != nil {
			st.claimsInit = true
		}
		g.mu.Unlock()
	case pp.Request, pp.Cancel:
		ev := guardEvent{
			pc:     pc,
			kind:   msg.Type,
			index:  int(msg.Index),
			begin:  int(msg.Begin),
			length: int(msg.Length),
			at:     time.Now().Unix(),
		}
		select {
		case g.events <- ev:
		default:
			g.dropped.Add(1)
		}
	}
}

func (g *guard) onPeerConnClosed(pc *torrent.PeerConn) {
	if pc == nil {
		return
	}
	now := time.Now()
	g.mu.Lock()
	if st := g.sessions[pc]; st != nil {
		st.ended = true
		if st.EndedAt.IsZero() {
			st.EndedAt = now
		}
	}
	g.mu.Unlock()
}

func parsePeerAddr(a torrent.PeerRemoteAddr) (string, int) {
	if a == nil {
		return "", 0
	}
	s := a.String()
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return normalizeIP(s), 0
	}
	p, _ := strconv.Atoi(portStr)
	return normalizeIP(host), p
}

func normalizeIP(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '%'); i >= 0 { // 去掉 IPv6 zone
		s = s[:i]
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return s
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

// --- 主循环 ---

func (g *guard) run() {
	t := time.NewTicker(guardTickInterval)
	defer t.Stop()
	for {
		select {
		case <-g.stop:
			return
		case now := <-t.C:
			g.tick(now)
		}
	}
}

func (g *guard) tick(now time.Time) {
	if g.e == nil || g.e.closed.Load() {
		return
	}
	cfg := g.store.Get()
	nowUnix := now.Unix()

	var evs []guardEvent
	for i := 0; i < guardEventDrainMax; i++ {
		select {
		case ev := <-g.events:
			evs = append(evs, ev)
		default:
			i = guardEventDrainMax
		}
	}
	snaps := g.snapshotPeers()

	g.expireBans(cfg, nowUnix)
	pending := g.analyze(cfg, snaps, evs, now, nowUnix)
	g.commit(cfg, pending, now, nowUnix)

	// 工程维护：到期封禁、历史落盘、旧证据清理。
	g.flushHistory(now, cfg)
	if now.Sub(g.lastPrune) >= guardPruneEvery {
		g.lastPrune = now
		g.prune(cfg, nowUnix)
	}
}

// snapshotPeers 在锁外采集在线 peer 的快照，避免持有 g.mu 调用内核接口。
func (g *guard) snapshotPeers() []guardPeerSnap {
	e := g.e
	if e == nil {
		return nil
	}
	e.mu.Lock()
	ms := make([]*managed, 0, len(e.managed))
	for _, m := range e.managed {
		ms = append(ms, m)
	}
	e.mu.Unlock()

	var out []guardPeerSnap
	for _, m := range ms {
		t := m.t
		if t == nil {
			continue
		}
		info := t.Info()
		if info == nil {
			continue
		}
		ih := strings.ToLower(t.InfoHash().HexString())
		name := t.Name()
		length := t.Length()
		numPieces := int(t.NumPieces())
		missing := t.BytesMissing()
		for _, pc := range t.PeerConns() {
			raw := string(pc.PeerID[:])
			if raw == g.selfRaw {
				continue
			}
			hexID := strings.ToLower(hex.EncodeToString(pc.PeerID[:]))
			if hexID == g.selfHex {
				continue
			}
			clientName, _ := pc.PeerClientName.Load().(string)
			ip, port := parsePeerAddr(pc.RemoteAddr)
			stats := pc.Stats()
			claims := pc.PeerPieces()
			hasWanted := false
			if missing > 0 && claims != nil && claims.GetCardinality() > 0 {
				checked := 0
				claims.Iterate(func(pi uint32) bool {
					checked++
					if int(pi) < numPieces && !t.Piece(int(pi)).State().Complete {
						hasWanted = true
						return false
					}
					return checked < 1024
				})
			}
			out = append(out, guardPeerSnap{
				pc:           pc,
				torrentID:    ih,
				torrentName:  name,
				length:       length,
				numPieces:    numPieces,
				rawPeerID:    raw,
				peerIDHex:    hexID,
				peerIDPrefix: peerIDPrefix(raw),
				clientName:   strings.TrimSpace(clientName),
				ip:           ip,
				port:         port,
				statsUpload:  stats.BytesWrittenData.Int64(),
				statsDown:    stats.BytesReadUsefulData.Int64(),
				claims:       claims,
				hasWanted:    hasWanted,
			})
		}
	}
	return out
}

// analyze 把事件与快照转换为证据（持有 g.mu 完成状态更新，不做落盘/关闭连接）。
func (g *guard) analyze(cfg config.Settings, snaps []guardPeerSnap, evs []guardEvent, now time.Time, nowUnix int64) []guardPendingEvidence {
	gcfg := cfg.Guard
	var pending []guardPendingEvidence
	var finished []config.GuardSession

	g.mu.Lock()

	// 1) 事件：协议异常与重复请求统计。
	for _, ev := range evs {
		st := g.sessions[ev.pc]
		if st == nil || st.ended {
			continue
		}
		if ev.kind == pp.Request || ev.kind == pp.Cancel {
			bad := ev.index < 0 || (st.NumPieces > 0 && ev.index >= st.NumPieces)
			if ev.kind == pp.Request && (ev.length <= 0 || ev.length > guardMaxRequestChunkLen) {
				bad = true
			}
			if bad {
				st.anomalies++
				continue
			}
		}
		if ev.kind != pp.Request {
			continue
		}
		st.requestSeen = true
		if !gcfg.Rules.DuplicatePieceRequest.Enabled || st.claims == nil {
			continue
		}
		if !st.claims.Contains(uint32(ev.index)) {
			continue
		}
		// 同一块在 1 秒内的重复请求视为重传/竞态，不计入异常。
		chunkKey := uint64(ev.index)<<32 | uint64(uint32(ev.begin))
		if last, ok := st.ownedChunkLast[chunkKey]; ok && ev.at-last <= 1 {
			continue
		}
		st.ownedChunkLast[chunkKey] = ev.at
		if st.ownedReqCount[ev.index] == 0 {
			st.ownedReqPieces = append(st.ownedReqPieces, ev.index)
		}
		st.ownedReqCount[ev.index]++
	}

	// 2) 快照：更新会话、流量、历史进度、再评估规则。
	for _, sn := range snaps {
		st := g.sessions[sn.pc]
		if st == nil {
			// 握手回调未到（极少见）：按首个快照补建会话。
			st = &guardSession{
				ID:             newGuardID(),
				pc:             sn.pc,
				ConnectedAt:    now,
				ownedReqCount:  map[int]int{},
				ownedReqLast:   map[int]int64{},
				ownedChunkLast: map[uint64]int64{},
				fired:          map[string]bool{},
			}
			st.PeerIDRaw = sn.rawPeerID
			st.PeerIDHex = sn.peerIDHex
			st.PeerIDPrefix = sn.peerIDPrefix
			g.sessions[sn.pc] = st
		}
		if st.ended {
			continue
		}
		st.TorrentID = sn.torrentID
		st.TorrentName = sn.torrentName
		st.Length = sn.length
		st.NumPieces = sn.numPieces
		st.ClientName = sn.clientName
		if sn.ip != "" {
			st.IP = sn.ip
		}
		if sn.port > 0 {
			st.Port = sn.port
		}
		// 流量增量（Stats 为单调累计；回退时以当前值为基线）
		dUp := sn.statsUpload - st.lastUpload
		if dUp < 0 {
			dUp = 0
		}
		st.lastUpload = sn.statsUpload
		dDown := sn.statsDown - st.lastDownload
		if dDown < 0 {
			dDown = 0
		}
		st.lastDownload = sn.statsDown
		st.uploaded += dUp
		st.downloaded += dDown

		// 关联身份（默认 peer_key = torrent + peer_id；无 PeerID 时用 ip_torrent）。
		idKey := "p:" + st.TorrentID + "|" + st.PeerIDHex
		if st.PeerIDHex == "" {
			idKey = "i:" + st.TorrentID + "|" + st.IP
		}
		st.identityKey = idKey
		id := g.identities[idKey]
		if id == nil {
			id = &guardIdentity{Key: idKey, TorrentID: st.TorrentID, PeerIDHex: st.PeerIDHex, IP: st.IP}
			g.identities[idKey] = id
		}
		id.IP = st.IP
		id.Uploaded += dUp
		id.Downloaded += dDown
		id.LastUpdate = nowUnix

		// 历史记录（按 Torrent + IP 聚合，用于重连回退与统计；不用于合并 NAT 流量计分）。
		h := g.historyForLocked(st.TorrentID, st.IP)
		prevPeerID := h.LastPeerID
		h.LastSeen = nowUnix
		h.LastPeerID = st.PeerIDHex
		if dUp > 0 || dDown > 0 {
			h.TotalUploadedBytes += dUp
			h.TotalDownloadedBytes += dDown
			g.historyDirty[h.HistoryKey] = true
		}

		if sn.claims != nil {
			st.claims = sn.claims
		}

		// 首次观察该会话：重连频率规则。
		if !st.introduced {
			st.introduced = true
			g.evalReconnectLocked(&gcfg, st, nowUnix, &pending)
		}

		// 进度回退（Piece 集合对比）：在把本次声明并入历史最大集合之前比较。
		histKey := h.HistoryKey
		bits := g.historyBits[histKey]
		if bits == nil {
			bits = roaring.New()
			g.historyBits[histKey] = bits
		}
		if st.claimsInit && st.claims != nil && !st.rewindChecked {
			st.rewindChecked = true
			g.evalRewindLocked(&gcfg, st, bits, histKey, prevPeerID, nowUnix, &pending)
		}
		// 维护本会话与历史的最大 Piece 集合。
		if st.claimsInit && st.claims != nil {
			if st.maxPieces == nil {
				st.maxPieces = roaring.New()
			}
			st.maxPieces.Or(st.claims)
			before := bits.GetCardinality()
			bits.Or(st.claims)
			if bits.GetCardinality() != before || len(h.MaxPieceSet) == 0 {
				if raw, err := bits.MarshalBinary(); err == nil && len(raw) > 0 {
					h.MaxPieceSet = raw
					g.historyDirty[histKey] = true
				}
			}
		}

		// 规则评估：已被有效封禁的会话不再重复产出证据。
		if activeBan := g.matchActiveBanLocked(st.TorrentID, st.IP, st.PeerIDHex, st.ID); activeBan != nil {
			continue
		}

		g.evalRulesLocked(&gcfg, st, id, sn, now, nowUnix, &pending)
	}

	// 3) 结束的会话：落盘记录并移出在线表。
	for pc, st := range g.sessions {
		if !st.ended {
			continue
		}
		if !st.EndedAt.IsZero() && now.Sub(st.EndedAt) < 0 {
			continue
		}
		riskScore := 0
		var rules []string
		if r := g.risks[st.identityKey]; r != nil {
			riskScore = r.Score
			rules = sortedRuleKeys(r.RuleScores)
		}
		rec := config.GuardSession{
			SessionID:       st.ID,
			TorrentID:       st.TorrentID,
			TorrentName:     st.TorrentName,
			PeerID:          st.PeerIDHex,
			ClientName:      st.ClientName,
			IP:              st.IP,
			Port:            st.Port,
			ConnectedAt:     st.ConnectedAt.Unix(),
			DisconnectedAt:  st.EndedAt.Unix(),
			UploadedBytes:   st.uploaded,
			DownloadedBytes: st.downloaded,
			FinalProgress:   sessionProgress(st),
			RiskScore:       riskScore,
			Rules:           rules,
		}
		if cfg.Guard.Storage.PersistPeerHistory && gcfg.Storage.EventRetentionDays > 0 {
			finished = append(finished, rec)
		}
		delete(g.sessions, pc)
	}
	g.mu.Unlock()

	// 会话记录在锁外落盘，避免 bbolt 写入阻塞内核回调。
	for _, rec := range finished {
		if err := g.store.SaveGuardSession(rec); err != nil {
			log.Printf("guard: save session: %v", err)
		}
	}
	return pending
}

func (g *guard) evalReconnectLocked(gcfg *config.Guard, st *guardSession, nowUnix int64, pending *[]guardPendingEvidence) {
	rule := gcfg.Rules.ReconnectAbuse
	if !rule.Enabled || st.IP == "" {
		return
	}
	key := st.TorrentID + "|" + st.IP
	cutoff := nowUnix - int64(rule.WindowSeconds)
	ts := g.connTimes[key]
	kept := ts[:0]
	for _, v := range ts {
		if v > cutoff {
			kept = append(kept, v)
		}
	}
	kept = append(kept, nowUnix)
	g.connTimes[key] = kept
	if len(kept) > rule.MaxReconnects && !st.fired["DET-006"] {
		st.fired["DET-006"] = true
		g.emitLocked(gcfg, st, "DET-006", config.GuardSeverityWeak, 20, false, map[string]any{
			"reconnects":    len(kept),
			"windowSeconds": rule.WindowSeconds,
			"identity":      key,
		}, nowUnix, pending)
	}
}

func (g *guard) evalRewindLocked(gcfg *config.Guard, st *guardSession, prev *roaring.Bitmap, historyKey, prevPeerID string, nowUnix int64, pending *[]guardPendingEvidence) {
	rule := gcfg.Rules.ProgressRewind
	if !rule.Enabled || st.fired["DET-003"] || prev == nil {
		return
	}
	// 关闭跨 PeerID 关联时，只与同一 PeerID 的历史进度比较，避免 NAT 下误伤。
	if !gcfg.Identity.CrossPeerIDCorrelation && prevPeerID != "" && st.PeerIDHex != "" && prevPeerID != st.PeerIDHex {
		return
	}
	prevCount := prev.GetCardinality()
	if prevCount < uint64(rule.MinPieceCount) {
		return
	}
	cur := st.claims
	if cur == nil {
		cur = roaring.New()
	}
	missing := prev.Clone()
	missing.AndNot(cur)
	missingCount := missing.GetCardinality()
	if prevCount == 0 {
		return
	}
	loss := float64(missingCount) / float64(prevCount)
	if loss < rule.MinLossRatio {
		return
	}
	st.fired["DET-003"] = true
	// 同一 Torrent + 同 IP 但不同 PeerID 只是中等偏低可信关联（例如 NAT 下
	// 其他用户）：激进模式先做短时隔离，不直接封禁，避免误封同 IP 的他人。
	crossPeer := prevPeerID != "" && st.PeerIDHex != "" && prevPeerID != st.PeerIDHex
	severity := config.GuardSeverityStrong
	strong := true
	if crossPeer {
		severity = config.GuardSeverityMedium
		strong = false
	}
	g.emitLocked(gcfg, st, "DET-003", severity, 45, strong, map[string]any{
		"previousPieces": prevCount,
		"currentPieces":  cur.GetCardinality(),
		"missingPieces":  missingCount,
		"lossRatio":      loss,
		"historyKey":     historyKey,
		"crossPeer":      crossPeer,
	}, nowUnix, pending)
}

func (g *guard) evalRulesLocked(gcfg *config.Guard, st *guardSession, id *guardIdentity, sn guardPeerSnap, now time.Time, nowUnix int64, pending *[]guardPendingEvidence) {
	// DET-001 超量下载：按 peer_key 身份累计实际发送成功的数据，不合并 NAT 下不同 PeerID。
	if ru := gcfg.Rules.ExcessiveUpload; ru.Enabled && st.Length > 0 && id.Uploaded > 0 {
		ratio := float64(id.Uploaded) / float64(st.Length)
		if id.Uploaded >= ru.MinBytes && ratio >= ru.RatioWarn {
			level := 1
			score := 50
			severity := config.GuardSeverityMedium
			strong := false
			if ratio >= ru.RatioSevere {
				level, score, severity, strong = 3, 85, config.GuardSeverityStrong, true
			} else if ratio >= ru.RatioBan {
				level, score, severity, strong = 2, 70, config.GuardSeverityStrong, true
			}
			if level > st.excessiveLevel {
				st.excessiveLevel = level
				g.emitLocked(gcfg, st, "DET-001", severity, score, strong, map[string]any{
					"ratio":         ratio,
					"uploadedBytes": id.Uploaded,
					"torrentSize":   st.Length,
					"level":         level,
				}, nowUnix, pending)
			}
		}
	}

	// DET-002 重复请求已声明拥有的 Piece。
	if rd := gcfg.Rules.DuplicatePieceRequest; rd.Enabled && !st.fired["DET-002"] {
		distinct := 0
		total := 0
		for _, idx := range st.ownedReqPieces {
			cnt := st.ownedReqCount[idx]
			if cnt >= rd.MinRepeatsPerPiece {
				distinct++
			}
			total += cnt
		}
		if distinct >= rd.MinUniquePieces && total > 0 {
			st.fired["DET-002"] = true
			pieces := make([]int, 0, len(st.ownedReqPieces))
			for _, idx := range st.ownedReqPieces {
				if st.ownedReqCount[idx] >= rd.MinRepeatsPerPiece {
					pieces = append(pieces, idx)
					if len(pieces) >= 50 {
						break
					}
				}
			}
			g.emitLocked(gcfg, st, "DET-002", config.GuardSeverityStrong, 50, true, map[string]any{
				"uniquePieces":       distinct,
				"repeatedRequests":   total,
				"pieceIndexes":       pieces,
				"minRepeatsPerPiece": rd.MinRepeatsPerPiece,
			}, nowUnix, pending)
		}
	}

	// DET-004 进度滞后：引擎不暴露逐块成功发送事件，能力标记 unsupported，不生成证据。

	// DET-005 持续只下不上：观测时长 + 实际下载量（本节点发给对方）+ 上传机会 + 对方有我们需要的数据。
	if ui := gcfg.Rules.UploadImbalance; ui.Enabled && !st.fired["DET-005"] {
		age := now.Sub(st.ConnectedAt).Seconds()
		if age >= float64(ui.MinObservationSeconds) && st.uploaded >= ui.MinDownloadBytes &&
			st.downloaded*50 < st.uploaded && sn.hasWanted && (!ui.RequireUploadOpportunity || st.requestSeen) {
			st.fired["DET-005"] = true
			g.emitLocked(gcfg, st, "DET-005", config.GuardSeverityMedium, 40, false, map[string]any{
				"observedSeconds":   age,
				"uploadedBytes":     st.uploaded,
				"downloadedBytes":   st.downloaded,
				"peerHasWanted":     sn.hasWanted,
				"uploadOpportunity": st.requestSeen,
			}, nowUnix, pending)
		}
	}

	// DET-007 客户端指纹矛盾。
	if cf := gcfg.Rules.ClientFingerprint; cf.Enabled && !st.fired["DET-007"] {
		if expected, mismatch := fingerprintMismatch(st.PeerIDPrefix, st.ClientName); mismatch {
			st.fired["DET-007"] = true
			strong := cf.BanOnMismatchAlone
			g.emitLocked(gcfg, st, "DET-007", config.GuardSeverityWeak, 10, strong, map[string]any{
				"peerIdPrefix": st.PeerIDPrefix,
				"clientName":   st.ClientName,
				"expected":     expected,
			}, nowUnix, pending)
		}
	}

	// DET-008 已知恶意指纹。
	if km := gcfg.Rules.KnownMalicious; km.Enabled && !st.fired["DET-008"] && len(gcfg.MaliciousFingerprints) > 0 {
		needle := strings.ToLower(st.ClientName + " " + st.PeerIDRaw + " " + st.PeerIDHex)
		for _, pat := range gcfg.MaliciousFingerprints {
			if pat != "" && strings.Contains(needle, pat) {
				st.fired["DET-008"] = true
				g.emitLocked(gcfg, st, "DET-008", config.GuardSeverityStrong, 70, true, map[string]any{
					"pattern":      pat,
					"clientName":   st.ClientName,
					"peerIdPrefix": st.PeerIDPrefix,
				}, nowUnix, pending)
				break
			}
		}
	}

	// DET-010 协议异常。
	if pa := gcfg.Rules.ProtocolAnomaly; pa.Enabled && st.anomalies > 0 {
		level := 1
		score := 40
		severity := config.GuardSeverityMedium
		strong := false
		if st.anomalies >= 2 {
			level, score, severity, strong = 2, 70, config.GuardSeverityStrong, true
		}
		if level > st.anomalyLevel {
			st.anomalyLevel = level
			g.emitLocked(gcfg, st, "DET-010", severity, score, strong, map[string]any{
				"anomalies": st.anomalies,
				"numPieces": st.NumPieces,
			}, nowUnix, pending)
		}
	}
}

func (g *guard) emitLocked(gcfg *config.Guard, st *guardSession, ruleID, severity string, score int, strong bool, details map[string]any, nowUnix int64, pending *[]guardPendingEvidence) {
	ev := config.GuardEvidence{
		SessionID:   st.ID,
		TorrentID:   st.TorrentID,
		TorrentName: st.TorrentName,
		IP:          st.IP,
		Port:        st.Port,
		PeerID:      st.PeerIDHex,
		ClientName:  st.ClientName,
		RuleID:      ruleID,
		Severity:    severity,
		Score:       score,
		Details:     details,
		RuleVersion: guardRuleVersion,
	}
	*pending = append(*pending, guardPendingEvidence{
		ev:          ev,
		identityKey: st.identityKey,
		strong:      strong,
		score:       score,
	})
	// 风险分：同一规则取最高分，不重复累加。
	if st.identityKey != "" {
		r := g.risks[st.identityKey]
		if r == nil {
			r = &guardRisk{RuleScores: map[string]int{}}
			g.risks[st.identityKey] = r
		}
		if score > r.RuleScores[ruleID] {
			r.RuleScores[ruleID] = score
		}
		r.Score = 0
		for _, v := range r.RuleScores {
			r.Score += v
		}
		r.UpdatedAt = nowUnix
	}
}

// --- 落盘、策略与执行 ---

type guardIdentityDecision struct {
	identityKey string
	strong      bool
	ruleID      string
	bestScore   int
	evidenceIDs []string
	session     guardSession
}

func (g *guard) commit(cfg config.Settings, pending []guardPendingEvidence, now time.Time, nowUnix int64) {
	gcfg := cfg.Guard
	mode := gcfg.EffectiveMode(nowUnix)

	// 1) 证据必须先落盘；观察模式也记录，但不处罚。
	decisions := map[string]*guardIdentityDecision{}
	order := []string{}
	for _, pe := range pending {
		ev := pe.ev
		ev.ID = newGuardID()
		ev.CreatedAt = nowUnix
		ev.RuleVersion = guardRuleVersion
		if err := g.store.SaveGuardEvidence(ev); err != nil {
			log.Printf("guard: persist evidence failed (rule %s): %v", ev.RuleID, err)
			// 数据库写入失败：不得向 UI 显示处罚成功，直接跳过该证据的动作。
			continue
		}
		g.mu.Lock()
		g.ruleHits[ev.RuleID]++
		stCopy := guardSession{}
		if st := g.sessionsByIDLocked(ev.SessionID); st != nil {
			stCopy = *st
		} else {
			// 会话可能已结束：动作仍可按证据内身份信息执行。
			stCopy.TorrentID = ev.TorrentID
			stCopy.TorrentName = ev.TorrentName
			stCopy.IP = ev.IP
			stCopy.Port = ev.Port
			stCopy.PeerIDHex = ev.PeerID
			stCopy.ClientName = ev.ClientName
		}
		g.mu.Unlock()

		d := decisions[pe.identityKey]
		if d == nil {
			d = &guardIdentityDecision{identityKey: pe.identityKey, session: stCopy}
			decisions[pe.identityKey] = d
			order = append(order, pe.identityKey)
		}
		d.evidenceIDs = append(d.evidenceIDs, ev.ID)
		if pe.strong {
			d.strong = true
		}
		if pe.score > d.bestScore {
			d.bestScore = pe.score
			d.ruleID = ev.RuleID
		}
	}

	if mode != "observe" && mode != "disabled" {
		// 2) 每个身份每轮只做一个策略决定。
		for _, key := range order {
			d := decisions[key]
			g.mu.Lock()
			riskScore := 0
			if r := g.risks[key]; r != nil {
				riskScore = r.Score
			}
			g.mu.Unlock()

			if gcfg.Protection.WhitelistEnabled && whitelistMatch(gcfg.Whitelist, d.session.IP, d.session.PeerIDHex, d.session.PeerIDPrefix, d.session.PeerIDRaw, d.session.ClientName) {
				continue
			}
			action := decideGuardAction(mode, d.strong, riskScore)
			if action == "" {
				continue
			}
			g.applyAction(cfg, d, action, riskScore, now, nowUnix)
		}
	}

	// 3) 观察模式（含首次观察期）：每个 Peer 身份累计最多下载 ObserveAllowBytes，
	//    超过后立即断开并不再放行，避免观察期变成无限放行吸血。
	if mode == config.GuardModeObserve && gcfg.Enabled && gcfg.ObserveAllowBytes > 0 {
		g.enforceObserveAllowance(gcfg)
	}

	// 4) 已有的有效封禁持续执行（观察模式下只豁免自动封禁，人工封禁仍生效）。
	g.closeBannedSessions()
}

// enforceObserveAllowance 关闭观察模式下累计接收数据超过上限的 Peer 连接。
func (g *guard) enforceObserveAllowance(gcfg config.Guard) {
	limit := gcfg.ObserveAllowBytes
	if limit <= 0 {
		return
	}
	g.mu.Lock()
	var pcs []*torrent.PeerConn
	for _, st := range g.sessions {
		if st.ended || g.isSelfPeer(st.PeerIDHex) {
			continue
		}
		if gcfg.Protection.WhitelistEnabled && whitelistMatch(gcfg.Whitelist, st.IP, st.PeerIDHex, st.PeerIDPrefix, st.PeerIDRaw, st.ClientName) {
			continue
		}
		id := g.identities[st.identityKey]
		if id == nil || id.Uploaded <= limit {
			continue
		}
		if !st.fired["OBSERVE_CAP"] {
			st.fired["OBSERVE_CAP"] = true
			log.Printf("guard: observe allowance exceeded (%d > %d bytes), closing peer %s ip=%s torrent=%s",
				id.Uploaded, limit, st.PeerIDPrefix, st.IP, st.TorrentID)
		}
		if st.pc != nil {
			pcs = append(pcs, st.pc)
		}
	}
	g.mu.Unlock()
	for _, pc := range pcs {
		_ = pc.Close()
	}
}

func (g *guard) sessionsByIDLocked(id string) *guardSession {
	for _, st := range g.sessions {
		if st.ID == id && !st.ended {
			return st
		}
	}
	return nil
}

func decideGuardAction(mode string, strong bool, score int) string {
	switch mode {
	case config.GuardModeStrict:
		if strong {
			return "ban"
		}
		return ""
	case config.GuardModeAggressive:
		if strong || score >= 60 {
			return "ban"
		}
		if score >= 40 {
			return "choke"
		}
		if score >= 20 {
			return "throttle"
		}
		return ""
	}
	return ""
}

func (g *guard) applyAction(cfg config.Settings, d *guardIdentityDecision, action string, riskScore int, now time.Time, nowUnix int64) {
	gcfg := cfg.Guard
	st := d.session
	if g.isSelfPeer(st.PeerIDHex) {
		return
	}

	var targetType, targetValue, torrentID, torrentName string
	var durationSec int64
	strike := 0
	reason := ""
	switch action {
	case "ban":
		if st.PeerIDHex == "" && st.IP == "" {
			return
		}
		targetType = config.GuardTargetIPTorrent
		targetValue = st.IP
		if !gcfg.Identity.CrossPeerIDCorrelation || st.IP == "" {
			targetType = config.GuardTargetPeerKey
			targetValue = st.PeerIDHex
		}
		if targetValue == "" {
			targetType = config.GuardTargetIPTorrent
			targetValue = st.IP
		}
		torrentID = st.TorrentID
		torrentName = st.TorrentName
		if gcfg.EffectiveMode(nowUnix) == config.GuardModeStrict {
			durationSec = 3600
		} else {
			strike = g.nextStrikeLocked(targetType, torrentID, targetValue, nowUnix)
			durationSec = int64(guardBanDurationHours(gcfg.Actions, strike)) * 3600
		}
		reason = fmt.Sprintf("%s (risk score %d)", d.ruleID, riskScore)
	case "choke":
		targetType = config.GuardTargetIPTorrent
		targetValue = st.IP
		if targetValue == "" {
			targetType = config.GuardTargetPeerKey
			targetValue = st.PeerIDHex
		}
		durationSec = 600
		reason = fmt.Sprintf("choke/isolation %s (risk score %d)", d.ruleID, riskScore)
	case "throttle":
		targetType = config.GuardTargetPeerKey
		targetValue = st.PeerIDHex
		if targetValue == "" {
			targetType = config.GuardTargetIPTorrent
			targetValue = st.IP
		}
		durationSec = 60
		reason = fmt.Sprintf("throttle/isolation %s (risk score %d)", d.ruleID, riskScore)
	default:
		return
	}
	if targetType == config.GuardTargetPeerKey && strings.EqualFold(targetValue, g.selfHex) {
		return
	}
	if targetType == config.GuardTargetIPTorrent && targetValue == "" {
		return
	}
	if targetType == config.GuardTargetPeerKey && targetValue == "" {
		return
	}

	// 同一目标已有有效封禁：延长到更晚的到期时间，不重复创建。
	g.mu.Lock()
	var existing *config.GuardBan
	for _, b := range g.bans {
		if b.Status != config.GuardBanActive {
			continue
		}
		if b.TargetType == targetType && b.TargetValue == targetValue && b.TorrentID == torrentID {
			existing = b
			break
		}
	}
	if existing != nil {
		newExp := nowUnix + durationSec
		if existing.IsPermanent || existing.ExpiresAt == 0 || newExp > existing.ExpiresAt {
			if !existing.IsPermanent {
				existing.ExpiresAt = newExp
			}
		}
		if len(existing.EvidenceIDs) == 0 || existing.EvidenceIDs[len(existing.EvidenceIDs)-1] != d.evidenceIDs[len(d.evidenceIDs)-1] {
			existing.EvidenceIDs = appendUniqueStrings(existing.EvidenceIDs, d.evidenceIDs...)
		}
		updated := *existing
		g.mu.Unlock()
		if err := g.store.SaveGuardBan(updated); err != nil {
			log.Printf("guard: update ban: %v", err)
		}
		g.closeBannedSessions()
		return
	}
	g.mu.Unlock()

	ban := config.GuardBan{
		ID:           newGuardID(),
		TorrentID:    torrentID,
		TorrentName:  torrentName,
		TargetType:   targetType,
		TargetValue:  targetValue,
		Reason:       reason,
		RuleID:       d.ruleID,
		EvidenceIDs:  append([]string(nil), d.evidenceIDs...),
		CreatedAt:    nowUnix,
		ExpiresAt:    nowUnix + durationSec,
		Source:       config.GuardSourceAuto,
		Status:       config.GuardBanActive,
		Strike:       strike,
		PeerIDPrefix: st.PeerIDPrefix,
	}
	if durationSec <= 0 {
		ban.IsPermanent = true
		ban.ExpiresAt = 0
	}
	// 先落盘处罚记录，再执行（执行结果单独回写）。
	if err := g.store.SaveGuardBan(ban); err != nil {
		log.Printf("guard: persist ban failed, not enforcing: %v", err)
		return
	}
	g.mu.Lock()
	b := ban
	g.bans[ban.ID] = &b
	if targetType == config.GuardTargetNetworkPrefix {
		g.refreshCIDRLocked()
	}
	g.mu.Unlock()

	// 执行：立即断开命中连接；网络前缀封禁同时挂到 IPBlocklist（g.cidr）。
	closed, execErr := g.closeSessionsMatchingBan(&b)
	if targetType == config.GuardTargetNetworkPrefix {
		g.refreshCIDR()
	}
	g.mu.Lock()
	if cur := g.bans[ban.ID]; cur != nil {
		cur.Executed = execErr == nil
		if execErr != nil {
			cur.ExecutionError = execErr.Error()
		}
		if closed > 0 {
			cur.Executed = true
		}
	}
	final := *g.bans[ban.ID]
	g.mu.Unlock()
	if err := g.store.SaveGuardBan(final); err != nil {
		log.Printf("guard: save ban execution result: %v", err)
	}
	log.Printf("guard: %s ban %s target=%s:%s torrent=%s rule=%s score=%d duration=%ds strike=%d evidence=%v",
		ban.Source, ban.ID, ban.TargetType, ban.TargetValue, ban.TorrentID, d.ruleID, riskScore, durationSec, strike, ban.EvidenceIDs)
}

func (g *guard) isSelfPeer(peerIDHex string) bool {
	return peerIDHex != "" && strings.EqualFold(peerIDHex, g.selfHex)
}

func (g *guard) nextStrikeLocked(targetType, torrentID, targetValue string, nowUnix int64) int {
	cutoff := nowUnix - guardBannedHistoryWindow
	n := 0
	for _, b := range g.bans {
		if b.Source != config.GuardSourceAuto {
			continue
		}
		if b.TargetType != targetType || b.TargetValue != targetValue || b.TorrentID != torrentID {
			continue
		}
		if b.CreatedAt >= cutoff {
			n++
		}
	}
	return n + 1
}

func guardBanDurationHours(a config.GuardActions, strike int) int {
	if strike < 1 {
		strike = 1
	}
	if strike >= a.LongTermAfterStrikes {
		if a.LongTermHours > 0 {
			return a.LongTermHours
		}
		return 0 // 永久
	}
	idx := strike - 1
	if idx >= len(a.BanHours) {
		idx = len(a.BanHours) - 1
	}
	if idx < 0 || len(a.BanHours) == 0 {
		return 1
	}
	return a.BanHours[idx]
}

// matchActiveBanLocked 返回命中该连接的有效封禁（调用方持有 g.mu）。
func (g *guard) matchActiveBanLocked(torrentID, ip, peerIDHex, sessionID string) *config.GuardBan {
	for _, b := range g.bans {
		if b.Status != config.GuardBanActive {
			continue
		}
		if b.ExpiresAt > 0 && time.Now().Unix() >= b.ExpiresAt {
			continue
		}
		if banMatches(b, torrentID, ip, peerIDHex, sessionID) {
			return b
		}
	}
	return nil
}

// matchBanForEnforceLocked 返回命中且允许执行的封禁；autoAllowed=false 时忽略自动封禁。
func (g *guard) matchBanForEnforceLocked(torrentID, ip, peerIDHex, sessionID string, autoAllowed bool) *config.GuardBan {
	now := time.Now().Unix()
	for _, b := range g.bans {
		if b.Status != config.GuardBanActive {
			continue
		}
		if b.ExpiresAt > 0 && now >= b.ExpiresAt {
			continue
		}
		if b.Source == config.GuardSourceAuto && !autoAllowed {
			continue
		}
		if banMatches(b, torrentID, ip, peerIDHex, sessionID) {
			return b
		}
	}
	return nil
}

func (g *guard) closeSessionsMatchingBan(ban *config.GuardBan) (closed int, execErr error) {
	g.mu.Lock()
	var pcs []*torrent.PeerConn
	for _, st := range g.sessions {
		if st.ended || g.isSelfPeer(st.PeerIDHex) {
			continue
		}
		if st.PeerIDHex != "" && st.PeerIDHex == g.selfHex {
			continue
		}
		if banMatches(ban, st.TorrentID, st.IP, st.PeerIDHex, st.ID) {
			pcs = append(pcs, st.pc)
		}
	}
	g.mu.Unlock()
	for _, pc := range pcs {
		if err := pc.Close(); err != nil {
			execErr = err
		} else {
			closed++
		}
	}
	return closed, execErr
}

// closeBannedSessions 周期性把仍在线且命中有效封禁的连接断开。
// 观察模式/停用状态下不再执行自动封禁（人工封禁仍然有效）。
func (g *guard) closeBannedSessions() {
	cfg := g.store.Get()
	eff := cfg.Guard.EffectiveMode(time.Now().Unix())
	autoAllowed := eff == config.GuardModeAggressive || eff == config.GuardModeStrict
	g.mu.Lock()
	var pcs []*torrent.PeerConn
	for _, st := range g.sessions {
		if st.ended || g.isSelfPeer(st.PeerIDHex) {
			continue
		}
		b := g.matchBanForEnforceLocked(st.TorrentID, st.IP, st.PeerIDHex, st.ID, autoAllowed)
		if b == nil {
			continue
		}
		pcs = append(pcs, st.pc)
	}
	g.mu.Unlock()
	for _, pc := range pcs {
		_ = pc.Close()
	}
}

// --- 工具函数 ---

func (g *guard) historyForLocked(torrentID, ip string) *config.GuardHistory {
	key := torrentID + "|" + ip
	h := g.history[key]
	if h == nil {
		h = &config.GuardHistory{HistoryKey: key, TorrentID: torrentID, IP: ip}
		g.history[key] = h
		g.historyBits[key] = roaring.New()
	}
	return h
}

func decodeBitmap(b []byte) (*roaring.Bitmap, bool) {
	if len(b) == 0 {
		return nil, false
	}
	bm := roaring.New()
	if err := bm.UnmarshalBinary(b); err != nil {
		return nil, false
	}
	return bm, true
}

func decodeOrNew(b []byte) *roaring.Bitmap {
	if bm, ok := decodeBitmap(b); ok {
		return bm
	}
	return roaring.New()
}

func sessionProgress(st *guardSession) float64 {
	if st.claims == nil || st.NumPieces <= 0 {
		return 0
	}
	return float64(st.claims.GetCardinality()) / float64(st.NumPieces)
}

func sortedRuleKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func appendUniqueStrings(dst []string, vals ...string) []string {
	for _, v := range vals {
		if v == "" {
			continue
		}
		found := false
		for _, x := range dst {
			if x == v {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, v)
		}
	}
	return dst
}

var guardFingerprintHints = []struct {
	prefix string
	hint   string
}{
	{"-qB", "qbittorrent"},
	{"-TR", "transmission"},
	{"-UT", "utorrent"},
	{"-DE", "deluge"},
	{"-GO", "gopeed"},
	{"-BC", "bitcomet"},
	{"-FD", "freedownloadmanager"},
	{"-TT", "tixati"},
	{"-XL", "xunlei"},
}

// fingerprintMismatch 检查 PeerID 的 Azureus 风格前缀与客户端名是否明显矛盾。
func fingerprintMismatch(prefix, clientName string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(clientName))
	prefix = strings.TrimSpace(prefix)
	if name == "" || prefix == "" {
		return "", false
	}
	if hint, ok := guardHintForPrefix(prefix); ok {
		if !strings.Contains(name, hint) {
			return hint, true
		}
		return "", false
	}
	// 反向：客户端名自称某客户端，但 PeerID 是另一个已知客户端前缀。
	for _, h := range guardFingerprintHints {
		if strings.Contains(name, h.hint) && strings.HasPrefix(strings.ToLower(prefix), strings.ToLower(h.prefix)) &&
			!strings.HasPrefix(prefix, h.prefix) {
			return h.prefix, true
		}
	}
	return "", false
}

func guardHintForPrefix(prefix string) (string, bool) {
	for _, h := range guardFingerprintHints {
		if strings.HasPrefix(prefix, h.prefix) {
			return h.hint, true
		}
	}
	return "", false
}

// whitelistMatch 检查 IP/CIDR 或客户端名/PeerID 子串白名单。
func whitelistMatch(entries []string, ip, peerIDHex, peerIDPrefix, peerIDRaw, clientName string) bool {
	if len(entries) == 0 {
		return false
	}
	needle := strings.ToLower(clientName + " " + peerIDHex + " " + peerIDPrefix + " " + peerIDRaw)
	for _, raw := range entries {
		e := strings.TrimSpace(raw)
		if e == "" {
			continue
		}
		if strings.Contains(e, "/") {
			if ipInCIDR(ip, e) {
				return true
			}
			continue
		}
		if net.ParseIP(e) != nil {
			if ip != "" && normalizeIP(e) == ip {
				return true
			}
			continue
		}
		if strings.Contains(needle, strings.ToLower(e)) {
			return true
		}
	}
	return false
}

func ipInCIDR(ipStr, cidr string) bool {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	if ip == nil {
		return false
	}
	c := strings.TrimSpace(cidr)
	if !strings.Contains(c, "/") {
		if p := net.ParseIP(c); p != nil {
			return p.Equal(ip)
		}
		return false
	}
	_, n, err := net.ParseCIDR(c)
	if err != nil || n == nil {
		return false
	}
	return n.Contains(ip)
}

func banMatches(b *config.GuardBan, torrentID, ip, peerIDHex, sessionID string) bool {
	if b == nil || b.Status != config.GuardBanActive {
		return false
	}
	switch b.TargetType {
	case config.GuardTargetSession:
		return sessionID != "" && b.TargetValue == sessionID
	case config.GuardTargetPeerKey:
		return strings.EqualFold(b.TorrentID, torrentID) && peerIDHex != "" && strings.EqualFold(b.TargetValue, peerIDHex)
	case config.GuardTargetIPTorrent:
		return strings.EqualFold(b.TorrentID, torrentID) && ip != "" && b.TargetValue == ip
	case config.GuardTargetNetworkPrefix:
		return ipInCIDR(ip, b.TargetValue)
	}
	return false
}

// --- 网络前缀封禁列表（实现 iplist.Ranger，挂到 ClientConfig.IPBlocklist） ---

type guardCIDR struct {
	net *net.IPNet
	rng iplist.Range
}

type guardRangeList struct {
	mu     sync.RWMutex
	ranges map[string]guardCIDR
}

func newGuardRangeList() *guardRangeList {
	return &guardRangeList{ranges: map[string]guardCIDR{}}
}

func parseGuardCIDR(raw string) (string, guardCIDR, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", guardCIDR{}, false
	}
	var ipnet *net.IPNet
	if strings.Contains(raw, "/") {
		_, n, err := net.ParseCIDR(raw)
		if err != nil || n == nil {
			return "", guardCIDR{}, false
		}
		ipnet = n
	} else {
		ip := net.ParseIP(raw)
		if ip == nil {
			return "", guardCIDR{}, false
		}
		if v4 := ip.To4(); v4 != nil {
			ipnet = &net.IPNet{IP: v4, Mask: net.CIDRMask(32, 32)}
		} else {
			ipnet = &net.IPNet{IP: ip.To16(), Mask: net.CIDRMask(128, 128)}
		}
	}
	first := ipnet.IP.Mask(ipnet.Mask)
	last := make(net.IP, len(first))
	copy(last, first)
	for i := range last {
		last[i] |= ^ipnet.Mask[i]
	}
	key := ipnet.String()
	rng := iplist.Range{First: first, Last: last, Description: "guard ban " + key}
	return key, guardCIDR{net: ipnet, rng: rng}, true
}

func (l *guardRangeList) setAllFromLocked(bans map[string]*config.GuardBan) {
	next := map[string]guardCIDR{}
	for _, b := range bans {
		if b.Status != config.GuardBanActive || b.TargetType != config.GuardTargetNetworkPrefix {
			continue
		}
		if key, c, ok := parseGuardCIDR(b.TargetValue); ok {
			next[key] = c
		}
	}
	l.mu.Lock()
	l.ranges = next
	l.mu.Unlock()
}

func (l *guardRangeList) Lookup(ip net.IP) (iplist.Range, bool) {
	if ip == nil {
		return iplist.Range{}, false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	for _, c := range l.ranges {
		if c.net.Contains(ip) {
			return c.rng, true
		}
	}
	return iplist.Range{}, false
}

func (l *guardRangeList) NumRanges() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.ranges)
}

// refreshCIDRLocked 依据当前 bans 重建 CIDR 封禁表（调用方持有 g.mu）。
func (g *guard) refreshCIDRLocked() {
	g.cidr.setAllFromLocked(g.bans)
}

func (g *guard) refreshCIDR() {
	g.mu.Lock()
	g.refreshCIDRLocked()
	g.mu.Unlock()
}

// chainedBlocklist 把客户端黑名单封禁（e.bans）与 Guard 的 CIDR 封禁合并给内核。
type chainedBlocklist struct {
	lists []iplist.Ranger
}

func newChainedBlocklist(bans *ipBanList, cidr *guardRangeList) chainedBlocklist {
	return chainedBlocklist{lists: []iplist.Ranger{bans, cidr}}
}

func (c chainedBlocklist) Lookup(ip net.IP) (iplist.Range, bool) {
	for _, l := range c.lists {
		if l == nil {
			continue
		}
		if r, ok := l.Lookup(ip); ok {
			return r, true
		}
	}
	return iplist.Range{}, false
}

func (c chainedBlocklist) NumRanges() int {
	n := 0
	for _, l := range c.lists {
		if l != nil {
			n += l.NumRanges()
		}
	}
	return n
}

// --- 维护：到期解封、历史落盘、清理 ---

func (g *guard) expireBans(cfg config.Settings, nowUnix int64) {
	if !cfg.Guard.Actions.AutoUnban {
		return
	}
	var expired []config.GuardBan
	g.mu.Lock()
	for _, b := range g.bans {
		if b.Status != config.GuardBanActive || b.IsPermanent || b.ExpiresAt <= 0 {
			continue
		}
		if nowUnix >= b.ExpiresAt {
			b.Status = config.GuardBanExpired
			b.ReleasedAt = nowUnix
			b.ReleasedBy = "auto"
			expired = append(expired, *b)
		}
	}
	if len(expired) > 0 {
		g.refreshCIDRLocked()
	}
	g.mu.Unlock()
	for _, b := range expired {
		if err := g.store.SaveGuardBan(b); err != nil {
			log.Printf("guard: persist expired ban: %v", err)
		}
	}
}

func (g *guard) flushHistory(now time.Time, cfg config.Settings) {
	if now.Sub(g.lastHistoryFlush) < guardHistoryFlushEvery {
		return
	}
	g.lastHistoryFlush = now
	g.mu.Lock()
	if !cfg.Guard.Storage.PersistPeerHistory {
		g.historyDirty = map[string]bool{}
		g.mu.Unlock()
		return
	}
	type kv struct {
		key string
		h   config.GuardHistory
	}
	var out []kv
	for key := range g.historyDirty {
		if h := g.history[key]; h != nil {
			out = append(out, kv{key: key, h: *h})
		}
		delete(g.historyDirty, key)
	}
	g.mu.Unlock()
	for _, item := range out {
		if err := g.store.SaveGuardHistory(item.h); err != nil {
			log.Printf("guard: save history: %v", err)
		}
	}
}

func (g *guard) prune(cfg config.Settings, nowUnix int64) {
	g.mu.Lock()
	// 识别在线身份，避免清理正在使用的风险项。
	active := map[string]bool{}
	for _, st := range g.sessions {
		if !st.ended {
			active[st.identityKey] = true
		}
	}
	for k, r := range g.risks {
		if !active[k] && nowUnix-r.UpdatedAt > guardRiskTTL {
			delete(g.risks, k)
		}
	}
	observeMode := cfg.Guard.EffectiveMode(nowUnix) == config.GuardModeObserve
	for k, id := range g.identities {
		if !active[k] && nowUnix-id.LastUpdate > guardRiskTTL {
			// 观察模式下保留已超流量上限的身份，保证重连后仍立即被拒绝。
			if observeMode && id.Uploaded > cfg.Guard.ObserveAllowBytes {
				continue
			}
			delete(g.identities, k)
		}
	}
	// 清理重连窗口中的超龄键。
	for key, ts := range g.connTimes {
		if len(ts) == 0 || ts[len(ts)-1] < nowUnix-86400 {
			delete(g.connTimes, key)
		}
	}
	bans := make([]config.GuardBan, 0, len(g.bans))
	for _, b := range g.bans {
		bans = append(bans, *b)
	}
	g.mu.Unlock()

	// 只清理非常旧的终态封禁记录，保留审计。
	if len(bans) > 5000 {
		sort.Slice(bans, func(i, j int) bool { return bans[i].CreatedAt < bans[j].CreatedAt })
		cut := len(bans) - 5000
		for i := 0; i < cut; i++ {
			if bans[i].Status == config.GuardBanActive {
				continue
			}
			g.mu.Lock()
			delete(g.bans, bans[i].ID)
			g.mu.Unlock()
		}
	}
	days := cfg.Guard.Storage.EventRetentionDays
	cutoff := nowUnix - int64(days)*86400
	if err := g.store.PruneGuardEvidence(cutoff, guardEvidenceMax); err != nil {
		log.Printf("guard: prune evidence: %v", err)
	}
}

// recordBlacklistHit 记录 DET-009（用户客户端黑名单命中）证据；真正的断开与
// 全局 IP 封禁仍由 blacklist.go 的 enforcer 执行，这里只做审计与状态统计。
func (g *guard) recordBlacklistHit(pc *torrent.PeerConn, torrentID, torrentName string, ip net.IP, clientName, pattern string) {
	ipStr := ""
	if ip != nil {
		ipStr = normalizeIP(ip.String())
	}
	ev := config.GuardEvidence{
		ID:          newGuardID(),
		TorrentID:   strings.ToLower(torrentID),
		TorrentName: torrentName,
		IP:          ipStr,
		ClientName:  strings.TrimSpace(clientName),
		RuleID:      "DET-009",
		Severity:    config.GuardSeverityStrong,
		Score:       80,
		Details:     map[string]any{"pattern": pattern},
		CreatedAt:   time.Now().Unix(),
		RuleVersion: guardRuleVersion,
	}
	g.mu.Lock()
	if st := g.sessions[pc]; st != nil {
		if st.fired["DET-009"] {
			g.mu.Unlock()
			return
		}
		st.fired["DET-009"] = true
		ev.SessionID = st.ID
		ev.PeerID = st.PeerIDHex
		ev.Port = st.Port
		if ev.ClientName == "" {
			ev.ClientName = st.ClientName
		}
	}
	g.mu.Unlock()
	if err := g.store.SaveGuardEvidence(ev); err != nil {
		log.Printf("guard: persist DET-009 evidence: %v", err)
		return
	}
	g.mu.Lock()
	g.ruleHits["DET-009"]++
	g.mu.Unlock()
}

// --- 对 API 暴露的方法 ---

func (e *Engine) GuardStatus() GuardStatus {
	g := e.guard
	cfg := e.store.Get()
	gcfg := cfg.Guard
	now := time.Now().Unix()
	eff := gcfg.EffectiveMode(now)
	firstUntil := int64(0)
	if gcfg.FirstRunAt > 0 && gcfg.FirstRunObserveHours > 0 {
		firstUntil = gcfg.FirstRunAt + int64(gcfg.FirstRunObserveHours)*3600
	}
	st := GuardStatus{
		Enabled:       gcfg.Enabled,
		Mode:          gcfg.Mode,
		EffectiveMode: eff,
		FirstRunUntil: firstUntil,
		Observing:     eff == config.GuardModeObserve && gcfg.Mode != config.GuardModeObserve && now < firstUntil,
		RuleHits:      map[string]int64{},
		Capabilities: map[string]string{
			"DET-001": "supported",
			"DET-002": "supported",
			"DET-003": "supported",
			"DET-004": "unsupported", // 引擎无逐块成功发送事件
			"DET-005": "supported",
			"DET-006": "supported",
			"DET-007": "supported",
			"DET-008": "supported",
			"DET-009": "supported",
			"DET-010": "supported",
		},
		WhitelistCount: len(gcfg.Whitelist),
		RecentActions:  []config.GuardBan{},
		DroppedEvents:  g.dropped.Load(),
	}
	g.mu.Lock()
	riskKeys := map[string]bool{}
	for _, s := range g.sessions {
		if s.ended {
			continue
		}
		st.OnlinePeers++
		if r := g.risks[s.identityKey]; r != nil && r.Score >= 20 {
			riskKeys[s.identityKey] = true
		}
	}
	st.RiskPeers = len(riskKeys)
	all := make([]config.GuardBan, 0, len(g.bans))
	for _, b := range g.bans {
		all = append(all, *b)
		if b.Status == config.GuardBanActive {
			st.ActiveBans++
		}
		if b.Source == config.GuardSourceAuto && b.CreatedAt >= now-86400 {
			st.AutoBansToday++
		}
		if b.ReleasedAt >= now-86400 && b.Status != config.GuardBanActive {
			st.RestoredToday++
		}
	}
	for k, v := range g.ruleHits {
		st.RuleHits[k] = v
	}
	g.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt > all[j].CreatedAt })
	if len(all) > 10 {
		all = all[:10]
	}
	st.RecentActions = all
	return st
}

func (e *Engine) GuardPeers() []GuardPeer {
	g := e.guard
	now := time.Now().Unix()
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]GuardPeer, 0, len(g.sessions))
	for _, s := range g.sessions {
		if s.ended {
			continue
		}
		p := GuardPeer{
			SessionID:       s.ID,
			TorrentID:       s.TorrentID,
			TorrentName:     s.TorrentName,
			IP:              s.IP,
			Port:            s.Port,
			PeerID:          s.PeerIDHex,
			PeerIDPrefix:    s.PeerIDPrefix,
			ClientName:      s.ClientName,
			ConnectedAt:     s.ConnectedAt.Unix(),
			DurationSec:     now - s.ConnectedAt.Unix(),
			UploadedBytes:   s.uploaded,
			DownloadedBytes: s.downloaded,
			Progress:        sessionProgress(s),
			Rules:           []string{},
			Status:          "ok",
		}
		if r := g.risks[s.identityKey]; r != nil {
			p.RiskScore = r.Score
			p.Rules = sortedRuleKeys(r.RuleScores)
		}
		if b := g.matchActiveBanLocked(s.TorrentID, s.IP, s.PeerIDHex, s.ID); b != nil {
			p.Status = "banned"
			p.ActiveBanID = b.ID
			p.BanExpiresAt = b.ExpiresAt
			p.BanReason = b.Reason
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RiskScore != out[j].RiskScore {
			return out[i].RiskScore > out[j].RiskScore
		}
		return out[i].ConnectedAt > out[j].ConnectedAt
	})
	return out
}

func (e *Engine) GuardEvidence(limit int) []config.GuardEvidence {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	list, err := e.store.GuardEvidenceList(limit)
	if err != nil {
		log.Printf("guard: load evidence: %v", err)
	}
	return list
}

// BlockedIPs 返回当前生效的 IP 封禁汇总：客户端黑名单运行时 IP 封禁 +
// Guard 的 ip_torrent 与 network_prefix 封禁。
func (e *Engine) BlockedIPs() []BlockedIP {
	now := time.Now().Unix()
	out := make([]BlockedIP, 0, 16)
	if e.bans != nil {
		for _, ip := range e.bans.list() {
			out = append(out, BlockedIP{
				Value:  ip,
				Kind:   "ip",
				Source: "clientBlacklist",
				Reason: "client blacklist",
			})
		}
	}
	g := e.guard
	if g == nil {
		return out
	}
	g.mu.Lock()
	for _, b := range g.bans {
		if b.Status != config.GuardBanActive {
			continue
		}
		if b.ExpiresAt > 0 && now >= b.ExpiresAt {
			continue
		}
		switch b.TargetType {
		case config.GuardTargetIPTorrent:
			out = append(out, BlockedIP{
				Value:     b.TargetValue,
				Kind:      "ip",
				Source:    b.Source,
				Reason:    b.Reason,
				TorrentID: b.TorrentID,
				BanID:     b.ID,
				ExpiresAt: b.ExpiresAt,
			})
		case config.GuardTargetNetworkPrefix:
			out = append(out, BlockedIP{
				Value:     b.TargetValue,
				Kind:      "cidr",
				Source:    b.Source,
				Reason:    b.Reason,
				TorrentID: b.TorrentID,
				BanID:     b.ID,
				ExpiresAt: b.ExpiresAt,
			})
		}
	}
	g.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Value != out[j].Value {
			return out[i].Value < out[j].Value
		}
		return out[i].Source < out[j].Source
	})
	return out
}

func (e *Engine) GuardBans() []config.GuardBan {
	list, err := e.store.GuardBans()
	if err != nil {
		log.Printf("guard: load bans: %v", err)
	}
	return list
}

func (e *Engine) GuardSessions(limit int) []config.GuardSession {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	list, err := e.store.GuardSessions(limit)
	if err != nil {
		log.Printf("guard: load sessions: %v", err)
	}
	return list
}

func (e *Engine) GuardConfig() config.Guard {
	return e.store.Get().Guard
}

func (e *Engine) SetGuardConfig(ng config.Guard) (config.Guard, error) {
	cfg := e.store.Get()
	cfg.Guard = ng
	if err := e.store.Put(cfg); err != nil {
		return config.Guard{}, err
	}
	e.guard.refreshCIDR()
	return e.store.Get().Guard, nil
}

func (e *Engine) SetGuardMode(mode string) (config.Guard, error) {
	switch mode {
	case config.GuardModeObserve, config.GuardModeAggressive, config.GuardModeStrict:
	default:
		return config.Guard{}, fmt.Errorf("invalid guard mode %q", mode)
	}
	cfg := e.store.Get()
	cfg.Guard.Mode = mode
	cfg.Guard.FirstRunAt = 0 // 用户明确切换模式即结束首次观察期
	if err := e.store.Put(cfg); err != nil {
		return config.Guard{}, err
	}
	return e.store.Get().Guard, nil
}

func (e *Engine) AddGuardWhitelist(entry string) ([]string, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return nil, fmt.Errorf("whitelist entry is empty")
	}
	cfg := e.store.Get()
	cfg.Guard.Whitelist = append(cfg.Guard.Whitelist, entry)
	if err := e.store.Put(cfg); err != nil {
		return nil, err
	}
	return e.store.Get().Guard.Whitelist, nil
}

func (e *Engine) RemoveGuardWhitelist(id string) ([]string, error) {
	cfg := e.store.Get()
	if idx, err := strconv.Atoi(id); err == nil && idx >= 0 && idx < len(cfg.Guard.Whitelist) {
		cfg.Guard.Whitelist = append(cfg.Guard.Whitelist[:idx], cfg.Guard.Whitelist[idx+1:]...)
	} else {
		next := make([]string, 0, len(cfg.Guard.Whitelist))
		for _, v := range cfg.Guard.Whitelist {
			if !strings.EqualFold(v, id) {
				next = append(next, v)
			}
		}
		cfg.Guard.Whitelist = next
	}
	if err := e.store.Put(cfg); err != nil {
		return nil, err
	}
	return e.store.Get().Guard.Whitelist, nil
}

func (e *Engine) AddGuardBan(in GuardBanInput) (config.GuardBan, error) {
	g := e.guard
	cfg := e.store.Get()
	now := time.Now().Unix()
	targetType := in.TargetType
	targetValue := strings.TrimSpace(in.TargetValue)
	torrentID := strings.TrimSpace(in.TorrentID)
	if targetType == "" {
		targetType = config.GuardTargetIPTorrent
	}
	switch targetType {
	case config.GuardTargetNetworkPrefix:
		key, _, ok := parseGuardCIDR(targetValue)
		if !ok {
			return config.GuardBan{}, fmt.Errorf("invalid IP/CIDR: %q", targetValue)
		}
		if cfg.Guard.Protection.CIDRBanRequiresConfirmation && !in.CIDRConfirmed {
			return config.GuardBan{}, fmt.Errorf("CIDR ban requires explicit confirmation")
		}
		targetValue = key
	case config.GuardTargetIPTorrent:
		if torrentID == "" {
			return config.GuardBan{}, fmt.Errorf("torrentId is required for ip_torrent ban")
		}
		if net.ParseIP(targetValue) == nil {
			return config.GuardBan{}, fmt.Errorf("invalid IP: %q", targetValue)
		}
		targetValue = normalizeIP(targetValue)
	case config.GuardTargetPeerKey:
		if torrentID == "" || targetValue == "" {
			return config.GuardBan{}, fmt.Errorf("torrentId and targetValue are required for peer_key ban")
		}
		targetValue = strings.ToLower(targetValue)
		if targetValue == g.selfHex {
			return config.GuardBan{}, fmt.Errorf("refusing to ban FluxTorrent itself")
		}
	case config.GuardTargetSession:
		if targetValue == "" {
			return config.GuardBan{}, fmt.Errorf("targetValue is required for session ban")
		}
	default:
		return config.GuardBan{}, fmt.Errorf("invalid targetType %q", targetType)
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "manual ban"
	}
	var expiresAt int64
	permanent := in.Permanent
	if !permanent {
		hours := in.Hours
		if hours <= 0 {
			hours = 24
		}
		expiresAt = now + int64(hours)*3600
	}
	ban := config.GuardBan{
		ID:          newGuardID(),
		TorrentID:   torrentID,
		TargetType:  targetType,
		TargetValue: targetValue,
		Reason:      reason,
		EvidenceIDs: []string{},
		CreatedAt:   now,
		ExpiresAt:   expiresAt,
		IsPermanent: permanent,
		Source:      config.GuardSourceManual,
		Status:      config.GuardBanActive,
	}
	if err := g.store.SaveGuardBan(ban); err != nil {
		return config.GuardBan{}, err
	}
	g.mu.Lock()
	b := ban
	g.bans[ban.ID] = &b
	if targetType == config.GuardTargetNetworkPrefix {
		g.refreshCIDRLocked()
	}
	g.mu.Unlock()

	closed, execErr := g.closeSessionsMatchingBan(&ban)
	if targetType == config.GuardTargetNetworkPrefix {
		g.refreshCIDR()
	}
	g.mu.Lock()
	if cur := g.bans[ban.ID]; cur != nil {
		cur.Executed = execErr == nil || closed > 0
		if execErr != nil {
			cur.ExecutionError = execErr.Error()
		}
		ban = *cur
	}
	g.mu.Unlock()
	if err := g.store.SaveGuardBan(ban); err != nil {
		log.Printf("guard: save manual ban execution result: %v", err)
	}
	return ban, nil
}

func (e *Engine) ReleaseGuardBan(id, by string) (config.GuardBan, error) {
	g := e.guard
	cfg := e.store.Get()
	if by == "" {
		by = "manual"
	}
	if by == "manual" && !cfg.Guard.Protection.AllowManualUnban {
		return config.GuardBan{}, fmt.Errorf("manual unban is disabled")
	}
	g.mu.Lock()
	b := g.bans[id]
	if b == nil {
		g.mu.Unlock()
		return config.GuardBan{}, fmt.Errorf("ban not found: %s", id)
	}
	if b.Status != config.GuardBanActive {
		out := *b
		g.mu.Unlock()
		return out, nil
	}
	b.Status = config.GuardBanReleased
	b.ReleasedAt = time.Now().Unix()
	b.ReleasedBy = by
	out := *b
	if b.TargetType == config.GuardTargetNetworkPrefix {
		g.refreshCIDRLocked()
	}
	g.mu.Unlock()
	if err := g.store.SaveGuardBan(out); err != nil {
		return config.GuardBan{}, err
	}
	if out.TargetType == config.GuardTargetNetworkPrefix {
		g.refreshCIDR()
	}
	return out, nil
}

func (e *Engine) RollbackGuardBans(ruleID string) int {
	g := e.guard
	now := time.Now().Unix()
	var changed []config.GuardBan
	g.mu.Lock()
	for _, b := range g.bans {
		if b.Status != config.GuardBanActive || b.Source != config.GuardSourceAuto {
			continue
		}
		if ruleID != "" && b.RuleID != ruleID {
			continue
		}
		b.Status = config.GuardBanRolledBack
		b.ReleasedAt = now
		b.ReleasedBy = "rollback"
		changed = append(changed, *b)
	}
	if len(changed) > 0 {
		// 回滚后清除内存风险分，避免同一批证据立即再次触发封禁。
		g.risks = map[string]*guardRisk{}
		g.refreshCIDRLocked()
	}
	g.mu.Unlock()
	for _, b := range changed {
		if err := g.store.SaveGuardBan(b); err != nil {
			log.Printf("guard: rollback ban %s: %v", b.ID, err)
		}
	}
	if len(changed) > 0 {
		g.refreshCIDR()
	}
	return len(changed)
}

// GuardBlocklist 返回给内核使用的组合 IPBlocklist（客户端黑名单 + Guard CIDR 封禁）。
func (e *Engine) GuardBlocklist() iplist.Ranger {
	return chainedBlocklist{lists: []iplist.Ranger{e.bans, e.guard.cidr}}
}
