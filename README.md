[中文](/README.md) | [فارسی](/README.fa_IR.md) | [العربية](/README.ar_EG.md) | [Español](/README.es_ES.md) | [Русский](/README.ru_RU.md) | [Türkçe](/README.tr_TR.md)

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./media/3x-ui-dark.png">
    <img alt="3x-ui" src="./media/3x-ui-light.png">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/MHSanaei/3x-ui/releases"><img src="https://img.shields.io/github/v/release/mhsanaei/3x-ui" alt="Release"></a>
  <a href="https://github.com/MHSanaei/3x-ui/actions"><img src="https://img.shields.io/github/actions/workflow/status/mhsanaei/3x-ui/release.yml.svg" alt="Build"></a>
  <a href="#"><img src="https://img.shields.io/github/go-mod/go-version/mhsanaei/3x-ui.svg" alt="GO Version"></a>
  <a href="https://github.com/MHSanaei/3x-ui/releases/latest"><img src="https://img.shields.io/github/downloads/mhsanaei/3x-ui/total.svg" alt="Downloads"></a>
  <a href="https://www.gnu.org/licenses/gpl-3.0.en.html"><img src="https://img.shields.io/badge/license-GPL%20V3-blue.svg?longCache=true" alt="License"></a>
  <a href="https://pkg.go.dev/github.com/mhsanaei/3x-ui/v3"><img src="https://pkg.go.dev/badge/github.com/mhsanaei/3x-ui/v3.svg" alt="Go Reference"></a>
  <a href="https://docs.sanaei.dev"><img src="https://img.shields.io/badge/docs-docs.sanaei.dev-22d3ee" alt="Documentation"></a>
</p>

**3X-UI** 是一个先进的开源 Web 控制面板，用于管理 [Xray-core](https://github.com/XTLS/Xray-core) 服务器。它提供简洁、多语言的界面，用于部署、配置和监控各种代理与 VPN 协议——从单台 VPS 到多节点部署。

3X-UI 作为原始 X-UI 项目的增强分支（fork），增加了更广泛的协议支持、更好的稳定性、按客户端的流量统计以及许多提升使用体验的功能。

> [!IMPORTANT]
> 本项目仅供个人使用。请勿将其用于非法目的，也请勿在生产环境中使用。

## 一键安装

```bash
bash <(curl -Ls https://raw.githubusercontent.com/rosalgee4-lgtm/3x-ui/main/install.sh)
```

安装指定版本（例如 `v3.12.2`）：

```bash
bash <(curl -Ls https://raw.githubusercontent.com/rosalgee4-lgtm/3x-ui/main/install.sh) v3.12.2
```

使用 Docker：

```bash
docker run -d \
  --cap-add=NET_ADMIN \
  --cap-add=NET_RAW \
  -e XUI_ENABLE_FAIL2BAN=true \
  -v $PWD/db/:/etc/x-ui/ \
  -v $PWD/cert/:/root/cert/ \
  --network=host \
  --restart=unless-stopped \
  --name 3x-ui \
  ghcr.io/rosalgee4-lgtm/3x-ui:latest
```

安装完成后在服务器上运行 `x-ui` 打开中文管理菜单。更多安装方式见下文[快速开始](#快速开始)。

## 从旧版 3x-ui 升级

已经装了上游（MHSanaei）或本分支旧版本的 3x-ui，可以直接原地升级。数据库、账号密码、入站和客户端、端口、根路径和证书都会保留。

> [!WARNING]
> 不要用旧版菜单里的「更新」或 `x-ui update`：旧版菜单写死从上游下载，会升级到上游版本，而不是本分支。第一次请用下面的命令；升级之后，菜单换成了本分支的中文版，以后直接 `x-ui update` 即可。

1. 先备份数据库和证书：

   ```bash
   cp /etc/x-ui/x-ui.db /root/x-ui.db.bak-$(date +%F)
   cp -r /root/cert /root/cert.bak-$(date +%F) 2>/dev/null
   ```

2. 运行本分支的更新脚本（建议在 `screen` 或 `tmux` 里执行，以免 SSH 断线导致更新中断）：

   ```bash
   bash <(curl -Ls https://raw.githubusercontent.com/rosalgee4-lgtm/3x-ui/main/update.sh)
   ```

3. 检查：运行 `x-ui status`，登录面板确认版本号和入站都正常。

更新脚本会先下载新版并校验 sha256，然后才停止服务、替换程序、迁移数据库、重新启动，所以服务只会中断几秒。Xray 是面板的子进程，替换程序必须重启，这几秒内现有代理连接会断开，客户端一般会自动重连。

- **Docker**：把镜像换成 `ghcr.io/rosalgee4-lgtm/3x-ui:latest`，再执行 `docker compose pull && docker compose up -d`。数据在挂载的 `db/` 目录里，不会丢失。
- **主面板 + 节点**：每个节点都要先用上面的命令升级一次。旧版节点会从上游下载更新，因此在此之前不能用主面板一键更新节点。
- **原版 x-ui（不是 3x-ui）**：数据库结构不兼容，不能原地升级，请全新安装后重建入站。
- **回退**：停止服务，放回备份的 `x-ui.db`，再用上游安装脚本装回原来的版本号。最好在新建 AnyTLS / NaiveProxy / Juicity / Snell 入站之前回退，上游不认识这些入站。
- **一秒都不能中断**：新开一台服务器装好本分支，把数据库和证书拷过去，确认正常后把域名解析切过去，旧服务器保留一段时间再关闭。

## 功能特性

- **多协议入站** — VLESS、VMess、Trojan、Shadowsocks、WireGuard、AmneziaWG、TUIC v5、Hysteria2、AnyTLS、NaiveProxy、Juicity、Snell v4/v5、MTProto、HTTP、SOCKS (Mixed)、Dokodemo-door / Tunnel 和 TUN。
- **现代传输与安全** — TCP (Raw)、mKCP、WebSocket、gRPC、HTTPUpgrade 和 XHTTP，并通过 TLS、XTLS 和 REALITY 加密。
- **内置 AmneziaWG** — 抗 DPI 的 WireGuard 直接在面板内的用户态网络栈上运行，无需内核模块、DKMS 或额外软件包。
- **原生 TUIC v5 服务端** — 进程内的 Go QUIC 服务端，接入 Xray 路由并按客户端统计流量；服务端可使用 BBR 和 New Reno。客户端配置中会保留 CUBIC，但服务端目前会回退为 New Reno。
- **面板原生提供的 AnyTLS、NaiveProxy、Juicity 和 Snell 入站** — 由面板自身提供服务，再经本地回环 SOCKS 入站转交给 Xray，因此同样享有 Xray 路由、出站和按客户端的流量统计。详见[新增协议：AnyTLS / NaiveProxy / Juicity / Snell](#新增协议anytls--naiveproxy--juicity--snell)。
- **MTProto 代理** — 按客户端配置 FakeTLS 密钥、广告标签和配额，实时生效且不会断开已有连接。
- **回落 (Fallback)** — 通过 Xray 的 fallback 功能在单个端口上提供多种协议（例如在 443 端口上同时使用 VLESS 和 Trojan）。
- **按客户端管理** — 流量配额、到期日期、可豁免受信任地址的 IP 限制、HWID 设备数限制、定时续期周期、实时在线状态，以及一键分享链接、二维码和订阅。
- **流量统计** — 按入站、按客户端、按出站统计，并支持重置控制。
- **多节点支持** — 从单一面板管理并扩展到多台服务器，并可将入站克隆到其他节点。
- **出站与路由** — WARP、NordVPN、PIA、自定义路由规则、支持均衡器间回退的负载均衡器，以及出站代理链。内置的 geosite 与 geoip 分类可直接在规则编辑器中浏览。
- **内置订阅服务器** — 提供 raw、JSON 和 Clash 输出，可依据客户端 User-Agent 自动选择，并支持[自定义页面模板](docs/custom-subscription-templates.md)。
- **Telegram 和 Discord 机器人**，用于远程监控和管理。
- **RESTful API**，支持带作用域、可设置有效期的令牌，并提供面板内置的 API 参考文档。
- **可安装面板 (PWA)** — 将 3X-UI 固定到桌面或手机主屏幕。
- **灵活的存储** — SQLite（默认）或 PostgreSQL。
- **14 种界面语言**，支持深色和浅色主题。
- **Fail2ban 集成**，用于强制执行按客户端的 IP 限制。

## 新增协议：AnyTLS / NaiveProxy / Juicity / Snell

> [!NOTE]
> 本 README 描述的是一个分支（fork），它在上游 3X-UI 的基础上新增了下列四种入站协议，并把安装脚本、管理菜单和文档改成了中文。下文「快速开始」中的安装命令从本分支 [rosalgee4-lgtm/3x-ui](https://github.com/rosalgee4-lgtm/3x-ui/releases) 的发布版本下载，面板内的在线更新也指向本分支；本分支的版本号从 3.12.2 开始。

Xray-core 本身并未实现这四种协议，它们由面板自己提供服务：面板完成客户端认证后，通过一个本地回环（loopback）SOCKS 入站把每个客户端的连接转交给 Xray，因此路由、出站以及按客户端的流量统计都与其他入站完全一样。

### AnyTLS

- **传输 / 安全：** 基于 TLS 或 REALITY。
- **分享链接：** `anytls://password@host:port/?security=tls|reality...`
- **客户端：** mihomo / Clash Meta 可以使用基于 TLS 的 AnyTLS；目前没有任何 mihomo 版本支持基于 REALITY 的 AnyTLS（需要使用基于 sing-box 的客户端），因此 REALITY 的 AnyTLS 入站不会出现在 Clash 订阅中。
- **密码唯一：** AnyTLS 以密码识别客户端，同一入站中的两个客户端不能使用相同的密码。

### NaiveProxy

- **传输 / 安全：** 带 NaiveProxy 填充（padding）的 HTTPS 正向代理（HTTP/2 和 HTTP/1.1 CONNECT）；仅支持 TLS；不支持 HTTP/3 / QUIC。
- **认证：** 用户名为客户端 UUID，密码为客户端密码。没有有效凭据的探测请求只会收到一个普通的 404 响应。
- **分享链接：** `naive+https://uuid:password@host:port/`
- **订阅：** 不会出现在 Clash 订阅中。

### Juicity

- **传输 / 安全：** 基于 QUIC；仅支持 TLS（ALPN `h3`）；拥塞控制可选 `bbr`、`cubic`、`new_reno`。
- **分享链接：** `juicity://uuid:password@host:port?...`
- **订阅：** 不会出现在 Clash 订阅中。

### Snell v4 / v5

- **传输 / 安全：** 每个客户端一个 PSK（即客户端密码）；可选 simple-obfs 混淆（`http` / `tls`）；UDP 可开可关。
- **v5 说明：** v5 使用与 v4 兼容的 TCP 线路协议提供服务，Snell v5 的 QUIC 代理模式尚未实现。
- **分享链接：** `snell://psk@host:port?version=..&obfs=..&udp=true`
- **客户端：** Clash / mihomo 订阅会生成 `type: snell` 条目。
- **PSK 唯一：** Snell 以密码（PSK）识别客户端，同一入站中的两个客户端不能使用相同的密码。

### 四种协议的共同限制

- **仅限本地面板：** 不能分配给远程节点。
- **仅入站：** 没有对应的出站。
- **不包含在 JSON 订阅中。**
- **按客户端 IP 限制（`limitIp`）不生效**，与 TUIC 相同。

### 开发者说明

- 代码位置：`internal/relaysrv`（公共基础）以及 `internal/{anytls,naive,juicity,snell}`；各驱动通过 `tuic.RegisterDriver` 注册，`model.Protocol.IsNativeRelay()` 用于识别这类协议。
- 真实客户端互通性探针：[`tools/relayinterop`](tools/relayinterop/)（mihomo）和 [`tools/juicityinterop`](tools/juicityinterop/)（Juicity 参考客户端），分别通过 `XUI_RELAY_INTEROP_CLIENT` 和 `XUI_JUICITY_INTEROP_CLIENT` 启用。

## 截图

<details>
<summary>点击展开</summary>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./media/01-overview-dark.png">
  <img alt="Overview" src="./media/01-overview-light.png">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./media/02-add-inbound-dark.png">
  <img alt="Inbounds" src="./media/02-add-inbound-light.png">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./media/03-add-client-dark.png">
  <img alt="Add client" src="./media/03-add-client-light.png">
</picture>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./media/05-add-nodes-dark.png">
  <img alt="Configs" src="./media/05-add-nodes-light.png">
</picture>

</details>

## 快速开始

```bash
bash <(curl -Ls https://raw.githubusercontent.com/rosalgee4-lgtm/3x-ui/main/install.sh)
```

若要安装特定版本，请在命令后附加对应的标签（例如 `v3.12.2`）：

```bash
bash <(curl -Ls https://raw.githubusercontent.com/rosalgee4-lgtm/3x-ui/main/install.sh) v3.12.2
```

安装过程中会生成随机的用户名、密码和访问路径。安装完成后，运行 `x-ui` 打开管理菜单，您可以在其中启动/停止服务、查看或重置登录凭据、管理 SSL 证书等。

每个发布资源都会在其旁边附带一个 `.sha256` 校验和。`install.sh` 和更新程序都会据此校验压缩包，不匹配时中止。

完整文档（安装、配置、运维以及完整的 API 参考）请访问 **[docs.sanaei.dev](https://docs.sanaei.dev/zh)**。

### 无人值守安装

安装程序也可以**非交互式**运行，适用于 cloud-init。
设置 `XUI_NONINTERACTIVE=1`（或在无 TTY 的情况下通过管道传入），它就会全程
零提示地完成端到端安装，生成随机凭据并写入
`/etc/x-ui/install-result.env`。请参阅 [`deploy/`](deploy/)：

- [Cloud-init user-data](deploy/cloud-init/) — 在任意云平台上无人值守安装（Hetzner/AWS/DO/Vultr/GCP/Azure/Oracle）
- [Hetzner Cloud 说明](deploy/marketplace/hetzner/) — 在 Hetzner 上基于 cloud-init 的部署

## 支持的平台

**操作系统：** Ubuntu、Debian、Armbian、Fedora、CentOS、RHEL、AlmaLinux、Rocky Linux、Oracle Linux、Amazon Linux、Virtuozzo、Arch、Manjaro、Parch、openSUSE (Tumbleweed / Leap)、Alpine 和 Windows。

**架构：** `amd64` · `386` · `arm64` (aarch64) · `armv7` · `armv6` · `armv5` · `s390x`。

## 数据库选项

3X-UI 支持两种后端，可在安装时选择：

- **SQLite**（默认）— 位于 `/etc/x-ui/x-ui.db` 的单个文件。无需配置，适合中小型部署。
- **PostgreSQL** — 推荐用于大量客户端或多节点设置。安装程序可以为您在本地安装 PostgreSQL，或接受指向现有服务器的 DSN。

运行时通过环境变量选择后端（安装程序会为您写入 `/etc/default/x-ui`）：

```
XUI_DB_TYPE=postgres
XUI_DB_DSN=postgres://xui:password@127.0.0.1:5432/xui?sslmode=disable
```

### 将现有的 SQLite 安装迁移到 PostgreSQL

```bash
x-ui migrate-db --dsn "postgres://xui:password@127.0.0.1:5432/xui?sslmode=disable"
# 然后在 /etc/default/x-ui 中设置 XUI_DB_TYPE 和 XUI_DB_DSN 并重启：
systemctl restart x-ui
```

源 SQLite 文件保持不变；在确认新后端正常工作后，请手动删除它。

### Docker

默认的 `docker compose up -d` 仍使用 SQLite。若要使用捆绑的 PostgreSQL 服务运行，请取消注释 `docker-compose.yml` 中的两行 `XUI_DB_*` 环境变量，并使用该 profile 启动：

```bash
docker compose --profile postgres up -d
```

该镜像捆绑了 Fail2ban（默认启用），用于强制执行按客户端的 **IP 限制**。Fail2ban 使用 `iptables` 封禁违规者，这需要 `NET_ADMIN` 权限。`docker-compose.yml` 已通过 `cap_add` 授予该权限；如果您改用 `docker run` 启动容器，请自行添加这些权限，否则封禁只会被记录而永远不会生效：

```bash
docker run -d --cap-add=NET_ADMIN --cap-add=NET_RAW ... ghcr.io/rosalgee4-lgtm/3x-ui
```

## 环境变量

| 变量 | 说明 | 默认值 |
| --- | --- | --- |
| `XUI_DB_TYPE` | 数据库后端：`sqlite` 或 `postgres` | `sqlite` |
| `XUI_DB_DSN` | PostgreSQL 连接字符串（当 `XUI_DB_TYPE=postgres` 时） | — |
| `XUI_DB_FOLDER` | SQLite 数据库文件所在目录 | `/etc/x-ui` |
| `XUI_DB_MAX_OPEN_CONNS` | 最大打开连接数（PostgreSQL 连接池） | — |
| `XUI_DB_MAX_IDLE_CONNS` | 最大空闲连接数（PostgreSQL 连接池） | — |
| `XUI_INIT_WEB_BASE_PATH` | Web 面板的初始 URI 路径 | `/` |
| `XUI_ENABLE_FAIL2BAN` | 启用基于 Fail2ban 的 IP 限制 | `true` |
| `XUI_LOG_LEVEL` | 日志级别（`debug`、`info`、`warning`、`error`） | `info` |
| `XUI_DEBUG` | 启用调试模式 | `false` |
| `XUI_TUNNEL_HEALTH_MONITOR` | 启用隧道健康监控（探测某个 URL，在连续多次失败后重启 xray；重启会断开所有客户端） | `false` |
| `XUI_TUNNEL_HEALTH_PROXY` | 探测请求所经过的代理；将其指向本地 xray 入站，使探测能够测试隧道（例如 `socks5://127.0.0.1:1080`）。留空表示探测仅检查主机连通性 | — |
| `XUI_TUNNEL_HEALTH_URL` | 用于检测隧道健康状况的探测 URL | `https://www.cloudflare.com/cdn-cgi/trace` |
| `XUI_TUNNEL_HEALTH_INTERVAL` | 两次探测之间的间隔 | `30s` |
| `XUI_TUNNEL_HEALTH_TIMEOUT` | 单次探测的超时时间 | `10s` |
| `XUI_TUNNEL_HEALTH_FAILURES` | 触发重启前的连续失败次数 | `3` |
| `XUI_TUNNEL_HEALTH_COOLDOWN` | 两次连续重启之间的最小间隔 | `5m` |
| `NODE_TOKEN_ENCRYPTION` | 节点 API 令牌的静态加密：`off`、`migration` 或 `required`（注意：无 `XUI_` 前缀） | `off` |
| `XUI_NODE_TOKEN_KEY_FILE` | JSON 密钥环（权限 `0600`），包含活动密钥 ID 及其 base64 编码的 32 字节密钥 | `/etc/x-ui/node_token_key.json` |
| `XUI_NODE_TOKEN_KEY` | 单个 base64 编码的 32 字节密钥，仅在无法加载密钥文件时使用 | — |

完整列表请参阅[环境变量参考](https://docs.sanaei.dev/zh/docs/reference/env-vars)。

## 支持的语言

面板界面提供 14 种语言：

English · فارسی · العربية · 中文（简体） · 中文（繁體） · Español · Русский · Українська · Türkçe · Tiếng Việt · 日本語 · Bahasa Indonesia · Português (Brasil) · Slovenčina

## 贡献

欢迎贡献。在提交 issue 或 pull request 之前，请阅读[贡献指南](/CONTRIBUTING.md)。

## 特别感谢

- [alireza0](https://github.com/alireza0/)

## 致谢

- [Iran v2ray rules](https://github.com/FDeghy/Iran-v2ray-rules) (许可证: **GPL-3.0**): _增强的 v2ray/xray 和 v2ray/xray-clients 路由规则，内置伊朗域名，专注于安全性和广告拦截。_
- [Russia v2ray rules](https://github.com/runetfreedom/russia-v2ray-rules-dat) (许可证: **GPL-3.0**): _此仓库包含基于俄罗斯被阻止域名和地址数据自动更新的 V2Ray 路由规则。_

## 社区工具

社区围绕 3x-ui 构建的工具和集成。

- [terraform-provider-3x-ui](https://github.com/batonogov/terraform-provider-threexui) (许可证: **MIT**): _使用 Terraform / OpenTofu 通过代码管理入站、客户端、面板设置和 Xray 配置。_
- [3X-UI Manager](https://github.com/yukh975/3X-UI-Manager) (许可证: **MIT**): _3x-ui 的原生 Android 客户端 — 仪表板、入站、带二维码分享的客户端、节点以及多面板管理。可在 F-Droid 获取。_
- [3x-ui-exporter](https://github.com/nike38rus/3x-ui-exporter) (许可证: **MIT**): _适用于 3x-ui 和 Xray Core 的轻量级 Prometheus 导出器和 Grafana 仪表板 — 实时流量吞吐、活跃客户端、打开的套接字、负载均衡器和延迟健康状况。_

## 支持项目

**如果这个项目对您有帮助，您可以给它一个**:star2:

<a href="https://www.buymeacoffee.com/MHSanaei" target="_blank">
<img src="./media/default-yellow.png" alt="Buy Me A Coffee" style="height: 70px !important;width: 277px !important;" >
</a>

</br>
<a href="https://nowpayments.io/donation/hsanaei" target="_blank" rel="noreferrer noopener">
   <img src="./media/donation-button-black.svg" alt="Crypto donation button by NOWPayments">
</a>

## 星标历史

<a href="https://www.star-history.com/?repos=mhsanaei%2F3x-ui&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=mhsanaei/3x-ui&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=mhsanaei/3x-ui&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=mhsanaei/3x-ui&type=date&legend=top-left" />
 </picture>
</a>

<p align="center">
 <a href="https://www.star-history.com/mhsanaei/3x-ui">
  <picture><source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=MHSanaei/3x-ui&type=rank&theme=dark" /><source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=MHSanaei/3x-ui&type=rank" /><img alt="Star History Rank" src="https://api.star-history.com/badge?repo=MHSanaei/3x-ui&type=rank" /></picture> <picture><source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/badge?repo=MHSanaei/3x-ui&type=trending&theme=dark" /><source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/badge?repo=MHSanaei/3x-ui&type=trending" /><img alt="GitHub Trending Repository of the Day" src="https://api.star-history.com/badge?repo=MHSanaei/3x-ui&type=trending" /></picture>
 </a>
</p>
