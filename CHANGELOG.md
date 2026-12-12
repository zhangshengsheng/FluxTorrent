# Changelog

All notable changes to FluxTorrent are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

Every new option is off by default: an existing install upgrades without any
change in behaviour until you turn something on.

## [Unreleased]

## [0.10.0] - 2026-12-13

This release turns FluxTorrent into a download backend for TSNX
([TorrentShopNX](https://github.com/Langegen/TorrentShopNX)) on the Switch:
downloads run on the server, survive the console going to sleep, and are still
there the next time TSNX asks for the same game.

### Added

- **Durable task ledger.** Every submitted magnet link, torrent URL or bare
  infohash is written to a bbolt database in `/config` before any work starts,
  so a task survives restarts and crashes. States are `running`, `completed`,
  `failed` and `cancelled`, and the Tasks page shows them all as history.
- **Tasks API** on the same port: `POST /api/tasks`, `GET /api/tasks`,
  `GET /api/tasks/{hash}`, `retry`, `cancel`, `priority`, `torrent` (the saved
  `.torrent`) and `DELETE /api/tasks/{hash}`.
- **Only the user can end a task.** A client `drop`/`rem`, the idle sweep, the
  seed-target enforcer and the active-torrent cap all leave running tasks alone;
  cancelling in the UI stops the task and keeps the record as `cancelled`.
- **Waiting for sources.** A submission is registered even when no peer has the
  metadata yet. It shows as "waiting for sources" and starts by itself once a
  peer appears; failed tasks retry forever with a 1→10 minute backoff.
- **Finished games are kept.** Completed content is excluded from disk cleanup,
  re-attached on startup, and answered straight from the ledger on resubmission.
- **Integrity check before answering `completed`.** File sizes on disk are
  compared with a 1% tolerance; a task whose files went missing or got truncated
  is downloaded again instead of being reported as installable.
- **Task diagnostics.** The Tasks page shows peers, trackers and the time data
  last arrived, which is enough to explain a task sitting at 0%.
- **Saved `.torrent` per task** at `<cache path>/.torrents/<hash>.torrent` once
  metadata arrives, for resubmission and troubleshooting.
- **Stall recovery.** After 10 minutes without new data the client drops its
  peers and re-announces to the trackers.
- **Manual priority.** A task can be pinned so it gets the bandwidth first.
- **Batch add.** Paste up to 100 magnet links, torrent URLs or hashes at once
  from the Tasks page; the result reports how many were added, reused or failed.
- **Optional TSNX prefetch handshake** (`FT_TSNX_PREFETCH=1`). Unfinished tasks
  answer "not ready", so TSNX marks them failed and walks the rest of its queue;
  the server downloads everything in parallel and each finished game answers
  `completed` when it is retried.
- **Sortable library**, newest first by default.
- **Simplified Chinese README as the primary document, with an English
  translation.** Both are organised around the TSNX use case: setup, the
  TorrServer endpoints, task rules, importing files downloaded elsewhere, batch
  prefetch and troubleshooting.

### Changed

- **Simplified Chinese is the default UI language**, detected from the browser;
  English and Spanish remain available and the choice is remembered.
- **Playability is no longer decided by file extension.** Only archive payloads
  are rejected; everything else is left to the player, so `.m2ts`, `.mpg` or an
  unknown suffix no longer makes a release look unplayable.
- **Submission and retry answer immediately.** The endpoint no longer waits for
  metadata (capped at 30s) and reports a task as accepted-but-waiting instead.
- **The in-app player entry points are gone.** The HTTP `/stream` endpoint stays:
  it is how TSNX reads a file while installing it.
- Repository, image and issue links point at this fork.

### Fixed

- Copying a task's original link failed over plain HTTP (the clipboard API needs
  a secure context); it now goes through a fallback that also works on a LAN.
- An evicted completed task kept answering `completed` from the ledger.
- Finished games were missing from the library after a restart because they were
  not re-attached to the client.
- A task whose peers had not appeared yet looked dead in the UI: no response, no
  state change, and a retry button that seemed to do nothing.

## [0.4.1] - 2026-12-10

### Fixed

- Disk mode with the download folder on a CIFS/SMB share (e.g. a Samba NAS):
  every piece failed verification ("seeking to start of extent:
  input/output error") and streams never started. Regression in 0.4.0.

## [0.4.0] - 2026-12-10

### Security

- **Strict access control (opt-in).** Player and compatibility routes can be
  gated behind a player key (Bearer, HTTP Basic, `?token=` or a `/k/<key>/`
  URL prefix) or trusted networks, with an optional allow-list that refuses
  every other address. The player key can only play and add, never reach the
  admin API. `FT_ACCESS_RESET=1` recovers from a lock-out.
- **Password login for the UI (opt-in).** Set `FT_AUTH_PASSWORD` to protect
  the UI and `/api/*` with a session cookie; failed logins are throttled per
  IP. Destructive TorrServer actions (`rem`, `set`) require it when it is on.
- `X-Forwarded-For` is honoured only from trusted proxies, so a client can no
  longer fake its address.
- Updated Go (1.27), anacrolix/torrent (v1.66.0) and the base images, fixing
  23 known vulnerabilities reachable from FluxTorrent, including crashes on a
  crafted `.torrent` or peer message.

### Added

- **Stremio streaming server.** The Stremio app can use FluxTorrent as its
  "Streaming server URL": the server shows as online and torrents play
  through it, including in strict mode with the `/k/<key>` prefix.
- **Auto-add trackers to public torrents** (Settings → Network → Trackers,
  off by default). A bare infohash or a magnet without trackers finds peers
  in seconds instead of waiting on DHT. Private torrents never keep a public
  tracker.
- **TorrServer playlists.** `/playlist/{name}.m3u?hash=` and
  `/playlistall/all.m3u`, used by TorrServe's "play all" and its Kodi player.
- **Disk retention and a hard disk cap.** In disk mode, content no longer
  needed is removed after a grace window and the download folder never grows
  past the configured cap.
- **Orphan clean-up** (Settings → Disk cleanup): find and delete files on
  disk that no torrent tracks any more.
- **Restart from the UI** to apply restart-only network options (BitTorrent
  port, DHT, IPv6, µTP, encryption). The header shows when a restart is
  pending. Needs a password or API token.
- The BitTorrent port can be set from Settings.
- Settings shows which fields an `FT_*` variable overrides.
- New Settings layout: one section at a time, controls with units and clear
  "Off" / "Unlimited" values, one save bar for unsaved changes.
- A reload or back/forward keeps the current view and Settings section.

### Changed

- A torrent stays loaded for a while after its last stream closes
  (`releaseDelaySec`, default 60 s, Settings → Playback), so a pause, seek or
  reconnect resumes from the cache instead of starting over. An explicit drop
  still acts at once.
- `HEAD` on a stream answers from the torrent's metadata, without waiting for
  data, with the same headers as `GET`.
- Every compatibility layer resolves a bare infohash the same way: wake it
  from its saved record, or add it by hash if it was never seen (TorrServer
  `/stream` and `/play` used to answer 404).
- The shipped `docker-compose.yml` pulls the published image, applies the
  memory limit and has a health check.
- The compatibility guide lists only the apps tested against FluxTorrent and
  says what each one uses that is not served.

### Fixed

- RAM mode could be OOM-killed on fast, well-seeded torrents: the heap is now
  bounded so memory stays flat.
- A torrent dropped twice at the same time could panic and wedge the engine.
- A stream request arriving while the same torrent was still being added
  answered 404.
- torrent2http `/status`, `/ls` and `/files` could crash when a torrent was
  dropped during the request.
- Files could stay on disk with nothing tracking them after a failed removal.
- A player reconnecting at the exact end of the release delay could land on a
  torrent being dropped.
- The TorrServer `?m3u` playlist used `http://` behind HTTPS and lost the
  `/k/<key>` prefix.

## Earlier versions

See the [GitHub releases](https://github.com/zhangshengsheng/FluxTorrent/releases)
for v0.3.0 and before.

[Unreleased]: https://github.com/zhangshengsheng/FluxTorrent/compare/v0.10.0...HEAD
[0.10.0]: https://github.com/zhangshengsheng/FluxTorrent/compare/v0.4.1...v0.10.0
[0.4.1]: https://github.com/zhangshengsheng/FluxTorrent/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/zhangshengsheng/FluxTorrent/compare/v0.3.0...v0.4.0
