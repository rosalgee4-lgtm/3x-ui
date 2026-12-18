# Xray DNS 预设与泄露说明

面板的 DNS 预设菜单支持 Xray 内置 DNS 配置所接受的普通 DNS、DoH 和 DoQ 服务器条目。以下说明遵循 Xray 文档中关于 DNS 服务器地址格式的描述：<https://xtls.github.io/en/config/dns.html>。

- 普通 DNS 使用 UDP/53，除非使用了 local 模式的 scheme，否则会经过路由。它在服务器的网络路径上很容易被观察到。
- DoH 使用 `https://.../dns-query`，会经过 Xray 路由。
- DoQ 在 Xray 中使用 `quic+local://...`。local 模式会绕过 Xray 路由，直接通过 Freedom 连接，这可以避免 DNS 路由回环，但可能会从服务器 IP 暴露解析器流量。
- Xray DNS 没有直接的 DoT URL scheme。请使用 DoH/DoQ；如果必须使用 DoT，请在此 DNS 配置之外对 DNS-over-TCP/TLS 进行封装。

容易导致泄露的设置：

- `localhost` 使用主机的解析器，不受 Xray 控制。
- `tcp+local://`、`https+local://` 和 `quic+local://` 按设计就会绕过 Xray 路由。
- 在 local 模式下，解析器的域名可能需要依赖系统 DNS 来解析，除非在 `hosts` 中固定。
- `disableFallback: false` 或 `enableParallelQuery: true` 可能会查询回落服务器，从而把域名暴露给不止一个服务商。
- `clientIp` 会把 EDNS Client Subnet 数据发送给上游。
- 普通的 IP/UDP DNS 预设不加密。

对隐私敏感的部署，建议通过经路由的出站使用 DoH，为解析器的主机名添加 `hosts` 固定解析，在不需要回落时设置 `disableFallback` 或 `skipFallback`，并将 `clientIp` 留空。
