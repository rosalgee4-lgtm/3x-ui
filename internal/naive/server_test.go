package naive

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv/relaytest"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

func assertEcho(t *testing.T, opened *tunnel, payload []byte) {
	t.Helper()
	mustWrite(t, opened, payload)
	if got := readExactly(t, opened, len(payload)); !bytes.Equal(got, payload) {
		t.Fatalf("echo returned %q, want %q", got, payload)
	}
}

func randomBytes(t *testing.T, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatalf("random payload: %v", err)
	}
	return data
}

func TestPaddedConnectReachesTheRelayAsItsClient(t *testing.T) {
	for _, via := range bothTransports {
		t.Run(via.name, func(t *testing.T) {
			f := startServer(t)
			echo := relaytest.EchoTCP(t)
			response, opened := mustConnect(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[1], echo, true))

			if padding := response.Header.Get("Padding"); len(padding) < 30 || len(padding) > 61 {
				t.Fatalf("response Padding header is %d bytes (%q), want 30 to 61", len(padding), padding)
			}
			assertEcho(t, opened, []byte("hello through naive"))
			if sizes := opened.Reader.(*specReader).frameSizes; !slices.Equal(sizes, []int{len("hello through naive")}) {
				t.Fatalf("download arrived in padded frames of %v, want one frame of the echoed payload", sizes)
			}
			if users := f.relay.Users(); !slices.Equal(users, []string{testClients[1].Email}) {
				t.Fatalf("relay saw users %v, want only %s", users, testClients[1].Email)
			}
			if targets := f.relay.Targets(); !slices.Equal(targets, []string{echo}) {
				t.Fatalf("relay dialed %v, want only %s", targets, echo)
			}
		})
	}
}

func TestClientWithoutPaddingHeaderGetsPlainTunnel(t *testing.T) {
	for _, via := range bothTransports {
		t.Run(via.name, func(t *testing.T) {
			f := startServer(t)
			response, opened := mustConnect(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[0], relaytest.EchoTCP(t), false))

			if _, present := response.Header["Padding"]; present {
				t.Fatalf("response carries Padding %q although the client did not ask for padding", response.Header.Get("Padding"))
			}
			for round := range 10 {
				assertEcho(t, opened, fmt.Appendf(nil, "plain bytes, round %d", round))
			}
		})
	}
}

func TestPayloadSentBehindHTTP1ConnectIsRelayed(t *testing.T) {
	for _, padded := range []bool{true, false} {
		t.Run(fmt.Sprintf("padded=%t", padded), func(t *testing.T) {
			f := startServer(t)
			request := connectRequest(testClients[2], relaytest.EchoTCP(t), padded)
			request.sentWithRequest = []byte("sent before the 200 arrived")
			_, opened := mustConnect(t, dialHTTP1(t, f.address(), f.roots), request)

			if got := readExactly(t, opened, len(request.sentWithRequest)); !bytes.Equal(got, request.sentWithRequest) {
				t.Fatalf("echo of the pipelined payload is %q, want %q", got, request.sentWithRequest)
			}
			assertEcho(t, opened, []byte("and the tunnel keeps working"))
		})
	}
}

// answer is everything a prober can compare between two servers.
type answer struct {
	status int
	header string
	body   string
}

func probe(t *testing.T, conn proxyConn, request proxyRequest) answer {
	t.Helper()
	response, opened, err := conn.do(t, request)
	if err != nil {
		t.Fatalf("probe got no response: %v", err)
	}
	if opened != nil {
		opened.abort()
		t.Fatalf("probe opened a tunnel")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read probe response body: %v", err)
	}
	header := response.Header.Clone()
	header.Del("Date")
	lines := make([]string, 0, len(header))
	for name, values := range header {
		lines = append(lines, name+": "+strings.Join(values, ", "))
	}
	sort.Strings(lines)
	return answer{status: response.StatusCode, header: strings.Join(lines, "\n"), body: string(body)}
}

func TestProbesGetTheAnswerOfAnEmptyGoWebServer(t *testing.T) {
	plain := httptest.NewUnstartedServer(http.NewServeMux())
	plain.EnableHTTP2 = true
	plain.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	plain.StartTLS()
	t.Cleanup(plain.Close)
	plainRoots := x509.NewCertPool()
	plainRoots.AddCert(plain.Certificate())
	plainAddress := plain.Listener.Addr().String()

	known := testClients[0]
	const target = "example.com:443"
	probes := []struct {
		name    string
		request proxyRequest
	}{
		{"CONNECT without credentials", proxyRequest{method: http.MethodConnect, target: target, padded: true}},
		{"CONNECT with a wrong password", proxyRequest{
			method: http.MethodConnect, target: target, padded: true,
			authorization: credentials{known.UUID, "not-the-secret"}.header(),
		}},
		{"CONNECT with another client's password", proxyRequest{
			method: http.MethodConnect, target: target, padded: true,
			authorization: credentials{known.UUID, testClients[1].Password}.header(),
		}},
		{"CONNECT as an unknown client", proxyRequest{
			method: http.MethodConnect, target: target, padded: true,
			authorization: credentials{"99999999-9999-4999-8999-999999999999", known.Password}.header(),
		}},
		{"CONNECT with a username that is no UUID", proxyRequest{
			method: http.MethodConnect, target: target, padded: true,
			authorization: credentials{"not-a-uuid", known.Password}.header(),
		}},
		{"CONNECT with undecodable credentials", proxyRequest{
			method: http.MethodConnect, target: target, padded: true, authorization: "Basic !!not-base64!!",
		}},
		{"GET with valid credentials", proxyRequest{
			method: http.MethodGet, target: target, authorization: credentialsOf(known).header(),
		}},
	}
	for _, via := range bothTransports {
		for _, tc := range probes {
			t.Run(via.name+"/"+tc.name, func(t *testing.T) {
				f := startServer(t)
				got := probe(t, via.dial(t, f.address(), f.roots), tc.request)
				want := probe(t, via.dial(t, plainAddress, plainRoots), tc.request)

				if want.status != http.StatusNotFound || want.body != "404 page not found\n" {
					t.Fatalf("the reference web server answered %d %q; the comparison below would prove nothing", want.status, want.body)
				}
				if got != want {
					t.Fatalf("probe can tell the proxy from a web server:\n got %+v\nwant %+v", got, want)
				}
				if users, targets := f.relay.Users(), f.relay.Targets(); len(users) != 0 || len(targets) != 0 {
					t.Fatalf("probe reached the relay: users %v, targets %v", users, targets)
				}
			})
		}
	}
}

func TestTransfersLongerThanThePaddedFramesArriveIntact(t *testing.T) {
	// Twelve writes outlast the 8 padded frames; 65535 is the largest payload one frame holds.
	chunkSizes := []int{65535, 1, 40000, 65535, 300, 65535, 2, 50000, 65535, 65535, 30000, 7}
	for _, via := range bothTransports {
		t.Run(via.name, func(t *testing.T) {
			f := startServer(t)
			_, opened := mustConnect(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[0], relaytest.EchoTCP(t), true))

			var sent []byte
			for _, size := range chunkSizes {
				sent = append(sent, randomBytes(t, size)...)
			}
			uploaded := make(chan error, 1)
			go func() {
				remaining := sent
				for _, size := range chunkSizes {
					if _, err := opened.Write(remaining[:size]); err != nil {
						uploaded <- fmt.Errorf("upload chunk of %d bytes: %w", size, err)
						return
					}
					remaining = remaining[size:]
				}
				uploaded <- nil
			}()

			received := readExactly(t, opened, len(sent))
			if err := <-uploaded; err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(received, sent) {
				t.Fatalf("%d bytes came back altered after passing through the tunnel twice", len(sent))
			}
			if frames := len(opened.Reader.(*specReader).frameSizes); frames != paddedFrameCount {
				t.Fatalf("download used %d padded frames, want %d before the stream turns raw", frames, paddedFrameCount)
			}
		})
	}
}

func TestTrafficCountsEachDirectionsPayloadWithoutPadding(t *testing.T) {
	const uploadSize, downloadSize = 5000, 1234
	target := listenTarget(t, func(conn *net.TCPConn) {
		if _, err := io.CopyN(io.Discard, conn, uploadSize); err == nil {
			_, _ = conn.Write(make([]byte, downloadSize))
		}
	})
	f := startServer(t)
	_, opened := mustConnect(t, dialHTTP2(t, f.address(), f.roots), connectRequest(testClients[1], target, true))
	upload := randomBytes(t, uploadSize)
	for _, part := range [][]byte{upload[:1200], upload[1200:1201], upload[1201:]} {
		mustWrite(t, opened, part)
	}
	readExactly(t, opened, downloadSize)

	up, down, deltas := f.server.CollectAllTraffic()
	want := []tuic.ClientTrafficDelta{{
		TrafficID: testClients[1].TrafficID, Email: testClients[1].Email, UUID: testClients[1].UUID,
		InboundID: testInboundID, Up: uploadSize, Down: downloadSize,
	}}
	if up != uploadSize || down != downloadSize || !slices.Equal(deltas, want) {
		t.Fatalf("traffic is up=%d down=%d deltas=%+v, want %d/%d and %+v", up, down, deltas, uploadSize, downloadSize, want)
	}
}

func TestRevokedClientLosesItsLiveTunnel(t *testing.T) {
	for _, via := range bothTransports {
		t.Run(via.name, func(t *testing.T) {
			f := startServer(t)
			echo := relaytest.EchoTCP(t)
			_, kept := mustConnect(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[0], echo, true))
			_, revoked := mustConnect(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[1], echo, true))
			assertEcho(t, kept, []byte("kept client, before"))
			assertEcho(t, revoked, []byte("revoked client, before"))

			f.server.UpdateUsers([]tuic.TuicClientSettings{testClients[0], testClients[2]})

			if leftover, _ := readUntilEnd(t, revoked); len(leftover) != 0 {
				t.Fatalf("revoked tunnel delivered %q before ending", leftover)
			}
			assertEcho(t, kept, []byte("kept client, after"))
			again := probe(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[1], echo, true))
			if again.status != http.StatusNotFound {
				t.Fatalf("revoked client's new CONNECT answered %d, want the 404 of a web server", again.status)
			}
			if users := f.relay.Users(); !slices.Equal(users, []string{testClients[0].Email, testClients[1].Email}) {
				t.Fatalf("relay saw users %v, want the two tunnels opened before the revocation", users)
			}
		})
	}
}

// authenticatedUser is the registration a request with the client's credentials resolves to.
func authenticatedUser(t *testing.T, server *Server, client tuic.TuicClientSettings) *tuic.User {
	t.Helper()
	request := httptest.NewRequest(http.MethodConnect, "//example.com:443", nil)
	request.Header.Set("Proxy-Authorization", credentialsOf(client).header())
	user, authenticated := server.authenticate(request)
	if !authenticated {
		t.Fatalf("valid credentials of %s were not accepted", client.Email)
	}
	return user
}

// acceptedConn is a connection as the listener hands it to net/http, without the TLS layer.
func acceptedConn(t *testing.T, server *Server) *connSession {
	t.Helper()
	clientEnd, serverEnd := net.Pipe()
	conn, admitted := newConnSession(server, serverEnd)
	if !admitted {
		t.Fatal("connection refused while none awaits authentication")
	}
	t.Cleanup(func() {
		_ = clientEnd.Close()
		_ = conn.Close()
	})
	return conn
}

func TestClientRevokedBetweenAuthenticationAndJoinIsRefused(t *testing.T) {
	f := startServer(t)
	user := authenticatedUser(t, f.server, testClients[1])
	f.server.UpdateUsers([]tuic.TuicClientSettings{testClients[0], testClients[2]})

	_, release, err := acceptedConn(t, f.server).join(user)
	if release != nil {
		release()
	}
	if !errors.Is(err, errClientRevoked) {
		t.Fatalf("join of a client revoked after it authenticated returned %v, want %v", err, errClientRevoked)
	}
}

func TestOneClientsConnectionsAreCappedWhileOthersStillJoin(t *testing.T) {
	f := startServer(t)
	capped, other := authenticatedUser(t, f.server, testClients[0]), authenticatedUser(t, f.server, testClients[1])
	for range maxSessionsPerClient {
		_, release, err := acceptedConn(t, f.server).join(capped)
		if err != nil {
			t.Fatalf("join below the cap: %v", err)
		}
		t.Cleanup(release)
	}

	if _, release, err := acceptedConn(t, f.server).join(capped); !errors.Is(err, relaysrv.ErrSessionLimit) {
		if release != nil {
			release()
		}
		t.Fatalf("connection %d of one client joined with %v, want %v", maxSessionsPerClient+1, err, relaysrv.ErrSessionLimit)
	}
	_, release, err := acceptedConn(t, f.server).join(other)
	if err != nil {
		t.Fatalf("another client's join was refused while the first sits at its cap: %v", err)
	}
	release()
}

// awaitsClientHello reports whether the server kept a fresh TCP connection open for a handshake.
func awaitsClientHello(t *testing.T, address string) bool {
	t.Helper()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatalf("dial %s: %v", address, err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	_, err = conn.Read(make([]byte, 1))
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	if !errors.Is(err, io.EOF) {
		t.Fatalf("read from a connection that sent nothing: %v, want a timeout or the server's close", err)
	}
	return false
}

func TestConnectionsThatNeverAuthenticateAreBounded(t *testing.T) {
	f := startServerWith(t, serverOptions{beforeStart: func(server *Server) { server.pendingLimit = 2 }})
	// An authenticated connection no longer counts against the bound.
	_, opened := mustConnect(t, dialHTTP2(t, f.address(), f.roots), connectRequest(testClients[0], relaytest.EchoTCP(t), true))
	first := dialTLS(t, f.address(), f.roots, "h2")
	dialTLS(t, f.address(), f.roots, "h2")

	if awaitsClientHello(t, f.address()) {
		t.Fatal("a third unauthenticated connection was kept open past a bound of 2")
	}
	assertEcho(t, opened, []byte("authenticated tunnel is untouched"))
	_ = first.Close()
	deadline := time.Now().Add(testTimeout)
	for !awaitsClientHello(t, f.address()) {
		if time.Now().After(deadline) {
			t.Fatalf("no new connection was accepted %s after an unauthenticated one closed", testTimeout)
		}
	}
}

func TestRequestHeadersFarBeyondANaiveClientsAreRefused(t *testing.T) {
	f := startServer(t)
	request := connectRequest(testClients[0], relaytest.EchoTCP(t), true)
	request.authorization += "\r\nX-Filler: " + strings.Repeat("a", 32<<10)
	response, opened, err := dialHTTP1(t, f.address(), f.roots).do(t, request)
	if err != nil {
		t.Fatalf("CONNECT with a 32 KiB header got no response: %v", err)
	}
	if opened != nil {
		opened.abort()
	}
	if response.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("CONNECT with a 32 KiB header answered %s, want 431", response.Status)
	}
	if users := f.relay.Users(); len(users) != 0 {
		t.Fatalf("relay was dialed for %v", users)
	}
}

func TestBytesBilledWhileARevokedTunnelUnwindsAreCollected(t *testing.T) {
	f := startServer(t)
	revoked := testClients[1]
	user := authenticatedUser(t, f.server, revoked)
	conn := acceptedConn(t, f.server)
	session, release, err := conn.join(user)
	if err != nil {
		t.Fatalf("join: %v", err)
	}

	f.server.UpdateUsers([]tuic.TuicClientSettings{testClients[0], testClients[2]})
	<-session.Context().Done()
	_ = conn.Close()
	// A registration released without waiting for the tunnel is gone by now.
	time.Sleep(50 * time.Millisecond)
	f.server.CollectAllTraffic()
	user.Traffic.BytesUp.Add(700)
	release()

	_, _, deltas := f.server.CollectAllTraffic()
	want := []tuic.ClientTrafficDelta{{
		TrafficID: revoked.TrafficID, Email: revoked.Email, UUID: revoked.UUID, InboundID: testInboundID, Up: 700,
	}}
	if !slices.Equal(deltas, want) {
		t.Fatalf("bytes billed after the connection closed were collected as %+v, want %+v", deltas, want)
	}
}

func waitForNoHandlers(t *testing.T, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for runningHandlers() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d handlers are still running %s after the revocation", runningHandlers(), within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRevocationStopsAHijackedRelayWhoseUploadAlreadyEnded(t *testing.T) {
	uploadEnded, testOver := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(testOver) })
	// The target stays silent after the upload, so nothing but the revocation ends the relay.
	target := listenTarget(t, func(conn *net.TCPConn) {
		_, _ = io.Copy(io.Discard, conn)
		close(uploadEnded)
		<-testOver
	})
	f := startServer(t)
	_, opened := mustConnect(t, dialHTTP1(t, f.address(), f.roots), connectRequest(testClients[1], target, true))
	mustWrite(t, opened, []byte("all the client sends"))
	if err := opened.finishUpload(); err != nil {
		t.Fatalf("finish upload: %v", err)
	}
	select {
	case <-uploadEnded:
	case <-time.After(testTimeout):
		t.Fatal("target never saw the end of the upload")
	}
	if running := runningHandlers(); running != 1 {
		t.Fatalf("%d handlers are running for one half-closed tunnel", running)
	}

	f.server.UpdateUsers([]tuic.TuicClientSettings{testClients[0], testClients[2]})

	waitForNoHandlers(t, 2*time.Second)
}

func TestRevocationAbortsAHijackedTunnelsRelayDial(t *testing.T) {
	// This relay accepts and never answers, which leaves the dial waiting in its handshake.
	silentRelay, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("relay listen: %v", err)
	}
	t.Cleanup(func() { _ = silentRelay.Close() })
	dialArrived, dialClosed := make(chan struct{}), make(chan time.Time, 1)
	go func() {
		conn, err := silentRelay.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		close(dialArrived)
		_, _ = io.Copy(io.Discard, conn)
		dialClosed <- time.Now()
	}()
	f := startServerWith(t, serverOptions{socksRelay: &tuic.SocksRelay{InboundID: testInboundID, Addr: silentRelay.Addr().String()}})
	mustConnect(t, dialHTTP1(t, f.address(), f.roots), connectRequest(testClients[1], "example.com:443", true))
	select {
	case <-dialArrived:
	case <-time.After(testTimeout):
		t.Fatal("tunnel never dialed the relay")
	}

	revokedAt := time.Now()
	f.server.UpdateUsers([]tuic.TuicClientSettings{testClients[0], testClients[2]})

	select {
	case closedAt := <-dialClosed:
		if waited := closedAt.Sub(revokedAt); waited > 2*time.Second {
			t.Fatalf("relay dial was closed %s after the revocation", waited)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("relay dial of the revoked client is still open 2s after the revocation")
	}
}

func TestClientAuthenticatesWithAnySpellingOfItsUUID(t *testing.T) {
	client := testClients[1]
	spellings := map[string]string{
		"uppercase":      strings.ToUpper(client.UUID),
		"without dashes": strings.ReplaceAll(client.UUID, "-", ""),
	}
	for name, username := range spellings {
		t.Run(name, func(t *testing.T) {
			f := startServer(t)
			request := connectRequest(client, relaytest.EchoTCP(t), true)
			request.authorization = credentials{username, client.Password}.header()
			_, opened := mustConnect(t, dialHTTP2(t, f.address(), f.roots), request)
			assertEcho(t, opened, []byte("same client, other spelling"))
			if users := f.relay.Users(); !slices.Equal(users, []string{client.Email}) {
				t.Fatalf("relay saw users %v, want only %s", users, client.Email)
			}
		})
	}
}

func TestRejectedRequestThatNeverSendsItsBodyIsCutOff(t *testing.T) {
	f := startServerWith(t, serverOptions{beforeStart: func(server *Server) {
		server.rejectedRequestTimeout = 200 * time.Millisecond
	}})
	conn := dialTLS(t, f.address(), f.roots, "http/1.1")
	if _, err := io.WriteString(conn, "POST /upload HTTP/1.1\r\nHost: example.com\r\nContent-Length: 100000\r\n\r\n"); err != nil {
		t.Fatalf("send request head: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatalf("no answer while the announced body stays unsent: %v", err)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil || response.StatusCode != http.StatusNotFound {
		t.Fatalf("request without credentials answered %s, body error %v; want 404", response.Status, err)
	}
	if _, err := reader.ReadByte(); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("connection is still open 3s after the request was rejected")
	}
}

func TestRejectedHTTP2ResponseTheClientNeverAcceptsIsReset(t *testing.T) {
	f := startServerWith(t, serverOptions{beforeStart: func(server *Server) {
		server.rejectedRequestTimeout = 200 * time.Millisecond
	}})
	conn := dialTLS(t, f.address(), f.roots, "h2")
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(conn, http2.ClientPreface); err != nil {
		t.Fatalf("send preface: %v", err)
	}
	framer := http2.NewFramer(conn, conn)
	// A zero window lets the response headers through and stalls the body forever.
	if err := framer.WriteSettings(http2.Setting{ID: http2.SettingInitialWindowSize, Val: 0}); err != nil {
		t.Fatalf("send settings: %v", err)
	}
	var headerBlock bytes.Buffer
	encoder := hpack.NewEncoder(&headerBlock)
	for _, field := range []hpack.HeaderField{
		{Name: ":method", Value: http.MethodGet},
		{Name: ":scheme", Value: "https"},
		{Name: ":authority", Value: "example.com"},
		{Name: ":path", Value: "/"},
	} {
		if err := encoder.WriteField(field); err != nil {
			t.Fatalf("encode %s: %v", field.Name, err)
		}
	}
	const streamID = 1
	request := http2.HeadersFrameParam{StreamID: streamID, BlockFragment: headerBlock.Bytes(), EndStream: true, EndHeaders: true}
	if err := framer.WriteHeaders(request); err != nil {
		t.Fatalf("send request: %v", err)
	}

	for {
		frame, err := framer.ReadFrame()
		if err != nil {
			t.Fatalf("no reset of the stalled response within 3s: %v", err)
		}
		if reset, ok := frame.(*http2.RSTStreamFrame); ok && reset.StreamID == streamID {
			return
		}
	}
}

func TestSecondClientOnOneConnectionClosesIt(t *testing.T) {
	f := startServer(t)
	echo := relaytest.EchoTCP(t)
	conn := dialHTTP2(t, f.address(), f.roots)
	_, first := mustConnect(t, conn, connectRequest(testClients[0], echo, true))
	assertEcho(t, first, []byte("first client owns the connection"))

	response, _, err := conn.do(t, connectRequest(testClients[1], echo, true))
	if err == nil {
		t.Fatalf("second client was answered %s on the first client's connection, want the connection closed", response.Status)
	}
	if leftover, _ := readUntilEnd(t, first); len(leftover) != 0 {
		t.Fatalf("first client's tunnel delivered %q before ending", leftover)
	}
	if users := f.relay.Users(); !slices.Equal(users, []string{testClients[0].Email}) {
		t.Fatalf("relay saw users %v, want only %s", users, testClients[0].Email)
	}
}

// listenTarget serves each connection with handle and stops with the test.
func listenTarget(t *testing.T, handle func(conn *net.TCPConn)) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("target listen: %v", err)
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
				handle(conn.(*net.TCPConn))
			}()
		}
	}()
	return listener.Addr().String()
}

func TestFinishedUploadReachesTheTargetWhileTheReplyStillFlows(t *testing.T) {
	// The target answers only after it saw the end of the upload.
	target := listenTarget(t, func(conn *net.TCPConn) {
		received, _ := io.Copy(io.Discard, conn)
		fmt.Fprintf(conn, "target received %d bytes", received)
	})
	for _, via := range bothTransports {
		t.Run(via.name, func(t *testing.T) {
			f := startServer(t)
			_, opened := mustConnect(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[0], target, true))
			mustWrite(t, opened, []byte("first part, "))
			mustWrite(t, opened, []byte("second part"))
			if err := opened.finishUpload(); err != nil {
				t.Fatalf("finish upload: %v", err)
			}

			reply, err := readUntilEnd(t, opened)
			if err != nil || string(reply) != "target received 23 bytes" {
				t.Fatalf("after finishing the upload the tunnel gave %q, %v; want the target's reply and a clean end", reply, err)
			}
		})
	}
}

func TestHTTP1UploadContinuesAfterTheTargetFinishedSending(t *testing.T) {
	uploadSeen := make(chan string, 1)
	target := listenTarget(t, func(conn *net.TCPConn) {
		fmt.Fprint(conn, "target speaks first")
		_ = conn.CloseWrite()
		upload, _ := io.ReadAll(conn)
		uploadSeen <- string(upload)
	})
	f := startServer(t)
	_, opened := mustConnect(t, dialHTTP1(t, f.address(), f.roots), connectRequest(testClients[0], target, true))

	greeting, err := readUntilEnd(t, opened)
	if err != nil || string(greeting) != "target speaks first" {
		t.Fatalf("download gave %q, %v; want the target's greeting and a clean end", greeting, err)
	}
	mustWrite(t, opened, []byte("client answers after the download ended"))
	if err := opened.finishUpload(); err != nil {
		t.Fatalf("finish upload: %v", err)
	}
	select {
	case upload := <-uploadSeen:
		if upload != "client answers after the download ended" {
			t.Fatalf("target received %q after closing its sending side", upload)
		}
	case <-time.After(testTimeout):
		t.Fatal("target never saw the end of the upload")
	}
}

func TestHTTP2DownloadEndsCleanlyWhenTheTargetCloses(t *testing.T) {
	target := listenTarget(t, func(conn *net.TCPConn) { fmt.Fprint(conn, "all the target has") })
	f := startServer(t)
	_, opened := mustConnect(t, dialHTTP2(t, f.address(), f.roots), connectRequest(testClients[0], target, true))

	// The upload stays open: only the server can end this stream.
	download, err := readUntilEnd(t, opened)
	if err != nil || string(download) != "all the target has" {
		t.Fatalf("download gave %q, %v; want the target's bytes and a clean end of stream", download, err)
	}
}

// runningHandlers counts the goroutines that are inside the server's request handling.
func runningHandlers() int {
	stacks := make([]byte, 4<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	return bytes.Count(stacks, []byte("naive.(*Server).handleRequest("))
}

func TestCloseReturnsAfterTunnelHandlersStoppedAndFreesThePort(t *testing.T) {
	f := startServer(t)
	echo := relaytest.EchoTCP(t)
	// Many handlers have to unwind, so a Close that does not wait is caught with some still running.
	var tunnels []*tunnel
	multiplexed := dialHTTP2(t, f.address(), f.roots)
	for range 96 {
		_, opened := mustConnect(t, multiplexed, connectRequest(testClients[0], echo, true))
		tunnels = append(tunnels, opened)
	}
	for range 4 {
		_, opened := mustConnect(t, dialHTTP1(t, f.address(), f.roots), connectRequest(testClients[0], echo, true))
		tunnels = append(tunnels, opened)
	}
	for _, opened := range tunnels {
		assertEcho(t, opened, []byte("tunnel is live"))
	}
	if running := runningHandlers(); running != len(tunnels) {
		t.Fatalf("%d handlers are running for %d live tunnels", running, len(tunnels))
	}
	address := f.address()

	closed := make(chan error, 1)
	go func() { closed <- f.server.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("Close did not return while tunnels were open")
	}
	if running := runningHandlers(); running != 0 {
		t.Fatalf("Close returned with %d handlers still running", running)
	}
	for _, opened := range tunnels {
		if leftover, _ := readUntilEnd(t, opened); len(leftover) != 0 {
			t.Fatalf("tunnel delivered %q after Close", leftover)
		}
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatalf("port is still held after Close: %v", err)
	}
	_ = listener.Close()
}

func TestTargetWithoutPortIsRefusedBeforeAnyDial(t *testing.T) {
	for _, via := range bothTransports {
		t.Run(via.name, func(t *testing.T) {
			f := startServer(t)
			got := probe(t, via.dial(t, f.address(), f.roots), connectRequest(testClients[0], "example.com", true))
			if got.status != http.StatusBadRequest || got.body != "invalid CONNECT target\n" {
				t.Fatalf("CONNECT without a port answered %d %q, want 400 naming the target", got.status, got.body)
			}
			if users := f.relay.Users(); len(users) != 0 {
				t.Fatalf("relay was dialed for %v although the target was invalid", users)
			}
		})
	}
}

func TestFailedRelayDialEndsOnlyItsOwnHTTP2Stream(t *testing.T) {
	unreachable, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	refusing := unreachable.Addr().String()
	_ = unreachable.Close()

	f := startServer(t)
	conn := dialHTTP2(t, f.address(), f.roots)
	_, failed := mustConnect(t, conn, connectRequest(testClients[0], refusing, true))
	if leftover, err := readUntilEnd(t, failed); err == nil || len(leftover) != 0 {
		t.Fatalf("tunnel to a refusing target gave %q, %v; want a stream error and no data", leftover, err)
	}
	_, working := mustConnect(t, conn, connectRequest(testClients[0], relaytest.EchoTCP(t), true))
	assertEcho(t, working, []byte("same connection, next stream"))
}

func TestHTTP2IsNegotiatedWhenTheInboundALPNOmitsIt(t *testing.T) {
	streamSettings, roots := tlsStreamSettings(t, []string{"http/1.1"})
	f := startServerWith(t, serverOptions{streamSettings: streamSettings, roots: roots})
	// dialHTTP2 fails the test unless the handshake selects h2.
	_, opened := mustConnect(t, dialHTTP2(t, f.address(), f.roots), connectRequest(testClients[0], relaytest.EchoTCP(t), true))
	assertEcho(t, opened, []byte("over h2"))
}

func TestNewServerRejectsSecurityOtherThanTLSBeforeLoadingIt(t *testing.T) {
	cases := []struct {
		name           string
		streamSettings string
		wantError      string
	}{
		{"none", `{"security":"none"}`, "naive: security must be tls, not none"},
		{"unset", ``, "naive: security must be tls, not none"},
		// Loading these settings would fail on their own account before the mode is looked at.
		{"reality without settings", `{"security":"reality"}`, "naive: security must be tls, not reality"},
		{"unknown mode", `{"security":"XTLS"}`, "naive: security must be tls, not xtls"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, err := NewServer(tuic.Instance{
				Id: testInboundID, Listen: "127.0.0.1", StreamSettings: tc.streamSettings, Clients: testClients,
			}, relaytest.Start(t).SocksRelay(testInboundID))
			if err == nil {
				_ = server.Close()
				t.Fatalf("NewServer accepted security %s", tc.name)
			}
			if err.Error() != tc.wantError {
				t.Fatalf("NewServer error is %q, want %q", err, tc.wantError)
			}
		})
	}
}
