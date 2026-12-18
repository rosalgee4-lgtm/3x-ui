# 云端部署（无人值守安装）

通过无人值守安装交付 3x-ui 面板的工具集，**每个实例的凭据都在首次启动时生成**
（绝不会是 `admin/admin`，也绝不会共用会话密钥）。支持 amd64 和 arm64。

| 路径 | 内容 | 适用场景 |
| --- | --- | --- |
| [`cloud-init/`](cloud-init/) | 通用的 cloud-init user-data（无人值守运行 `install.sh`） | 任意云平台，无需构建镜像 |
| [`marketplace/hetzner/`](marketplace/hetzner/) | Hetzner Cloud 说明 | 在 Hetzner 上部署 |
| [`test/`](test/) | 容器冒烟测试 | 验证安装流程 |

## 工作原理

当设置了 `XUI_NONINTERACTIVE=1` 或标准输入不是 TTY 时，`install.sh` 会以无人值守方式运行。
每个实例都会自行安装并配置随机凭据。详见
[`cloud-init/README.md`](cloud-init/README.md)。

## 无人值守安装参数

在非交互模式下，`install.sh` 会读取以下环境变量（均为可选；未设置 ⇒
使用安全的随机值 / 默认值）：

`XUI_USERNAME`、`XUI_PASSWORD`、`XUI_PANEL_PORT`、`XUI_WEB_BASE_PATH`、
`XUI_SSL_MODE`（`none`|`ip`|`domain`，默认 `none`）、`XUI_DOMAIN`、
`XUI_ACME_EMAIL`、`XUI_ACME_HTTP_PORT`（ACME HTTP-01 监听端口，默认 `80`）、
`XUI_SSL_IPV6`（要加入 `ip` 模式证书的、显式指定的公网 IPv6 地址）、
`XUI_SERVER_IP`（自动检测失败时，用于显示访问 URL 的备用 IP）、
`XUI_DB_TYPE`（`sqlite`|`postgres`）、`XUI_DB_DSN`。

生成的凭据会写入 `/etc/x-ui/install-result.env`（权限 600）。

### IP 证书中的 IPv6

无人值守安装永远不会自动发现或加入 IPv6，除非您通过 `XUI_SSL_IPV6` 显式指定
一个公网 IPv6 地址。未设置或为空即表示仅使用 IPv4；
`auto`、子网（`/64`）、zone ID（`%eth0`）以及格式错误或非公网的地址都会被拒绝。
无效的显式值会让 SSL 设置在停止面板或申请证书之前就失败；安装本身则会继续，以纯 HTTP 方式提供服务。

交互式安装会发现本机分配的全局 IPv6 地址，并提供确认、编号选择、手动输入或跳过等选项。
稳定地址优先于临时隐私地址；如果可以确定，默认路由所使用的源地址会被标注出来。
路由前缀（routed prefix）不是可用于证书的地址。

双栈证书签发需要 acme.sh **3.1.5+**、socat，以及本机可正常工作的 IPv4 和
IPv6 监听。安装程序会在所选监听端口上检查两种地址族，
并同时传入两个监听参数，使 acme.sh 在续期时保存它们。外部的 **80 端口必须能通过这两个地址到达该监听器**，
即使 `XUI_ACME_HTTP_PORT` 选择了另一个内部端口也是如此。本地探测无法验证
服务商的防火墙或外部转发；CA 会逐一验证每个 IP SAN。
失败时绝不会悄悄丢弃已配置的 IPv6，也不会删除之前的证书。
