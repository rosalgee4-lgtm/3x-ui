# PWA 可安装性验证

本次改动为登录页和面板页增加了一个仅走网络（network-only）的 PWA 层。它不会缓存
面板数据、API 响应、凭据或 WebSocket 流量。

## 本地检查

安装好固定版本的 Node 和 Go 工具链之后，在仓库根目录运行以下命令：

```text
cd frontend
npm run typecheck
npm run lint
npx vitest run --project unit
npx vitest run --project components
npm run build
cd ..
go test ./...
go build ./...
```

构建出的二进制文件必须在所配置的 `webBasePath` 下提供以下路径：

- `manifest.webmanifest`
- `pwa-register.js`
- `service-worker.js`
- `icons/3x-ui-16.png`
- `icons/3x-ui-24.png`
- `icons/3x-ui-32.png`
- `icons/3x-ui-64.png`
- `icons/3x-ui-192.png`
- `icons/3x-ui-512.png`

登录页和面板页的 HTML 必须包含一个 manifest 链接和一个注册脚本，
它们的 URL 都以相同的运行时基础路径开头。manifest 必须包含
`display: "standalone"`、相对路径的 `start_url` 和 `scope`，以及全部六个图标条目。

## 线上发布检查

在替换服务器上的二进制文件之前，记录当前 x-ui 二进制文件的校验和，
并为该二进制文件和 `/etc/x-ui/x-ui.db` 创建带时间戳的副本。候选版本就位后，只重启
`x-ui` 服务。由于 x-ui 以子进程方式管理 Xray，重启可能会短暂中断 VPN 连接。

重启之后，请验证：

1. `x-ui` 处于运行状态，其 Xray 子进程也在运行。
2. 原有的面板 URL 返回的 HTML 中带有 PWA manifest 链接。
3. manifest、注册脚本、worker 以及全部六个图标都返回 `200`。
4. 登录、带认证的 API 请求、面板导航、退出登录以及面板 WebSocket 都工作正常。
5. 至少有一个 VPN 客户端能够完成一次全新的连接过程。

如果任何一项检查失败，请恢复完全相同的二进制备份，重启 x-ui 一次，
然后针对原来的构建重复上述检查。
