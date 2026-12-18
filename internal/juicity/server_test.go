package juicity

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/quic-go/quic-go"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

func TestServerRequiresTLS(t *testing.T) {
	for _, security := range []string{"none", "reality"} {
		t.Run(security, func(t *testing.T) {
			_, err := NewServer(tuic.Instance{StreamSettings: `{"security":"` + security + `"}`}, nil)
			if err == nil || err.Error() != "juicity: security must be tls" {
				t.Fatalf("expected TLS requirement, got %v", err)
			}
		})
	}
}

func remoteClose(t *testing.T, conn *quic.Conn) error {
	t.Helper()
	select {
	case <-conn.Context().Done():
		return context.Cause(conn.Context())
	case <-time.After(testTimeout):
		t.Fatal("connection was not closed")
		return nil
	}
}

func expectClose(t *testing.T, conn *quic.Conn, code quic.ApplicationErrorCode) {
	t.Helper()
	err := remoteClose(t, conn)
	var app *quic.ApplicationError
	if !errors.As(err, &app) || !app.Remote || app.ErrorCode != code {
		t.Fatalf("want remote application close %#x, got %v", code, err)
	}
}

func TestAuthRejectsPendingRequestsBeforeTheyReachSOCKS(t *testing.T) {
	s, relay := startServer(t, func(s *Server) { s.authTimeout = 300 * time.Millisecond })
	target := relaytest.EchoTCP(t)
	for _, tc := range []struct {
		name    string
		corrupt func([]byte) []byte
	}{
		{"missing", func([]byte) []byte { return nil }},
		{"partial", func(b []byte) []byte { return b[:15] }},
		{"wrong version", func(b []byte) []byte { b[0] = 5; return b }},
		{"wrong command", func(b []byte) []byte { b[1] = 1; return b }},
		{"unknown uuid", func(b []byte) []byte { b[2] ^= 1; return b }},
		{"bad token", func(b []byte) []byte { b[len(b)-1] ^= 1; return b }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := dial(t, s)
			stream := openStream(t, conn)
			writeBytes(t, stream, append(tcpHeader(target), "forbidden"...))
			if frame := tc.corrupt(authFrame(t, conn, alice, false)); frame != nil {
				sendAuth(t, conn, frame)
			}
			expectClose(t, conn, 0x100)
			if got := relay.Users(); len(got) != 0 {
				t.Fatalf("unauthenticated connection reached SOCKS as %v", got)
			}
		})
	}
}

func TestPendingBudgetReopensAfterAuthentication(t *testing.T) {
	s, _ := startServer(t, func(s *Server) { s.pending = make(chan struct{}, 1) })
	first := dial(t, s)
	_, err := tryDial(t, s)
	var refused *quic.TransportError
	if !errors.As(err, &refused) || !refused.Remote || refused.ErrorCode != quic.ConnectionRefused {
		t.Fatalf("pending limit must reject the handshake, got %v", err)
	}
	authenticate(t, first, alice)
	stream := openStream(t, first)
	writeBytes(t, stream, append(tcpHeader(relaytest.EchoTCP(t)), 'x'))
	expectBytes(t, stream, []byte("x"))
	next := dial(t, s)
	authenticate(t, next, alice)
	packet := udpPacket(relaytest.EchoUDP(t), []byte("second"))
	udp := openUDP(t, next)
	writeBytes(t, udp, packet)
	expectBytes(t, udp, packet)
	s.UpdateUsers(nil)
	expectClose(t, first, 0x101)
	expectClose(t, next, 0x101)
}

func TestHotReloadRevokesOnlyChangedUsersAndDrainsTraffic(t *testing.T) {
	s, relay := startServer(t)
	targetTCP, targetUDP := relaytest.EchoTCP(t), relaytest.EchoUDP(t)
	conn := dial(t, s)
	stream := openStream(t, conn)
	writeBytes(t, stream, append(tcpHeader(targetTCP), "early"...))
	sendAuth(t, conn, authFrame(t, conn, alice, true))
	expectBytes(t, stream, []byte("early"))
	packet := udpPacket(targetUDP, []byte("udp"))
	udp := openUDP(t, conn)
	writeBytes(t, udp, packet)
	expectBytes(t, udp, packet)

	bob := tuic.TuicClientSettings{
		UUID: "8e18a4ca-62ac-418c-a785-93e71fb00657", Email: "bob@example.test", Password: alice.Password, TrafficID: 18,
	}
	s.UpdateUsers([]tuic.TuicClientSettings{alice, bob})
	second := dial(t, s)
	authenticate(t, second, bob)
	bobStream := openStream(t, second)
	writeBytes(t, bobStream, append(tcpHeader(targetTCP), 'a'))
	expectBytes(t, bobStream, []byte("a"))
	writeBytes(t, stream, []byte("ok"))
	expectBytes(t, stream, []byte("ok"))

	rotated := alice
	rotated.Password = "changed"
	s.UpdateUsers([]tuic.TuicClientSettings{rotated, bob})
	expectClose(t, conn, 0x101)
	stale := dial(t, s)
	authenticate(t, stale, alice)
	expectClose(t, stale, 0x100)
	writeBytes(t, bobStream, []byte("b"))
	expectBytes(t, bobStream, []byte("b"))
	s.UpdateUsers([]tuic.TuicClientSettings{rotated})
	expectClose(t, second, 0x101)
	if got := relay.Users(); !slices.Equal(got, []string{alice.Email, alice.Email, bob.Email}) {
		t.Fatalf("SOCKS identities: %v", got)
	}
	up, down, clients := s.CollectAllTraffic()
	if up != 12 || down != 12 || len(clients) != 2 {
		t.Fatalf("traffic lost on revocation: up=%d down=%d clients=%+v", up, down, clients)
	}
}

func TestMalformedStreamDoesNotEndAuthenticatedConnection(t *testing.T) {
	s, relay := startServer(t)
	conn := dial(t, s)
	authenticate(t, conn, alice)
	for _, data := range [][]byte{
		{0, 1, 127, 0, 0, 1, 0, 80},
		{1, 2, 0, 80},
		{1, 3, 0, 0, 80},
		{1, 1, 127, 0, 0, 1, 0, 0},
		{3, 1, 0, 0, 0, 0, 0, 0, 1, 127, 0, 0, 1, 0, 53, 0, 3, 1},
	} {
		stream := openStream(t, conn)
		writeBytes(t, stream, data)
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
		if b, err := io.ReadAll(stream); !errors.Is(err, &quic.StreamError{StreamID: stream.StreamID(), Remote: true, ErrorCode: 1}) || len(b) != 0 {
			t.Fatalf("malformed %x: want stream reset, got %x, %v", data, b, err)
		}
	}
	if got := relay.Users(); len(got) != 0 {
		t.Fatalf("malformed requests opened SOCKS sessions: %v", got)
	}
	stream := openStream(t, conn)
	writeBytes(t, stream, append(tcpHeader(relaytest.EchoTCP(t)), 'x'))
	expectBytes(t, stream, []byte("x"))
}

func TestUDPBudgetAppliesBeforeReadingFirstPacket(t *testing.T) {
	s, relay := startServer(t)
	conn := dial(t, s)
	authenticate(t, conn, alice)
	user := s.users[uuid.MustParse(alice.UUID)]
	// Fill the user's shared budget without opening hundreds of real sockets.
	for user.BeginUDPRelay() {
	}
	blocked := openUDP(t, conn)
	_ = blocked.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := io.ReadAll(blocked); !errors.Is(err, &quic.StreamError{StreamID: blocked.StreamID(), Remote: true, ErrorCode: 1}) {
		t.Fatalf("exhausted UDP budget must reset the stream before its first packet, got %v", err)
	}
	user.EndUDPRelay()
	stream := openUDP(t, conn)
	packet := udpPacket(relaytest.EchoUDP(t), []byte("last slot"))
	writeBytes(t, stream, packet)
	expectBytes(t, stream, packet)
	if got := relay.Users(); !slices.Equal(got, []string{alice.Email}) {
		t.Fatalf("SOCKS users = %v, want a single UDP association", got)
	}
}

func TestIdleUDPExpiresWithoutClosingOtherStreams(t *testing.T) {
	s, _ := startServer(t, func(s *Server) { s.udpIdle = 250 * time.Millisecond })
	conn := dial(t, s)
	authenticate(t, conn, alice)
	stream := openUDP(t, conn)
	packet := udpPacket(relaytest.EchoUDP(t), []byte("ping"))
	writeBytes(t, stream, packet)
	expectBytes(t, stream, packet)
	if b, err := io.ReadAll(stream); err != nil || len(b) != 0 {
		t.Fatalf("idle UDP must finish with FIN: got %x, %v", b, err)
	}
	next := openUDP(t, conn)
	writeBytes(t, next, packet)
	expectBytes(t, next, packet)
}

func TestShutdownClosesPendingAndActiveConnectionsAndReleasesPort(t *testing.T) {
	s, _ := startServer(t)
	conn := dial(t, s)
	authenticate(t, conn, alice)
	stream := openUDP(t, conn)
	packet := udpPacket(relaytest.EchoUDP(t), []byte("ping"))
	writeBytes(t, stream, packet)
	expectBytes(t, stream, packet)
	pending := dial(t, s)
	sendAuth(t, pending, []byte{0})
	address := s.Addr()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	expectClose(t, conn, 0x101)
	// The client can send 1-RTT data before the server has accepted its handshake.
	var transport *quic.TransportError
	var app *quic.ApplicationError
	err := remoteClose(t, pending)
	if !(errors.As(err, &transport) && transport.Remote && transport.ErrorCode == quic.ConnectionRefused) &&
		!(errors.As(err, &app) && app.Remote && app.ErrorCode == 0x101) {
		t.Fatalf("pending client must see refusal or session close: %v", err)
	}
	var lc net.ListenConfig
	socket, err := lc.ListenPacket(t.Context(), "udp", address.String())
	if err != nil {
		t.Fatalf("port still in use: %v", err)
	}
	socket.Close()
}
