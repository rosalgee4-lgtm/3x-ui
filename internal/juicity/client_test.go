package juicity

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/quic-go/quic-go"
	"github.com/xtls/xray-core/common/protocol/tls/cert"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const testTimeout = 5 * time.Second

var alice = tuic.TuicClientSettings{
	UUID: "44e420b6-c924-492b-912f-7fa107654a3f", Password: "alice-secret", Email: "alice@example.test", TrafficID: 17,
}

func testInstance(t *testing.T) tuic.Instance {
	t.Helper()
	pair, err := cert.Generate(nil, cert.DNSNames("juicity.test"))
	if err != nil {
		t.Fatal(err)
	}
	certificate, key := pair.ToPEM()
	settings, err := json.Marshal(map[string]any{
		"security": "tls",
		"tlsSettings": map[string]any{
			"alpn": []string{"h2", "http/1.1"},
			"certificates": []map[string]any{{
				"certificate": strings.Split(string(certificate), "\n"),
				"key":         strings.Split(string(key), "\n"),
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return tuic.Instance{
		Id: 42, Protocol: model.Juicity, Listen: "127.0.0.1", LogLevel: "error",
		StreamSettings: string(settings), Clients: []tuic.TuicClientSettings{alice},
	}
}

func startServer(t *testing.T, configure ...func(*Server)) (*Server, *relaytest.Relay) {
	t.Helper()
	instance := testInstance(t)
	relay := relaytest.Start(t)
	return startWithRelay(t, instance, relay.SocksRelay(instance.Id), configure...), relay
}

func startWithRelay(t *testing.T, instance tuic.Instance, relay *tuic.SocksRelay, configure ...func(*Server)) *Server {
	t.Helper()
	s, err := NewServer(instance, relay)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	for _, f := range configure {
		f(s)
	}
	if err := s.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return s
}

func dial(t *testing.T, s *Server) *quic.Conn {
	t.Helper()
	conn, err := tryDial(t, s)
	if err != nil {
		t.Fatalf("QUIC handshake: %v", err)
	}
	return conn
}

func tryDial(t *testing.T, s *Server) (*quic.Conn, error) {
	t.Helper()
	leaf, err := x509.ParseCertificate(s.tlsConfig.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	conn, err := quic.DialAddr(ctx, s.Addr().String(), &tls.Config{
		NextProtos: []string{"h3"}, ServerName: "juicity.test", RootCAs: roots,
	}, nil)
	if err == nil {
		t.Cleanup(func() { _ = conn.CloseWithError(0, "") })
	}
	return conn, err
}

func authFrame(t *testing.T, conn *quic.Conn, client tuic.TuicClientSettings, textLabel bool) []byte {
	t.Helper()
	id := uuid.MustParse(client.UUID)
	label := string(id[:])
	if textLabel {
		label = client.UUID
	}
	state := conn.ConnectionState().TLS
	token, err := state.ExportKeyingMaterial(label, []byte(client.Password), 32)
	if err != nil {
		t.Fatal(err)
	}
	return append(append([]byte{0, 0}, id[:]...), token...)
}

func sendAuth(t *testing.T, conn *quic.Conn, frame []byte) *quic.SendStream {
	t.Helper()
	stream, err := conn.OpenUniStream()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Write(frame); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	return stream
}

func authenticate(t *testing.T, conn *quic.Conn, client tuic.TuicClientSettings) {
	t.Helper()
	stream := sendAuth(t, conn, authFrame(t, conn, client, false))
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
}

func openStream(t *testing.T, conn *quic.Conn) *quic.Stream {
	t.Helper()
	stream, err := conn.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatal(err)
	}
	return stream
}

func openUDP(t *testing.T, conn *quic.Conn) *quic.Stream {
	t.Helper()
	stream := openStream(t, conn)
	writeBytes(t, stream, []byte{3, 1, 0, 0, 0, 0, 0, 0})
	return stream
}
