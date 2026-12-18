package juicity

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// Encode the client's wire bytes independently of the server's address codec.
func clientAddress(target string) []byte {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		panic(err)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		panic(err)
	}
	var header []byte
	switch ip, err := netip.ParseAddr(host); {
	case err != nil:
		header = append(header, 3, byte(len(host)))
		header = append(header, host...)
	case ip.Is4():
		header = append(header, 1)
		header = append(header, ip.AsSlice()...)
	default:
		header = append(header, 4)
		header = append(header, ip.AsSlice()...)
	}
	return binary.BigEndian.AppendUint16(header, uint16(number))
}

func tcpHeader(target string) []byte {
	return append([]byte{1}, clientAddress(target)...)
}

func udpPacket(target string, payload []byte) []byte {
	header := binary.BigEndian.AppendUint16(clientAddress(target), uint16(len(payload)))
	return append(header, payload...)
}

func writeBytes(t *testing.T, w io.Writer, data []byte) {
	t.Helper()
	if n, err := w.Write(data); err != nil || n != len(data) {
		t.Fatalf("wrote %d/%d bytes: %v", n, len(data), err)
	}
}

func expectBytes(t *testing.T, r io.Reader, want []byte) {
	t.Helper()
	got := make([]byte, len(want))
	n, err := io.ReadFull(r, got)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read %x (%v), want %x", got[:n], err, want)
	}
}

func checkPayloadTraffic(t *testing.T, server *Server, up, down int64) {
	t.Helper()
	want := []tuic.ClientTrafficDelta{{
		InboundID: 42, TrafficID: alice.TrafficID, Email: alice.Email, UUID: alice.UUID, Up: up, Down: down,
	}}
	if got := server.CollectClientTraffic(); !slices.Equal(got, want) {
		t.Fatalf("client traffic = %+v, want %+v", got, want)
	}
}

func TestTCPServerFirstAndReplyAfterClientFIN(t *testing.T) {
	server, relay := startServer(t)
	conn := dial(t, server)
	authenticate(t, conn, alice)
	var targets, users []string
	for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
		t.Run(host, func(t *testing.T) {
			addr, err := net.ResolveTCPAddr("tcp", net.JoinHostPort(host, "0"))
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.ListenTCP("tcp", addr)
			if err != nil && host == "::1" {
				t.Skipf("IPv6 loopback unavailable: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			deadline := time.Now().Add(5 * time.Second)
			_ = listener.SetDeadline(deadline)
			target := net.JoinHostPort(host, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
			stream := openStream(t, conn)
			writeBytes(t, stream, tcpHeader(target))
			upstream, err := listener.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			defer upstream.Close()
			_ = upstream.SetDeadline(deadline)
			writeBytes(t, upstream, []byte("ready"))
			expectBytes(t, stream, []byte("ready"))

			since := time.Now()
			writeBytes(t, stream, []byte("request"))
			if err := stream.Close(); err != nil {
				t.Fatal(err)
			}
			if body, err := io.ReadAll(upstream); err != nil || string(body) != "request" {
				t.Fatalf("before FIN got %q (%v), want request and EOF", body, err)
			}
			writeBytes(t, upstream, []byte("reply"))
			if err := upstream.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if body, err := io.ReadAll(stream); err != nil || string(body) != "reply" {
				t.Fatalf("after FIN got %q (%v), want reply and EOF", body, err)
			}
			if active := server.GetActiveEmails(time.Since(since)); !slices.Equal(active, []string{alice.Email}) {
				t.Errorf("active users during transfer = %v, want %s", active, alice.Email)
			}
			targets = append(targets, target)
			users = append(users, alice.Email)
			checkPayloadTraffic(t, server, 7, 10)
		})
	}
	if got := relay.Targets(); !slices.Equal(got, targets) {
		t.Errorf("SOCKS CONNECT targets = %v, want %v", got, targets)
	}
	if got := relay.Users(); !slices.Equal(got, users) {
		t.Errorf("SOCKS users = %v, want %v", got, users)
	}
}

func TestUDPReusesAssociationAcrossDestinationsAndReturnsActualSources(t *testing.T) {
	server, relay := startServer(t)
	conn := dial(t, server)
	authenticate(t, conn, alice)
	stream := openUDP(t, conn)
	for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
		t.Run(host, func(t *testing.T) {
			addr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, "0"))
			if err != nil {
				t.Fatal(err)
			}
			endpoint, err := net.ListenUDP("udp", addr)
			if err != nil && host == "::1" {
				t.Skipf("IPv6 loopback unavailable: %v", err)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer endpoint.Close()
			_ = endpoint.SetDeadline(time.Now().Add(5 * time.Second))
			target := net.JoinHostPort(host, strconv.Itoa(endpoint.LocalAddr().(*net.UDPAddr).Port))
			request := bytes.Repeat([]byte(host), 100)
			writeBytes(t, stream, udpPacket(target, request))
			var buffer [2048]byte
			n, from, err := endpoint.ReadFromUDP(buffer[:])
			if err != nil || !bytes.Equal(buffer[:n], request) {
				t.Fatalf("UDP target received %d bytes (%v), want %d bytes of request", n, err, len(request))
			}
			reply := []byte("response from " + host)
			if _, err := endpoint.WriteToUDP(reply, from); err != nil {
				t.Fatal(err)
			}
			expectBytes(t, stream, udpPacket(endpoint.LocalAddr().String(), reply))
			checkPayloadTraffic(t, server, int64(len(request)), int64(len(reply)))
		})
	}
	if got := relay.Users(); !slices.Equal(got, []string{alice.Email}) {
		t.Fatalf("SOCKS users = %v, want one UDP association for %s", got, alice.Email)
	}
}
