# CLAUDE.md

面向在本仓库中工作的 AI 代理的操作指南。供人阅读的长篇文档：
`CONTRIBUTING.md`（环境搭建、测试理念）和 `frontend/README.md`。
做较大改动之前先读这两份。本文件是简短的、必须遵守的版本。
需要深入的导航地图（请求生命周期、定时任务表、症状 → 文件索引、分层规则）时，
按需阅读 `docs/architecture.md`——它能一步给出答案时，不要去猜文件位置。

## 技术栈
- 后端：Go 1.27（`module github.com/mhsanaei/3x-ui/v3`）、Gin、GORM。
  以受管子进程的方式运行 Xray-core（`internal/xray/process.go`），并导入
  `github.com/xtls/xray-core` 以使用其配置类型以及 gRPC stats/handler/router
  API。MTProto 入站运行第二个受管子进程——`mtg-multi` 二进制文件
  （一个支持多密钥的 mtg 分支——**不是** Go 依赖；它的预编译发布二进制文件
  在镜像/发布构建时由 `DockerInit.sh` + `release.yml` 下载，
  面板侧代码在 `internal/mtproto/`）——它在 Xray 之外运行，每个入站一个进程，
  通过该分支的 `[secrets]` 段为每个客户端提供各自的 FakeTLS 密钥
  （另外通过 `[secret-ad-tags]` 提供按客户端的广告标签，通过
  `[secret-limits]` 提供按客户端的流量配额 / 到期时间，由客户端的
  `totalGB`/`expiryTime` 映射而来）。客户端、广告标签和配额/到期时间的修改
  通过该分支的管理 API（`PUT /secrets`，以 bearer token 保护）热更新，
  因此已有连接不会断开；遇到旧版二进制文件时，管理器回退为重启进程。
  面板侧重置某个客户端的流量时，也会调用 `POST /secrets/{name}/reset-quota`，
  这样续期后的客户端不会被 sidecar 的配额计数器再次拦截。
- 存储：默认 SQLite（Linux 上为 `/etc/x-ui/x-ui.db`；Windows 上在可执行文件
  所在目录），可选 PostgreSQL（`XUI_DB_TYPE` / `XUI_DB_DSN`）。CGo 版 SQLite
  驱动（`mattn/go-sqlite3`）需要 C 编译器——`CGO_ENABLED=0` 构建会失败。
- 前端：React 19 + Ant Design 6 + Vite 8 + TypeScript，位于 `frontend/`，
  构建到 `internal/web/dist/`（已被 gitignore），并通过 `embed.FS` 嵌入。

## 仓库地图
- `main.go` — 入口 + `x-ui` CLI（run、migrate、migrate-db、encrypt-tokens、setting、cert）。
- `internal/config/` — 环境变量解析（XUI_DEBUG、XUI_LOG_LEVEL、XUI_LOG_FOLDER、
  XUI_BIN_FOLDER、XUI_SKIP_HSTS、XUI_PORT、XUI_DB_*）。
- `internal/database/` + `internal/database/model/` — GORM 模式（约 24 个模型；
  Inbound、Client、Setting、User 是核心）、入站 Protocol 枚举、
  AutoMigrate + `db.go` 中手写的迁移。
- `internal/xray/` — Xray 子进程生命周期、配置生成、gRPC API。
- `internal/xray/geodata/` — 流式读取 geosite/geoip `.dat` 文件（缓存的
  分类索引 + 分页条目），以及 `geosite:`/`geoip:`/`ext:` 标记解析。
- `internal/mtproto/` — 通过内置的 `mtg-multi` 二进制文件提供 MTProto 入站。
- `internal/tuic/` — TUIC v5 入站：`tuic-server` sidecar 监管程序、原生 Go UDP 中继流量计量。
  它的管理器、中继闸门（relay gate）和回环 SOCKS 桥同时承载其他原生中继
  协议（`model.Protocol.IsNativeRelay()`），每个协议都通过 `tuic.RegisterDriver` 注册。
- `internal/relaysrv/` — 这些驱动的公共基础：用户表、会话吊销、
  流量计数器、中继拨号 + 管道转发、从 `streamSettings` 构建 TLS/REALITY；`relaytest/` 是
  它们的测试用来中继进去的 SOCKS5 替身。
- `internal/anytls/`、`internal/naive/`、`internal/juicity/`、`internal/snell/` — AnyTLS
  （TLS 或 REALITY）、NaiveProxy（HTTP/2 CONNECT）、Juicity（QUIC）和 Snell v4/v5 入站。
  仅限本地面板：它们都不能部署到节点。
  - 四者都由面板自己监听（Xray-core 一个都不实现），每个通过认证的客户端经回环
    SOCKS 入站转发进 Xray，因此路由、出站和按客户端流量统计与其他入站一致。
    只有入站，没有出站；不出现在 JSON 订阅中。AnyTLS 和 Snell 以密码识别客户端，
    同一入站的两个客户端不能共用密码（驱动的 `ValidateClients` 会拒绝）。
    按客户端 IP 限制（`limitIp`）对这些协议不生效（与 TUIC 相同）。
  - 各协议包在 `init()` 中调用 `tuic.RegisterDriver` 注册驱动，由
    `internal/web/service/relay_protocol_settings.go` 导入（没有设置需要校验的
    `internal/naive` 用空导入 `_`）；该文件的 `relayTransportSecurity` 声明每个协议
    可用的传输安全（AnyTLS：tls/reality；NaiveProxy、Juicity：tls；Snell：none）。
  - 真实客户端互通探针：`tools/relayinterop`（mihomo，测 Snell 与 AnyTLS）和
    `tools/juicityinterop`（Juicity 参考客户端，AGPL-3.0，所以必须留在面板二进制
    文件之外）——各自是独立的 Go 模块，用法见各自的 `README.md`。
- `internal/amneziawg/` — AmneziaWG 协议形态：从入站推导实例/对端、
  3.1 混淆参数生成 + 校验、端口转发规格解析。
- `internal/amneziawgnet/` — 内嵌的 AmneziaWG 运行时：amneziawg-go 设备
  运行在 gVisor 用户态网络栈之上，按入站协调的管理器，TCP/UDP
  中继到按对端认证的回环 SOCKS5 Xray 入站，端口转发
  监听器，按对端的 IPv6 出口别名。
- `internal/pia/` — PIA WireGuard 协议客户端（认证、签名的服务器列表、`/addKey`）。
- `internal/sub/` — 订阅服务器（raw / JSON / Clash）。
- `internal/eventbus/` — 进程内发布/订阅（出站/节点健康、xray.crash、
  cpu.high、memory.high、login.attempt）。
- `internal/logger/`、`internal/util/`（link、crypto、sys、ldap 等）、
  `internal/tunnelmonitor/` — 共享基础设施。
- `internal/web/` — Gin 服务器（嵌入 `dist/` + `translation/`）。
  - `controller/` — 面板 + REST API 处理器；OpenAPI 位于 /panel/api/openapi.json。
  - `service/` — 业务逻辑（InboundService、SettingService、XrayService、
    节点同步）；子包 tgbot/、discord/、email/、outbound/、panel/、integration/。
  - `job/` — 19 个定时任务（流量、fail2ban IP 限制、节点心跳/同步、LDAP、
    CPU/内存看门狗等）；完整列表见 `docs/architecture.md` §5.4。
  - `middleware/`、`entity/`、`global/`、`session/`（CSRF）、`network/`、
    `runtime/`（基于 mTLS 的主面板/子节点）、`websocket/`。
  - `mcp/` — MCP 服务器，位于 `POST /panel/api/mcp`（官方 go-sdk，无状态）。
    工具从不直接调用 service：每个工具都通过 `dispatcher.call` 带着调用者的
    凭据重新进入路由器，因此认证、作用域和 `runtime.Runtime` 都照常生效。
    每个工具集一个文件（`tools_<set>.go`，`?toolsets=` 过滤）；每个工具
    都需要一个 `toolCase`，否则 `TestToolsHitDocumentedRoutes` 失败。冷门路由
    通过 `call_api` 访问，而不是各自单独做一个工具。
  - `locale/` + `translation/` — i18n，14 个内嵌的语言 JSON 文件。
- `frontend/` — React + TS 源码（见 `frontend/CLAUDE.md`）。
- `tools/openapigen/` — Go 生成器，从 Go 结构体生成前端类型 + Zod/JSON 模式，
  输出到 `frontend/src/generated/`。OpenAPI 文档本身
  （`frontend/public/openapi.json`）由 `frontend/scripts/build-openapi.mjs`
  根据这些产物 + `endpoints.ts` 组装而成。
- `tools/relayinterop/`、`tools/juicityinterop/` — 上述原生中继入站的真实客户端
  互通探针（各自独立的 Go 模块，不在面板的 `go.mod` 中）。
- `docs/` — 独立的 Next.js/Fumadocs 站点（pnpm，自有 CI `docs-ci.yml`，
  不在 `make verify` 之内）。它在 `docs/lib/xray/` 中有一套**自己独立**的
  链接/订阅生成实现——分享链接或安装命令的输出有变化时，必须检查它。

## 硬性规则（不容商量）
- 正确的修复优先于小的修复。找到根本原因并用正确的方式修复，无论需要
  多少代码。改动的规模取决于正确修复需要什么，绝不取决于行数：当正确的
  修复涉及很多文件，或需要一次迁移、一个共享辅助函数或一个新抽象时，就去写。
  掩盖症状而让原因继续存在的防护代码是错误的修复，无论它多小。仍有两条限制：
  - 加入的每一样东西都必须是正确修复所需要的。不要投机性的
    开关、不用的扩展点，也不要"顺手"重写。无关的
    重构和清理放到单独的提交里。
  - 只有当正确的修复需要代码本身回答不了的决定时，才停下来询问：
    有意为之的、用户可见的行为变化，或者两种各有真实取舍的合理设计。
    询问时附上你的建议。规模本身绝不是停下、
    推迟或交付更小补丁的理由。
- 已提交的 Go/TS 代码中的注释：每个注释块**最多 2 行**。先让命名
  承载含义，宁可改名也不要加注解；把这 2 行用在名字无法承载的*为什么*
  上——一个不变量、一个 issue 编号、一个不明显的约束。豁免：`//go:build`、
  `//go:generate` 以及其他指令。HTML `<!-- -->` 没有问题。
  （linter 无法强制这一点——必须由你自己遵守。）
- 在 `internal/web/controller/` 中新增 `g.POST`/`g.GET`，**必须**在
  `frontend/src/pages/api-docs/endpoints.ts` 中加入对应条目，然后运行 `make gen`（或
  `cd frontend && npm run gen`）。该文件手工维护，但由
  `TestRouteRegistryContract`（`internal/web/routes_contract_test.go`）双向锁定：
  条目缺失**或**过时都会让 `make test-go` 失败。范围：`/panel/api/*` + 少数会话
  路由；订阅服务器的路由豁免。
- 响应示例来自 Go 结构体的 `example:` 标签，经 `tools/openapigen` 生成——
  绝不手写。新结构体必须加入 openapigen 的 `StructAllow`
  允许列表（`tools/openapigen/main.go`），否则它会被悄悄地从
  模式/示例中省略（随后 `build-openapi.mjs` 会因缺少该模式而失败）。
- 新增或重命名的端点还有**第四步**：把
  `frontend/public/openapi.json` 复制到 `docs/public/openapi.json`，然后运行
  `cd docs && pnpm gen:api` 刷新
  `docs/content/docs/en/reference/api/` 下的 MDX。副本过时会让 `codegen` 任务和 `make verify`
  失败，MDX 过时会让 `docs-ci.yml` 失败。
- 新的英文 i18n 键必须加入 `internal/web/translation/` 中的**每一个**语言 JSON
  （14 个文件），**并且**必须在**同一个**提交中被 `frontend/src` 或 Go 引用——
  `frontend/src/test/i18n-dead-keys.test.ts` 在两个方向上都会失败。它是前端
  测试，所以要运行 `npm test`，而不只是 `make test-go`。运行时前端会回退
  到 en-US；Go（`internal/web/locale/`）对未知键返回 ""。
- 数据库 / 模型变更需要在 `internal/database/db.go` 中编写迁移。
- 每一个改变状态的入站/客户端操作都经由 `runtime.Runtime`
  （`internal/web/runtime/`）分发——绝不直接调用 `internal/xray/api.go`，绝不从
  controller 或定时任务中直接分发。直接调用能通过所有本地测试，却会悄无声息地
  破坏所有多节点部署。其他分层规则：`docs/architecture.md` §8。
- 新增一个原生中继协议（由面板自己监听、经回环 SOCKS 入站转发进 Xray 的协议），
  每一环都要接上，缺一环都不会在编译时报错：
  在 `internal/database/model/model.go` 的 `nativeRelayProtocols` 中加入它，使
  `model.Protocol.IsNativeRelay()` 为真（`runtime`、服务层和 Clash 订阅都据此分支）；
  在协议包的 `init()` 中调用 `tuic.RegisterDriver`；在
  `internal/web/service/relay_protocol_settings.go` 中导入该包并在
  `relayTransportSecurity` 中声明它的传输安全。监听、用户表、吊销和流量计数复用
  `internal/relaysrv/`，不要另写一份。它只属于本地面板：不要加入
  `frontend/src/lib/xray/node-protocols.ts` 的 `NODE_ELIGIBLE_PROTOCOLS`。
- 约定式提交：`type(area): short imperative summary`，正文说明
  原因。在用的类型：`fix`、`feat`、`chore`、`refactor`、`perf`、
  `docs`、`style`。

## 测试：TDD，且只写会失败的测试（Go 与前端）
- 按 红 → 绿 → 重构 的顺序工作。
  - Bug：先把复现步骤变成测试，并确认它因所报告的原因而失败。
  - 功能：在写代码之前，先为第一个行为写测试。
  - 然后写让测试通过的代码，在测试套件保持绿色的情况下重构。

  如果测试是在代码之后写的，也照样要证明它：回退代码，看着测试变红，
  再恢复。一个怎样都能通过的测试比没有测试更糟。它什么都证明不了，
  却会被当作修复有效的证据来引用。
- 每个测试都必须说清它捕获的是哪种失败。当没有测试能覆盖某个改动
  （workflow YAML、纯粹的连线代码、布局）时，就明说，并给出能演示它的
  命令。绝不写替身测试。
- 禁止假测试。你写出的、或在你触碰的代码里遇到的假测试，一律删除：
  - 测试 getter、常量、重命名、纯 map 查找，或函数永远不会收到的输入；
  - 复述实现的测试，例如用同一个公式重新计算期望值，或断言 mock 被调用的
    方式恰好与代码调用它的方式一致；
  - mock 被测单元本身，或在它周围 mock 太多，以至于真实
    代码路径从未执行；
  - 弱到无法失败的断言：单独的 `err != nil`、`len > 0`、`toBeDefined()` 或
    `not.toThrow()`；
  - 重新生成以匹配代码当前输出的 golden 文件或快照；
  - 没有覆盖任何独立分支的额外用例，以及为了提高覆盖率而写的测试。

  一个驱动 bug 走真实代码路径的真测试，胜过五个复述代码的测试。

## Go 约定
- 只用标准库 `testing`（不用 testify）。表驱动、`t.Run` 子测试、
  辅助函数上加 `t.Helper()`。断言精确的值 / 类型化错误 / 输出的
  字符串，绝不只断言 `err != nil`。优先使用真实依赖而不是 mock：用
  `dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))` 获取一次性数据库
  （`internal/database/dbtest`：复制一个已迁移过一次的模板，并注册
  `CloseDB` 清理；每次全新执行 `database.InitDB` 要多花约 7 倍时间，在 `-race`
  下约 850ms）；HTTP 用 `httptest`。重新打开文件或
  迁移手工构造的旧版数据库时，仍用 `database.InitDB`。`internal/sub` 的 `initSubDB(t)` 是范本。
- 代码必须通过 `golangci-lint run`（gofumpt + goimports 格式化）：`make lint`。
- Postgres、xray-gRPC-e2e、主面板+节点以及规模测试会 `t.Skip`，除非设置了
  `XUI_TEST_PG_DSN`、`XUI_DB_TYPE`+`XUI_DB_DSN`、`XRAY_E2E_BINARY`、
  `XUI_NODE_E2E_BINARY` 或 `XUI_SCALE_TEST`——`go test ./...` 全绿
  并不代表这些路径跑过。原生中继入站的真实客户端检查同样如此：
  `XUI_RELAY_INTEROP_CLIENT`（mihomo，`tools/relayinterop`）
  和 `XUI_JUICITY_INTEROP_CLIENT`（`tools/juicityinterop`），二者各自是独立的 Go 模块。
  没有任何 CI 任务设置这两个变量，改动这些协议的握手或线格式时要在本地跑：

      (cd tools/relayinterop && go build -o /tmp/relayinterop .)
      XUI_RELAY_INTEROP_CLIENT=/tmp/relayinterop go test ./internal/snell/ ./internal/anytls/ -run TestMihomoClientInterop -v
      (cd tools/juicityinterop && go build -o /tmp/juicityinterop .)
      XUI_JUICITY_INTEROP_CLIENT=/tmp/juicityinterop go test ./internal/juicity/ -run TestJuicityClientInterop -v

## 前端约定（摘要；完整版见 frontend/CLAUDE.md）
- 只用 Ant Design 6——不用 Tailwind/shadcn。做有针对性的微调，不做重写。
- TS strict；`@typescript-eslint/no-explicit-any` 是错误级别。`src/schemas/` 中的 Zod 模式
  是唯一可信来源；用 `z.infer` 推导类型，绝不
  手写。不要编辑 `src/generated/`。
- Node 26（`.nvmrc`）——`make gen` 直接导入 `.ts`，需要它的类型
  剥离功能；Node 22 会以 `ERR_UNKNOWN_FILE_EXTENSION` 报错退出。`npm test` 包含
  一个无头 Chromium 的 Storybook 项目，所以要先运行一次
  `npx playwright install --with-deps chromium`，否则 `make verify` 会失败。
- 编辑 `frontend/src` **不会**改变用户看到的内容，直到 Vite 构建
  重新生成到 `internal/web/dist/`。在 `XUI_DEBUG=true` 下，HTML 来自
  冻结的嵌入式 FS，而 JS/CSS 从磁盘读取——`npm run build` 之后**必须**
  重启 `go run .`，否则会得到一个带 404 的空白页。
- 改动分享链接逻辑（`src/lib/xray/`）后，运行 `npm run test`（golden
  fixtures）；只有在有意改变输出时才重新生成快照（`npx vitest run -u`），
  绝不为了让红色测试变绿而重新生成。

## 构建、测试、验证
全新克隆的仓库没有 `internal/web/dist/`，所以直接 `go build ./...` 会以
`pattern all:dist: no matching files found` 报错退出，而其余约 35 个包都能通过——
这看起来像仓库坏了，其实只是少了一步。先运行一次 `make dist-stub`；所有
`make` 的 Go 目标都已依赖它，这就是 `make test-go` 优于
`go test ./...` 的原因。运行 `make help` 查看所有目标。本地关卡：

    make verify   # gen-check + lint + typecheck + test + build + build-storybook + docs-openapi-check

那是*快速*关卡，不是 CI 的全部。`ci.yml` 还会运行 `make race`、
`make vulncheck`、一个连接真实 Postgres 的任务（其中 SKIP 计为失败）、
`make node-e2e`（真实的主面板和节点面板，`internal/nodee2e/`）、
`make xray-e2e`（针对 `go.mod` 中锁定的 core 运行的 `XRAY_E2E_BINARY` 测试，
以真实子进程方式运行）以及对
`FuzzParseLink`/`FuzzDecodeCertPin` 的 30 秒模糊测试冒烟——当你改动
数据库/方言、节点同步、Xray gRPC API 或热更新、或解析器代码时，在本地运行这些。节点同步有两层：每个
`runtime.Remote` 调用都在 `internal/web/node_contract_test.go` 中有一个单元格（快速，
包含在 `make test-go` 中；缺少单元格的方法会让它失败），而多轮次的流程（cron、
接管、节点宕机）在 `internal/nodee2e/node_sync_test.go` 中有一个。

常用目标：`make gen`（重新生成 Zod/OpenAPI）、`make lint`（Go + 前端）、
`make test`（Go `-shuffle=on` + 前端）、`make race`、`make build`。见 `Makefile`。

## 完成的定义（提交 PR 之前）
1. `make verify` 通过——它的 `gen-check` 已经会运行 `make gen`，并在
   `frontend/src/generated` / `frontend/public/openapi.json` 有未提交改动时失败。
2. diff 聚焦；重构与功能工作分开。
