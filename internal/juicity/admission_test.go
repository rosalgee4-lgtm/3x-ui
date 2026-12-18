package juicity

import (
	"errors"
	"net"
	"testing"
	"time"

	serverquic "github.com/apernet/quic-go"
	"github.com/quic-go/quic-go"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
)

func expectEmptyClose(t *testing.T, conn *quic.Conn, code quic.ApplicationErrorCode) {
	t.Helper()
	err := remoteClose(t, conn)
	var app *quic.ApplicationError
	if !errors.As(err, &app) || !app.Remote || app.ErrorCode != code || app.ErrorMessage != "" {
		t.Fatalf("want remote application close %#x without a reason, got %v", code, err)
	}
}

func expectTunnel(t *testing.T, conn *quic.Conn) {
	t.Helper()
	stream := openStream(t, conn)
	writeBytes(t, stream, append(tcpHeader(relaytest.EchoTCP(t)), 'x'))
	expectBytes(t, stream, []byte("x"))
}

func TestInvalidAuthHeaderClosesBeforeBodyArrives(t *testing.T) {
	s, _ := startServer(t, func(s *Server) { s.authTimeout = 4 * testTimeout })
	for _, header := range [][]byte{{1, 0}, {0, 4}} {
		conn := dial(t, s)
		sendAuth(t, conn, header)
		expectEmptyClose(t, conn, 0x100)
	}
}

func TestAuthFailureAndRevocationOmitCloseReasons(t *testing.T) {
	s, _ := startServer(t)
	t.Run("bad token", func(t *testing.T) {
		conn := dial(t, s)
		frame := authFrame(t, conn, alice, false)
		frame[len(frame)-1] ^= 1
		sendAuth(t, conn, frame)
		expectEmptyClose(t, conn, 0x100)
	})
	t.Run("revoked", func(t *testing.T) {
		conn := dial(t, s)
		authenticate(t, conn, alice)
		expectTunnel(t, conn)
		s.UpdateUsers(nil)
		expectEmptyClose(t, conn, 0x101)
	})
}

func TestHandshakeAllowsThreeUniStreamsButOnlyAuthenticatesOnFirst(t *testing.T) {
	s, _ := startServer(t)
	conn := dial(t, s)
	var streams [3]*quic.SendStream
	for i := range streams {
		stream, err := conn.OpenUniStream()
		if err != nil {
			t.Fatalf("opening unidirectional stream %d: %v", i+1, err)
		}
		streams[i] = stream
	}
	writeBytes(t, streams[0], authFrame(t, conn, alice, false))
	writeBytes(t, streams[1], []byte{0, 4})
	writeBytes(t, streams[2], []byte{0, 4})
	expectTunnel(t, conn)
}

func TestPendingSourceSlotsReopenAfterAuthenticationAndDisconnect(t *testing.T) {
	s, _ := startServer(t, func(s *Server) { s.authTimeout = 4 * testTimeout })
	first := dial(t, s)
	for range 31 {
		dial(t, s)
	}
	_, err := tryDial(t, s)
	var refused *quic.TransportError
	if !errors.As(err, &refused) || !refused.Remote || refused.ErrorCode != quic.ConnectionRefused {
		t.Fatalf("33rd pending connection from one address should be refused, got %v", err)
	}
	authenticate(t, first, alice)
	expectTunnel(t, first)
	next := dial(t, s)
	if err := next.CloseWithError(0, ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(testTimeout)
	for len(s.pending) != 31 {
		if time.Now().After(deadline) {
			t.Fatalf("after disconnect %d handshakes still pending, want 31", len(s.pending))
		}
		time.Sleep(time.Millisecond)
	}
	dial(t, s)
}

func TestPendingIPv6LimitIsPerPrefixAndReservesVerifiedSlots(t *testing.T) {
	s, _ := startServer(t)
	admit := func(ip string) error {
		addr := &net.UDPAddr{IP: net.ParseIP(ip), Port: 443}
		_, err := s.admit(t.Context(), &serverquic.ClientInfo{RemoteAddr: addr, AddrVerified: true})
		return err
	}
	for range 16 {
		if err := admit("2001:db8::1"); err != nil {
			t.Fatal(err)
		}
	}
	if !s.transport.VerifySourceAddress(&net.UDPAddr{IP: net.ParseIP("2001:db8::2")}) {
		t.Error("new addresses in a busy /64 must prove ownership before taking the remaining slots")
	}
	for range 16 {
		if err := admit("2001:db8::2"); err != nil {
			t.Fatal(err)
		}
	}
	if err := admit("2001:db8::3"); err == nil || err.Error() != "juicity: too many pending connections" {
		t.Fatalf("rotating IPv6 interface IDs bypassed the source limit: %v", err)
	}
	if err := admit("2001:db8:0:1::1"); err != nil {
		t.Fatalf("other /64 lost access to the inbound: %v", err)
	}
}
