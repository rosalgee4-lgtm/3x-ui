package naive

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

var (
	errClientChanged = errors.New("connection already carries another client")
	errClientRevoked = errors.New("client was revoked while it authenticated")
)

type sessionContextKey struct{}

// connSession is the TCP connection under TLS; it remembers which client the connection
// authenticated as, so revoking that client ends every tunnel multiplexed on it.
type connSession struct {
	net.Conn
	server  *Server
	untrack func()
	ended   chan struct{}
	closing sync.Once
	// leftPending runs once the connection authenticated or closed, whichever comes first.
	leftPending sync.Once

	mu    sync.Mutex
	user  *tuic.User
	relay *relaysrv.Session
	// finishing refuses new tunnels once the relay session started waiting for the held ones.
	finishing bool
}

// newConnSession admits conn as pending authentication, unless too many already are.
func newConnSession(server *Server, conn net.Conn) (*connSession, bool) {
	if server.pending.Add(1) > server.pendingLimit {
		server.pending.Add(-1)
		return nil, false
	}
	return &connSession{Conn: conn, server: server, untrack: server.Track(conn), ended: make(chan struct{})}, true
}

func (c *connSession) leavePending() {
	c.leftPending.Do(func() { c.server.pending.Add(-1) })
}

// join binds the connection to its first authenticated client and refuses any other. The
// client stays registered until release, so the tunnel's last bytes are still billed.
func (c *connSession) join(user *tuic.User) (session *relaysrv.Session, release func(), err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.finishing:
		return nil, nil, net.ErrClosed
	case c.user != nil && c.user != user:
		return nil, nil, errClientChanged
	case c.relay == nil:
		opened, err := c.server.OpenSession(user, c.Conn)
		if err != nil {
			return nil, nil, err
		}
		c.user, c.relay = user, opened
		c.leavePending()
		// Only request handlers join, and Close cannot be past its wait while one runs.
		c.server.handlers.Add(1)
		go c.endSession(opened)
		// A revocation that ran between authentication and OpenSession did not see this session.
		if !c.server.isRegistered(user) {
			_ = opened.Close()
			return nil, nil, errClientRevoked
		}
	}
	return c.relay, c.relay.Hold(), nil
}

// endSession runs apart from Close: ending waits for the held tunnels, and Close must not.
func (c *connSession) endSession(session *relaysrv.Session) {
	defer c.server.handlers.Done()
	select {
	case <-c.ended:
	case <-session.Context().Done():
	}
	c.mu.Lock()
	c.finishing = true
	c.mu.Unlock()
	session.End()
}

func (c *connSession) Close() error {
	c.closing.Do(func() {
		close(c.ended)
		c.untrack()
		c.leavePending()
	})
	return c.Conn.Close()
}

// sessionListener hands net/http TLS connections whose transport is a tracked connSession.
type sessionListener struct {
	net.Listener
	server *Server
}

func (l sessionListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		session, admitted := newConnSession(l.server, conn)
		if !admitted {
			_ = conn.Close()
			l.server.LogLimited(relaysrv.LogWarn, "pending-full", logInterval, "connection from %s dropped: %d already await authentication", conn.RemoteAddr(), l.server.pendingLimit)
			continue
		}
		return tls.Server(session, l.server.tlsConfig), nil
	}
}

// withSession relies on sessionListener being the only source of connections.
func withSession(ctx context.Context, conn net.Conn) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, conn.(*tls.Conn).NetConn().(*connSession))
}

func sessionOf(request *http.Request) *connSession {
	return request.Context().Value(sessionContextKey{}).(*connSession)
}

// tunnelContext ends with the client's session or with the request, whichever comes first.
// A hijacked request's own context outlives its connection, so it alone would miss revocation.
func tunnelContext(session *relaysrv.Session, request *http.Request) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(session.Context())
	stop := context.AfterFunc(request.Context(), cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
