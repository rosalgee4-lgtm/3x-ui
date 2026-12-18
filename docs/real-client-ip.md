# 获取真实客户端 IP

当 Xray 入站位于某个中间层之后——例如 Cloudflare 这样的 CDN、L4 隧道/中继，或者另一个面板——
Xray 看到的 IP 是**中间层**的地址，而不是访问者的地址。
面板的在线/IP 视图中显示的就是这个中间层 IP，按客户端的 **IP 限制**也以它计数，
因此在代理之后这两项功能都会失效。

Xray-core 可以恢复真实的访问者 IP。3x-ui 在入站表单中提供了这两种机制，
并把恢复出的 IP 送入驱动 IP 限制、在线列表和多节点同步的同一条处理流程——
因此只要设置好，下游的一切都会自动正常工作。

## 在哪里设置

打开一个入站 → **传输 / 流设置（Stream Settings）** → 启用 **Sockopt** → 使用
**真实客户端 IP** 预设选择器：

| 预设                           | 作用                                                         | 适用场景                                                                |
| ------------------------------ | ------------------------------------------------------------ | ----------------------------------------------------------------------- |
| **关闭 / 直连**                | 清空两个字段。                                               | 客户端可直接访问的入站。                                                |
| **Cloudflare CDN**             | 设置 `sockopt.trustedXForwardedFor = ["CF-Connecting-IP"]`。 | 位于 Cloudflare CDN（橙色云朵）之后的 WebSocket / HTTPUpgrade / XHTTP。 |
| **L4 中继 / Spectrum (PROXY)** | 设置 `acceptProxyProtocol = true`。                          | 前面有 L4 隧道/中继，或使用 Cloudflare **Spectrum**。                   |

原始的 `Proxy Protocol` 开关和 `可信 X-Forwarded-For` 列表仍显示在预设选择器下方，
供手动/高级调整——预设只是替您填好它们。

## 场景 1 — Cloudflare CDN

Cloudflare 的 CDN（橙色云朵）会在 `CF-Connecting-IP` 请求头中转发访问者的 IP。
当传输方式为 **WebSocket**、**HTTPUpgrade** 或 **XHTTP**，且该请求头名称列在
`sockopt.trustedXForwardedFor` 中时，Xray 就会读取它。

```json
"streamSettings": {
  "network": "ws",
  "sockopt": { "trustedXForwardedFor": ["CF-Connecting-IP"] }
}
```

选择 **Cloudflare CDN** 预设即可。如果其他上游使用 `X-Real-IP`、`True-Client-IP` 或 `X-Client-IP`，
也可以把它们加入列表。

> 这与 Cloudflare Spectrum **不是**一回事。免费/CDN 套餐转发的是 HTTP 请求头——请使用本场景。
> Spectrum（一个 TCP/L4 产品）可以发送 PROXY protocol——请使用场景 2。

## 场景 2 — L4 隧道 / 中继或 Cloudflare Spectrum（PROXY protocol）

对于 TCP 层的前置（HAProxy、gost、nginx `stream`、Xray dokodemo-door 中继或 Cloudflare
Spectrum），真实 IP 携带在 **PROXY protocol** 头中。请启用
`acceptProxyProtocol`，并确保**上游会发送 PROXY protocol**——否则连接会失败。

```json
"streamSettings": {
  "network": "tcp",
  "sockopt": { "acceptProxyProtocol": true }
}
```

选择 **L4 中继 / Spectrum (PROXY)** 预设即可。适用于 TCP/RAW、WebSocket、HTTPUpgrade、gRPC
和 XHTTP；**不**适用于 mKCP。前置必须配置为发送该头部，例如：

- **HAProxy**：`server backend 127.0.0.1:443 send-proxy`（或 `send-proxy-v2`）。
- **nginx**（`stream {}` 块）：在 `server` 上设置 `proxy_protocol on;`，并在上游一侧
  连接 Xray 的 `server` 中设置 `proxy_protocol on;`。

## 传输方式支持矩阵

| 机制                             | TCP/RAW | mKCP | WebSocket | gRPC | HTTPUpgrade | XHTTP |
| -------------------------------- | :-----: | :--: | :-------: | :--: | :---------: | :---: |
| `trustedXForwardedFor`（请求头） |    –    |  –   |    ✅     |  –   |     ✅      |  ✅   |
| `acceptProxyProtocol`（PROXY）   |   ✅    |  –   |    ✅     |  ✅  |     ✅      |  ✅   |

当您选择的预设无法被当前传输方式支持时，表单会显示警告。

> **二选一，不要同时使用。** `acceptProxyProtocol` 和 `trustedXForwardedFor` 相互独立——
> 前者从 L4 PROXY 头读取真实 IP，后者从 HTTP 请求头读取。在
> WebSocket / HTTPUpgrade / XHTTP 上，xray 会**最后**才应用 HTTP 请求头，因此一个残留的
> `trustedXForwardedFor` 会覆盖（并破坏）PROXY protocol 配置。预设之间互斥，
> 会替您清空另一个字段；只有在确定上游链路需要时，才手动混用两者。

## 多节点

无需额外配置。入站的 `streamSettings`（包括这些 sockopt 字段）会原样推送到子节点，
因此节点上的 Xray 会记录真实 IP，父面板大约每 10 秒拉取一次各节点的按客户端 IP。
真实的访问者 IP 会自动显示在父面板上。

上报内容会保留每个地址在 30 分钟保留窗口内的最新时间戳。
扁平 IP 数据和按节点 IP 数据都使用稳定的按时间戳升序排列，时间戳相同时按 IP 文本排序，
因此等价的上报会保持字节完全一致，从而跳过多余的写入。扁平行的合并使用
比较并交换（compare-and-set）重试来保留并发的观测结果；推进时间戳仍算作真正的变更。
GUID 归属与扁平并集保持分离。

## 安全提示

`acceptProxyProtocol` 和 `trustedXForwardedFor` 都**仅在服务端生效**——它们会从订阅输出中被剔除，
因此永远不会下发到客户端。只有当入站确实位于一个会设置该请求头的可信代理之后时，才启用
`trustedXForwardedFor`；否则客户端可以伪造该请求头，冒充任意来源 IP。

## 验证

1. 设置预设并保存入站。
2. 查看生成的 Xray 配置，确认 `streamSettings.sockopt` 中带有预期的字段
   （`trustedXForwardedFor` 或 `acceptProxyProtocol`）。
3. 通过中间层连接，然后在面板中打开该客户端的 IP / 在线视图——
   它应显示真实的访问者 IP，而不是 CDN/中继的地址。
