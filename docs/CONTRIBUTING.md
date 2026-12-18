# 为 3x-ui-docs 做贡献

感谢您帮助改进 3x-ui 的文档与产品站点！

## 前置条件

本项目使用 **[pnpm](https://pnpm.io)**（不要用 npm——`package-lock.json` 已被
gitignore）。安装依赖并启动开发服务器：

```bash
pnpm install
pnpm dev        # http://localhost:3000
```

## 脚本

| 脚本             | 说明                                         |
| ---------------- | -------------------------------------------- |
| `pnpm dev`       | 启动开发服务器                               |
| `pnpm build`     | 生产构建                                     |
| `pnpm start`     | 运行生产构建                                 |
| `pnpm typecheck` | 生成 MDX/路由类型并运行 `tsc --noEmit`       |
| `pnpm lint`      | oxlint（`.oxlintrc.json`）                   |
| `pnpm format`    | 使用 oxfmt 格式化（`.oxfmtrc.json`）         |
| `pnpm test`      | 为 `lib/xray/*` 纯逻辑运行单元测试（Vitest） |
| `pnpm gen:api`   | 根据 `public/openapi.json` 生成 API 参考     |

在提交 pull request 之前，请运行 `pnpm typecheck`、`pnpm lint`、`pnpm format:check` 和
`pnpm test`——CI 会在每个 PR 上运行完全相同的检查。

## 许可证

提交贡献即表示您同意您的贡献以本项目的 [GPL-3.0](./LICENSE) 许可证授权。
