# frontend/CLAUDE.md

前端代理指南。完整细节：`frontend/README.md` 以及根目录的
`CONTRIBUTING.md`（"前端开发"一节，英文原名 "Working on the frontend"）。这里是简短版。

## 这是什么
React 19 + Ant Design 6 + Vite 8 + TypeScript。Vite 配置文件是
`vite.config.js`（纯 JS）。三个 bundle，每个都输出到
`internal/web/dist/` 并嵌入 Go 二进制文件：
- `index.html` — 管理面板 SPA（入口 `src/main.tsx`；react-router 挂在
  `/panel` 下，路由懒加载）。
- `login.html` — 登录 + 2FA（`src/entries/login.tsx`）。
- `subpage.html` — 公开的订阅查看页（`src/entries/subpage.tsx`）。
`@` 导入别名映射到 `src/`。

## 数据流
- 服务端状态走 TanStack Query（`src/api/`，键在 `src/api/queryKeys.ts`）；
  在 mutation 时失效。WebSocket 推送会写入缓存
  （`src/api/websocketBridge.ts`）。
- 本地 UI 状态放在页面里（`useState`）；共享关注点通过 `src/hooks/`。
  先扩展已有的 hook，再考虑新增全局状态。
- Zod（`src/schemas/`）是 xray 配置模型的唯一可信来源。
  用 `z.infer` 推导类型。Go 侧类型由 `npm run gen:zod`（`go run ./tools/openapigen`）
  镜像到 `src/generated/`——不要手工编辑该
  目录（每个文件都标有 `DO NOT EDIT`）。
- xray 领域逻辑（链接、默认值、表单<->线格式适配器）是 `src/lib/xray/` 中的纯函数。
  HTTP 请求经过 `src/utils/index.ts` 中的 `HttpUtil`。

## 规则
- 组件用 Ant Design 6；不用 Tailwind/shadcn（曾经的迁移已被回滚）。
  表单*状态*由 React Hook Form（`src/components/form/rhf/`）管理，而不是 Ant
  Design 的 `Form` store。
- 只用函数组件 + hooks；不用类组件。
- 已提交的 TS/TSX 代码中的注释：每个注释块**最多 2 行**，用在名字无法承载的
  *为什么*上（与根目录 CLAUDE.md 的规则相同）。HTML 注释没有问题。
- TS strict；oxlint 的 `typescript/no-explicit-any` 是错误级别。用 React Hook
  Form 的 `useForm` + `@/components/form/rhf` 中的 `FormField` 构建表单（用
  `FormProvider` 包裹整棵树），并用
  `rules={{ validate: rhfZodValidate(Schema.shape.field) }}` 校验每个字段——消息是经 `t()`
  解析的 Zod issue 键，绝不在 rules 中内联 `z.string()`。整表单的
  `zodResolver` 只用于提交单个 schema 的表单。AntD `<Form>` 只
  作为布局包装保留。复杂的共享配置编辑器（FinalMask / Sniffing /
  Sockopt）仍是 AntD `Form` 孤岛，在
  `src/lib/xray/forms/fields/` 中包装成 value/onChange 适配器，通过 `Controller` 绑定。
- 新增 `g.POST`/`g.GET` 路由 => 把它加入 `src/pages/api-docs/endpoints.ts`，
  然后运行 `npm run gen`。
- i18n 字符串位于 `internal/web/translation/<locale>.json`，**不在**
  `frontend/` 下，并与 Go 后端共享。新的英文键必须
  加入每一个语言文件。这里的插值使用单花括号 `{var}`，而不是
  i18next 默认的 `{{var}}`。
- 波斯语/阿拉伯语（RTL）用户是一等公民——在标签/提示中写波斯语文本时，
  把代码标识符单独放在一行。
- Vite 锁定为精确版本（不带 `^`）——升级要慎重，之后验证
  `npm run dev` **和** `npm run build`。

## 添加面板路由
1. `src/pages/<page>/<Page>.tsx`（kebab 目录名，PascalCase 组件名）。
2. 把它加入 `src/routes/panelRoutes.tsx`。路由器、侧边栏、页面
   标题和命令面板都读取这同一个列表；
   `src/test/navigation-contract.test.tsx` 让它与路由器以及
   翻译包保持一致。
只有独立 bundle（login/subpage）才需要新的 `.html` + `src/entries/*` +
`rollupOptions.input`（在 `vite.config.js` 中）+ 一个 Go controller 路由。

## 命令
- `npm run dev`（HMR 在 :5173，代理到 :2053 上的 Go 面板——先启动 Go）。
- `npm run typecheck` / `npm run lint` / `npm run test` / `npm run build`。
- `npm run gen` = `gen:zod`（Go → `src/generated/`）+ `gen:api`
  （`build-openapi.mjs` → `public/openapi.json`）。
- `npm run storybook`（工作台在 :6006）/ `npm run build-storybook`（CI
  会编译检查每个 story）。可复用的 `src/components/` 组件要有同目录的
  `<Component>.stories.tsx`，带 `tags: ['autodocs']`；通过
  `argTypes` / `parameters.docs` 字符串元数据记录 props，绝不用 JSDoc。
- `npm run build` 之后，先**重启** `go run .`（见根目录
  CLAUDE.md 中关于 XUI_DEBUG 的陷阱）再检查面板。
