package juicity

import (
	"bytes"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// Drive the SOCKS peer directly for resets and domain replies that an echo server cannot produce.
func dialWithSOCKSPeer(t *testing.T) (*Server, *quic.Conn, *net.TCPListener) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	s := startWithRelay(t, testInstance(t), &tuic.SocksRelay{Addr: listener.Addr().String()})
	conn := dial(t, s)
	authenticate(t, conn, alice)
	return s, conn, listener
}

func acceptSOCKS(t *testing.T, listener *net.TCPListener, command byte, target, bound string) *net.TCPConn {
	t.Helper()
	_ = listener.SetDeadline(time.Now().Add(testTimeout))
	control, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = control.Close() })
	_ = control.SetDeadline(time.Now().Add(testTimeout))
	expectBytes(t, control, []byte{5, 2, 0, 2})
	writeBytes(t, control, []byte{5, 0})
	expectBytes(t, control, append([]byte{5, command, 0}, clientAddress(target)...))
	writeBytes(t, control, append([]byte{5, 0, 0}, clientAddress(bound)...))
	return control
}

func TestTCPResetIsNotCleanEOF(t *testing.T) {
	_, conn, listener := dialWithSOCKSPeer(t)
	stream := openStream(t, conn)
	const target = "192.0.2.1:80"
	writeBytes(t, stream, tcpHeader(target))
	upstream := acceptSOCKS(t, listener, 1, target, "127.0.0.1:8000")
	writeBytes(t, upstream, []byte("partial"))
	expectBytes(t, stream, []byte("partial"))
	if err := upstream.SetLinger(0); err != nil {
		t.Fatal(err)
	}
	if err := upstream.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(stream); len(data) != 0 || !errors.Is(err, &quic.StreamError{StreamID: stream.StreamID(), Remote: true, ErrorCode: 1}) {
		t.Fatalf("after relay RST got %q and %v, want remote stream reset", data, err)
	}
}

func TestUDPDomainReplyUsesIPAndSkipsUnresolvableSources(t *testing.T) {
	s, conn, listener := dialWithSOCKSPeer(t)
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(testTimeout))
	stream := openUDP(t, conn)
	const target = "localhost:5353"
	writeBytes(t, stream, udpPacket(target, []byte("request")))
	acceptSOCKS(t, listener, 3, "0.0.0.0:0", peer.LocalAddr().String())
	var buf [128]byte
	n, from, err := peer.ReadFromUDP(buf[:])
	want := append(append([]byte{0, 0, 0}, clientAddress(target)...), "request"...)
	if err != nil || !bytes.Equal(buf[:n], want) {
		t.Fatalf("SOCKS request %x (%v), want domain target %x", buf[:n], err, want)
	}
	for _, packet := range []struct{ source, body string }{{"bad\x00name:5353", "drop"}, {target, "reply"}} {
		reply := append(append([]byte{0, 0, 0}, clientAddress(packet.source)...), packet.body...)
		if _, err := peer.WriteToUDP(reply, from); err != nil {
			t.Fatal(err)
		}
	}
	var kind [1]byte
	if _, err := io.ReadFull(stream, kind[:]); err != nil {
		t.Fatal(err)
	}
	switch kind[0] {
	case 1:
		expectBytes(t, stream, udpPacket("127.0.0.1:5353", []byte("reply"))[1:])
	case 4:
		expectBytes(t, stream, udpPacket("[::1]:5353", []byte("reply"))[1:])
	default:
		t.Fatalf("got source type %d, want an IP for localhost", kind[0])
	}
	checkPayloadTraffic(t, s, 7, 5)
}

func TestUDPInvalidDestinationDoesNotEndAssociation(t *testing.T) {
	s, relay := startServer(t)
	conn := dial(t, s)
	authenticate(t, conn, alice)
	stream := openUDP(t, conn)
	first := udpPacket(relaytest.EchoUDP(t), []byte("first"))
	writeBytes(t, stream, first)
	expectBytes(t, stream, first)
	bad := udpPacket("127.0.0.1:0", []byte("drop"))
	oversized := udpPacket("127.0.0.1:53", make([]byte, 65535))
	next := udpPacket(relaytest.EchoUDP(t), []byte("next"))
	writeBytes(t, stream, bytes.Join([][]byte{bad, oversized, next}, nil))
	expectBytes(t, stream, next)
	if got := relay.Users(); !slices.Equal(got, []string{alice.Email}) {
		t.Fatalf("SOCKS users = %v, want one association", got)
	}
	checkPayloadTraffic(t, s, 9, 9)
}
