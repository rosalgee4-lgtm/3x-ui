# issue 分析器的仓库背景

供 `.github/workflows/claude-issue-analyst.yml` 中的 issue 分析器使用的简报。
它的存在是为了让这些事实集中在**一个**地方、紧挨着代码，而不是在
提示词里反复复述——那样它们会在不知不觉中过时。（pull request 审查是
另一回事：`.github/workflows/claude-pr-review.yml` 中的审查者由
它自己的提示词、`CLAUDE.md` 和 `REVIEW.md` 提供背景，而不是本文件。）

`CLAUDE.md`、`frontend/CLAUDE.md` 和 `docs/architecture.md` 的优先级高于本文件。
它们与本文件不一致时，以它们为准，需要修正的是本文件。
`docs/architecture.md` 有一个 "Symptom -> File" 索引和定时任务表，
能一步回答"哪个文件负责 X"；对它已经能回答的问题盲目 grep，
只会浪费轮次。

## 技术栈

3x-ui 是一个用于管理 Xray-core 服务器的开源 Web 控制面板。

- 后端：Go 1.27，模块 `github.com/mhsanaei/3x-ui/v3`，Gin 和 GORM。
- 它以受管子进程的方式运行 Xray-core（`internal/xray/process.go`），并导入
  `github.com/xtls/xray-core` 以使用其配置类型以及 gRPC
  stats/handler/router API。面板**内置**的 Xray 发布版本锁定在
  `DockerInit.sh` 中；它**编译时**依赖的版本锁定在 `go.mod` 中，
  两者并不总是相同。
- MTProto 入站运行**第二个**受管子进程，即 `mtg-multi` 二进制文件（一个
  支持多密钥的 mtg 分支，面板侧代码在 `internal/mtproto/`），每个入站
  一个进程。客户端、广告标签和配额/到期时间的修改通过该分支的
  管理 API（`PUT /secrets`）热更新，因此已有连接不会断开；遇到旧版二进制文件时
  回退为重启进程。
- AmneziaWG 入站在**进程内**运行，而不是作为子进程：`internal/amneziawgnet/`
  在 gVisor 用户态网络栈之上驱动一个 amneziawg-go 设备，并中继到一个
  回环 SOCKS5 Xray 入站。`internal/amneziawg/` 从入站推导实例和对端，
  并生成 + 校验 3.1 混淆参数。
- TUIC v5、AnyTLS、NaiveProxy、Juicity 和 Snell v4/v5 入站也在**进程内**运行，
  由面板自己监听（Xray-core 一个都不实现）：`internal/tuic/` 的管理器、中继闸门和
  回环 SOCKS 桥承载它们（`model.Protocol.IsNativeRelay()`），每个通过认证的
  客户端经回环 SOCKS 入站转发进 Xray，因此路由、出站和按客户端流量统计与
  其他入站一致。AnyTLS、NaiveProxy、Juicity、Snell 的驱动分别在
  `internal/anytls/`、`internal/naive/`、`internal/juicity/`、`internal/snell/`，
  通过 `tuic.RegisterDriver` 注册，共用 `internal/relaysrv/`。这四个协议：仅限本地面板
  （不能部署到节点）、只有入站没有出站、不出现在 JSON 订阅中；按客户端 IP 限制
  （`limitIp`）对它们不生效（与 TUIC 相同）；AnyTLS 和 Snell 以密码识别客户端，
  所以同一入站的两个客户端不能共用密码。AnyTLS 可走 TLS 或 REALITY，但没有任何
  mihomo 版本支持 AnyTLS over REALITY，因此 REALITY 的 AnyTLS 入站不会出现在
  Clash 订阅中（需要基于 sing-box 的客户端）。NaiveProxy 只支持 TLS 上的
  HTTP/2 和 HTTP/1.1 CONNECT，不支持 HTTP/3/QUIC，没有有效凭据的探测会得到普通的
  404。Juicity 只支持 TLS（ALPN h3）。Snell v5 以兼容 v4 的 TCP 线格式提供服务
  （未实现 Snell v5 的 QUIC 代理模式）。
- 存储：默认 SQLite（Linux 上为 `/etc/x-ui/x-ui.db`，Windows 上在可执行文件
  所在目录）或 PostgreSQL（`XUI_DB_TYPE` / `XUI_DB_DSN`）。SQLite
  驱动是 CGo 实现，所以 `CGO_ENABLED=0` 构建会失败。
- 前端：React 19 + Ant Design 6 + Vite 8 + TypeScript，位于 `frontend/`，构建
  到 `internal/web/dist/`（已被 gitignore），并通过 `embed.FS` 嵌入。

## 各部分的位置

| 领域 | 路径 |
| --- | --- |
| 入口 + `x-ui` CLI | `main.go` |
| 环境变量解析 | `internal/config/` |
| 模式、迁移 | `internal/database/`、`internal/database/model/` |
| Xray 子进程 + 配置 | `internal/xray/` |
| MTProto 入站 | `internal/mtproto/` |
| AmneziaWG 协议形态 + 内嵌运行时 | `internal/amneziawg/`、`internal/amneziawgnet/` |
| TUIC 入站 + 原生中继的管理器、中继闸门、SOCKS 桥 | `internal/tuic/` |
| 原生中继驱动的公共基础 | `internal/relaysrv/` |
| AnyTLS、NaiveProxy、Juicity、Snell 入站 | `internal/anytls/`、`internal/naive/`、`internal/juicity/`、`internal/snell/` |
| PIA WireGuard 客户端 | `internal/pia/` |
| 订阅服务器 | `internal/sub/` |
| HTTP 处理器 | `internal/web/controller/` |
| 业务逻辑 | `internal/web/service/` |
| 定时任务（调度在 `web.go startTask()` 中） | `internal/web/job/` |
| 基于 mTLS 的主面板/子节点 | `internal/web/runtime/` |
| i18n | `internal/web/locale/`、`internal/web/translation/` |
| UI 源码 | `frontend/src/` |
| 安装 / 升级 | `install.sh`、`x-ui.sh`、`DockerInit.sh` |

## 改动必须遵守的硬性规则

- **经由 `runtime.Runtime` 分发。** 每一个改变状态的入站或客户端
  操作都经过 `internal/web/runtime/` 中的接口，绝不
  直接调用 `internal/xray/api.go`。直接调用能通过所有本地测试，却会
  悄无声息地破坏所有多节点部署；只按单机思路阅读 diff 时，它是看不出来的。
- **分层。** controller 保持精简——绑定、校验、响应——不包含 GORM
  查询、不调用 Xray、不包含业务规则。`internal/util/*` 只能是叶子包，
  不得导入 service、controller 或 database。`internal/web/dist/` 和
  `frontend/src/generated/` 是生成的；手工编辑即为违规。
- **已提交的 Go/TS/TSX 代码中的注释：每块最多 2 行**，用在名字无法承载的
  *为什么*上——一个不变量、一个 issue 编号、一个不明显的约束。
  豁免、永远不要标记：`//go:build`、`//go:generate`、`//nolint:`、
  `// Code generated ... DO NOT EDIT.`。HTML `<!-- -->` 没有问题。
- **路由契约链**，会在四个不同的地方断裂：
  1. `internal/web/controller/` 中新的 `g.POST`/`g.GET` 需要在
     `frontend/src/pages/api-docs/endpoints.ts` 中有对应条目——由
     `internal/web/routes_contract_test.go` 中的 `TestRouteRegistryContract` **双向**锁定，因此
     路由改名或删除后留下过时条目也会失败；
  2. 生成的产物必须用 `make gen` 重新生成，否则 CI 的 `codegen`
     任务会因 `frontend/src/generated` 或
     `frontend/public/openapi.json` 有未提交改动而失败；
  3. 跨越 API 边界的**新**结构体必须加入 `tools/openapigen/main.go` 中的
     `StructAllow` 允许列表，否则它会被**悄悄地**从
     schema 中丢弃，随后 `frontend/scripts/build-openapi.mjs` 失败——这是必然的
     CI 失败，不是风格上的小问题；
  4. **没有任何东西**检查的那一步——`frontend/public/openapi.json` 必须复制到
     `docs/public/openapi.json`，并用
     `cd docs && pnpm gen:api` 重新生成 MDX，因为 `docs-ci.yml` 只在 `docs/**` 变化时触发。
     第 4 步是会带着错误进入生产环境的那一步。
- **i18n。** 新的英文键必须加入
  `internal/web/translation/` (14 files) 中的**每一个**语言 JSON（共 14 个文件），**并且**必须在**同一个**改动中被
  `frontend/src` 或 Go 引用。
  `frontend/src/test/i18n-dead-keys.test.ts` 在缺少语言文件和
  存在孤立键时都会失败。
- **迁移。** 模式变更是 GORM `AutoMigrate` **加上**
  `internal/database/db.go` 中手写的迁移。没有迁移文件，也没有
  回滚迁移，一切都必须在 SQLite **和** PostgreSQL 上工作。
- **测试。** 只用标准库 `testing`（不用 testify），表驱动，使用 `t.Run`
  子测试，辅助函数上加 `t.Helper()`。断言必须锁定精确的值、
  类型化错误或输出的字符串——`err != nil` 和 `len(x) > 0` 是问题，
  不是小瑕疵。优先使用真实依赖：通过
  `dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))`
  （`internal/database/dbtest`）获取一次性数据库，HTTP 用 `httptest`。`internal/sub` 的 `initSubDB(t)` 是范本。
  测试在没有对应修复时必须**失败**；怎样都能通过的测试什么也证明不了，
  却会被当作修复有效的证据来引用。

## 链接的各个实现

分享链接由 `internal/sub/` 中的订阅引擎渲染；面板 UI
通过 `/panel/api/clients/subLinks/:subId`、
`/panel/api/clients/links/:email` 和 `/panel/api/inbounds/allLinks` 显示该输出。
仍然存在多份的部分：

| 语言 | 路径 | 作用 |
| --- | --- | --- |
| Go | `internal/sub/` | 面板提供或显示的每一个分享链接和订阅 |
| TS | `frontend/src/lib/xray/inbound-link.ts` | 仅 WireGuard/AmneziaWG 对端链接和 `.conf` 文件 |
| Go | `internal/util/link/` | 所有链接导入，包括出站表单的导入 |
| TS | `docs/lib/xray/` | 文档站点所显示的内容 |

只改了一对中的一边而没改另一边，就是它们逐渐分歧的方式。
`frontend/src/test/golden/fixtures/share-link/` 把 Go 输出以及
其余 TS 的 WireGuard 和 AmneziaWG 输出锁定到同一组期望链接。

AmneziaWG 的 3.1 混淆参数是第二组这样的配对：在 Go 中由
`GenerateObfuscation31`（`internal/amneziawg/params.go`）生成，在 TS 中由
`generateAwgObfuscation`（`frontend/src/lib/xray/amneziawg-obfuscation.ts`）生成。
只改其中一个，就会让面板和 UI 为同一个入站给出不同的
配置。

## 必须接受面板输出的下游程序

- **XTLS/Xray-core** — 面板生成的 Xray 配置，以及 VLESS/VMess 的
  传输和安全字段。
- **MetaCubeX/mihomo** — 读取 `internal/sub/` 输出的 Clash YAML（包括 Snell 的
  `type: snell` 条目和 TLS 上的 AnyTLS）。
- **SagerNet/sing-box** — 解析面板输出的分享链接。
- **amnezia-vpn/amneziawg-go** — 面板生成的混淆参数
  （`Jc`/`Jmin`/`Jmax`、`S1`-`S4`、`H1`-`H4`、`I1`-`I5`）。它的 `device/uapi.go` 是
  决定接受哪些键的符号所在。
- **mhsanaei/mtg-multi** — MTProto sidecar，`internal/mtproto/` 会写入它的 TOML（`[secrets]`、
  `[secret-ad-tags]`、`[secret-limits]`）并调用它的管理 API
  （`PUT /secrets`、`POST /secrets/{name}/reset-quota`）。

## What CI runs（CI 运行什么）

`.github/workflows/ci.yml`，在每个改动 Go 或前端代码的 pull request 上运行。
它按路径过滤，所以只改文档或只改 workflow 的改动不会触发运行。

| 任务 | 它证明了什么 |
| --- | --- |
| `go-test` | 对除 `frontend/node_modules` 之外的每个包运行 `go test -shuffle=on -count=1` |
| `race` | 在 `-race -shuffle=on` 下运行同一组 |
| `postgres-durable-first` | 真实 PostgreSQL 16：`PostgresCommitFailure` 测试，加上 `TestHostAutoMigrateCreatesColumns_Postgres` 和 `TestMigrate_Postgres`。两个步骤都**统计**通过数，而不是对 SKIP 做断言，所以测试改名或被删除也会让任务失败 |
| `xray-e2e` | `make xray-e2e`：`internal/xray/`、`internal/web/service/` 和 `internal/amneziawgnet/` 中的 `XRAY_E2E_BINARY` 测试，针对 `go.mod` 中锁定的 core，以真实子进程方式运行。点名该二进制文件的跳过会让任务失败 |
| `govulncheck` | 已知漏洞 |
| `golangci` | `golangci-lint` |
| `fuzz-smoke` | 对 `FuzzParseLink` 和 `FuzzDecodeCertPin` 各运行 30 秒 |
| `codegen` | `npm run gen`，然后对生成的文件运行 `git diff --exit-code` |
| `frontend` | lint、format:check、typecheck、`npm test`（Vitest + 无头 Chromium Storybook）、build、build-storybook、`npm audit` |

**What CI does NOT prove.**（CI **不能**证明什么。）下列测试族会 `t.Skip`，除非设置了某个环境
变量。CI 只在 `postgres-durable-first` 中设置 PostgreSQL 相关变量，只在
`xray-e2e` 中设置 `XRAY_E2E_BINARY`，所以其他所有任务仍会跳过它们：

| 开关 | 覆盖 |
| --- | --- |
| `XUI_TEST_PG_DSN` | PostgreSQL 特有的路径 |
| `XUI_DB_TYPE` + `XUI_DB_DSN` | 依赖方言的行为 |
| `XRAY_E2E_BINARY` | 真实 core 测试：Xray gRPC API、热更新、负载均衡器覆盖、AmneziaWG 中继 |
| `XUI_SCALE_TEST` | `internal/sub/`、`internal/web/job/`、`internal/web/service/` 中的规模测试 |
| `XUI_RELAY_INTEROP_CLIENT` | 用真实 mihomo 客户端（`tools/relayinterop`）测试 Snell 和 AnyTLS 入站；没有任何 CI 任务设置它 |
| `XUI_JUICITY_INTEROP_CLIENT` | 用 Juicity 参考客户端（`tools/juicityinterop`）测试 Juicity 入站；没有任何 CI 任务设置它 |

变异测试（Mutation testing，`mutation.yml`）每晚运行，从不在 pull request 上运行，所以一个
不会失败的测试对 CI 来说是不可见的。`make verify` 是本地关卡。

## 报告者常弄错的支持事实

- Linux 安装：`bash <(curl -Ls https://raw.githubusercontent.com/mhsanaei/3x-ui/master/install.sh)`
- 安装会生成**随机的**用户名、密码和 Web base path——绝不是
  admin/admin。服务器上的 `x-ui` 菜单可以显示或重置它们。
- 安装程序的服务环境文件**因发行版而异**：
  `/etc/default/x-ui`（Debian/Ubuntu）、`/etc/conf.d/x-ui`（Arch）、
  `/etc/sysconfig/x-ui`（RHEL/Fedora）。说错文件意味着报告者的
  修改永远不会被 systemd 读取，而且毫无提示——这是"我设置了变量
  却什么都没发生"的常见原因。
- 支持 Windows。在 Windows 上，数据库位于可执行文件旁边，而不在
  `/etc` 下——绝不要把 Linux 路径告诉 Windows 用户。
- SQLite 迁移到 PostgreSQL：`x-ui migrate-db --dsn "postgres://..."`，然后在
  那个文件中设置 `XUI_DB_TYPE`/`XUI_DB_DSN`，再 `systemctl restart x-ui`。
  源 SQLite 文件保留在原处。
- Docker 镜像 `ghcr.io/rosalgee4-lgtm/3x-ui`；PostgreSQL profile
  `docker compose --profile postgres up -d`。Fail2ban 的 IP 限制执行需要
  `NET_ADMIN` + `NET_RAW`（compose 已授予；直接 `docker run` 必须加上
  `--cap-add=NET_ADMIN --cap-add=NET_RAW`）。
- 在先 grep 过 `internal/config/` 和 `internal/tunnelmonitor/` 之前，绝不要断言某个
  `XUI_*` 变量不存在。对于"面板每隔几分钟就重启 Xray"，
  通常的答案是 `XUI_TUNNEL_HEALTH_*` 这一族变量。
- 每个入站的安全设置是 none / tls / reality。XTLS 是 VLESS 的 *flow*
  （`xtls-rprx-vision`），不是安全设置——绝不要让任何人在安全下拉框中
  选择 XTLS。
- AnyTLS、NaiveProxy、Juicity 和 Snell 入站只能建在本地面板上，不能分配给远程
  节点，也没有对应的出站。在 mihomo/Clash Meta 中用不了 AnyTLS over REALITY 是
  mihomo 本身不支持，不是面板的 bug。
- 绝不硬编码版本号。对于"这是否已经修复"，使用
  `gh release list -L 10`、`gh search commits` 和 `git log -S`。
