<p align="center">
  <a href="https://docs.sanaei.dev">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="public/logo-dark.png" />
      <img src="public/logo-light.png" alt="3x-ui" width="180" />
    </picture>
  </a>
</p>

<h1 align="center">3x-ui 文档</h1>

<p align="center">
  <a href="https://github.com/MHSanaei/3x-ui"><b>3x-ui</b></a>
  的官方文档与产品站点——3x-ui 是一个用于管理 Xray-core 服务器的高级 Web 面板。
</p>

<p align="center">
  <a href="https://docs.sanaei.dev"><img src="https://img.shields.io/badge/docs-docs.sanaei.dev-22d3ee?style=flat-square" alt="Live site" /></a>
  <a href="https://github.com/MHSanaei/3x-ui/actions/workflows/docs-ci.yml"><img src="https://github.com/MHSanaei/3x-ui/actions/workflows/docs-ci.yml/badge.svg" alt="CI" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-GPL--3.0-blue?style=flat-square" alt="License: GPL-3.0" /></a>
  <img src="https://img.shields.io/badge/Next.js-16-black?style=flat-square&logo=next.js" alt="Next.js 16" />
  <img src="https://img.shields.io/badge/Fumadocs-16-0ea5e9?style=flat-square" alt="Fumadocs 16" />
</p>

<p align="center">
  <a href="https://docs.sanaei.dev"><b>阅读文档 →</b></a>
</p>

---

## 概述

本目录（[3x-ui](https://github.com/MHSanaei/3x-ui) monorepo 中的 `docs/`）包含
[docs.sanaei.dev](https://docs.sanaei.dev) 的源码——一个以静态为主的文档与宣传站点，基于
Next.js 上的 [Fumadocs](https://fumadocs.dev) 构建。它**没有后端、没有数据库，也没有认证**：
所有页面都是预渲染的，所有工具都完全在浏览器中运行。

## 内容概览

文档会带您从首次安装一直走到日常运维：

- **快速入门** — 安装、首次登录，以及面板的更新与卸载。
- **配置** — 面板、入站、REALITY、传输方式、客户端、订阅和分享链接。
- **运维** — 反向代理、多节点部署、出站与路由、备份/恢复、Telegram 与 Discord 机器人，以及安全。
- **参考** — 环境变量、数据库、端口与防火墙，以及 HTTP API。
- **帮助** — 故障排查、常见问题、迁移以及如何参与贡献。

## 交互式工具

站点内置了一些在浏览器中运行的辅助工具，可以帮您生成配置——**任何数据都不会离开您的浏览器**：

| 工具                         | 功能                                          |
| ---------------------------- | --------------------------------------------- |
| **REALITY Config Generator** | 生成有效的 REALITY 入站配置。                 |
| **Share Link Inspector**     | 解码并查看 `vless://` / `vmess://` 分享链接。 |
| **Install Command Builder**  | 根据您的环境拼出合适的安装命令。              |
| **Reverse Proxy Generator**  | 生成反向代理配置（Nginx / Caddy）。           |
| **Protocol Wizard**          | 根据需求挑选并配置合适的协议。                |
| **Firewall Rules Generator** | 为您的端口生成防火墙规则。                    |

## 技术栈

| 层级   | 技术                                                         |
| ------ | ------------------------------------------------------------ |
| 框架   | [Next.js 16](https://nextjs.org)（App Router）· React 19     |
| 文档   | [Fumadocs](https://fumadocs.dev)（`-ui` / `-core` / `-mdx`） |
| 样式   | [Tailwind CSS v4](https://tailwindcss.com)                   |
| 搜索   | [Orama](https://orama.com) 静态索引                          |
| 语言   | TypeScript（strict）                                         |
| 测试   | [Vitest](https://vitest.dev)，用于纯逻辑的 `lib/xray`        |
| 工具链 | pnpm · oxlint · oxfmt                                        |

## 快速开始

本项目使用 **[pnpm](https://pnpm.io)**（npm 的 lockfile 已被 gitignore）。所有命令都在
`docs/` 目录下运行：

```bash
cd docs
pnpm install
pnpm dev        # http://localhost:3000
```

常用脚本：

| 脚本             | 说明                                   |
| ---------------- | -------------------------------------- |
| `pnpm dev`       | 启动开发服务器                         |
| `pnpm build`     | 生产构建（同时进行类型检查）           |
| `pnpm typecheck` | 生成 MDX/路由类型并运行 `tsc --noEmit` |
| `pnpm lint`      | 运行 oxlint（`.oxlintrc.json`）        |
| `pnpm test`      | 运行单元测试（Vitest）                 |

完整的脚本列表和项目约定请参阅 [`CONTRIBUTING.md`](./CONTRIBUTING.md)。

## 项目结构

```
app/             # Next.js App Router：布局、首页、文档页、OG 图片、搜索、llms.txt
components/      # React 组件：交互式工具、首页各区块、MDX 绑定
content/docs/    # MDX 文档，每种语言一个文件夹（en · fa · ru · zh）
lib/             # 内容源配置、国际化、GitHub 统计数据，以及带单元测试的 lib/xray 逻辑
public/          # 静态资源：logo、favicon、openapi.json、CNAME
scripts/         # 构建期脚本（生成 API 参考）
source.config.ts # Fumadocs MDX 模式与集合配置
next.config.mjs  # Next.js 配置（控制是否静态导出）
proxy.ts         # 国际化中间件
```

## 国际化

文档以**英文**撰写。波斯语（`fa`，从右到左）、俄语（`ru`）和中文（`zh`）语言版本已接入；
尚未翻译的页面会回退到英文，因此不会出现 404。英文 URL 不带前缀，其他语言位于 `/fa`、`/ru`、`/zh` 之下。

## 部署

站点可以构建为两种目标：

- **Vercel / Node** — `pnpm build`（静态搜索索引 + 预渲染的 OG 图片）。
- **GitHub Pages（静态导出）** — `DEPLOY_TARGET=static pnpm build` → `out/`。

## 参与贡献

欢迎贡献！环境搭建、脚本和项目约定请见
[`CONTRIBUTING.md`](./CONTRIBUTING.md)。

## 许可证

本项目以 [GPL-3.0](./LICENSE) 许可证发布。
