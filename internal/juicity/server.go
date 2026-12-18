package juicity

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apernet/quic-go"
	xraycongestion "github.com/xtls/xray-core/transport/internet/hysteria/congestion"
	"github.com/xtls/xray-core/transport/internet/hysteria/congestion/bbr"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	maxPending          = 256
	maxPendingPerSource = 32
	retryThreshold      = 64
	maxSessions         = 32
	headerTimeout       = 10 * time.Second
)

type Server struct {
	*relaysrv.Base
	bind        string
	tlsConfig   *tls.Config
	controller  atomic.Value
	authTimeout time.Duration
	udpIdle     time.Duration

	usersMu sync.RWMutex
	users   map[[16]byte]*tuic.User

	pendingMu       sync.Mutex
	pending         chan struct{}
	pendingBySource map[netip.Prefix]int

	listener  *quic.Listener
	transport *quic.Transport
	closeOnce sync.Once
	closeErr  error
}

func NewServer(inst tuic.Instance, relay *tuic.SocksRelay) (*Server, error) {
	if err := inst.ValidateClients(); err != nil {
		return nil, err
	}
	settings, err := ParseSettings(inst.Settings)
	if err != nil {
		return nil, err
	}
	var stream struct {
		Security string `json:"security"`
	}
	if err := json.Unmarshal([]byte(inst.StreamSettings), &stream); err != nil || !strings.EqualFold(stream.Security, relaysrv.SecurityTLS) {
		return nil, errors.New("juicity: security must be tls")
	}
	security, err := relaysrv.LoadSecurity(inst.StreamSettings, nil)
	if err != nil {
		return nil, fmt.Errorf("juicity: %w", err)
	}
	config := security.TLSConfig().Clone()
	config.MinVersion = tls.VersionTLS13
	config.NextProtos = []string{"h3"}
	s := &Server{
		bind: inst.BindTo(), tlsConfig: config, pending: make(chan struct{}, maxPending),
		pendingBySource: make(map[netip.Prefix]int),
		authTimeout:     5 * time.Second, udpIdle: 5 * time.Minute,
	}
	s.Base = relaysrv.NewBase(relaysrv.Options{
		Name: "juicity", Instance: inst, Relay: relay,
		MaxSessionsPerUser: maxSessions, Reindex: s.reindex,
	})
	s.UpdateRuntimeSettings(inst.Tag, settings.CongestionControl, inst.LogLevel)
	return s, nil
}

func (s *Server) UpdateRuntimeSettings(tag, controller, level string) {
	s.Base.UpdateRuntimeSettings(tag, controller, level)
	// The manager sends an empty controller when reconciling native drivers.
	if controller == "" {
		return
	}
	cc, err := tuic.NormalizeCongestionControl(controller)
	if err != nil {
		s.Logf(relaysrv.LogWarn, "ignoring unsupported congestion controller %q", controller)
		return
	}
	if cc == "cubic" {
		s.LogLimited(relaysrv.LogWarn, "cubic", time.Minute, "CUBIC is unavailable on the server, using New Reno")
		cc = "new_reno"
	}
	s.controller.Store(cc)
}

// Keep lookup and Attach atomic with removal, including an in-flight password rotation.
func (s *Server) UpdateUsers(clients []tuic.TuicClientSettings) {
	s.usersMu.Lock()
	defer s.usersMu.Unlock()
	s.Base.UpdateUsers(clients)
}

func (s *Server) reindex(users []*tuic.User) {
	next := make(map[[16]byte]*tuic.User, len(users))
	for _, user := range users {
		next[user.UUID] = user
	}
	s.users = next
}

type pendingKey struct{}

func pendingSource(addr net.Addr) netip.Prefix {
	udp, _ := addr.(*net.UDPAddr)
	ip := udp.AddrPort().Addr().Unmap()
	return netip.PrefixFrom(ip, min(ip.BitLen(), 64)).Masked()
}

// Reserve half the source's slots for peers that can answer Retry, even if Initials are spoofed.
func (s *Server) needsRetry(addr net.Addr) bool {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	return len(s.pending) >= retryThreshold || s.pendingBySource[pendingSource(addr)] >= maxPendingPerSource/2
}

// Count from the first handshake packet, releasing on successful auth or any connection failure.
func (s *Server) admit(ctx context.Context, info *quic.ClientInfo) (context.Context, error) {
	source := pendingSource(info.RemoteAddr)
	s.pendingMu.Lock()
	if len(s.pending) >= cap(s.pending) || s.pendingBySource[source] >= maxPendingPerSource {
		s.pendingMu.Unlock()
		return nil, errors.New("juicity: too many pending connections")
	}
	s.pending <- struct{}{}
	s.pendingBySource[source]++
	s.pendingMu.Unlock()

	release := sync.OnceFunc(func() {
		s.pendingMu.Lock()
		<-s.pending
		s.pendingBySource[source]--
		if s.pendingBySource[source] == 0 {
			delete(s.pendingBySource, source)
		}
		s.pendingMu.Unlock()
	})
	context.AfterFunc(ctx, release)
	return context.WithValue(ctx, pendingKey{}, release), nil
}

func (s *Server) Start() error {
	var lc net.ListenConfig
	socket, err := lc.ListenPacket(s.Context(), "udp", s.bind)
	if err != nil {
		return fmt.Errorf("juicity: listen on %s: %w", s.bind, err)
	}
	transport := &quic.Transport{
		Conn:                socket,
		VerifySourceAddress: s.needsRetry,
		ConnContext:         s.admit,
	}
	listener, err := transport.Listen(s.tlsConfig, &quic.Config{
		MaxIncomingStreams: 128, MaxIncomingUniStreams: 3,
		InitialStreamReceiveWindow: 128 << 10, InitialConnectionReceiveWindow: 256 << 10,
		MaxIdleTimeout: 6 * time.Minute,
	})
	if err != nil {
		_ = transport.Close()
		_ = socket.Close()
		return fmt.Errorf("juicity: QUIC listen: %w", err)
	}
	s.transport, s.listener = transport, listener
	s.SetRunning(true)
	s.Go(s.accept)
	s.Logf(relaysrv.LogInfo, "listener started on %s", listener.Addr())
	return nil
}

func (s *Server) Addr() net.Addr { return s.listener.Addr() }

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		if s.listener == nil {
			s.closeErr = s.Shutdown()
			return
		}
		// Close tracked connections before stopping the transport so peers receive CONNECTION_CLOSE.
		s.closeErr = errors.Join(s.Shutdown(s.listener), s.transport.Close(), s.transport.Conn.Close())
	})
	return s.closeErr
}

type connection struct{ *quic.Conn }

func (c connection) Close() error { return c.CloseWithError(0x101, "") }

func (s *Server) accept() {
	for {
		// Let listener.Close drain completed handshakes before transport.Close drops the socket.
		conn, err := s.listener.Accept(context.Background())
		if err != nil {
			if !s.Closed() {
				s.SetRunning(false)
				s.Logf(relaysrv.LogError, "listener stopped accepting connections: %v", err)
			}
			return
		}
		s.Go(func() { s.handle(connection{conn}) })
	}
}

func (s *Server) handle(conn connection) {
	untrack := s.Track(conn)
	user, detach, err := s.authenticate(conn)
	untrack()
	if err != nil {
		s.LogLimited(relaysrv.LogDebug, "auth", 30*time.Second, "authentication rejected: %v", err)
		_ = conn.CloseWithError(0x100, "")
		return
	}
	defer detach()
	conn.Context().Value(pendingKey{}).(func())()
	if s.controller.Load() == "bbr" {
		xraycongestion.UseBBR(conn.Conn, bbr.ProfileStandard)
	}

	// QUIC queues pipelined requests during auth. Drain the handlers before retiring the counters.
	var streams sync.WaitGroup
	defer streams.Wait()
	for {
		stream, err := conn.AcceptStream(conn.Context())
		if err != nil {
			return
		}
		streams.Go(func() { s.serveStream(conn.Context(), stream, user) })
	}
}
