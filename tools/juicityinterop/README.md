# juicityinterop

A probe that dials through the reference Juicity client dialer (`daeuniverse/outbound`) and checks a
TCP and a UDP echo. It is its own Go module: that dialer is AGPL-3.0 and must stay out of the panel
binary, which only ever runs this probe as a separate process.

```bash
(cd tools/juicityinterop && go build -o /tmp/juicityinterop .)
XUI_JUICITY_INTEROP_CLIENT=/tmp/juicityinterop go test ./internal/juicity/ -run TestJuicityClientInterop -v
```

Without `XUI_JUICITY_INTEROP_CLIENT` the test skips.
