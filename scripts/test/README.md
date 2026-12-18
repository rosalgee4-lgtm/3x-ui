# IP 证书回归测试

在仓库根目录下用 Bash 运行。测试套件只使用临时文件，模拟 ACME 订单和服务命令，
并用本地 CA 生成证书测试数据。它从不向 CA 申请证书，也不会执行完整的安装脚本。

```bash
bash -n install.sh
bash -n x-ui.sh
bash scripts/sync-ip-ssl-helpers.sh --check
bash scripts/test/ip-ssl-test.sh
bash scripts/test/ip-ssl-entrypoint-test.sh
IP_SSL_LINUX_TEST=1 bash scripts/test/ip-ssl-listener-test.sh
bash scripts/test/ip-ssl-certificate-test.sh
```

Linux 集成测试需要 `socat`、`curl`、`flock`、`openssl`（1.1.1 及以上）和标准 coreutils。
监听测试会在回环地址上绑定非特权的随机端口。它们需要 IPv6 回环接口，但不需要公网
IPv6 地址、root 权限，也不需要可用的外部回显服务。请在 Debian/Ubuntu 和 AlmaLinux/RHEL
上运行同样的命令；如果本机缺少测试依赖，请在一次性容器中安装。

这些测试覆盖：真实嵌入的安装脚本/菜单函数、地址发现与用户确认、无人值守时的覆盖配置、
两种套接字协议族、证书中实际的 IP SAN 类型与匹配的私钥、申请和安装失败、恢复失败、
中断、共享路径加锁、被拒绝的自动续期，以及持久化的续期执行脚本。软件包安装、ACME
订单以及面板/服务操作都在命令边界处被模拟。

单独检查未修改的上游 acme.sh 监听实现：

```bash
curl -fsSLo /tmp/acme-3.1.5.sh https://raw.githubusercontent.com/acmesh-official/acme.sh/3.1.5/acme.sh
bash scripts/test/ip-ssl-acme-listener-test.sh /tmp/acme-3.1.5.sh 28085
curl -fsSLo /tmp/acme-3.1.6.sh https://raw.githubusercontent.com/acmesh-official/acme.sh/3.1.6/acme.sh
bash scripts/test/ip-ssl-acme-listener-test.sh /tmp/acme-3.1.6.sh 28085
bash scripts/test/ip-ssl-acme-lifecycle-test.sh /tmp/acme-3.1.5.sh /tmp/acme-3.1.6.sh
```

监听测试会调用上游的分发逻辑，用 `curl -4` 和 `curl -6` 发送相互独立的回环 HTTP 请求，
用 `ss` 打印套接字，然后停止监听。它不会发起 ACME 订单，也不会改动已安装的客户端。
请在安装了 `iproute2`/`iproute` 的一次性 Linux 环境中运行。条件允许时，请分别在
`net.ipv6.bindv6only=0` 和 `1` 两种容器配置下测试。

生命周期测试会运行原版的 `--installcert`，以及原版 `--renew` 的重试路径。它复现了上游
重载失败时覆盖线上文件的问题，然后用隔离的 ACME 状态、测试证书且不向 CA 发请求的方式，
检查 x-ui 续期执行脚本在同样情况下的行为。CI 按提交获取这两个上游版本，并把该测试与
生命周期和并发回归测试一起运行。

回环测试通过并不代表公网可达。真实的 CA 验证、外部 80 端口转发、云服务商防火墙，
以及部署后服务器上 cron 的定时执行，都需要另行在部署环境中测试。

编辑 `scripts/lib/ip-ssl.sh` 之后，运行 `bash scripts/sync-ip-ssl-helpers.sh`
刷新两个独立脚本。CI 会检查嵌入的辅助函数与规范源文件是否一致。
