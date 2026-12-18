package anytls

import (
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
)

// Runs a real mihomo AnyTLS outbound (tools/relayinterop) against the server; skipped without the binary.
func TestMihomoClientInterop(t *testing.T) {
	probe := os.Getenv("XUI_RELAY_INTEROP_CLIENT")
	if probe == "" {
		t.Skip("XUI_RELAY_INTEROP_CLIENT is not set")
	}
	server, relay := startServer(t, `{}`)
	port := server.Addr().(*net.TCPAddr).Port
	output, err := exec.Command(probe,
		"-proto", "anytls", "-port", strconv.Itoa(port), "-secret", "bob-secret",
		"-target", relaytest.EchoTCP(t), "-udp", relaytest.EchoUDP(t), "-size", "200000", "-rounds", "3",
	).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "TCP_OK") || !strings.Contains(string(output), "UDP_OK") {
		t.Fatalf("mihomo client failed: %v\n%s", err, output)
	}
	if strings.Contains(string(output), "UDP_RETRIED") {
		t.Logf("a UDP datagram needed a resend: %s", output)
	}

	// mihomo opens UoT lazily on a reused session and drops the session if SYNACK waits for it.
	output, err = exec.Command(probe,
		"-proto", "anytls", "-port", strconv.Itoa(port), "-secret", "bob-secret",
		"-target", relaytest.EchoTCP(t), "-udp", relaytest.EchoUDP(t), "-udp-delay", "4s",
	).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "UDP_OK") {
		t.Fatalf("mihomo client failed on a reused session with a late first datagram: %v\n%s", err, output)
	}
	if strings.Contains(string(output), "UDP_RETRIED") {
		t.Logf("a UDP datagram needed a resend: %s", output)
	}
	users := relay.Users()
	if len(users) == 0 {
		t.Fatal("no stream reached the relay")
	}
	for _, user := range users {
		if user != "bob@example.test" {
			t.Fatalf("relay saw %q, want every stream attributed to bob", user)
		}
	}
}
