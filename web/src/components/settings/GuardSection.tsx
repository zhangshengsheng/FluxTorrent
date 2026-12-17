// 反吸血与激进连接封禁设置：规则阈值 + 运行状态 + 在线 Peer / 封禁 / 证据管理。
// 配置字段随 Settings 草稿一起保存（PUT /api/settings），运行中的状态与人工
// 操作走 /api/guard/*。
import { useCallback, useEffect, useState } from "react";
import { RefreshCw, ShieldAlert, Undo2 } from "lucide-react";
import { toast } from "sonner";
import { api, type GuardBan, type GuardBlockedIP, type GuardEvidence, type GuardPeer, type GuardSettings, type GuardStatus, type Settings } from "@/api";
import { fmtSize } from "@/util";
import { useI18n } from "@/i18n";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  ListField,
  NumberField,
  SettingRow,
  SettingsCard,
  SwitchField,
  TextField,
} from "@/components/settings/fields";

export function GuardSection({ s, set }: { s: Settings; set: (next: Settings) => void }) {
  const { t } = useI18n();
  const g = s.guard;
  const patch = (p: Partial<GuardSettings>) => set({ ...s, guard: { ...g, ...p } });
  const ex = (p: Partial<GuardSettings["rules"]["excessiveUpload"]>) =>
    patch({ rules: { ...g.rules, excessiveUpload: { ...g.rules.excessiveUpload, ...p } } });
  const dp = (p: Partial<GuardSettings["rules"]["duplicatePieceRequest"]>) =>
    patch({ rules: { ...g.rules, duplicatePieceRequest: { ...g.rules.duplicatePieceRequest, ...p } } });
  const rw = (p: Partial<GuardSettings["rules"]["progressRewind"]>) =>
    patch({ rules: { ...g.rules, progressRewind: { ...g.rules.progressRewind, ...p } } });
  const ui = (p: Partial<GuardSettings["rules"]["uploadImbalance"]>) =>
    patch({ rules: { ...g.rules, uploadImbalance: { ...g.rules.uploadImbalance, ...p } } });
  const ra = (p: Partial<GuardSettings["rules"]["reconnectAbuse"]>) =>
    patch({ rules: { ...g.rules, reconnectAbuse: { ...g.rules.reconnectAbuse, ...p } } });
  const cf = (p: Partial<GuardSettings["rules"]["clientFingerprint"]>) =>
    patch({ rules: { ...g.rules, clientFingerprint: { ...g.rules.clientFingerprint, ...p } } });
  const km = (p: Partial<GuardSettings["rules"]["knownMalicious"]>) =>
    patch({ rules: { ...g.rules, knownMalicious: { ...g.rules.knownMalicious, ...p } } });
  const pa = (p: Partial<GuardSettings["rules"]["protocolAnomaly"]>) =>
    patch({ rules: { ...g.rules, protocolAnomaly: { ...g.rules.protocolAnomaly, ...p } } });
  const act = (p: Partial<GuardSettings["actions"]>) => patch({ actions: { ...g.actions, ...p } });
  const idn = (p: Partial<GuardSettings["identity"]>) => patch({ identity: { ...g.identity, ...p } });
  const prot = (p: Partial<GuardSettings["protection"]>) => patch({ protection: { ...g.protection, ...p } });

  const [status, setStatus] = useState<GuardStatus | null>(null);
  const [peers, setPeers] = useState<GuardPeer[]>([]);
  const [bans, setBans] = useState<GuardBan[]>([]);
  const [evidence, setEvidence] = useState<GuardEvidence[]>([]);
  const [blockedIPs, setBlockedIPs] = useState<GuardBlockedIP[]>([]);
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(() => {
    Promise.all([api.guardStatus(), api.guardPeers(), api.guardBans(), api.guardEvidence(20), api.guardBlockedIPs()])
      .then(([st, ps, bs, ev, ips]) => {
        setStatus(st);
        setPeers(ps);
        setBans(bs);
        setEvidence(ev);
        setBlockedIPs(ips);
      })
      .catch(() => {});
  }, []);

  useEffect(() => {
    refresh();
    const timer = setInterval(refresh, 5000);
    return () => clearInterval(timer);
  }, [refresh]);

  const run = async (fn: () => Promise<unknown>, ok: string) => {
    setBusy(true);
    try {
      await fn();
      toast.success(ok);
      refresh();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const skipObserve = () => run(async () => { await api.guardMode(g.mode); }, t("guard.observeSkipped"));
  const rollback = async () => {
    setBusy(true);
    try {
      const r = await api.guardRollback("");
      toast.success(t("guard.rollbackDone", { n: r.released }));
      refresh();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const unban = (id: string) => run(() => api.guardUnban(id), t("guard.unbanned"));
  const manualBan = (p: GuardPeer) =>
    run(() => api.guardBan({
      torrentId: p.torrentId,
      targetType: "ip_torrent",
      targetValue: p.ip,
      reason: `manual ban from guard (${p.clientName || p.peerIdPrefix || p.ip})`,
      hours: 24,
    }), t("guard.peerBanned"));

  const hoursLeft = status?.observing && status.firstRunUntil
    ? Math.max(0, Math.ceil((status.firstRunUntil * 1000 - Date.now()) / 3600000))
    : 0;
  const activeBans = bans.filter((b) => b.status === "active");
  const recentBans = [...activeBans, ...bans.filter((b) => b.status !== "active")].slice(0, 20);
  const fmtTime = (unix?: number) => (unix ? new Date(unix * 1000).toLocaleString() : "—");

  return (
    <>
      <SettingsCard
        title={t("card.guardStatus")}
        action={
          <Button size="sm" variant="ghost" onClick={refresh}>
            <RefreshCw className="size-3.5" data-icon="inline-start" /> {t("settings.seenClientsRefresh")}
          </Button>
        }
      >
        <div className="flex flex-col gap-3 px-4 py-3">
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <ShieldAlert className="size-4 text-primary" />
            <span>{t("guard.effectiveMode")}</span>
            <Badge variant="outline">{t(`guard.mode.${status?.effectiveMode ?? "observe"}`)}</Badge>
            {status?.observing && (
              <span className="text-xs text-amber-500">{t("guard.observingLeft", { h: hoursLeft })}</span>
            )}
            {status?.effectiveMode === "disabled" && (
              <span className="text-xs text-muted-foreground">{t("guard.disabledHint")}</span>
            )}
          </div>
          <div className="grid grid-cols-2 gap-2 text-xs sm:grid-cols-4">
            <Stat label={t("guard.stat.online")} value={status?.onlinePeers ?? 0} />
            <Stat label={t("guard.stat.risk")} value={status?.riskPeers ?? 0} />
            <Stat label={t("guard.stat.bans")} value={status?.activeBans ?? 0} />
            <Stat label={t("guard.stat.autoToday")} value={status?.autoBansToday ?? 0} />
            <Stat label={t("guard.stat.restoredToday")} value={status?.restoredToday ?? 0} />
            <Stat label={t("guard.stat.dropped")} value={status?.droppedEvents ?? 0} />
            <Stat label={t("guard.stat.whitelist")} value={status?.whitelistCount ?? 0} />
            <Stat label={t("guard.stat.rulesHit")} value={Object.values(status?.ruleHits ?? {}).reduce((a, b) => a + b, 0)} />
          </div>
          <div className="flex flex-wrap gap-2">
            {status?.observing && (
              <Button size="sm" variant="outline" disabled={busy} onClick={skipObserve}>
                {t("guard.skipObserve")}
              </Button>
            )}
            <Button size="sm" variant="outline" disabled={busy} onClick={rollback}>
              <Undo2 className="size-3.5" data-icon="inline-start" /> {t("guard.rollback")}
            </Button>
          </div>
        </div>
      </SettingsCard>

      <SettingsCard title={t("card.guardMode")}>
        <SwitchField label={t("guard.enabled")} help={t("guard.enabledHelp")}
          value={g.enabled} onChange={(enabled) => patch({ enabled })} />
        <SettingRow label={t("guard.mode")} help={t("guard.modeHelp")}>
          <Select value={g.mode} onValueChange={(v) => patch({ mode: v as GuardSettings["mode"] })}>
            <SelectTrigger className="h-8 w-40">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="observe">{t("guard.mode.observe")}</SelectItem>
              <SelectItem value="aggressive">{t("guard.mode.aggressive")}</SelectItem>
              <SelectItem value="strict">{t("guard.mode.strict")}</SelectItem>
            </SelectContent>
          </Select>
        </SettingRow>
        <NumberField label={t("guard.firstRunHours")} help={t("guard.firstRunHoursHelp")} unit={t("unit.hours")}
          value={g.firstRunObserveHours} onChange={(firstRunObserveHours) => patch({ firstRunObserveHours })} />
        <NumberField label={t("guard.observeAllow")} help={t("guard.observeAllowHelp")} unit="MB" min={1}
          value={Math.round(g.observeAllowBytes / (1024 * 1024))}
          onChange={(v) => patch({ observeAllowBytes: Math.max(1, v) * 1024 * 1024 })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.excessive")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.excessiveHelp")}
          value={g.rules.excessiveUpload.enabled} onChange={(enabled) => ex({ enabled })} />
        <NumberField label={t("guard.ratioWarn")} value={g.rules.excessiveUpload.ratioWarn} step={0.1} min={0}
          onChange={(ratioWarn) => ex({ ratioWarn })} />
        <NumberField label={t("guard.ratioBan")} value={g.rules.excessiveUpload.ratioBan} step={0.1} min={0}
          onChange={(ratioBan) => ex({ ratioBan })} />
        <NumberField label={t("guard.ratioSevere")} value={g.rules.excessiveUpload.ratioSevere} step={0.1} min={0}
          onChange={(ratioSevere) => ex({ ratioSevere })} />
        <NumberField label={t("guard.minBytes")} unit={t("unit.mb")} min={0}
          value={Math.round(g.rules.excessiveUpload.minBytes / (1 << 20))}
          onChange={(v) => ex({ minBytes: Math.max(0, v) * (1 << 20) })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.duplicate")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.duplicateHelp")}
          value={g.rules.duplicatePieceRequest.enabled} onChange={(enabled) => dp({ enabled })} />
        <NumberField label={t("guard.minUniquePieces")} min={1}
          value={g.rules.duplicatePieceRequest.minUniquePieces}
          onChange={(minUniquePieces) => dp({ minUniquePieces })} />
        <NumberField label={t("guard.minRepeats")} min={1}
          value={g.rules.duplicatePieceRequest.minRepeatsPerPiece}
          onChange={(minRepeatsPerPiece) => dp({ minRepeatsPerPiece })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.rewind")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.rewindHelp")}
          value={g.rules.progressRewind.enabled} onChange={(enabled) => rw({ enabled })} />
        <NumberField label={t("guard.minPieceCount")} min={1}
          value={g.rules.progressRewind.minPieceCount}
          onChange={(minPieceCount) => rw({ minPieceCount })} />
        <NumberField label={t("guard.minLossPercent")} unit="%" min={0} step={0.5}
          value={Math.round(g.rules.progressRewind.minLossRatio * 1000) / 10}
          onChange={(v) => rw({ minLossRatio: Math.min(1, Math.max(0.001, v / 100)) })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.lag")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.lagHelp")}
          value={g.rules.progressLag.enabled}
          onChange={(enabled) => patch({ rules: { ...g.rules, progressLag: { ...g.rules.progressLag, enabled } } })} />
        <p className="px-4 py-3 text-xs text-muted-foreground">{t("guard.rule.lagUnsupported")}</p>
      </SettingsCard>

      <SettingsCard title={t("guard.rule.imbalance")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.imbalanceHelp")}
          value={g.rules.uploadImbalance.enabled} onChange={(enabled) => ui({ enabled })} />
        <NumberField label={t("guard.minObservation")} unit={t("unit.sec")} min={1}
          value={g.rules.uploadImbalance.minObservationSeconds}
          onChange={(minObservationSeconds) => ui({ minObservationSeconds })} />
        <NumberField label={t("guard.minBytes")} unit={t("unit.mb")} min={0}
          value={Math.round(g.rules.uploadImbalance.minDownloadBytes / (1 << 20))}
          onChange={(v) => ui({ minDownloadBytes: Math.max(0, v) * (1 << 20) })} />
        <SwitchField label={t("guard.requireOpportunity")} value={g.rules.uploadImbalance.requireUploadOpportunity}
          onChange={(requireUploadOpportunity) => ui({ requireUploadOpportunity })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.reconnect")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.reconnectHelp")}
          value={g.rules.reconnectAbuse.enabled} onChange={(enabled) => ra({ enabled })} />
        <NumberField label={t("guard.windowSeconds")} unit={t("unit.sec")} min={1}
          value={g.rules.reconnectAbuse.windowSeconds}
          onChange={(windowSeconds) => ra({ windowSeconds })} />
        <NumberField label={t("guard.maxReconnects")} min={1}
          value={g.rules.reconnectAbuse.maxReconnects}
          onChange={(maxReconnects) => ra({ maxReconnects })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.fingerprint")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.fingerprintHelp")}
          value={g.rules.clientFingerprint.enabled} onChange={(enabled) => cf({ enabled })} />
        <SwitchField label={t("guard.banOnMismatchAlone")} value={g.rules.clientFingerprint.banOnMismatchAlone}
          onChange={(banOnMismatchAlone) => cf({ banOnMismatchAlone })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.malicious")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.maliciousHelp")}
          value={g.rules.knownMalicious.enabled} onChange={(enabled) => km({ enabled })} />
        <ListField label={t("guard.maliciousList")} placeholder="-go"
          value={g.maliciousFingerprints} onChange={(maliciousFingerprints) => patch({ maliciousFingerprints })} />
      </SettingsCard>

      <SettingsCard title={t("guard.rule.protocol")}>
        <SwitchField label={t("guard.ruleEnabled")} help={t("guard.rule.protocolHelp")}
          value={g.rules.protocolAnomaly.enabled} onChange={(enabled) => pa({ enabled })} />
      </SettingsCard>

      <SettingsCard title={t("card.guardActions")}>
        <NumberField label={t("guard.throttleKiB")} unit={t("unit.kbps")} min={1}
          value={g.actions.throttleKiB} onChange={(throttleKiB) => act({ throttleKiB })} />
        <NumberField label={t("guard.longTermHours")} unit={t("unit.hours")} min={1}
          value={g.actions.longTermHours} onChange={(longTermHours) => act({ longTermHours })} />
        <NumberField label={t("guard.longTermAfter")} min={1}
          value={g.actions.longTermAfterStrikes} onChange={(longTermAfterStrikes) => act({ longTermAfterStrikes })} />
        <TextField label={t("guard.banHours")} help={t("guard.banHoursHelp")}
          value={g.actions.banHours.join(", ")}
          onChange={(raw) => {
            const parsed = raw.split(/[^0-9]+/).map((v) => parseInt(v, 10)).filter((n) => Number.isFinite(n) && n > 0);
            if (parsed.length > 0) act({ banHours: parsed });
          }} />
        <SwitchField label={t("guard.autoUnban")} value={g.actions.autoUnban}
          onChange={(autoUnban) => act({ autoUnban })} />
      </SettingsCard>

      <SettingsCard title={t("card.guardProtection")}>
        <SwitchField label={t("guard.whitelistEnabled")} help={t("guard.whitelistEnabledHelp")}
          value={g.protection.whitelistEnabled} onChange={(whitelistEnabled) => prot({ whitelistEnabled })} />
        <ListField label={t("guard.whitelist")} help={t("guard.whitelistHelp")}
          placeholder={"192.168.1.0/24\n-qB4390-"}
          value={g.whitelist} onChange={(whitelist) => patch({ whitelist })} />
        <SwitchField label={t("guard.allowManualUnban")} value={g.protection.allowManualUnban}
          onChange={(allowManualUnban) => prot({ allowManualUnban })} />
        <SwitchField label={t("guard.crossPeerId")} help={t("guard.crossPeerIdHelp")}
          value={g.identity.crossPeerIdCorrelation}
          onChange={(crossPeerIdCorrelation) => idn({ crossPeerIdCorrelation })} />
        <SwitchField label={t("guard.autoCidrBan")} help={t("guard.autoCidrBanHelp")}
          value={g.protection.autoCidrBan} onChange={(autoCidrBan) => prot({ autoCidrBan })} />
      </SettingsCard>

      <SettingsCard title={t("card.guardPeers")}>
        {peers.length === 0 ? (
          <p className="px-4 py-3 text-xs text-muted-foreground">{t("guard.peersEmpty")}</p>
        ) : (
          peers.map((p) => (
            <div key={p.sessionId} className="flex flex-wrap items-center gap-3 px-4 py-2.5">
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm">
                  {p.clientName || p.peerIdPrefix || t("guard.unknownClient")}
                  <span className="ml-2 text-xs text-muted-foreground">{p.ip}{p.port ? `:${p.port}` : ""}</span>
                </p>
                <p className="truncate text-xs text-muted-foreground">
                  {[
                    p.torrentName,
                    `${t("guard.uploadShort")} ${fmtSize(p.uploadedBytes)}`,
                    `${t("guard.downloadShort")} ${fmtSize(p.downloadedBytes)}`,
                    `${Math.round(p.progress * 100)}%`,
                    p.rules.length > 0 ? p.rules.join(", ") : "",
                    p.status === "banned" ? t("guard.banned") : "",
                  ].filter(Boolean).join(" · ")}
                </p>
              </div>
              <Badge variant={p.riskScore >= 60 ? "default" : p.riskScore >= 20 ? "secondary" : "outline"}>
                {t("guard.risk")} {p.riskScore}
              </Badge>
              {p.status === "banned" && p.activeBanId ? (
                <Button size="sm" variant="outline" disabled={busy} onClick={() => unban(p.activeBanId!)}>
                  {t("guard.unban")}
                </Button>
              ) : (
                <Button size="sm" variant="outline" disabled={busy || !p.ip} onClick={() => manualBan(p)}>
                  {t("settings.block")}
                </Button>
              )}
            </div>
          ))
        )}
      </SettingsCard>

      <SettingsCard title={t("card.guardBans")}>
        {recentBans.length === 0 ? (
          <p className="px-4 py-3 text-xs text-muted-foreground">{t("guard.bansEmpty")}</p>
        ) : (
          recentBans.map((b) => (
            <div key={b.id} className="flex flex-wrap items-center gap-3 px-4 py-2.5">
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm">
                  <Badge variant={b.status === "active" ? "default" : "outline"} className="mr-2">
                    {t(`guard.banStatus.${b.status}`)}
                  </Badge>
                  {b.targetType}: {b.targetValue}
                  {b.source === "manual" ? ` · ${t("guard.source.manual")}` : ` · ${t("guard.source.auto")}`}
                </p>
                <p className="truncate text-xs text-muted-foreground">
                  {[
                    b.ruleId,
                    b.torrentName || b.torrentId,
                    b.reason,
                    b.isPermanent ? t("guard.permanent") : t("guard.expires", { time: fmtTime(b.expiresAt) }),
                    b.executed ? "" : t("guard.notExecuted"),
                  ].filter(Boolean).join(" · ")}
                </p>
              </div>
              {b.status === "active" && (
                <Button size="sm" variant="outline" disabled={busy} onClick={() => unban(b.id)}>
                  {t("guard.unban")}
                </Button>
              )}
            </div>
          ))
        )}
      </SettingsCard>

      <SettingsCard title={`${t("card.guardBlockedIPs")} (${blockedIPs.length})`}>
        {blockedIPs.length === 0 ? (
          <p className="px-4 py-3 text-xs text-muted-foreground">{t("guard.blockedIpsEmpty")}</p>
        ) : (
          blockedIPs.map((ip) => (
            <div key={`${ip.source}|${ip.torrentId ?? ""}|${ip.kind}|${ip.value}|${ip.banId ?? ""}`} className="flex flex-wrap items-center gap-3 px-4 py-2.5">
              <div className="min-w-0 flex-1">
                <p className="flex flex-wrap items-center gap-2 text-sm">
                  <Badge variant={ip.kind === "cidr" ? "secondary" : "outline"}>{t(`guard.kind.${ip.kind}`)}</Badge>
                  <span className="font-mono">{ip.value}</span>
                  <Badge variant="outline">{ip.source === "clientBlacklist" ? t("guard.source.clientBlacklist") : ip.source === "manual" ? t("guard.source.manual") : t("guard.source.auto")}</Badge>
                </p>
                <p className="truncate text-xs text-muted-foreground">
                  {[
                    ip.torrentId,
                    ip.reason,
                    ip.expiresAt ? t("guard.expires", { time: fmtTime(ip.expiresAt) }) : (ip.source === "clientBlacklist" ? t("guard.blacklistUntilChanged") : t("guard.permanent")),
                  ].filter(Boolean).join(" · ")}
                </p>
              </div>
              {ip.banId && (
                <Button size="sm" variant="outline" disabled={busy} onClick={() => unban(ip.banId!)}>
                  {t("guard.unban")}
                </Button>
              )}
            </div>
          ))
        )}
      </SettingsCard>

      <SettingsCard title={t("card.guardEvidence")}>
        {evidence.length === 0 ? (
          <p className="px-4 py-3 text-xs text-muted-foreground">{t("guard.evidenceEmpty")}</p>
        ) : (
          evidence.map((ev) => (
            <div key={ev.id} className="px-4 py-2.5">
              <p className="flex flex-wrap items-center gap-2 text-sm">
                <Badge variant={ev.severity === "strong" ? "default" : ev.severity === "medium" ? "secondary" : "outline"}>
                  {ev.ruleId}
                </Badge>
                <span>{ev.ip}{ev.port ? `:${ev.port}` : ""}</span>
                <span className="text-xs text-muted-foreground">
                  {ev.clientName || ev.peerId?.slice(0, 8) || t("guard.unknownClient")} · {t("guard.score")} {ev.score}
                </span>
                <span className="ml-auto text-xs text-muted-foreground">{fmtTime(ev.createdAt)}</span>
              </p>
              <p className="mt-1 truncate text-xs text-muted-foreground">
                {ev.torrentName || ev.torrentId} · {JSON.stringify(ev.details ?? {})}
              </p>
            </div>
          ))
        )}
      </SettingsCard>
    </>
  );
}

function Stat({ label, value }: { label: string; value: number }) {
  return (
    <div className="rounded-lg border bg-background/50 px-3 py-2">
      <div className="text-muted-foreground">{label}</div>
      <div className="mt-0.5 text-base font-semibold tabular">{value}</div>
    </div>
  );
}
