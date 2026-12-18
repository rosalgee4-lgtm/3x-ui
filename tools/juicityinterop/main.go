// Interop probe: dials a target through the reference Juicity client dialer and checks an echo.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/daeuniverse/outbound/protocol"
	"github.com/daeuniverse/outbound/protocol/direct"
	"github.com/daeuniverse/outbound/protocol/juicity"
)

func main() {
	server := flag.String("server", "", "host:port")
	id := flag.String("uuid", "", "")
	password := flag.String("password", "", "")
	target := flag.String("target", "", "tcp echo host:port")
	udpTarget := flag.String("udp", "", "udp echo host:port")
	rounds := flag.Int("rounds", 1, "sequential tcp dials")
	size := flag.Int("size", 64, "payload bytes")
	flag.Parse()

	dialer, err := juicity.NewDialer(direct.SymmetricDirect, protocol.Header{
		ProxyAddress: *server,
		Feature1:     "bbr",
		TlsConfig:    &tls.Config{NextProtos: []string{"h3"}, MinVersion: tls.VersionTLS13, ServerName: "juicity.test", InsecureSkipVerify: true},
		User:         *id,
		Password:     *password,
		IsClient:     true,
	})
	if err != nil {
		fail("build dialer", err)
	}
	if *target != "" {
		for round := 0; round < *rounds; round++ {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			conn, err := dialer.DialContext(ctx, "tcp", *target)
			if err != nil {
				fail(fmt.Sprintf("tcp dial round %d", round), err)
			}
			if err := echo(conn, *size); err != nil {
				fail(fmt.Sprintf("tcp round %d", round), err)
			}
			cancel()
		}
		fmt.Printf("TCP_OK rounds=%d size=%d\n", *rounds, *size)
	}
	if *udpTarget != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, err := dialer.DialContext(ctx, "udp", *udpTarget)
		if err != nil {
			fail("udp dial", err)
		}
		if err := udpEcho(conn); err != nil {
			fail("udp", err)
		}
		fmt.Println("UDP_OK")
	}
}

// probeConn is the part of the dialer's connection the probe uses.
type probeConn interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

func echo(conn probeConn, size int) error {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	payload := bytes.Repeat([]byte("interop-"), size/8+1)[:size]
	writeErr := make(chan error, 1)
	go func() {
		const step = 16384
		for offset := 0; offset < len(payload); offset += step {
			end := min(offset+step, len(payload))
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
	return nil
}

// udpEcho retries the datagram like any UDP client would: loopback drops datagrams under load.
func udpEcho(conn probeConn) error {
	defer conn.Close()
	payload := []byte("udp-interop")
	deadline := time.Now().Add(10 * time.Second)
	buffer := make([]byte, 2048)
	for attempt := 1; ; attempt++ {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.Write(payload); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		n, err := conn.Read(buffer)
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() && time.Now().Before(deadline) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read after %d attempt(s): %w", attempt, err)
		}
		if !bytes.Equal(buffer[:n], payload) {
			return fmt.Errorf("echo mismatch")
		}
		if attempt > 1 {
			fmt.Printf("UDP_RETRIED attempts=%d\n", attempt)
		}
		return nil
	}
}

func fail(step string, err error) {
	fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", step, err)
	os.Exit(1)
}
