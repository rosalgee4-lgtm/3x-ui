package snell

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const testInboundID = 7

var (
	alice = tuic.TuicClientSettings{TrafficID: 11, UUID: "a0000000-0000-4000-8000-000000000001", Password: "alice-psk", Email: "alice@example.test"}
	bob   = tuic.TuicClientSettings{TrafficID: 12, UUID: "b0000000-0000-4000-8000-000000000002", Password: "bob-psk", Email: "bob@example.test"}
	carol = tuic.TuicClientSettings{TrafficID: 13, UUID: "c0000000-0000-4000-8000-000000000003", Password: "carol-psk", Email: "carol@example.test"}
)

func startServer(t *testing.T, settings string, clients ...tuic.TuicClientSettings) (*Server, *relaytest.Relay) {
	t.Helper()
	relay := relaytest.Start(t)
	return startServerWith(t, settings, relay.SocksRelay(testInboundID), nil, clients...), relay
}

// startServerWith lets a test point the server at its own relay or adjust it before it listens.
func startServerWith(t *testing.T, settings string, relay *tuic.SocksRelay, configure func(*Server), clients ...tuic.TuicClientSettings) *Server {
	t.Helper()
	inst := tuic.Instance{
		Id: testInboundID, Protocol: model.Snell, Tag: "snell-test", Listen: "127.0.0.1", Port: 0,
		LogLevel: "error", Settings: settings, Clients: clients,
	}
	server, err := NewServer(inst, relay)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if configure != nil {
		configure(server)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server
}

// serveOverPipe runs the connection handler on an unbuffered in-memory connection: a write
// blocks until the peer reads it, and the returned channel closes when the handler returns.
func serveOverPipe(t *testing.T, server *Server, psk string) (*snellClient, <-chan struct{}) {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close() })
	handlerReturned := make(chan struct{})
	go func() {
		defer close(handlerReturned)
		defer serverSide.Close()
		server.handle(serverSide)
	}()
	return newSnellClient(t, clientSide, psk, ObfsNone), handlerReturned
}

func expectHandlerReturned(t *testing.T, handlerReturned <-chan struct{}, after string) {
	t.Helper()
	select {
	case <-handlerReturned:
	case <-time.After(2 * time.Second):
		t.Fatalf("connection handler still running 2s after %s", after)
	}
}

func echoThrough(t *testing.T, client *snellClient, message string) {
	t.Helper()
	if _, err := client.Write([]byte(message)); err != nil {
		t.Fatalf("write %q: %v", message, err)
	}
	echoed := make([]byte, len(message))
	if _, err := io.ReadFull(client, echoed); err != nil {
		t.Fatalf("read echo of %q: %v", message, err)
	}
	if string(echoed) != message {
		t.Fatalf("echo = %q, want %q", echoed, message)
	}
}

// expectDropped fails unless the server closes the connection having sent nothing at all.
func expectDropped(t *testing.T, raw net.Conn) {
	t.Helper()
	_ = raw.SetReadDeadline(time.Now().Add(2 * time.Second))
	received, err := io.ReadAll(raw)
	if len(received) != 0 {
		t.Fatalf("server sent %d bytes, want none", len(received))
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("server kept the connection open, want it dropped")
	}
}

// countingTarget answers a client's half close with how many bytes arrived before it.
func countingTarget(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("counting target: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				received, _ := io.Copy(io.Discard, conn)
				fmt.Fprintf(conn, "received %d bytes", received)
			}()
		}
	}()
	return listener.Addr().String()
}

func closedPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	return addr
}

func TestTCPStreamIsRelayedAsItsOwnClient(t *testing.T) {
	server, relay := startServer(t, `{}`, alice, bob, carol)
	target := relaytest.EchoTCP(t)
	for _, account := range []tuic.TuicClientSettings{bob, carol, alice} {
		t.Run(account.Email, func(t *testing.T) {
			client := dialSnell(t, server, account.Password, ObfsNone)
			client.writeConnectTo(target, false)
			client.mustTunnel()
			echoThrough(t, client, "hello from "+account.Email)

			users, targets := relay.Users(), relay.Targets()
			if got := users[len(users)-1]; got != account.Email {
				t.Fatalf("relay was dialled as %q, want %q", got, account.Email)
			}
			if got := targets[len(targets)-1]; got != target {
				t.Fatalf("relay target = %q, want %q", got, target)
			}
		})
	}
}

func TestUnknownPSKGetsNoBytesAndNoRelayDial(t *testing.T) {
	for _, obfs := range []string{ObfsNone, ObfsHTTP, ObfsTLS} {
		t.Run("obfs="+obfs, func(t *testing.T) {
			server, relay := startServer(t, fmt.Sprintf(`{"obfs":%q}`, obfs), alice, bob)
			client := dialSnell(t, server, "not-a-client-psk", obfs)
			client.writeConnectTo(relaytest.EchoTCP(t), false)
			if _, err := client.Write([]byte("probe")); err != nil {
				t.Fatalf("write probe: %v", err)
			}
			expectDropped(t, client.raw)
			if users := relay.Users(); len(users) != 0 {
				t.Fatalf("relay was dialled as %v for an unknown PSK", users)
			}
		})
	}
}

func TestConnectV2HalfCloseThenReuse(t *testing.T) {
	server, relay := startServer(t, `{}`, alice, bob)
	counting, echo := countingTarget(t), relaytest.EchoTCP(t)
	client := dialSnell(t, server, alice.Password, ObfsNone)

	client.writeConnectTo(counting, true)
	client.mustTunnel()
	if _, err := client.Write(bytes.Repeat([]byte{'x'}, 3000)); err != nil {
		t.Fatalf("write upload: %v", err)
	}
	client.halfClose()
	summary, err := io.ReadAll(client)
	if err != nil {
		t.Fatalf("read reply after half close: %v", err)
	}
	if string(summary) != "received 3000 bytes" {
		t.Fatalf("reply after half close = %q, want the target's byte count", summary)
	}

	client.writeConnectTo(echo, true)
	client.mustTunnel()
	echoThrough(t, client, "second request, same connection")

	if got, want := relay.Targets(), []string{counting, echo}; !slices.Equal(got, want) {
		t.Fatalf("relay targets = %v, want %v", got, want)
	}
	if got, want := relay.Users(), []string{alice.Email, alice.Email}; !slices.Equal(got, want) {
		t.Fatalf("relay users = %v, want %v", got, want)
	}
}

func TestFailedDialIsReportedToTheClient(t *testing.T) {
	wantRefusal := serverRefusal{code: 0x65, message: "Remote unreachable"}

	t.Run("reusable connection serves the next request", func(t *testing.T) {
		server, _ := startServer(t, `{}`, alice)
		client := dialSnell(t, server, alice.Password, ObfsNone)
		client.writeConnectTo(closedPort(t), true)
		if _, err := client.Write([]byte("early data the server must skip")); err != nil {
			t.Fatalf("write early data: %v", err)
		}
		var refusal *serverRefusal
		if err := client.readReply(); !errors.As(err, &refusal) || *refusal != wantRefusal {
			t.Fatalf("reply = %v, want %v", err, &wantRefusal)
		}
		client.halfClose()

		client.writeConnectTo(relaytest.EchoTCP(t), true)
		client.mustTunnel()
		echoThrough(t, client, "after the refusal")
	})

	t.Run("plain connect closes the connection", func(t *testing.T) {
		server, _ := startServer(t, `{}`, alice)
		client := dialSnell(t, server, alice.Password, ObfsNone)
		client.writeConnectTo(closedPort(t), false)
		var refusal *serverRefusal
		if err := client.readReply(); !errors.As(err, &refusal) || *refusal != wantRefusal {
			t.Fatalf("reply = %v, want %v", err, &wantRefusal)
		}
		if n, err := client.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("read after refusal = %d, %v; want the connection closed", n, err)
		}
	})
}

func TestPingIsAnsweredWithPong(t *testing.T) {
	server, relay := startServer(t, `{}`, alice)
	client := dialSnell(t, server, alice.Password, ObfsNone)
	if _, err := client.Write([]byte{1, 0}); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	reply, err := io.ReadAll(client)
	if err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if !bytes.Equal(reply, []byte{1}) {
		t.Fatalf("ping reply = %v, want the pong byte alone", reply)
	}
	if users := relay.Users(); len(users) != 0 {
		t.Fatalf("a ping dialled the relay as %v", users)
	}
}

func TestUDPRoundTrip(t *testing.T) {
	server, relay := startServer(t, `{}`, alice, bob)
	target := netip.MustParseAddrPort(relaytest.EchoUDP(t))
	client := dialSnell(t, server, bob.Password, ObfsNone)
	client.writeUDPHeader()
	client.mustTunnel()

	for _, datagram := range []string{"first datagram", "second"} {
		client.writePacket(target, []byte(datagram))
		source, payload, err := client.readPacket()
		if err != nil {
			t.Fatalf("read reply to %q: %v", datagram, err)
		}
		if source != target || string(payload) != datagram {
			t.Fatalf("reply = %q from %s, want %q from %s", payload, source, datagram, target)
		}
	}
	if got, want := relay.Users(), []string{bob.Email}; !slices.Equal(got, want) {
		t.Fatalf("relay users = %v, want %v", got, want)
	}
	_, _, deltas := server.CollectAllTraffic()
	want := []tuic.ClientTrafficDelta{{TrafficID: bob.TrafficID, Email: bob.Email, UUID: bob.UUID, InboundID: testInboundID, Up: 20, Down: 20}}
	if !slices.Equal(deltas, want) {
		t.Fatalf("traffic = %+v, want %+v", deltas, want)
	}
}

func TestUDPCommandIsRefusedWhenDisabled(t *testing.T) {
	server, relay := startServer(t, `{"udp":false}`, alice)
	client := dialSnell(t, server, alice.Password, ObfsNone)
	client.writeUDPHeader()
	var refusal *serverRefusal
	if err := client.readReply(); !errors.As(err, &refusal) || refusal.message != "UDP is disabled" {
		t.Fatalf("reply = %v, want a refusal saying UDP is disabled", err)
	}
	if users := relay.Users(); len(users) != 0 {
		t.Fatalf("relay was dialled as %v with UDP disabled", users)
	}
}

func TestObfsModesCarryTheStream(t *testing.T) {
	// Longer than one TLS record and one Snell frame, so both layers have to reassemble.
	message := strings.Repeat("0123456789abcdef", 3000)
	for _, obfs := range []string{ObfsHTTP, ObfsTLS} {
		t.Run(obfs, func(t *testing.T) {
			server, relay := startServer(t, fmt.Sprintf(`{"obfs":%q,"obfsHost":"obfs.test"}`, obfs), alice, bob)
			client := dialSnell(t, server, bob.Password, obfs)
			client.writeConnectTo(relaytest.EchoTCP(t), false)
			client.mustTunnel()
			go func() { _, _ = client.Write([]byte(message)) }()
			echoed := make([]byte, len(message))
			if _, err := io.ReadFull(client, echoed); err != nil {
				t.Fatalf("read echo: %v", err)
			}
			if string(echoed) != message {
				t.Fatal("echo through obfs differs from what was sent")
			}
			if got, want := relay.Users(), []string{bob.Email}; !slices.Equal(got, want) {
				t.Fatalf("relay users = %v, want %v", got, want)
			}
		})
	}
}

func TestTrafficCountersMatchTransferredBytes(t *testing.T) {
	server, _ := startServer(t, `{}`, alice, bob)
	client := dialSnell(t, server, alice.Password, ObfsNone)
	client.writeConnectTo(relaytest.EchoTCP(t), false)
	client.mustTunnel()

	const size = 200_000
	go func() { _, _ = client.Write(bytes.Repeat([]byte{0xa5}, size)) }()
	if _, err := io.ReadFull(client, make([]byte, size)); err != nil {
		t.Fatalf("read echo: %v", err)
	}

	up, down, deltas := server.CollectAllTraffic()
	want := []tuic.ClientTrafficDelta{{TrafficID: alice.TrafficID, Email: alice.Email, UUID: alice.UUID, InboundID: testInboundID, Up: size, Down: size}}
	if up != size || down != size || !slices.Equal(deltas, want) {
		t.Fatalf("traffic = up %d, down %d, %+v; want %d each way for alice only", up, down, deltas, size)
	}
}

func TestRevokedClientLosesItsLiveConnection(t *testing.T) {
	server, _ := startServer(t, `{}`, alice, bob)
	target := relaytest.EchoTCP(t)
	open := func(account tuic.TuicClientSettings) *snellClient {
		client := dialSnell(t, server, account.Password, ObfsNone)
		client.writeConnectTo(target, false)
		client.mustTunnel()
		echoThrough(t, client, "before revocation")
		return client
	}
	revoked, kept := open(alice), open(bob)

	server.UpdateUsers([]tuic.TuicClientSettings{bob})

	expectDropped(t, revoked.raw)
	echoThrough(t, kept, "after revocation")

	returning := dialSnell(t, server, alice.Password, ObfsNone)
	returning.writeConnectTo(target, false)
	expectDropped(t, returning.raw)
}

func TestCloseDropsLiveConnectionsAndStopsListening(t *testing.T) {
	server, _ := startServer(t, `{}`, alice)
	client := dialSnell(t, server, alice.Password, ObfsNone)
	client.writeConnectTo(relaytest.EchoTCP(t), true)
	client.mustTunnel()
	echoThrough(t, client, "before close")

	if err := server.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Close has returned, so the handler is gone: the socket must already be shut.
	_ = client.raw.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := client.raw.Read(make([]byte, 1)); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("live connection survived Close")
	}
	if conn, err := net.DialTimeout("tcp", server.Addr().String(), time.Second); err == nil {
		_ = conn.Close()
		t.Fatal("listener still accepts connections after Close")
	}
}

func TestValidateClientsRejectsSharedPassword(t *testing.T) {
	twin := tuic.TuicClientSettings{UUID: carol.UUID, Password: alice.Password, Email: carol.Email}
	tests := []struct {
		name    string
		clients []tuic.TuicClientSettings
		want    error
	}{
		{"distinct passwords", []tuic.TuicClientSettings{alice, bob, carol}, nil},
		{"no clients", nil, nil},
		{"two clients with one password", []tuic.TuicClientSettings{alice, bob, twin}, ErrSharedPassword},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := ValidateClients(test.clients); !errors.Is(err, test.want) {
				t.Fatalf("ValidateClients = %v, want %v", err, test.want)
			}
		})
	}
}

func TestParseSettings(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    Settings
		wantErr string
	}{
		{"empty settings take the defaults", ``, Settings{Version: 4, UDP: true}, ""},
		{"clients alone take the defaults", `{"clients":[]}`, Settings{Version: 4, UDP: true}, ""},
		{"explicit values", `{"version":5,"obfs":"TLS","obfsHost":"cdn.test","udp":false}`, Settings{Version: 5, Obfs: "tls", ObfsHost: "cdn.test"}, ""},
		{"obfs without host gets one for the links", `{"obfs":"http"}`, Settings{Version: 4, Obfs: "http", ObfsHost: "bing.com", UDP: true}, ""},
		{"host without obfs is dropped", `{"obfsHost":"cdn.test"}`, Settings{Version: 4, UDP: true}, ""},
		{"version below 4", `{"version":3}`, Settings{}, "version 3 is not supported"},
		{"unknown obfs", `{"obfs":"quic"}`, Settings{}, `obfs "quic" is not supported`},
		{"malformed JSON", `{"version":`, Settings{}, "snell: settings:"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseSettings(test.raw)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("ParseSettings error = %v, want one containing %q", err, test.wantErr)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("ParseSettings = %+v, %v; want %+v", got, err, test.want)
			}
		})
	}
}

func TestFingerprintChangesOnlyWithListenerSettings(t *testing.T) {
	base := tuic.Instance{Settings: `{"version":4,"obfs":"http","obfsHost":"a.test","udp":true}`, Clients: []tuic.TuicClientSettings{alice}}
	tests := []struct {
		name     string
		settings string
		clients  []tuic.TuicClientSettings
		restart  bool
	}{
		{"version", `{"version":5,"obfs":"http","obfsHost":"a.test","udp":true}`, base.Clients, true},
		{"obfs", `{"version":4,"obfs":"tls","obfsHost":"a.test","udp":true}`, base.Clients, true},
		{"obfs host the server never reads", `{"version":4,"obfs":"http","obfsHost":"b.test","udp":true}`, base.Clients, false},
		{"udp", `{"version":4,"obfs":"http","obfsHost":"a.test","udp":false}`, base.Clients, true},
		{"client list", base.Settings, []tuic.TuicClientSettings{alice, bob}, false},
		{"defaults spelled out", `{"obfs":"http","obfsHost":"a.test"}`, base.Clients, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			changed := tuic.Instance{Settings: test.settings, Clients: test.clients}
			if restart := fingerprint(changed) != fingerprint(base); restart != test.restart {
				t.Fatalf("listener restart = %t, want %t", restart, test.restart)
			}
		})
	}
}

func TestParseUDPRequest(t *testing.T) {
	tests := []struct {
		name        string
		packet      []byte
		wantTarget  string
		wantPayload string
		wantErr     error
	}{
		{"ipv4", []byte{1, 0, 4, 192, 0, 2, 7, 0x00, 0x35, 'h', 'i'}, "192.0.2.7:53", "hi", nil},
		{"ipv6", append([]byte{1, 0, 6}, append(netip.MustParseAddr("2001:db8::1").AsSlice(), 0x01, 0xbb, 'q')...), "[2001:db8::1]:443", "q", nil},
		{"domain", []byte{1, 4, 'a', '.', 'b', 'c', 0x1f, 0x90, 'x', 'y'}, "a.bc:8080", "xy", nil},
		{"domain with empty payload", []byte{1, 4, 'a', '.', 'b', 'c', 0x1f, 0x90}, "a.bc:8080", "", nil},
		{"not a forward command", []byte{2, 0, 4, 192, 0, 2, 7, 0, 53}, "", "", errUDPRequest},
		{"unknown ip version", []byte{1, 0, 5, 192, 0, 2, 7, 0, 53}, "", "", errUDPRequest},
		{"ipv4 cut before the port", []byte{1, 0, 4, 192, 0, 2, 7, 0}, "", "", errUDPRequest},
		{"domain cut before the port", []byte{1, 4, 'a', '.', 'b', 'c', 0x1f}, "", "", errUDPRequest},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			target, payload, err := parseUDPRequest(test.packet)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("error = %v, want %v", err, test.wantErr)
			}
			if err != nil {
				return
			}
			if target.String() != test.wantTarget || string(payload) != test.wantPayload {
				t.Fatalf("parsed %q to %s, want %q to %s", payload, target, test.wantPayload, test.wantTarget)
			}
		})
	}
}

func TestOnlyTheSaltedFrameIsPaddedAndItsBitsAreSkewed(t *testing.T) {
	var wire bytes.Buffer
	writer, err := newFrameWriter(&wire, []byte(alice.Password))
	if err != nil {
		t.Fatalf("newFrameWriter: %v", err)
	}
	payload := []byte("sixteen byte msg")
	sealedSize := len(payload) + 16
	if _, err := writer.Write(payload); err != nil {
		t.Fatalf("first write: %v", err)
	}
	first := bytes.Clone(wire.Bytes())
	wire.Reset()
	if _, err := writer.Write(payload); err != nil {
		t.Fatalf("second write: %v", err)
	}

	padding := len(first) - saltSize - sealedHeaderSize - sealedSize
	if padding < 0x100 || padding > 0x1ff {
		t.Fatalf("first frame carries %d padding bytes, want 256 to 511", padding)
	}
	if got, want := wire.Len(), sealedHeaderSize+sealedSize; got != want {
		t.Fatalf("second frame is %d bytes, want %d with no padding", got, want)
	}
	ones := 0
	body := first[saltSize+sealedHeaderSize:]
	for _, b := range body {
		ones += bits.OnesCount8(b)
	}
	ratio := float64(ones) / float64(8*len(body)-ones)
	if skewedHigh, skewedLow := ratio >= 1.59 && ratio <= 1.71, ratio >= 0.39 && ratio <= 0.51; !skewedHigh && !skewedLow {
		t.Fatalf("ones to zeros in the padded frame = %.3f, want 1.6-1.7 or 0.4-0.5", ratio)
	}
}
