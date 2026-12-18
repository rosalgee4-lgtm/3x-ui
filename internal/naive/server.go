package naive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
	"github.com/mhsanaei/3x-ui/v3/internal/web/network"
)

const (
	// Also bounds the TLS handshake, which net/http runs under the header deadline.
	requestHeaderTimeout = 10 * time.Second
	// Without it a prober could park connections that never authenticate.
	idleConnTimeout = 5 * time.Minute
	logInterval     = 30 * time.Second
	// Over HTTP/1.1 each tunnel is its own connection: Chrome opens up to 128 per proxy plus 128
	// for WebSockets, so four such browsers can share one client before this binds.
	maxSessionsPerClient = 1024
	// Each holds a goroutine and TLS and HTTP buffers; a client is pending only until its first CONNECT.
	maxPendingConns = 1024
	// A stock client's CONNECT headers come to about half a KiB; the rest is room for --extra-headers.
	maxHeaderBytes = 16 << 10
)

type Server struct {
	*relaysrv.Base
	bind      string
	tlsConfig *tls.Config
	byUUID    atomic.Pointer[map[string]*tuic.User]
	http      *http.Server
	listener  net.Listener
	// A mux without routes is the web server every unauthenticated request is answered by.
	webServer *http.ServeMux
	// rejectedRequestTimeout bounds the body and response I/O of a request that gets no tunnel.
	rejectedRequestTimeout time.Duration
	// pending counts connections that have not authenticated; past pendingLimit new ones are closed.
	pending      atomic.Int64
	pendingLimit int64

	handlerMu sync.Mutex
	stopping  bool
	handlers  sync.WaitGroup
}

func NewServer(inst tuic.Instance, relay *tuic.SocksRelay) (*Server, error) {
	kind, err := securityKind(inst.StreamSettings)
	if err != nil {
		return nil, fmt.Errorf("naive: %w", err)
	}
	if kind != relaysrv.SecurityTLS {
		return nil, fmt.Errorf("naive: security must be tls, not %s", kind)
	}
	security, err := relaysrv.LoadSecurity(inst.StreamSettings, []string{"h2", "http/1.1"})
	if err != nil {
		return nil, fmt.Errorf("naive: %w", err)
	}
	tlsConfig := security.TLSConfig().Clone()
	// Stock naiveproxy clients only speak HTTP/2, whatever the inbound's ALPN list says.
	if !slices.Contains(tlsConfig.NextProtos, "h2") {
		tlsConfig.NextProtos = append([]string{"h2"}, tlsConfig.NextProtos...)
	}
	server := &Server{
		bind:                   inst.BindTo(),
		tlsConfig:              tlsConfig,
		webServer:              http.NewServeMux(),
		rejectedRequestTimeout: requestHeaderTimeout,
		pendingLimit:           maxPendingConns,
	}
	server.Base = relaysrv.NewBase(relaysrv.Options{
		Name:               "naive",
		Instance:           inst,
		Relay:              relay,
		MaxSessionsPerUser: maxSessionsPerClient,
		Reindex:            server.reindex,
	})
	server.http = &http.Server{
		Handler:           http.HandlerFunc(server.serveHTTP),
		ReadHeaderTimeout: requestHeaderTimeout,
		IdleTimeout:       idleConnTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		BaseContext:       func(net.Listener) context.Context { return server.Context() },
		ConnContext:       withSession,
		ErrorLog:          log.New(serverLog{server.Base}, "", 0),
	}
	return server, nil
}

// securityKind reads only the mode, so another mode is refused before anything is built from it.
func securityKind(streamSettings string) (string, error) {
	var stream struct {
		Security string `json:"security"`
	}
	if strings.TrimSpace(streamSettings) != "" {
		if err := json.Unmarshal([]byte(streamSettings), &stream); err != nil {
			return "", fmt.Errorf("stream settings: %w", err)
		}
	}
	if stream.Security == "" {
		return relaysrv.SecurityNone, nil
	}
	return strings.ToLower(stream.Security), nil
}

func (s *Server) reindex(users []*tuic.User) {
	index := make(map[string]*tuic.User, len(users))
	for _, user := range users {
		index[user.UUIDStr] = user
	}
	s.byUUID.Store(&index)
}

func (s *Server) isRegistered(user *tuic.User) bool {
	return (*s.byUUID.Load())[user.UUIDStr] == user
}

func (s *Server) Start() error {
	var config net.ListenConfig
	listener, err := config.Listen(s.Context(), "tcp", s.bind)
	if err != nil {
		return fmt.Errorf("naive: listen on %s: %w", s.bind, err)
	}
	s.listener = listener
	s.SetRunning(true)
	s.Go(func() {
		network.ServeHTTP(s.http, sessionListener{Listener: listener, server: s}, fmt.Sprintf("naive inbound %d", s.InboundID()))
		if !s.Closed() {
			s.SetRunning(false)
		}
	})
	s.Logf(relaysrv.LogInfo, "listener started on %s", s.bind)
	return nil
}

// Addr is the bound address, which differs from the configured one when the port was 0.
func (s *Server) Addr() net.Addr { return s.listener.Addr() }

// Close returns once every request handler has returned, tunnels included. The HTTP
// server closes first so that its accept loop ends as a shutdown, not as a failure.
func (s *Server) Close() error {
	s.handlerMu.Lock()
	s.stopping = true
	s.handlerMu.Unlock()
	err := s.Shutdown(s.http, s.listener)
	s.handlers.Wait()
	return err
}

// enterHandler refuses new handlers once Close has started waiting for the running ones.
func (s *Server) enterHandler() bool {
	s.handlerMu.Lock()
	defer s.handlerMu.Unlock()
	if s.stopping {
		return false
	}
	s.handlers.Add(1)
	return true
}

func (s *Server) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	if !s.enterHandler() {
		panic(http.ErrAbortHandler)
	}
	defer s.handlers.Done()
	s.handleRequest(writer, request)
}

func (s *Server) handleRequest(writer http.ResponseWriter, request *http.Request) {
	user, authenticated := s.authenticate(request)
	if !authenticated || request.Method != http.MethodConnect {
		s.answerAsWebServer(writer, request)
		return
	}
	target, err := relaysrv.ParseHostPort(request.URL.Host)
	if err != nil {
		s.boundRejectedRequest(writer)
		http.Error(writer, "invalid CONNECT target", http.StatusBadRequest)
		return
	}
	conn := sessionOf(request)
	session, release, err := conn.join(user)
	if err != nil {
		s.LogLimited(relaysrv.LogWarn, "join", logInterval, "connection from %s refused for %s: %v", request.RemoteAddr, user.Email, err)
		_ = conn.Close()
		return
	}
	defer release()
	ctx, cancel := tunnelContext(session, request)
	defer cancel()
	stream, leaveHandler, err := openStream(writer, request)
	if err != nil {
		s.LogLimited(relaysrv.LogDebug, "open", logInterval, "tunnel for %s not opened: %v", user.Email, err)
		return
	}
	defer leaveHandler()
	upstream, err := s.DialTCP(ctx, user, target)
	if err != nil {
		_ = stream.Close()
		s.LogLimited(relaysrv.LogWarn, "dial", logInterval, "relay dial for %s failed: %v", user.Email, err)
		return
	}
	s.Pipe(ctx, user, stream, upstream)
}

// answerAsWebServer treats whatever is not an authenticated CONNECT as a Go web server
// with no routes would, so a probe cannot tell that a proxy listens here.
func (s *Server) answerAsWebServer(writer http.ResponseWriter, request *http.Request) {
	level := relaysrv.LogDebug
	if request.Header.Get("Proxy-Authorization") != "" {
		level = relaysrv.LogWarn
	}
	s.LogLimited(level, "unauthenticated", logInterval, "%s from %s answered as a plain web server", request.Method, request.RemoteAddr)
	s.boundRejectedRequest(writer)
	s.webServer.ServeHTTP(writer, request)
}

// boundRejectedRequest covers what ReadHeaderTimeout does not: net/http waits for an unread
// HTTP/1.1 body before it writes the response, so the write deadline outlasts that wait.
func (s *Server) boundRejectedRequest(writer http.ResponseWriter) {
	controller, bodyDeadline := http.NewResponseController(writer), time.Now().Add(s.rejectedRequestTimeout)
	_ = controller.SetReadDeadline(bodyDeadline)
	_ = controller.SetWriteDeadline(bodyDeadline.Add(s.rejectedRequestTimeout))
}

// authenticate hashes both passwords so the comparison leaks neither content nor length.
// The username may be any spelling of the client's UUID the panel stored and exported.
func (s *Server) authenticate(request *http.Request) (*tuic.User, bool) {
	username, password, ok := parseBasicCredentials(request.Header.Get("Proxy-Authorization"))
	if !ok {
		return nil, false
	}
	var user *tuic.User
	if id, err := uuid.Parse(username); err == nil {
		user = (*s.byUUID.Load())[id.String()]
	}
	expected := ""
	if user != nil {
		expected = user.Password
	}
	given, wanted := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(expected))
	if subtle.ConstantTimeCompare(given[:], wanted[:]) != 1 || user == nil {
		return nil, false
	}
	return user, true
}

func parseBasicCredentials(header string) (username, password string, ok bool) {
	scheme, encoded, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", "", false
	}
	return strings.Cut(string(decoded), ":")
}

// serverLog receives net/http's own complaints: mostly failed handshakes from scanners,
// which stay at debug level, and handler panics, which must not.
type serverLog struct{ base *relaysrv.Base }

func (l serverLog) Write(line []byte) (int, error) {
	message := bytes.TrimSpace(line)
	if bytes.Contains(message, []byte("panic serving")) {
		l.base.Logf(relaysrv.LogError, "%s", message)
	} else {
		l.base.LogLimited(relaysrv.LogDebug, "http", logInterval, "%s", message)
	}
	return len(line), nil
}

var _ tuic.RelayServer = (*Server)(nil)
