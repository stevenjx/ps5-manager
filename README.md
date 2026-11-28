# Games Manager

![Go](https://img.shields.io/badge/Go-1.22-00ADD8?logo=go&logoColor=white)
![License](https://img.shields.io/badge/License-MIT-green)
![Platform](https://img.shields.io/badge/Platform-PS5%20%7C%20PS4%20%7C%20PS3%20%7C%20Switch-blue)
![Docker](https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?logo=docker&logoColor=white)

**Self-hosted library manager for PS5 / PS4 / PS3 / Switch game files.** It scans your NAS, scrapes Chinese metadata without a single API key, and installs straight to a jailbroken PS5.

**自托管的 PS5 / PS4 / PS3 / Switch 游戏库管理器。** 自动扫描 NAS 上的游戏文件，**不需要任何 API Key 就能刮削中文元数据**，并能直接安装到破解后的 PS5。

![游戏库 / Library](docs/screenshots/library.png)

---

## Features / 功能

- **Four platforms, one library** — PS5 / PS4 / PS3 / Switch, with `.pkg` `.iso` `.nsp` `.xci` `.nsz` recognised automatically and game folders grouped into base / update / DLC.
  **四个平台一个库** — 自动识别文件格式，按游戏文件夹归组本体、补丁与 DLC，卡片上显示 DLC 数量。
- **Chinese metadata, no API key** — Bangumi, local `gamelist.xml`, Switch TitleDB and Hasheous are free; RAWG and SteamGridDB are optional extras.
  **免 Key 中文元数据** — Bangumi、本地 `gamelist.xml`、Switch TitleDB、Hasheous 全部免费；RAWG 与 SteamGridDB 只是可选增强。
- **Traditional → Simplified matching** — Hong Kong and Taiwan releases are converted before lookup, so 劍星 matches 剑星.
  **繁简转换** — 港版 / 台版繁体名先转简体再检索，不会因为字形不同而漏配。
- **Covers and artwork** — official PS Store portrait covers, Switch banners and icons cached separately, plus hero art, logos and screenshots.
  **封面与素材** — PS Store 官方竖版封面，Switch 封面与图标分开缓存，另有 Hero、Logo 与官方截图。
- **Finds your PS5** — a jailbroken console listens on nothing the LAN can reach, so the server records the IP of the traffic it sends instead of port-scanning.
  **认出你的 PS5** — 破解主机不在局域网监听端口，服务端改为记录它主动连过来的来源地址，而不是扫端口。
- **Install from the browser** — queue a game on the web UI and the console picks it up, or push directly when a DPI-style installer is listening.
  **网页一键安装** — 在网页上排队，主机来取；目标地址有 DPI 监听器时直接推送。
- **TV mode** — a controller-driven 1080p/4K interface at `/tv`, with its own catalog, spotlight carousel, favourites and install flow.
  **TV 大屏模式** — `/tv` 是一套手柄驱动的 1080P/4K 全屏界面，带 Spotlight 轮播、收藏与安装。
- **Live folder watching** — new or deleted files are picked up automatically, no manual rescan.
  **目录实时监测** — 新增或删除文件自动增量更新，不用手动重扫。

<table>
<tr>
<td width="50%"><img src="docs/screenshots/detail.png" alt="游戏详情 / Game detail"></td>
<td width="50%"><img src="docs/screenshots/tv.png" alt="TV 模式 / TV mode"></td>
</tr>
<tr>
<td align="center"><sub>Game detail · 游戏详情</sub></td>
<td align="center"><sub>TV mode · 大屏模式</sub></td>
</tr>
</table>

---

## Quick start / 快速开始

Docker is the supported path. `network_mode: host` is required — UDP discovery and download throughput both depend on it.

推荐用 Docker 部署。必须使用 `network_mode: host`：局域网发现靠 UDP 广播，下载吞吐也依赖它。

```yaml
services:
  ps5-manager:
    image: ghcr.io/stevenjx/ps5-manager:latest
    container_name: ps5-manager
    network_mode: host
    environment:
      PORT: 8280
      EXTERNAL_IP: 192.168.1.10      # 本机局域网 IP，PS5 用它下载 / the address the console downloads from
      OVERDRIVE_NAME: NAS
    volumes:
      - ./config:/config             # 数据库与封面 / database and covers
      - /mnt/nas:/mnt:ro             # 游戏目录 / game files
```

```bash
docker compose up -d
# 打开 http://<host-ip>:8280  ·  open http://<host-ip>:8280
```

Building from source needs Go 1.22+ and a C compiler (CGO, for SQLite):

```bash
go build -o ps5-manager ./cmd/server && ./ps5-manager -games /path/to/games
```

---

## Metadata / 元数据

First match wins, per field. Chinese sources come before English ones, so an existing Chinese summary is never overwritten by an English one.

逐字段回退，中文源排在英文源之前，已有中文简介不会被英文简介顶替。

| Source | Key | Provides |
|---|---|---|
| `gamelist.xml` (local) | 🟢 free | Chinese title, summary, developer, publisher, genre, cover |
| Bangumi (bgm.tv) | 🟢 free | Chinese title and summary, rating, cover |
| Switch TitleDB | 🟢 free | Official Switch names, summaries, banner, box art |
| Hasheous | 🟢 free | Hash → official name (PS3 only) |
| RAWG | ⚪ optional | English summary, release date, genres, rating, screenshots |
| SteamGridDB | ⚪ optional | HD covers, hero art, logos — **images only, no text** |

Only PS3 files are hashed. PS4 / PS5 PKGs and Switch NSP/XCI can be tens of gigabytes, so those match on normalised filenames only.

只有 PS3 允许全文件哈希；PS4 / PS5 的 PKG 与 Switch 的 NSP/XCI 体积太大，只按规范化文件名匹配。

---

## Configuration / 配置

| Variable | Default | Notes |
|---|---|---|
| `PORT` | `8280` | HTTP port |
| `EXTERNAL_IP` | auto-detected | Address the console downloads from |
| `PKG_DIR` | `games` | Scan root |
| `PS5_DIR` `PS4_DIR` `PS3_DIR` `SWITCH_DIR` | empty | Per-platform folders, override the UI setting |
| `CONFIG_DIR` | `config` | Database, covers, caches |
| `WATCH_INTERVAL` | `5s` | Folder watch interval, `0` disables |
| `DISCOVERY_PORT` | `48620` | UDP discovery, `0` disables |
| `OVERDRIVE_NAME` | hostname | Name shown in the client's server list |
| `METADATA_ENABLED` | `true` | Online scraping; local `gamelist.xml` is read either way |
| `RAWG_API_KEY` | empty | Optional, [rawg.io/apidocs](https://rawg.io/apidocs) |
| `STEAMGRIDDB_API_KEY` | empty | Optional, [steamgriddb.com](https://www.steamgriddb.com/profile/preferences/api) |

API keys are read from the environment or the settings table only. Nothing is hard-coded, and keys are masked when echoed back to the UI.

API Key 只从环境变量或 settings 表读取，代码与配置中没有硬编码凭证，界面上回显时一律脱敏。

---

## API

`GET /api/v1/games` · `GET /api/v1/games/{id}` · `POST /api/v1/games/{id}/scrape` · `GET /api/v1/devices` · `POST /api/v1/install` · `GET /api/v1/install/status` · `POST /api/v1/scan` · `GET|POST /api/v1/settings` · `GET /download/{id}`

The client protocol (discovery, manifest, releases, commands) is documented in [`internal/server/overdrive.go`](internal/server/overdrive.go).

客户端协议（发现、清单、发布、命令）见 [`internal/server/overdrive.go`](internal/server/overdrive.go)。

---

## Companion app / 配套客户端

**[NASdrive](https://github.com/stevenjx/NASdrive)** — the PS5-side store, built on [ps5-react](https://github.com/half144/ps5-react). It finds this server over UDP, browses the library on the console, and installs games without leaving the couch.

**[NASdrive](https://github.com/stevenjx/NASdrive)** — PS5 端的商店界面，基于 [ps5-react](https://github.com/half144/ps5-react)。通过 UDP 找到本服务，在主机上浏览游戏库并安装。

---

## Credits / 致谢

The TV interface is ported from **Overdrive**, the PS5 store app — layout, focus behaviour, sound effects and visual language all come from there. Thanks to its original author; the decompiled source is maintained at [MyLuxy/overdrive](https://github.com/MyLuxy/overdrive).

TV 大屏界面的布局、焦点行为、音效与视觉语言移植自 PS5 商店应用 **Overdrive**，感谢原作者；反编译重建的源码由 [MyLuxy](https://github.com/MyLuxy/overdrive) 维护。

Metadata comes from Bangumi, RAWG, SteamGridDB, Hasheous and Switch TitleDB. Game names, covers and trademarks belong to their respective owners.

元数据来自 Bangumi、RAWG、SteamGridDB、Hasheous 与 Switch TitleDB。游戏名称、封面与商标归各自权利人所有。

MIT licensed. This project ships no game content and is not affiliated with Sony.

MIT 许可。本项目不附带任何游戏内容，与 Sony 无隶属关系。
