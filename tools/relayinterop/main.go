// Interop probe: dials a target through a real mihomo outbound (snell or anytls) and checks an echo.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"time"

	"github.com/metacubex/mihomo/adapter/outbound"
	C "github.com/metacubex/mihomo/constant"
)

func main() {
	proto := flag.String("proto", "snell", "snell|anytls")
	server := flag.String("server", "127.0.0.1", "")
	port := flag.Int("port", 0, "")
	secret := flag.String("secret", "", "psk or password")
	version := flag.Int("version", 4, "snell version")
	obfs := flag.String("obfs", "", "snell obfs mode")
	reuse := flag.Bool("reuse", false, "snell reuse")
	target := flag.String("target", "", "tcp echo host:port")
	udpTarget := flag.String("udp", "", "udp echo host:port")
	rounds := flag.Int("rounds", 1, "sequential tcp dials")
	size := flag.Int("size", 64, "payload bytes")
	udpDelay := flag.Duration("udp-delay", 0, "wait between opening the UDP socket and its first datagram")
	flag.Parse()

	var proxy C.ProxyAdapter
	var err error
	switch *proto {
	case "snell":
		option := outbound.SnellOption{Name: "probe", Server: *server, Port: *port, Psk: *secret, Version: *version, UDP: true, Reuse: *reuse}
		if *obfs != "" {
			option.ObfsOpts = map[string]any{"mode": *obfs, "host": "bing.com"}
		}
		proxy, err = outbound.NewSnell(option)
	case "anytls":
		proxy, err = outbound.NewAnyTLS(outbound.AnyTLSOption{Name: "probe", Server: *server, Port: *port, Password: *secret, SkipCertVerify: true, UDP: true, SNI: "anytls.test"})
	default:
		err = fmt.Errorf("unknown proto %q", *proto)
	}
	if err != nil {
		fail("build outbound", err)
	}

	if *target != "" {
		for round := 0; round < *rounds; round++ {
			if err := tcpEcho(proxy, *target, *size); err != nil {
				fail(fmt.Sprintf("tcp round %d", round), err)
			}
		}
		fmt.Printf("TCP_OK rounds=%d size=%d\n", *rounds, *size)
	}
	if *udpTarget != "" {
		if err := udpEcho(proxy, *udpTarget, *udpDelay); err != nil {
			fail("udp", err)
		}
		fmt.Println("UDP_OK")
	}
}

func metadata(network C.NetWork, hostport string) (*C.Metadata, error) {
	host, portText, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, err
	}
	meta := &C.Metadata{NetWork: network, Type: C.INNER, DstPort: uint16(port)}
	if ip, err := netip.ParseAddr(host); err == nil {
		meta.DstIP = ip
	} else {
		meta.Host = host
	}
	return meta, nil
}

func tcpEcho(proxy C.ProxyAdapter, target string, size int) error {
	meta, err := metadata(C.TCP, target)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := proxy.DialContext(ctx, meta)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	payload := bytes.Repeat([]byte("interop-"), size/8+1)[:size]
	// A relay copies in buffer-sized writes while reading, so the probe does the same.
	writeErr := make(chan error, 1)
	go func() {
		for offset := 0; offset < len(payload); offset += 16384 {
			end := min(offset+16384, len(payload))
			if _, err := conn.Write(payload[offset:end]); err != nil {
				writeErr <- err
				return
			}
		}
		writeErr <- nil
	}()
	echoed := make([]byte, size)
	if _, err := io.ReadFull(conn, echoed); err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if err := <-writeErr; err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if !bytes.Equal(echoed, payload) {
		return fmt.Errorf("echo mismatch")
	}
	// Finish like a relay: end the upload, then read the server's end of stream before closing.
	if half, ok := upstreamOf(conn).(interface{ CloseWrite() error }); ok {
		if err := half.CloseWrite(); err != nil {
			return fmt.Errorf("close write: %w", err)
		}
		if _, err := io.Copy(io.Discard, conn); err != nil {
			return fmt.Errorf("drain: %w", err)
		}
	}
	return nil
}

func udpEcho(proxy C.ProxyAdapter, target string, delay time.Duration) error {
	meta, err := metadata(C.UDP, target)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := proxy.ListenPacketContext(ctx, meta)
	if err != nil {
		return fmt.Errorf("listen packet: %w", err)
	}
	defer conn.Close()
	// A lazy client sends its UDP-over-TCP header only with the first datagram.
	time.Sleep(delay)
	addr, err := net.ResolveUDPAddr("udp", target)
	if err != nil {
		return err
	}
	// UDP may drop a datagram, as loopback does under load; retry like any UDP client would.
	deadline := time.Now().Add(10 * time.Second)
	buffer := make([]byte, 2048)
	for attempt := 1; ; attempt++ {
		_ = conn.SetDeadline(time.Now().Add(udpRetryInterval))
		if _, err := conn.WriteTo([]byte("udp-interop"), addr); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		n, _, err := conn.ReadFrom(buffer)
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() && time.Now().Before(deadline) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read after %d attempt(s): %w", attempt, err)
		}
		if string(buffer[:n]) != "udp-interop" {
			return fmt.Errorf("echo mismatch: %q", buffer[:n])
		}
		if attempt > 1 {
			fmt.Printf("UDP_RETRIED attempts=%d\n", attempt)
		}
		return nil
	}
}

const udpRetryInterval = 2 * time.Second

func fail(step string, err error) {
	fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", step, err)
	os.Exit(1)
}

// upstreamOf unwraps mihomo's connection wrappers down to the protocol connection.
func upstreamOf(conn any) any {
	for {
		if _, ok := conn.(interface{ CloseWrite() error }); ok {
			return conn
		}
		wrapper, ok := conn.(interface{ Upstream() any })
		if !ok {
			return conn
		}
		conn = wrapper.Upstream()
	}
}
