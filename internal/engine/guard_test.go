package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RoaringBitmap/roaring/v2"
	pp "github.com/anacrolix/torrent/peer_protocol"

	"github.com/zhangshengsheng/FluxTorrent/internal/config"
)

func testGuardEnv(t *testing.T) (*Engine, *guard, config.Settings) {
	t.Helper()
	store, err := config.Open(filepath.Join(t.TempDir(), "flux.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := config.Defaults()
	cfg.Guard.Enabled = true
	cfg.Guard.Mode = config.GuardModeAggressive
	cfg.Guard.FirstRunObserveHours = 0
	cfg.Guard.FirstRunAt = 0
	if err := store.Put(cfg); err != nil {
		t.Fatalf("put cfg: %v", err)
	}
	self := "01234567890123456789"
	g := newGuard(store, self)
	e := &Engine{store: store, guard: g}
	g.e = e
	return e, g, store.Get()
}

func newTestSession(g *guard, id, torrentID, peerIDHex, ip string, now time.Time) *guardSession {
	st := &guardSession{
		ID:             id,
		TorrentID:      torrentID,
		TorrentName:    "test-torrent",
		Length:         100 << 20,
		NumPieces:      100,
		PeerIDHex:      peerIDHex,
		PeerIDPrefix:   "-TR3000-",
		PeerIDRaw:      "-TR3000-xxxxxxxxxxxx",
		ClientName:     "Transmission 3.0",
		IP:             ip,
		ConnectedAt:    now,
		introduced:     true,
		ownedReqCount:  map[int]int{},
		ownedReqLast:   map[int]int64{},
		ownedChunkLast: map[uint64]int64{},
		fired:          map[string]bool{},
	}
	g.sessions[nil] = st
	return st
}

func TestGuardDET001ExcessiveUpload(t *testing.T) {
	_, g, cfg := testGuardEnv(t)
	now := time.Now()
	st := newTestSession(g, "s1", "tor1", "aa", "1.2.3.4", now)
	st.claimsInit = false
	snap := guardPeerSnap{
		pc:           nil,
		torrentID:    "tor1",
		torrentName:  "test-torrent",
		length:       100 << 20,
		numPieces:    100,
		rawPeerID:    st.PeerIDRaw,
		peerIDHex:    "aa",
		peerIDPrefix: "-TR3000-",
		clientName:   st.ClientName,
		ip:           "1.2.3.4",
		statsUpload:  200 << 20,
		claims:       roaring.New(),
	}
	pending := g.analyze(cfg, []guardPeerSnap{snap}, nil, now, now.Unix())
	found := false
	for _, p := range pending {
		if p.ev.RuleID == "DET-001" && p.score == 70 && p.strong {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected strong DET-001 evidence, got %+v", pending)
	}
}

func TestGuardDET002DuplicateOwnedRequest(t *testing.T) {
	_, g, cfg := testGuardEnv(t)
	now := time.Now()
	st := newTestSession(g, "s2", "tor2", "bb", "1.2.3.5", now)
	st.claimsInit = true
	st.rewindChecked = true
	st.claims = roaring.New()
	st.claims.Add(1)
	st.claims.Add(2)
	base := now.Unix()
	evs := []guardEvent{
		{pc: nil, kind: pp.Request, index: 1, begin: 0, length: 16384, at: base},
		{pc: nil, kind: pp.Request, index: 1, begin: 0, length: 16384, at: base + 3},
		{pc: nil, kind: pp.Request, index: 2, begin: 0, length: 16384, at: base},
		{pc: nil, kind: pp.Request, index: 2, begin: 0, length: 16384, at: base + 3},
	}
	snap := guardPeerSnap{
		pc:           nil,
		torrentID:    "tor2",
		torrentName:  "test-torrent",
		length:       100 << 20,
		numPieces:    100,
		rawPeerID:    st.PeerIDRaw,
		peerIDHex:    "bb",
		peerIDPrefix: "-TR3000-",
		ip:           "1.2.3.5",
		claims:       st.claims,
	}
	pending := g.analyze(cfg, []guardPeerSnap{snap}, evs, now, base)
	found := false
	for _, p := range pending {
		if p.ev.RuleID == "DET-002" && p.strong {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected DET-002 evidence, got %+v", pending)
	}
}

func TestGuardDET003ProgressRewind(t *testing.T) {
	_, g, cfg := testGuardEnv(t)
	now := time.Now()
	st := newTestSession(g, "s3", "tor3", "cc", "1.2.3.6", now)
	st.claimsInit = true
	st.claims = roaring.New()
	for i := 0; i < 10; i++ {
		st.claims.Add(uint32(i))
	}
	h := &config.GuardHistory{HistoryKey: "tor3|1.2.3.6", TorrentID: "tor3", IP: "1.2.3.6", LastPeerID: "cc"}
	g.history[h.HistoryKey] = h
	prev := roaring.New()
	for i := 0; i < 20; i++ {
		prev.Add(uint32(i))
	}
	g.historyBits[h.HistoryKey] = prev
	snap := guardPeerSnap{
		pc:           nil,
		torrentID:    "tor3",
		torrentName:  "test-torrent",
		length:       100 << 20,
		numPieces:    100,
		rawPeerID:    st.PeerIDRaw,
		peerIDHex:    "cc",
		peerIDPrefix: "-TR3000-",
		ip:           "1.2.3.6",
		claims:       st.claims,
	}
	pending := g.analyze(cfg, []guardPeerSnap{snap}, nil, now, now.Unix())
	found := false
	for _, p := range pending {
		if p.ev.RuleID == "DET-003" && p.strong {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected DET-003 evidence, got %+v", pending)
	}
}

func TestGuardDET006ReconnectAbuse(t *testing.T) {
	_, g, cfg := testGuardEnv(t)
	now := time.Now()
	nowUnix := now.Unix()
	st := newTestSession(g, "s6", "tor6", "dd", "1.2.3.7", now)
	st.introduced = false
	st.claimsInit = true
	st.rewindChecked = true
	key := "tor6|1.2.3.7"
	for i := 0; i < cfg.Guard.Rules.ReconnectAbuse.MaxReconnects; i++ {
		g.connTimes[key] = append(g.connTimes[key], nowUnix-10+int64(i))
	}
	snap := guardPeerSnap{
		pc:           nil,
		torrentID:    "tor6",
		torrentName:  "test-torrent",
		length:       100 << 20,
		numPieces:    100,
		rawPeerID:    st.PeerIDRaw,
		peerIDHex:    "dd",
		peerIDPrefix: "-TR3000-",
		ip:           "1.2.3.7",
		claims:       roaring.New(),
	}
	pending := g.analyze(cfg, []guardPeerSnap{snap}, nil, now, nowUnix)
	found := false
	for _, p := range pending {
		if p.ev.RuleID == "DET-006" && p.score == 20 {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected DET-006 evidence, got %+v", pending)
	}
}

func TestGuardObserveAllowance(t *testing.T) {
	_, g, cfg := testGuardEnv(t)
	now := time.Now()
	st := newTestSession(g, "so", "torO", "ee", "1.2.3.8", now)
	st.identityKey = "p:torO|ee"
	gcfg := cfg.Guard
	gcfg.ObserveAllowBytes = 100 << 20
	g.identities[st.identityKey] = &guardIdentity{Key: st.identityKey, TorrentID: "torO", IP: "1.2.3.8", Uploaded: 90 << 20}
	g.enforceObserveAllowance(gcfg)
	if st.fired["OBSERVE_CAP"] {
		t.Fatal("peer under allowance must not be marked")
	}
	g.identities[st.identityKey].Uploaded = 110 << 20
	g.enforceObserveAllowance(gcfg)
	if !st.fired["OBSERVE_CAP"] {
		t.Fatal("peer over allowance must be closed")
	}
}

func TestGuardPolicyAndSelfProtection(t *testing.T) {
	if a := decideGuardAction(config.GuardModeAggressive, true, 0); a != "ban" {
		t.Fatalf("strong evidence should ban, got %q", a)
	}
	if a := decideGuardAction(config.GuardModeAggressive, false, 50); a != "choke" {
		t.Fatalf("score 50 should choke, got %q", a)
	}
	if a := decideGuardAction(config.GuardModeAggressive, false, 20); a != "throttle" {
		t.Fatalf("score 20 should throttle, got %q", a)
	}
	if a := decideGuardAction(config.GuardModeStrict, false, 90); a != "" {
		t.Fatalf("strict mode must require strong evidence, got %q", a)
	}
	if a := decideGuardAction(config.GuardModeStrict, true, 10); a != "ban" {
		t.Fatalf("strict mode strong evidence should ban, got %q", a)
	}
	d := config.GuardActions{BanHours: []int{1, 24, 168, 720}, LongTermAfterStrikes: 5, LongTermHours: 2160}
	want := []int{1, 24, 168, 720, 2160}
	for i, w := range want {
		if got := guardBanDurationHours(d, i+1); got != w {
			t.Fatalf("strike %d: got %d want %d", i+1, got, w)
		}
	}

	e, g, _ := testGuardEnv(t)
	if !g.isSelfPeer(g.selfHex) {
		t.Fatal("self peer watch broken")
	}
	if _, err := e.AddGuardBan(GuardBanInput{TorrentID: "tor", TargetType: config.GuardTargetPeerKey, TargetValue: g.selfHex}); err == nil {
		t.Fatal("must refuse to ban FluxTorrent itself")
	}
	if _, err := e.AddGuardBan(GuardBanInput{TargetType: config.GuardTargetNetworkPrefix, TargetValue: "10.0.0.0/8"}); err == nil {
		t.Fatal("CIDR ban should require confirmation")
	}
	ban, err := e.AddGuardBan(GuardBanInput{TorrentID: "tor", TargetType: config.GuardTargetIPTorrent, TargetValue: "9.9.9.9", Reason: "test", Hours: 1})
	if err != nil {
		t.Fatalf("manual ban: %v", err)
	}
	if ban.Status != config.GuardBanActive {
		t.Fatalf("unexpected status %q", ban.Status)
	}
	if !banMatches(&ban, "tor", "9.9.9.9", "", "") {
		t.Fatal("ban should match torrent+ip")
	}
	if banMatches(&ban, "other", "9.9.9.9", "", "") {
		t.Fatal("ip_torrent ban must not match another torrent")
	}
	if _, err := e.ReleaseGuardBan(ban.ID, "manual"); err != nil {
		t.Fatalf("release ban: %v", err)
	}
	if got := e.RollbackGuardBans(""); got != 0 {
		t.Fatalf("rollback should have nothing to release, got %d", got)
	}
}

// 端到端验证：真实 seeder 连接后 Guard 能观测到 peer，人工封禁能立即断开。
func TestGuardTracksPeerAndManualBanCloses(t *testing.T) {
	s := newSeeded(t, func(c *config.Settings) {
		c.Guard.Enabled = true
		c.Guard.Mode = config.GuardModeAggressive
		c.Guard.FirstRunObserveHours = 0
	})
	// 打开流并读取少量数据，让与 seeder 的连接保持活跃，再验证观测与封禁。
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sr, err := s.eng.OpenStream(ctx, s.hash, 0, 0, StreamClient{Addr: "guard-test"})
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer sr.Close()
	buf := make([]byte, 1024)
	if _, err := sr.Read(buf); err != nil {
		t.Fatalf("read stream: %v", err)
	}
	var peer GuardPeer
	eventually(t, 10*time.Second, "guard observes seeder connection", func() bool {
		for _, p := range s.eng.GuardPeers() {
			if p.TorrentID == s.hash && p.PeerID != "" && p.IP != "" {
				peer = p
				return true
			}
		}
		return false
	})
	if _, err := s.eng.AddGuardBan(GuardBanInput{
		TorrentID:   s.hash,
		TargetType:  config.GuardTargetPeerKey,
		TargetValue: peer.PeerID,
		Reason:      "guard integration test",
		Hours:       1,
	}); err != nil {
		t.Fatalf("add ban: %v", err)
	}
	eventually(t, 10*time.Second, "banned peer session closed", func() bool {
		for _, p := range s.eng.GuardPeers() {
			if p.SessionID == peer.SessionID {
				return false
			}
		}
		return true
	})
	_ = sr.Close()
	_ = s.eng.Drop(s.hash)
}

func TestGuardWhitelistAndFingerprint(t *testing.T) {
	if !whitelistMatch([]string{"192.168.1.0/24"}, "192.168.1.23", "", "", "", "") {
		t.Fatal("CIDR whitelist should match")
	}
	if !whitelistMatch([]string{"-TR3000-"}, "1.2.3.4", "", "-TR3000-", "-TR3000-xxxx", "Transmission") {
		t.Fatal("peer prefix whitelist should match")
	}
	if !whitelistMatch([]string{"qbittorrent"}, "1.2.3.4", "", "", "", "qBittorrent/4.6.2") {
		t.Fatal("client name whitelist should match")
	}
	if whitelistMatch([]string{"192.168.1.0/24"}, "10.0.0.1", "", "", "", "") {
		t.Fatal("whitelist should not match unrelated IP")
	}
	if _, mismatch := fingerprintMismatch("-TR3000-", "qBittorrent 4.6"); !mismatch {
		t.Fatal("expected fingerprint mismatch")
	}
	if _, mismatch := fingerprintMismatch("-TR3000-", "Transmission 3.0"); mismatch {
		t.Fatal("matching fingerprint should not be flagged")
	}
	if !strings.Contains(strings.Join(sortedRuleKeys(map[string]int{"B": 1, "A": 2}), ","), "A,B") {
		t.Fatal("sortedRuleKeys order")
	}
}
