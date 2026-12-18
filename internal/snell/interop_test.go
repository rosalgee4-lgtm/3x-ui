package snell

import (
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// Runs a real mihomo Snell outbound (tools/relayinterop) against the server; skipped without the binary.
func TestMihomoClientInterop(t *testing.T) {
	probe := os.Getenv("XUI_RELAY_INTEROP_CLIENT")
	if probe == "" {
		t.Skip("XUI_RELAY_INTEROP_CLIENT is not set")
	}
	clients := []tuic.TuicClientSettings{
		{UUID: "a0000000-0000-4000-8000-000000000001", Password: "alice-interop-psk", Email: "alice@example.test"},
		{UUID: "b0000000-0000-4000-8000-000000000002", Password: "bob-interop-psk", Email: "bob@example.test"},
	}
	for _, tt := range []struct {
		name     string
		settings string
		args     []string
	}{
		{"v4", `{"version":4}`, []string{"-version", "4"}},
		{"v5", `{"version":5}`, []string{"-version", "5"}},
		{"v4 reuse", `{"version":4}`, []string{"-version", "4", "-reuse", "-rounds", "3"}},
		{"v4 http obfs", `{"version":4,"obfs":"http"}`, []string{"-version", "4", "-obfs", "http"}},
		{"v4 tls obfs", `{"version":4,"obfs":"tls"}`, []string{"-version", "4", "-obfs", "tls"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server, relay := startServer(t, tt.settings, clients...)
			port := server.Addr().(*net.TCPAddr).Port
			args := append([]string{
				"-proto", "snell", "-port", strconv.Itoa(port), "-secret", "bob-interop-psk",
				"-target", relaytest.EchoTCP(t), "-udp", relaytest.EchoUDP(t), "-size", "70000",
			}, tt.args...)
			output, err := exec.Command(probe, args...).CombinedOutput()
			if err != nil || !strings.Contains(string(output), "TCP_OK") || !strings.Contains(string(output), "UDP_OK") {
				t.Fatalf("mihomo client failed: %v\n%s", err, output)
			}
			if strings.Contains(string(output), "UDP_RETRIED") {
				t.Logf("a UDP datagram needed a resend: %s", output)
			}
			for _, user := range relay.Users() {
				if user != "bob@example.test" {
					t.Fatalf("relay saw %q, want every stream attributed to bob", user)
				}
			}
		})
	}
}
