package naive

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	testInboundID = 7
	testTimeout   = 10 * time.Second
)

var testClients = []tuic.TuicClientSettings{
	{TrafficID: 11, UUID: "11111111-1111-4111-8111-111111111111", Password: "first-secret", Email: "first@example.test"},
	{TrafficID: 12, UUID: "22222222-2222-4222-8222-222222222222", Password: "second-secret", Email: "second@example.test"},
	{TrafficID: 13, UUID: "33333333-3333-4333-8333-333333333333", Password: "third-secret", Email: "third@example.test"},
}

type fixture struct {
	server *Server
	relay  *relaytest.Relay
	roots  *x509.CertPool
}

func startServer(t *testing.T) *fixture {
	t.Helper()
	return startServerWith(t, serverOptions{})
}

// serverOptions overrides what a test needs different from the default fixture.
type serverOptions struct {
	streamSettings string
	roots          *x509.CertPool
	// socksRelay replaces the relaytest stand-in, for tests that watch the relay connection.
	socksRelay *tuic.SocksRelay
	// beforeStart adjusts the server while nothing reads it yet.
	beforeStart func(*Server)
}

func startServerWith(t *testing.T, options serverOptions) *fixture {
	t.Helper()
	if options.streamSettings == "" {
		options.streamSettings, options.roots = tlsStreamSettings(t, nil)
	}
	relay := relaytest.Start(t)
	if options.socksRelay == nil {
		options.socksRelay = relay.SocksRelay(testInboundID)
	}
	server, err := NewServer(tuic.Instance{
		Id:             testInboundID,
		Protocol:       model.Naive,
		Tag:            "naive-test",
		Listen:         "127.0.0.1",
		LogLevel:       "error",
		StreamSettings: options.streamSettings,
		Clients:        testClients,
	}, options.socksRelay)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if options.beforeStart != nil {
		options.beforeStart(server)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return &fixture{server: server, relay: relay, roots: options.roots}
}

func (f *fixture) address() string { return f.server.Addr().String() }

// tlsStreamSettings is an Xray-shaped streamSettings with a fresh self-signed certificate.
func tlsStreamSettings(t *testing.T, alpn []string) (string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "naive.test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(certificate)

	pemLines := func(kind string, der []byte) []string {
		return strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))), "\n")
	}
	settings, err := json.Marshal(map[string]any{
		"security": "tls",
		"tlsSettings": map[string]any{
			"alpn": alpn,
			"certificates": []map[string]any{{
				"certificate": pemLines("CERTIFICATE", der),
				"key":         pemLines("PRIVATE KEY", keyDER),
			}},
		},
	})
	if err != nil {
		t.Fatalf("marshal stream settings: %v", err)
	}
	return string(settings), roots
}

// credentials is what a naive client puts into Proxy-Authorization; empty means no header.
type credentials struct{ username, password string }

func credentialsOf(client tuic.TuicClientSettings) credentials {
	return credentials{username: client.UUID, password: client.Password}
}

func (c credentials) header() string {
	if c == (credentials{}) {
		return ""
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(c.username+":"+c.password))
}

// proxyRequest is one request to the server, written the way each transport needs it.
type proxyRequest struct {
	method        string
	target        string
	authorization string
	padded        bool
	// sentWithRequest is tunnel payload an HTTP/1.1 client pipelines behind its CONNECT.
	sentWithRequest []byte
}

func connectRequest(client tuic.TuicClientSettings, target string, padded bool) proxyRequest {
	return proxyRequest{method: http.MethodConnect, target: target, authorization: credentialsOf(client).header(), padded: padded}
}

const clientPaddingHeader = "!#$()+<>?@[]^`{}~~~~~~"

// tunnel is the client end of an established CONNECT.
type tunnel struct {
	io.Reader
	io.Writer
	finishUpload func() error
	abort        func()
}

// transport opens requests over one protocol; every call to dial is a new TLS connection.
type transport struct {
	name string
	dial func(t *testing.T, address string, roots *x509.CertPool) proxyConn
}

type proxyConn interface {
	// do returns the tunnel only for a 200; the response body is otherwise left to read.
	do(t *testing.T, request proxyRequest) (*http.Response, *tunnel, error)
}

// bothTransports lists the two ways a client reaches the proxy.
var bothTransports = []transport{{name: "h2", dial: dialHTTP2}, {name: "http/1.1", dial: dialHTTP1}}

func dialTLS(t *testing.T, address string, roots *x509.CertPool, protocol string) *tls.Conn {
	t.Helper()
	dialer := &tls.Dialer{Config: &tls.Config{RootCAs: roots, NextProtos: []string{protocol}}}
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		t.Fatalf("dial %s over %s: %v", address, protocol, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	secured := conn.(*tls.Conn)
	if negotiated := secured.ConnectionState().NegotiatedProtocol; negotiated != protocol {
		t.Fatalf("negotiated ALPN %q, want %q", negotiated, protocol)
	}
	return secured
}

type http2Conn struct {
	address string
	conn    *http2.ClientConn
}

func dialHTTP2(t *testing.T, address string, roots *x509.CertPool) proxyConn {
	t.Helper()
	conn, err := (&http2.Transport{}).NewClientConn(dialTLS(t, address, roots, "h2"))
	if err != nil {
		t.Fatalf("HTTP/2 client connection: %v", err)
	}
	return &http2Conn{address: address, conn: conn}
}

func (c *http2Conn) do(t *testing.T, request proxyRequest) (*http.Response, *tunnel, error) {
	t.Helper()
	upload, uploadWriter := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	var body io.Reader
	if request.method == http.MethodConnect {
		body = upload
	}
	wire, err := http.NewRequestWithContext(ctx, request.method, "https://"+c.address+"/", body)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if request.method == http.MethodConnect {
		wire.Host = request.target
	}
	if request.authorization != "" {
		wire.Header.Set("Proxy-Authorization", request.authorization)
	}
	if request.padded {
		wire.Header.Set("Padding", clientPaddingHeader)
	}
	response, err := c.conn.RoundTrip(wire)
	if err != nil {
		return nil, nil, err
	}
	if response.StatusCode != http.StatusOK {
		return response, nil, nil
	}
	opened := &tunnel{Reader: response.Body, Writer: uploadWriter, finishUpload: uploadWriter.Close, abort: cancel}
	if request.padded {
		opened.Reader, opened.Writer = &specReader{source: response.Body}, &specWriter{sink: uploadWriter}
	}
	return response, opened, nil
}

type http1Conn struct{ conn *tls.Conn }

func dialHTTP1(t *testing.T, address string, roots *x509.CertPool) proxyConn {
	t.Helper()
	return &http1Conn{conn: dialTLS(t, address, roots, "http/1.1")}
}

func (c *http1Conn) do(t *testing.T, request proxyRequest) (*http.Response, *tunnel, error) {
	t.Helper()
	requestTarget := "/"
	if request.method == http.MethodConnect {
		requestTarget = request.target
	}
	head := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\n", request.method, requestTarget, request.target)
	if request.authorization != "" {
		head += "Proxy-Authorization: " + request.authorization + "\r\n"
	}
	if request.padded {
		head += "Padding: " + clientPaddingHeader + "\r\n"
	}
	// One TLS record carries request and payload, so the server meets both in one read.
	var firstFlight bytes.Buffer
	firstFlight.WriteString(head + "\r\n")
	uplink := &redirectedWriter{sink: &firstFlight}
	opened := &tunnel{Writer: uplink, finishUpload: c.conn.CloseWrite, abort: func() { _ = c.conn.Close() }}
	if request.padded {
		opened.Writer = &specWriter{sink: uplink}
	}
	if len(request.sentWithRequest) > 0 {
		if _, err := opened.Writer.Write(request.sentWithRequest); err != nil {
			t.Fatalf("frame pipelined payload: %v", err)
		}
	}
	if _, err := c.conn.Write(firstFlight.Bytes()); err != nil {
		return nil, nil, err
	}
	uplink.sink = c.conn
	reader := bufio.NewReader(c.conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: request.method})
	if err != nil {
		return nil, nil, err
	}
	if response.StatusCode != http.StatusOK {
		return response, nil, nil
	}
	opened.Reader = reader
	if request.padded {
		opened.Reader = &specReader{source: reader}
	}
	return response, opened, nil
}

// redirectedWriter lets the tunnel's first bytes be buffered behind the request head.
type redirectedWriter struct{ sink io.Writer }

func (w *redirectedWriter) Write(p []byte) (int, error) { return w.sink.Write(p) }

// specPaddingSizes are the paddings the test client sends, the limits 0 and 255 among them.
var specPaddingSizes = [8]byte{0, 255, 1, 128, 17, 3, 200, 64}

// specWriter frames the first 8 writes as the NaiveProxy README lays them out. It is written
// from that text and shares nothing with the server, so a layout mistake cannot cancel out.
type specWriter struct {
	sink          io.Writer
	framesWritten int
}

func (w *specWriter) Write(payload []byte) (int, error) {
	if w.framesWritten >= len(specPaddingSizes) {
		return w.sink.Write(payload)
	}
	if len(payload) > 65535 {
		return 0, errors.New("spec writer: a padded frame carries at most 65535 bytes")
	}
	paddingSize := specPaddingSizes[w.framesWritten]
	w.framesWritten++
	frame := []byte{byte(len(payload) >> 8), byte(len(payload)), paddingSize}
	frame = append(frame, payload...)
	frame = append(frame, make([]byte, paddingSize)...)
	if _, err := w.sink.Write(frame); err != nil {
		return 0, err
	}
	return len(payload), nil
}

// specReader is the reading half of specWriter; it also insists on zero padding bytes.
type specReader struct {
	source     io.Reader
	framesRead int
	payload    []byte
	// frameSizes records each padded frame's payload size for assertions on framing.
	frameSizes []int
}

func (r *specReader) Read(p []byte) (int, error) {
	for len(r.payload) == 0 {
		if r.framesRead >= 8 {
			return r.source.Read(p)
		}
		var header [3]byte
		if _, err := io.ReadFull(r.source, header[:]); err != nil {
			return 0, err
		}
		r.framesRead++
		payload := make([]byte, int(header[0])<<8|int(header[1]))
		if _, err := io.ReadFull(r.source, payload); err != nil {
			return 0, fmt.Errorf("spec reader: frame %d payload: %w", r.framesRead, err)
		}
		padding := make([]byte, header[2])
		if _, err := io.ReadFull(r.source, padding); err != nil {
			return 0, fmt.Errorf("spec reader: frame %d padding: %w", r.framesRead, err)
		}
		for _, value := range padding {
			if value != 0 {
				return 0, fmt.Errorf("spec reader: frame %d padding is not zero", r.framesRead)
			}
		}
		r.payload = payload
		r.frameSizes = append(r.frameSizes, len(payload))
	}
	n := copy(p, r.payload)
	r.payload = r.payload[n:]
	return n, nil
}

// readExactly fails the test instead of hanging when the tunnel delivers too little.
func readExactly(t *testing.T, source io.Reader, size int) []byte {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data := make([]byte, size)
		n, err := io.ReadFull(source, data)
		done <- result{data: data[:n], err: err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("read %d bytes from tunnel: got %d, then %v", size, len(got.data), got.err)
		}
		return got.data
	case <-time.After(testTimeout):
		t.Fatalf("tunnel delivered fewer than %d bytes within %s", size, testTimeout)
		return nil
	}
}

// readUntilEnd returns everything up to the tunnel's end together with how it ended.
func readUntilEnd(t *testing.T, source io.Reader) ([]byte, error) {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := io.ReadAll(source)
		done <- result{data: data, err: err}
	}()
	select {
	case got := <-done:
		return got.data, got.err
	case <-time.After(testTimeout):
		t.Fatalf("tunnel did not end within %s", testTimeout)
		return nil, nil
	}
}

func mustConnect(t *testing.T, conn proxyConn, request proxyRequest) (*http.Response, *tunnel) {
	t.Helper()
	response, opened, err := conn.do(t, request)
	if err != nil {
		t.Fatalf("CONNECT %s: %v", request.target, err)
	}
	if opened == nil {
		t.Fatalf("CONNECT %s answered %s, want 200", request.target, response.Status)
	}
	t.Cleanup(opened.abort)
	return response, opened
}

func mustWrite(t *testing.T, sink io.Writer, payload []byte) {
	t.Helper()
	if n, err := sink.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("write %d bytes to tunnel: wrote %d, %v", len(payload), n, err)
	}
}
