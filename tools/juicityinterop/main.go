// Interop probe: dials a target through the reference Juicity client dialer and checks an echo.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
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
			if err := echo(conn, *size, true); err != nil {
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
		if err := echo(conn, 64, false); err != nil {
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

func echo(conn probeConn, size int, stream bool) error {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	payload := bytes.Repeat([]byte("interop-"), size/8+1)[:size]
	writeErr := make(chan error, 1)
	go func() {
		step := len(payload)
		if stream {
			step = 16384
		}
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
	if stream {
		if _, err := io.ReadFull(conn, echoed); err != nil {
			return fmt.Errorf("read: %w", err)
		}
	} else {
		n, err := conn.Read(echoed)
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		echoed = echoed[:n]
	}
	if err := <-writeErr; err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if !bytes.Equal(echoed, payload) {
		return fmt.Errorf("echo mismatch")
	}
	return nil
}

func fail(step string, err error) {
	fmt.Fprintf(os.Stderr, "FAIL %s: %v\n", step, err)
	os.Exit(1)
}
