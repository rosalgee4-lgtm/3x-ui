package anytls

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	cmdWaste byte = iota
	cmdSYN
	cmdPSH
	cmdFIN
	cmdSettings
	cmdAlert
	cmdUpdatePaddingScheme
	cmdSYNACK
	cmdHeartRequest
	cmdHeartResponse
	cmdServerSettings
)

const (
	frameHeaderSize = 7
	maxFrameData    = 0xffff
	protocolVersion = 2
	// Bounds what a client that opens streams without closing them can pin on one connection.
	maxStreamsPerSession = 256
	// What a stream buffers ahead of its reader, so a dial in progress leaves the session free.
	streamBuffer = maxFrameData
)

// AnyTLS has no flow control: a peer or stream upstream that takes no bytes for this long is
// given up on, so it cannot hold the session's read loop or writes for good.
var stallTimeout = time.Minute

type session struct {
	server *Server
	user   *tuic.User
	conn   net.Conn

	ctx    context.Context
	cancel context.CancelFunc

	writeMu sync.Mutex
	closing sync.Once
	// run waits for these so the client's last bytes are billed before its session is released.
	handlers sync.WaitGroup

	mu          sync.Mutex
	streams     map[uint32]*stream
	closed      bool
	settled     bool
	peerVersion int
}

func newSession(server *Server, user *tuic.User, conn net.Conn) *session {
	ctx, cancel := context.WithCancel(server.Context())
	return &session{server: server, user: user, conn: conn, ctx: ctx, cancel: cancel, streams: make(map[uint32]*stream)}
}

func (s *session) run() {
	defer s.handlers.Wait()
	defer s.Close()
	var header [frameHeaderSize]byte
	payload := make([]byte, maxFrameData)
	for {
		if _, err := io.ReadFull(s.conn, header[:]); err != nil {
			return
		}
		command := header[0]
		streamID := binary.BigEndian.Uint32(header[1:5])
		data := payload[:binary.BigEndian.Uint16(header[5:7])]
		if _, err := io.ReadFull(s.conn, data); err != nil {
			return
		}
		if !s.dispatch(command, streamID, data) {
			return
		}
	}
}

// dispatch reports false when the session must end.
func (s *session) dispatch(command byte, streamID uint32, data []byte) bool {
	switch command {
	case cmdPSH:
		if target := s.lookup(streamID); target != nil {
			target.deliver(data)
		}
	case cmdSYN:
		return s.open(streamID)
	case cmdFIN:
		if target := s.remove(streamID); target != nil {
			target.peerClosed()
		}
	case cmdSettings:
		return s.negotiate(string(data))
	case cmdHeartRequest:
		return s.writeFrame(cmdHeartResponse, streamID, nil) == nil
	}
	return true
}

func (s *session) negotiate(settings string) bool {
	version, paddingMD5 := 1, ""
	for _, line := range strings.Split(settings, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "v":
			if parsed, err := strconv.Atoi(value); err == nil {
				version = parsed
			}
		case "padding-md5":
			paddingMD5 = value
		}
	}
	s.mu.Lock()
	s.settled, s.peerVersion = true, version
	s.mu.Unlock()
	if paddingMD5 != s.server.scheme.md5 {
		if s.writeFrame(cmdUpdatePaddingScheme, 0, s.server.scheme.raw) != nil {
			return false
		}
	}
	if version >= protocolVersion {
		return s.writeFrame(cmdServerSettings, 0, []byte("v="+strconv.Itoa(protocolVersion))) == nil
	}
	return true
}

func (s *session) open(streamID uint32) bool {
	s.mu.Lock()
	if !s.settled {
		s.mu.Unlock()
		_ = s.writeFrame(cmdAlert, 0, []byte("client did not send its settings"))
		return false
	}
	if _, duplicate := s.streams[streamID]; duplicate || s.closed {
		s.mu.Unlock()
		return true
	}
	if len(s.streams) >= maxStreamsPerSession {
		s.mu.Unlock()
		_ = s.writeFrame(cmdAlert, 0, []byte("too many open streams"))
		return false
	}
	opened := newStream(s, streamID)
	s.streams[streamID] = opened
	acknowledge := s.peerVersion >= protocolVersion
	s.mu.Unlock()
	s.handlers.Add(1)
	s.server.Go(func() {
		defer s.handlers.Done()
		s.serve(opened, acknowledge)
	})
	return true
}

func (s *session) serve(opened *stream, acknowledge bool) {
	defer opened.Close()
	target, err := relaysrv.ReadSocksAddr(opened)
	if err != nil {
		return
	}
	if target.Type == tuic.AddrTypeDomain && (target.Host == uotMagicAddress || target.Host == uotLegacyMagicAddress) {
		s.serveUDP(opened, target.Host == uotLegacyMagicAddress, acknowledge)
		return
	}
	upstream, err := s.server.DialTCP(s.ctx, s.user, target)
	if err != nil {
		s.server.LogLimited(relaysrv.LogWarn, "tcp-relay", 30*time.Second, "TCP relay failed: %v", err)
		if acknowledge {
			_ = s.writeFrame(cmdSYNACK, opened.id, []byte("upstream dial failed"))
		}
		return
	}
	if acknowledge && s.writeFrame(cmdSYNACK, opened.id, nil) != nil {
		_ = upstream.Close()
		return
	}
	s.server.Pipe(s.ctx, s.user, opened, upstream)
}

func (s *session) lookup(streamID uint32) *stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams[streamID]
}

func (s *session) remove(streamID uint32) *stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := s.streams[streamID]
	delete(s.streams, streamID)
	return removed
}

func (s *session) writeFrame(command byte, streamID uint32, data []byte) error {
	frame := make([]byte, frameHeaderSize, frameHeaderSize+len(data))
	frame[0] = command
	binary.BigEndian.PutUint32(frame[1:5], streamID)
	binary.BigEndian.PutUint16(frame[5:7], uint16(len(data)))
	frame = append(frame, data...)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(stallTimeout))
	if _, err := s.conn.Write(frame); err != nil {
		// A failed TLS write leaves the connection unusable, and a peer that stopped reading
		// would otherwise keep every writer of this session parked on writeMu.
		_ = s.Close()
		return err
	}
	return nil
}

// Close is what revocation calls: it must also free a read loop parked on a stalled stream.
func (s *session) Close() error {
	s.closing.Do(func() {
		s.mu.Lock()
		s.closed = true
		streams := s.streams
		s.streams = map[uint32]*stream{}
		s.mu.Unlock()
		s.cancel()
		_ = s.conn.Close()
		for _, open := range streams {
			open.peerFIN.Store(true)
			open.closeRead(true)
		}
	})
	return nil
}

// stream is one proxied connection. AnyTLS has no half close: FIN ends both directions.
type stream struct {
	session *session
	id      uint32

	mu       sync.Mutex
	inbox    [][]byte
	buffered int
	readDone bool
	arrived  chan struct{} // the inbox grew or reading ended
	consumed chan struct{} // the reader took bytes or reading ended

	peerFIN atomic.Bool
	closing sync.Once
}

func newStream(owner *session, id uint32) *stream {
	return &stream{session: owner, id: id, arrived: make(chan struct{}, 1), consumed: make(chan struct{}, 1)}
}

func notify(signal chan struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

// deliver queues data for the reader. Past streamBuffer it waits while the reader makes
// progress and resets the stream once it makes none for stallTimeout.
func (st *stream) deliver(data []byte) {
	var stall *time.Timer
	for {
		st.mu.Lock()
		if st.readDone {
			st.mu.Unlock()
			return
		}
		if st.buffered == 0 || st.buffered+len(data) <= streamBuffer {
			st.inbox = append(st.inbox, bytes.Clone(data))
			st.buffered += len(data)
			st.mu.Unlock()
			notify(st.arrived)
			return
		}
		st.mu.Unlock()
		if stall == nil {
			stall = time.NewTimer(stallTimeout)
			defer stall.Stop()
		} else {
			stall.Reset(stallTimeout)
		}
		select {
		case <-st.consumed:
		case <-st.session.ctx.Done():
			return
		case <-stall.C:
			st.session.server.LogLimited(relaysrv.LogDebug, "stream-stall", 30*time.Second, "stream reset: its upstream stopped taking data")
			_ = st.Close()
			return
		}
	}
}

// peerClosed still hands the reader what arrived before the client's FIN.
func (st *stream) peerClosed() {
	st.peerFIN.Store(true)
	st.closeRead(false)
}

func (st *stream) closeRead(discard bool) {
	st.mu.Lock()
	st.readDone = true
	if discard {
		st.inbox, st.buffered = nil, 0
	}
	st.mu.Unlock()
	notify(st.arrived)
	notify(st.consumed)
}

func (st *stream) Read(p []byte) (int, error) {
	for {
		st.mu.Lock()
		if len(st.inbox) > 0 {
			n := copy(p, st.inbox[0])
			if st.inbox[0] = st.inbox[0][n:]; len(st.inbox[0]) == 0 {
				st.inbox = st.inbox[1:]
			}
			st.buffered -= n
			st.mu.Unlock()
			notify(st.consumed)
			return n, nil
		}
		done := st.readDone
		st.mu.Unlock()
		if done {
			return 0, io.ErrClosedPipe
		}
		<-st.arrived
	}
}

func (st *stream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		if st.peerFIN.Load() {
			return written, io.ErrClosedPipe
		}
		chunk := p
		if len(chunk) > maxFrameData {
			chunk = chunk[:maxFrameData]
		}
		if err := st.session.writeFrame(cmdPSH, st.id, chunk); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

// Close tells the client only when it has not already closed the stream itself.
func (st *stream) Close() error {
	st.closing.Do(func() {
		if st.session.remove(st.id) != nil && !st.peerFIN.Load() {
			_ = st.session.writeFrame(cmdFIN, st.id, nil)
		}
		st.closeRead(true)
	})
	return nil
}
