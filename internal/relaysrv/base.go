// Package relaysrv is the shared runtime for native relay inbounds other than TUIC:
// user table, session revocation, traffic counters and the loopback relay into Xray.
package relaysrv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	LogDebug uint32 = iota
	LogInfo
	LogWarn
	LogError
)

var (
	ErrSessionLimit  = errors.New("relay: client session limit reached")
	ErrUDPRelayLimit = errors.New("relay: client UDP relay limit reached")
)

// Base carries everything a protocol server shares; the protocol adds its listener and framing.
type Base struct {
	name        string
	id          int
	maxSessions int64
	reindex     func([]*tuic.User)

	tag      atomic.Pointer[string]
	logLevel atomic.Uint32

	users *tuic.UserRegistry
	relay *tuic.SocksRelay

	lastOnline  sync.Map // email -> time.Time
	logThrottle sync.Map // key -> *atomic.Int64

	mu        sync.Mutex
	userConns map[*tuic.User]map[io.Closer]struct{}
	conns     map[io.Closer]struct{}

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	closed  atomic.Bool
	running atomic.Bool
}

// Options configures a Base. Reindex runs under no lock after every user change.
type Options struct {
	Name     string
	Instance tuic.Instance
	Relay    *tuic.SocksRelay
	// MaxSessionsPerUser caps one client's concurrent transport connections; zero means no cap.
	MaxSessionsPerUser int
	Reindex            func([]*tuic.User)
}

func NewBase(opts Options) *Base {
	ctx, cancel := context.WithCancel(context.Background())
	b := &Base{
		name:        opts.Name,
		id:          opts.Instance.Id,
		maxSessions: int64(opts.MaxSessionsPerUser),
		reindex:     opts.Reindex,
		users:       tuic.NewUserRegistry(),
		relay:       opts.Relay,
		userConns:   make(map[*tuic.User]map[io.Closer]struct{}),
		conns:       make(map[io.Closer]struct{}),
		ctx:         ctx,
		cancel:      cancel,
	}
	b.UpdateRuntimeSettings(opts.Instance.Tag, "", opts.Instance.LogLevel)
	b.users.SetUsers(opts.Instance.Clients)
	if b.reindex != nil {
		b.reindex(b.users.Snapshot())
	}
	return b
}

func (b *Base) Context() context.Context { return b.ctx }
func (b *Base) InboundID() int           { return b.id }
func (b *Base) IsRunning() bool          { return b.running.Load() && !b.closed.Load() }
func (b *Base) Closed() bool             { return b.closed.Load() }
func (b *Base) SetRunning(running bool)  { b.running.Store(running) }

// Go runs fn on a goroutine that Shutdown waits for.
func (b *Base) Go(fn func()) {
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		fn()
	}()
}

func (b *Base) UpdateRuntimeSettings(tag, _ string, logLevel string) {
	tagCopy := tag
	b.tag.Store(&tagCopy)
	b.logLevel.Store(ParseLogLevel(logLevel))
}

// UpdateUsers swaps the client list in place and drops the connections of revoked clients.
func (b *Base) UpdateUsers(clients []tuic.TuicClientSettings) {
	if err := tuic.ValidateClients(clients); err != nil {
		b.LogLimited(LogWarn, "users-invalid", 30*time.Second, "user update rejected: %v", err)
		return
	}
	revoked := b.users.SetUsers(clients)
	if b.reindex != nil {
		b.reindex(b.users.Snapshot())
	}
	for _, user := range revoked {
		b.closeUser(user)
	}
}

func (b *Base) HasClient(email string) bool { return b.users.HasClient(email) }

func (b *Base) GetActiveEmails(window time.Duration) []string {
	now := time.Now()
	var active []string
	b.lastOnline.Range(func(key, value any) bool {
		if now.Sub(value.(time.Time)) <= window {
			active = append(active, key.(string))
		}
		return true
	})
	return active
}

// CollectClientTraffic also refreshes who is online: bytes moved since the last drain are
// the only sign of life a long transfer or a receive-only UDP flow gives.
func (b *Base) CollectClientTraffic() []tuic.ClientTrafficDelta {
	deltas := b.users.CollectTrafficDeltas()
	if len(deltas) == 0 {
		return deltas
	}
	live := make(map[string]struct{})
	for _, user := range b.users.Snapshot() {
		live[user.Email] = struct{}{}
	}
	for i := range deltas {
		deltas[i].InboundID = b.id
		if _, registered := live[deltas[i].Email]; registered {
			b.MarkActive(deltas[i].Email)
		}
	}
	return deltas
}

func (b *Base) CollectAllTraffic() (int64, int64, []tuic.ClientTrafficDelta) {
	deltas := b.CollectClientTraffic()
	var up, down int64
	for _, delta := range deltas {
		up += delta.Up
		down += delta.Down
	}
	return up, down, deltas
}

func (b *Base) AddTestTraffic(email string, up, down int64) bool {
	b.MarkActive(email)
	return b.users.AddTestTraffic(email, up, down)
}

func (b *Base) MarkActive(email string) {
	if email != "" {
		b.lastOnline.Store(email, time.Now())
	}
}

// Track registers a not yet authenticated connection so Shutdown can close it.
func (b *Base) Track(conn io.Closer) (untrack func()) {
	b.mu.Lock()
	if b.closed.Load() {
		b.mu.Unlock()
		_ = conn.Close()
		return func() {}
	}
	b.conns[conn] = struct{}{}
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		delete(b.conns, conn)
		b.mu.Unlock()
	}
}

// Attach binds an authenticated connection to its client so revoking the client closes it.
func (b *Base) Attach(user *tuic.User, conn io.Closer) (detach func(), err error) {
	if !user.BeginSession(b.maxSessions) {
		return nil, ErrSessionLimit
	}
	b.mu.Lock()
	if b.closed.Load() {
		b.mu.Unlock()
		user.EndSession()
		return nil, net.ErrClosed
	}
	if b.userConns[user] == nil {
		b.userConns[user] = make(map[io.Closer]struct{})
	}
	b.userConns[user][conn] = struct{}{}
	b.mu.Unlock()
	b.MarkActive(user.Email)
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			if conns := b.userConns[user]; conns != nil {
				delete(conns, conn)
				if len(conns) == 0 {
					delete(b.userConns, user)
				}
			}
			b.mu.Unlock()
			user.EndSession()
		})
	}, nil
}

func (b *Base) closeUser(user *tuic.User) {
	b.mu.Lock()
	conns := make([]io.Closer, 0, len(b.userConns[user]))
	for conn := range b.userConns[user] {
		conns = append(conns, conn)
	}
	b.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

// DialTCP opens the client's stream into Xray; the email is the routing identity.
func (b *Base) DialTCP(ctx context.Context, user *tuic.User, target *tuic.Address) (net.Conn, error) {
	if !validTarget(target) {
		return nil, tuic.ErrInvalidAddr
	}
	b.MarkActive(user.Email)
	return b.relay.DialTCP(ctx, user.Email, target)
}

// Pipe relays until either side ends and bills both directions to the client.
func (b *Base) Pipe(ctx context.Context, user *tuic.User, client, upstream io.ReadWriteCloser) {
	tuic.PipeBiDirectionalContext(ctx, client, upstream, &user.Traffic.BytesUp, &user.Traffic.BytesDown)
}

// RelayTCP is DialTCP followed by Pipe for protocols with no dial acknowledgement.
func (b *Base) RelayTCP(ctx context.Context, user *tuic.User, target *tuic.Address, client io.ReadWriteCloser) error {
	upstream, err := b.DialTCP(ctx, user, target)
	if err != nil {
		return err
	}
	b.Pipe(ctx, user, client, upstream)
	return nil
}

// UDPSession is one client's SOCKS UDP association into Xray with billing applied.
type UDPSession struct {
	session *tuic.SocksUDPSession
	user    *tuic.User
	base    *Base
	closing sync.Once
}

// DialUDP holds one of the client's UDP relay slots: each association costs a host port.
func (b *Base) DialUDP(ctx context.Context, user *tuic.User) (*UDPSession, error) {
	if !user.BeginUDPRelay() {
		return nil, ErrUDPRelayLimit
	}
	b.MarkActive(user.Email)
	session, err := b.relay.DialUDP(ctx, user.Email)
	if err != nil {
		user.EndUDPRelay()
		return nil, err
	}
	return &UDPSession{session: session, user: user, base: b}, nil
}

func (s *UDPSession) Send(target *tuic.Address, payload []byte) error {
	if !validTarget(target) {
		return tuic.ErrInvalidAddr
	}
	if _, err := s.session.Send(target, payload); err != nil {
		return err
	}
	s.user.Traffic.BytesUp.Add(int64(len(payload)))
	s.base.MarkActive(s.user.Email)
	return nil
}

// Receive returns the datagram's source and a payload slice aliasing buf, billed as delivered.
func (s *UDPSession) Receive(buf []byte) (*tuic.Address, []byte, error) {
	source, payload, err := s.ReceiveUnbilled(buf)
	if err == nil {
		s.BillDown(len(payload))
	}
	return source, payload, err
}

// ReceiveUnbilled is Receive for a protocol that may still drop the datagram; it calls
// BillDown once the reply actually went out, so the client pays only for what it got.
func (s *UDPSession) ReceiveUnbilled(buf []byte) (*tuic.Address, []byte, error) {
	return s.session.Receive(buf)
}

func (s *UDPSession) BillDown(bytes int) { s.user.Traffic.BytesDown.Add(int64(bytes)) }

func (s *UDPSession) Close() error {
	err := net.ErrClosed
	s.closing.Do(func() {
		err = s.session.Close()
		s.user.EndUDPRelay()
	})
	return err
}

func validTarget(target *tuic.Address) bool {
	if target == nil || target.Port == 0 {
		return false
	}
	switch target.Type {
	case tuic.AddrTypeIPv4, tuic.AddrTypeIPv6:
		return len(target.IP) > 0
	case tuic.AddrTypeDomain:
		return target.Host != "" && len(target.Host) <= 255
	}
	return false
}

// ServeListener accepts until the listener closes; handle owns each connection.
func (b *Base) ServeListener(listener net.Listener, handle func(net.Conn)) {
	b.running.Store(true)
	b.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil && !b.closed.Load() && outOfDescriptors(err) {
				// The listener is fine; giving it up here would take the inbound offline.
				b.LogLimited(LogWarn, "accept", 30*time.Second, "accept delayed: %v", err)
				select {
				case <-time.After(200 * time.Millisecond):
					continue
				case <-b.ctx.Done():
					return
				}
			}
			if err != nil {
				if !b.closed.Load() {
					b.running.Store(false)
					b.Logf(LogError, "listener stopped accepting connections: %v", err)
					_ = listener.Close()
				}
				return
			}
			untrack := b.Track(conn)
			b.Go(func() {
				defer untrack()
				defer conn.Close()
				handle(conn)
			})
		}
	})
}

// Shutdown closes every tracked connection and waits for handlers; closers stop listeners first.
func (b *Base) Shutdown(closers ...io.Closer) error {
	if b.closed.Swap(true) {
		return nil
	}
	b.running.Store(false)
	b.cancel()
	var first error
	for _, closer := range closers {
		if closer == nil {
			continue
		}
		if err := closer.Close(); err != nil && first == nil && !errors.Is(err, net.ErrClosed) {
			first = err
		}
	}
	b.mu.Lock()
	all := make([]io.Closer, 0, len(b.conns))
	for conn := range b.conns {
		all = append(all, conn)
	}
	for _, conns := range b.userConns {
		for conn := range conns {
			all = append(all, conn)
		}
	}
	b.mu.Unlock()
	for _, conn := range all {
		_ = conn.Close()
	}
	b.wg.Wait()
	return first
}

func outOfDescriptors(err error) bool {
	return errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE)
}

func ParseLogLevel(level string) uint32 {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return LogDebug
	case "warn", "warning":
		return LogWarn
	case "error":
		return LogError
	default:
		return LogInfo
	}
}

func (b *Base) Logf(level uint32, format string, args ...any) {
	if level < b.logLevel.Load() {
		return
	}
	tag := ""
	if value := b.tag.Load(); value != nil && *value != "" {
		tag = fmt.Sprintf(" (%s)", *value)
	}
	message := fmt.Sprintf("%s: inbound %d%s: %s", b.name, b.id, tag, fmt.Sprintf(format, args...))
	switch level {
	case LogDebug:
		logger.Debugf("%s", message)
	case LogInfo:
		logger.Infof("%s", message)
	case LogWarn:
		logger.Warningf("%s", message)
	default:
		logger.Errorf("%s", message)
	}
}

// LogLimited drops repeats of key inside interval so a probe flood cannot fill the log.
func (b *Base) LogLimited(level uint32, key string, interval time.Duration, format string, args ...any) {
	if level < b.logLevel.Load() {
		return
	}
	value, _ := b.logThrottle.LoadOrStore(key, &atomic.Int64{})
	stamp := value.(*atomic.Int64)
	now := time.Now().UnixNano()
	last := stamp.Load()
	if last != 0 && time.Duration(now-last) < interval {
		return
	}
	if stamp.CompareAndSwap(last, now) {
		b.Logf(level, format, args...)
	}
}
