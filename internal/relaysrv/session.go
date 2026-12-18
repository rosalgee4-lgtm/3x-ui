package relaysrv

import (
	"context"
	"io"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// Session is one authenticated connection: revoking its client cancels its context
// and closes its transport, which a bare Attach of the socket cannot do for work in flight.
type Session struct {
	ctx     context.Context
	cancel  context.CancelFunc
	conn    io.Closer
	detach  func()
	work    sync.WaitGroup
	closing sync.Once
	ending  sync.Once
}

// OpenSession attaches conn to user; dial and pipe with Context so revocation reaches them.
func (b *Base) OpenSession(user *tuic.User, conn io.Closer) (*Session, error) {
	ctx, cancel := context.WithCancel(b.ctx)
	session := &Session{ctx: ctx, cancel: cancel, conn: conn}
	detach, err := b.Attach(user, session)
	if err != nil {
		cancel()
		return nil, err
	}
	session.detach = detach
	return session, nil
}

func (s *Session) Context() context.Context { return s.ctx }

// Close is what revocation and shutdown call, so it never waits for handlers.
func (s *Session) Close() error {
	var err error
	s.closing.Do(func() {
		s.cancel()
		err = s.conn.Close()
	})
	return err
}

// Hold keeps the client's registration alive until release, for work that still bills it.
func (s *Session) Hold() (release func()) {
	s.work.Add(1)
	var once sync.Once
	return func() { once.Do(s.work.Done) }
}

// End closes the session and releases the client only after held work billed its last bytes.
func (s *Session) End() {
	s.ending.Do(func() {
		_ = s.Close()
		s.work.Wait()
		s.detach()
	})
}
