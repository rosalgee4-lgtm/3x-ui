package juicity

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/apernet/quic-go"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

func (s *Server) serveStream(ctx context.Context, stream *quic.Stream, user *tuic.User) {
	_ = stream.SetReadDeadline(time.Now().Add(headerTimeout))
	network, target, err := readHeader(stream)
	if err == nil {
		switch network {
		case networkTCP:
			_ = stream.SetReadDeadline(time.Time{})
			client := &tcpStream{Stream: stream, active: func() { s.MarkActive(user.Email) }}
			err = s.RelayTCP(ctx, user, target, client)
		case networkUDP:
			err = s.relayUDP(ctx, stream, user)
		}
	}
	if err != nil {
		stream.CancelRead(1)
		stream.CancelWrite(1)
		s.LogLimited(relaysrv.LogDebug, "stream", 30*time.Second, "stream rejected: %v", err)
	}
}

type tcpStream struct {
	*quic.Stream
	active func()
	finish sync.Once
}

func (c *tcpStream) Read(buf []byte) (int, error) {
	n, err := c.Stream.Read(buf)
	if n > 0 {
		c.active()
	}
	return n, err
}

func (c *tcpStream) Write(buf []byte) (int, error) {
	n, err := c.Stream.Write(buf)
	if n > 0 {
		c.active()
	}
	return n, err
}

// The pipe calls Close before CloseWrite on error and after it on success.
// CancelWrite after a FIN would discard data still awaiting acknowledgement.
func (c *tcpStream) CloseWrite() error {
	var err error
	c.finish.Do(func() { err = c.Stream.Close() })
	return err
}

func (c *tcpStream) Close() error {
	c.finish.Do(func() { c.CancelWrite(1) })
	c.CancelRead(0)
	return nil
}

func (s *Server) relayUDP(ctx context.Context, stream *quic.Stream, user *tuic.User) error {
	// Bound incomplete first packets before allocating their buffers. Release this
	// reservation before DialUDP acquires its own for the lifetime of the relay.
	if !user.BeginUDPRelay() {
		return relaysrv.ErrUDPRelayLimit
	}
	target, payload, err := readDatagram(stream, nil)
	// Subsequent packets are validated by Send. Avoid opening a relay for port zero.
	for err == nil && target.Port == 0 {
		target, payload, err = readDatagram(stream, payload)
	}
	user.EndUDPRelay()
	if err != nil {
		return err
	}
	association, err := s.DialUDP(ctx, user)
	if err != nil {
		return err
	}

	// The association is stable across destinations. Keep domains intact for Xray's DNS and routing.
	replyCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer stream.CancelRead(0)
		s.udpReplies(replyCtx, stream, association, user)
	}()
	for {
		if err := association.Send(target, payload); err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				break
			}
			s.LogLimited(relaysrv.LogDebug, "udp-send", 30*time.Second, "UDP datagram dropped: %v", err)
		} else {
			_ = stream.SetReadDeadline(time.Now().Add(s.udpIdle))
		}
		target, payload, err = readDatagram(stream, payload)
		if err != nil {
			break
		}
	}
	cancel()
	_ = association.Close()
	stream.CancelRead(0)
	_ = stream.SetWriteDeadline(time.Now())
	<-done
	_ = stream.Close()
	return nil
}

func (s *Server) udpReplies(ctx context.Context, stream *quic.Stream, association *relaysrv.UDPSession, user *tuic.User) {
	buf := make([]byte, 65535)
	sources := make(replySources)
	var packet []byte
	for {
		source, payload, err := association.ReceiveUnbilled(buf)
		if err != nil {
			return
		}
		// Xray may restore the original domain. The reference client would resolve it locally
		// before consuming the packet, losing framing if its DNS lookup failed.
		if source.Type == tuic.AddrTypeDomain {
			ip := sources.resolve(ctx, source.Host)
			if !ip.IsValid() {
				continue
			}
			source = relaysrv.HostAddress(ip.String(), source.Port)
		}
		packet = appendDatagram(packet[:0], source, payload)
		if _, err := stream.Write(packet); err != nil {
			return
		}
		association.BillDown(len(payload))
		s.MarkActive(user.Email)
		_ = stream.SetReadDeadline(time.Now().Add(s.udpIdle))
	}
}

type replySource struct {
	ip      netip.Addr
	retryAt time.Time
}

type replySources map[string]replySource

func (sources replySources) resolve(ctx context.Context, host string) netip.Addr {
	entry, cached := sources[host]
	if cached && (entry.ip.IsValid() || time.Now().Before(entry.retryAt)) {
		return entry.ip
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err == nil && len(ips) > 0 && !ips[0].Unmap().IsUnspecified() {
		entry.ip = ips[0].Unmap()
	} else {
		entry.retryAt = time.Now().Add(5 * time.Second)
	}
	if !cached && len(sources) >= 256 {
		for old := range sources {
			delete(sources, old)
			break
		}
	}
	sources[host] = entry
	return entry.ip
}
