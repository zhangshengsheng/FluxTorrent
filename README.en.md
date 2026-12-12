# FluxTorrent

**A TorrServer-compatible BitTorrent service: downloads run in the background on your server and stay there, ready whenever a client reads them.**

[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go)](https://go.dev)
[![Docker](https://img.shields.io/badge/Docker-ready-2496ED?logo=docker)](#quick-start)

[简体中文](README.md) | **English**

---

## Contents

- [Why you need it](#why-you-need-it)
- [Highlights](#highlights)
- [How it works](#how-it-works)
- [Quick start](#quick-start)
- [Connecting TSNX](#connecting-tsnx)
- [Configuration](#configuration)
- [Task rules](#task-rules)
- [Importing existing files](#importing-existing-files)
- [Batch prefetch](#batch-prefetch)
- [API reference](#api-reference)
- [FAQ](#faq)
- [Building from source](#building-from-source)
- [License and disclaimer](#license-and-disclaimer)

## Why you need it

Leaving a download running on a portable device rarely works: sleep, switching apps, or a flaky network drops the connection and whatever had been fetched is wasted.

FluxTorrent moves that work to a machine that stays on (a NAS, a mini PC, or a home server that can run Docker). The client only submits and reads:

- the client submits a link and can leave; the downloading happens on the server;
- finished content stays on disk, so it survives the client being turned off, sleeping, or reconnecting;
- when the client asks for the same content again, the server answers "already complete" and goes straight to reading.

To the client this is just a TorrServer. To the server it is a bunch of torrents quietly finishing and staying in place.

## Highlights

| Feature | What it means |
|---|---|
| Background downloads | Submission returns instantly; downloading and reading are decoupled, so the client can leave at any time |
| Survives disconnects | Client disconnects, sleep, and restarts do not affect tasks. Only cancelling in the web UI stops one |
| Never gives up | No sources is not an error; the task waits and starts on its own once sources appear. Failures retry with 1→10 minute backoff, indefinitely |
| Idempotent submission | Submit the same link again: reuse if running, answer from the ledger if complete, rebuild if failed |
| Finished means kept | Completed content is excluded from cleanup and stays readable |
| Integrity check | File sizes on disk are checked with 1% tolerance before claiming completion again; short files are re-downloaded |
| Diagnosable | Peer count, tracker count, and last data time make a stuck task explainable |
| Reuses existing data | Content downloaded by another BitTorrent client can be reused if the layout matches the torrent |

## How it works

```mermaid
sequenceDiagram
    participant T as TorrServer client
    participant F as FluxTorrent
    participant B as BitTorrent

    T->>F: ① POST /torrents (link)
    F-->>T: ② returns immediately, task recorded
    F->>B: ③ background download, client idle
    B-->>F: pieces
    T->>F: ④ GET /stream (HTTP Range)
    F-->>T: ⑤ file bytes, read on demand
```

1. The client sends the magnet link, torrent URL or BT hash to this program via `POST /torrents` (`action=add`).
2. The program records the task in its ledger and returns immediately, then downloads in the background. Tasks are pinned to disk storage, and files land under `/downloads/<name from the torrent>/...`.
3. The moment the download finishes, the ledger marks it `completed` and the files stay in place. It does not matter whether the client is online at that point.
4. When the client asks for the same link again, the ledger answers "completed" directly — no re-fetching, no re-hashing of the whole torrent.
5. The client reads the file over HTTP Range requests through `GET /stream/...`.

> The only thing that cancels a task is you pressing cancel on the web task page. A client disconnecting, the device sleeping, or the server restarting only closes a window; it does not mean you no longer need the content.

## Quick start

### Docker Compose (recommended)

```yaml
services:
  fluxtorrent:
    image: ghcr.io/zhangshengsheng/fluxtorrent:latest
    container_name: fluxtorrent
    ports:
      - "7001:7001"          # HTTP: submission, status, reads
      - "42069:42069/tcp"    # BitTorrent inbound
      - "42069:42069/udp"    # BitTorrent inbound (uTP, DHT)
    volumes:
      - ./config:/config         # settings and the task ledger (bbolt)
      - ./downloads:/downloads   # downloaded content
    environment:
      - FT_CACHE_MODE=disk
      - FT_CACHE_PATH=/downloads
    restart: unless-stopped
```

```bash
docker compose up -d
```

Then open `http://<server-ip>:7001`.

> Both volumes matter: lose `/config` and the task ledger is gone, lose `/downloads` and the downloaded content is gone.

### docker run

```bash
docker run -d --name fluxtorrent \
  -p 7001:7001 -p 42069:42069/tcp -p 42069:42069/udp \
  -v "$PWD/config:/config" \
  -v "$PWD/downloads:/downloads" \
  -e FT_CACHE_MODE=disk \
  --restart unless-stopped \
  ghcr.io/zhangshengsheng/fluxtorrent:latest
```

### Verify

If the UI opens in a browser and `curl http://<server-ip>:7001/echo` returns a version, the service is ready for the TSNX setup below.

## Connecting TSNX

### config.ini

Edit `config.ini` in the TSNX folder on the Switch (only the relevant entries are shown; leave the rest alone):

```ini
data_mode = torrserver
torrserver_url = http://192.168.1.10:7001
torrserver_login =
torrserver_password =
```

- `data_mode` must be `torrserver`, otherwise TSNX downloads on the console instead of using an external service.
- `torrserver_url` is the address of this program; the default port is `7001` (matching `FT_LISTEN_PORT`). Use `http://` and no trailing slash.

### Authentication

- If `FT_AUTH_PASSWORD` is not set, leave both credentials blank and the service is open.
- If `FT_AUTH_PASSWORD` (or `FT_API_TOKEN`) is set, put that password in `torrserver_password`. `torrserver_login` can be anything; the username is not checked, only the password.

### Ports and firewall

| Port | Protocol | Purpose |
|---|---|---|
| `7001` | TCP | Submission, status queries, and reads. Must be reachable from the client |
| `42069` | TCP | Inbound BitTorrent connections |
| `42069` | UDP | uTP and DHT. Opening it as well makes downloads faster |

- Outbound-only works, but fewer peers can connect to you, so peers are harder to find.
- With Docker, the published ports must match the real ones, or nothing outside can connect.
- Same LAN is the easiest setup. Across subnets or over the internet, make sure routers, firewalls, and reverse proxies all allow these ports.

## Configuration

Everything can be changed in the web UI and is persisted to `/config`.

> Once an `FT_*` variable exists, it wins on every start. The matching field in the UI is marked as fixed by it, and edits there only last until the next restart.

| Variable | Default | Description |
|---|---|---|
| `FT_LISTEN_HOST` | `0.0.0.0` | HTTP listen address |
| `FT_LISTEN_PORT` | `7001` | HTTP port; this is what the client connects to |
| `FT_BT_PORT` | `42069` | BitTorrent inbound port, both TCP and UDP |
| `FT_CACHE_MODE` | `ram` | Default storage mode: `ram` or `disk`. Tasks always use disk regardless |
| `FT_CACHE_SIZE_MB` | `1024` | Piece buffer limit in RAM mode |
| `FT_CACHE_PATH` | `/downloads` | Disk storage root; downloaded content is stored here |
| `FT_READAHEAD_MB` | `64` | Read-ahead ahead of the read head, which affects how smooth reads feel |
| `FT_API_TOKEN` | _(empty)_ | Optional bearer token for scripts and other machine clients using `/api/*` |
| `FT_AUTH_PASSWORD` | _(empty)_ | When set, the UI requires a login and TSNX's `torrserver_password` should be the same value. Empty means no login |
| `FT_AUTH_SESSION_HOURS` | `168` | Web session lifetime in hours (7 days by default) |
| `FT_ACCESS_RESET` | _(empty)_ | Set to `1` to disable strict mode and clear allowed networks at startup, for when you have locked yourself out |
| `FT_CONFIG_DIR` | `/config` | Directory holding the database |
| `FT_TSNX_PREFETCH` | _(empty)_ | Set to `1` to enable prefetch mode: unfinished tasks answer "not ready" so TSNX skips ahead in its queue. See [Batch prefetch](#batch-prefetch) |
| `FT_HTTP_LOG` | _(empty)_ | Set to `1` to log every HTTP request, useful when debugging reads |

For this program disk is the only destination: tasks are pinned to disk storage at submission, so even with `FT_CACHE_MODE=ram` the content is written completely under `FT_CACHE_PATH`. Setting `FT_CACHE_MODE=disk` only keeps the UI default consistent.

## Task rules

The ledger is the heart of this thing. The rules:

- **Recorded on submission.** Magnet links, torrent URLs, and bare BT hashes all behave the same: write the ledger first, then work. A crash does not lose the task.
- **Submission and retry return immediately.** Missing metadata or no peers yet is not a failure; the task shows "waiting for sources" and keeps looking in the background, starting the download as soon as sources appear.
- **Never gives up.** Failed tasks retry automatically, starting at 1 minute and backing off to at most every 10 minutes, with no attempt limit.
- **Disconnects do not count.** A client disconnecting, `drop` / `rem`, idle cleanup, and the active torrent limit cannot stop a running task.
- **Survives restarts.** In-flight tasks resume after a restart, and completed tasks are re-attached to the client so they can be read at any time.
- **Idempotent resubmission.** Submit the same torrent again: still running means it keeps running, completed answers straight from the ledger, failed is retried.
- **Only the web UI cancels.** Press cancel on the task page and the task stops, keeping the record as cancelled. To erase it entirely, use "delete record".
- **Finished means kept.** Completed files stay on disk; cleanup skips content belonging to completed tasks, so completed content is never deleted automatically.
- **Integrity check before claiming completion.** Before answering "completed" again, the file sizes on disk are checked with a 1% tolerance. If anything is short, the old conclusion is dropped and the torrent is downloaded again, so the client does not fail halfway through a read.
- **Manual pinning.** When several tasks are active, pin the one you want first and it gets the bandwidth.
- **Self-recovery when stuck.** After 10 minutes without new data, existing peers are dropped and trackers are re-announced to try a different set of peers.
- **Torrent saved as soon as metadata arrives.** Once metadata is available the `.torrent` is stored at `<cache path>/.torrents/<hash>.torrent`, useful for resubmission and troubleshooting.
- **Visible and diagnosable.** The task page shows peer count, tracker count, and the last time data arrived, which is enough to explain a task sitting at 0%.

## Importing existing files

Content you already downloaded with another BitTorrent client can be placed in the cache directory and reused, saving a full download.

### Directory requirements

- **The path must be `/downloads/<name from the torrent>/...`.** The directory name must match the torrent's root directory exactly, and the layout, file names, and sizes inside must match too.
- Single-file torrents have no outer directory; put the file at `/downloads/<file name>`.

### What breaks reuse

- Some clients drop extra files into the folder, rename directories, and flatten subdirectories. Any structural change means the data no longer matches the torrent, and the program can only treat it as not downloaded. Rearrange it to match the torrent first if you want to reuse it.
- `thunder://` is a private wrapper format whose content is often not the same as a public torrent and cannot be matched by infohash. Submit such links as a magnet link instead.

### How verification happens

Once files are in place, request the same content from the client again (or submit the same link through the task API). The program compares the torrent's pieces against the data on disk, counts matching data toward progress, and only downloads what does not match.

> There is no "verify everything" button: you cannot ask the program to scan the whole directory and report the result up front. Verification happens piece by piece while the task runs, so the most direct way to tell whether reuse worked is to submit once and see whether progress starts high.

## Batch prefetch

TSNX submits one download at a time and shows the rest as "preparing"; the next one is only submitted after the previous finishes (its queue policy is hardcoded in `queue_policy.h`). Queue 10 tasks and the magnets of the last 9 never reach the server.

### Recommended: enable "skip slow programs" in TSNX

TSNX has a "skip slow programs" option. When enabled it submits the queue's magnets one after another, skipping anything it judges slow (for us: anything not finished yet) and moving on. The whole queue's links therefore reach the server quickly, and the server creates tasks in parallel and downloads them in the background.

This path happens entirely on the TSNX side and needs no server configuration, so it is the preferred option.

### Fallback: the server-side prefetch switch

If your TSNX build lacks that option, or you would rather not touch its settings, the server has an `FT_TSNX_PREFETCH` switch that works around the same limit:

```bash
FT_TSNX_PREFETCH=1
```

With it enabled, `POST /torrents` behaves like this:

- a newly submitted task is still recorded and starts downloading in the background;
- if the task is **not finished yet**, the endpoint answers "not ready", so TSNX marks it failed and moves to the next item in the queue;
- the whole queue's links therefore land on the server within a short time and download in parallel;
- once a task **is completed**, the endpoint answers normally and TSNX goes straight to reading.

To use it: enable the switch, add every item you want to TSNX's queue, and let the queue drain (they will show as failed, which is expected). When the server has finished them, retry those failed entries in TSNX (or start the download again); each one hits "completed" and goes straight to reading.

> Two caveats:
>
> - the switch is only meant for batch prefetch. For everyday single downloads, turn it off, otherwise everything in TSNX shows as failed;
> - failed entries are not retried automatically; you have to tap them in TSNX once. That is TSNX behaviour and the server cannot do it for you.

## API reference

### TorrServer-compatible endpoints

All of these live on the same HTTP port (default `7001`):

| Method | Path | Purpose |
|---|---|---|
| GET | `/echo` | Version probe; clients use it to detect a TorrServer |
| POST | `/torrents` | Control endpoint: `add` / `list` / `get` / `rem` / `drop` / `set`. TSNX uses `add` |
| POST | `/settings` | `get` / `set` settings, with best-effort field mapping |
| GET | `/stream/{name}?link={hash}&index={N}` | File contents with HTTP Range support |
| GET | `/stream?link={hash}&index={N}` | Same, without the file name |
| GET | `/play/{hash}/{index}` | Shortcut for reading contents |
| GET | `/playlist` | M3U playlist for a single torrent |
| GET | `/playlist/{name}` | Same, with the file name |
| GET | `/playlistall/all.m3u` | Combined M3U of all active torrents |

`index` is **1-based** and matches `file_stats[].id` returned by `/torrents`, which is the id TSNX uses when requesting `/stream`. Passing `0` or a non-numeric value falls back to the first file.

> The play buttons are gone from the UI, but `/stream` must stay: clients read files through it sequentially.

### Task API

The program's own task endpoints are on the same port:

```http
POST   /api/tasks                    { "link": "magnet:…", "source"?: … }
GET    /api/tasks                    → all ledger records, newest first
GET    /api/tasks/{hash}             → a single record
POST   /api/tasks/{hash}/retry       → retry
POST   /api/tasks/{hash}/cancel      → stop the task, keep the record as cancelled
POST   /api/tasks/{hash}/priority    → {"priority":1|0} pin or unpin
GET    /api/tasks/{hash}/torrent     → the saved .torrent file
DELETE /api/tasks/{hash}             → forget the record (?withFiles=true deletes the files too)
```

With `FT_API_TOKEN` set, send `Authorization: Bearer <token>`.

## FAQ

### A task is stuck at 0% — how do I tell what is wrong?

Look at three values on the task page: `peers`, `trackers`, and the last data time.

| Symptom | Meaning | What to do |
|---|---|---|
| `trackers` is 0 | The torrent carries no tracker and can only find peers via DHT | Slow is normal; enable "automatically add trackers to public torrents" in settings |
| `peers` is 0 and never moves | Nobody connected | Check that TCP and UDP `42069` are open, or that the resource is unpopular |
| `peers` is non-zero but the last data time is stale | Peers are connected but not sending | Wait 10 minutes; the program disconnects and re-announces automatically |

### Seeding time and ratio are 0 — is that normal?

Yes. The point of a task is to finish the content and keep it, not to build ratio, so those two numbers mean nothing here. They only matter for private-tracker auto-seeding and for seeding rules you configure yourself.

### Trackers are unreachable / no peers at all.

BitTorrent uses TCP and UDP and does not go through an HTTP proxy configured on the system. To route BT traffic through a proxy you need TUN mode or a global proxy that also captures UDP; setting `HTTP_PROXY` and similar variables does nothing for BT.

### Reading in TSNX hangs — where do I look?

Start with the server log: `docker logs -f fluxtorrent`. A healthy read shows a stream of `/stream` requests.

| Symptom | Cause | What to do |
|---|---|---|
| No `/stream` requests at all | The request never arrived | Check `torrserver_url`, the firewall, and the `7001` port mapping |
| Requests arrive and fail quickly | Task state or files are wrong | Confirm the task is `completed` and the files are still on disk |
| The `index` in requests looks wrong | Numbering convention mismatch | Indexes are 1-based and match `file_stats[].id` from `/torrents` |

For detailed request logging, set `FT_HTTP_LOG=1` and restart; every request is then logged.

### What language is the UI in?

Simplified Chinese by default. The language menu in the top right switches to English or Spanish, and the choice is remembered per browser.

### Can I use it as a normal downloader?

Yes, it is just a TorrServer: submit a magnet and it downloads. It has no interest in seeding for ratio, so finished torrents simply sit there waiting to be read.

## Building from source

Requires Go 1.27+ and Node 18+.

```bash
# 1. Build the UI that gets embedded in the binary
cd web && npm install && npm run build && cd ..

# 2. Build the single binary
go build -o fluxtorrent ./cmd/fluxtorrent

# 3. Run it
FT_CONFIG_DIR=./config FT_CACHE_MODE=disk FT_CACHE_PATH=./downloads ./fluxtorrent
```

You can also run `docker build -t fluxtorrent .` — a multi-stage build: Node builds the UI, Go embeds it, and a slim runtime image is produced.

Prebuilt images: `ghcr.io/zhangshengsheng/fluxtorrent:latest` (linux/amd64 and linux/arm64), built by GitHub Actions on every push to `main`.

## License and disclaimer

Released under the [Apache-2.0](LICENSE) license; you may use, modify, and redistribute it under those terms.

### Acceptable use

This program is a protocol bridge and local cache: it downloads BitTorrent data to local disk and serves it to clients over HTTP Range requests. It **does not provide, host, index, or search any content**, ships with no torrent files, trackers, indexer addresses, or download sources, and cannot know what links a user will submit.

Use it only for content you have the right to obtain and use, such as works you own, content you are licensed to access, or material that is in the public domain or covered by fair use where you live. Downloading or sharing copyrighted works without the rightsholder's permission may be unlawful in many jurisdictions, and that responsibility rests with the user.

If you believe this project or its documentation infringes your rights, please contact us through the repository's issues or the contact details in the repository profile, and we will respond promptly.

### Provenance and warranty

It builds on the work of others: the upstream project [jodacame/FluxTorrent](https://github.com/jodacame/FluxTorrent), the torrent engine [anacrolix/torrent](https://github.com/anacrolix/torrent), and [YouROK/TorrServer](https://github.com/YouROK/TorrServer), which designed the original TorrServer API. TSNX is developed by [Langegen](https://github.com/Langegen/TorrentShopNX) and is not affiliated with this project; this project only implements the TorrServer-compatible endpoints needed to talk to it.

The software is provided "as is", without warranty of any kind, express or implied (see [LICENSE](LICENSE) for the full terms). To the maximum extent permitted by law, the authors and contributors are not liable for any consequences of using this software.

**You are fully responsible** for what you submit, download, store, and distribute through it, and for making sure your use complies with the laws where you live and with the terms of the trackers or networks you connect to. Use it only for content you have the right to obtain and use.
