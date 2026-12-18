# 贡献指南

感谢你花时间为 3x-ui 做贡献。本指南帮助你在本地跑起一个开发用面板，并说明项目遵循的约定，让你的改动能够顺利合入。

## 前置条件

- **Go 1.27+**（`go.mod` 中锁定的版本）
- **Node.js 26**（`.nvmrc` 中锁定的版本）和 npm 11+（用于 React 前端）
- **Git**
- **C 编译器** — CGo 版 SQLite 驱动（`github.com/mattn/go-sqlite3`）需要它。Linux 和 macOS 已自带；Windows 见下文。

### Windows：MinGW-w64

在安装 GCC 工具链之前，Windows 上的 `go build` 会以 `cgo: C compiler "gcc" not found` 失败。有两种方式，任选其一。

**方式 A — 独立 zip 包（最快，无需包管理器）**

1. 从 <https://github.com/niXman/mingw-builds-binaries/releases> 下载最新构建。大多数情况下，选择名称形如下面的发布包：
   ```
   x86_64-<version>-release-posix-seh-ucrt-rt_<n>-rev<m>.7z
   ```
   （64 位、POSIX 线程、SEH 异常、UCRT 运行时——与现代 Windows 的默认设置一致。）
2. 解压到一个固定的位置，例如 `C:\mingw64\`。
3. 把 `C:\mingw64\bin` 加入 **Windows** 的 `PATH`（系统属性 → 环境变量 → Path → 新建）。
4. 打开一个新终端并确认：
   ```powershell
   gcc --version
   ```

**方式 B — MSYS2（同时需要 Unix shell 时）**

1. 从 <https://www.msys2.org/> 安装 MSYS2。
2. 从开始菜单打开 **MSYS2 UCRT64** shell，先更新一次：
   ```bash
   pacman -Syu
   ```
3. 安装 UCRT64 工具链：
   ```bash
   pacman -S --needed mingw-w64-ucrt-x86_64-gcc mingw-w64-ucrt-x86_64-pkg-config
   ```
4. 把 `C:\msys64\ucrt64\bin` 加入 Windows 的 `PATH`。
5. 在新终端中用 `gcc --version` 验证。

无论走哪条路，之后 `go build ./...` 和 `go run .` 都能正常工作。

> **为什么选 MinGW-w64 而不是 MSVC：** `mattn/go-sqlite3` 官方支持 GCC，在 Windows 上构建更快，而且该工具链不需要安装 Visual Studio。如果已经装有 Visual Studio Build Tools，也可以用——只要确保环境中**没有**设置 `CC=cl`。

从 Windows 交叉编译 Linux 的 SQLite 目标（或反过来）需要单独的交叉编译器，不在本文范围内；请在目标操作系统上原生构建。

## 首次设置

```bash
git clone https://github.com/MHSanaei/3x-ui.git
cd 3x-ui

cp .env.example .env

mkdir x-ui

go mod download

cd frontend
npm install
npm run build
cd ..
```

`.env.example` 自带的默认值会把数据库、日志和 xray 二进制文件都放在本地的 `x-ui/` 目录中，因此不会有任何东西跑出项目目录：

```
XUI_DEBUG=true
XUI_DB_FOLDER=x-ui
XUI_LOG_FOLDER=x-ui
XUI_BIN_FOLDER=x-ui
XUI_INIT_WEB_BASE_PATH=/
# XUI_PORT=8080
```

把 xray 二进制文件（Windows 上是 `xray-windows-amd64.exe`，Linux 上是 `xray-linux-amd64`，以此类推）以及配套的 `geoip.dat` 和 `geosite.dat` 文件放进 `x-ui/`。最简单的来源是 [Xray-core 的发布版构建](https://github.com/XTLS/Xray-core/releases)。在 Windows 上，测试 TUN 入站还需要 `wintun.dll`。

## 运行

```bash
go run .
```

打开 [http://localhost:2053](http://localhost:2053)，用首次启动时打印到终端的用户名和密码登录（`No panel user existed, so one was generated…`）。忘记了？用 `go run . setting -username <user> -password <pass>` 设置新的。

### 在 VS Code 中

仓库在 `.vscode/launch.json` 中提交了两个 VS Code 启动配置：**Run 3x-ui (Debug)** 用于默认的 SQLite 环境，**Run 3x-ui (Postgres)** 则把 `XUI_DB_TYPE`/`XUI_DB_DSN` 指向本地的 PostgreSQL。Postgres 配置还会把 PostgreSQL 的 `bin` 加到 `PATH` 前面，以便面板找到 `pg_dump`/`pg_restore`（数据库备份/恢复所用的 `postgresql-client` 工具）——请按你的机器调整 DSN 和该路径：

```jsonc
{
  "$schema": "vscode://schemas/launch",
  "version": "0.2.0",
  "configurations": [
    {
      "name": "Run 3x-ui (Debug)",
      "type": "go",
      "request": "launch",
      "mode": "auto",
      "program": "${workspaceFolder}",
      "cwd": "${workspaceFolder}",
      "env": {
        "XUI_DEBUG": "true",
        "XUI_DB_FOLDER": "x-ui",
        "XUI_LOG_FOLDER": "x-ui",
        "XUI_BIN_FOLDER": "x-ui"
      },
      "console": "integratedTerminal"
    },
    {
      "name": "Run 3x-ui (Postgres)",
      "type": "go",
      "request": "launch",
      "mode": "auto",
      "program": "${workspaceFolder}",
      "cwd": "${workspaceFolder}",
      "env": {
        "XUI_DEBUG": "true",
        "XUI_LOG_FOLDER": "x-ui",
        "XUI_BIN_FOLDER": "x-ui",
        "XUI_DB_TYPE": "postgres",
        "XUI_DB_DSN": "postgres://xui:xuipass@127.0.0.1:5432/xui?sslmode=disable",
        "PATH": "C:\\Program Files\\PostgreSQL\\18\\bin;${env:PATH}"
      },
      "console": "integratedTerminal"
    }
  ]
}
```

## 前端开发

面板 UI 是位于 `frontend/` 下的 **React 19 + Ant Design 6 + TypeScript** 应用，用 Vite 8 构建。下面各节介绍其架构、约定和两种开发工作流。

### 架构

前端产出**三个 Vite bundle**，每个都输出到 `internal/web/dist/`，并在编译时通过 `embed.FS` 嵌入 Go 二进制文件：

- **`index.html`** — 管理面板，一个**单页应用**。`src/main.tsx` 在 `/panel` basename 下挂载 `react-router` 的 `createBrowserRouter`（见 `src/routes.tsx`）；每个路由（`/panel`、`/panel/inbounds`、`/panel/clients`、`/panel/groups`、`/panel/nodes`、`/panel/settings`、`/panel/xray`、`/panel/api-docs`）都在共享的 `PanelLayout`（侧边栏 + 顶栏 + `<Outlet>`）中懒加载。
- **`login.html`** — 登录 + 2FA 页面（`src/entries/login.tsx`），一个独立 bundle。
- **`subpage.html`** — 公开的订阅查看页（`src/entries/subpage.tsx`），一个独立 bundle。

面板内导航在客户端通过 React Router 完成，各路由的代码按需拆分，因此面板首次加载保持较小。`login` 和 `subpage` 仍是独立文档，因为访问它们时还没有经过认证的面板会话。

### 状态与数据流

- **服务端状态走 TanStack Query。** API 读取经过 `@tanstack/react-query`（`src/main.tsx` 中的 `QueryProvider`，键在 `src/api/queryKeys.ts`）；响应会被缓存，并在 mutation 时失效，而不是盲目地重新请求；WebSocket 推送通过 `src/api/websocketBridge.ts` 回写到缓存。
- **本地 UI 状态留在页面里**（`useState`）；共享关注点通过 `src/hooks/` 中的 context 和 hook（`useTheme`、`useWebSocket`、`useClients`、`useDatepicker` 等）处理。优先扩展已有的 hook，而不是引入新的全局状态。
- **Zod 是唯一可信来源。** `src/schemas/` 中的 schema 定义了 xray 配置模型；每个 API 响应都经过它们解析，每个表单字段都按它们校验，TypeScript 类型用 `z.infer` 推导——绝不手写。Go 侧类型由 `npm run gen:zod` 镜像到 `src/generated/`（不要手工编辑该目录）。
- **xray 领域逻辑**——链接生成、协议默认值、表单 ⇄ 线格式适配器——以纯函数形式放在 `src/lib/xray/`。`src/models/` 只保留仍在向 schema 迁移的少量旧类型。
- **HTTP** 经过 `src/utils/index.ts` 中的 `HttpUtil`，它是对 `fetch` 的薄封装，负责 CSRF、响应提示，以及为批量操作提供 `silent: true` 选项，避免刷屏式的提示。`fetch` 本身的设置（base path、CSRF、401/403 处理）位于 `src/api/http-init.ts`。

### i18n

语言字符串位于 `internal/web/translation/<locale>.json`，**不在** `frontend/` 下。Go 二进制文件嵌入同一份 JSON，同时提供给后端模板和 `react-i18next`（在 `src/i18n/react.ts` 中初始化）。新增英文键时，它也必须加入**每一个**非英文语言文件——缺失的键不会导致构建失败，只会在 UI 中显示原始键名。

### 开发工作流

| 目标 | 命令 |
|------|---------|
| 借助 HMR 迭代 UI 改动 | `cd frontend && npm run dev`（Vite 监听 `:5173`，把 `/panel/*` 和 WebSocket 代理到 `:2053` 上的 Go 面板）。先启动 Go 面板。 |
| 验证最终用户实际看到的内容 | `cd frontend && npm run build`，然后 `go run .`。Go 二进制文件提供构建好的 bundle——发布模式下来自嵌入文件，调试模式下从磁盘读取。 |
| 单独开发/预览可复用组件 | `cd frontend && npm run storybook`（Storybook 工作台 + autodocs，监听 `:6006`）。 |

Vite 开发代理对任何 `/panel/*` URL 都提供管理 SPA——`vite.config.js` 中的 `bypassMigratedRoute` 把这些请求改写为 `index.html`，交由 React Router 接管——同时把 `/panel/api/*`、`/panel/api/setting/*`、`/panel/api/xray/*` 和 WebSocket 转发给 Go 面板。由于路由现在在客户端完成，新的面板路由无需修改代理或允许列表。

> **`XUI_DEBUG=true` 陷阱** — 在调试模式下，面板从嵌入式 FS（冻结于最近一次 `go build` / `go run`）提供 HTML，但从磁盘提供 JS/CSS。重新运行 `npm run build` 而不重启 Go，会让嵌入的 HTML 仍指向*旧的*带哈希的资源文件名，结果是空白页面，控制台里满是 404。前端重新构建后务必重启 `go run .`。

### 添加新页面

大多数新界面都是**管理面板路由**，不需要新的 HTML 或 Vite 入口：

1. 在 `src/pages/<page>/<Page>.tsx` 下创建页面组件（kebab-case 目录名，PascalCase 组件名）。
2. 在 `src/routes.tsx` 的 `/panel` 树下注册它（像其他页面一样懒加载导入）。
3. 如果需要从导航访问，在 `src/layouts/AppSidebar.tsx` 中加一个侧边栏链接。

只有真正的**独立 bundle**（如 `login` 或 `subpage`，无需面板外壳即可访问）才需要完整的入口处理：添加 `frontend/<page>.html` 和 `src/entries/<page>.tsx` 启动文件，在 `vite.config.js` 的 `rollupOptions.input` 中注册，并接上一个调用 `serveDistPage(c, "<page>.html")` 的 Go controller 路由，以便在生产环境中提供嵌入的 HTML。

### 约定

- **TypeScript 严格模式** — 所有新代码都用 `.ts` / `.tsx`。推送前运行 `npm run typecheck`（`tsc --noEmit`）。路径别名 `@/*` 解析为 `src/*`。
- **Ant Design 6** 是唯一的 UI 组件库——不用 Tailwind，不用 shadcn。之前的迁移尝试已被回滚。小而有针对性的 UX 调整胜过大范围重写；更广泛的视觉改动请先提出讨论再实施。
- 一律使用**函数组件 + hooks**。不用类组件。
- **已提交的 Go/TS/TSX 代码中的注释：每个注释块最多 2 行**，用在名字无法承载的*为什么*上——一个不变量、一个 issue 编号、一个不明显的约束。命名应当承载含义；宁可改名也不要加注解。编译器和工具指令（`//go:build`、`//go:generate`、`//nolint:`）豁免，HTML `<!-- ... -->` 用于模板结构没有问题。
- **波斯语和阿拉伯语用户是一等公民。** 在提示或标签中写波斯语文本时，把代码标识符单独放在一行，使 RTL 阅读顺畅。面板和登录页对所有语言都使用标准布局。订阅页自行设置文字方向，Jalali 日期选择器保留其 RTL 支持。
- **用 schema，不用 `any`。** 新的配置结构放进 `src/schemas/`；oxlint 的 `typescript/no-explicit-any` 是错误级别，生产 schema 不使用 `.loose()`。用 `rules={{ validate: rhfZodValidate(Schema.shape.field) }}` 校验表单字段，而不是在 rules 中内联 `z.string()`。
- **为新端点写文档。** `internal/web/controller/` 中每个新的 `g.POST`/`g.GET` 都需要在 `src/pages/api-docs/endpoints.ts` 中有对应条目——它同时驱动面板内的 API 文档和生成的 OpenAPI/Zod（`npm run gen:api` / `gen:zod`）。
- **不要破坏链接生成。** 面板显示的是 `internal/sub/` 中订阅生成器渲染的分享链接（`/panel/api/clients/subLinks/:subId`、`/panel/api/clients/links/:email`、`/panel/api/inbounds/allLinks`）；`src/lib/xray/inbound-link.ts` 只为入站页面构建 WireGuard 和 AmneziaWG 的对端链接与配置。粘贴的链接只在服务器端由 `internal/util/link/`（`/panel/api/xray/parseOutboundLink`）导入，出站表单的测试也会读取它的 `testdata/import/` fixtures。任何对 URL 生成、默认值或 TLS/Reality 处理的改动之后，运行 `npm run test`；只在有意改变时才重新生成快照（`npx vitest run -u`）；链接改动后要实际操作一遍**入站页面**和**客户端页面**。
- **Vite 锁定为精确版本**（不带 `^`），见 `frontend/package.json`——以那里的实际版本为准，不要相信这里引用的数字——这样本地、CI 和发布构建解析出的版本完全一致。升级要慎重，之后同时验证 `npm run dev` 和 `npm run build`。
- **可复用组件在 Storybook 中记录文档。** 在 `frontend/src/components/` 中添加或修改组件时，添加或更新与它同目录的 `<Component>.stories.tsx`（`tags: ['autodocs']`），通过 `argTypes` / `parameters.docs` 字符串元数据而不是 JSDoc 记录 props。CI 通过 `npm run build-storybook` 编译检查每个 story，并通过 `@storybook/addon-vitest` 把每个 story 作为无头浏览器测试运行（`npm run test`，需要 `npx playwright install chromium`）；本地预览运行 `npm run storybook`。

### 前端目录结构

```
frontend/
├── index.html             — 管理面板 SPA 入口
├── login.html             — 登录 + 2FA 入口
├── subpage.html           — 公开订阅查看页入口
├── tsconfig.json          — strict, jsx: "react-jsx", paths "@/*" → "src/*"
├── .oxlintrc.json         — oxlint 配置（typescript + react-hooks + jsx-a11y）
├── tools/oxlint/          — input-number-guard.mjs（以 JS 插件实现的 #6121/#6127 防护）
├── vite.config.js
├── vitest.config.ts
├── scripts/               — build-openapi.mjs（endpoints.ts → openapi.json）
└── src/
    ├── main.tsx           — 管理 SPA 启动（路由器 + providers）
    ├── routes.tsx         — 挂在 /panel 下的 react-router 路由
    ├── entries/           — 独立 bundle（login、subpage）的启动文件
    ├── layouts/           — PanelLayout + AppSidebar
    ├── pages/             — 每个路由一个目录（index、inbounds、clients、groups、nodes、settings、xray、api-docs），另有 login、sub
    ├── components/        — 跨页面的 React 组件
    ├── hooks/             — 可复用的 hooks（useTheme、useWebSocket、useClients、useDatepicker 等）
    ├── api/               — fetch 客户端 + CSRF 处理、TanStack Query provider/键、WebSocket 客户端
    ├── i18n/              — react-i18next 启动（JSON 位于 internal/web/translation/）
    ├── lib/xray/          — 纯 xray 逻辑：链接生成、默认值、表单 ⇄ 线格式适配器
    ├── schemas/           — xray 配置模型的 Zod 唯一可信来源
    ├── generated/         — 由 Go 代码生成的 Zod + TS 类型（不要手工编辑）
    ├── models/            — 仍在迁移中的少量旧类型
    ├── styles/            — 共享 CSS（page-cards 等）
    ├── test/              — Vitest 测试 + golden fixtures
    └── utils/             — HttpUtil、ClipboardManager、SizeFormatter 等
```

关于前端工具链的更多说明，见 [`frontend/README.md`](frontend/README.md)。

## 项目结构

| 路径 | 内容 |
|------|----------|
| `main.go` | 进程入口、CLI 子命令、信号处理 |
| `internal/web/` | Gin HTTP 服务器、controller、service、嵌入的前端资源 |
| `frontend/` | 面板 UI 的 React + Ant Design 6 + TypeScript 源码 |
| `internal/database/` | GORM 模型、迁移、种子数据（SQLite / PostgreSQL） |
| `internal/xray/` | Xray-core 进程生命周期和 gRPC API 客户端 |
| `internal/tuic/` | TUIC v5 入站，以及所有原生中继入站共用的管理器、中继闸门和回环 SOCKS 桥 |
| `internal/relaysrv/` | 原生中继驱动的公共基础（用户表、会话吊销、流量计数、TLS/REALITY） |
| `internal/anytls/`、`internal/naive/`、`internal/juicity/`、`internal/snell/` | 面板自行提供服务的 AnyTLS、NaiveProxy、Juicity、Snell v4/v5 入站（仅限本地面板） |
| `internal/sub/` | 订阅端点（raw、JSON、Clash） |
| `internal/config/` | 环境变量辅助函数、路径、默认值 |
| `x-ui/` | **运行时数据** — 数据库、日志、xray 二进制文件、geo 文件（已被 gitignore） |

## 测试

测试与代码放在一起（`foo.go` ↔ `foo_test.go`）；前端测试和 golden fixtures 位于 `frontend/src/test/`。

### 测试先行，且只写会失败的测试

- **红 → 绿 → 重构。** 先写测试再写代码。对于 bug，测试复现所报告的问题；对于功能，测试覆盖第一个行为。看着它失败，写出让它通过的代码，然后在测试套件保持绿色的情况下重构。
- **每个测试都捕获一种有名有姓的失败。** 不要测试 getter、常量或重命名。不要复述实现、mock 被测单元、写弱到无法失败的断言，或重新生成快照去匹配代码当前的输出。
- **用正确的方式修复根本原因**，即使这需要更多代码。掩盖症状的小补丁不是修复。

### Go 约定

- **只用标准库 `testing`** — 不用 testify。表驱动，使用 `t.Run` 子测试，辅助函数上加 `t.Helper()`。
- **断言契约，而不是内部实现。** 锁定精确的值 / 类型化错误 / 输出的字符串——而不是 `err != nil` 或 `len > 0`。行为已经坏掉却仍能通过的测试比没有测试更糟。
- **真实依赖优先于 mock。** 用 `internal/database/dbtest` 中的 `dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))` 获取一次性数据库：它复制一个已迁移过一次的模板（每个测试从零迁移要慢约 7 倍，在 `-race` 下最严重），并在 `t.TempDir` 清理之前关闭数据库（对 Windows 安全）。重新打开已有文件或迁移手工构造的旧版数据库时，仍用 `database.InitDB`。HTTP 用 `httptest` 服务器。`internal/sub` 测试套件的 `initSubDB(t)` 是范本。

### 运行测试

| 目标 | 命令 |
|------|---------|
| 标准运行 | `go test ./...` |
| 健康检查——数据竞争 + 顺序依赖 | `go test -race -shuffle=on -count=1 ./...`（`-race` 需要前置条件中的 C 编译器） |
| 覆盖率缺口 | `go test -coverprofile=cov.out ./<pkg>/... && go tool cover -func=cov.out` |
| 对解析器做简短模糊测试 | `go test -run '^$' -fuzz 'FuzzName$' -fuzztime=30s ./<pkg>/...` |

前端：`cd frontend && npm run test`（vitest），或 `npm run test -- --coverage`。

原生中继入站（AnyTLS、NaiveProxy、Juicity、Snell）的包内测试把流量中继到 `internal/relaysrv/relaytest` 提供的 SOCKS5 替身。与真实客户端的互通检查默认跳过，需要先构建探针并设置环境变量：`XUI_RELAY_INTEROP_CLIENT`（mihomo，`tools/relayinterop`，覆盖 Snell 和 AnyTLS）和 `XUI_JUICITY_INTEROP_CLIENT`（Juicity 参考客户端，`tools/juicityinterop`）。两个探针都是独立的 Go 模块，具体命令见 `tools/relayinterop/README.md` 和 `tools/juicityinterop/README.md`。CI 不设置这两个变量，所以 `go test ./...` 全绿并不代表它们跑过。

### 属性测试与模糊测试

输入密集或纯逻辑的代码（链接构建器、解析器、解码器）还由**属性测试**（`pgregory.net/rapid`）和**原生模糊测试目标**（`go test -fuzz`）覆盖。模糊测试目标的**种子语料**（其内联的 `f.Add` 用例加上 `testdata/fuzz` 中的条目）在普通的 `go test` 下作为普通子测试运行——不需要 `-fuzz` 标志——因此 CI 的常规测试任务会执行这些种子；限时的*模糊*探索（`-fuzz=...`）作为 `fuzz-smoke` 任务单独运行。

### 变异测试（可选，手动）

[gremlins](https://github.com/go-gremlins/gremlins) 检查代码被变异时测试是否真的会失败——存活（`LIVED`）的变异体意味着测试太弱。它**很慢**，所以要**按包限定范围**运行，绝不对整个仓库或每次提交运行：

```bash
go install github.com/go-gremlins/gremlins/cmd/gremlins@latest
gremlins unleash ./internal/sub/
gremlins unleash -E 'server\.go|xray\.go|inbound\.go|client_bulk\.go|inbound_traffic\.go|.*_postgres_test\.go' ./internal/web/service/
```

把每个存活的变异体归入以下之一：弱测试（加强它）、死代码（删除它）或等价变异体（杀不死——保留）。如果某个测试不反映真实行为，不要仅仅为了杀死变异体而写它。

CI 每晚（以及按需）通过 `.github/workflows/mutation.yml` 替你运行它——按包限定范围，结果作为 artifacts 上传。它只是**参考信息**，不是关卡（没有阈值），所以在加强某个测试套件时去查看报告，而不是等着构建变红。

### CI

`.github/workflows/ci.yml` 对每个 PR 运行：`go-test`（带 `-shuffle -count=1`）、一个 `race` 任务（`-race -shuffle -count=1`）、针对关键解析器的 `fuzz-smoke` 任务，以及前端的 `typecheck`/`lint`/`format:check`/`test`/`build`/`build-storybook`。快照是回归防护——只在有意改变输出时才重新生成（`npx vitest run -u`），绝不为了让红色测试变绿而重新生成。

## 提交 pull request

1. 从 `main` 拉分支（例如 `feat/short-description`）。
2. 保持 diff 聚焦——把重构与功能工作分开。
3. 推送前运行相关检查：
   - `go build ./...`
   - `go test ./...`（Go 代码有改动时）
   - `cd frontend && npm run typecheck && npm run lint && npm run format:check && npm run test && npm run build && npm run build-storybook`（前端有改动时；CI 通过 `.github/workflows/ci.yml` 对每个 PR 运行同样这组检查）
4. 提交信息遵循 `git log` 中已有的模式——`<area>: short imperative summary`，然后用正文说明*为什么*。鼓励使用约定式提交前缀（`feat`、`fix`、`refactor`、`chore`、`style`、`docs`）。
5. 向 `main` 发起 PR，并简要说明改了什么、如何测试。

## 常用环境变量

| 变量 | 默认值 | 用途 |
|----------|---------|---------|
| `XUI_DEBUG` | `false` | 详细日志 + Gin 调试模式 + 从磁盘提供 `/assets` |
| `XUI_LOG_LEVEL` | `info` | `debug` / `info` / `notice` / `warning` / `error` |
| `XUI_DB_FOLDER` | 平台默认值 | `x-ui.db` 所在位置 |
| `XUI_LOG_FOLDER` | 平台默认值 | `3xui.log` 所在位置 |
| `XUI_BIN_FOLDER` | `bin` | xray 二进制文件、geo 文件和 xray `config.json` 所在位置 |
| `XUI_INIT_WEB_BASE_PATH` | `/` | Web 面板的初始 URI 路径 |
| `XUI_PORT` | 已保存的 `webPort` | 仅在运行时覆盖 Web 面板监听端口（`1` 到 `65535`） |
| `XUI_DB_TYPE` | `sqlite` | 设为 `postgres` 以通过 `XUI_DB_DSN` 使用 PostgreSQL |
| `XUI_DB_DSN` | — | `XUI_DB_TYPE=postgres` 时的 PostgreSQL DSN |
| `XUI_RELAY_INTEROP_CLIENT` | — | 仅测试用：已构建的 `tools/relayinterop` 探针路径，启用 Snell/AnyTLS 与 mihomo 的互通测试 |
| `XUI_JUICITY_INTEROP_CLIENT` | — | 仅测试用：已构建的 `tools/juicityinterop` 探针路径，启用 Juicity 参考客户端互通测试 |

有效的 `XUI_PORT` 在当前进程中优先于数据库中保存的 `webPort`，
但不会改变已保存的设置。未设置、为空、只有空白、
格式错误或超出范围的值都会回退到 `webPort`；配置了无效值时
还会输出一条警告。使用 Docker 桥接网络时，发布的容器端口
必须与覆盖值一致，例如 `XUI_PORT: "8080"` 配合 `ports: ["8080:8080"]`。

## Issues

- Bug 报告和功能请求：[GitHub Issues](https://github.com/MHSanaei/3x-ui/issues)

提交 bug 之前，请附上操作系统、Go 版本、面板版本（`/panel/api/server/status` 或仪表盘页脚），以及 `x-ui/3xui.log` 中的相关片段。
