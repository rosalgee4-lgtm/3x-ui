# 在 Hetzner Cloud 上部署 3x-ui

Hetzner Cloud **没有**像 AWS 那样的第三方镜像市场。
请通过 **cloud-init** 交付 3x-ui：每个实例都以非交互方式安装，并
生成每个实例唯一的凭据（没有 `admin/admin`，也没有共享密钥）。

## cloud-init（无需构建镜像）

使用 [`../../cloud-init/`](../../cloud-init/) 中的通用 user-data。它以非交互方式安装
3x-ui，并生成每个实例唯一的凭据。

Web 控制台：**Create Server → Cloud config** → 粘贴
[`deploy/cloud-init/cloud-init.yaml`](../../cloud-init/cloud-init.yaml)。

CLI：

```bash
hcloud server create \
  --name xui-1 \
  --type cx22 \
  --image ubuntu-24.04 \
  --user-data-from-file deploy/cloud-init/cloud-init.yaml
```

启动后，获取生成的凭据：

```bash
ssh root@<server-ip> 'cat /etc/x-ui/install-result.env'
```

## “应用”式上架

Hetzner 精选的应用位于社区仓库
[`github.com/hetznercloud/apps`](https://github.com/hetznercloud/apps)：每个应用
本质上是一份带文档的 cloud-init 配置加上元数据。若要提议把 3x-ui 作为
Hetzner 应用上架，请按照该仓库的贡献方式进行，并以
[`deploy/cloud-init/cloud-init.yaml`](../../cloud-init/cloud-init.yaml) 作为该应用 cloud-config 的基础。
