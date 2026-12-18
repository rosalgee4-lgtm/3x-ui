# 3x-ui 威胁模型

## 本项目做什么，以及为什么重要

3x-ui 是 Xray-core 的自托管 Web 控制面板。一个 Go 二进制文件把
入站、客户端和设置存储在 SQLite（默认）或 PostgreSQL 中，根据该状态渲染
Xray JSON 配置，以子进程方式监管 Xray-core 和 `mtg-multi`
MTProto sidecar，在进程内运行 AmneziaWG 和 TUIC 服务器以及 AnyTLS、NaiveProxy、
Juicity、Snell 这几种原生中继服务器，并提供一个嵌入的 React SPA。第二个 HTTP 服务器
向最终用户下发订阅配置。

它运行在面向互联网的 VPS 主机上，通常以 root 身份运行，常见于网络审查
地区。一旦被攻破，依赖它的人的代理凭据、IP 地址和流量
元数据都会暴露，攻击者还会获得主机的 root 权限。运营者
常常出售访问权限，所以他们会把订阅链接、代理凭据和
机器人访问权交给自己并不信任的人。

代码地图见被扫描版本中的 `docs/architecture.md`。下面的
路径只是起点；不要假定它们固定不变。

## 默认配置

除非某个发现另有说明，否则按以下假设。需要
非默认设置的发现也是有效的，但必须点名该设置。

- 面板：端口 2053，base path `/`，在管理员设置证书之前是明文 HTTP。
  第一个用户获得随机的用户名和密码，只在首次启动时打印
  一次。2FA、LDAP 登录、节点 mTLS 和 MCP 端点都是关闭的。
- 订阅服务器：开启，端口 2096，raw、JSON 和 Clash 路径各是一个
  随机的 16 字符段。JSON 和 Clash 输出，以及它们在 raw 路由上基于 User-Agent 的
  自动识别，都是关闭的。
- Telegram、Discord、邮件和微信通知都是关闭的。
- 转发头（`X-Forwarded-For`、`X-Real-IP`）只在来自
  `trustedProxyCIDRs` 时才被信任，默认是回环地址。
- 默认 Xray 模板在 `127.0.0.1:62789` 上监听其 gRPC API，并
  把 `geoip:private` 目的地址送进黑洞。
- 未认证的 `/panel/api/*` 请求返回 404 而不是 401，除非它
  带有 `Bearer` 头或 `X-Requested-With: XMLHttpRequest`。

## 信任边界

**受信任：面板管理员**——已登录的会话，或作用域为
`admin` 的 API token。管理员可以编辑完整的 Xray 配置、更新面板、
导入数据库、选择文件路径并启用每一项集成，所以
从管理员到 root 是设计使然，不在范围内。

以下所有人都不受信任，按重要性递减排列。

### 1. 面板端口上的未认证网络攻击者

无需凭据即可访问：`GET {base}/`（登录页）、`/csrf-token`、
`/sponsors`、`/sponsors/logo/:name`、`POST /login`、`/logout`、
`/getTwoFactorEnable`、PWA 文件（`/manifest.webmanifest`、
`/service-worker.js`、`/pwa-register.js`、`/icons/:name`）、`/assets/*`，以及
`/ws`、`/panel/*` 和 `/panel/api/*` 的拒绝路径。

- 认证：`controller/index.go`（`login`）、`service/panel/user.go`
  （bcrypt、TOTP、可选的 LDAP bind，其中提交的用户名会进入 LDAP
  过滤器）、`session/`（签名 cookie、`LoginEpoch` 失效、CSRF
  token）、`controller/login_limiter.go`。
- API 闸门：`controller/api.go` 中先 `checkAPIAuth` 再 `enforceTokenScope`，
  然后是 `middleware.ConfigEnvelopeMiddleware`（zstd 请求体
  + SHA-256 头，在处理器之前解码）和 `CSRFMiddleware`。
- 在任何认证之前就解析字节的监听代码：
  `internal/web/network/`（自动 HTTPS 嗅探、连接数限制）、
  `middleware/`（请求体大小限制、域名校验器）。
- 客户端地址伪造：`getRemoteIp`（`controller/util.go`）为
  登录限速器、日志和登录通知提供数据。
- 提交的用户名会被复制进日志文件，以及 Telegram、
  Discord、邮件和微信的登录通知。
- `/ws` 只接受会话 cookie，并自行检查 `Origin`
  （`controller/websocket.go`）。

### 2. 订阅用户，以及任何能访问订阅端口的人

订阅者只知道自己的 `subId`，它是
`{subPath}/{subId}`、`{subPath}/{subId}/hwid-status`、JSON、Clash、Mihomo
和旧版 Clash 变体，以及 HTML 订阅页（`internal/sub/`）的持有者凭证（bearer secret）。

- 每个订阅者只能看到自己的客户端。检查 subId 猜测或
  枚举、能确认某个 subId 的时间差或状态差，以及通过共享入站、
  主机、外部链接或缓存造成的跨客户端泄露。
- 请求头由攻击者控制，且部分会被持久化：`X-HWID`、
  `User-Agent`、`X-Device-OS`、`X-Ver-OS` 和 `X-Device-Model` 会写入
  `client_hwids` 并显示给管理员。`User-Agent` 还会通过管理员设置的
  正则表达式选择输出格式。
- 订阅页把 JSON 注入一个内联 `<script>`
  （`sub/controller.go` 中的 `serveSubPage`）；客户端备注、邮箱和
  公告文本最终都会出现在那里。
- 响应头由存储的值构建（`Profile-Title`、
  `Announce`、`Support-Url`、`Routing`、`Content-Disposition`）：检查
  通过非管理员或外部提供方可控的任何部分进行的头注入。
- `sub/forwarded_trust.go` 决定转发的主机和协议头何时可以
  影响返回的链接。
- HWID 设备数限制（`hwid_rejection.go`）和需手动开启的限速器
  （`rate_limiter.go`）：绕过，以及大量身份下的内存增长。

### 3. 受限 API token

作用域有 `monitor`、`node-sync`、`node-admin` 和 `admin`
（`model.ApiScope*`）。前三个受 `controller/api.go` 中显式的路由允许列表约束
（`monitorScopeAllow`、`nodeSyncScopeAllow`、
`nodeAdminScopeAllow`），按 Gin 路由模式和方法匹配。

- 这类 token 能访问其允许列表之外的任何路由都是
  漏洞，包括通过 `POST /panel/api/mcp`（默认关闭）访问——
  它的工具会带着调用者自己的请求头重新进入路由器
  （`internal/web/mcp/`）。`call_api` 工具不得访问同样的
  凭据无法直接调用的路由。
- 经过验证的 mTLS 客户端证书以 `node-sync` 身份认证；只有
  有效的 `node-admin` bearer 才能提升它。证书绝不能得到 `admin`。
- `monitor` 不得暴露任何机密：不暴露凭据、订阅 id、密钥、
  token 或客户端地址。
- `node-sync` 可以推送入站和客户端，但 `validatePushedInbound`
  （`service/inbound_push_guard.go`）必须拒绝每一个会触及
  接收主机的文件、套接字或服务的字段。绕过这道防护的方法，例如
  读取文件或绑定主机内部地址，都是漏洞。

### 4. 主面板与节点面板

主面板通过 HTTPS 驱动子节点（`internal/web/runtime/`；TLS 模式
`verify`、`skip`、`pin`、`mtls`），每个节点使用一个 bearer token 或客户端证书。

- 恶意或被攻破的节点不得获得对其主面板或
  其他节点的控制。它返回的一切在主面板上都是不可信的：入站
  列表、流量快照、在线客户端、客户端 IP、证书路径、
  `descendants`、错误信息。解码和上限在
  `runtime/remote_decode.go` 和 `runtime/node_snapshot_decode.go` 中；合并
  在 `service/inbound_node.go` 中。
- 节点不得让主面板把它的 bearer token 或客户端
  证书发送到另一台主机（`NoCrossHostRedirect`），也不得冒用另一个
  节点的 GUID 去改写不由它承载的客户端的流量、在线状态或客户端。
- 对节点自己承载的客户端误报流量或在线状态
  是设计中固有的，不算发现。
- 反方向上，主面板在节点上只持有 `node-sync` 或 `node-admin`
  权限；见第 3 节。
- 设置了 `XUI_NODE_TOKEN_KEY` 或
  `XUI_NODE_TOKEN_KEY_FILE` 时，节点 bearer token 在静态存储时是加密的。

### 5. 代理客户端与原始代理流量

- 到达 AmneziaWG（`internal/amneziawgnet/`）、TUIC
  （`internal/tuic/`）、AnyTLS（`internal/anytls/`）、NaiveProxy（`internal/naive/`）、
  Juicity（`internal/juicity/`）、Snell（`internal/snell/`）或 MTProto 端口的
  未认证数据包，不得让面板进程崩溃，也不得在认证之前
  消耗无上限的内存、goroutine 或套接字。后四者共用
  `internal/relaysrv/` 中的会话、吊销和中继代码。
- 通过认证的代理客户端不得逃出自己的身份：不得访问
  另一个对端的流量、计数器或回环 SOCKS5 凭据
  （`socks_bridge.go`、`relay_gate.go`、`identity.go`）。AnyTLS 和 Snell 只以密码
  识别客户端，所以同一入站内两个客户端共用密码时的串号也属于此类。
- 在默认 Xray 模板下，代理客户端不得访问
  仅限回环的控制面：Xray gRPC API、`mtg-multi`
  管理 API（`127.0.0.1`，每个进程一个 bearer token，
  `internal/mtproto/manager.go`）、AmneziaWG 出口 SOCKS5 服务器，或
  绑定在回环地址上的面板。
- 被禁用、已过期、超出配额或已删除的客户端，必须在 Xray、
  各个 sidecar、原生中继服务器和每个节点上都失去访问权限。

### 6. 聊天机器人用户

- Telegram（`service/tgbot/`）：每条更新都被归类为陌生人、客户端或
  管理员（`tgbot_level.go`）。命令按级别设有允许列表，来自
  陌生人的回调会被丢弃。客户端只能看到绑定到自己
  Telegram id 的客户端；绑定 token 是客户端的 subId
  （`tgbot_invite.go`），并有每用户的尝试次数限制。检查伪造或
  重放的回调数据、群组和频道发送者，以及任何从
  非管理员到管理员操作或到另一个客户端数据的路径。
- Discord（`service/discord/`）：只有在配置的频道中、来自
  `discordAdminIds` 中 id 的命令才会被执行；列表为空时谁都不被接受。
- 不是由面板写入的值（客户端邮箱、备注、登录用户名、
  节点消息）不得在机器人消息中突破 Markdown 或 HTML。

### 7. 面板获取的或管理员粘贴的第三方内容

来源由管理员选择，但其运营者控制着字节内容和每一次
重定向：

- 合并进客户端订阅的外部订阅提供方
  （`sub/external_subscription.go`）、出站订阅
  （`service/outbound_subscription.go`）、远程路由规则
  （`sub/remote_routing.go`）；
- 导入时解析的分享链接和订阅内容
  （`util/link/`、`FuzzParseLink`）；
- geosite/geoip `.dat` 文件（`internal/xray/geodata/`）；
- 为公开登录页获取的赞助商列表和 logo
  （`service/panel/sponsor.go`），从面板自己的源提供；
- PIA、WARP 和 NordVPN 的 API 响应（`internal/pia/`、
  `service/integration/`）。

检查经由重定向和 DNS 进入回环或私有地址的 SSRF
（`service/url_safety.go`、`internal/util/netsafe/`）、无上限的请求体和
头、解析器崩溃，以及以数据之外的形式到达订阅者应用
或管理员浏览器的提供方内容。

### 各处都在范围内的漏洞类别

- SPA、登录页或订阅页中，由非管理员可控的任何值造成的
  存储型或反射型 XSS。面板发送基于 nonce 的
  CSP（`middleware/security.go`）；说明载荷在其下是否会执行。
- 通过 GORM 原生查询或特定方言 SQL 的 SQL 注入
  （`internal/database/dialect.go`）。
- 证书、geo 文件、模板、备份或日志处理中的路径穿越。
- 日志、订阅输出、受限 token 响应、机器人
  消息或节点同步载荷中的机密：密码哈希、会话密钥、API
  和节点 token、2FA 种子、私钥、机器人 token。
- 导致授权或配额决策被重复应用或被跳过的竞争条件。

## 如何实际测试

- checkout 位于 `/src`。面板二进制文件是 `/usr/local/bin/x-ui`（以
  `-N -l` 构建），Xray-core 是 `/usr/local/bin/xray`（面板运行的
  发布版构建），sidecar 和 geo 文件在 `/src/build/bin` 中。
  `/usr/local/bin/xray-e2e` 是按 `go.mod` 锁定版本构建的 core，
  `XRAY_E2E_BINARY` 指向它。已安装 `sqlite3`、`curl` 和 `jq`。
  没有网络；`GOPROXY=off`，npm 处于离线状态。
- Go 测试：`cd /src && go test -count=1 ./...`。真实数据库辅助函数位于
  `internal/database/dbtest`（`dbtest.InitDB(t, path)`）；`internal/sub` 的
  `initSubDB(t)` 是订阅测试的范本；HTTP 使用 `httptest`。
  `XRAY_E2E_BINARY` 已设置，所以 Xray gRPC 端到端测试会运行。
- 路由和作用域契约：`internal/web/routes_contract_test.go`、
  `internal/web/node_contract_test.go` 和
  `internal/web/controller/api_auth_test.go` 展示了如何用 token 驱动真实的
  路由器。
- 主面板 + 节点端到端：
  `go build -o /tmp/x-ui . && XUI_NODE_E2E_BINARY=/tmp/x-ui go test -count=1 -v ./internal/nodee2e/`。
- 原生中继服务器（`internal/anytls/`、`internal/naive/`、`internal/juicity/`、
  `internal/snell/`）的包内测试把流量中继到 `internal/relaysrv/relaytest` 提供的
  SOCKS5 替身，可以直接用 `go test` 驱动。真实客户端互通测试需要
  `XUI_RELAY_INTEROP_CLIENT` / `XUI_JUICITY_INTEROP_CLIENT` 指向
  `tools/relayinterop` / `tools/juicityinterop` 构建出的探针；这两个探针是独立的
  Go 模块，离线环境中可能无法构建，未设置时这些测试会跳过。
- 模糊测试目标（`go test -run '^$' -fuzz=<name> -fuzztime=60s <pkg>`）：
  `./internal/util/link/` 中的 `FuzzParseLink`、
  `./internal/web/runtime/` 中的 `FuzzDecodeCertPin`、`./internal/pia/` 中的 `FuzzParseServerList`、
  `./internal/util/json_util/` 中的 `FuzzCountCappedList`。
- 前端：`cd /src/frontend && npx vitest run --project unit --project components`。
  Storybook 浏览器项目需要 Chromium，未予配置。
- 运行中的面板：
  `XUI_DB_FOLDER=/tmp/xui XUI_LOG_FOLDER=/tmp/xui XUI_BIN_FOLDER=/src/build/bin x-ui`。
  它在首次启动时打印生成的用户名和密码。在
  同样的环境下，`x-ui setting -show true` 打印端口和 base path，
  `x-ui setting -username U -password P` 设置凭据，
  `x-ui setting -getApiToken -tokenName t -tokenScope monitor`（或
  `node-sync`、`admin`）签发一个 token。订阅路径在
  `/tmp/xui/x-ui.db` 的 `settings` 表中。
- 使用不安全方法的会话请求需要在 `X-CSRF-Token` 中带上
  `GET {base}/csrf-token` 返回的 token；bearer 请求不需要。
- 镜像构建时的基线日志：`/src/.oss-scanner-go-test.log` 和
  `/src/.oss-scanner-vitest.log`。镜像构建成功并不代表测试
  通过了；在把失败归咎于某个改动之前，先读这些日志。
- 未安装 PostgreSQL。以 `XUI_TEST_PG_DSN` 为开关的测试会跳过，所以
  绿色的运行结果对 Postgres 方言什么也说明不了。只在 Postgres 上出现的
  发现，根据代码阅读报告，并说明它没有被执行。
- Telegram、Discord、LDAP 和 SMTP 服务器都不可达。通过
  它们的 Go 测试和处理函数驱动这些路径，而不是真实的机器人。

## 严重级别

- **Critical：** 未认证的远程代码执行；绕过认证
  获得管理员权限；受限 token、订阅用户、代理客户端、机器人用户或
  节点获得管理员控制或代码执行；无需认证即可读取数据库、
  管理员凭据或会话密钥。
- **High：** 在不知道其 subId 的情况下泄露另一个客户端的订阅配置或代理
  凭据；`monitor`、`node-sync` 或 `node-admin` token 的作用域逃逸，
  或绕过推送防护；非管理员可以植入、并在管理员会话中执行的
  XSS；恶意节点攻破其主面板或另一个节点；非管理员可触达的
  SQL 注入或进入回环的 SSRF；AmneziaWG、TUIC 或 AnyTLS、NaiveProxy、Juicity、
  Snell 中的对端隔离绕过；代理客户端访问到回环控制面。
- **Medium：** 无需认证、只需少量请求即可远程触发的面板进程
  崩溃或资源耗尽（它会使其监管的
  每个代理都宕掉）；针对改变状态的管理员操作的 CSRF；
  登录限速或 2FA 绕过；能使限速器失效的客户端地址伪造；
  被吊销、已过期或超出配额的客户端仍保有访问权限；管理员视图或机器人消息中
  不执行脚本的注入标记；写入日志的机密。
- **Low / 信息性：** subId 或 base path 的确认预言机；
  有效客户端造成的流量少计以及 IP 限制或 HWID 限制规避；
  需要管理员权限、本地 shell 访问权限，或攻击者
  已经能够修改数据库或二进制文件的问题。

## 报告与补丁

点名被扫描的提交、攻击者在上面列表中的起始位置、
所需配置（默认，或确切的设置）、入口
路由，以及到达影响的完整路径。给出确定性的复现方式，最好是
在拥有该 bug 的包中写一个 Go 测试，使用真实数据库辅助函数和
真实路由器，而不是 mock。坦白说明哪些被执行过、哪些
只是读过。

补丁应修复根本原因，遵循仓库中的 `CLAUDE.md`
（注释最多两行、标准库 `testing`、改变状态的入站/客户端
操作经由 `runtime.Runtime` 分发、任何模型变更都配有迁移），
并包含一个没有该修复就会失败的回归测试。共享同一根本原因的发现
合并为一份报告；不同的根本原因分开报告，即使它们共享同一条路由。

## 不在范围内

- 任何需要管理员会话或 `admin` token 的问题，包括
  管理员提供的 Xray 配置、自定义订阅模板、自定义 geo
  文件、面板更新和数据库导入。管理员的 self-XSS 不在范围内；管理员
  因查看他人植入的值而触发的 XSS 在范围内。
- Xray-core、mtg-multi、amneziawg-go、gVisor 或其他
  依赖内部的漏洞，除非 3x-ui 以上游所不具备的方式使其
  可被触达；报告 3x-ui 中的那条路径。
- `skip` 节点 TLS 模式接受任何证书、面板停留在明文
  HTTP，以及 LDAP `InsecureSkipVerify`：这些都是明确的、有文档说明的选择退出。
- base path 或订阅路径的保密性。它们只是隐蔽手段，
  不是认证；subId 和登录才是边界。
- 流量型拒绝服务，以及需要持续流量、超出
  `internal/web/network/` 中监听限制的资源耗尽。
- 只在 `XUI_DEBUG=true` 下出现的行为。
- `docs/` 站点、`tools/`、安装和管理脚本、Docker 文件
  以及 CI workflow。
- 缺少加固头或 cookie 标志、但没有演示出可利用性的问题。
