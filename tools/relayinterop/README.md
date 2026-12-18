# relayinterop

一个探针：通过真实的 mihomo 出站（Snell 或 AnyTLS）拨号，并检查 TCP 和 UDP 回显。
它是一个独立的 Go 模块，这样 mihomo 的依赖树就不会进入面板的 `go.mod`。

```bash
(cd tools/relayinterop && go build -o /tmp/relayinterop .)
XUI_RELAY_INTEROP_CLIENT=/tmp/relayinterop go test ./internal/snell/ ./internal/anytls/ -run TestMihomoClientInterop -v
```

未设置 `XUI_RELAY_INTEROP_CLIENT` 时这些测试会被跳过，因此 `go test ./...` 全部通过并不代表它们运行过。
