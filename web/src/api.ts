// API client + types mirroring the Go backend (SPEC §7).

export interface FileInfo {
  index: number;
  path: string;
  sizeBytes: number;
  playable: boolean;
}

export interface Stats {
  peers: number;
  seeders: number;
  downKbps: number;
  upKbps: number;
  progress: number;
  cacheFillMB: number;
  state: string;
  ratio: number;
  uploadedBytes: number;
}

export interface StreamClient {
  addr: string;
  agent: string;
  fileIndex: number;
  file: string;
  since: number;
  sendKbps: number;
}

export interface PeerInfo {
  addr: string;
  client: string;
  seeder: boolean;
  downKbps: number;
}

// UpdateStatus mirrors GET /api/version: whether a newer release exists.
export interface UpdateStatus {
  current: string;
  latest?: string;
  updateAvailable: boolean;
  url?: string;
  publishedAt?: string;
  checkedAt?: number;
  // disabled: FT_UPDATE_CHECK turned the check off on the server.
  disabled?: boolean;
  error?: string;
}

export interface TorrentInfo {
  hash: string;
  name: string;
  sizeBytes: number;
  files: FileInfo[];
  stats: Stats;
  storageMode: string; // "ram" | "disk"
  addedAt: number;
  kind: string; // "stream" | "seeding"
  private: boolean;
  keepSeed: boolean;
  seedTargetRatio: number;
  seedTargetMinutes: number;
  seedElapsedMin: number;
  clients: StreamClient[];
  peers: PeerInfo[];
  trackers: string[];
}

export interface Settings {
  cache: { mode: string; sizeMB: number; path: string; readaheadMB: number };
  seed: {
    enabled: boolean;
    dropAfterPlayback: boolean;
    maxRatio: number;
    maxMinutes: number;
    privateAuto: boolean;
    privateMaxRatio: number;
    privateMaxMinutes: number;
  };
  net: {
    listenHost: string;
    listenPort: number;
    btPort: number;
    dht: boolean;
    maxConns: number;
    downKbps: number;
    upKbps: number;
    encryptHeaders: boolean;
    ipv6: boolean;
    utp: boolean;
    disconnectTimeoutSec: number;
    // BT egress policy: "" = default, "direct://" = force direct connections.
    proxy_protocol_bt: string;
    // Case-insensitive substrings of a client name or peer ID. An explicit []
    // turns blocking off; an absent key means the server default.
    clientBlacklist: string[];
  };
  trackers: { autoAdd: boolean; list: string[] };
  limits: { maxActiveTorrents: number };
  compressed: { reject: boolean };
  disk: {
    maxGB: number;
    graceMinutes: number;
    deleteAfterSeed: boolean;
    deleteAfterPlayback: boolean;
  };
  noPeersTimeoutSec: number;
  releaseDelaySec: number;
  apiToken: string;
  guard: GuardSettings;
}

// A setting an FT_* variable overrides at every boot. value is what the
// variable sets (absent for secrets).
export interface EnvLock {
  field: string;
  env: string;
  value?: string;
}

export interface RestartStatus {
  available: boolean;
  pending: string[]; // JSON paths of saved settings waiting for a restart
}

// Settings-saved notifications, for views that depend on saved settings (the
// restart control) without coupling them to the settings screen.
const settingsEvents = new EventTarget();
export const emitSettingsSaved = () => settingsEvents.dispatchEvent(new Event("saved"));
export function onSettingsSaved(cb: () => void): () => void {
  settingsEvents.addEventListener("saved", cb);
  return () => settingsEvents.removeEventListener("saved", cb);
}

// Access-control settings (contract: docs/contracts/api/access-control.md).
export interface Security {
  strict: boolean;
  playerKey: string;
  trustedNetworks: string[];
  allowedNetworks: string[];
  trustedProxies: string[];
  defaultTrustedProxies: string[];
  yourIP: string;
  authConfigured: boolean;
}

export type SecurityUpdate = Pick<Security, "strict" | "trustedNetworks" | "allowedNetworks" | "trustedProxies">;

// A peer client seen connecting to us (mirrors engine.SeenClient).
export interface SeenClient {
  clientName: string;
  peerIdPrefix: string;
  ips: string[];
  connections: number;
  firstSeen: number;
  lastSeen: number;
}

// --- 反吸血 Guard（mirrors internal/config/guard.go, internal/engine/guard.go） ---

export interface GuardSettings {
  enabled: boolean;
  mode: "observe" | "aggressive" | "strict";
  firstRunObserveHours: number;
  firstRunAt: number;
  observeAllowBytes: number;
  rules: {
    excessiveUpload: { enabled: boolean; ratioWarn: number; ratioBan: number; ratioSevere: number; minBytes: number };
    duplicatePieceRequest: { enabled: boolean; minUniquePieces: number; minRepeatsPerPiece: number; banHours: number };
    progressRewind: { enabled: boolean; minPieceCount: number; minLossRatio: number; banHours: number };
    progressLag: { enabled: boolean; graceSeconds: number; minMissingPieces: number; probeBeforeLongBan: boolean };
    uploadImbalance: { enabled: boolean; minObservationSeconds: number; minDownloadBytes: number; requireUploadOpportunity: boolean };
    reconnectAbuse: { enabled: boolean; windowSeconds: number; maxReconnects: number };
    clientFingerprint: { enabled: boolean; banOnMismatchAlone: boolean };
    knownMalicious: { enabled: boolean };
    protocolAnomaly: { enabled: boolean };
  };
  actions: { throttleKiB: number; banHours: number[]; longTermAfterStrikes: number; longTermHours: number; autoUnban: boolean };
  identity: { ipv4Grouping: string; ipv6Prefix: number; crossPeerIdCorrelation: boolean };
  protection: {
    autoCidrBan: boolean;
    cidrBanRequiresConfirmation: boolean;
    whitelistEnabled: boolean;
    allowManualUnban: boolean;
    blacklistOverWhitelist: boolean;
  };
  storage: { persistPeerHistory: boolean; persistBans: boolean; eventRetentionDays: number };
  whitelist: string[];
  maliciousFingerprints: string[];
}

export interface GuardStatus {
  enabled: boolean;
  mode: string;
  effectiveMode: string;
  firstRunUntil?: number;
  observing: boolean;
  onlinePeers: number;
  riskPeers: number;
  activeBans: number;
  autoBansToday: number;
  restoredToday: number;
  ruleHits: Record<string, number>;
  recentActions: GuardBan[];
  capabilities: Record<string, string>;
  whitelistCount: number;
  droppedEvents: number;
}

export interface GuardPeer {
  sessionId: string;
  torrentId: string;
  torrentName?: string;
  ip: string;
  port?: number;
  peerId?: string;
  peerIdPrefix?: string;
  clientName?: string;
  connectedAt: number;
  durationSec: number;
  uploadedBytes: number;
  downloadedBytes: number;
  progress: number;
  riskScore: number;
  rules: string[];
  status: string;
  activeBanId?: string;
  banExpiresAt?: number;
  banReason?: string;
}

export interface GuardBan {
  id: string;
  torrentId?: string;
  torrentName?: string;
  targetType: string;
  targetValue: string;
  reason: string;
  ruleId?: string;
  evidenceIds: string[];
  createdAt: number;
  expiresAt?: number;
  isPermanent: boolean;
  source: string;
  status: string;
  releasedAt?: number;
  releasedBy?: string;
  executed: boolean;
  executionError?: string;
  strike?: number;
  peerIdPrefix?: string;
}

export interface GuardBlockedIP {
  value: string;
  kind: string; // ip | cidr
  source: string; // clientBlacklist | auto | manual
  reason?: string;
  torrentId?: string;
  banId?: string;
  expiresAt?: number;
}

export interface GuardEvidence {
  id: string;
  sessionId?: string;
  torrentId: string;
  torrentName?: string;
  ip: string;
  port?: number;
  peerId?: string;
  clientName?: string;
  ruleId: string;
  severity: string;
  score: number;
  details?: Record<string, unknown>;
  createdAt: number;
  ruleVersion: string;
}

// A peer connection that is open right now (mirrors engine.LiveClient).
export interface LiveClient {
  clientName: string;
  peerId: string;
  address: string;
  torrent: string;
  seeder: boolean;
  downKbps: number;
}

export interface AddResult {
  hash: string;
  name: string;
  files: FileInfo[];
  playable: boolean;
  warnings: string[];
  // Set on the task path: "running" when accepted, "completed" when the durable
  // ledger already had the task finished (the answer came without restarting it).
  state?: string;
  completedAt?: number;
}

// Durable network-task ledger entry (mirrors config.TaskRecord).
export interface TaskRecord {
  hash: string;
  link: string;
  name: string;
  state: "running" | "completed" | "failed" | "cancelled";
  progress: number;
  sizeBytes: number;
  files?: FileInfo[];
  source?: string;
  error?: string;
  attempts: number;
  createdAt: number;
  updatedAt: number;
  completedAt?: number;
  // Diagnostics for a running task: why it is (or is not) moving.
  peers?: number;
  trackers?: number;
  lastDataAt?: number; // unix seconds, absent when no data ever arrived
  lastReviveAt?: number;
  priority?: number; // 1 = pinned for download
}

export type RuleField = "indexer" | "tracker" | "name";
export type RuleOp = "equals" | "contains" | "regex";
export type RuleAction = "reject" | "prefer" | "forceDisk" | "forceRam" | "keepSeed";

export interface Rule {
  match: { field: RuleField; op: RuleOp; value: string };
  action: RuleAction;
  seed?: { maxRatio: number; maxMinutes: number };
  maxConns?: number;
  note: string;
}

// In strict mode, playback links handed to external players must carry the
// player key. Kept here so streamUrl stays a plain synchronous builder.
let streamToken = "";
export function setStreamToken(sec: Pick<Security, "strict" | "playerKey"> | null) {
  streamToken = sec?.strict ? sec.playerKey : "";
}

// Notified when an authenticated request comes back 401 (session expired/missing),
// so the app can drop back to the login screen.
let onUnauthorized: (() => void) | null = null;
export function setUnauthorizedHandler(fn: (() => void) | null) {
  onUnauthorized = fn;
}

// ApiError is thrown for a non-2xx answer; status lets callers tell cases apart
// without parsing the message.
export class ApiError extends Error {
  constructor(message: string, readonly status: number) {
    super(message);
  }
}

async function j<T>(res: Response): Promise<T> {
  if (!res.ok) {
    if (res.status === 401) onUnauthorized?.();
    let msg = `${res.status}`;
    try {
      const body = await res.json();
      msg = body.error || msg;
    } catch {
      /* ignore */
    }
    throw new ApiError(msg, res.status);
  }
  return res.json() as Promise<T>;
}

export interface AuthStatus {
  required: boolean; // a UI password is configured
  authenticated: boolean; // this session is logged in (or auth is off)
}

export const api = {
  list: () => fetch("/api/torrents").then((r) => j<TorrentInfo[]>(r)),
  add: (link: string) =>
    fetch("/api/torrents", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ link }),
    }).then((r) => j<AddResult>(r)),
  drop: (hash: string) => fetch(`/api/torrents/${hash}/drop`, { method: "POST" }),
  remove: (hash: string, withFiles: boolean) =>
    fetch(`/api/torrents/${hash}${withFiles ? "?withFiles=true" : ""}`, { method: "DELETE" }),

  // Durable task ledger: submissions survive the client going away or a restart,
  // and a repeated submission is answered idempotently by the server.
  tasks: () => fetch("/api/tasks").then((r) => j<TaskRecord[]>(r)),
  clients: () => fetch("/api/clients").then((r) => j<SeenClient[]>(r)),
  liveClients: () => fetch("/api/clients/live").then((r) => j<LiveClient[]>(r)),

  // 反吸血 Guard
  guardStatus: () => fetch("/api/guard/status").then((r) => j<GuardStatus>(r)),
  guardPeers: () => fetch("/api/guard/peers").then((r) => j<GuardPeer[]>(r)),
  guardBans: () => fetch("/api/guard/bans").then((r) => j<GuardBan[]>(r)),
  guardBlockedIPs: () => fetch("/api/guard/blocked-ips").then((r) => j<GuardBlockedIP[]>(r)),
  guardEvidence: (limit = 50) => fetch(`/api/guard/evidence?limit=${limit}`).then((r) => j<GuardEvidence[]>(r)),
  guardMode: (mode: string) =>
    fetch("/api/guard/mode", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ mode }),
    }).then((r) => j<GuardStatus>(r)),
  guardRollback: (ruleId = "") =>
    fetch("/api/guard/rollback", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ruleId }),
    }).then((r) => j<{ released: number }>(r)),
  guardUnban: (id: string) =>
    fetch(`/api/guard/bans/${encodeURIComponent(id)}`, { method: "DELETE" }).then((r) => j<GuardBan>(r)),
  guardBan: (body: { torrentId?: string; targetType: string; targetValue: string; reason: string; hours?: number; permanent?: boolean; cidrConfirmed?: boolean }) =>
    fetch("/api/guard/bans", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }).then((r) => j<GuardBan>(r)),
  submitTask: (link: string, source = "api") =>
    fetch("/api/tasks", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ link, source }),
    }).then((r) => j<{ task: TaskRecord; reused: boolean }>(r)),
  retryTask: (hash: string) =>
    fetch(`/api/tasks/${hash}/retry`, { method: "POST" }).then((r) => j<TaskRecord>(r)),
  // Stop a task but keep its record: cancelling never erases the history.
  cancelTask: (hash: string) =>
    fetch(`/api/tasks/${hash}/cancel`, { method: "POST" }).then((r) => j<TaskRecord>(r)),
  // Pin (1) or unpin (0) a running task: only the pinned task downloads.
  setTaskPriority: (hash: string, priority: number) =>
    fetch(`/api/tasks/${hash}/priority`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ priority }),
    }).then((r) => j<TaskRecord>(r)),
  // The .torrent the server saved for this task (404 until metadata is known).
  torrentFileUrl: (hash: string) => `/api/tasks/${hash}/torrent`,
  deleteTask: (hash: string, withFiles = false) =>
    fetch(`/api/tasks/${hash}${withFiles ? "?withFiles=true" : ""}`, { method: "DELETE" }),
  getSettings: () => fetch("/api/settings").then((r) => j<Settings>(r)),
  // Settings that FT_* variables override at every boot (field = JSON path).
  getSettingsEnv: () =>
    fetch("/api/settings/env").then((r) => j<{ locked: EnvLock[] }>(r)),
  putSettings: (s: Settings) =>
    fetch("/api/settings", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(s),
    }).then((r) => j<Settings>(r)),
  getRules: () => fetch("/api/rules").then((r) => j<Rule[]>(r)),
  putRules: (rules: Rule[]) =>
    fetch("/api/rules", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(rules),
    }).then((r) => j<Rule[]>(r)),
  // Whether a restart can be offered, and which saved settings wait for one.
  getRestart: () => fetch("/api/restart").then((r) => j<RestartStatus>(r)),
  // Restart the server so restart-only settings apply (needs a login or token).
  restart: () => fetch("/api/restart", { method: "POST" }).then((r) => j<{ status: string }>(r)),
  health: () => fetch("/api/health").then((r) => j<{ version: string; uptime: number; activeTorrents: number; cacheMode: string }>(r)),
  // Whether a newer release exists (cached on the server; never blocks).
  version: () => fetch("/api/version").then((r) => j<UpdateStatus>(r)),
  disk: () =>
    fetch("/api/disk").then((r) =>
      j<{ path: string; available: boolean; totalBytes?: number; freeBytes?: number; usedBytes?: number }>(r)
    ),
  listOrphans: () =>
    fetch("/api/disk/orphans").then((r) =>
      j<{ items: { name: string; sizeBytes: number }[]; totalBytes: number }>(r)
    ),
  cleanOrphans: () =>
    fetch("/api/disk/orphans", { method: "DELETE" }).then((r) =>
      j<{ removed: number; freedBytes: number }>(r)
    ),
  streamUrl: (hash: string, index: number) =>
    `${location.origin}/stream/${hash}/${index}` + (streamToken ? `?token=${encodeURIComponent(streamToken)}` : ""),

  getSecurity: () => fetch("/api/security").then((r) => j<Security>(r)),
  putSecurity: (u: SecurityUpdate) =>
    fetch("/api/security", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(u),
    }).then((r) => j<Security>(r)),
  rotatePlayerKey: () => fetch("/api/security/player-key", { method: "POST" }).then((r) => j<Security>(r)),
  deletePlayerKey: () => fetch("/api/security/player-key", { method: "DELETE" }).then((r) => j<Security>(r)),

  authStatus: () => fetch("/api/auth").then((r) => j<AuthStatus>(r)),
  login: async (password: string) => {
    const res = await fetch("/api/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ password }),
    });
    if (!res.ok) {
      let msg = `${res.status}`;
      try {
        msg = (await res.json()).error || msg;
      } catch {
        /* ignore */
      }
      throw new Error(msg);
    }
  },
  logout: () => fetch("/api/logout", { method: "POST" }),
};

export type WsEvent =
  | { type: "stats"; torrents: TorrentInfo[] }
  | { type: "added"; hash: string; name: string }
  | { type: "dropped"; hash: string }
  | { type: "warning"; hash: string; name: string };

// connectEvents opens the live WebSocket and auto-reconnects.
export function connectEvents(onEvent: (e: WsEvent) => void): () => void {
  let ws: WebSocket | null = null;
  let closed = false;
  let retry: ReturnType<typeof setTimeout>;

  const open = () => {
    const proto = location.protocol === "https:" ? "wss" : "ws";
    ws = new WebSocket(`${proto}://${location.host}/api/events`);
    ws.onmessage = (m) => {
      try {
        onEvent(JSON.parse(m.data));
      } catch {
        /* ignore */
      }
    };
    ws.onclose = () => {
      if (!closed) retry = setTimeout(open, 2000);
    };
    ws.onerror = () => ws?.close();
  };
  open();

  return () => {
    closed = true;
    clearTimeout(retry);
    ws?.close();
  };
}
