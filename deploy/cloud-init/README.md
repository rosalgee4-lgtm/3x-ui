# 通过 cloud-init 部署 3x-ui

一个单独的 [`cloud-init.yaml`](cloud-init.yaml) user-data 文件，可以在全新的 Ubuntu/Debian 虚拟机上
以非交互方式安装 3x-ui，并为**每个实例生成唯一的随机凭据**。它适用于任何支持 cloud-init 的平台。

## 工作原理

1. 虚拟机以原版 Ubuntu/Debian 云镜像启动。
2. cloud-init 写入并运行 `/opt/xui-bootstrap.sh`，该脚本导出
   `XUI_NONINTERACTIVE=1`，并把项目的 `install.sh` 通过管道交给 `bash` 执行。
3. `install.sh` 全程**零提示**地完成安装，对于您没有固定的凭据，
   一律选择安全的随机值。
4. 生成的凭据会写入 `/etc/x-ui/install-result.env`
   （权限 600），同时输出到**串行控制台**，并追加到 `/etc/motd`。

启动后可以通过以下任一方式获取凭据：

```bash
sudo cat /etc/x-ui/install-result.env     # 通过 SSH
```

……或者读取云服务商的**串行控制台**输出（在还无法 SSH 登录时很方便）。

## 自定义

编辑 [`cloud-init.yaml`](cloud-init.yaml) 中 `write_files` 块里的 `export XUI_*` 行。
所有参数都是可选的；未设置 ⇒ 使用随机/安全的默认值。

| 环境变量 | 默认值 | 含义 |
| --- | --- | --- |
| `XUI_SSL_MODE` | `none` | `none`（纯 HTTP）、`ip`（Let's Encrypt IP 证书）、`domain` |
| `XUI_USERNAME` | 随机 | 管理员用户名 |
| `XUI_PASSWORD` | 随机 | 管理员密码 |
| `XUI_PANEL_PORT` | 随机高位端口 | 面板监听端口 |
| `XUI_WEB_BASE_PATH` | 随机 | 面板基础路径（隐藏面板 URL） |
| `XUI_DOMAIN` | — | `XUI_SSL_MODE=domain` 时必填 |
| `XUI_ACME_EMAIL` | — | Let's Encrypt 账户邮箱（domain 模式） |
| `XUI_DB_TYPE` / `XUI_DB_DSN` | `sqlite` | 设为 `postgres` 并提供 DSN 即可使用 PostgreSQL |

> **TLS 提示：** `none` 模式会在一个随机高位端口上以纯 HTTP 提供面板——
> 放在反向代理或 SSH 隧道之后没有问题，但在把面板公开暴露之前，请先在它前面加上 TLS。
> `domain` 模式要求有一条指向该主机的公网 DNS A 记录，并且安装时 80 端口可以访问。

## 各云服务商的用法

- **Hetzner Cloud** — *Create Server → Cloud config*：粘贴该文件。或使用 CLI：
  `hcloud server create --image ubuntu-24.04 --user-data-from-file cloud-init.yaml ...`
- **AWS EC2** — *Advanced details → User data*：粘贴该文件。或
  `aws ec2 run-instances --user-data file://cloud-init.yaml ...`
- **DigitalOcean** — *Create Droplet → Advanced options → Add Initialization
  scripts (user data)*：粘贴该文件。或 `doctl compute droplet create --user-data-file cloud-init.yaml ...`
- **Vultr** — *Deploy → Additional Features → Cloud-Init User-Data*：粘贴该文件。
- **Google Cloud (GCE)** — `gcloud compute instances create xui \
  --image-family ubuntu-2404-lts-amd64 --image-project ubuntu-os-cloud \
  --metadata-from-file user-data=cloud-init.yaml`
- **Azure** — `az vm create --image Ubuntu2404 --custom-data cloud-init.yaml ...`
- **Oracle Cloud (OCI)** — *Create Instance → Show advanced options →
  Management → Cloud-init script*：粘贴（或以 base64 上传）该文件。

## 部署前先验证

```bash
cloud-init schema --config-file deploy/cloud-init/cloud-init.yaml
```
