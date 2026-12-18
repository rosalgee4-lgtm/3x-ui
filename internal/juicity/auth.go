package juicity

import (
	"context"
	"crypto/subtle"
	"io"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

func (s *Server) authenticate(conn connection) (*tuic.User, func(), error) {
	deadline := time.Now().Add(s.authTimeout)
	ctx, cancel := context.WithDeadline(conn.Context(), deadline)
	defer cancel()
	stream, err := conn.AcceptUniStream(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer stream.CancelRead(0)
	_ = stream.SetReadDeadline(deadline)
	var frame [2 + 16 + 32]byte
	if _, err := io.ReadFull(stream, frame[:2]); err != nil {
		return nil, nil, err
	}
	if frame[0] != 0 || frame[1] != 0 {
		return nil, nil, tuic.ErrAuthFailed
	}
	if _, err := io.ReadFull(stream, frame[2:]); err != nil {
		return nil, nil, err
	}

	s.usersMu.RLock()
	defer s.usersMu.RUnlock()
	user := s.users[[16]byte(frame[2:18])]
	if user == nil {
		return nil, nil, tuic.ErrAuthFailed
	}
	state := conn.ConnectionState().TLS
	for _, label := range []string{string(user.UUID[:]), user.UUIDStr} {
		token, err := state.ExportKeyingMaterial(label, []byte(user.Password), 32)
		if err == nil && subtle.ConstantTimeCompare(token, frame[18:]) == 1 {
			detach, err := s.Attach(user, conn)
			return user, detach, err
		}
	}
	return nil, nil, tuic.ErrAuthFailed
}
