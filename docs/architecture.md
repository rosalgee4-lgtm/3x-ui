# 3x-ui — 架构与代码地图

> 面向贡献者和 AI 编程代理的导航地图（由 `CLAUDE.md` 引用）。
> 目标：一步跳到正确的文件，而不是在整个代码树里 grep。
> 本文跟踪 `main` 分支 —— 路径反映最新改动，因此请以当前代码树为准核对，而不是以某个
> 固定的发布版本为准（Go 模块为 `github.com/mhsanaei/3x-ui/v3`）。
>
> **使用方法：** 先读“心智模型”和“请求生命周期”，再用 **症状 → 文件索引** 定位要改的地方。
> 添加代码时遵守 **分层规则**，并用 **构建 / 测试 / Lint** 中的命令验证改动。

---

## 1. 心智模型（30 秒版本）

3x-ui 是 **[Xray-core](https://github.com/XTLS/Xray-core) 的 Web 控制面板**。Go 后端是唯一的
事实来源：它把入站、客户端和设置存进数据库，根据这些状态渲染出 Xray 的 JSON 配置，监管 Xray
子进程，并对外提供 REST + WebSocket API。界面是一个 React SPA（由 Vite 构建，嵌入 Go 二进制）。
另有一个独立的 HTTP 服务器，负责向终端用户提供 **订阅链接**。

面板监管若干 **托管子进程**：Xray-core 本身，以及在存在 MTProto 入站时运行的一个专用代理子进程：

- **用于 MTProto 入站的 `mtg-multi`**（`github.com/mhsanaei/mtg-multi`，从源码构建的多密钥分支；
  `internal/mtproto/`）：每个入站一个进程，通过该分支的 `[secrets]` 段为所有挂载的客户端提供各自的
  FakeTLS 密钥，并可通过 `[secret-ad-tags]` 为每个客户端配置赞助频道广告标签。客户端或广告标签的修改
  通过该分支的管理 API（`PUT /secrets`，由每进程独立的 bearer 令牌保护）热更新；在旧版二进制上则
  回退为重启进程。

与之相对，**AmneziaWG**（`internal/amneziawgnet/`）和 **TUIC v5**（`internal/tuic/`）以
**进程内原生 Go 服务器** 的形式运行，不依赖外部子进程，通过回环 SOCKS5 中继把客户端流量桥接进 Xray-core。

**AnyTLS、NaiveProxy、Juicity 和 Snell**（`internal/anytls/`、`internal/naive/`、
`internal/juicity/`、`internal/snell/`）同样由面板自身提供服务（Xray-core 不实现其中任何一种），
并复用 TUIC 的管线：每种协议都注册一个 `tuic.Driver`（`tuic.RegisterDriver`，见
`internal/tuic/driver.go`），于是由 TUIC 管理器监管它的监听器，并共用同一套中继入站、中继闸门
（relay gate）、流量任务和流量日志（journal）。面板把每个通过认证的客户端经回环 SOCKS 入站转发进
Xray，因此路由、出站和按客户端的流量统计都与其他入站一致。`model.Protocol.IsNativeRelay()` 是这一族
协议（TUIC + 上述四种）的唯一清单；`internal/relaysrv/` 是四种服务器共用的基础（用户表、会话吊销、
流量计数器，以及从入站的 `streamSettings` 读取 TLS/REALITY）。它们的客户端与 TUIC 一样带有 UUID
和密码；AnyTLS 和 Snell 仅凭密码识别客户端，因此面板拒绝同一入站内两个客户端共用一个密码。

- **AnyTLS**：运行在 TLS 或 REALITY 之上，分享链接为
  `anytls://password@host:port/?security=tls|reality...`。mihomo/Clash Meta 可以使用基于 TLS 的
  AnyTLS，但没有任何 mihomo 版本支持基于 REALITY 的 AnyTLS（需要基于 sing-box 的客户端），因此
  REALITY 入站不会出现在 Clash 订阅中。
- **NaiveProxy**：带 NaiveProxy 填充（padding）的 HTTPS 正向代理（HTTP/2 和 HTTP/1.1 CONNECT）；
  仅支持 TLS，不支持 HTTP/3/QUIC。用户名是客户端 UUID，密码是客户端密码，链接为
  `naive+https://uuid:password@host:port/`。没有有效凭据的探测请求只会得到普通的 404。
- **Juicity**：基于 QUIC；仅支持 TLS（ALPN `h3`）；拥塞控制可选 bbr/cubic/new_reno。链接为
  `juicity://uuid:password@host:port?...`。
- **Snell v4/v5**：每个客户端一个 PSK（即客户端密码）；可选 simple-obfs `http`/`tls` 混淆；UDP 可开关。
  v5 以兼容 v4 的 TCP 线路格式提供服务（未实现 Snell v5 的 QUIC 代理模式）。链接为
  `snell://psk@host:port?version=..&obfs=..&udp=true`；Clash/mihomo 订阅中输出 `type: snell` 条目。
- **四者共同点**：仅限本地面板（不能分配给远程节点，即不具备节点资格）；仅入站（没有出站）；不包含在
  JSON 订阅中。按客户端 IP 限制（limitIp）对这些协议不生效（与 TUIC 相同）。

服务器与进程，全部由 `main.go` 启动：

| 服务器 / 进程      | 包                                                                                                         | 用途                                                                                   | 默认端口           |
| ------------------ | ---------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------- | ------------------ |
| **面板**           | `internal/web`                                                                                             | 管理用 REST/WS API + 提供嵌入的 SPA                                                    | 2053               |
| **订阅**           | `internal/sub`                                                                                             | 向客户端下发配置的公开端点（raw / JSON / Clash）                                       | `subPort` 设置     |
| **Xray-core**      | 由 `internal/xray` 监管                                                                                    | 真正的代理引擎；是子进程，不是 Go 代码                                                 | `inbounds[].port`  |
| **mtg-multi**      | 由 `internal/mtproto` 监管                                                                                 | 为 MTProto 入站服务的 MTProto 代理子进程（多密钥）                                     | 每个入站各自的端口 |
| **原生中继监听器** | 由 `internal/tuic` 监管（驱动：`internal/anytls`、`internal/naive`、`internal/juicity`、`internal/snell`） | 面板进程内提供的 TUIC、AnyTLS、NaiveProxy、Juicity、Snell 入站，经回环 SOCKS 转入 Xray | 每个入站各自的端口 |

解释了大部分复杂度的两个关键概念：

1. **数据库 → Xray 配置管线。** 入站和客户端存放在数据库中。每次变更后，后端都会重新生成 Xray
   配置并应用 —— 优先采用 _热差异_（hot diff，通过 gRPC API 在线修改），而不是完整重启进程。见 §5.1。
2. **Runtime 抽象（多节点）。** 一个面板可以管理远程“节点”（其他 3x-ui 实例）。每个会改变状态的
   入站/客户端操作都通过 `runtime.Runtime` 接口分派，该接口要么是 **`Local`**（本机 Xray 的 gRPC API），
   要么是 **`Remote`**（对子节点发起 HTTPS 调用，支持 `verify`/`skip`/`pin`/`mtls` 四种 TLS 模式）。
   这是整个项目中最重要的抽象。见 §5.2。

---

## 2. 技术栈

**后端（Go 1.27）：**

- Web 框架：**Gin**（`gin-gonic/gin`）+ sessions（cookie 存储）、gzip。
- ORM：**GORM**，搭配 **SQLite**（默认）或 **PostgreSQL**（`XUI_DB_TYPE=postgres`）。
- 调度器：**robfig/cron/v3**（秒级精度），用于所有后台任务。
- Xray：**xtls/xray-core** 作为库引入；面板通过其 **gRPC API** 与运行中的核心通信，同时也通过
  调用外部命令来管理进程。
- 机器人：Telegram 机器人（**mymmrac/telego**）、Discord 机器人（Discord REST API v10 + **gorilla/websocket** Gateway v10）。i18n：**nicksnyder/go-i18n**。
- 其他：gorilla/websocket、gopsutil（系统状态）、go-qrcode、gotp（2FA TOTP）。

**前端（`frontend/`）：**

- **React 19** + **Ant Design 6** + **Vite 8** + **TypeScript**。
- 数据层：基于原生 **Fetch API** 的 **TanStack Query**（`@tanstack/react-query`）；**Zod 4** 模式（schema）。
- 路由：**react-router 8**。图表：**uPlot**（`frontend/src/components/viz/Sparkline.tsx`）。编辑器：**CodeMirror 6**。
- **构建产物输出到 `internal/web/dist/`**（见 `vite.config.js` → `outDir`），并通过 `go:embed`
  嵌入 Go 二进制。共有三个 HTML 入口：`index.html`（面板 SPA）、`login.html`、`subpage.html`。
  SPA 由 Go 服务器提供，没有单独的前端部署。

**重要：** 旧的 Go 模板界面和 `web/assets/` **已经移除**。所有 HTML/JS 都来自嵌入的 Vite `dist/`。
不要在 `internal/web` 里找 `.html` 模板。

---

## 3. 请求生命周期（顺着数据走）

### 3.1 管理 API 请求（例如“添加客户端”）

```
Browser (React, fetch)
  → POST {basePath}/panel/api/...
    → Gin engine (internal/web/web.go: initRouter)
      → middleware chain: SecurityHeaders → MaxBodyBytes (10 MiB; importDB exempt)
                          → [DomainValidator, if webDomain set] → gzip → sessions("3x-ui")
                          → base-path/cache-control context → Localizer
                          → API routes add: ConfigEnvelope (zstd + SHA-256) → CSRF
        → Controller (internal/web/controller/*.go)   // 只处理 HTTP 层：绑定、校验、响应
          → Service (internal/web/service/*.go)        // 业务逻辑 + 事务
            → GORM → DB (internal/database)            // 持久化
            → runtime.Runtime dispatch                 // 应用到 Xray（Local）或节点（Remote）
              → Local:  internal/xray (gRPC API or config regen + restart)
              → Remote: internal/web/runtime/remote.go → HTTPS → child node's API
```

控制器层很薄。**业务逻辑在服务层。** 当 _行为_ 出错时，bug 几乎总在某个 service 文件里，而不是控制器里。

### 3.2 订阅请求（终端用户拉取配置）

```
End user → GET {subPath}/{subId}   (separate server, internal/sub)
  → internal/sub/controller.go (routes: raw / JSON / Clash variants, feature-flagged)
    → internal/sub/service.go (~2.5k lines — the link/config builder)
      → reads inbounds+clients+hosts from DB, renders per-protocol share links /
        Clash YAML / JSON (Host rows can override address/SNI/path per inbound)
```

（终端用户 → 独立的订阅服务器 `internal/sub`；`controller.go` 按功能开关注册 raw / JSON / Clash 路由；
`service.go` 约 2.5k 行，是链接/配置构建器：从数据库读取入站、客户端和 Host，按协议渲染分享链接、
Clash YAML 或 JSON，Host 行可按入站覆盖地址/SNI/路径。AnyTLS、NaiveProxy、Juicity、Snell 的链接
由 `internal/sub/relay_links.go` 生成。）

### 3.3 后台工作（定时任务）

在 `internal/web/web.go` → `startTask()` 中调度。每个任务都是 `internal/web/job/` 中的一个结构体。
例如：每 5 秒轮询 Xray 流量、每 10 秒检查客户端 IP 限制、每 5 秒节点心跳、周期性流量重置
（每小时/每天/每周/每月）。见 §5.4。

---

## 4. 目录地图（什么东西在哪里）

```
3x-ui/
├── main.go                     # 入口：CLI（run / migrate / migrate-db / setting / cert）、
│                               #   启动引导、信号处理、重启循环
├── go.mod / go.sum             # Go 依赖（模块路径以 /v3 结尾）
│
├── internal/                   # 所有后端 Go 代码（私有包）
│   ├── config/                 # 环境变量配置：路径、数据库类型/DSN、日志级别、版本
│   │                           #   所有 XUI_* 环境变量都在这里读取（config.go）
│   ├── database/
│   │   ├── db.go               # InitDB：连接、AutoMigrate、seeder（约 1.4k 行）。数据库热点文件。
│   │   ├── migrate_data.go     # 数据迁移（AutoMigrate 之外的 seeder/规范化逻辑）
│   │   ├── dialect.go          # SQLite 与 Postgres 的 SQL 差异
│   │   ├── dump_sqlite.go      # 数据库导出/备份
│   │   └── model/              # **所有 GORM 模型**（model.go 约 1.1k 行 + 同级文件：
│   │                           #   node_client_traffic.go、node_client_ip.go、
│   │                           #   client_global_traffic.go）。⭐ 了解数据结构从这里开始。
│   │                           #   Protocol 枚举与 Protocol.IsNativeRelay() 也在 model.go。
│   ├── pia/                    # PIA WireGuard 协议客户端（认证、签名的服务器列表、/addKey）
│   ├── eventbus/               # 进程内发布/订阅（带缓冲的 channel）：outbound.down|up、
│   │                           #   xray.crash、node.down|up、cpu.high、memory.high、login.attempt
│   ├── tunnelmonitor/          # 可选的隧道健康探测（XUI_TUNNEL_HEALTH_* 环境变量）：
│   │                           #   HTTP 探测（默认 Cloudflare trace）；连续失败会
│   │                           #   触发 Xray 重启钩子。独立于面板设置。
│   ├── xray/                   # Xray-core 集成（代理引擎的封装）
│   │   ├── process.go          # 启动/监管 Xray 子进程（约 750 行）
│   │   ├── api.go              # 连接运行中 Xray 的 gRPC 客户端（增删用户、统计）（约 800 行）
│   │   ├── hot_diff.go         # ⭐ 计算最小的在线变更，避免完整重启（约 500 行）
│   │   ├── config.go           # Xray 配置对象模型
│   │   ├── inbound.go          # 入站 JSON 整形
│   │   ├── client_traffic.go   # ClientTraffic 模型（持久化为 client_traffics）
│   │   ├── traffic.go          # 流量类型辅助函数
│   │   ├── log_writer.go       # 把 Xray 的 stdout/stderr 接入面板日志
│   │   └── geodata/            # 浏览 geosite/geoip .dat：流式 protowire 读取器、
│   │                           #   缓存的分类索引、路由 token 解析（token.go）
│   │
│   ├── tuic/                   # TUIC v5 入站，也是所有原生中继入站的公共管线：
│   │   ├── manager.go          #   监听器监管与协调（reconcile）
│   │   ├── relay_gate.go       #   中继闸门
│   │   ├── socks_bridge.go     #   回环 SOCKS 桥接，把每个客户端转发进 Xray
│   │   └── driver.go           #   Driver / RegisterDriver：其余原生中继协议在此注册
│   ├── relaysrv/               # AnyTLS/NaiveProxy/Juicity/Snell 共用基础：用户表、会话吊销、
│   │                           #   流量计数器、中继拨号与转发、从 streamSettings 读取 TLS/REALITY；
│   │                           #   relaytest/ 是这些协议的测试所中继进入的 SOCKS5 替身
│   ├── anytls/                 # AnyTLS 入站（TLS 或 REALITY），driver.go 注册驱动
│   ├── naive/                  # NaiveProxy 入站（HTTP/2 与 HTTP/1.1 CONNECT，仅 TLS）
│   ├── juicity/                # Juicity 入站（QUIC，仅 TLS）
│   ├── snell/                  # Snell v4/v5 入站（每客户端 PSK，可选 simple-obfs）
│   │
│   ├── web/                    # 面板服务器
│   │   ├── web.go              # ⭐ 服务器引导：initRouter（所有路由）+ startTask（所有定时任务）
│   │   ├── controller/         # HTTP 处理器（薄层）。每种资源一个文件：
│   │   │   ├── inbound.go      #   /panel/api/inbounds
│   │   │   ├── client.go       #   /panel/api/clients（CRUD + 批量 + IP + 在线）
│   │   │   ├── group.go        #   客户端分组端点
│   │   │   ├── node.go         #   /panel/api/nodes   （多节点管理）
│   │   │   ├── host.go         #   /panel/api/hosts   （按入站的订阅 Host 覆盖）
│   │   │   ├── server.go       #   /panel/api/server  （状态、xray 版本、证书、日志、数据库导入/导出）
│   │   │   ├── setting.go      #   /panel/api/setting （设置 + API 令牌）
│   │   │   ├── xray_setting.go #   /panel/api/xray    （原始 Xray 配置编辑器、WARP/Nord/PIA、geodata）
│   │   │   ├── api.go          #   /panel/api 网关（令牌认证、envelope + CSRF 接线）
│   │   │   ├── index.go        #   登录/登出/csrf/2FA
│   │   │   ├── spa.go          #   /panel 界面路由的 SPA 回落
│   │   │   └── websocket.go    #   WS 升级端点
│   │   ├── service/            # ⭐⭐ 业务逻辑。大部分实际工作都在这里。
│   │   │   ├── inbound.go              # 入站 CRUD 核心（约 1.4k 行）
│   │   │   ├── inbound_node.go         # ⭐ 入站的节点同步：协调、流量合并（约 1.1k 行）
│   │   │   ├── inbound_traffic.go      # 按客户端的流量统计（约 1.1k 行）
│   │   │   ├── inbound_clients.go      # 入站内的客户端操作
│   │   │   ├── inbound_sublink.go      # 入站级订阅链接辅助函数
│   │   │   ├── inbound_migration.go    # 入站结构/格式迁移
│   │   │   ├── inbound_protocol.go     # 协议约束，含节点资格（原生中继四协议不可分配给节点）
│   │   │   ├── inbound_tuic.go         # 原生中继入站（TUIC + 四种新协议）的期望实例 → tuic 管理器
│   │   │   ├── relay_protocol_settings.go # AnyTLS/Naive/Juicity/Snell 保存前校验：允许的传输安全
│   │   │   │                           #   （AnyTLS tls/reality，Naive/Juicity tls，Snell none）及默认值
│   │   │   ├── client_crud.go          # 客户端增删改查
│   │   │   ├── client_bulk.go          # 批量客户端操作（约 1.6k 行）
│   │   │   ├── client_inbound_apply.go # ⭐ 把客户端变更应用到 runtime（Local/Remote）（约 1.2k 行）
│   │   │   ├── client_groups.go        # 客户端分组
│   │   │   ├── client_link.go          # 按客户端生成分享链接
│   │   │   ├── client_external_link.go # 挂在客户端上的外部链接
│   │   │   ├── client_wireguard.go     # WireGuard 客户端特有逻辑
│   │   │   ├── client_paging.go        # 客户端列表的服务端分页/排序/筛选
│   │   │   ├── node.go                 # ⭐ NodeService：CRUD、探测、心跳、脏标记跟踪（约 1.1k 行）
│   │   │   ├── node_mtls.go            # 节点 mTLS 证书管理（主控端）
│   │   │   ├── node_tree.go            # 节点层级 / 后代节点
│   │   │   ├── host.go                 # Host 行（订阅输出覆盖）
│   │   │   ├── server.go               # ServerService：状态、证书、xray 安装、数据库操作（约 2.2k 行）
│   │   │   ├── setting.go              # SettingService：所有面板设置 + 默认值（约 1.3k 行）
│   │   │   ├── setting_mtls.go         # mTLS 设置（节点加固）
│   │   │   ├── traffic_writer.go       # 把流量增量批量持久化到数据库
│   │   │   ├── xray.go                 # ⭐ XrayService：配置生成 + 重启/热应用（约 1.2k 行）
│   │   │   ├── xray_setting.go         # 原始 Xray 配置的持久化
│   │   │   ├── geodata.go              # Geo 数据库浏览 + 路由 token 校验
│   │   │   ├── xray_metrics.go         # Xray 可观测性指标
│   │   │   ├── metric_history.go       # 系统/xray 历史指标
│   │   │   ├── reality_scan.go         # REALITY 目标扫描器
│   │   │   ├── url_safety.go           # 出站 URL 校验（SSRF 防护）
│   │   │   ├── outbound_subscription.go# 出站订阅（如 Warp/Nord 提供商配置）
│   │   │   ├── port_conflict.go        # 检测入站端口冲突
│   │   │   ├── fallback.go             # Xray 回落（共享端口上的 SNI/ALPN 路由）
│   │   │   ├── email/                  # 邮件通知服务（SMTP）
│   │   │   ├── integration/            # 外部提供商：warp.go、nord.go、pia.go
│   │   │   ├── outbound/               # 出站配置服务
│   │   │   ├── panel/                  # 面板级横切服务：
│   │   │   │   ├── panel.go            #   面板级辅助函数
│   │   │   │   ├── user.go             #   管理员认证（bcrypt）
│   │   │   │   ├── api_token.go        #   API 令牌 CRUD（SHA-256 哈希存储）
│   │   │   │   └── websocket.go        #   WS hub / 推送服务
│   │   │   ├── discord/                # Discord 机器人客户端、Gateway v10 与订阅者
│   │   │   └── tgbot/                  # Telegram 机器人命令处理
│   │   ├── runtime/            # ⭐⭐ Local/Remote 节点抽象（见 §5.2）
│   │   │   ├── runtime.go      #   Runtime 接口（契约）
│   │   │   ├── local.go        #   Local 实现 → 本机 Xray gRPC API（原生中继入站转交 tuic 管理器）
│   │   │   ├── remote.go       #   Remote 实现 → 对子节点发起 HTTPS 调用
│   │   │   ├── tls_client.go   #   每节点的 HTTP 客户端：verify / skip / pin / mtls
│   │   │   └── manager.go      #   RuntimeFor(nodeID) → 选择 Local 或 Remote
│   │   ├── job/               # 定时任务结构体（每个任务一个文件 —— 见 §5.4）
│   │   ├── middleware/        # Gin 中间件：security.go（响应头/HSTS）、bodylimit.go、
│   │   │                      #   domainValidator.go、validate.go（CSRF）、config_envelope.go
│   │   ├── global/           # 全局单例：web 服务器 + 订阅服务器句柄、重启钩子
│   │   ├── network/          # 自定义网络监听器（例如支持 proxy-protocol）
│   │   ├── session/          # Session/cookie 辅助函数
│   │   ├── websocket/        # WS hub 实现
│   │   ├── locale/ + translation/  # i18n 中间件 + 14 个语言 JSON 词条文件
│   │   ├── entity/           # 共享的请求/响应 DTO
│   │   └── dist/             # ⚠️ Vite 构建产物，经 go:embed 嵌入（生成文件 —— 不要手改）
│   │
│   ├── sub/                   # 订阅服务器（与面板分开）
│   │   ├── sub.go             #   服务器引导
│   │   ├── controller.go      #   raw / JSON / Clash 订阅格式的路由
│   │   ├── service.go         # ⭐ 链接/配置构建器（约 2.5k 行 —— 分享链接逻辑在这里）
│   │   ├── relay_links.go     #   AnyTLS/NaiveProxy/Juicity/Snell 分享链接
│   │   │                      #   （anytls:// naive+https:// juicity:// snell://）
│   │   ├── relay_clash.go     #   上述协议中 mihomo 能拨号的 Clash 条目（仅 TLS 的 AnyTLS、Snell）
│   │   ├── json_service.go    #   JSON 订阅格式
│   │   ├── clash_service.go   #   Clash/Mihomo YAML 格式
│   │   ├── clash_external.go  #   外部 Clash 配置集成
│   │   ├── external_subscription.go / external_config.go  # 外部订阅导入/聚合
│   │   ├── host_sub.go        #   把 Host 行覆盖应用到订阅输出
│   │   ├── endpoint.go        #   订阅端点配置
│   │   ├── vless_route.go     #   VLESS 路由整形
│   │   ├── remark_vars.go     #   备注变量展开
│   │   └── links.go           #   链接辅助函数
│   │
│   ├── mtproto/              # 内置 MTProto（Telegram）代理：manager.go + 各操作系统的
│   │                         #   进程监管 + 孤儿进程清理
│   ├── logger/              # 应用日志（op/go-logging + lumberjack 轮转）
│   └── util/                # 叶子级辅助函数（不含业务逻辑）：
│       ├── common/          #   错误、杂项
│       ├── crypto/          #   密钥/证书生成（x25519、ML-KEM/ML-DSA、ECH）
│       ├── link/            #   出站分享链接构建原语
│       ├── wirecodec/ + wireguard/  # WireGuard 编解码 + 集成辅助函数
│       └── random/, json_util/, reflect_util/, sys/, netproxy/, netsafe/, ldap/
│
├── frontend/                 # React SPA（构建到 internal/web/dist）
│   ├── vite.config.js        # ⭐ 构建配置：outDir → ../internal/web/dist，开发服务器 :5173
│   │                         #   （strict）代理到 :2053，入口 index/login/subpage.html
│   ├── package.json          # 脚本：dev / build / preview / lint / typecheck / test / gen
│   └── src/
│       ├── main.tsx / routes.tsx / queryClient.ts   # SPA 入口、路由、query 客户端
│       ├── entries/          # 额外的 HTML 入口：login.tsx、subpage.tsx
│       ├── pages/            # ⭐ 路由页面。与面板的功能区一一对应：
│       │   ├── inbounds/     #   入站列表 + 庞大的入站表单（协议/安全/传输）
│       │   ├── clients/      #   客户端管理页面
│       │   ├── nodes/        #   多节点界面
│       │   ├── hosts/        #   订阅 Host 覆盖界面
│       │   ├── xray/         #   原始 Xray 配置界面（路由、dns、出站、负载均衡器、覆盖）
│       │   ├── index/        #   仪表盘/首页
│       │   └── settings/, groups/, sub/, login/, api-docs/
│       ├── api/              # ⭐ 数据层：http-init、QueryProvider、queryKeys、websocket 桥接
│       │   └── queries/      #   TanStack Query 钩子（useNodesQuery、useStatusQuery、…）
│       ├── schemas/          # Zod 模式：protocols、forms、api、primitives
│       │                     #   （protocols/inbound/ 下有 anytls.ts、naive.ts、juicity.ts、snell.ts、relay-client.ts）
│       ├── generated/        # ⚠️ 由 Go 生成（见 §5.5）：schemas.ts、types.ts、zod.ts、examples.ts
│       ├── components/       # 可复用界面组件（clients/ form/ geodata/ ui/ viz/ feedback/ utility/）
│       ├── lib/              # 前端领域逻辑（xray/ inbounds/ clients/）
│       ├── hooks/, models/, layouts/, i18n/, utils/, styles/
│       └── test/             # Vitest + golden 固定样例（配置生成快照测试）
│
├── tools/openapigen/         # ⭐ 根据 Go 类型生成 frontend/src/generated/* 的 Go 程序（§5.5）
├── tools/relayinterop/       # 互通探针：经真实 mihomo 出站（Snell 或 AnyTLS）拨号（独立 Go 模块，
│                             #   通过 XUI_RELAY_INTEROP_CLIENT 启用）
├── tools/juicityinterop/     # 互通探针：经参考 Juicity 客户端拨号（独立 Go 模块，
│                             #   通过 XUI_JUICITY_INTEROP_CLIENT 启用）
├── docs/                     # Markdown 文档（本文件、custom-subscription-templates.md、…）
├── media/                    # README 图片
│
├── Dockerfile / docker-compose.yml / DockerEntrypoint.sh / DockerInit.sh   # 容器构建/运行
├── install.sh / update.sh / x-ui.sh                        # VPS 安装 + 管理 CLI
├── x-ui.service.*  / x-ui.rc                               # systemd 单元（debian/rhel/arch）+ rc 脚本
├── windows_files/                                          # Windows 服务支持
└── .github/workflows/        # CI：ci.yml、codeql.yml、docker.yml、release.yml、
                              #     mutation.yml、cleanup_caches.yml、claude-pr-review.yml、
                              #     claude-issue-analyst.yml
```

---

## 5. 横切子系统（跨越多个文件的部分）

### 5.1 数据库 → Xray 配置管线（配置生成与应用）

面板从不在控制器里直接修改 Xray 的运行配置。流程如下：

1. 某个 service 修改数据库状态（入站/客户端/设置）。
2. `XrayService`（`service/xray.go`）根据数据库状态构建全新的 `xray.Config`（`GetXrayConfig`）。
3. 它会尝试 **热应用**（`tryHotApply` → `xray/hot_diff.go`）：比较新旧配置的差异，只通过 Xray
   gRPC API 推送增量（增删入站、增删用户）—— **不重启进程**，因此已有连接得以保留。
4. 如果差异无法热应用（结构性变更），则回退为 **完整重启** Xray 进程（`xray/process.go`）。

重启通过一个原子的“需要重启”标志实现防抖（`SetToNeedRestart` / `IsNeedRestartAndSetFalse`），
由 `startTask()` 中注册的 `@every 30s` 定时任务消费 —— 同一时间窗口内无论发生多少次变更，最多只重启一次。

**关键文件：** `service/xray.go`（编排）、`xray/hot_diff.go`（差异算法）、
`xray/process.go`（进程生命周期）、`xray/api.go`（gRPC 调用）、`xray/config.go`（配置模型）。

入站列表的统计信息只从 `clients` 读取 UUID、email 和订阅 ID，并通过 `client_inbounds` 关联，
每批最多 400 个不同的入站 ID。完整的客户端记录仍是 Xray 和订阅的数据来源。缺失的共享客户端流量
按 email 获取，包括归属于请求列表之外某个入站的行；补全时会保留已存储的流量、生命周期和最后在线字段。

### 5.2 Runtime 抽象 —— Local 与 Remote（多节点）⭐ 最重要

“节点”（`model.Node`）是由本面板控制的另一个 3x-ui 实例。每个会改变状态的入站/客户端操作都经过
`runtime.Runtime` 接口，因此无论目标是本机 Xray 还是远程节点，都可以使用 _同一份 service 代码_。

- **接口：** `internal/web/runtime/runtime.go` —— `Name`、`AddInbound`、`DelInbound`、
  `UpdateInbound`、`AddUser`、`RemoveUser`、`UpdateUser`、`DeleteUser`、`AddClient`、
  `RestartXray`、`ResetClientTraffic`、`ResetInboundTraffic`、`ResetAllTraffics`。
- **`Local`**（`local.go`）：直接调用本机 Xray 的 gRPC API。
- **`Remote`**（`remote.go`）：把操作序列化后通过 HTTPS 发送到子节点的 API。
- **TLS 模式**（`tls_client.go`，每节点的 `TlsVerifyMode`）：
  `verify`（系统 CA，默认）/ `skip`（不校验）/ `pin`（叶子证书的 SHA-256 必须与 `PinnedCertSha256`
  一致）/ `mtls`（主控端出示客户端证书；节点证书按系统根证书校验；API 令牌可选）。主控端证书管理：
  `service/node_mtls.go` + `service/setting_mtls.go`。
- **分派：** `manager.go` → `Manager.RuntimeFor(nodeID *int)`；nodeID 为 `nil` → `Local`，否则返回
  缓存/懒加载的 `Remote`。`InvalidateNode(id)` 丢弃缓存的远程客户端。

Bearer 令牌应使用与调用方职责相匹配的最窄作用域：

| 作用域       | 访问权限                                                            |
| ------------ | ------------------------------------------------------------------- |
| `monitor`    | 只读的状态、版本和指标端点。                                        |
| `node-sync`  | 节点配置、入站/客户端同步、流量和 Xray。                            |
| `node-admin` | `node-sync` 的全部权限，外加 `POST /panel/api/server/updatePanel`。 |
| `admin`      | 所有面板 API 端点；用于完全受信任的自动化。                         |

在应用入站规则时，`node-admin` 仍被视为节点同步身份。这样既保留了节点专属的校验路径，又把软件
更新权限与普通的 `node-sync` 凭据分开。在 mTLS 连接上，只有有效的 `node-admin` bearer 才会提升
请求权限；其他 bearer 作用域保持原有的 mTLS `node-sync` 行为。已有令牌保留其存储的作用域，没有
作用域的旧令牌仍会迁移为 `admin`。

**节点身份与归属（难点）。** 入站同时带有 `NodeID` _和_ `OriginNodeGuid`。由于入站可以跨多跳推送，
面板使用 **稳定的 GUID** 而非本地 ID，把流量和在线客户端归属回发起它的面板。相关逻辑：
`service/inbound_node.go`（`ReconcileNode`、`SetRemoteTraffic`、GUID 合并、`synthNodeGuid`、
`panelGuid`）和 `service/node.go`（`effectiveNodeGuid`、心跳、脏标记跟踪）。节点的“脏”标志驱动
**反熵协调**，使离线节点上的入站修改在其重新连接后收敛。

注意：原生中继四协议（AnyTLS、NaiveProxy、Juicity、Snell）只能在本地面板运行，不能分配给节点
（`service/inbound_protocol.go` 中的节点资格检查；前端对应 `frontend/src/lib/xray/node-protocols.ts`
的 `NODE_ELIGIBLE_PROTOCOLS`）。

**节点 bug 去哪里找：**

- 操作没有到达节点 → `runtime/remote.go` + `runtime/manager.go`。
- 跨多跳的流量/在线归属错误 → `service/inbound_node.go`（GUID 合并路径）。
- 节点显示离线 / 状态陈旧 → `job/node_heartbeat_job.go` + `service/node.go`（`Probe`、`UpdateHeartbeat`）。
- 离线节点的修改在重连后未生效 → `service/inbound_node.go` + `service/node.go` 中的脏标记/协调逻辑（`MarkNodeDirty`/`ClearNodeDirty`/`NodeSyncState`）。
- TLS/mTLS 握手失败 → `runtime/tls_client.go`、`service/node_mtls.go`、`service/node.go`（`FetchCertFingerprint`）。

### 5.3 流量统计

按客户端和按入站的上/下行计数器来自 Xray 的统计 API，并持久化到数据库。Xray 流量任务轮询核心；
节点流量从子节点拉取，并与基于 GUID 的基线合并，以避免重置后重复计数。

**关键文件：** `service/inbound_traffic.go`、`service/traffic_writer.go`、
`job/xray_traffic_job.go`、`job/node_traffic_sync_job.go`、`service/inbound_node.go`
（`SetRemoteTraffic` / `upsertNodeBaseline`），模型 `xray.ClientTraffic`、
`model.NodeClientTraffic`、`model.ClientGlobalTraffic`（跨主控端的总量）。
客户端重置按其所在节点排入 `model.NodePendingReset`（`service/node_reset_queue.go`），并由节点同步
反复重放，直到节点接受为止。
原生中继入站（TUIC、AnyTLS、NaiveProxy、Juicity、Snell）的按客户端流量由 `job/tuic_job.go` 从
tuic 管理器收集（崩溃恢复用的流量日志见 `job/tuic_journal.go`）；入站总流量则经回环 SOCKS 中继由
`xray_traffic_job` 统计。

客户端变更在本地事务提交时预留节点分派轮次。在等待分派之前会释放写入器和入站互斥锁。相互冲突的
入站按顺序执行，相互独立的入站可使用节点上四个在线槽位中的任意一个，完整删除和协调则使用独占的
节点轮次。每次在线推送最多等待四秒获得轮次，之后整个 RPC 批次最多有四秒时间。饱和的增量会保持
脏状态，留待协调处理。完整删除存入事务性的节点发件箱（outbox），并不断重试，直到直接对端确认已删除
或不存在。HTTP 请求还可能包含校验、写入器等待以及多轮入站工作。直接确认可以在这些结果之外报告下游
仍有待处理的工作。

节点流量轮询在共享的 worker 上限内彼此独立地运行。发布者汇总每个符合条件节点的最新有效速度样本。
显示用样本在两个五秒窗口后过期，并保留累计计数器基线供下一次轮询使用。
周期性重置：`job/periodic_traffic_reset_job.go`（以 `Inbound.TrafficReset` 为依据）。

跨面板总量按主控端 GUID 和托管的 email 存储，与本地 `client_traffics` 分开。方向性计数器的变化
（包括数值变小和重置）在下一次推送时持久化。总量不变时，仅当已持久化的时间戳至少已过一小时才刷新；
推送仍发送相同的批次。显示和配额读取保留 24 小时（含边界）的已持久化行新鲜度窗口。完整列表快照
仍只在本地使用，而精简/详情读取和向下游转发保留各自的全局叠加数据。

心跳降低的是存活判断的精度，而不是计数器传播：相对于最后一次不变的推送，空闲的主控端最多可能
提前一小时过期。活跃的每小时刷新留下约 23 小时的漏推余量。这里没有增加缓存、外部服务或可配置的间隔。

#### 远程客户端耗尽切断

当有效的“耗尽后重启”设置启用时，主控端会在禁用耗尽客户端的同一事务中记录远程切断。凭据变更通过
常规配置路径下发。具备能力的接收端会先校验自己的面板 GUID 和当前 Xray 配置，然后才确认已停用的
客户端无法再使用其已建立的会话。丢失的响应仍可重试。对同一已禁用客户端的元数据编辑不会撤销尚未
完成的切断。

旧版接收端在配置协调完成后使用整个核心重启。主控端在分派前记录本次尝试，对已知发生在请求送达
之前的失败以及 HTTP 401 或 403 拒绝重新安排，若无法确认结果则保留一条未解决记录。它不会重放结果
不明确的重启。请升级同一个接收端，以便主控端能通过绑定 GUID 的 API 验证切断。在旧版接收端上，
请核实已禁用的凭据；如果切断很紧急，请由运维人员显式重启。该手动重启不会确认主控端上的记录。
当无法再验证原始旧版令牌绑定时，轮换令牌需要进行绑定 GUID 的恢复。

### 5.4 后台任务（定时任务）

全部在 `web.go` → `startTask()` 中注册。每个任务都是 `internal/web/job/` 中带 `Run()` 方法的结构体：

| 调度             | 任务                                                                                             | 用途 / 条件                                                                                                    |
| ---------------- | ------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------------------- |
| `@every 1s`      | `check_xray_running_job`                                                                         | Xray 挂掉时重启（连续 2 次检测为宕机）                                                                         |
| `@every 30s`     | （`startTask` 中的内联函数）                                                                     | 防抖的 Xray 重启 —— 消费“需要重启”标志（§5.1）                                                                 |
| `@every 5s`      | `xray_traffic_job`                                                                               | 从 Xray 拉取流量统计（启动延迟 5 秒）                                                                          |
| `@every 5s`      | `node_heartbeat_job`                                                                             | 探测子节点（在线/离线）                                                                                        |
| `@every 5s`      | `node_traffic_sync_job`                                                                          | 拉取并合并节点流量；推送协调                                                                                   |
| `@every 10s`     | `check_client_ip_job`                                                                            | 记录客户端 IP（30 分钟窗口）并执行按客户端 IP 限制                                                             |
| `@every 10s`     | `mtproto_job`                                                                                    | 根据已启用的 MTProto 入站协调 `mtg` 子进程                                                                     |
| `@every 10s`     | `amneziawg_job`                                                                                  | 根据已启用的本地入站协调内置 AmneziaWG 接口                                                                    |
| `@every 10s`     | `tuic_job`                                                                                       | 根据已启用的本地原生中继入站（TUIC、AnyTLS、NaiveProxy、Juicity、Snell）协调监听器，收集按客户端流量和在线状态 |
| `@every 5m`      | `outbound_subscription_job`                                                                      | 刷新出站提供商配置                                                                                             |
| `@every 5m`      | `reap_sync_orphans_job`                                                                          | 修复旧版激活到期时间，然后清理同步孤儿和无主历史记录                                                           |
| `@every 10m`     | `clear_logs_job`（`PruneXrayLogsJob`）                                                           | 当 Xray access/error 日志任一超过 64 MiB 时截断                                                                |
| `@hourly`        | `warp_ip_job`、`periodic_traffic_reset_job("hourly")`                                            | WARP IP 轮换；流量重置                                                                                         |
| `@daily`         | `clear_logs_job`、`periodic_traffic_reset_job("daily")`、`periodic_traffic_reset_job("monthly")` | IP 限制日志和 Xray access/error 日志清理；每日重置以及到期的每月重置                                           |
| `@weekly`        | `periodic_traffic_reset_job("weekly")`                                                           | 每周流量重置                                                                                                   |
| 默认 `@every 1m` | `ldap_sync_job`                                                                                  | 仅在启用 LDAP 时；调度可配置                                                                                   |
| 默认 `@daily`    | `stats_notify_job`                                                                               | 仅在启用 TG 机器人时；调度可配置                                                                               |
| 默认 `@daily`    | `discord_notify_job`                                                                             | 仅在启用 Discord 机器人时；调度可配置                                                                          |
| `@every 2m`      | `check_hash_storage`                                                                             | 仅在启用 TG 机器人时；让机器人回调哈希过期                                                                     |
| `@every 1m`      | `check_cpu_usage`                                                                                | 仅在配置了 CPU 告警（TG、Discord 或邮件）时；发布 `cpu.high`                                                   |
| `@every 1m`      | `check_memory_usage`                                                                             | 仅在配置了内存告警（TG、Discord 或邮件）时；发布 `memory.high`                                                 |
| 可配置           | `free_os_memory`                                                                                 | 仅当 `sys.MemoryReleaseIntervalMinutes() > 0` 时；把堆内存归还给操作系统                                       |

要修改某件事 _何时_ 运行，编辑 `startTask()`；要修改它 _做什么_，编辑对应的任务文件。

### 5.5 类型生成（Go → TypeScript）⚠️ 不要手改生成文件

Go 后端是模式（schema）的事实来源。`tools/openapigen`（一个 Go 程序，带有导出类型的 `StructAllow`
白名单）生成 `frontend/src/generated/{schemas,types,zod,examples}.ts`。前端构建会先运行它：

- `npm run gen:zod` → `go run ./tools/openapigen`（从 Go 重新生成）
- `npm run gen:api` → 构建 OpenAPI 文档（`scripts/build-openapi.mjs`，由手工维护的端点注册表
  `src/pages/api-docs/endpoints.ts` 驱动）
- `npm run build` 先运行 `gen:api`，再运行 `vite build`。

**含义：** 如果你修改了跨越 API 边界的 Go 模型/DTO，请重新生成前端类型（`cd frontend && npm run gen`），
而不是手动编辑 `src/generated/`。

### 5.6 分享链接 / 订阅生成

有两条不同的代码路径生成客户端配置：

- **面板中的按客户端链接**（界面里的“复制链接”/二维码）：`service/client_link.go`
  - `util/link/outbound.go`。
- **订阅端点**（客户端应用轮询的地址）：`internal/sub/service.go`（raw 链接）、
  `internal/sub/json_service.go`（JSON）、`internal/sub/clash_service.go`（Clash YAML）。
  **`Host` 行**（`model.Host`，在 /panel/api/hosts 下编辑）在订阅输出中按入站覆盖地址/SNI/路径/
  安全设置 —— 在 `sub/host_sub.go` 中应用。
- **原生中继四协议**：`internal/sub/service.go` 把 AnyTLS、NaiveProxy、Juicity、Snell 分派给
  `internal/sub/relay_links.go`（`genRelayLink`，生成 `anytls://`、`naive+https://`、`juicity://`、
  `snell://` 链接）；Clash/mihomo 条目由 `internal/sub/relay_clash.go`（`buildRelayProxy`）生成，
  只包含 mihomo 能拨号的：基于 TLS 的 AnyTLS（REALITY 入站被排除）和 Snell（`type: snell`）。
  这四种协议不出现在 JSON 订阅中。

两条路径必须对每种协议给出一致的结果。某个特定协议/传输组合（例如 XHTTP + Reality）的链接格式错误，
通常是 **`internal/sub/service.go`**（及其测试 `service_test.go` / golden 固定样例）或
`util/link/outbound.go` 中的字段查找不匹配。前端在 `frontend/src/schemas/protocols/` 和
`frontend/src/lib/xray/` 下也有协议模式。

### 5.7 事件总线（进程内发布/订阅）

`internal/eventbus/` 是一个极简的、基于带缓冲 channel 的发布/订阅。生产者调用非阻塞的
`Publish(Event)`；所有订阅者都会收到每个事件。事件类型：`outbound.down|up`、`xray.crash`、
`node.down|up`、`cpu.high`、`memory.high`、`login.attempt`，带有结构化载荷（OutboundHealthData、
NodeHealthData、LoginEventData、SystemMetricData）。生产者包括 CPU/内存任务、节点心跳和登录处理；
消费者包括 Telegram 机器人、Discord 机器人（`service/discord/`）和邮件通知器（`service/email/`）。
横切通知请使用它，而不是在生产者中导入通知服务。

### 5.8 隧道健康监视器

`internal/tunnelmonitor/` 是一个可选的看门狗，**只能通过环境变量** 配置（`XUI_TUNNEL_HEALTH_*`，
在 `internal/config/` 中读取），刻意独立于面板设置，这样即使面板无法访问，也能通过 systemd 的
`EnvironmentFile` 启用它。它定期通过隧道探测一个 HTTP URL（默认：Cloudflare trace 端点）；连续
失败 N 次（默认 3 次）后，触发一个接到 Xray 重启上的恢复回调。

---

## 6. 数据模型速查表

GORM 模型位于 `internal/database/model/`（主文件 `model.go` + 同级文件）；全部在
`internal/database/db.go` 中注册给 AutoMigrate。

| 模型                            | 表的角色                              | 重要字段                                                                                                                                                                                                                                                  |
| ------------------------------- | ------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `User`                          | 管理员登录                            | bcrypt 密码、`LoginEpoch`（使会话失效）                                                                                                                                                                                                                   |
| `Inbound`                       | 一个 Xray 入站                        | `Tag`（唯一）、`Port`、`Protocol`（含原生中继 `tuic`/`anytls`/`naive`/`juicity`/`snell`，见 `Protocol.IsNativeRelay()`）、`Settings`/`StreamSettings`/`Sniffing`（JSON）、`Enable`、`TrafficReset`、`NodeID`、**`OriginNodeGuid`**、`ClientStats`（关联） |
| `Client`                        | 内存中的客户端视图                    | UUID/email/flow/限制（从入站 JSON 解析；不持久化）                                                                                                                                                                                                        |
| `ClientRecord`                  | 持久化的客户端（`clients`）           | `Email`（唯一）、`SubID`、`UUID`、`Password`（TUIC 与原生中继协议的客户端密码；AnyTLS/Snell 以它识别客户端，同一入站内不可重复）、`TotalGB`、`ExpiryTime`、`LimitIP`（对原生中继协议不生效）、`Group`、`Reset`                                            |
| `ClientGroup` / `ClientInbound` | 分组 + 客户端↔入站关联表              | 多对多关联、`FlowOverride`                                                                                                                                                                                                                                |
| `ClientExternalLink`            | 挂在客户端上的额外链接                | `Kind`、`Value`、`Remark`、`SortIndex`                                                                                                                                                                                                                    |
| `Host`                          | 订阅 Host 覆盖（按入站）              | `Address`、`Port`、`Sni`、`Path`、`Security`、`Fingerprint`、`SortOrder`、可见性/排除标志                                                                                                                                                                 |
| `Node`                          | 受管理的子面板                        | `Guid`、`Address`、`Status`、`TlsVerifyMode`、`PinnedCertSha256`、`ConfigDirty`、版本/心跳/指标字段                                                                                                                                                       |
| `NodeClientTraffic`             | 按节点的客户端流量基线                | 跨节点合并（防止重复计数）                                                                                                                                                                                                                                |
| `NodePendingReset`              | 节点尚未确认的客户端重置              | `NodeId`、`Email`、`QueuedAt`；由节点同步重放，送达前冻结该客户端在该节点上的判定                                                                                                                                                                         |
| `NodeClientIp`                  | 按节点的客户端 IP 归属                | `NodeGuid`、`Email`、`Ips`                                                                                                                                                                                                                                |
| `ClientGlobalTraffic`           | 跨主控端的用量总计                    | `MasterGuid`、`Email`、`Up`、`Down`                                                                                                                                                                                                                       |
| `xray.ClientTraffic`            | 按客户端的计数器（`client_traffics`） | `Email`、`Up`、`Down`、`Total`、`ExpiryTime`、`LastOnline`                                                                                                                                                                                                |
| `InboundClientIps`              | 每个客户端 email 的 IP 集合           | 驱动 IP 限制的执行                                                                                                                                                                                                                                        |
| `OutboundTraffics`              | 出站计数器                            | 按出站 tag                                                                                                                                                                                                                                                |
| `OutboundSubscription`          | 外部提供商订阅                        | Warp/Nord 类                                                                                                                                                                                                                                              |
| `Setting`                       | 键/值形式的面板设置                   | 所有可配置项                                                                                                                                                                                                                                              |
| `ApiToken`                      | REST API 令牌                         | SHA-256 哈希（明文只显示一次）                                                                                                                                                                                                                            |
| `InboundFallback`               | 共享端口上的回落路由                  | SNI/ALPN/路径 → 目标                                                                                                                                                                                                                                      |
| `HistoryOfSeeders`              | Seeder 记账                           | 防止一次性迁移被重复执行                                                                                                                                                                                                                                  |

---

## 7. 症状 → 文件索引（Symptom → File index，排查问题从这里开始）

| 症状 / 任务                                                                      | 首要文件                                                                           | 然后检查                                                                                                                                                                            |
| -------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 新增/修改 **API 端点**                                                           | `controller/<resource>.go`（路由注册在每个文件顶部）                               | 对应的 `service/*.go`、`frontend/src/pages/api-docs/endpoints.ts`                                                                                                                   |
| **入站** 创建/更新/删除行为                                                      | `service/inbound.go`、`service/inbound_clients.go`                                 | `runtime/*`、`service/xray.go`                                                                                                                                                      |
| **客户端** CRUD / 限制 / 到期                                                    | `service/client_crud.go`、`service/client_inbound_apply.go`                        | 模型 `ClientRecord`、`service/inbound_traffic.go`                                                                                                                                   |
| **批量** 客户端操作慢/出错                                                       | `service/client_bulk.go`                                                           | `service/client_paging.go`                                                                                                                                                          |
| Xray **不应用** 配置变更                                                         | `service/xray.go`（`RestartXray`、`tryHotApply`）                                  | `xray/hot_diff.go`、`xray/process.go`                                                                                                                                               |
| Xray **在不该重启时重启**（断开连接）                                            | `xray/hot_diff.go`（差异未被归类为可热应用）                                       | `service/xray.go`                                                                                                                                                                   |
| **流量** 计数错误 / 重置行为                                                     | `service/inbound_traffic.go`、`job/xray_traffic_job.go`                            | `service/traffic_writer.go`、`job/periodic_traffic_reset_job.go`                                                                                                                    |
| **节点** 操作未传播                                                              | `runtime/remote.go`、`runtime/manager.go`                                          | `service/inbound_node.go`                                                                                                                                                           |
| **多跳 / 跨节点归属**（流量或在线客户端算到了错误的面板）                        | `service/inbound_node.go`（GUID 合并、`synthNodeGuid`、`effectiveNodeGuid`）       | `service/node.go`、模型 `OriginNodeGuid`/`Node.Guid`                                                                                                                                |
| 节点卡在 **离线 / 状态陈旧**                                                     | `job/node_heartbeat_job.go`、`service/node.go`（`Probe`、`UpdateHeartbeat`）       | `runtime/tls_client.go`（TLS 校验）                                                                                                                                                 |
| 节点 **TLS / mTLS** 认证失败                                                     | `runtime/tls_client.go`、`service/node_mtls.go`、`service/setting_mtls.go`         | `service/node.go`（`FetchCertFingerprint`）                                                                                                                                         |
| 离线节点的修改在重连后 **未协调**                                                | `service/inbound_node.go`（`ReconcileNode`、脏标志）                               | `service/node.go`（`MarkNodeDirty`/`NodeSyncState`）                                                                                                                                |
| **分享链接 / 二维码** 格式错误（按协议）                                         | `service/client_link.go`、`util/link/outbound.go`                                  | `frontend/src/lib/xray/`、`frontend/src/schemas/protocols/`                                                                                                                         |
| **订阅** 输出错误（raw/JSON/Clash）                                              | `internal/sub/service.go`                                                          | `sub/json_service.go`、`sub/clash_service.go`、订阅 golden 测试                                                                                                                     |
| 订阅 **Host 覆盖** 未生效                                                        | `service/host.go`、`sub/host_sub.go`                                               | 模型 `Host`、`frontend/src/pages/hosts/`                                                                                                                                            |
| **外部订阅** 导入/聚合                                                           | `sub/external_subscription.go`、`sub/external_config.go`                           | `sub/clash_external.go`                                                                                                                                                             |
| **设置** 保存不了 / 默认值                                                       | `service/setting.go`、`controller/setting.go`                                      | 模型 `Setting`                                                                                                                                                                      |
| **登录 / 2FA / 会话 / CSRF**                                                     | `controller/index.go`、`service/panel/user.go`、`middleware/`                      | `session/`                                                                                                                                                                          |
| **API 令牌**                                                                     | `service/panel/api_token.go`、`controller/setting.go`                              | 模型 `ApiToken`                                                                                                                                                                     |
| 添加入站时 **端口冲突**                                                          | `service/port_conflict.go`                                                         | `controller/inbound.go`                                                                                                                                                             |
| **回落**（共享 443、SNI 路由）                                                   | `service/fallback.go`、`controller/inbound.go`                                     | 模型 `InboundFallback`                                                                                                                                                              |
| **Geo 分类浏览器** 为空 / 打不开                                                 | `xray/geodata/`（`Store`、`reader.go`）、`service/geodata.go`                      | `controller/xray_setting.go`（`/panel/api/xray/geodata/*`），资源目录 = `config.GetBinFolderPath()`                                                                                 |
| 路由规则中的 **`geosite:`/`geoip:` token** 被报告为未知                          | `xray/geodata/token.go`、`service/geodata.go`（`Validate`）                        | `frontend/src/lib/xray/geoTokens.ts`、`frontend/src/components/geodata/`                                                                                                            |
| **Telegram 机器人** 命令                                                         | `service/tgbot/`                                                                   | `job/stats_notify_job.go`                                                                                                                                                           |
| **Discord 机器人** 命令与报告                                                    | `service/discord/`                                                                 | `job/discord_notify_job.go`                                                                                                                                                         |
| **邮件通知**                                                                     | `service/email/`                                                                   | `internal/eventbus/`（消费者）                                                                                                                                                      |
| **CPU / 内存告警** 不触发                                                        | `job/check_cpu_usage.go`、`job/check_memory_usage.go`                              | `internal/eventbus/`、`service/setting.go` 中的通知设置                                                                                                                             |
| **隧道失效** 时 Xray 自动重启                                                    | `internal/tunnelmonitor/`                                                          | `internal/config/` 中的 `XUI_TUNNEL_HEALTH_*`                                                                                                                                       |
| **WARP / Nord / PIA** 出站集成                                                   | `service/integration/warp.go` / `nord.go` / `pia.go`                               | `internal/pia/`、`frontend/src/pages/xray/overrides/`                                                                                                                               |
| **MTProto** 代理问题                                                             | `internal/mtproto/manager.go`、`mtproto/process*.go`                               | `job/mtproto_job.go`                                                                                                                                                                |
| **TUIC / 原生中继** 监听器未启动、客户端流量或在线状态不更新                     | `internal/tuic/manager.go`、`service/inbound_tuic.go`、`job/tuic_job.go`           | `internal/tuic/socks_bridge.go`、`internal/tuic/relay_gate.go`、`job/tuic_journal.go`                                                                                               |
| **AnyTLS / NaiveProxy / Juicity / Snell** 入站问题（握手、认证、中继、保存被拒） | `internal/relaysrv/`、`internal/<protocol>/`（`anytls`/`naive`/`juicity`/`snell`） | `internal/tuic/driver.go`、`service/relay_protocol_settings.go`、`frontend/src/schemas/protocols/inbound/`                                                                          |
| **AnyTLS / NaiveProxy / Juicity / Snell** 分享链接或 Clash 条目错误              | `internal/sub/relay_links.go`、`internal/sub/relay_clash.go`                       | `internal/sub/service.go`（`genRelayLink` 分派）、`sub/clash_service.go`、`internal/sub/relay_links_test.go`                                                                        |
| 与真实客户端（mihomo / 参考 Juicity 客户端）**互通** 失败                        | `tools/relayinterop/`、`tools/juicityinterop/`                                     | `internal/anytls/interop_test.go`、`internal/snell/interop_test.go`、`internal/juicity/blackbox_test.go`（设置 `XUI_RELAY_INTEROP_CLIENT` / `XUI_JUICITY_INTEROP_CLIENT` 才会运行） |
| **数据库迁移** / 新增列                                                          | `internal/database/db.go`（AutoMigrate 列表）、`migrate_data.go`                   | `model/model.go`                                                                                                                                                                    |
| **定时任务调度** 变更                                                            | `web.go` → `startTask()`                                                           | 具体的 `job/*.go`                                                                                                                                                                   |
| **CORS / 安全响应头 / HTTPS**                                                    | `middleware/`、`web.go`（`initRouter`、TLS 设置）                                  | `config/`（环境变量）                                                                                                                                                               |
| **环境变量 / 路径 / 数据库类型**                                                 | `internal/config/config.go`                                                        | `.env.example`                                                                                                                                                                      |
| **前端路由 / 页面**                                                              | `frontend/src/pages/<area>/`、`frontend/src/routes.tsx`                            | `frontend/src/api/queries/`                                                                                                                                                         |
| **前端 ↔ 后端类型不匹配**                                                        | 重新生成：`cd frontend && npm run gen`（`tools/openapigen`）                       | `frontend/src/generated/`                                                                                                                                                           |
| **系统状态 / CPU / 指标**                                                        | `service/server.go`、`service/xray_metrics.go`、`service/metric_history.go`        | `controller/server.go`、gopsutil                                                                                                                                                    |

---

## 8. 分层规则（新代码该放哪里）

1. **控制器保持轻薄。** 只做：绑定/校验输入、调用一个 service、组装 HTTP 响应。`controller/` 中
   不允许数据库查询、不允许 Xray 调用、不允许业务规则。
2. **Service 拥有逻辑和事务。** 所有业务规则、数据库访问以及关于如何应用变更的决策都在 `service/` 中。
   如果你想在控制器里查询 GORM，把它移到 service 里。
3. **永远不要从控制器或任务中直接触碰 Xray 的运行状态。** 通过 `XrayService` / `runtime.Runtime`
   接口操作，确保本地与节点分派的正确性。
4. **任何会改变状态的入站/客户端操作都必须经由 `runtime.Runtime` 分派**，而不是直接调用
   `xray/api.go` —— 否则节点部署会悄无声息地出错。
5. **`internal/util/*` 只能是叶子包**（不得导入 `service`/`controller`/`database`）。保持辅助函数纯粹。
6. **不要手改生成文件：** `frontend/src/generated/*` 和 `internal/web/dist/*`。请重新生成。
7. **模型就是契约。** 修改跨越 API 边界的模型字段意味着：更新 `model.go` → 在 `db.go`/`migrate_data.go`
   中处理迁移 → 重新生成前端类型。
8. **两个服务器，两种职责。** 管理功能放在 `internal/web`；任何 _终端用户_ 拉取的东西放在
   `internal/sub`。不要混淆。
9. **横切通知通过 `internal/eventbus/`** —— 发布事件，而不是在生产者中导入 Telegram/Discord/邮件服务。

### 入站迁移预留（#7237）

`internal/database/inboundmove` 在 SQLite 和 PostgreSQL 中存储协调者作业和参与者回执。作业把一个
UUID 绑定到一个逻辑入站、它的源与目标，以及一个快照摘要。生成的作业 ID 就是纪元（epoch）。参与者
回执跟踪一个面板本地资源，以及该协调者与该入站所见到的最新纪元。预留在重启后仍然存在，释放预留时
会保留回执以支持幂等重试。这些行只包含摘要和标识符。它们与面板状态一起纳入数据库迁移。

协调者在调用参与者之前记录一次分派。过期后，worker 可以为同一步骤检查经过认证的证据。worker 只有
在认领了一个尚未分派的步骤后，才能发送新命令。检查点写入在流量写入器上执行，参与者调用在写事务之外
执行。所有权最终确定使用已记录的目标验证结果，并把中央入站与其检查点一起原子更新。

节点轮询在获取快照之前记录迁移状态，并在合并之前再次检查。这可以防止延迟的轮询在预留变化后采纳
暂存副本。协调者在一个数据库快照中读取入站、客户端关联、共享成员关系、依赖引用、中央计数器以及
节点/email 基线。这份内部捕获包含凭据，绝不能出现在进度响应和日志中。

参与者传输通过经过验证的 HTTPS 协商面板身份，并把请求绑定到已登记的节点令牌或经过验证的客户端
证书。管理员使用“入站”页面的迁移对话框预览变更、预留并启动 worker。兼容的节点可以使用已配置的
node-admin 凭据显式登记。预留和步骤状态绑定 GUID、各代（generation）、纪元、资源和摘要。恢复状态
允许已登记的凭据查看其高水位标记和最新回执，但不授权任何运行时变更。

参与者把其存储的入站配置和当前客户端成员关系与协调者的预览摘要进行比较。在源端静默（quiescence）
和清理之前，它会重复这一比较。协调者在静默源端之前，先暂存并验证处于禁用状态的目标。它保留主控端上
此前记录的用量，并让两个 Xray 进程都保持运行。已建立的 TCP 连接在监听器移除后仍可继续。切换期间的
用量可能被跳过。清理完成后，运维人员可以检查新的分配、调整目标设置并手动启用该入站。由 MTProto、
TUIC、AnyTLS、NaiveProxy、Juicity、Snell 或 AmneziaWG 承载的入站，以及带有受管回落关系的入站，
无法通过预检。

丢失的回复可以从同一个经过认证的参与者的持久化步骤回执中协调回来。当对端没有回执时，显式恢复可以
重试完全相同的已绑定请求，或者验证并完成一个尚未完成的运行时意图。进程或数据库的代发生变化时，
进行中的迁移会暂停。在经过认证的协调者与参与者回执、高水位标记以及当前入站状态一致后，显式的
“恢复”（Recover）或“安全中止”（Safe Abort）可以重新绑定完全相同的操作。缺失已确认的回执或所有权
冲突时，预留会保持原状。在带着已暂存的目标继续之前，请把其可迁移配置和完整的客户端成员关系与预览中
记录的摘要进行比较。空闲的登记可以由管理员使用同一凭据刷新。面板的恢复（restore）端点要求备份保留
已完成的迁移历史，并等待进行中的迁移处理完毕。SQLite 在替换之前检查上传的镜像。PostgreSQL 归档恢复
在恢复事务内验证历史。在这些恢复端点之外替换数据库，需要运维人员与另一面板进行协调。

面板重启前尚未开始的预留，在确认协调者和参与者上的账本均为空后可以取消。再次开始前请创建新的预览。
在部分预留期间，即使某些对端的预留回复缺失，协调者也要求它们给出持久化的终结回复。没有预留的对端
会记录一条终结回执而不删除数据，因此延迟到达的 Reserve 无法让迁移复活。

对于在源端静默之前就失败的禁用状态迁移，管理员可以安全地取消。协调者在发送请求之前持久化中止方向，
先释放禁用的目标（仅在证明其监听器不存在后才删除其绑定的暂存入站），然后在不改变源端的情况下释放源端。
每次释放都有精确的持久化回执；在确认丢失后重试取消，会继续同一次中止。中央栅栏会一直保留，直到两个
确认都已提交。一旦静默状态不确定，取消就会被拒绝；显式恢复可以重新验证已绑定的禁用目标、重新校验
本地主控端源端、提交缺失的禁用操作，并只移除其监听器。

---

## 9. 构建 / 测试 / Lint（验证你的改动）

权威的检查门是 **Makefile**（与 CI 一致）：`make verify`。另有：`make gen`（重新生成 Zod/OpenAPI）、
`make lint`（Go + 前端）、`make test`（Go `-shuffle=on` + 前端）、`make race`、`make build`。
运行 `make help` 查看全部目标。原始命令：

**后端（Go）：**

```bash
go build ./...                      # 编译全部
go test ./...                       # 运行全部 Go 测试（许多 *_test.go 与源码放在一起）
go test ./internal/web/service/...  # 聚焦：service 层测试
go test ./internal/xray/...         # hot-diff / process / api 测试
go test ./internal/sub/...          # 订阅 + golden 链接测试
go vet ./...                        # 静态检查
golangci-lint run                   # 完整 lint（gofumpt + goimports 格式化）
go run main.go                      # 本地运行面板（若已构建则提供嵌入的 dist）
```

原生中继入站与真实客户端的互通测试默认跳过：需先在 `tools/relayinterop`（mihomo）或
`tools/juicityinterop`（参考 Juicity 客户端）中构建探针，再通过 `XUI_RELAY_INTEROP_CLIENT` /
`XUI_JUICITY_INTEROP_CLIENT` 指向它；两者各自是独立的 Go 模块，用法见各自目录下的 `README.md`。
因此 `go test ./...` 通过并不代表这些测试运行过。

**前端（`cd frontend`，Node 26 —— 见 `.nvmrc`）：**

```bash
npm install
npm run dev          # Vite 开发服务器 :5173；把 API 代理到 :2053 上的 Go 后端（需同时运行 `go run main.go`）
npm run typecheck    # tsc --noEmit
npm run lint         # oxlint src
npm run test         # vitest（含 golden 配置生成快照）
npm run gen          # 从 Go 重新生成 src/generated/*（gen:zod + gen:api）
npm run build        # gen:api + vite build → 输出到 internal/web/dist（之后需重新构建 Go 二进制以嵌入）
```

**完整的本地循环：** `cd frontend && npm run build`（刷新嵌入的 `dist/`）→ 回到仓库根目录 →
`go build ./...` / `go run main.go`。

**Docker：** `docker compose up -d`（使用 `Dockerfile` + `DockerEntrypoint.sh`）。

**CI**（`.github/workflows/`）：`ci.yml`（构建/测试/lint）、`codeql.yml`（安全扫描）、
`mutation.yml`（变异测试）、`docker.yml` + `release.yml`（多架构镜像 + 发布构建）、`cleanup_caches.yml`、
`claude-pr-review.yml`（仅做 PR 审查 —— 不修改任何代码）、`claude-issue-analyst.yml`（issue 分诊）。
维护者可以在 PR 上发表以 `@claude review` 开头的评论，或在 issue 上发表以 `@claude analyze` 开头的
评论来重新运行它们。

---

## 10. 注意事项与约定

- **模块路径是 `.../v3`。** 内部导入使用 `github.com/mhsanaei/3x-ui/v3/internal/...`。
- **SQLite 与 Postgres。** 默认是位于 `{XUI_DB_FOLDER}/x-ui.db` 的 SQLite。Postgres 通过
  `XUI_DB_TYPE=postgres` + `XUI_DB_DSN` 启用。部分 SQL 路径区分方言（`database/dialect.go`）；
  修改原始查询时两者都要测试（有 `*_scale_postgres_test.go` 测试套件）。
- **`Inbound.Settings` / `StreamSettings` / `Sniffing` 是原始 JSON 字符串**，不是结构化列。解析和
  校验发生在 service 和 `xray` 包中，而不是 GORM 中。
- **默认热更新，完整重启只是兜底。** 看起来只是改配置却触发了重启，通常意味着 `xray/hot_diff.go`
  中的差异算法没有把它识别为可热应用。
- **节点 TLS：** 远程调用遵循 `TlsVerifyMode`（`verify`/`skip`/`pin`/`mtls`）。“skip 正常，
  verify/pin/mtls 失败” → 检查 `service/node.go`（`FetchCertFingerprint`）、`service/node_mtls.go`
  和 `runtime/tls_client.go` 中的证书/指纹处理。
- **重启由信号驱动。** `main.go` 捕获 SIGHUP 来重启面板和订阅服务器；进程内的重启钩子
  （`global.SetRestartHook`）也汇入同一路径。
- **i18n：** 后端词条位于 `internal/web/translation/`（14 种语言，与前端共享）；前端接线位于
  `frontend/src/i18n/`。波斯语（`fa_IR`）是一等公民语言（通过 `persian-calendar-suite` 支持贾拉利历）。
- **测试与代码放在一起**（`foo.go` ↔ `foo_test.go`），另有 `frontend/src/test/golden/fixtures/` 中
  用于配置生成的 golden 快照 —— 输出变化时要有意识地更新固定样例，而不是盲目更新。
- **原生中继四协议的客户端密码：** AnyTLS 和 Snell 仅凭密码识别客户端，同一入站内两个客户端共用
  密码会被拒绝（各自 `driver.go` 中的 `ValidateClients`）。

## AmneziaWG 出站伪协议

模板会原样存储 `protocol: "amneziawg"` 行；Xray-core 并没有这种代理。在配置生成时（`GetXrayConfig`
以及出站延迟探测的批量配置），每一行都会由 `amneziawgnet.BuildSocksBridge` 替换为一个回环 socks
出站，指向面板的出口服务器（端口 `EgressBasePort`），并以该行的 tag 作为用户名进行认证。同级的键
（`mux`、`sendThrough`、`targetStrategy`、`streamSettings.sockopt`）在替换后保留。内置的 amneziawg-go
客户端设备位于面板进程中；无法桥接的条目（设置无法读取、tag 为空或不是字符串）会让配置生成失败而不是
被跳过，因为跳过的条目会留下 `protocol: "amneziawg"` —— 这会导致 Xray 拒绝整个配置。

流量路径：Xray socks 客户端 -> 出口 SOCKS5 服务器（tag = 用户名）-> 按 tag 区分的设备网络栈 ->
amneziawg-go 隧道。域名目标通过同一网络栈上的 DNS 交换来解析（`resolveTunnelVia`，默认服务器
`DefaultTunnelDNSServer`），因此域名绝不会泄露给面板主机的解析器，而且解析结果在隧道所在位置有效；
结果缓存 60 秒。UDP 流以解析后的 地址:端口 作为会话键。对端 endpoint 可以是主机名：
`resolvingBind.ParseEndpoint` 在配置时解析一次（与内核 `wg setconf` 语义相同）；如果某个主机名
之后的 DNS 失效，需要重新保存模板或重启任务才能重新解析。

在面板无法控制对端的地方（出站表单/模式），`randomTrailers` 默认为 false：不支持 3.1 trailer 的
接收端会静默丢弃来自启用了该选项的发送端的超大数据包。
