package config

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestGuardDefaultsAndNormalize(t *testing.T) {
	d := Defaults()
	if !d.Guard.Enabled || d.Guard.Mode != GuardModeAggressive {
		t.Fatalf("unexpected default guard: %+v", d.Guard)
	}
	if d.Guard.Rules.ExcessiveUpload.MinBytes != 64<<20 {
		t.Fatalf("default min bytes wrong: %d", d.Guard.Rules.ExcessiveUpload.MinBytes)
	}
	if d.Guard.FirstRunObserveHours != 24 {
		t.Fatalf("default observation period should be 24h, got %d", d.Guard.FirstRunObserveHours)
	}
	if d.Guard.ObserveAllowBytes != 100<<20 {
		t.Fatalf("default observation allowance should be 100MB, got %d", d.Guard.ObserveAllowBytes)
	}

	// 旧配置缺少 guard 键：应回落为默认启用。
	var cfg Settings
	raw, _ := json.Marshal(map[string]any{"apiToken": "x"})
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	normalize(&cfg)
	if !cfg.Guard.Enabled || cfg.Guard.Mode != GuardModeAggressive {
		t.Fatalf("missing guard should normalize to default: %+v", cfg.Guard)
	}

	// 显式 [] 客户端黑名单仍应关闭拦截，不覆盖为默认值。
	empty, _ := json.Marshal(map[string]any{"net": map[string]any{"clientBlacklist": []string{}}})
	var cfg2 Settings
	if err := json.Unmarshal(empty, &cfg2); err != nil {
		t.Fatal(err)
	}
	normalize(&cfg2)
	if len(cfg2.Net.ClientBlacklist) != 0 {
		t.Fatalf("explicit empty blacklist should stay empty: %v", cfg2.Net.ClientBlacklist)
	}

	g := Defaults().Guard
	g.Mode = "bogus"
	g.Rules.ExcessiveUpload.RatioWarn = 0
	g.Rules.ExcessiveUpload.RatioBan = 1
	g.Rules.ExcessiveUpload.RatioSevere = 1
	g.Actions.BanHours = []int{0, -1}
	g.Whitelist = []string{" 1.2.3.4 ", "1.2.3.4", ""}
	normalizeGuard(&g)
	if g.Mode != GuardModeAggressive {
		t.Fatalf("invalid mode should fall back: %q", g.Mode)
	}
	if g.Rules.ExcessiveUpload.RatioWarn != 1.5 || g.Rules.ExcessiveUpload.RatioBan < 1.5 || g.Rules.ExcessiveUpload.RatioSevere < g.Rules.ExcessiveUpload.RatioBan {
		t.Fatalf("ratios not normalized: %+v", g.Rules.ExcessiveUpload)
	}
	if len(g.Actions.BanHours) == 0 {
		t.Fatal("empty ban hours should fall back to defaults")
	}
	if len(g.Whitelist) != 1 || g.Whitelist[0] != "1.2.3.4" {
		t.Fatalf("whitelist not normalized: %v", g.Whitelist)
	}

	// 首次观察期语义。
	g2 := Defaults().Guard
	g2.FirstRunAt = 1000
	g2.FirstRunObserveHours = 24
	if got := g2.EffectiveMode(1000 + 3600); got != GuardModeObserve {
		t.Fatalf("first run should observe, got %q", got)
	}
	if got := g2.EffectiveMode(1000 + 25*3600); got != GuardModeAggressive {
		t.Fatalf("after observation should use configured mode, got %q", got)
	}
	g3 := Defaults().Guard
	g3.Enabled = false
	if got := g3.EffectiveMode(5); got != "disabled" {
		t.Fatalf("disabled should win, got %q", got)
	}
}

func TestGuardPersistence(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "flux.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ev := GuardEvidence{ID: "ev1", TorrentID: "t1", IP: "1.2.3.4", RuleID: "DET-001", Severity: GuardSeverityStrong, Score: 70, CreatedAt: 100}
	if err := store.SaveGuardEvidence(ev); err != nil {
		t.Fatal(err)
	}
	ev2 := GuardEvidence{ID: "ev2", TorrentID: "t1", IP: "1.2.3.5", RuleID: "DET-002", Severity: GuardSeverityStrong, Score: 50, CreatedAt: 200}
	if err := store.SaveGuardEvidence(ev2); err != nil {
		t.Fatal(err)
	}
	list, err := store.GuardEvidenceList(10)
	if err != nil || len(list) != 2 || list[0].ID != "ev2" {
		t.Fatalf("evidence list wrong: %v %+v", err, list)
	}

	ban := GuardBan{ID: "b1", TorrentID: "t1", TargetType: GuardTargetIPTorrent, TargetValue: "1.2.3.4", EvidenceIDs: []string{"ev1"}, Status: GuardBanActive, Source: GuardSourceAuto, CreatedAt: 150}
	if err := store.SaveGuardBan(ban); err != nil {
		t.Fatal(err)
	}
	bans, err := store.GuardBans()
	if err != nil || len(bans) != 1 || bans[0].ID != "b1" {
		t.Fatalf("bans wrong: %v %+v", err, bans)
	}

	// 引用了证据的旧记录不能被 prune 删除。
	if err := store.PruneGuardEvidence(1000, 0); err != nil {
		t.Fatal(err)
	}
	list, _ = store.GuardEvidenceList(10)
	if len(list) != 1 || list[0].ID != "ev1" {
		t.Fatalf("referenced evidence should be preserved: %+v", list)
	}

	h := GuardHistory{HistoryKey: "t1|1.2.3.4", TorrentID: "t1", IP: "1.2.3.4", MaxPieceSet: []byte{1, 2, 3}, TotalUploadedBytes: 99}
	if err := store.SaveGuardHistory(h); err != nil {
		t.Fatal(err)
	}
	hs, err := store.GuardHistories()
	if err != nil || len(hs) != 1 || hs[0].TotalUploadedBytes != 99 {
		t.Fatalf("history wrong: %v %+v", err, hs)
	}
	sess := GuardSession{SessionID: "s1", TorrentID: "t1", IP: "1.2.3.4", ConnectedAt: 10}
	if err := store.SaveGuardSession(sess); err != nil {
		t.Fatal(err)
	}
	ss, err := store.GuardSessions(10)
	if err != nil || len(ss) != 1 || ss[0].SessionID != "s1" {
		t.Fatalf("sessions wrong: %v %+v", err, ss)
	}
}
