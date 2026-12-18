# juicityinterop

一个探针：通过 Juicity 参考客户端的拨号器（`daeuniverse/outbound`）拨号，并检查 TCP 和
UDP 回显。它是一个独立的 Go 模块：该拨号器采用 AGPL-3.0 许可证，必须留在面板二进制文件之外，
面板只会把这个探针作为单独的进程运行。

```bash
(cd tools/juicityinterop && go build -o /tmp/juicityinterop .)
XUI_JUICITY_INTEROP_CLIENT=/tmp/juicityinterop go test ./internal/juicity/ -run TestJuicityClientInterop -v
```

未设置 `XUI_JUICITY_INTEROP_CLIENT` 时该测试会被跳过。
