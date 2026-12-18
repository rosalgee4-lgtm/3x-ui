package anytls

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	authTimeout = 10 * time.Second
	// A session carries one stream at a time, so a busy client holds many sessions at once.
	maxSessionsPerClient = 2048
)

// Connections not yet past the password check, as the panel listener bounds its own.
var preauthLimit, preauthLimitPerSource = 2048, 256

var errUnknownPassword = errors.New("anytls: no client has this password")

type Server struct {
	*relaysrv.Base
	bind     string
	security *relaysrv.Security
	scheme   paddingScheme
	byHash   atomic.Pointer[map[[sha256.Size]byte]*tuic.User]
	listener net.Listener
	preauth  *preauthGate
}

func NewServer(inst tuic.Instance, relay *tuic.SocksRelay) (*Server, error) {
	settings, err := ParseSettings(inst.Settings)
	if err != nil {
		return nil, err
	}
	scheme, err := parsePaddingScheme(settings.PaddingScheme)
	if err != nil {
		return nil, err
	}
	security, err := relaysrv.LoadSecurity(inst.StreamSettings, nil)
	if err != nil {
		return nil, fmt.Errorf("anytls: %w", err)
	}
	if security.Kind() == relaysrv.SecurityNone {
		return nil, errors.New("anytls: security must be tls or reality")
	}
	server := &Server{
		bind: inst.BindTo(), security: security, scheme: scheme,
		preauth: newPreauthGate(preauthLimit, preauthLimitPerSource),
	}
	server.Base = relaysrv.NewBase(relaysrv.Options{
		Name:               "anytls",
		Instance:           inst,
		Relay:              relay,
		MaxSessionsPerUser: maxSessionsPerClient,
		Reindex:            server.reindex,
	})
	return server, nil
}

func (s *Server) reindex(users []*tuic.User) {
	index := make(map[[sha256.Size]byte]*tuic.User, len(users))
	for _, user := range users {
		index[sha256.Sum256([]byte(user.Password))] = user
	}
	s.byHash.Store(&index)
}

func (s *Server) Start() error {
	var config net.ListenConfig
	listener, err := config.Listen(s.Context(), "tcp", s.bind)
	if err != nil {
		return fmt.Errorf("anytls: listen on %s: %w", s.bind, err)
	}
	s.listener = listener
	s.security.Warm()
	s.ServeListener(listener, s.handle)
	s.Logf(relaysrv.LogInfo, "listener started on %s (%s)", s.bind, s.security.Kind())
	return nil
}

// Addr is the bound address, which differs from the configured one when the port was 0.
func (s *Server) Addr() net.Addr { return s.listener.Addr() }

func (s *Server) Close() error { return s.Shutdown(s.listener) }

func (s *Server) handle(raw net.Conn) {
	conn, user := s.admit(raw)
	if conn == nil {
		return
	}
	defer conn.Close()

	client := newSession(s, user, conn)
	defer client.Close()
	detach, err := s.Attach(user, client)
	if err != nil {
		s.LogLimited(relaysrv.LogWarn, "session-limit", 30*time.Second, "session refused: %v", err)
		return
	}
	defer detach()
	// A client revoked between authenticating and Attach was closed by neither.
	if !s.registered(user) {
		return
	}
	client.run()
}

// admit runs the handshake and password check inside a pre-auth slot; nil means drop raw.
func (s *Server) admit(raw net.Conn) (net.Conn, *tuic.User) {
	release, ok := s.preauth.acquire(raw.RemoteAddr())
	if !ok {
		s.LogLimited(relaysrv.LogWarn, "preauth-limit", 30*time.Second, "connection dropped: too many unauthenticated connections")
		return nil, nil
	}
	defer release()
	conn, err := s.security.Handshake(s.Context(), raw)
	if err != nil {
		s.LogLimited(relaysrv.LogDebug, "handshake", 30*time.Second, "transport handshake failed: %v", err)
		return nil, nil
	}
	_ = conn.SetReadDeadline(time.Now().Add(authTimeout))
	user, err := s.authenticate(conn)
	if err != nil {
		_ = conn.Close()
		s.LogLimited(relaysrv.LogWarn, "auth-rejected", 30*time.Second, "client authentication rejected")
		return nil, nil
	}
	_ = conn.SetReadDeadline(time.Time{})
	return conn, user
}

func (s *Server) registered(user *tuic.User) bool {
	return (*s.byHash.Load())[sha256.Sum256([]byte(user.Password))] == user
}

// authenticate reads sha256(password) and the padding the client sends with it. An unknown
// hash ends it before the padding length, which would otherwise let a prober time our reads.
func (s *Server) authenticate(conn net.Conn) (*tuic.User, error) {
	var hash [sha256.Size]byte
	if _, err := io.ReadFull(conn, hash[:]); err != nil {
		return nil, err
	}
	user, known := (*s.byHash.Load())[hash]
	if !known {
		return nil, errUnknownPassword
	}
	var padding [2]byte
	if _, err := io.ReadFull(conn, padding[:]); err != nil {
		return nil, err
	}
	if _, err := io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint16(padding[:]))); err != nil {
		return nil, err
	}
	return user, nil
}
