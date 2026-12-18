package relaysrv_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

func realityStream(t *testing.T, mutate func(settings map[string]any)) string {
	t.Helper()
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{
		"target":      "example.test:443",
		"serverNames": []string{"example.test"},
		"privateKey":  base64.RawURLEncoding.EncodeToString(private.Bytes()),
		"shortIds":    []string{"0123456789abcdef"},
	}
	if mutate != nil {
		mutate(settings)
	}
	stream, err := json.Marshal(map[string]any{"security": "reality", "realitySettings": settings})
	if err != nil {
		t.Fatal(err)
	}
	return string(stream)
}

func TestCheckRealityNamesWhatIsMissingAndNeverQuotesTheKey(t *testing.T) {
	const leakedKey = "not-a-real-x25519-private-key-value"
	for _, tt := range []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{"complete settings", nil, ""},
		{"no target", func(s map[string]any) { delete(s, "target") }, "reality: target is required"},
		{"no private key", func(s map[string]any) { delete(s, "privateKey") }, "reality: private key is required"},
		{"no server names", func(s map[string]any) { s["serverNames"] = []string{} }, "reality: at least one server name is required"},
		{"key log requested", func(s map[string]any) { s["masterKeyLog"] = "/tmp/keys.log" }, "reality: masterKeyLog is not supported on this inbound"},
		{"malformed private key", func(s map[string]any) { s["privateKey"] = leakedKey }, "reality: settings are invalid, check the target, private key, server names and short ids"},
		{"malformed short id", func(s map[string]any) { s["shortIds"] = []string{"zz"} }, "reality: settings are invalid, check the target, private key, server names and short ids"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := relaysrv.CheckReality(realityStream(t, tt.mutate))
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Fatalf("err = %q, want %q", got, tt.want)
			}
			if strings.Contains(got, leakedKey) {
				t.Fatal("the error quotes the private key")
			}
		})
	}
	if err := relaysrv.CheckReality(`{"security":"tls"}`); err != nil {
		t.Fatalf("a TLS stream is not REALITY's to check: %v", err)
	}
}

func pemPair(t *testing.T, name string) (certificate, key []string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	lines := func(kind string, body []byte) []string {
		return strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: body}))), "\n")
	}
	return lines("CERTIFICATE", der), lines("EC PRIVATE KEY", keyDER)
}

func TestLoadSecurityServesOnlyHandshakeCertificates(t *testing.T) {
	serverCert, serverKey := pemPair(t, "server.test")
	authorityCert, _ := pemPair(t, "authority.test")
	stream := func(entries ...map[string]any) string {
		raw, err := json.Marshal(map[string]any{"security": "tls", "tlsSettings": map[string]any{"certificates": entries}})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	authority := map[string]any{"certificate": authorityCert, "usage": "verify"}

	security, err := relaysrv.LoadSecurity(stream(authority, map[string]any{"certificate": serverCert, "key": serverKey}), []string{"h2"})
	if err != nil {
		t.Fatalf("a key-less verify entry beside a server pair was refused: %v", err)
	}
	if got := len(security.TLSConfig().Certificates); got != 1 {
		t.Fatalf("server certificates = %d, want only the handshake pair", got)
	}
	if protos := security.TLSConfig().NextProtos; !slices.Equal(protos, []string{"h2"}) {
		t.Fatalf("ALPN = %v, want the caller's default", protos)
	}

	if _, err := relaysrv.LoadSecurity(stream(authority), nil); err == nil || err.Error() != "tls: no server certificate configured" {
		t.Fatalf("err = %v, want a stream with only a verify entry refused", err)
	}
}

func newBase(t *testing.T) (*relaysrv.Base, *tuic.User) {
	t.Helper()
	client := tuic.TuicClientSettings{UUID: "a0000000-0000-4000-8000-000000000001", Password: "secret", Email: "alice@example.test"}
	var users []*tuic.User
	base := relaysrv.NewBase(relaysrv.Options{
		Name:     "test",
		Instance: tuic.Instance{Id: 3, Clients: []tuic.TuicClientSettings{client}},
		Relay:    relaytest.Start(t).SocksRelay(3),
		Reindex:  func(current []*tuic.User) { users = current },
	})
	t.Cleanup(func() { _ = base.Shutdown() })
	if len(users) != 1 {
		t.Fatalf("indexed users = %d, want 1", len(users))
	}
	return base, users[0]
}

func TestDialUDPStopsAtTheClientsRelayCapAndReleasesOnClose(t *testing.T) {
	base, user := newBase(t)
	var open []*relaysrv.UDPSession
	for {
		session, err := base.DialUDP(context.Background(), user)
		if errors.Is(err, relaysrv.ErrUDPRelayLimit) {
			break
		}
		if err != nil {
			t.Fatalf("dial %d: %v", len(open), err)
		}
		open = append(open, session)
		if len(open) > 4096 {
			t.Fatal("no cap on one client's UDP relays")
		}
	}
	_ = open[0].Close()
	_ = open[0].Close()
	replacement, err := base.DialUDP(context.Background(), user)
	if err != nil {
		t.Fatalf("a closed relay did not free its slot: %v", err)
	}
	if _, err := base.DialUDP(context.Background(), user); !errors.Is(err, relaysrv.ErrUDPRelayLimit) {
		t.Fatalf("err = %v; closing one relay twice must free only one slot", err)
	}
	_ = replacement.Close()
	for _, session := range open[1:] {
		_ = session.Close()
	}
}

func TestCollectingTrafficKeepsAClientWithMovingBytesOnline(t *testing.T) {
	base, user := newBase(t)
	if active := base.GetActiveEmails(time.Minute); len(active) != 0 {
		t.Fatalf("active before any traffic = %v", active)
	}
	user.Traffic.BytesDown.Add(4096)
	if _, down, _ := base.CollectAllTraffic(); down != 4096 {
		t.Fatalf("down = %d, want 4096", down)
	}
	if active := base.GetActiveEmails(time.Minute); !slices.Equal(active, []string{"alice@example.test"}) {
		t.Fatalf("active = %v, want alice after her bytes were collected", active)
	}
}

func TestSessionEndWaitsForHeldWorkBeforeReleasingTheClient(t *testing.T) {
	base, user := newBase(t)
	closed := make(chan struct{})
	session, err := base.OpenSession(user, closerFunc(func() error { close(closed); return nil }))
	if err != nil {
		t.Fatal(err)
	}
	release := session.Hold()
	ended := make(chan struct{})
	go func() {
		session.End()
		close(ended)
	}()
	<-closed
	if session.Context().Err() == nil {
		t.Fatal("ending a session must cancel its context")
	}
	select {
	case <-ended:
		t.Fatal("End returned while work that still bills the client was held")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("End did not return after the held work finished")
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestSilentRealityVisitorCostsNoDecoyConnection(t *testing.T) {
	decoy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = decoy.Close() })
	var dialled atomic.Int32
	go func() {
		for {
			conn, err := decoy.Accept()
			if err != nil {
				return
			}
			dialled.Add(1)
			_ = conn.Close()
		}
	}()
	security, err := relaysrv.LoadSecurity(realityStream(t, func(s map[string]any) { s["target"] = decoy.Addr().String() }), nil)
	if err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	visitor, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		_, err := security.Handshake(context.Background(), accepted)
		finished <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if got := dialled.Load(); got != 0 {
		t.Fatalf("a visitor that sent nothing made %d decoy connection(s)", got)
	}
	_ = visitor.Close()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("a visitor that left without a ClientHello completed the handshake")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handshake did not end when the silent visitor left")
	}
}
