<div align="center">

# ◖ FluxTorrent

**简体中文** · [English](README.en.md)

**简洁高效的自托管服务，在 BitTorrent 和 HTTP 之间做流媒体桥接，自带 Web 界面。**

按需把磁力链接／infohash 变成可拖动进度的 HTTP 流，任何播放器（mpv、VLC、Infuse…）都能直接播。
专注、现代、**对私有站点友好**，还**兼容客户端已经在用的那些 API**（TorrServer、Stremio、torrent2http）。
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go)](https://go.dev)
[![Docker](https://img.shields.io/badge/Docker-ready-2496ED?logo=docker)](#快速开始docker-推荐)
[![Issues](https://img.shields.io/badge/issues-welcome-3fb950)](https://github.com/zhangshengsheng/FluxTorrent/issues)

![FluxTorrent — 快速预览](docs/screenshots/demo.gif)

<sub>演示片库里的影片都是知识共享授权的（Blender 开源电影）。</sub>

</div>

---

## 目录

- [这是什么](#这是什么)
- [私有站点优先](#私有站点优先)
- [功能特性](#功能特性)
- [与其他方案对比](#与其他方案对比)
- [快速开始（Docker 推荐）](#快速开始docker-推荐)
- [配置说明](#配置说明)
- [按来源规则](#按来源规则)
- [兼容性](#兼容性)
- [API](#api)
- [任务台账](#任务台账)
- [最近更新](#最近更新)
- [从源码构建](#从源码构建)
- [技术栈](#技术栈)
- [路线图](#路线图)
- [参与贡献](#参与贡献)
- [安全](#安全)
- [许可证](#许可证)
- [免责声明](#免责声明)
- [由 AI 构建](#由-ai-构建)

---

## 这是什么

FluxTorrent 只做一件事，并且把它做好：**按需把种子变成一个可拖动进度的 HTTP 地址**。
配合分片优先级策略，起播快、拖动也不卡。它是*轻量流媒体引擎*，不是下载管理器。

贴一个磁力链接，FluxTorrent 只抓播放器当下需要的那部分分片（大致是当前位置前后），
再对外暴露标准的 **HTTP Range** 接口，任何视频播放器都认。除此之外，还有内存上限、智能做种、按来源规则，以及一整套清爽的 Web 界面。

**设计目标：**稳定、高效、单一职责、简单。所有功能都为播放服务，并守住一条底线：让一台小机器长期在线也不难受——
启动是幂等的（种子要么在跑，要么已经彻底移除，不会卡在 *"正在找 peer… 0/0"* 这种僵尸状态）；
**RAM 环形缓冲有上限**，内存占用可预估；播放结束自动释放，不会越堆越多；找不到 peer 就快速失败，而不是一直挂着。

这个领域最早由 **[TorrServer](https://github.com/YouROK/TorrServer)**、**[Stremio](https://www.stremio.com/)**
和 **torrent2http** 开出来，FluxTorrent 沿用了它们的 **API**，所以现成的客户端改个地址就能用。

## 为 TSNX 而生的后台下载

这一版加入的任务台账，最初是为了配合 **TSNX（Torrent Shop NX）** 下载 Switch 游戏：TSNX 走 TorrServer
接口提交种子，可 Switch 的存储和网络都经不起长时间挂着下载。

- 在 TSNX 里点了下载之后，**哪怕把客户端关掉、Switch 休眠或断网，任务也会在后台把整个游戏下完**，
  不会因为你离开页面就停；
- 下次在 TSNX 里**再点同一个游戏，FluxTorrent 会直接从台账把已完成的任务返回去**，
  既不重新抓取，也不重新校验整个种子，TSNX 拿到完整文件就能进入安装流程；
- 中途就算服务重启，进行中的任务也会自动续跑，跑完之后照样按上面这条幂等返回。

这也是任务「只有你在网页上取消才会停」的原因：对 TSNX 来说，客户端断开只是关掉了观看／等待的那个窗口，
并不等于你不要这个游戏了。

## 私有站点优先

多数种子串流工具对私有站（PT）只是顺带支持一下，FluxTorrent 从一开始就把
**私有站点当成一等公民**：

- **自动识别私有种子**（BEP27 的 `private` 标记）——不用按站点一个个配置。
- **智能做种，满足分享率／时长要求**——私有种子会一直做种，直到达到你设定的**分享率 _或_ 做种时长**
  （先到者为准）才释放。这就是经典的 HR（hit-and-run）规则，由程序替你盯着。进度会持久化，重启后接着做种。
- **强制走磁盘存储**（RAM 会丢掉分片，没法做种），并且下载完整内容——有东西才谈得上分享。
- **不外泄**——私有种子一律不使用 DHT/PEX/LSD（协议层面强制），你还可以**强制开启头加密**，绕过运营商对 BT 的封锁。
- **按来源规则**还能对任意来源做细调（做种目标、存储模式、连接数上限），私有站的额外要求也好应付。

这些都可以在 **设置 → 私有站点** 里调整（或关掉）。

## 功能特性

- 🎬 **即时串流**——磁力链接／infohash 直接变成可拖动进度的 HTTP 流（`206 Partial Content`），起播快、拖动顺。
- 🧠 **缓存有上限**——纯 **RAM**（大小由内存上限决定的环形缓冲）或 **磁盘**（路径可配）。
- 🔒 **私有站智能做种**——自动识别，按分享率／时长做种后释放，重启不丢进度。
- 🧭 **按来源规则**——`reject` / `prefer` / `forceDisk` / `forceRam` / `keepSeed`（外加单种子连接数上限），按顺序匹配、先命中者生效，都能在界面里改。
- 📦 **压缩包识别**——能认出播放器打不开的 RAR/ZIP/分卷包；通过网络提交的任务不受这条限制，照样下载。
- 🔌 **即插即用兼容**——实现了 **TorrServer**、**Stremio** 和 **torrent2http** 的 API，现有客户端改个地址就能接上（[细节](docs/COMPATIBILITY.md)）。
- 🖥️ **Web 界面**——种子列表可排序、分栏可拖拽、详情分页显示，WebSocket 实时推送状态，还有**深色主题**和**多语言（中文／英文／西班牙文，可扩展）**。
- 👁️ **全程可见**——当前是串流还是做种、命中了哪条规则、来源（做种者），以及**正在播的是哪个客户端**（播放器 + IP），一眼就能看清。
- 🚦 **速度与网络控制**——全局上下行限速、连接数上限、DHT/IPv6/µTP、头加密、空闲断连超时，以及可选的公开种子（公开站自动加，私有站绝不加）。
- 🪶 **单二进制、单容器**——界面用 `go:embed` 打进二进制，镜像约 25 MB，空闲时资源占用极低，退出也干净。

|  |  |
|---|---|
| ![媒体库](docs/screenshots/library.png) | ![种子详情](docs/screenshots/detail.png) |
| **媒体库**——一眼分清串流与做种 | **详情分页**——文件、来源、Tracker、播放客户端 |
| ![按来源规则编辑器](docs/screenshots/rules.png) | ![设置](docs/screenshots/settings.png) |
| **按来源规则编辑器** | **易上手的设置页** |
| ![Trackers](docs/screenshots/trackers.png) | ![手机端自适应](docs/screenshots/mobile.png) |
| **正在使用的 Tracker**（passkey 已脱敏） | **自适应**——手机上也能用 |

## 与其他方案对比

客观说说 FluxTorrent 的定位。下面这些产品都不错，只是目标不同——
FluxTorrent 是**只专注单一职责的引擎**，不是媒体中心。

| | **FluxTorrent** | TorrServer | Stremio（server） | torrent2http / Peerflix |
|---|:---:|:---:|:---:|:---:|
| 主要定位 | 种子 → HTTP **串流引擎** | 种子 → HTTP 串流服务 | 媒体中心 + 串流服务 | 极简种子 → HTTP 命令行工具 |
| 有界 RAM 缓存 | ✅ 环形缓冲 | ✅ | ⚠️ 磁盘/临时文件 | ❌ |
| 磁盘模式 + 做种 | ✅ | ✅ | ✅ | 部分支持 |
| **私有站智能做种**（分享率／时长，自动） | ✅ | ❌ | ❌ | ❌ |
| **按来源规则** | ✅ | ❌ | ❌ | ❌ |
| 现代 Web 界面 | ✅ | ⚠️ 简陋 | ✅（完整 App） | ❌ |
| 兼容**别的服务端的 API** | ✅ TorrServer · Stremio · torrent2http | — | — | — |
| 能看到正在播的客户端（播放器 + IP） | ✅ | ❌ | ❌ | ❌ |
| 敢暴露到公网（登录、播放密钥、网段白名单） | ✅ 可选开启 | ⚠️ 基础认证 | ❌ | ❌ |
| 磁盘上限 + 自动清理 | ✅ | ⚠️ | ⚠️ | ❌ |
| 转码 | ❌ *（设计如此）* | ❌ | ✅ | ❌ |
| 目录／索引器／插件 | ❌ *（设计如此）* | ❌ | ✅ | ❌ |
| 单二进制／小容器 | ✅ 约 25 MB | ✅ | ⚠️ 与 App 打包在一起 | ✅ |
| 生态与成熟度 | 🌱 年轻，已用[真实客户端](docs/COMPATIBILITY.md#tested-apps)验证 | 🏆 体量大，久经考验 | 🏆 很大 | 成熟但小众 |

**先想清楚自己要什么：**

- 想要**完整媒体中心**，有目录、插件和转码？→ 选 **Stremio**。
- 想要**久经考验**、Android/Kodi 客户端支持最广、社区最大的？→ 选 **TorrServer**。
- 想要一个**专注、内存有上限**的引擎，在**私有站**上当好公民，自带**按来源规则**和干净的界面，
  可以**安全地**挂在反向代理后面，还能**直接接进为上面那些工具写的客户端**（Stremio、TorrServe、Lampa，
  以及 Moisa 这类插件）？→ 这正是 **FluxTorrent** 想发力的地方。它的社区还比 TorrServer 小，
  也有少数 TorrServer 的扩展能力没有实现（见[已验证 App](docs/COMPATIBILITY.md#tested-apps)）——
  这是明摆着的取舍。

## 快速开始（Docker 推荐）

```bash
docker run -d --name fluxtorrent \
  -p 7001:7001 \
  -p 42069:42069 \
  -v "$PWD/config:/config" \
  -v "$PWD/downloads:/downloads" \
  --restart unless-stopped \
  ghcr.io/zhangshengsheng/fluxtorrent:latest
```

打开 **http://localhost:7001**，贴上磁力链接，点播放。播放器只要指向
`http://<host>:7001/stream/<hash>/<index>` 就能播。

> 镜像由本仓库的 GitHub Actions 自动构建（linux/amd64 + linux/arm64），推到 `main` 就会更新
> `ghcr.io/zhangshengsheng/fluxtorrent:latest`。如果包是私有的，先去 GitHub Packages 里把它设为公开，
> 或者 `docker login ghcr.io` 之后用 PAT 拉取。

### docker-compose（带持久化）

```yaml
services:
  fluxtorrent:
    image: ghcr.io/zhangshengsheng/fluxtorrent:latest   # 或 build: .
    container_name: fluxtorrent
    ports:
      - "7001:7001"        # API + 界面 + 串流（绑定 0.0.0.0）
      - "42069:42069"      # BitTorrent（可选，用于被动连入）
    volumes:
      - ./config:/config         # ← 设置、规则、做种/分享率状态（bbolt 数据库）
      - ./downloads:/downloads   # ← 下载的文件（仅磁盘缓存模式）
    environment:
      # FT_* 变量每次启动都优先于界面设置：只设你想钉死的项。
      # 缓存模式（RAM 还是磁盘）在 设置 → 存储 里选。
      - FT_CACHE_SIZE_MB=1024
      - FT_AUTH_PASSWORD=        # 设置后会要求界面登录（留空 = 开放访问）
      - FT_API_TOKEN=            # 可选，给机器客户端用的 Bearer 令牌
    restart: unless-stopped
```

```bash
docker compose up -d
```

### 让数据持久化

FluxTorrent 把所有状态都放在**两个目录**里——把它们挂成卷，重启、升级、重建都不会丢：

| 卷 | 存放内容 | 什么时候需要 |
|---|---|---|
| `/config` | bbolt 数据库：**设置、规则、做种/分享率状态、种子列表、任务台账** | 一直都需要（推荐） |
| `/downloads` | 实际媒体文件 | 仅**磁盘**缓存模式需要 |

**RAM 模式**下不会写 `/downloads`（纯串流）。**磁盘模式**下文件就留在那儿，做种和续传全靠它。
`keepSeed` 的分享率／时长进度存在 `/config`，所以私有站做种跨重启也能接着做。

> **从别的服务迁过来？** 让 FluxTorrent 监听客户端原来用的端口
> （`-e FT_LISTEN_PORT=8090 -p 8090:8090`），现有的 TorrServer/Stremio 客户端一行不用改，照样能添加和播放——
> 之前保存的串流地址也照旧生效。我们验证过哪些 App、这些 App 里又有哪些扩展能力是 FluxTorrent 没提供的，
> 都写在 [docs/COMPATIBILITY.md](docs/COMPATIBILITY.md#tested-apps)。

## 配置说明

所有设置都能在 **设置** 里改（页内自带说明），并持久化到 `/config`；也可以在启动时用环境变量注入。
某个设置一旦有对应的环境变量，**每次**启动都会以变量为准：设置页会把该字段标成"由 FT_… 固定"，
这时在界面上改动只能撑到下次重启（把变量去掉，就又能用界面管理了）。

网络选项里标着 **"重启后生效"** 的那几项（BitTorrent 端口、DHT、IPv6、µTP、加密）都要重启才生效：
用顶栏的 **重启** 按钮（有已保存但没生效的设置时，它会变成琥珀色并提示"重启以生效"），
或者走 **设置 → 网络 → 重启**。这个按钮只有在设置了登录密码或 API 令牌之后才可用，
免得随便哪个网页都能重启一个没设防的实例。在 Docker 里改了 BitTorrent 端口，记得把端口映射一起改（`42069:42069`）。

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `FT_LISTEN_HOST` | `0.0.0.0` | 监听地址 |
| `FT_LISTEN_PORT` | `7001` | API + 界面 + 串流端口 |
| `FT_BT_PORT` | `42069` | BitTorrent 入站端口 |
| `FT_CACHE_MODE` | `ram` | `ram`（只串流）或 `disk`（保存 + 做种） |
| `FT_CACHE_SIZE_MB` | `1024` | RAM 环形缓冲上限 |
| `FT_CACHE_PATH` | `/downloads` | 磁盘模式存储根目录 |
| `FT_READAHEAD_MB` | `64` | 读头之后（前方）预读的字节数 |
| `FT_API_TOKEN` | _（空）_ | 可选，`/api/*` 接受 `Authorization: Bearer <token>`（机器客户端） |
| `FT_AUTH_PASSWORD` | _（空）_ | 设置后界面和 `/api/*` 需要**密码登录**。留空 = 免登录 |
| `FT_AUTH_SESSION_HOURS` | `168` | 界面登录有效期（会话 Cookie 寿命） |
| `FT_ACCESS_RESET` | _（空）_ | `1` = 启动时**关闭严格模式**并清空**允许的网段**（把自己锁在外面时用；用完记得删掉：只要它还留着，每次启动都会生效） |
| `FT_CONFIG_DIR` | `/config` | bbolt 数据库所在目录 |

界面上还能调：上下行限速、最大同时活跃种子数、无 peer 超时、做种默认值、磁盘目录，
以及 **高级** 区的 DHT、连接数上限、**强制头加密**、IPv6、µTP、空闲**断连超时**。
**自动给公开种子加 Tracker**（默认关闭）会附加一份可编辑的公开 Tracker 列表，
这样只拿到 infohash 的种子（Moisa 等 TorrServer 系 App）几秒内就能找到 peer，不必干等 DHT；
如果某个种子其实是私有的，这些 Tracker 一律不会保留。

### 内存预算（RAM 模式）

`FT_CACHE_SIZE_MB` 限制的只是环形缓冲里**分片数据的容量**，不是整个进程。
在途分片、每个 peer 的缓冲，再加上 Go 自己的堆，都会叠在这之上——种子的 peer 越多，这块额外开销越大。
在一个做种情况良好的种子上，常驻内存大致会稳定在上限的 **1.2–1.5 倍**。

FluxTorrent 启动时会据此给自己设一个堆上限（`缓存 + 25%`）；放不下就压到容器的内存上限，
并记一条警告，而不是播到一半被 OOM 杀掉。给容器留出**约 1.5 倍缓存**的内存就足够宽裕：

```yaml
environment:
  - FT_CACHE_SIZE_MB=1024
deploy:
  resources:
    limits:
      memory: 1536M     # 约为缓存的 1.5 倍
```

想自己定天花板的话，显式设置 `GOMEMLIMIT`。

### 认证（`FT_AUTH_PASSWORD`）

默认情况下 FluxTorrent 是**开放**的——能连上端口的人都能用。一旦设置了
**`FT_AUTH_PASSWORD`**，打开界面就要输密码：

```yaml
environment:
  - FT_AUTH_PASSWORD=换成一个强密码
  # - FT_AUTH_SESSION_HOURS=168   # 可选：登录有效期（默认 7 天）
```

- **留空（默认）→ 免登录**，一切都是开放的（和以前一样）。
- **设置后 → 进界面先过登录页。**登录成功会下发一个 **HttpOnly、SameSite=Strict** 的会话 Cookie
  （走 HTTPS 访问时会自动带上 **`Secure`**），有效期由 `FT_AUTH_SESSION_HOURS` 决定（默认 **168 小时 / 7 天**）。
  **没有找回密码**这回事——密码就是环境变量的值，改完重启即可轮换。
- 登录尝试按 IP **限速**（连续 5 次失败会短暂锁定），密码比较使用常量时间。
- **对播放器保持开放的地址**（播放器没法交互式登录）：`/stream`、`/echo`，
  以及播放所必需的兼容动作——`/torrents` 上的 `add` / `get` / `drop`。
  **会改状态**的兼容动作（`rem`、`set`，以及 `/settings` 上的 `set`）同样受保护。
- **`FT_API_TOKEN`** 是独立的，面向**机器客户端**：带上
  `Authorization: Bearer <token>` 就能访问 `/api/*` 和受保护动作，不需要浏览器会话。
  有效的会话**或** Bearer 令牌，二者有其一即可。

> 要放到公网？务必挂在 **TLS**（反向代理）后面，让会话 Cookie 带上 `Secure`；再开启**严格模式**（见下）；
> 条件允许的话优先走 **VPN**。详见[安全](#安全)。

### 把 FluxTorrent 暴露到互联网（严格模式）

在家里用，播放器不需要任何凭据，什么也不用改。要把 FluxTorrent 开放到公网，先进 **设置 → 访问与安全**：

1. 先设置 **`FT_AUTH_PASSWORD`**（或 API 令牌）——严格模式需要管理员凭据。
2. **创建一个播放密钥。**它只能用来**播放和添加**种子，永远不能改设置、删东西或访问 `/api/*`。密钥随时可轮换（旧链接立刻失效）。
3. 打开 **播放器需要密钥**。之后所有串流和播放器兼容请求（`/stream`、`/play`、`/torrents`、`/settings`，
   以及 torrent2http 和 Stremio 路由）都要带密钥。`/api/health`、`/echo`、登录流程和界面静态资源保持公开。
4. 可选：**受信任网段**（如 `192.168.1.0/24`）——来自这些网段的播放器不用密钥，家里已保存的链接继续可用。
   **允许的网段**——其余地址一律拒绝，带了密钥也不行（回环地址始终允许，用于健康检查）。

播放器怎么带密钥——看客户端支持哪种：

| 客户端接受… | 这样填 |
|---|---|
| 服务端基地址（Stremio 系插件、Nuvio） | `https://your-host/k/<key>` |
| 单条链接 | `…/stream/<hash>/0?token=<key>` |
| 用户名 + 密码（TorrServer 系 App） | 用户名随意，密码填密钥（HTTP Basic） |
| 自定义 Header | `Authorization: Bearer <key>` |

挂在反向代理后面时，FluxTorrent **只**在请求来自受信任代理（默认是本机和私有网段）时，才去读
`X-Forwarded-For` 里的真实客户端地址。公网 IP 的客户端伪造不了自己的地址，
但按默认列表，你局域网或 Docker 网络里的任何机器都能伪造：准备把 FluxTorrent 放出去时，
请把**受信任代理**设成代理的地址，并让代理发送 `X-Forwarded-For`。
不小心把自己锁在外面了？用 `FT_ACCESS_RESET=1` 启动一次，然后把变量删掉（只要它还留着，每次启动都会生效）。

### 磁盘清理（磁盘模式）

**RAM 模式**不写磁盘，没什么可清。**磁盘模式**下 FluxTorrent 会自动回收空间，
免得 `/downloads` 撑爆。相关选项在 **设置 → 磁盘清理** 里：

| 设置项 | 默认值 | 作用 |
|---|---|---|
| **磁盘上限（GB）** | `0` = 关闭 | 下载目录的硬上限。超出时先删**最久未使用**的内容，直到回到上限以内。 |
| **安全窗口（分钟）** | `60` | 内容不再被需要后，还会再留这么久才删，这样重播时**能接着用、不用重新下**。 |
| **做种后删除** | 开 | 种子达到做种**分享率／时长**目标后释放文件。 |
| **看完后删除** | 开 | 你看完、或种子进入空闲后，清掉残留文件。 |

**哪些不会被碰**：**正在被观看**的内容不会被碰，**仍在朝有效目标做种**的内容也不会。
**私有种子**自己管分享率／时长窗口，达标后**立即**删除（没有安全窗口）。
其余的走淘汰流程：先从活跃列表里摘掉，再留一个安全窗口（这时回来的观众还能接着播），窗口结束才真正删除。
**磁盘上限**被触发时，FluxTorrent 会拿磁盘上实际存在的内容来核对，优先驱逐**最久没有活动**的内容——
包括没被跟踪的残留（客户端 `rem`，或者删任务时没删文件留下的东西）——必要时不等安全窗口，直到回到上限以内。

> ⚠️ 因为磁盘上限会回收下载目录里**任何**不活跃的文件，请把 `FT_CACHE_PATH` 指向一个
> FluxTorrent 独占的目录——**别和其他应用的数据混在一起**。

## 按来源规则

规则**按顺序匹配，先命中者生效**（在**规则**页里编辑）：

- **`keepSeed`**——完整下载、存到磁盘并做种，直到达到 `maxRatio` **或** `maxMinutes`（先到者为准；`0` = 无限），然后释放。适合私有站。
- **`forceDisk` / `forceRam`**——对命中的种子覆盖存储模式。
- **`reject`**——拒绝某个不稳定的来源（并把原因返回给客户端）。
- **`prefer`**——在 peer 选择和保活优先级上给以更高权重。
- 任何规则都可以附带**单种子连接数上限**（覆盖全局值），对私有站很有用。

没有命中任何规则的种子，就**在 RAM 里串流**，播放结束后释放：播放器关掉最后一个连接后，再等一分钟
（设置 → 播放 → *播放器停止后保留*；`0` 表示立即释放）。播放器每次拖动或暂停都会重连，
留着这段时间，这些操作就能马上恢复，不用重新找 peer。客户端显式 `drop` 依然会立即释放。

## 兼容性

种子串流这块已经有很出色的先行者。FluxTorrent 没有再另造一套客户端协议，而是
**直接实现这些项目已经确立的 API**——所以为它们写的播放器和前端，在这里不用改就能用：

| 服务端 | 透明程度 | 说明 |
|---|---|---|
| **TorrServer**（MatriX） | 完整 | `/echo`、`/torrents`、`/stream`、`/play`、`/settings` |
| **Stremio**（streaming server） | 播放 | App 把它当作自己的串流服务端；不提供转码和字幕助手 |
| **torrent2http**（Kodi/Quasar） | 尽力而为 | 单种子 API；以 `?hash=` 或最新种子为目标 |

完整的端点映射，以及可以直接使用的客户端列表：
**[docs/COMPATIBILITY.md](docs/COMPATIBILITY.md)**。

## API

基地址：`http://<host>:7001`。原生且已文档化的接口如下（新集成建议优先用这些）：

```
POST   /api/torrents        { "link": "magnet:…" | "infohash" }   （同时记入任务台账）
GET    /api/torrents        → 列表，带实时统计
GET    /api/torrents/:hash  → 单个种子（统计、文件、客户端）
POST   /api/torrents/:hash/drop
DELETE /api/torrents/:hash  (?withFiles=true)
POST   /api/tasks           { "link": …, "source"?: … }  → 持久化、幂等提交
GET    /api/tasks           → 任务台账（running | completed | failed）
GET    /api/tasks/:hash     → 单个任务
POST   /api/tasks/:hash/retry
POST   /api/tasks/:hash/cancel → 停止任务，记录保留为「已取消」
DELETE /api/tasks/:hash     (?withFiles=true)
GET    /stream/:hash/:index → 支持 Range 的视频字节  ← 播放器
GET/PUT /api/settings
GET    /api/settings/env    → 被 FT_* 变量固定的设置 { locked:[{field,env}] }
GET    /api/restart         → { available, pending:[等待重启生效的字段] }
POST   /api/restart         → 202，原地重启（需要密码或 API 令牌，否则 403）
GET/PUT /api/rules
GET/PUT /api/security       → 严格模式、受信任/允许网段、受信任代理
POST   /api/security/player-key   → 生成新的播放密钥 · DELETE 删除
WS     /api/events          → 实时 { type:"stats", torrents:[…] }
GET    /api/health
```

串流地址**固定不变，也不要令牌**，所以在播放器里存下的链接重启后照样能用。

### 任务台账

通过网络提交的种子（`POST /api/torrents`、TorrServer 的 `add`，或 `POST /api/tasks`）
都会在动手之前先写进持久台账，因此：

- 任务**在提交方断开后照样继续下载**（它会被钉住直到 100%，并且始终走磁盘存储）；
- **只有你在界面里取消，任务才会停**——客户端调用 `drop`／`rem` 停不掉它，重启、空闲回收、
  活跃种子数上限、做种目标达成也都不算取消；取消后**记录保留在历史里**，状态变成「已取消」。
  只有「删除记录」才会真正把它从台账里抹掉；
- **重启会自动续跑**进行中的任务；
- **重复提交同一个任务是幂等的**——还在跑 → 继续跑（不重启），已完成 → 台账立刻返回
  `"state": "completed"`，失败 → 重试；
- **没有资源也先把任务建起来**——拿不到元数据或暂时没有 peer 时，任务不会失败，只会显示
  「等待资源」并留在客户端里继续找源，资源一出现就自动开始下载；
- **能不能播，不看扩展名**——只有整包或多数字节都是 RAR/ZIP/分卷时，才判为不可串流，
  `.m2ts`、`.mpg`、`.wmv` 和未知后缀一律直接交给播放器。

## 最近更新

### 2026-12-12 — 持久任务台账、中文界面

网络提交不再依赖发起它的那个客户端：

- **新增任务 API**——`POST /api/tasks`（持久化 + 幂等）、`GET /api/tasks`、
  `GET /api/tasks/{hash}`、`POST /api/tasks/{hash}/retry`、`DELETE /api/tasks/{hash}`。
- **所有网络提交都会变成任务**——`POST /api/torrents` 和 TorrServer 的 `add` 动作，都会在抓任何分片之前写进台账。
- **没人看也能跑完**——任务会被钉到 100%，强制走磁盘存储，空闲回收、
  播放后释放、活跃种子数上限都清不掉它。
- **重启自动续跑**，**重复提交幂等**（运行中 → 继续，已完成 → 直接由台账应答，失败 → 重试）。
- **只有你在网页上取消才会停**——客户端 `drop`／`rem` 一律忽略；取消后任务停下，但**记录还留在**历史里，
  想彻底抹掉只能点「删除记录」。
- **没资源也先把任务建起来**——提交和重试都**立刻返回**，拿不到元数据或暂时没有 peer 时显示「等待资源」，
  留在客户端里继续找源，资源一出现就自动下载；失败任务还会自动重试、永不放弃（间隔 1 分钟起，最长 10 分钟）。
- **能不能播，不看扩展名**——只有在整包或多数字节是 RAR/ZIP/分卷时才判为不可串流，`.m2ts`／`.mpg`／`.wmv`
  和未知后缀都交给播放器；点播放时选体积最大的文件，不会再误播 `.nfo`／`.srt`。
- **任务页能区分来源**——每行标注「磁力／种子地址／BT 哈希／链接」，一键复制原始链接（HTTP 局域网下也能复制）。
- **磁盘清理不会骗人**——已完成任务的文件被清理后，任务退回失败状态，下次提交重新下载，
  不会拿着空壳告诉客户端「已完成」。
- **完成的游戏默认保留**——磁盘清理和空闲回收都不会自动删掉已完成任务的文件，游戏会一直留着等你安装；
  只有你在任务页点「删除记录（含文件）」，空间才会释放。
- **「已完成」前先验完整性**——每次重复提交前核对磁盘上的文件大小（容差 1%），
  缺斤少两就退回去重新下载，免得 TSNX 装到一半失败。
- **界面新增任务记录页**——每条台账都能看实时进度、重试、播放和删除。
- **为 TSNX 后台下载而做**——在 TSNX 里点下载后，断开、休眠、关客户端都不影响任务，游戏会在后台下完；
  下次再点同一个游戏，台账直接返回已完成的任务，TSNX 不用重新下载就能开始安装。
- **简体中文界面，默认语言**——`简体中文` 是默认语言，用户切换后按浏览器记住；英文和西班牙文可一键切换。
- **README 改为双语**——简体中文为主，英文在 [README.en.md](README.en.md)。
- **跨平台构建**——磁盘信息探测拆成 Unix 和 Windows 两套实现，两个平台都能编译。

## 从源码构建

需要 Go 1.27+ 和 Node 18+。

```bash
# 1. 构建要嵌入的界面
cd web && npm install && npm run build && cd ..

# 2. 构建单二进制（界面已打进二进制）
go build -o fluxtorrent ./cmd/fluxtorrent

# 3. 运行
FT_CONFIG_DIR=./config ./fluxtorrent      # → http://localhost:7001
```

或者直接 `docker build -t fluxtorrent .`（多阶段构建：Node 构建界面 → Go 嵌入 → 精简的 Alpine 运行镜像）。

## 技术栈

Go + [anacrolix/torrent](https://github.com/anacrolix/torrent) 引擎 · React + Vite +
TypeScript + [shadcn/ui](https://ui.shadcn.com) 界面，经 `go:embed` 嵌入 · bbolt
持久化 · Docker。

## 路线图

- [x] 核心引擎：添加 / 串流 / 释放 / 删除 / 统计，启动幂等，不留僵尸状态
- [x] RAM 环形缓冲 + 磁盘模式，压缩包识别，无 peer 超时
- [x] 按来源规则 + `keepSeed` 分享率／时长约束
- [x] 私有站自动识别与智能做种
- [x] Web 界面（列表可排序、分栏可拖拽、规则编辑器、设置、i18n 中文／英文／西班牙文）
- [x] TorrServer / Stremio / torrent2http 兼容 · 速度/网络控制
- [x] 持久任务台账（断线继续、重启续跑、幂等提交）
- [ ] 更多语言 · 界面里按种子覆盖存储模式 · 指标端点

## 参与贡献

欢迎贡献代码、提 Issue，也欢迎帮忙翻译！新增语言只要在 `web/src/i18n/locales/` 下加一个文件。
改动较大的话，请先开 Issue 讨论一下。

如果 FluxTorrent 帮到了你，欢迎到 **[Issues](https://github.com/zhangshengsheng/FluxTorrent/issues)** 反馈问题、提 PR，
或者把实际使用中的坑写出来。上游项目由 [jodacame](https://github.com/jodacame/FluxTorrent) 维护，这个分支的改动都以本仓库为准。

## 安全

FluxTorrent 是**给可信网络用的自托管服务**。默认**没有任何认证**，CORS 是宽松的，绑在
`0.0.0.0` 上——只要能连上端口，就能控制它。

- 设置 **`FT_AUTH_PASSWORD`** 可以给界面加上**密码登录**。它会下发 HttpOnly、SameSite 会话
  Cookie（默认 7 天），并保护界面和 `/api/*`。登录尝试按 IP 限速。留空则界面保持开放。
- 设置 **`FT_API_TOKEN`** 后，`/api/*` 还可以接受 `Authorization: Bearer <token>`，
  供机器客户端（脚本、集成）使用。有效会话或 Bearer 令牌，二者有其一即可。
- 两者同时守护**界面、所有 `/api/*`，以及会改状态的播放器兼容动作**
  （`/torrents` 上的 `rem`/`set`，`/settings` 上的 `set`）。播放所必需的
  `add`/`get`/`drop`、`/stream`、`/echo` 默认**保持开放**，这样在家里网络里，外部播放器
  （Kodi/Stremio/VLC）不用任何凭据就能用。
- **严格模式**（可选，设置 → 访问与安全）会把播放器路由也一并关上：此后它们需要**播放密钥**
  或来自**受信任网段**，另外还能配**网段白名单**，把其他所有人挡在外面。见
  [把 FluxTorrent 暴露到互联网](#把-fluxtorrent-暴露到互联网严格模式)。
- 要对外暴露，**务必加 TLS**（反向代理），开启严格模式，条件允许时优先放在 **VPN** 后面。

完整细节与漏洞上报方式：**[SECURITY.md](SECURITY.md)**。

## 许可证

[Apache-2.0](LICENSE)。你可以按该许可证的条款自由使用、修改和再分发；软件不附带任何担保
（见[免责声明](#免责声明)）。

## 免责声明

FluxTorrent 是一个**通用串流引擎**——把 BitTorrent 数据变成 HTTP 流的软件。它**本身不附带任何内容、
Tracker、索引器或预置来源**，也不为任何特定用途背书或提供便利。

本软件按**"现状"提供，不附带任何明示或暗示的担保**（完整条款见 [LICENSE](LICENSE)）。
在法律允许的最大范围内，作者和贡献者**不承担任何责任**，包括因使用本软件引起的任何索赔、损害或其他责任。

**你对**通过它添加、串流、下载和分享的内容**负全部责任**，也有责任确保自己的用法符合所有适用法律、法规，
以及你所连接的 Tracker 或网络的规则。未经授权下载或分享受版权保护的内容，在你所在的司法辖区可能是违法的。
请只把 FluxTorrent 用于你有权访问和分发的内容。使用本软件即表示你对自己的使用行为承担全部责任。

## 由 AI 构建

FluxTorrent 是**在人类监督下 100% 由 AI 构建**的——一次关于现代、AI 原生软件开发的实验。

人类定方向、做产品和架构决策、审查每一处改动并拍板验收；AI 代理负责实现——
引擎、兼容层、界面、测试、Docker 和 CI——按一份写好的规格和持续反馈反复迭代。
每个功能在验收之前都做过端到端验证（真实种子、真实串流、实时截图）。

这是一次刻意的示范，示范软件开发正走向何方：人类掌握意图、品味和判断，AI 负责把它快速做出来。
代码和其他任何项目一样，欢迎阅读、审计和改进——只不过产出它的工作流刚好是新的。
