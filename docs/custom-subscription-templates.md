# 3x-ui 自定义订阅模板

3x-ui 可以使用您自己的自定义 HTML 模板来渲染用户的订阅页面。

## 如何使用自定义模板

1. 打开 3x-ui 面板设置。
2. 在 **设置 → 订阅 → 信息** 中找到 **订阅主题目录**（Sub Theme Directory）字段。
3. 填入存放模板的文件夹的绝对路径（例如 `/etc/3x-ui/sub_templates/my-theme/`）。
4. 保存设置。

> **注意：** 3x-ui 默认不附带任何模板。请在服务器上任意位置创建您自己的模板文件夹，
> 在其中放入 `index.html`（或 `sub.html`），然后把 **订阅主题目录** 指向该绝对路径。
> 将该字段留空即使用内置的默认页面。

## 创建模板

自定义模板必须是一个名为 `index.html` 或 `sub.html` 的 HTML 文件，并放在您于设置中指定的目录里。
面板使用标准的 Go `html/template` 渲染订阅页面。

### 可用变量

渲染模板时，以下变量会被注入模板上下文（`{{ .variable }}`）：

- `{{ .sId }}`：订阅 ID（UUID）。
- `{{ .enabled }}`：订阅/客户端是否已启用（布尔值）。
- `{{ .isOnline }}`：该订阅的客户端当前是否有活动连接（布尔值）。在渲染时根据面板的在线客户端跟踪（本地 Xray 以及所有远程节点）计算得出。
- `{{ .download }}`：格式化后的下载流量（例如 "2.5 GB"）。
- `{{ .upload }}`：格式化后的上传流量。
- `{{ .total }}`：格式化后的总流量限额。
- `{{ .used }}`：格式化后的已用流量（下载 + 上传）。
- `{{ .remained }}`：格式化后的剩余流量。
- `{{ .expire }}`：到期时间，int64 类型的 Unix 时间戳，单位为**秒**（`0` 表示永不过期）。用于 JavaScript `Date` 时需乘以 1000。
- `{{ .lastOnline }}`：最后在线时间，int64 类型的 Unix 时间戳，单位为**毫秒**（`0` 表示从未在线）。
- `{{ .downloadByte }}`：精确到字节的下载流量（int64）。
- `{{ .uploadByte }}`：精确到字节的上传流量（int64）。
- `{{ .totalByte }}`：精确到字节的总流量限额（int64）。
- `{{ .subUrl }}`：订阅页面的 URL。
- `{{ .subJsonUrl }}`：该订阅 JSON 配置的 URL。
- `{{ .subClashUrl }}`：Clash/Mihomo 配置的 URL。
- `{{ .subTitle }}`：面板中配置的订阅标题（订阅 → 信息）。适合用作页面品牌或标题。可能为空。
- `{{ .subSupportUrl }}`：面板中配置的支持 URL。适合用作“联系支持”链接。可能为空。
- `{{ .links }}`：由配置字符串（VMess、VLESS 等 URL）组成的列表（slice）。可以用 `{{ range .links }} ... {{ end }}` 遍历。
- `{{ .emails }}`：由客户端邮箱组成的列表（slice），与 `links` 一一对应——下标为 _i_ 的邮箱拥有下标为 _i_ 的链接。当一个客户端有多个链接时可能出现重复。在 HWID 限制下，`links` 为空；若开启了 `subHwidManualImportOnPage`，则只包含 MTProto、WireGuard 和 AmneziaWG 链接。`emails` 仍会列出该订阅的所有客户端，被省略配置的所有者排在最后一个已列出链接之后。
- `{{ .announce }}`：面板中配置的公告文本（设置 → 订阅 → 公告）。可能为空。
- `{{ .datepicker }}`：面板当前使用的日历格式（例如 "gregorian" 或 "jalali"）。

## 实时状态 JSON（`?format=info`）

每个订阅 URL 也会响应 `GET <sub URL>?format=info`，以 JSON 形式返回同一个视图模型——
其中不含 `links`，且 `emails` 已去重——因此模板可以轮询它，在不刷新页面的情况下实时更新用量或在线状态：

```json
{
  "sId": "…",
  "enabled": true,
  "isOnline": true,
  "used": "1.2 GB",
  "remained": "8.8 GB",
  "expire": 0,
  "lastOnline": 1735680000000,
  "…": "…"
}
```

模板中的轮询示例代码：

```html
<span id="status"></span>
<script>
  async function refreshStatus() {
    const res = await fetch(window.location.pathname + '?format=info');
    if (!res.ok) return;
    const info = await res.json();
    document.getElementById('status').textContent = info.isOnline ? 'Online' : 'Offline';
  }
  refreshStatus();
  setInterval(refreshStatus, 10000);
</script>
```
