# FluxTorrent

**TorrServer 兼容的 BitTorrent 下载与读取服务：任务在服务端后台完成并保留，客户端随时按需读取。**

[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go)](https://go.dev)
[![Docker](https://img.shields.io/badge/Docker-ready-2496ED?logo=docker)](#快速开始)

**简体中文** | [English](README.en.md)

---

## 目录

- [为什么需要它](#为什么需要它)
- [核心特性](#核心特性)
- [工作方式](#工作方式)
- [快速开始](#快速开始)
- [与 TSNX 对接](#与-tsnx-对接)
- [配置](#配置)
- [任务规则](#任务规则)
- [反吸血与连接封禁](#反吸血与连接封禁)
- [导入已有文件](#导入已有文件)
- [批量预取](#批量预取)
- [接口参考](#接口参考)
- [常见问题](#常见问题)
- [从源码构建](#从源码构建)
- [许可证与免责声明](#许可证与免责声明)

## 为什么需要它

长时间挂机下载不适合放在便携设备上：休眠、切换前台应用、网络抖动都会打断连接，已经拿到的数据也跟着作废。

FluxTorrent 把这件苦活挪到一台常开的机器上（NAS、小主机、家里的 PC 都行，只要能跑 Docker），客户端只负责提交和读取：

- 客户端提交链接后即可离开，下载在服务端进行；
- 完成的内容一直留在磁盘上，不会因为客户端关机、休眠或重连而消失；
- 客户端再次请求同一份内容时，服务端立刻应答「已完成」，直接进入读取流程。

对客户端来说，它面对的就是一个 TorrServer；对服务器来说，它只是把提交上来的种子安静地下完并保留。

## 核心特性

| 特性 | 说明 |
|---|---|
| 后台下载 | 提交即返回，下载与读取解耦，客户端可以随时离开 |
| 断线不丢 | 客户端断开、休眠、服务重启都不影响任务，只有网页上点取消才会停 |
| 永不放弃 | 没有资源不报错，标为「等待资源」，有源后自动开始，失败按 1→10 分钟退避无限重试 |
| 幂等提交 | 同一链接反复提交，运行中复用、已完成直答、失败重建 |
| 完成即保留 | 已完成内容不参与磁盘清理，随时可读 |
| 完整性核对 | 重复提交前核对磁盘文件大小（1% 容差），不合格就重新下载 |
| 可诊断 | 显示 peers、trackers、最后数据时间，卡住时能定位原因 |
| 可复用旧文件 | 其他 BitTorrent 客户端下载过的内容按种子结构放好即可续用 |
| 自动反吸血 | 识别超量下载、重复请求、进度回退、长期只下不上等异常 Peer，按观察/激进/严格模式自动隔离或封禁 |
| 客户端过滤与来访列表 | 可配置客户端黑名单（默认拒绝 `gopeed`）；设置页可查看当前连接与历史来访客户端，并一键拉黑 |
| 强制直连 BT 出口 | 设置页可开启 BT 强制直连，忽略系统代理环境变量，覆盖任何其他代理来源，重启生效 |

## 工作方式

```mermaid
sequenceDiagram
    participant T as TorrServer 客户端
    participant F as FluxTorrent
    participant B as BitTorrent

    T->>F: ① POST /torrents 提交链接
    F-->>T: ② 立即返回，任务已入台账
    F->>B: ③ 后台下载，不占用客户端
    B-->>F: 数据分片
    T->>F: ④ GET /stream 按 Range 读文件
    F-->>T: ⑤ 文件内容，按需读取
```

1. 客户端向本程序 `POST /torrents`（`action=add`）提交磁力链接、种子地址或 BT 哈希。
2. 本程序先把任务写进台账，立刻返回，然后转到后台下载。任务强制使用磁盘存储，文件落在 `/downloads/<种子里的 name>/...`。
3. 下载完成的瞬间，台账状态变成 `completed`，文件原地保留。此刻客户端在不在线都无所谓。
4. 客户端再次请求同一份链接时，台账直接回「已完成」，不重新抓取，也不重新校验整颗种子。
5. 客户端通过 `GET /stream/...` 以 HTTP Range 顺序读取文件内容。

> 整个流程里，唯一的「取消」是你在网页的任务页上点取消。客户端断开、休眠、服务重启，都只是关掉了一个窗口，不等于你不再需要这份内容。

## 快速开始

### Docker Compose（推荐）

```yaml
services:
  fluxtorrent:
    image: ghcr.io/zhangshengsheng/fluxtorrent:latest
    container_name: fluxtorrent
    ports:
      - "7001:7001"          # HTTP：提交、状态、读取
      - "42069:42069/tcp"    # BitTorrent 入站
      - "42069:42069/udp"    # BitTorrent 入站（uTP、DHT）
    volumes:
      - ./config:/config         # 设置与任务台账（bbolt 数据库）
      - ./downloads:/downloads   # 下载内容
    environment:
      - FT_CACHE_MODE=disk
      - FT_CACHE_PATH=/downloads
    restart: unless-stopped
```

```bash
docker compose up -d
```

打开 `http://<服务器IP>:7001` 就能看到界面。

> 两个卷都要挂：`/config` 丢了任务台账就没了，`/downloads` 丢了已下载的内容就没了，两者缺一不可。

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

### 验证

浏览器能打开界面、`curl http://<服务器IP>:7001/echo` 有版本返回，就说明服务已经就绪，可以接着配 TSNX。

## 与 TSNX 对接

### config.ini

在 TSNX 的目录里修改 `config.ini`（只列相关项，其余保持原样）：

```ini
data_mode = torrserver
torrserver_url = http://192.168.1.10:7001
torrserver_login =
torrserver_password =
```

- `data_mode` 必须是 `torrserver`，TSNX 才会连外部服务而不是自己下载。
- `torrserver_url` 填本程序的地址，端口默认 `7001`（对应 `FT_LISTEN_PORT`）。填 `http://`，不要加结尾斜杠。

### 认证

- 没设 `FT_AUTH_PASSWORD` 时，`torrserver_login` 与 `torrserver_password` 留空即可，服务是开放的。
- 设了 `FT_AUTH_PASSWORD`（或 `FT_API_TOKEN`）时，`torrserver_password` 填那个密码，`torrserver_login` 随便写（本程序不校验用户名，只比对密码）。

### 端口与防火墙

| 端口 | 协议 | 用途 |
|---|---|---|
| `7001` | TCP | 提交、状态查询、读取，客户端必须能访问 |
| `42069` | TCP | BitTorrent 入站连接 |
| `42069` | UDP | uTP 与 DHT，一起放行下载更快 |

- 只出不进也能跑，只是主动连入的 peer 少，容易找不到人。
- 走 Docker 时，端口映射要和实际端口一致，否则外面根本连不进来。
- 同一局域网最省事。跨网段或跨公网时，确认中间的路由、防火墙和反向代理都放行了这些端口。

## 配置

所有设置都能在网页里改，并持久化到 `/config`。

> 某个 `FT_*` 变量一旦存在，每次启动都会以它为准。界面上对应该字段会标注「由 FT_… 固定」，改了也只生效到下次重启。

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `FT_LISTEN_HOST` | `0.0.0.0` | HTTP 监听地址 |
| `FT_LISTEN_PORT` | `7001` | HTTP 端口，TSNX 连的就是它 |
| `FT_BT_PORT` | `42069` | BitTorrent 入站端口，TCP 和 UDP 都要放行 |
| `FT_CACHE_MODE` | `ram` | 默认存储模式：`ram` 或 `disk`。任务本身强制走磁盘，与这项无关 |
| `FT_CACHE_SIZE_MB` | `1024` | RAM 模式的分片缓冲上限 |
| `FT_CACHE_PATH` | `/downloads` | 磁盘存储根目录，下载内容存放位置 |
| `FT_READAHEAD_MB` | `64` | 读头前方预读的数据量，影响读取的顺畅程度 |
| `FT_PROXY_PROTOCOL_BT` | _（空）_ | 设为 `direct://` 时 BT 协议（Peer/Tracker/DHT）强制直连，覆盖任何代理来源；修改需重启生效 |
| `FT_API_TOKEN` | _（空）_ | 可选的 Bearer 令牌，供脚本等机器客户端访问 `/api/*` |
| `FT_AUTH_PASSWORD` | _（空）_ | 设置后界面需要登录，TSNX 的 `torrserver_password` 也填它。留空 = 免登录 |
| `FT_AUTH_SESSION_HOURS` | `168` | 网页登录有效期（小时），默认 7 天 |
| `FT_ACCESS_RESET` | _（空）_ | 填 `1` 启动时关闭严格模式并清空允许的网段，用于把自己锁在外面时救急 |
| `FT_CONFIG_DIR` | `/config` | 数据库所在目录 |
| `FT_TSNX_PREFETCH` | _（空）_ | 填 `1` 开启预取模式，未完成任务返回「未就绪」，让 TSNX 跳过队列项。见[批量预取](#批量预取) |
| `FT_HTTP_LOG` | _（空）_ | 填 `1` 后把每个 HTTP 请求打进日志，排查读取问题时用 |

磁盘是这套东西唯一的落脚点：任务提交时就被钉死在磁盘存储上，即使 `FT_CACHE_MODE` 是 `ram`，内容也会完整落在 `FT_CACHE_PATH` 下。把 `FT_CACHE_MODE` 设成 `disk` 只是让界面里的默认模式保持一致。

## 任务规则

任务台账是这套东西的核心，规则如下：

- **提交即入账。** 磁力链接、种子地址、BT 哈希都一样，先写台账再干活，进程挂了也不丢。
- **提交和重试立刻返回。** 拿不到元数据、暂时没有 peer 也不算失败，状态显示「等待资源」，留在后台一直找源，资源一出现就自动开始下载。
- **永远不放弃。** 失败的任务会自动重试，间隔从 1 分钟起逐步拉长，最长 10 分钟一次，没有次数上限。
- **断线不作数。** 客户端断开、`drop` / `rem`、空闲回收、活跃种子数上限，都停不掉一个运行中的任务。
- **重启接着跑。** 进程重启后进行中的任务自动续跑，已经完成的任务重新挂回客户端，随时可读。
- **重复提交幂等。** 同一个种子再提交一次：还在跑就继续跑，已完成就直接由台账应答，失败就重试。
- **只有网页取消才停。** 在任务页点取消，任务停下，记录保留为「已取消」；想彻底抹掉，得点「删除记录」。
- **完成即保留。** 下载完的文件留在磁盘上，磁盘清理会跳过已完成任务的内容，不会自动删掉已完成的内容。
- **完成前先验完整性。** 每次重复提交前会核对磁盘上的文件大小（容差 1%），缺斤少两就放弃「已完成」的旧结论，重新下载，免得客户端读到一半失败。
- **可以手动置顶。** 同时有多个任务时，把想先下完的那个置顶，它会优先拿带宽。
- **卡住会自救。** 连续 10 分钟没有新数据，就断开现有 peer 并重新向 tracker announce，换一批人试试。
- **元数据一到就存种子。** 拿到元数据后会自动把 `.torrent` 存到 `<缓存路径>/.torrents/<hash>.torrent`，以后重新提交或排查问题都用得上。
- **能看能查。** 任务页显示 peers 数、trackers 数和最后一次收到数据的时间，0% 的时候靠这三项判断原因。

## 反吸血与连接封禁

设置页的「反吸血」分区提供自动反吸血与激进连接封禁（Guard），检测、证据、封禁与历史进度都持久化在 `/config` 的 bbolt 数据库中，重启后自动恢复。它**永远不会封禁 FluxTorrent 自身**：与自身 PeerID 相同的连接在所有路径上都被硬编码跳过。

### 运行模式

| 模式 | 行为 |
|---|---|
| 观察 `observe` | 只采集并记录证据，不执行任何自动处罚 |
| 激进 `aggressive`（默认） | 强证据或风险分 ≥ 60 临时封禁；≥ 40 隔离 10 分钟；≥ 20 短时隔离 60 秒 |
| 严格 `strict` | 只有强证据才自动临时封禁（1 小时） |

首次启用有可配置的观察期（默认 24 小时，期间按观察模式运行，只记录证据、不做自动封禁）。观察模式（含首次观察期）下 **每个 Peer 身份累计最多可从本节点下载 100 MB**（`observeAllowBytes`，默认 `104857600` 字节，可在设置页调整），超过后立即断开且重连后不再放行（白名单除外）。在设置页点「结束观察期并立即生效」，或调用 `POST /api/guard/mode` 即可切换并跳过观察期。

### 检测规则

| 规则 | 触发条件（均可在设置页或 `guard.config` 中调整） |
|---|---|
| DET-001 超量下载 | 同一身份（Torrent + PeerID）从本节点实际发送的流量超过种子体积：默认 1.5 倍记录、2 倍强证据、3 倍高风险，且需超过最小流量（默认 64 MiB） |
| DET-002 重复请求已拥有 Piece | 对方已通过 BITFIELD/HAVE 声明拥有该 Piece 却重复请求（排除 1 秒内重传）；默认至少 2 个不同 Piece 且每个至少 2 次 |
| DET-003 进度回退 | 重连后 Piece 集合相对历史最大集合明显丢失（默认历史至少 10 个 Piece、丢失 ≥ 7%） |
| DET-004 进度滞后 | 当前 BT 引擎不提供逐块“发送成功”事件，规则标记为 `unsupported`，不会生成证据或误封 |
| DET-005 持续只下不上 | 观测 ≥ 10 分钟、本节点发给对方 ≥ 64 MiB、对方几乎不回传，同时对方拥有本节点缺少的 Piece 且曾向我们请求数据 |
| DET-006 异常重连 | 时间窗口（默认 300 秒）内同一 Torrent + IP 连接次数超过阈值（默认 10 次） |
| DET-007 客户端指纹矛盾 | PeerID 前缀与客户端名明显矛盾；仅加 10 分，默认不单独封禁 |
| DET-008 已知恶意指纹 | 命中本地维护的客户端名/PeerID 子串，按强证据处理 |
| DET-009 客户端黑名单 | 命中 `net.clientBlacklist`（默认 `["gopeed"]`，显式 `[]` 关闭）；立即断开并封禁其 IP，同时记入 Guard 证据 |
| DET-010 协议异常 | 越界 Piece 索引或非法请求长度：首次隔离，重复出现后升级封禁 |

风险分按「同一规则取最高分、不同规则累加」计算。被有效封禁的连接不再重复产出证据；证据落盘失败时不会执行处罚。

### 处罚与保护

- **递增封禁**：同一目标 30 天内重复命中依次按 1 小时 → 24 小时 → 7 天 → 30 天 → 长期（默认 90 天）递增，序列与长期时长均可配置；到期自动解封。
- **封禁范围**：强证据默认按 Torrent + IP（可通过 `crossPeerIdCorrelation` 关闭，仅封 Torrent + PeerID）；中等证据/短时隔离按较短范围执行。**不会自动扩大到网段**，CIDR 封禁只能人工确认后添加。
- **白名单**：支持 IP、CIDR、客户端名或 PeerID 子串（不区分大小写），白名单优先于自动处罚，但仍会记录证据。
- **人工操作**：设置页可查看在线 Peer 风险视图、「封禁 IP 列表」（汇总客户端黑名单动态封禁的 IP 与 Guard 的 IP/CIDR 封禁）、手动封禁/解封、回滚全部自动封禁；回滚会清除内存风险分，避免同一批证据立即再次触发封禁。
- **来访客户端**：设置 → 网络 → 「来访客户端」同时展示当前连接列表与历史来访记录，可看到客户端名、PeerID 前缀、IP、所属种子、上传/下载流量、风险分与命中规则，并可直接拉黑。

### Guard API

所有 `/api/guard/*` 接口都在同一个 HTTP 端口上，遵循与 `/api/*` 相同的鉴权规则：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/guard/status` | 运行模式、在线/风险 Peer 数、有效封禁、今日自动封禁与恢复数、规则命中统计、规则能力列表 |
| GET | `/api/guard/config` | 读取 Guard 配置 |
| PUT | `/api/guard/config` | 整体更新 Guard 配置（归一化后持久化） |
| GET | `/api/guard/peers` | 当前在线 Peer 的风险快照（流量、进度、风险分、命中规则、封禁状态） |
| GET | `/api/guard/evidence?limit=100` | 结构化证据列表，按时间倒序 |
| GET | `/api/guard/bans` | 封禁记录（含生效/到期/解除/回滚状态与执行结果） |
| GET | `/api/guard/blocked-ips` | 当前生效的 IP/CIDR 封禁汇总（客户端黑名单动态封禁 + Guard 的 IP/CIDR 封禁） |
| POST | `/api/guard/bans` | 人工封禁：支持 `ip_torrent`、`peer_key`、`session`、`network_prefix`；CIDR 需 `cidrConfirmed: true` |
| DELETE | `/api/guard/bans/{id}` | 解除指定封禁（人工解封） |
| POST | `/api/guard/whitelist` | 添加白名单条目 `{"value":"..."}` |
| DELETE | `/api/guard/whitelist/{id}` | 删除白名单条目（按索引或条目值） |
| POST | `/api/guard/mode` | 切换模式 `{"mode":"observe|aggressive|strict"}`，并结束首次观察期 |
| POST | `/api/guard/rollback` | 回滚自动封禁；可传 `{"ruleId":"DET-001"}` 只回滚某条规则 |

来访客户端与实时连接接口：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/api/clients` | 历史来访客户端（客户端名、PeerID 前缀、IP 列表、连接次数、首次/最近时间） |
| GET | `/api/clients/live` | 当前仍在连接的 Peer（客户端名、地址、所属种子、是否做种、下行速率） |

> 说明：当前 BT 引擎不支持按 Peer 精细限速，因此策略中的限速/扼流档位在激进模式下会降级为「断开当前连接 + 短时禁止重连」的隔离动作；所有动作与执行结果都会记录在封禁记录中。

## 导入已有文件

已经用其他 BitTorrent 客户端下载过的内容，可以放到缓存目录里复用，省一次下载。

### 目录要求

- **路径必须是 `/downloads/<种子里的 name>/...`。** 目录名要和种子里的根目录一字不差，目录内部的层级、文件名、大小也要一致。
- 单文件种子没有外层目录，直接把那个文件放在 `/downloads/<文件名>`。

### 对不上会怎样

- 部分客户端会往目录里塞附加文件、改目录名、把子目录拍平。只要结构变了，就对不上种子，程序只能当成没下过，重新下载。想复用就先手工整理成种子里的原样。
- `thunder://` 是私有封装格式，指向的内容和公开种子往往不是同一份，无法按 infohash 对应，这类链接请改用磁力链接提交。

### 怎么校验

放好之后，在客户端里重新请求同一份内容（或者用任务 API 提交同一份链接），程序会把种子里的分片和磁盘上的数据比对，对得上的直接算进进度，只补下对不上的部分。

> 目前没有「一键全量校验」的入口，没法让程序先把整个目录完整扫一遍再告诉你结果。校验是在任务运行过程中按分片发生的，所以判断是否真的能复用，最直接的办法就是提交一次，看进度条是不是一上来就很高。

## 批量预取

TSNX 一次只提交一个下载，其余显示「准备中」，只有前一个结束后才提交下一个（它的队列策略写死在 `queue_policy.h` 里）。如果你排了 10 个任务，后面 9 个的磁力根本不会发到服务器。

### 推荐：在 TSNX 里打开「跳过慢的程序」

TSNX 自带一个「跳过慢的程序」选项。开启后，它会把队列里的磁力依次提交一遍，遇到判定为「慢」的（对我们来说就是还没下完的）直接跳过、继续下一个，于是整队的链接很快就全部到达服务器，服务端并行建任务、后台下载。

这条路径完全在 TSNX 侧完成，服务端不需要任何额外配置，是首选方案。

### 备用：服务端预取开关

如果 TSNX 版本里没有这个选项，或者你不想动它的设置，可以用服务端的 `FT_TSNX_PREFETCH` 开关绕过：

```bash
FT_TSNX_PREFETCH=1
```

开启后，`POST /torrents` 的行为变成：

- 新提交的任务照常写进台账、在后台开始下载；
- 如果这个任务**还没下完**，接口返回「未就绪」，TSNX 会把它标成失败并跳到队列里的下一个；
- 于是整队的链接会在很短时间内全部进入服务器，后台并行下载；
- 当某个任务**已经完成**，接口正常返回，TSNX 直接进入读取流程。

用法：先把开关打开，在 TSNX 里把要下载的内容全部加进队列，等它把队列走空（它们会显示为失败，这是预期行为）。服务器下完后，在 TSNX 里对这些失败项点重试（或重新发起下载），每一个都会命中「已完成」，直接进入读取流程。

> 两点注意：
>
> - 这个开关只适合「批量预取」，日常单个下载时建议关掉，否则 TSNX 里所有任务都会显示失败；
> - 失败项不会自动重试，需要你在 TSNX 里手动点一次——这是 TSNX 侧的行为，服务器无法替它点。

## 接口参考

### TorrServer 兼容接口

以下接口全部挂在同一个 HTTP 端口（默认 `7001`）上：

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `/echo` | 版本探测，客户端用它判断对面是不是 TorrServer |
| POST | `/torrents` | 控制端点：`add` / `list` / `get` / `rem` / `drop` / `set`。TSNX 用 `add` |
| POST | `/settings` | `get` / `set` 设置，做尽力而为的字段映射 |
| GET | `/stream/{name}?link={hash}&index={N}` | 按文件读取内容，支持 HTTP Range |
| GET | `/stream?link={hash}&index={N}` | 同上，不带文件名 |
| GET | `/play/{hash}/{index}` | 读取内容的快捷路径 |
| GET | `/playlist` | 单个种子的 M3U 播放列表 |
| GET | `/playlist/{name}` | 同上，带文件名 |
| GET | `/playlistall/all.m3u` | 所有活动种子的 M3U 总表 |

`index` **从 1 开始**，与 `/torrents` 返回的 `file_stats[].id` 一致，TSNX 正是拿这个 id 来请求 `/stream` 的。传 0 或非数字会被当作第一个文件处理。

> 界面上的播放按钮已经去掉了，但 `/stream` 端点必须保留：客户端读取文件时就是靠它顺序读取的。

### 任务 API

本程序自己的任务接口也在同一个端口上：

```http
POST   /api/tasks                    { "link": "magnet:…", "source"?: … }
GET    /api/tasks                    → 台账全部记录，按时间倒序
GET    /api/tasks/{hash}             → 单条记录
POST   /api/tasks/{hash}/retry       → 重试
POST   /api/tasks/{hash}/cancel      → 停止任务，记录保留为「已取消」
POST   /api/tasks/{hash}/priority    → {"priority":1|0} 手动置顶／取消置顶
GET    /api/tasks/{hash}/torrent     → 已保存的 .torrent 文件
DELETE /api/tasks/{hash}             → 忘记这条记录（?withFiles=true 连文件一起删）
```

带上 `FT_API_TOKEN` 时，请求头加 `Authorization: Bearer <token>`。

## 常见问题

### 任务一直 0%，怎么判断卡在哪？

看任务页的三项：`peers`、`trackers`、最后数据时间。

| 现象 | 判断 | 处理 |
|---|---|---|
| `trackers` 是 0 | 种子没带 tracker，只能靠 DHT 找人 | 慢是正常的，可在设置里打开「自动给公开种子加 Tracker」 |
| `peers` 是 0 且一直不动 | 没人连上 | 检查 `42069` 的 TCP + UDP 是否放行，或资源本身太冷门 |
| `peers` 有，最后数据时间很久不变 | 连接在但不给数据 | 等 10 分钟程序会自动断开并重新 announce |

### 做种时长是 0、分享率也是 0，正常吗？

正常。任务的目的是把内容下完并保留，不是刷分享率，所以这两项对任务没有意义。做种时长和分享率只对私有站点的自动做种、以及自己配的做种规则起作用。

### Tracker 连不上 / 一直找不到 peer。

BT 走的是 TCP 和 UDP，不经过系统里的 HTTP 代理。想让 BT 流量走代理，需要 TUN 模式或全局代理，把 UDP 也一起接管；只设 `HTTP_PROXY` 这类变量对 BT 没有任何作用。

### TSNX 读取时卡住，怎么查？

先看服务端日志：`docker logs -f fluxtorrent`。正常读取时能看到一连串 `/stream` 请求。

| 现象 | 原因 | 处理 |
|---|---|---|
| 完全没有 `/stream` 请求 | 请求没到服务端 | 检查 `torrserver_url`、防火墙、`7001` 端口映射 |
| 有请求但很快报错 | 任务状态或文件有问题 | 确认任务是 `completed`，文件确实还在磁盘上 |
| 请求里的 `index` 不对 | 编号约定不符 | index 从 1 开始，对应 `/torrents` 的 `file_stats[].id` |

需要更细的请求记录时，加环境变量 `FT_HTTP_LOG=1` 再重启，每个请求都会打进日志。

### 界面是什么语言？

默认简体中文。右上角可以切到英文或西班牙文，选择会被浏览器记住。

### 能不能当普通下载器用？

可以，它就是个 TorrServer，磁力链接提交进来就会下。只是它没有做种刷数据的取向，下载完就停在那儿等人来读。

## 从源码构建

需要 Go 1.27+ 和 Node 18+。

```bash
# 1. 构建要嵌进二进制的界面
cd web && npm install && npm run build && cd ..

# 2. 构建单二进制
go build -o fluxtorrent ./cmd/fluxtorrent

# 3. 运行
FT_CONFIG_DIR=./config FT_CACHE_MODE=disk FT_CACHE_PATH=./downloads ./fluxtorrent
```

也可以直接 `docker build -t fluxtorrent .`，多阶段构建：Node 构建界面 → Go 嵌入 → 精简的运行镜像。

现成镜像：`ghcr.io/zhangshengsheng/fluxtorrent:latest`（linux/amd64 与 linux/arm64），由仓库的 GitHub Actions 在推送 `main` 时构建。

## 许可证与免责声明

本项目以 [Apache-2.0](LICENSE) 许可证发布，你可以按该许可证的条款使用、修改和再分发。

### 合规使用

本程序只是一个协议转换与本地缓存服务：把 BitTorrent 数据下载到本地磁盘，再通过 HTTP Range 提供给客户端读取。它**不提供、不托管、不索引、不搜索任何内容**，不附带种子文件、Tracker、索引站地址或下载源，也无法预知使用者会提交什么链接。

请仅把它用于你有权获取和使用的内容，例如你自己拥有权利的作品、已获得授权的内容，或按当地法律属于公有领域、合理使用范围的内容。未经权利人许可下载或传播受著作权保护的作品，在多数司法辖区可能构成侵权甚至违法，相应后果由使用者自行承担。

如果你认为本项目或其文档侵犯了你的权利，请通过仓库的 Issue 或仓库资料中的联系方式告知，我们会及时处理。

### 来源与担保

它建立在前人的工作上：上游项目 [jodacame/FluxTorrent](https://github.com/jodacame/FluxTorrent)，Torrent 引擎 [anacrolix/torrent](https://github.com/anacrolix/torrent)，以及 TorrServer 接口的最初设计者 [YouROK/TorrServer](https://github.com/YouROK/TorrServer)。TSNX 由 [Langegen](https://github.com/Langegen/TorrentShopNX) 开发，与本项目没有隶属关系；本项目只实现了与其通信所需的 TorrServer 兼容接口。

软件按「现状」提供，不附带任何明示或暗示的担保（完整条款见 [LICENSE](LICENSE)）。在法律允许的最大范围内，作者和贡献者不对使用本软件产生的任何后果负责。

**你对**通过它提交、下载、保存和分发的内容**负全部责任**，也有责任确保自己的用法符合所在地的法律法规，以及你所连接的 Tracker 或网络的使用条款。请只把它用于你有权获取和使用的内容。
