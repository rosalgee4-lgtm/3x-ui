// Package relaytest stands in for Xray's loopback SOCKS5 relay inbound in protocol server tests.
package relaytest

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// Relay is a real SOCKS5 server: CONNECT dials the target, UDP ASSOCIATE forwards datagrams.
type Relay struct {
	Password string

	listener net.Listener
	mu       sync.Mutex
	users    []string
	targets  []string
}

// Start listens on a free loopback port and stops with the test.
func Start(t testing.TB) *Relay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("relaytest: listen: %v", err)
	}
	relay := &Relay{Password: "relay-test-password", listener: listener}
	t.Cleanup(func() { _ = listener.Close() })
	go relay.serve()
	return relay
}

// SocksRelay is what a protocol server receives from the manager; no gate means always ready.
func (r *Relay) SocksRelay(inboundID int) *tuic.SocksRelay {
	return &tuic.SocksRelay{InboundID: inboundID, Addr: r.listener.Addr().String(), Password: r.Password}
}

// Users lists the SOCKS usernames that authenticated, in order.
func (r *Relay) Users() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.users...)
}

// Targets lists the CONNECT destinations requested, in order, as host:port.
func (r *Relay) Targets() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.targets...)
}

func (r *Relay) serve() {
	for {
		conn, err := r.listener.Accept()
		if err != nil {
			return
		}
		go r.handle(conn)
	}
}

func (r *Relay) handle(conn net.Conn) {
	defer conn.Close()
	var greeting [2]byte
	if _, err := io.ReadFull(conn, greeting[:]); err != nil || greeting[0] != 0x05 {
		return
	}
	if _, err := io.CopyN(io.Discard, conn, int64(greeting[1])); err != nil {
		return
	}
	if _, err := conn.Write([]byte{0x05, 0x02}); err != nil {
		return
	}
	user, password, err := readAuth(conn)
	if err != nil {
		return
	}
	if password != r.Password {
		_, _ = conn.Write([]byte{0x01, 0x01})
		return
	}
	if _, err := conn.Write([]byte{0x01, 0x00}); err != nil {
		return
	}
	r.mu.Lock()
	r.users = append(r.users, user)
	r.mu.Unlock()

	var request [4]byte
	if _, err := io.ReadFull(conn, request[:]); err != nil {
		return
	}
	target, err := readTarget(conn, request[3])
	if err != nil {
		return
	}
	switch request[1] {
	case 0x01:
		r.connect(conn, target)
	case 0x03:
		r.associate(conn)
	default:
		_, _ = conn.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	}
}

func readAuth(conn net.Conn) (user, password string, err error) {
	var head [2]byte
	if _, err = io.ReadFull(conn, head[:]); err != nil {
		return "", "", err
	}
	name := make([]byte, head[1])
	if _, err = io.ReadFull(conn, name); err != nil {
		return "", "", err
	}
	var size [1]byte
	if _, err = io.ReadFull(conn, size[:]); err != nil {
		return "", "", err
	}
	secret := make([]byte, size[0])
	if _, err = io.ReadFull(conn, secret); err != nil {
		return "", "", err
	}
	return string(name), string(secret), nil
}

func readTarget(reader io.Reader, kind byte) (string, error) {
	var host string
	switch kind {
	case 0x01:
		var ip [4]byte
		if _, err := io.ReadFull(reader, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	case 0x04:
		var ip [16]byte
		if _, err := io.ReadFull(reader, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	case 0x03:
		var size [1]byte
		if _, err := io.ReadFull(reader, size[:]); err != nil {
			return "", err
		}
		name := make([]byte, size[0])
		if _, err := io.ReadFull(reader, name); err != nil {
			return "", err
		}
		host = string(name)
	default:
		return "", errors.New("relaytest: unknown address type")
	}
	var port [2]byte
	if _, err := io.ReadFull(reader, port[:]); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))), nil
}

func (r *Relay) connect(conn net.Conn, target string) {
	r.mu.Lock()
	r.targets = append(r.targets, target)
	r.mu.Unlock()
	upstream, err := net.Dial("tcp", target)
	if err != nil {
		_, _ = conn.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	if _, err := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, conn)
		if tcp, ok := upstream.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(conn, upstream)
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	<-done
}

// associate relays datagrams until the control connection closes, as RFC 1928 requires.
func (r *Relay) associate(control net.Conn) {
	inner, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return
	}
	defer inner.Close()
	outer, err := net.ListenUDP("udp", nil)
	if err != nil {
		return
	}
	defer outer.Close()

	reply := []byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0}
	binary.BigEndian.PutUint16(reply[8:], uint16(inner.LocalAddr().(*net.UDPAddr).Port))
	if _, err := control.Write(reply); err != nil {
		return
	}

	var clientMu sync.Mutex
	var client *net.UDPAddr
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := inner.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n < 4 {
				continue
			}
			clientMu.Lock()
			client = from
			clientMu.Unlock()
			body := &sliceReader{data: buf[4:n]}
			target, err := readTarget(body, buf[3])
			if err != nil {
				continue
			}
			resolved, err := net.ResolveUDPAddr("udp", target)
			if err != nil {
				continue
			}
			_, _ = outer.WriteToUDP(body.data, resolved)
		}
	}()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := outer.ReadFromUDP(buf)
			if err != nil {
				return
			}
			clientMu.Lock()
			to := client
			clientMu.Unlock()
			if to == nil {
				continue
			}
			packet := []byte{0, 0, 0}
			if ip4 := from.IP.To4(); ip4 != nil {
				packet = append(packet, 0x01)
				packet = append(packet, ip4...)
			} else {
				packet = append(packet, 0x04)
				packet = append(packet, from.IP.To16()...)
			}
			packet = binary.BigEndian.AppendUint16(packet, uint16(from.Port))
			packet = append(packet, buf[:n]...)
			_, _ = inner.WriteToUDP(packet, to)
		}
	}()
	_, _ = io.Copy(io.Discard, control)
}

type sliceReader struct{ data []byte }

func (s *sliceReader) Read(p []byte) (int, error) {
	if len(s.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.data)
	s.data = s.data[n:]
	return n, nil
}

// EchoTCP serves a TCP echo target and returns its address.
func EchoTCP(t testing.TB) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("relaytest: echo listen: %v", err)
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
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return listener.Addr().String()
}

// EchoUDP serves a UDP echo target and returns its address.
func EchoUDP(t testing.TB) string {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("relaytest: echo udp listen: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = conn.WriteToUDP(buf[:n], from)
		}
	}()
	return conn.LocalAddr().String()
}
