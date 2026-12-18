package snell

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// silentTarget reports when its one connection reaches EOF, then holds it open without writing.
func silentTarget(t *testing.T) (addr string, uploadEnded <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("silent target: %v", err)
	}
	ended, testOver := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		close(testOver)
		_ = listener.Close()
	})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(io.Discard, conn)
		close(ended)
		<-testOver
	}()
	return listener.Addr().String(), ended
}

func TestRevocationEndsATunnelTheClientHalfClosed(t *testing.T) {
	server, _ := startServer(t, `{}`, alice, bob)
	target, uploadEnded := silentTarget(t)
	client, handlerReturned := serveOverPipe(t, server, alice.Password)
	client.writeConnectTo(target, true)
	client.mustTunnel()
	client.halfClose()
	select {
	case <-uploadEnded:
	case <-time.After(2 * time.Second):
		t.Fatal("the client's half close never reached the target")
	}

	// Nothing reads the client any more, so only the session's context can end the tunnel.
	server.UpdateUsers([]tuic.TuicClientSettings{bob})

	expectHandlerReturned(t, handlerReturned, "the client was revoked")
}

func TestUDPStreamEndsWhileAReplyIsStillBeingWritten(t *testing.T) {
	server, _ := startServer(t, `{}`, alice)
	target := netip.MustParseAddrPort(relaytest.EchoUDP(t))
	client, handlerReturned := serveOverPipe(t, server, alice.Password)
	client.writeUDPHeader()
	client.mustTunnel()
	client.writePacket(target, []byte("a reply nobody finishes reading"))
	// One byte off the pipe proves the reply is being written and leaves that write blocked.
	if _, err := io.ReadFull(client.raw, make([]byte, 1)); err != nil {
		t.Fatalf("wait for the reply to start: %v", err)
	}

	client.halfClose()

	expectHandlerReturned(t, handlerReturned, "the client ended the UDP stream")
}

func waitPending(t *testing.T, server *Server, want int64) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); server.pending.Load() != want; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d connections await authentication, want %d", server.pending.Load(), want)
		}
	}
}

func TestConnectionsBeyondThePendingBoundAreDropped(t *testing.T) {
	relay := relaytest.Start(t)
	server := startServerWith(t, `{}`, relay.SocksRelay(testInboundID), func(s *Server) { s.pendingLimit = 2 }, alice)
	silent := make([]net.Conn, 2)
	for i := range silent {
		conn, err := net.Dial("tcp", server.Addr().String())
		if err != nil {
			t.Fatalf("dial silent connection: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		silent[i] = conn
	}
	waitPending(t, server, 2)

	overflow, err := net.Dial("tcp", server.Addr().String())
	if err != nil {
		t.Fatalf("dial overflow connection: %v", err)
	}
	t.Cleanup(func() { _ = overflow.Close() })
	expectDropped(t, overflow)

	_ = silent[0].Close()
	waitPending(t, server, 1)
	admitted := dialSnell(t, server, alice.Password, ObfsNone)
	admitted.writeConnectTo(relaytest.EchoTCP(t), false)
	admitted.mustTunnel()
	echoThrough(t, admitted, "a slot was freed")
}

// sourcedConn is the server end of an in-memory connection that reports a chosen peer address.
type sourcedConn struct {
	net.Conn
	remote net.Addr
}

func (c sourcedConn) RemoteAddr() net.Addr { return c.remote }

// serveFrom runs the connection handler for a client at source; the channel closes when it returns.
func serveFrom(t *testing.T, server *Server, source string) (net.Conn, <-chan struct{}) {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close() })
	remote := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(source))
	handlerReturned := make(chan struct{})
	go func() {
		defer close(handlerReturned)
		defer serverSide.Close()
		server.handle(sourcedConn{Conn: serverSide, remote: remote})
	}()
	return clientSide, handlerReturned
}

func TestOneSourceCannotFillThePendingPool(t *testing.T) {
	tests := []struct {
		name, crowded, sameSource, otherSource string
	}{
		{"IPv4 address", "198.51.100.7:40000", "198.51.100.7:40001", "198.51.100.8:40000"},
		{"IPv6 /64", "[2001:db8:0:1::7]:40000", "[2001:db8:0:1::8]:40000", "[2001:db8:0:2::7]:40000"},
		{"IPv4-mapped IPv6", "198.51.100.7:40000", "[::ffff:198.51.100.7]:40001", "198.51.100.8:40000"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			relay := relaytest.Start(t)
			server := startServerWith(t, `{}`, relay.SocksRelay(testInboundID), func(s *Server) {
				s.pendingLimit, s.pendingSourceLimit = 4, 2
			}, alice)
			var silent []net.Conn
			var silentReturned []<-chan struct{}
			for range 2 {
				conn, returned := serveFrom(t, server, test.crowded)
				silent, silentReturned = append(silent, conn), append(silentReturned, returned)
			}
			waitPending(t, server, 2)

			_, overflowReturned := serveFrom(t, server, test.sameSource)
			expectHandlerReturned(t, overflowReturned, "a third connection from a source with two pending")

			conn, _ := serveFrom(t, server, test.otherSource)
			admitted := newSnellClient(t, conn, alice.Password, ObfsNone)
			admitted.writeConnectTo(relaytest.EchoTCP(t), false)
			admitted.mustTunnel()
			echoThrough(t, admitted, "another source still gets in")

			for i, conn := range silent {
				_ = conn.Close()
				expectHandlerReturned(t, silentReturned[i], "its client closed")
			}
			server.pendingMu.Lock()
			defer server.pendingMu.Unlock()
			if len(server.pendingBySource) != 0 {
				t.Fatalf("pending counts left behind: %v", server.pendingBySource)
			}
		})
	}
}

// namedTarget is the one target whose replies domainSourceRelay names by domain.
var namedTarget = netip.MustParseAddrPort("192.0.2.1:9")

// domainSourceRelay is a SOCKS5 UDP relay that echoes each datagram back, naming a domain as the
// source of replies from namedTarget the way Xray restores the name the client dialled.
func domainSourceRelay(t *testing.T, domain string, port uint16) *tuic.SocksRelay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("domain relay: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	associate := func(control net.Conn) {
		defer control.Close()
		var greeting [4]byte
		if _, err := io.ReadFull(control, greeting[:]); err != nil {
			return
		}
		if _, err := control.Write([]byte{0x05, 0x00}); err != nil {
			return
		}
		var request [10]byte
		if _, err := io.ReadFull(control, request[:]); err != nil || request[1] != 0x03 {
			return
		}
		datagrams, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return
		}
		defer datagrams.Close()
		bound := []byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1}
		bound = binary.BigEndian.AppendUint16(bound, uint16(datagrams.LocalAddr().(*net.UDPAddr).Port))
		if _, err := control.Write(bound); err != nil {
			return
		}
		go func() {
			buf := make([]byte, 65535)
			for {
				n, from, err := datagrams.ReadFromUDP(buf)
				if err != nil {
					return
				}
				// The test only sends to IPv4 targets, whose SOCKS header is 10 bytes.
				if n < 10 || buf[3] != 0x01 {
					continue
				}
				target := netip.AddrPortFrom(netip.AddrFrom4([4]byte(buf[4:8])), binary.BigEndian.Uint16(buf[8:10]))
				if target != namedTarget {
					_, _ = datagrams.WriteToUDP(buf[:n], from)
					continue
				}
				reply := append([]byte{0, 0, 0, 0x03, byte(len(domain))}, domain...)
				reply = binary.BigEndian.AppendUint16(reply, port)
				_, _ = datagrams.WriteToUDP(append(reply, buf[10:n]...), from)
			}
		}()
		_, _ = io.Copy(io.Discard, control)
	}
	go func() {
		for {
			control, err := listener.Accept()
			if err != nil {
				return
			}
			go associate(control)
		}
	}()
	return &tuic.SocksRelay{InboundID: testInboundID, Addr: listener.Addr().String(), Password: "unused"}
}

func TestUDPReplyFromADomainSourceReachesTheClient(t *testing.T) {
	const domain, port = "media.example.test", 5353
	tests := []struct {
		name       string
		lookup     func(host string) ([]netip.Addr, error)
		wantSource string
	}{
		{"resolved", func(string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
		}, "203.0.113.9:5353"},
		{"resolved to IPv6", func(string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("2001:db8::9")}, nil
		}, "[2001:db8::9]:5353"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var lookups atomic.Int64
			var asked atomic.Value
			server := startServerWith(t, `{}`, domainSourceRelay(t, domain, port), func(s *Server) {
				s.lookupIP = func(_ context.Context, _, host string) ([]netip.Addr, error) {
					lookups.Add(1)
					asked.Store(host)
					return test.lookup(host)
				}
			}, alice)
			client := dialSnell(t, server, alice.Password, ObfsNone)
			client.writeUDPHeader()
			client.mustTunnel()

			for _, datagram := range []string{"first", "second"} {
				client.writePacket(namedTarget, []byte(datagram))
				source, payload, err := client.readPacket()
				if err != nil {
					t.Fatalf("read reply to %q: %v", datagram, err)
				}
				if source.String() != test.wantSource || string(payload) != datagram {
					t.Fatalf("reply = %q from %s, want %q from %s", payload, source, datagram, test.wantSource)
				}
			}
			if got := lookups.Load(); got != 1 || asked.Load() != domain {
				t.Fatalf("%d lookups, last for %v; want one lookup of %q for the whole stream", got, asked.Load(), domain)
			}
		})
	}
}

func expectPacket(t *testing.T, client *snellClient, wantSource, wantPayload string) {
	t.Helper()
	source, payload, err := client.readPacket()
	if err != nil {
		t.Fatalf("read reply %q: %v", wantPayload, err)
	}
	if source.String() != wantSource || string(payload) != wantPayload {
		t.Fatalf("reply = %q from %s, want %q from %s", payload, source, wantPayload, wantSource)
	}
}

func TestSlowSourceLookupHoldsBackOnlyThatDomainsReplies(t *testing.T) {
	lookupDone := make(chan struct{})
	server := startServerWith(t, `{}`, domainSourceRelay(t, "slow.example.test", 5353), func(s *Server) {
		s.lookupIP = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
			select {
			case <-lookupDone:
				return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}, alice)
	client := dialSnell(t, server, alice.Password, ObfsNone)
	client.writeUDPHeader()
	client.mustTunnel()
	client.writePacket(namedTarget, []byte("first"))
	client.writePacket(namedTarget, []byte("second"))
	client.writePacket(netip.MustParseAddrPort("192.0.2.2:9"), []byte("unnamed"))

	// Well inside the lookup timeout, so only a downlink that kept going delivers in time.
	_ = client.raw.SetReadDeadline(time.Now().Add(time.Second))
	expectPacket(t, client, "192.0.2.2:9", "unnamed")

	close(lookupDone)
	_ = client.raw.SetReadDeadline(time.Now().Add(clientDeadline))
	expectPacket(t, client, "203.0.113.9:5353", "first")
	expectPacket(t, client, "203.0.113.9:5353", "second")
}

func TestReplyFromAnUnresolvableDomainIsDropped(t *testing.T) {
	var lookups atomic.Int64
	server := startServerWith(t, `{}`, domainSourceRelay(t, "gone.example.test", 5353), func(s *Server) {
		s.lookupIP = func(context.Context, string, string) ([]netip.Addr, error) {
			lookups.Add(1)
			return nil, errors.New("no such host")
		}
	}, alice)
	client := dialSnell(t, server, alice.Password, ObfsNone)
	client.writeUDPHeader()
	client.mustTunnel()
	client.writePacket(namedTarget, []byte("first"))
	client.writePacket(namedTarget, []byte("second"))
	client.writePacket(netip.MustParseAddrPort("192.0.2.2:9"), []byte("unnamed"))

	expectPacket(t, client, "192.0.2.2:9", "unnamed")
	if got := lookups.Load(); got != 1 {
		t.Fatalf("%d lookups, want the failure remembered after one", got)
	}
}

func TestDefaultResolverNamesALoopbackSource(t *testing.T) {
	server := startServerWith(t, `{}`, domainSourceRelay(t, "localhost", 5353), nil, alice)
	client := dialSnell(t, server, alice.Password, ObfsNone)
	client.writeUDPHeader()
	client.mustTunnel()
	client.writePacket(namedTarget, []byte("ping"))
	source, payload, err := client.readPacket()
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if !source.Addr().IsLoopback() || source.Port() != 5353 || string(payload) != "ping" {
		t.Fatalf("reply = %q from %s, want %q from localhost's address, port 5353", payload, source, "ping")
	}
}

func TestReplySourcesForgetOneDomainAtATime(t *testing.T) {
	server, _ := startServer(t, `{}`, alice)
	server.lookupIP = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
	}
	var written int
	replies := newUDPReplies(context.Background(), server, &tuic.User{Email: alice.Email}, func([]byte) error {
		written++
		return nil
	}, func(int) {})
	for i := range maxResolvedSources + 1 {
		if err := replies.deliver(&tuic.Address{Host: fmt.Sprintf("d%d.test", i), Port: 53}, []byte("reply")); err != nil {
			t.Fatalf("deliver reply %d: %v", i, err)
		}
		replies.wait()
	}
	if len(replies.sources) != maxResolvedSources || written != maxResolvedSources+1 {
		t.Fatalf("%d domains remembered and %d replies written, want %d and %d",
			len(replies.sources), written, maxResolvedSources, maxResolvedSources+1)
	}
}

func TestRepliesWaitingOnLookupsAreBounded(t *testing.T) {
	tests := []struct {
		name        string
		host        func(i int) string
		payload     int
		replies     int
		wantLookups int64
		wantWritten int
	}{
		{"lookups in flight", func(i int) string { return fmt.Sprintf("d%d.test", i) }, 1, maxSourceLookups + 1, maxSourceLookups, maxSourceLookups},
		{"bytes queued", func(int) string { return "one.test" }, maxQueuedReplyBytes / 8, 9, 1, 8},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server, _ := startServer(t, `{}`, alice)
			lookupDone := make(chan struct{})
			var lookups atomic.Int64
			server.lookupIP = func(context.Context, string, string) ([]netip.Addr, error) {
				lookups.Add(1)
				<-lookupDone
				return []netip.Addr{netip.MustParseAddr("203.0.113.9")}, nil
			}
			var written atomic.Int64
			replies := newUDPReplies(context.Background(), server, &tuic.User{Email: alice.Email}, func([]byte) error {
				written.Add(1)
				return nil
			}, func(int) {})
			for i := range test.replies {
				if err := replies.deliver(&tuic.Address{Host: test.host(i), Port: 53}, make([]byte, test.payload)); err != nil {
					t.Fatalf("deliver reply %d: %v", i, err)
				}
			}
			close(lookupDone)
			replies.wait()
			if lookups.Load() != test.wantLookups || written.Load() != int64(test.wantWritten) {
				t.Fatalf("%d lookups and %d replies written, want %d and %d",
					lookups.Load(), written.Load(), test.wantLookups, test.wantWritten)
			}
		})
	}
}

func TestRepliesAreBilledOnlyWhenTheyReachTheClient(t *testing.T) {
	server, _ := startServer(t, `{}`, alice)
	server.lookupIP = func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("no such host") }
	var billed int
	replies := newUDPReplies(context.Background(), server, &tuic.User{Email: alice.Email}, func([]byte) error { return nil }, func(n int) { billed += n })
	for _, reply := range []struct {
		source  *tuic.Address
		payload int
	}{
		{&tuic.Address{Type: tuic.AddrTypeIPv4, IP: net.IPv4(203, 0, 113, 1), Host: "203.0.113.1", Port: 53}, 100},
		{&tuic.Address{Type: tuic.AddrTypeIPv4, IP: net.IPv4(203, 0, 113, 1), Host: "203.0.113.1", Port: 53}, maxUDPDatagram - 100},
		{&tuic.Address{Type: tuic.AddrTypeDomain, Host: "unresolvable.test", Port: 53}, 200},
	} {
		if err := replies.deliver(reply.source, make([]byte, reply.payload)); err != nil {
			t.Fatal(err)
		}
	}
	replies.wait()
	if billed != 100 {
		t.Fatalf("billed %d bytes, want only the 100 that were delivered", billed)
	}
}
