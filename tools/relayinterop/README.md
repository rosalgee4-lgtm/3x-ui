# relayinterop

A probe that dials through a real mihomo outbound (Snell or AnyTLS) and checks a TCP and a UDP echo.
It is its own Go module so mihomo's dependency tree stays out of the panel's `go.mod`.

```bash
(cd tools/relayinterop && go build -o /tmp/relayinterop .)
XUI_RELAY_INTEROP_CLIENT=/tmp/relayinterop go test ./internal/snell/ ./internal/anytls/ -run TestMihomoClientInterop -v
```

Without `XUI_RELAY_INTEROP_CLIENT` those tests skip, so a green `go test ./...` does not mean they ran.
