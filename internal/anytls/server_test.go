package anytls

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	goreality "github.com/xtls/reality"
	xraynet "github.com/xtls/xray-core/common/net"
	xrayreality "github.com/xtls/xray-core/transport/internet/reality"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	aliceUUID = "a0000000-0000-4000-8000-000000000001"
	bobUUID   = "b0000000-0000-4000-8000-000000000002"
)

var testClients = []tuic.TuicClientSettings{
	{UUID: aliceUUID, Password: "alice-secret", Email: "alice@example.test"},
	{UUID: bobUUID, Password: "bob-secret", Email: "bob@example.test"},
}

func selfSignedPEM(t *testing.T) (certificate, key string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "anytls.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{"anytls.test"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
}

func tlsStreamSettings(t *testing.T) string {
	t.Helper()
	certificate, key := selfSignedPEM(t)
	stream, err := json.Marshal(map[string]any{
		"network":  "tcp",
		"security": "tls",
		"tlsSettings": map[string]any{"certificates": []map[string]any{{
			"certificate": strings.Split(strings.TrimSpace(certificate), "\n"),
			"key":         strings.Split(strings.TrimSpace(key), "\n"),
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(stream)
}

func startServer(t *testing.T, settings string) (*Server, *relaytest.Relay) {
	t.Helper()
	relay := relaytest.Start(t)
	server, err := NewServer(tuic.Instance{
		Id: 7, Protocol: model.AnyTLS, Tag: "anytls-test", Listen: "127.0.0.1",
		Settings: settings, StreamSettings: tlsStreamSettings(t), Clients: testClients,
	}, relay.SocksRelay(7))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server, relay
}

// dialAuthenticated completes TLS and sends the auth request with some padding.
func dialAuthenticated(t *testing.T, server *Server, password string) net.Conn {
	t.Helper()
	conn, err := tls.Dial("tcp", server.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("tls dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	hash := sha256.Sum256([]byte(password))
	request := append(hash[:], 0, 30)
	request = append(request, make([]byte, 30)...)
	if _, err := conn.Write(request); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	return conn
}

func sendFrame(t *testing.T, conn net.Conn, command byte, streamID uint32, data []byte) {
	t.Helper()
	frame := []byte{command, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(frame[1:5], streamID)
	binary.BigEndian.PutUint16(frame[5:7], uint16(len(data)))
	if _, err := conn.Write(append(frame, data...)); err != nil {
		t.Fatalf("write frame %d: %v", command, err)
	}
}

type frame struct {
	command  byte
	streamID uint32
	data     string
}

func readFrame(t *testing.T, conn net.Conn) frame {
	t.Helper()
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		t.Fatalf("read frame header: %v", err)
	}
	data := make([]byte, binary.BigEndian.Uint16(header[5:7]))
	if _, err := io.ReadFull(conn, data); err != nil {
		t.Fatalf("read frame data: %v", err)
	}
	return frame{command: header[0], streamID: binary.BigEndian.Uint32(header[1:5]), data: string(data)}
}

func currentSettings(version int) []byte {
	scheme, _ := parsePaddingScheme("")
	return []byte("v=" + strconv.Itoa(version) + "\nclient=3x-ui-test/1\npadding-md5=" + scheme.md5)
}

func socksTarget(t *testing.T, hostport string) []byte {
	t.Helper()
	target, err := relaysrv.ParseHostPort(hostport)
	if err != nil {
		t.Fatal(err)
	}
	return relaysrv.AppendSocksAddr(nil, target)
}

func openSession(t *testing.T, server *Server, password string) net.Conn {
	t.Helper()
	conn := dialAuthenticated(t, server, password)
	sendFrame(t, conn, cmdSettings, 0, currentSettings(2))
	if got := readFrame(t, conn); got != (frame{command: cmdServerSettings, data: "v=2"}) {
		t.Fatalf("settings reply = %+v, want server settings v=2", got)
	}
	return conn
}

func TestTCPStreamIsRelayedAndBilledToTheAuthenticatedClient(t *testing.T) {
	server, relay := startServer(t, `{}`)
	echo := relaytest.EchoTCP(t)
	conn := openSession(t, server, "bob-secret")

	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, append(socksTarget(t, echo), "hello"...))
	if got := readFrame(t, conn); got != (frame{command: cmdSYNACK, streamID: 1}) {
		t.Fatalf("first reply = %+v, want an empty SYNACK for stream 1", got)
	}
	if got := readFrame(t, conn); got != (frame{command: cmdPSH, streamID: 1, data: "hello"}) {
		t.Fatalf("echo = %+v, want PSH hello on stream 1", got)
	}
	if users := relay.Users(); !slices.Equal(users, []string{"bob@example.test"}) {
		t.Fatalf("relay users = %v, want only bob", users)
	}
	if targets := relay.Targets(); !slices.Equal(targets, []string{echo}) {
		t.Fatalf("relay targets = %v, want %s", targets, echo)
	}

	sendFrame(t, conn, cmdFIN, 1, nil)
	up, down, deltas := waitForTraffic(t, server)
	if up != 5 || down != 5 {
		t.Fatalf("traffic = up %d down %d, want 5 and 5", up, down)
	}
	if len(deltas) != 1 || deltas[0].Email != "bob@example.test" || deltas[0].InboundID != 7 {
		t.Fatalf("deltas = %+v, want one entry for bob on inbound 7", deltas)
	}
}

func waitForTraffic(t *testing.T, server *Server) (int64, int64, []tuic.ClientTrafficDelta) {
	t.Helper()
	var up, down int64
	var all []tuic.ClientTrafficDelta
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		u, d, deltas := server.CollectAllTraffic()
		up, down, all = up+u, down+d, append(all, deltas...)
		if up > 0 && down > 0 {
			return up, down, all
		}
		time.Sleep(10 * time.Millisecond)
	}
	return up, down, all
}

func TestUnknownPasswordIsDroppedBeforeAnyRelayDial(t *testing.T) {
	server, relay := startServer(t, `{}`)
	conn := dialAuthenticated(t, server, "not-a-client")
	sendFrame(t, conn, cmdSettings, 0, currentSettings(2))

	var one [1]byte
	if n, err := conn.Read(one[:]); err != io.EOF || n != 0 {
		t.Fatalf("read after bad auth = %d bytes, err %v; want a silent close", n, err)
	}
	if users := relay.Users(); len(users) != 0 {
		t.Fatalf("relay users = %v, want none", users)
	}
}

func TestStalePaddingDigestReceivesTheServerScheme(t *testing.T) {
	custom := "stop=2\n0=10-20\n1=30-40"
	settings, _ := json.Marshal(Settings{PaddingScheme: custom})
	server, _ := startServer(t, string(settings))

	for _, tt := range []struct {
		name    string
		version int
		want    []frame
	}{
		{"version 2 also gets server settings", 2, []frame{{command: cmdUpdatePaddingScheme, data: custom}, {command: cmdServerSettings, data: "v=2"}}},
		{"version 1 gets only the scheme", 1, []frame{{command: cmdUpdatePaddingScheme, data: custom}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			conn := dialAuthenticated(t, server, "alice-secret")
			sendFrame(t, conn, cmdSettings, 0, currentSettings(tt.version))
			sendFrame(t, conn, cmdHeartRequest, 0, nil)
			for _, want := range append(tt.want, frame{command: cmdHeartResponse}) {
				if got := readFrame(t, conn); got != want {
					t.Fatalf("frame = %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestStreamOpenedBeforeSettingsEndsTheSession(t *testing.T) {
	server, relay := startServer(t, `{}`)
	conn := dialAuthenticated(t, server, "alice-secret")
	sendFrame(t, conn, cmdSYN, 1, nil)

	if got := readFrame(t, conn); got.command != cmdAlert || got.data == "" {
		t.Fatalf("reply = %+v, want an alert with a reason", got)
	}
	var one [1]byte
	if _, err := conn.Read(one[:]); err != io.EOF {
		t.Fatalf("read after alert err = %v, want EOF", err)
	}
	if users := relay.Users(); len(users) != 0 {
		t.Fatalf("relay users = %v, want none", users)
	}
}

func TestSessionIsReusedForConsecutiveStreams(t *testing.T) {
	server, relay := startServer(t, `{}`)
	first, second := relaytest.EchoTCP(t), relaytest.EchoTCP(t)
	conn := openSession(t, server, "alice-secret")

	for index, target := range []string{first, second} {
		streamID := uint32(index + 1)
		// Waste frames are padding and must not disturb the stream that follows.
		sendFrame(t, conn, cmdWaste, 0, bytes.Repeat([]byte{0}, 300))
		sendFrame(t, conn, cmdSYN, streamID, nil)
		sendFrame(t, conn, cmdPSH, streamID, socksTarget(t, target))
		sendFrame(t, conn, cmdPSH, streamID, []byte("ping"))
		if got := readFrame(t, conn); got != (frame{command: cmdSYNACK, streamID: streamID}) {
			t.Fatalf("stream %d: reply = %+v, want SYNACK", streamID, got)
		}
		if got := readFrame(t, conn); got != (frame{command: cmdPSH, streamID: streamID, data: "ping"}) {
			t.Fatalf("stream %d: echo = %+v", streamID, got)
		}
		sendFrame(t, conn, cmdFIN, streamID, nil)
	}
	if targets := relay.Targets(); !slices.Equal(targets, []string{first, second}) {
		t.Fatalf("relay targets = %v, want %v then %v", targets, first, second)
	}
}

func TestLargePayloadSurvivesFraming(t *testing.T) {
	server, _ := startServer(t, `{}`)
	conn := openSession(t, server, "alice-secret")
	payload := make([]byte, 200_000)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}

	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, socksTarget(t, relaytest.EchoTCP(t)))
	go func() {
		for offset := 0; offset < len(payload); offset += 40_000 {
			frame := []byte{cmdPSH, 0, 0, 0, 1, 0, 0}
			binary.BigEndian.PutUint16(frame[5:7], 40_000)
			_, _ = conn.Write(append(frame, payload[offset:offset+40_000]...))
		}
	}()
	if got := readFrame(t, conn); got.command != cmdSYNACK {
		t.Fatalf("first reply = %+v, want SYNACK", got)
	}
	var echoed []byte
	for len(echoed) < len(payload) {
		got := readFrame(t, conn)
		if got.command != cmdPSH || got.streamID != 1 {
			t.Fatalf("unexpected frame %d on stream %d", got.command, got.streamID)
		}
		echoed = append(echoed, got.data...)
	}
	if !bytes.Equal(echoed, payload) {
		t.Fatal("echoed payload differs from what was sent")
	}
}

func TestUpstreamDialFailureIsReportedAndKeepsTheSession(t *testing.T) {
	server, _ := startServer(t, `{}`)
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unreachable := closed.Addr().String()
	_ = closed.Close()
	conn := openSession(t, server, "alice-secret")

	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, socksTarget(t, unreachable))
	if got := readFrame(t, conn); got.command != cmdSYNACK || got.streamID != 1 || got.data == "" {
		t.Fatalf("reply = %+v, want a SYNACK carrying an error", got)
	}
	if got := readFrame(t, conn); got != (frame{command: cmdFIN, streamID: 1}) {
		t.Fatalf("reply = %+v, want FIN for stream 1", got)
	}
	sendFrame(t, conn, cmdHeartRequest, 0, nil)
	if got := readFrame(t, conn); got.command != cmdHeartResponse {
		t.Fatalf("reply = %+v, want the session to answer a heartbeat", got)
	}
}

// uotPacket spells the wire format out: address family 0x00 is IPv4 in UDP-over-TCP.
func uotPacket(family byte, ip net.IP, port int, payload string) []byte {
	packet := append([]byte{family}, ip...)
	packet = binary.BigEndian.AppendUint16(packet, uint16(port))
	packet = binary.BigEndian.AppendUint16(packet, uint16(len(payload)))
	return append(packet, payload...)
}

func TestUDPOverTCPRoundTrip(t *testing.T) {
	echo, err := net.ResolveUDPAddr("udp", relaytest.EchoUDP(t))
	if err != nil {
		t.Fatal(err)
	}
	echoTarget := relaysrv.AppendSocksAddr(nil, relaysrv.HostAddress("127.0.0.1", uint16(echo.Port)))
	request := func(connected byte) []byte {
		head := relaysrv.AppendSocksAddr(nil, relaysrv.HostAddress(uotMagicAddress, 0))
		return append(append(head, connected), echoTarget...)
	}

	t.Run("per packet addresses", func(t *testing.T) {
		server, relay := startServer(t, `{}`)
		conn := openSession(t, server, "bob-secret")
		sendFrame(t, conn, cmdSYN, 1, nil)
		sendFrame(t, conn, cmdPSH, 1, append(request(0), uotPacket(0x00, echo.IP.To4(), echo.Port, "dns?")...))
		if got := readFrame(t, conn); got != (frame{command: cmdSYNACK, streamID: 1}) {
			t.Fatalf("reply = %+v, want SYNACK", got)
		}
		want := string(uotPacket(0x00, echo.IP.To4(), echo.Port, "dns?"))
		if got := readFrame(t, conn); got != (frame{command: cmdPSH, streamID: 1, data: want}) {
			t.Fatalf("datagram = %q, want %q", got.data, want)
		}
		if users := relay.Users(); !slices.Equal(users, []string{"bob@example.test"}) {
			t.Fatalf("relay users = %v, want only bob", users)
		}
	})

	t.Run("connected", func(t *testing.T) {
		server, _ := startServer(t, `{}`)
		conn := openSession(t, server, "bob-secret")
		sendFrame(t, conn, cmdSYN, 1, nil)
		sendFrame(t, conn, cmdPSH, 1, append(request(1), 0, 4, 'p', 'i', 'n', 'g'))
		if got := readFrame(t, conn); got != (frame{command: cmdSYNACK, streamID: 1}) {
			t.Fatalf("reply = %+v, want SYNACK", got)
		}
		if got := readFrame(t, conn); got != (frame{command: cmdPSH, streamID: 1, data: "\x00\x04ping"}) {
			t.Fatalf("datagram = %q, want a length-prefixed ping", got.data)
		}
	})
}

func TestRevokedClientLosesItsLiveSession(t *testing.T) {
	server, _ := startServer(t, `{}`)
	revoked := openSession(t, server, "bob-secret")
	kept := openSession(t, server, "alice-secret")

	server.UpdateUsers(testClients[:1])

	var one [1]byte
	if _, err := revoked.Read(one[:]); err != io.EOF {
		t.Fatalf("revoked session read err = %v, want EOF", err)
	}
	sendFrame(t, kept, cmdHeartRequest, 0, nil)
	if got := readFrame(t, kept); got.command != cmdHeartResponse {
		t.Fatalf("kept session reply = %+v, want a heartbeat response", got)
	}
	if server.HasClient("bob@example.test") || !server.HasClient("alice@example.test") {
		t.Fatal("registry should hold alice and no longer bob")
	}
}

func TestNewServerRejectsPlaintextTransport(t *testing.T) {
	relay := relaytest.Start(t)
	_, err := NewServer(tuic.Instance{Id: 1, Protocol: model.AnyTLS, StreamSettings: `{"security":"none"}`, Clients: testClients}, relay.SocksRelay(1))
	if err == nil || !strings.Contains(err.Error(), "tls or reality") {
		t.Fatalf("err = %v, want the transport requirement", err)
	}
}

func TestValidateClientsRejectsASharedPassword(t *testing.T) {
	shared := []tuic.TuicClientSettings{
		{UUID: aliceUUID, Password: "same", Email: "alice@example.test"},
		{UUID: bobUUID, Password: "same", Email: "bob@example.test"},
	}
	if err := ValidateClients(shared); err == nil || !strings.Contains(err.Error(), "share one password") {
		t.Fatalf("err = %v, want a shared password error", err)
	}
	if err := ValidateClients(testClients); err != nil {
		t.Fatalf("distinct passwords rejected: %v", err)
	}
}

func TestParsePaddingScheme(t *testing.T) {
	for _, tt := range []struct {
		name, text, wantErr string
	}{
		{"empty selects the default", "", ""},
		{"windows line endings", "stop=1\r\n0=10-20", ""},
		{"missing stop", "0=10-20", "no stop line"},
		{"not key value", "stop=1\nnonsense", "not key=value"},
		{"reversed range", "stop=1\n0=20-10", "not min-max"},
		{"key is not an index", "stop=1\nfirst=10-20", "not a packet index"},
		{"signed index", "stop=1\n+0=10-20", "not a packet index"},
		{"signed stop", "stop=-1", "not a packet count"},
		{"signed bound", "stop=1\n0=+10-20", "not min-max"},
		{"size of a full frame", "stop=1\n0=65535-65535", ""},
		{"size beyond a frame length", "stop=1\n0=10-65536", "not min-max"},
		{"longer than one frame", "stop=1\n0=" + strings.Repeat("1-1,", 16384) + "1-1", "longer than"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := ParsePaddingScheme(tt.text)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestRealityTransportCarriesAnyTLS(t *testing.T) {
	decoy := startDecoyTLS(t)
	private, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := json.Marshal(map[string]any{
		"network":  "tcp",
		"security": "reality",
		"realitySettings": map[string]any{
			"target":      decoy,
			"serverNames": []string{"anytls.test"},
			"privateKey":  base64.RawURLEncoding.EncodeToString(private.Bytes()),
			"shortIds":    []string{"0123456789abcdef"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	relay := relaytest.Start(t)
	server, err := NewServer(tuic.Instance{
		Id: 9, Protocol: model.AnyTLS, Tag: "anytls-reality", Listen: "127.0.0.1",
		StreamSettings: string(stream), Clients: testClients,
	}, relay.SocksRelay(9))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })

	// The server holds clients until its probe of the decoy finished; wait so the test stays fast.
	probed := func() bool {
		lens, ok := goreality.GlobalPostHandshakeRecordsLens.Load(decoy + " anytls.test 2")
		_, done := lens.([]int)
		return ok && done
	}
	for deadline := time.Now().Add(15 * time.Second); !probed() && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}

	raw, err := net.Dial("tcp", server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	conn, err := xrayreality.UClient(raw, &xrayreality.Config{
		Fingerprint: "chrome",
		ServerName:  "anytls.test",
		PublicKey:   private.PublicKey().Bytes(),
		ShortId:     []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef},
	}, context.Background(), xraynet.TCPDestination(xraynet.DomainAddress("anytls.test"), 443))
	if err != nil {
		t.Fatalf("reality client handshake: %v", err)
	}

	hash := sha256.Sum256([]byte("alice-secret"))
	if _, err := conn.Write(append(hash[:], 0, 0)); err != nil {
		t.Fatal(err)
	}
	echo := relaytest.EchoTCP(t)
	sendFrame(t, conn, cmdSettings, 0, currentSettings(2))
	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, append(socksTarget(t, echo), "over reality"...))
	want := []frame{
		{command: cmdServerSettings, data: "v=2"},
		{command: cmdSYNACK, streamID: 1},
		{command: cmdPSH, streamID: 1, data: "over reality"},
	}
	for _, expected := range want {
		if got := readFrame(t, conn); got != expected {
			t.Fatalf("frame = %+v, want %+v", got, expected)
		}
	}
	if users := relay.Users(); !slices.Equal(users, []string{"alice@example.test"}) {
		t.Fatalf("relay users = %v, want only alice", users)
	}
}

// startDecoyTLS is the site REALITY borrows its handshake from.
func startDecoyTLS(t *testing.T) string {
	t.Helper()
	certificate, key := selfSignedPEM(t)
	pair, err := tls.X509KeyPair([]byte(certificate), []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS13, NextProtos: []string{"h2", "http/1.1"}})
	if err != nil {
		t.Fatal(err)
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
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
	return listener.Addr().String()
}

// stalledTarget accepts connections and never reads, so traffic toward it backs up.
func stalledTarget(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var held []net.Conn
	t.Cleanup(func() {
		_ = listener.Close()
		for _, conn := range held {
			_ = conn.Close()
		}
	})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			held = append(held, conn)
		}
	}()
	return listener.Addr().String()
}

func TestRevocationFreesASessionParkedOnAStalledTarget(t *testing.T) {
	server, _ := startServer(t, `{}`)
	clientSide, serverSide := net.Pipe()
	t.Cleanup(func() { _ = clientSide.Close() })
	user := server.registeredUser(t, "bob-secret")
	parked := newSession(server, user, serverSide)
	finished := make(chan struct{})
	go func() {
		parked.run()
		close(finished)
	}()
	go func() { _, _ = io.Copy(io.Discard, clientSide) }()

	var sent atomic.Int64
	go func() {
		write := func(command byte, data []byte) bool {
			frame := []byte{command, 0, 0, 0, 1, 0, 0}
			binary.BigEndian.PutUint16(frame[5:7], uint16(len(data)))
			_, err := clientSide.Write(append(frame, data...))
			return err == nil
		}
		if !write(cmdSettings, currentSettings(2)) || !write(cmdSYN, nil) || !write(cmdPSH, socksTarget(t, stalledTarget(t))) {
			return
		}
		chunk := make([]byte, 60_000)
		for write(cmdPSH, chunk) {
			sent.Add(int64(len(chunk)))
		}
	}()
	// The read loop is parked once the upload stops making progress.
	for last, idle := int64(-1), 0; idle < 10; time.Sleep(50 * time.Millisecond) {
		if now := sent.Load(); now == last && now > 0 {
			idle++
		} else {
			last, idle = now, 0
		}
	}

	_ = parked.Close()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the session is still running after it was revoked")
	}
}

func (s *Server) registeredUser(t *testing.T, password string) *tuic.User {
	t.Helper()
	user := (*s.byHash.Load())[sha256.Sum256([]byte(password))]
	if user == nil {
		t.Fatalf("no client with password %q", password)
	}
	return user
}

// override swaps a tuning variable for one test; call it before startServer so it outlives the server.
func override[T any](t *testing.T, variable *T, value T) {
	t.Helper()
	saved := *variable
	*variable = value
	t.Cleanup(func() { *variable = saved })
}

// firehoseTarget accepts connections and writes to them until they fail.
func firehoseTarget(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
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
				chunk := make([]byte, 32*1024)
				for {
					if _, err := conn.Write(chunk); err != nil {
						return
					}
				}
			}()
		}
	}()
	return listener.Addr().String()
}

func TestStalledStreamIsResetAndTheSessionKeepsServing(t *testing.T) {
	override(t, &stallTimeout, 200*time.Millisecond)
	server, _ := startServer(t, `{}`)
	conn := openSession(t, server, "alice-secret")
	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, socksTarget(t, stalledTarget(t)))
	if got := readFrame(t, conn); got != (frame{command: cmdSYNACK, streamID: 1}) {
		t.Fatalf("reply = %+v, want SYNACK", got)
	}
	// Far more than the socket buffers between the server and the target absorb.
	go func() {
		push := append([]byte{cmdPSH, 0, 0, 0, 1, 0, 0}, make([]byte, 60_000)...)
		binary.BigEndian.PutUint16(push[5:7], 60_000)
		for sent := 0; sent < 64<<20; sent += 60_000 {
			if _, err := conn.Write(push); err != nil {
				return
			}
		}
		_, _ = conn.Write([]byte{cmdHeartRequest, 0, 0, 0, 0, 0, 0})
	}()
	for _, want := range []frame{{command: cmdFIN, streamID: 1}, {command: cmdHeartResponse}} {
		if got := readFrame(t, conn); got != want {
			t.Fatalf("frame = %+v, want %+v", got, want)
		}
	}
}

func TestClientThatStopsReadingLosesItsSession(t *testing.T) {
	override(t, &stallTimeout, 200*time.Millisecond)
	server, _ := startServer(t, `{}`)
	conn := openSession(t, server, "alice-secret")
	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, socksTarget(t, firehoseTarget(t)))

	// Not reading for five stall bounds; the server's writes back up meanwhile.
	time.Sleep(time.Second)
	// A write cut off by its deadline leaves a torn TLS record, so the client may see a
	// record error instead of EOF; only a drain that never ends means the session survived.
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, err := io.Copy(io.Discard, conn)
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatal("the server kept the session of a client that stopped reading")
	}
}

func TestUoTOnAReusedSessionIsAcknowledgedBeforeItsFirstDatagram(t *testing.T) {
	server, _ := startServer(t, `{}`)
	echo, err := net.ResolveUDPAddr("udp", relaytest.EchoUDP(t))
	if err != nil {
		t.Fatal(err)
	}
	conn := openSession(t, server, "bob-secret")
	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, append(socksTarget(t, relaytest.EchoTCP(t)), "tcp"...))
	for _, want := range []frame{{command: cmdSYNACK, streamID: 1}, {command: cmdPSH, streamID: 1, data: "tcp"}} {
		if got := readFrame(t, conn); got != want {
			t.Fatalf("stream 1: frame = %+v, want %+v", got, want)
		}
	}
	sendFrame(t, conn, cmdFIN, 1, nil)

	// sing's uot.LazyClientConn holds the UoT request back until the first datagram, while
	// sing-anytls drops a reused session whose stream is not acknowledged within 3 seconds.
	sendFrame(t, conn, cmdSYN, 2, nil)
	sendFrame(t, conn, cmdPSH, 2, relaysrv.AppendSocksAddr(nil, relaysrv.HostAddress(uotMagicAddress, 0)))
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if got := readFrame(t, conn); got != (frame{command: cmdSYNACK, streamID: 2}) {
		t.Fatalf("stream 2: reply = %+v, want SYNACK", got)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	request := append([]byte{1}, relaysrv.AppendSocksAddr(nil, relaysrv.HostAddress("127.0.0.1", uint16(echo.Port)))...)
	sendFrame(t, conn, cmdPSH, 2, append(request, 0, 4, 'p', 'i', 'n', 'g'))
	if got := readFrame(t, conn); got != (frame{command: cmdPSH, streamID: 2, data: "\x00\x04ping"}) {
		t.Fatalf("stream 2: datagram = %+v, want a length-prefixed ping", got)
	}
}

func TestIdleUoTStreamIsClosed(t *testing.T) {
	override(t, &udpIdleTimeout, 200*time.Millisecond)
	server, _ := startServer(t, `{}`)
	echo, err := net.ResolveUDPAddr("udp", relaytest.EchoUDP(t))
	if err != nil {
		t.Fatal(err)
	}
	conn := openSession(t, server, "bob-secret")
	request := relaysrv.AppendSocksAddr(nil, relaysrv.HostAddress(uotMagicAddress, 0))
	request = append(append(request, 1), relaysrv.AppendSocksAddr(nil, relaysrv.HostAddress("127.0.0.1", uint16(echo.Port)))...)
	sendFrame(t, conn, cmdSYN, 1, nil)
	sendFrame(t, conn, cmdPSH, 1, append(request, 0, 4, 'p', 'i', 'n', 'g'))
	for _, want := range []frame{{command: cmdSYNACK, streamID: 1}, {command: cmdPSH, streamID: 1, data: "\x00\x04ping"}, {command: cmdFIN, streamID: 1}} {
		if got := readFrame(t, conn); got != want {
			t.Fatalf("frame = %+v, want %+v", got, want)
		}
	}
}

func TestUnknownPasswordIsDroppedBeforeItsPaddingIsRead(t *testing.T) {
	server, _ := startServer(t, `{}`)
	conn, err := tls.Dial("tcp", server.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("tls dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// 0xffff announces padding that never comes; waiting for it would tell a prober this is AnyTLS.
	hash := sha256.Sum256([]byte("not-a-client"))
	if _, err := conn.Write(append(hash[:], 0xff, 0xff)); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var one [1]byte
	if n, err := conn.Read(one[:]); n != 0 || err != io.EOF {
		t.Fatalf("read = %d bytes, err %v; want an immediate close", n, err)
	}
}

func TestHandshakesBeyondThePreauthLimitAreRefused(t *testing.T) {
	override(t, &preauthLimit, 1)
	server, _ := startServer(t, `{}`)
	silent, err := net.Dial("tcp", server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	waitForPending(t, server, 1)

	_, err = tls.Dial("tcp", server.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("handshake beyond the limit err = %v, want the connection closed", err)
	}
	_ = silent.Close()
	waitForPending(t, server, 0)
	openSession(t, server, "alice-secret")
}

func waitForPending(t *testing.T, server *Server, want int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		server.preauth.mu.Lock()
		open := server.preauth.open
		server.preauth.mu.Unlock()
		if open == want {
			return
		}
	}
	t.Fatalf("pre-auth connections never reached %d", want)
}

func TestPreauthGateBoundsEachSource(t *testing.T) {
	gate := newPreauthGate(3, 1)
	var releaseFirst func()
	for _, step := range []struct {
		source string
		want   bool
	}{
		{"198.51.100.7:1000", true},
		{"198.51.100.7:1001", false},
		{"[2001:db8::1]:1000", true},
		{"[2001:db8::2]:1000", false},
		{"127.0.0.1:1000", true},
		{"203.0.113.9:1000", false},
	} {
		release, ok := gate.acquire(net.TCPAddrFromAddrPort(netip.MustParseAddrPort(step.source)))
		if ok != step.want {
			t.Fatalf("acquire from %s = %v, want %v", step.source, ok, step.want)
		}
		if releaseFirst == nil {
			releaseFirst = release
		}
	}
	releaseFirst()
	if _, ok := gate.acquire(net.TCPAddrFromAddrPort(netip.MustParseAddrPort("198.51.100.7:1002"))); !ok {
		t.Fatal("a released slot was not handed to its source again")
	}
}
