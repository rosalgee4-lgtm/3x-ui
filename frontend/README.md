# 3x-ui 前端

React 19 + Ant Design 6 + TypeScript + Vite 8。三个 SPA bundle——
`index.html`（管理面板 SPA，所有 `/panel/*` 路由）、`login.html`
（登录 + 2FA）和 `subpage.html`（公开的订阅查看页）。三者
都构建到 `../internal/web/dist/`，并通过 `embed.FS` 嵌入 Go 二进制文件。

状态分为三部分：本地 `useState`、用于服务端状态的 TanStack Query，
以及 `useTheme` / `useWebSocket` context。表单校验、
API 解析和 xray 配置模型都经过同一棵
共享的 Zod schema 树（见 [Schemas](#schemas)）。

## 开发

```sh
npm install
npm run dev
```

Vite 在 `http://localhost:5173/` 上提供服务。API 调用和 `/panel/*`
路由代理到 `http://localhost:2053/` 上的 Go 面板，所以先启动
Go 面板（`go run main.go`），再启动 Vite。代理会
自动把 `/panel`、`/panel/settings`、`/panel/inbounds`、
`/panel/xray` 改写到对应的、由 Vite 提供的 HTML，这样侧边栏中
与生产环境一致的链接无需绕道 Go 也能工作。

## 脚本

| 命令 | 作用 |
|---|---|
| `npm run dev` | Vite 开发服务器，带到 Go 的 API + WS 代理 |
| `npm run build` | 重新生成 OpenAPI 规范，然后构建到 `../internal/web/dist/` |
| `npm run preview` | 在本地提供构建好的 bundle |
| `npm run typecheck` | `tsc --noEmit`（严格模式，不输出文件） |
| `npm run lint` | 对 `src/` + `tools/` 运行 oxlint（`.oxlintrc.json`） |
| `npm run lint:deprecated` | 类型感知地扫描带 JSDoc `@deprecated` 的 API（按需运行） |
| `npm run format` | oxfmt（`.oxfmtrc.json`）——原地重写 `src/` + `tools/` |
| `npm run format:check` | 以检查模式运行 oxfmt（不写文件） |
| `npm run test` | Vitest 单次运行（schema fixtures、链接解析器等） |
| `npm run test:watch` | Vitest 监视模式 |
| `npm run storybook` | Storybook 开发服务器，监听 `:6006`（组件工作台 + autodocs） |
| `npm run build-storybook` | Storybook 静态构建——CI 会编译检查每个 story |
| `npm run gen:api` | 从 `pages/api-docs/endpoints.ts` 构建 `public/openapi.json` |
| `npm run gen:zod` | 运行 Go 侧的 openapigen 工具 → `src/generated/{zod,types,schemas,examples}.ts` |

CI 对每个 PR 运行 `typecheck`、`lint`、`format:check`、`test`、`build` 和
`build-storybook`（见 `../.github/workflows/ci.yml`）。

### 入站表单无障碍验证

`npm test` 包含真实的入站表单和原生 select 的回归 fixtures。
`npm run build-storybook` 之后，用
`npx vite preview --outDir storybook-static --host 127.0.0.1 --port 6006` 提供构建好的 stories，并在
另一个终端运行 `node tools/check-inbound-keyboard.mjs`。CI 也会运行这项
检查。它使用真实的 Chromium Tab/Arrow/Enter 输入，在无障碍树中检查原生
select 的选中值，捕获创建/编辑请求，并验证焦点
被限制在对话框内以及关闭后焦点的返回。它的 HTTP 边界是桩；后端配置
生成和服务器端校验不受影响。

移动端视口模拟和无障碍树检查并不能证明与 TalkBack
或 NVDA 兼容。在真实的 Android TalkBack/Chrome 和 Windows NVDA 上：

1. 打开 Add Inbound，浏览 Protocol，打开原生选择器，选择 Shadowsocks，
   确认控件读出了选中的值。取消另一个选择器，
   确认值和焦点保持不变。
2. 访问 Protocol，选择一种加密方式，然后进入 Stream；依次选择 RAW、
   WebSocket、gRPC 和 XHTTP，验证相关字段及其标签。
3. 检查 Security 的 None/TLS/REALITY 单选按钮；尝试证书/uTLS 选择、
   ALPN 多选、可搜索的节点/回落字段、清空以及自定义标签。
4. 在另一个标签页中触发自定义分享地址的校验错误。确认
   表单会显示/聚焦到该字段并读出其提示/错误。修正后保存。
5. 编辑该入站，确认 Protocol 仍处于禁用状态，保存一次传输方式的改动，
   并用键盘和触摸浏览关闭/重新打开。焦点必须回到
   打开对话框的控件上，Tab/Shift+Tab 必须停留在打开的对话框内。

### 一次性任务：扫描已弃用的 API

运行此命令，扫描代码库中对标有
JSDoc `@deprecated` 标签的 API 的使用（AntD 属性改名、Zod 改名、
已移除的 Web API 等）：

```sh
npm run lint:deprecated
```

它是 oxlint 的类型感知模式（`oxlint-tsgolint`，驱动
TypeScript 7 的 `typescript-go` 检查器），只启用 `no-deprecated` 规则；它
没有接入 `npm run lint`，因为带类型的 lint 需要一次完整的
类型检查。

## 生产构建

```sh
npm run build
```

输出到 `../internal/web/dist/`（HTML 在根目录，带哈希的 JS/CSS 在
`assets/` 下）。`manualChunks` 把 AntD、图标、codemirror 和
react-query 拆分成独立的 vendor bundle，以保持每个页面的
初始 JS 较小。Go 二进制文件在编译时嵌入此目录，
由 `internal/web/controller/dist.go` 提供各页面的 HTML。

### PWA 模式

登录页和面板页提供一个最小化的、只走网络的渐进式 Web 应用（PWA）。
manifest、service worker、注册脚本和图标随前端一起嵌入，
并在运行时的 `webBasePath` 下提供。该 service worker
不使用 Cache Storage，不拦截请求，也不提供
离线访问；面板认证、API 调用和 WebSocket 流量仍是
普通的网络请求。

## 目录结构

```
frontend/
├── index.html, login.html, subpage.html  # 3 个 Vite 入口
├── tsconfig.json
├── .oxlintrc.json                        # oxlint 配置（取代 ESLint flat config）
├── .oxfmtrc.json                         # oxfmt 配置（与 Prettier 兼容的设置）
├── tools/oxlint/
│   └── input-number-guard.mjs            # oxlint JS 插件：#6121/#6127 的
│                                         #   InputNumber 清空防护（oxlint 没有
│                                         #   no-restricted-syntax）
├── vitest.config.ts
├── vite.config.js
├── .storybook/                           # Storybook 配置（main.ts、preview.tsx）
├── scripts/
│   └── build-openapi.mjs                 # endpoints.ts → openapi.json
└── src/
    ├── entries/         # 各页面的启动文件（createRoot + render）
    ├── main.tsx         # 管理 SPA（index.html）的共享根组件
    ├── routes.tsx       # 挂在 /panel/ 下的 react-router 路由
    ├── pages/           # 每个路由一个目录，含页面组件 + 辅助代码
    │   ├── index/, login/, inbounds/, clients/, xray/, nodes/,
    │   ├── settings/, api-docs/, sub/
    ├── layouts/         # AdminLayout（侧边栏 + 顶栏 + outlet）
    ├── components/      # 跨页面的 React 组件（+ 同目录的 *.stories.tsx）
    ├── hooks/           # useClients、useTheme、useWebSocket 等
    ├── api/             # fetch 客户端 + CSRF 处理、TanStack Query 桥接、
    │                    #   WebSocket 客户端 + queryClient.ts
    ├── i18n/            # react-i18next 初始化（语言文件在 internal/web/translation/）
    ├── lib/xray/        # 纯函数：链接生成、默认值、
    │                    #   表单 ⇄ 线格式适配器、协议能力
    ├── schemas/         # Zod 唯一可信来源（见下文 "Schemas"）
    ├── generated/       # 由 Go 代码生成的 zod + ts 类型
    │                    #   （不要手工编辑——由 gen:zod 重新生成）
    ├── models/          # 仍在迁移中的少量旧类型
    │                    #   （DBInbound、Status、AllSetting）
    ├── styles/          # 共享 CSS 模块
    ├── test/            # Vitest 测试 + golden fixtures
    │   ├── *.test.ts
    │   ├── __snapshots__/
    │   └── golden/fixtures/  # 每个（协议 × 传输 × 安全）组合一个 JSON
    └── utils/           # HttpUtil、ClipboardManager、SizeFormatter 等
```

## Schemas

`src/schemas/` 是 xray
配置模型的唯一可信来源。每个 API 响应都经过它解析，
每个表单字段都按它校验，TypeScript 类型
通过 `z.infer<typeof X>` 推导——绝不手写。

```
schemas/
├── primitives/      # 原子级可复用 schema（port、protocol、sniffing 等）
├── api/             # 后端响应结构（例如 SlimInboundSchema）
├── forms/           # 面向用户的表单结构（比 api/ 更窄）
├── protocols/
│   ├── inbound/     # 各协议的设置（vmess、vless、trojan 等）
│   ├── outbound/
│   ├── stream/      # 网络传输（tcp、ws、grpc、xhttp、kcp 等）
│   └── security/    # TLS、Reality、none
├── client.ts, dns.ts, routing.ts, setting.ts, status.ts, xray.ts
└── _envelope.ts     # 通用的 `Msg<T>` 信封包装
```

模式：

- 多态数据使用**可辨识联合**——入站的 `settings`
  是 `z.discriminatedUnion('protocol', […])`，stream 和
  security 同理。
- **三层校验**，互不重叠：
  - API 边界：在 TanStack
    Query 的 `queryFn` 中调用 `parseMsg(msg, schema, ctx)`——不匹配时发出警告并返回载荷；传入
    `{ strict: true }` 则改为抛出异常
  - 表单输入：每个 `FormField` 上的 `rules={{ validate: rhfZodValidate(schema.shape.field) }}`
    ——阻止提交 + 按字段显示内联错误
  - 线上请求：在 `mutationFn` 中调用 `Schema.parse(payload)`——抛出异常，
    因为这里出现格式错误的载荷一定是开发者的 bug
- 生产 schema 中**不允许 `.loose()` 或 `[key: string]: any`**。
  `typescript/no-explicit-any: error` 由 oxlint 强制执行。

## 表单模式（模式 A）

所有非简单的弹窗都使用这同一种模式——React Hook Form 管理
状态，AntD 的 `<Form>` 只负责布局：

```tsx
const form = useForm<InboundFormValues>({ defaultValues: initialValues });

const onSubmit = (values: InboundFormValues) => createInbound.mutateAsync(values);

<FormProvider {...form}>
  <Form layout="vertical" onFinish={form.handleSubmit(onSubmit)}>
    <FormField
      name="port"
      label={t('pages.inbounds.port')}
      rules={{ validate: rhfZodValidate(InboundFormSchema.shape.port) }}
    >
      <InputNumber min={1} max={65535} />
    </FormField>
  </Form>
</FormProvider>
```

`FormField`（来自 `@/components/form/rhf`）把 React Hook Form 的
`Controller` 桥接到 AntD 输入控件，并把字段错误渲染为帮助文本。
不要在提交时用 `safeParse` 处理，不要用 `useRef<any>` 引用
表单，不要在 rules 中内联 `z.string().min(1)`。条件
字段使用 `<Form.Item dependencies={...} shouldUpdate>` 配合
嵌套的协议 schema。

## 测试

Vitest 运行 `src/test/` 下的所有测试。schema 有 **golden
fixture 测试套件**——每个 `(protocol × network × security)`
组合一个 JSON，依次经过 `schema.parse` → 链接生成器
→ 快照的往返。有意改动后重新生成快照：

```sh
npx vitest run -u
```

fixtures 位于 `src/test/golden/fixtures/`，通过
`import.meta.glob` 自动发现。

## Storybook

`src/components/` 中的可复用组件在
**Storybook**（`@storybook/react-vite`）中开发并记录文档。它是组件工作台，不是
随面板发布的一部分——这里的任何东西都不会嵌入 Go 二进制文件。构建好的
Storybook 由 `.github/workflows/docs-deploy.yml` 随文档站点一起发布到
[docs.sanaei.dev/storybook](https://docs.sanaei.dev/storybook/)。

```sh
npm run storybook        # 开发服务器，地址 http://localhost:6006
npm run build-storybook  # 静态构建；CI 运行它来编译检查每个 story
```

插件：`@storybook/addon-docs` 为每个组件渲染一个 autodocs 页面，
`@storybook/addon-a11y` 在画布中标出无障碍问题，
`@storybook/addon-vitest` 在 `npm run test` 下把每个 story 作为无头浏览器测试运行
（Playwright/Chromium——在本地先运行一次 `npx playwright install chromium`）。
`.storybook/preview.tsx` 中的装饰器用 AntD
`ConfigProvider` 包裹每个 story，并在工具栏中添加亮色/暗色主题切换。

story 的约定：

- 与组件放在同一目录，命名为 `<Component>.stories.tsx`。
- 设置 `tags: ['autodocs']`，以便生成文档页面。
- 通过 story 元数据而不是 JSDoc 记录 props（仓库禁止 `//` 注释）：
  组件概述写在 `parameters.docs.description.component`，每个 prop 的说明
  写在 `argTypes[prop].description`。`satisfies Meta<typeof Component>` 让
  元数据也经过类型检查。

## 添加新页面

大多数新路由都通过 `routes.tsx` 放在管理 SPA（`index.html`）中
——不需要新的 HTML 或 Vite 入口。

1. 在 `src/pages/<page>/` 下添加页面组件。
2. 在 `src/routes.tsx` 的 `/panel/...` 树下注册它。
3. 如果需要一个全新的顶层 bundle（类似登录页的独立
   页面），在 `frontend/<page>.html` 添加 HTML，在
   `src/entries/<page>.tsx` 添加入口，并在 `vite.config.js` 的
   `rollupOptions.input` 中注册。然后添加调用
   `serveDistPage(c, "<page>.html")` 的 Go controller 代码。
