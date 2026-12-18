// Ported from mihomo (GPL-3.0) listener/snell/server.go, commit 52edebd.
package snell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	handshakeTimeout = 10 * time.Second
	// A client parks finished connections for reuse, so they outlive any one request.
	reuseIdleTimeout = 5 * time.Minute
	udpIdleTimeout   = 5 * time.Minute
	// Snell opens one TCP connection per concurrent stream, so a busy client holds many.
	maxSessionsPerClient = 1024
	maxUDPDatagram       = 65535
	logInterval          = 30 * time.Second
	// At 1000 clients a PSK search takes ~27ms, so a deeper queue could not drain in the handshake timeout.
	pendingPerTrialSlot = 256
	// A connection is pending for about one round trip, so this admits a burst of new streams from
	// behind one NAT while a single source can hold at most a quarter of the smallest pending pool.
	pendingPerSource    = 64
	sourceLookupTimeout = 2 * time.Second
	// A stream that names more domains than this forgets one at a time.
	maxResolvedSources = 256
	// Bound what one UDP stream buffers while lookups run; past either, a reply is dropped.
	maxSourceLookups    = 8
	maxQueuedReplyBytes = 64 << 10
)

var errUnknownClient = errors.New("snell: no client's PSK opens the first frame")

type credential struct {
	user *tuic.User
	psk  []byte
}

type Server struct {
	*relaysrv.Base
	bind        string
	settings    Settings
	credentials atomic.Pointer[[]credential]
	// trials caps concurrent PSK searches: each costs one Argon2id per client, before authentication.
	trials chan struct{}
	// pending counts connections not yet identified; past either limit the newest is dropped.
	pending            atomic.Int64
	pendingLimit       int64
	pendingSourceLimit int64
	pendingMu          sync.Mutex
	pendingBySource    map[netip.Prefix]int64
	lookupIP           func(ctx context.Context, network, host string) ([]netip.Addr, error)
	listener           net.Listener
}

func NewServer(inst tuic.Instance, relay *tuic.SocksRelay) (*Server, error) {
	settings, err := ParseSettings(inst.Settings)
	if err != nil {
		return nil, err
	}
	trialSlots := max(1, runtime.GOMAXPROCS(0)/2)
	server := &Server{
		bind:               inst.BindTo(),
		settings:           settings,
		trials:             make(chan struct{}, trialSlots),
		pendingLimit:       int64(trialSlots) * pendingPerTrialSlot,
		pendingSourceLimit: pendingPerSource,
		pendingBySource:    make(map[netip.Prefix]int64),
		lookupIP:           net.DefaultResolver.LookupNetIP,
	}
	server.Base = relaysrv.NewBase(relaysrv.Options{
		Name:               "snell",
		Instance:           inst,
		Relay:              relay,
		MaxSessionsPerUser: maxSessionsPerClient,
		Reindex:            server.reindex,
	})
	return server, nil
}

func (s *Server) reindex(users []*tuic.User) {
	credentials := make([]credential, 0, len(users))
	for _, user := range users {
		credentials = append(credentials, credential{user: user, psk: []byte(user.Password)})
	}
	s.credentials.Store(&credentials)
}

func (s *Server) Start() error {
	var config net.ListenConfig
	listener, err := config.Listen(s.Context(), "tcp", s.bind)
	if err != nil {
		return fmt.Errorf("snell: listen on %s: %w", s.bind, err)
	}
	s.listener = listener
	s.ServeListener(listener, s.handle)
	s.Logf(relaysrv.LogInfo, "listener started on %s (v%d, obfs %q)", s.bind, s.settings.Version, s.settings.Obfs)
	return nil
}

// Addr is the bound address, which differs from the configured one when the port was 0.
func (s *Server) Addr() net.Addr { return s.listener.Addr() }

func (s *Server) Close() error { return s.Shutdown(s.listener) }

func (s *Server) handle(raw net.Conn) {
	source := pendingSource(raw.RemoteAddr())
	if !s.admitPending(source) {
		return
	}
	deadline := time.Now().Add(handshakeTimeout)
	_ = raw.SetReadDeadline(deadline)
	transport := newObfsServer(raw, s.settings.Obfs)
	client, reader, err := s.identify(transport, deadline)
	s.releasePending(source)
	if errors.Is(err, errUnknownClient) {
		s.LogLimited(relaysrv.LogWarn, "auth-rejected", logInterval, "connection dropped: no client's PSK matches")
		return
	}
	if err != nil {
		s.LogLimited(relaysrv.LogDebug, "handshake", logInterval, "connection dropped before authentication: %v", err)
		return
	}

	session, err := s.OpenSession(client.user, raw)
	if err != nil {
		s.LogLimited(relaysrv.LogWarn, "session-limit", logInterval, "session refused for %s: %v", client.user.Email, err)
		return
	}
	// End closes the socket before it waits for held work, so a blocked UDP reply cannot stall it.
	defer session.End()
	// A client revoked between the PSK search and OpenSession was closed by neither.
	if !s.registered(client.user) {
		return
	}

	writer, err := newFrameWriter(transport, client.psk)
	if err != nil {
		s.Logf(relaysrv.LogError, "reply cipher for %s: %v", client.user.Email, err)
		return
	}
	stream := &stream{session: session, raw: raw, reader: reader, writer: writer}
	for {
		reusable, err := s.serveRequest(stream, client.user)
		if err != nil {
			s.LogLimited(relaysrv.LogDebug, "request", logInterval, "request from %s ended: %v", client.user.Email, err)
		}
		if !reusable || stream.awaitRequest() != nil {
			return
		}
	}
}

// pendingSource groups IPv6 peers by /64, the block one subscriber is usually handed.
func pendingSource(addr net.Addr) netip.Prefix {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return netip.Prefix{}
	}
	ip := tcp.AddrPort().Addr().Unmap().WithZone("")
	bits := 64
	if ip.Is4() {
		bits = 32
	}
	prefix, _ := ip.Prefix(bits)
	return prefix
}

func (s *Server) admitPending(source netip.Prefix) bool {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pending.Load() >= s.pendingLimit {
		s.LogLimited(relaysrv.LogWarn, "pending-full", logInterval, "connection dropped: %d already await authentication", s.pendingLimit)
		return false
	}
	if s.pendingBySource[source] >= s.pendingSourceLimit {
		s.LogLimited(relaysrv.LogWarn, "pending-source-full", logInterval, "connection from %s dropped: %d of its connections already await authentication", source, s.pendingSourceLimit)
		return false
	}
	s.pending.Add(1)
	s.pendingBySource[source]++
	return true
}

func (s *Server) releasePending(source netip.Prefix) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	s.pending.Add(-1)
	if s.pendingBySource[source]--; s.pendingBySource[source] == 0 {
		delete(s.pendingBySource, source)
	}
}

// identify finds whose PSK opens the first frame header; the reader starts over at that header.
func (s *Server) identify(transport io.Reader, deadline time.Time) (credential, *frameReader, error) {
	var opening [saltSize + sealedHeaderSize]byte
	if _, err := io.ReadFull(transport, opening[:]); err != nil {
		return credential{}, nil, err
	}
	release, err := s.acquireTrial(deadline)
	if err != nil {
		return credential{}, nil, err
	}
	defer release()

	salt, sealed := opening[:saltSize], opening[saltSize:]
	var nonce [nonceSize]byte
	var header [headerSize]byte
	for _, candidate := range *s.credentials.Load() {
		if s.Closed() {
			return credential{}, nil, net.ErrClosed
		}
		aead, err := newAEAD(candidate.psk, salt)
		if err != nil {
			return credential{}, nil, err
		}
		if _, err := aead.Open(header[:0], nonce[:], sealed, nil); err == nil {
			replay := io.MultiReader(bytes.NewReader(sealed), transport)
			return candidate, &frameReader{src: replay, aead: aead}, nil
		}
	}
	return credential{}, nil, errUnknownClient
}

func (s *Server) acquireTrial(deadline time.Time) (release func(), err error) {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case s.trials <- struct{}{}:
		return func() { <-s.trials }, nil
	case <-timer.C:
		return nil, os.ErrDeadlineExceeded
	case <-s.Context().Done():
		return nil, net.ErrClosed
	}
}

func (s *Server) registered(user *tuic.User) bool {
	return slices.ContainsFunc(*s.credentials.Load(), func(c credential) bool { return c.user == user })
}

// stream is one authenticated connection: the socket, and Snell framing over its obfs layer.
type stream struct {
	// session's context ends with the client's registration; every dial and pipe runs under it.
	session *relaysrv.Session
	raw     net.Conn
	reader  *frameReader
	writer  *frameWriter
}

// awaitRequest parks a reused connection until the next request starts to arrive.
func (st *stream) awaitRequest() error {
	_ = st.raw.SetReadDeadline(time.Now().Add(reuseIdleTimeout))
	if err := st.reader.fill(); err != nil {
		return err
	}
	return st.raw.SetReadDeadline(time.Now().Add(handshakeTimeout))
}

// discardRequest reads past what the client sent for a refused request, up to its half close.
func (st *stream) discardRequest() (reusable bool, err error) {
	_ = st.raw.SetReadDeadline(time.Now().Add(handshakeTimeout))
	_, err = io.Copy(io.Discard, st.reader)
	if errors.Is(err, errZeroChunk) {
		return true, nil
	}
	return false, err
}

func (s *Server) serveRequest(st *stream, user *tuic.User) (reusable bool, err error) {
	req, err := readRequest(st.reader)
	if err != nil {
		return false, err
	}
	_ = st.raw.SetReadDeadline(time.Time{})
	switch req.command {
	case commandPing:
		_, err := st.writer.Write([]byte{replyPong})
		return false, err
	case commandConnect, commandConnectV2:
		return s.serveTCP(st, user, req.target, req.command == commandConnectV2)
	case commandUDP:
		return false, s.serveUDP(st, user)
	default:
		return false, fmt.Errorf("snell: unknown command %d", req.command)
	}
}

func (s *Server) serveTCP(st *stream, user *tuic.User, target *tuic.Address, reuse bool) (reusable bool, err error) {
	upstream, err := s.DialTCP(st.session.Context(), user, target)
	if err != nil {
		s.LogLimited(relaysrv.LogDebug, "dial", logInterval, "TCP relay for %s failed: %v", user.Email, err)
		if _, err := st.writer.Write(errorReply("Remote unreachable")); err != nil || !reuse {
			return false, err
		}
		return st.discardRequest()
	}
	if _, err := st.writer.Write([]byte{replyTunnel}); err != nil {
		_ = upstream.Close()
		return false, err
	}
	tunnel := &tunnel{stream: st, reuse: reuse}
	s.Pipe(st.session.Context(), user, tunnel, upstream)
	return tunnel.reusable(), nil
}

// tunnel is one request's byte stream; on a reused connection it ends without closing the socket.
type tunnel struct {
	stream     *stream
	reuse      bool
	clientDone atomic.Bool
	serverDone atomic.Bool
}

func (t *tunnel) Read(p []byte) (int, error) {
	n, err := t.stream.reader.Read(p)
	if errors.Is(err, errZeroChunk) {
		t.clientDone.Store(true)
		return n, io.EOF
	}
	return n, err
}

func (t *tunnel) Write(p []byte) (int, error) { return t.stream.writer.Write(p) }

// CloseWrite ends the reply: a zero chunk when the connection lives on, else a TCP half close.
func (t *tunnel) CloseWrite() error {
	if t.reuse {
		if err := t.stream.writer.closeWrite(); err != nil {
			return err
		}
		t.serverDone.Store(true)
		return nil
	}
	if half, ok := t.stream.raw.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return t.stream.raw.Close()
}

func (t *tunnel) reusable() bool {
	return t.reuse && t.clientDone.Load() && t.serverDone.Load()
}

// Close keeps the socket only when both sides ended the request with a zero chunk.
func (t *tunnel) Close() error {
	if t.reusable() {
		return nil
	}
	return t.stream.raw.Close()
}

func (t *tunnel) SetReadDeadline(deadline time.Time) error {
	return t.stream.raw.SetReadDeadline(deadline)
}

func (s *Server) serveUDP(st *stream, user *tuic.User) error {
	if !s.settings.UDP {
		_, err := st.writer.Write(errorReply("UDP is disabled"))
		return err
	}
	association, err := s.DialUDP(st.session.Context(), user)
	if err != nil {
		_, _ = st.writer.Write(errorReply("UDP relay unavailable"))
		return fmt.Errorf("snell: open UDP relay: %w", err)
	}
	defer association.Close()
	if _, err := st.writer.Write([]byte{replyTunnel}); err != nil {
		return err
	}

	release := st.session.Hold()
	go func() {
		defer release()
		// The uplink is blocked reading the client; closing the session is what ends it.
		defer st.session.Close()
		s.relayUDPDownlink(st, user, association)
	}()
	return s.relayUDPUplink(st, user, association)
}

func (s *Server) relayUDPUplink(st *stream, user *tuic.User, association *relaysrv.UDPSession) error {
	for {
		_ = st.raw.SetReadDeadline(time.Now().Add(udpIdleTimeout))
		packet, err := st.reader.packet()
		if errors.Is(err, errZeroChunk) || errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target, payload, err := parseUDPRequest(packet)
		if err != nil {
			return err
		}
		if err := association.Send(target, payload); err != nil {
			s.LogLimited(relaysrv.LogDebug, "udp-send", logInterval, "UDP datagram from %s dropped: %v", user.Email, err)
		}
	}
}

func (s *Server) relayUDPDownlink(st *stream, user *tuic.User, association *relaysrv.UDPSession) {
	replies := newUDPReplies(st.session.Context(), s, user, st.writer.writePacket, association.BillDown)
	defer replies.wait()
	datagram := make([]byte, maxUDPDatagram)
	for {
		source, payload, err := association.ReceiveUnbilled(datagram)
		if err != nil {
			return
		}
		if err := replies.deliver(source, payload); err != nil {
			return
		}
		_ = st.raw.SetReadDeadline(time.Now().Add(udpIdleTimeout))
	}
}

// udpReplies writes a UDP stream's replies, turning the domain Xray may name as a reply's source
// into the IP Snell's reply format needs, as a stock server would after resolving it itself.
type udpReplies struct {
	server *Server
	user   *tuic.User
	ctx    context.Context
	write  func(packet []byte) error
	// billDown charges the client only for replies that went out.
	billDown func(int)
	// packet is the downlink's own buffer; lookups flush into buffers of their own.
	packet []byte

	mu          sync.Mutex
	sources     map[string]*replySource
	resolving   int
	queuedBytes int
	lookups     sync.WaitGroup
}

// replySource is one domain's address, or the replies that wait while it is looked up.
type replySource struct {
	addr      netip.Addr
	resolving bool
	queued    []queuedReply
}

type queuedReply struct {
	port    uint16
	payload []byte
}

func newUDPReplies(ctx context.Context, server *Server, user *tuic.User, write func([]byte) error, billDown func(int)) *udpReplies {
	return &udpReplies{server: server, user: user, ctx: ctx, write: write, billDown: billDown, sources: make(map[string]*replySource)}
}

// wait returns once no lookup can write any more.
func (r *udpReplies) wait() { r.lookups.Wait() }

// deliver never waits on DNS: a reply from a domain still being resolved is queued behind it.
func (r *udpReplies) deliver(source *tuic.Address, payload []byte) error {
	if ip, ok := netip.AddrFromSlice(source.IP); ok {
		return r.send(&r.packet, netip.AddrPortFrom(ip.Unmap(), source.Port), payload)
	}
	r.mu.Lock()
	entry, known := r.sources[source.Host]
	if !known {
		if r.resolving >= maxSourceLookups {
			r.mu.Unlock()
			r.drop("udp-lookups", "too many source lookups at once")
			return nil
		}
		entry = &replySource{resolving: true}
		r.remember(source.Host, entry)
		r.resolving++
		r.lookups.Add(1)
		go r.resolve(source.Host, entry)
	}
	if entry.resolving {
		queued := r.queuedBytes+len(payload) <= maxQueuedReplyBytes
		if queued {
			entry.queued = append(entry.queued, queuedReply{port: source.Port, payload: bytes.Clone(payload)})
			r.queuedBytes += len(payload)
		}
		r.mu.Unlock()
		if !queued {
			r.drop("udp-queue", "too many bytes already wait on source lookups")
		}
		return nil
	}
	addr := entry.addr
	r.mu.Unlock()
	// A client can map no reply from a made-up address to its flow, so none is sent.
	if !addr.IsValid() {
		r.drop("udp-unresolved", "its source domain does not resolve")
		return nil
	}
	return r.send(&r.packet, netip.AddrPortFrom(addr, source.Port), payload)
}

// remember evicts one settled entry when full; Go's random map order spares a stream that cycles
// through more domains than fit the miss on every reply that oldest-first eviction would cause.
func (r *udpReplies) remember(host string, entry *replySource) {
	if len(r.sources) >= maxResolvedSources {
		for known, settled := range r.sources {
			if !settled.resolving {
				delete(r.sources, known)
				break
			}
		}
	}
	r.sources[host] = entry
}

// resolve flushes the queue while holding mu, so no later reply from the domain can overtake it.
func (r *udpReplies) resolve(host string, entry *replySource) {
	defer r.lookups.Done()
	ctx, cancel := context.WithTimeout(r.ctx, sourceLookupTimeout)
	found, err := r.server.lookupIP(ctx, "ip", host)
	cancel()

	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil && len(found) > 0 {
		entry.addr = found[0].Unmap()
	}
	entry.resolving = false
	r.resolving--
	queued := entry.queued
	entry.queued = nil
	for _, reply := range queued {
		r.queuedBytes -= len(reply.payload)
	}
	if !entry.addr.IsValid() {
		r.drop("udp-unresolved", "its source domain does not resolve")
		return
	}
	var packet []byte
	for _, reply := range queued {
		if r.send(&packet, netip.AddrPortFrom(entry.addr, reply.port), reply.payload) != nil {
			return
		}
	}
}

func (r *udpReplies) send(buffer *[]byte, source netip.AddrPort, payload []byte) error {
	packet, fits := appendUDPResponse((*buffer)[:0], source, payload)
	*buffer = packet
	if !fits {
		r.drop("udp-oversize", "larger than a Snell frame")
		return nil
	}
	if err := r.write(packet); err != nil {
		return err
	}
	r.billDown(len(payload))
	return nil
}

func (r *udpReplies) drop(key, reason string) {
	r.server.LogLimited(relaysrv.LogDebug, key, logInterval, "UDP reply to %s dropped: %s", r.user.Email, reason)
}
