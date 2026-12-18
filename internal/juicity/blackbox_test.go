package juicity

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
)

func TestJuicityClientInterop(t *testing.T) {
	probe := os.Getenv("XUI_JUICITY_INTEROP_CLIENT")
	if probe == "" {
		t.Skip("XUI_JUICITY_INTEROP_CLIENT is not set")
	}
	s, relay := startServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, probe,
		"-server", s.Addr().String(), "-uuid", alice.UUID, "-password", alice.Password,
		"-target", relaytest.EchoTCP(t), "-udp", relaytest.EchoUDP(t), "-size", "200000", "-rounds", "3",
	).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "TCP_OK") || !strings.Contains(string(out), "UDP_OK") {
		t.Fatalf("Juicity client failed: %v\n%s\nrelay users %v, targets %v", err, out, relay.Users(), relay.Targets())
	}
	if strings.Contains(string(out), "UDP_RETRIED") {
		t.Logf("a UDP datagram needed a resend: %s", out)
	}
	users := relay.Users()
	if len(users) != 4 {
		t.Fatalf("want three TCP requests and one UDP session, got %v", users)
	}
	for _, user := range users {
		if user != alice.Email {
			t.Fatalf("SOCKS identity = %q, want %q", user, alice.Email)
		}
	}
}
