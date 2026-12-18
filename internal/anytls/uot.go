package anytls

import (
	"encoding/binary"
	"io"
	"net"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// sing-box UDP-over-TCP: AnyTLS carries UDP as a stream to one of these names.
const (
	uotMagicAddress       = "sp.v2.udp-over-tcp.arpa"
	uotLegacyMagicAddress = "sp.udp-over-tcp.arpa"
)

// A UoT stream that carries no datagram either way for this long gives its UDP relay slot back.
var udpIdleTimeout = 5 * time.Minute

// UoT packets number address families from zero, unlike the SOCKS numbering of the request.
const (
	uotIPv4   byte = 0x00
	uotIPv6   byte = 0x01
	uotDomain byte = 0x02
)

// serveUDP acknowledges before reading the v2 request: sing's lazy UoT client sends that with its
// first datagram, and sing-anytls closes a reused session whose stream waits 3s for a SYNACK.
func (s *session) serveUDP(opened *stream, legacy, acknowledge bool) {
	association, err := s.server.DialUDP(s.ctx, s.user)
	if err != nil {
		s.server.LogLimited(relaysrv.LogWarn, "udp-relay", 30*time.Second, "UDP relay failed: %v", err)
		if acknowledge {
			_ = s.writeFrame(cmdSYNACK, opened.id, []byte("upstream dial failed"))
		}
		return
	}
	defer association.Close()
	if acknowledge && s.writeFrame(cmdSYNACK, opened.id, nil) != nil {
		return
	}
	idle := time.AfterFunc(udpIdleTimeout, func() { _ = opened.Close() })
	defer idle.Stop()

	var fixed *tuic.Address
	if !legacy {
		var connected [1]byte
		if _, err := io.ReadFull(opened, connected[:]); err != nil {
			return
		}
		destination, err := relaysrv.ReadSocksAddr(opened)
		if err != nil {
			return
		}
		if connected[0] != 0 {
			fixed = destination
		}
	}

	var downlink sync.WaitGroup
	downlink.Add(1)
	go func() {
		defer downlink.Done()
		defer opened.Close()
		buffer := make([]byte, 65535)
		for {
			source, payload, err := association.Receive(buffer)
			if err != nil {
				return
			}
			packet := make([]byte, 0, len(payload)+24)
			if fixed == nil {
				packet = appendUoTAddr(packet, source)
			}
			packet = binary.BigEndian.AppendUint16(packet, uint16(len(payload)))
			packet = append(packet, payload...)
			if _, err := opened.Write(packet); err != nil {
				return
			}
			idle.Reset(udpIdleTimeout)
		}
	}()

	payload := make([]byte, 65535)
	for {
		target := fixed
		if target == nil {
			if target, err = readUoTAddr(opened); err != nil {
				break
			}
		}
		var size [2]byte
		if _, err := io.ReadFull(opened, size[:]); err != nil {
			break
		}
		datagram := payload[:binary.BigEndian.Uint16(size[:])]
		if _, err := io.ReadFull(opened, datagram); err != nil {
			break
		}
		if err := association.Send(target, datagram); err != nil {
			s.server.LogLimited(relaysrv.LogDebug, "udp-send", 30*time.Second, "UDP datagram dropped: %v", err)
		}
		idle.Reset(udpIdleTimeout)
	}
	_ = association.Close()
	downlink.Wait()
}

func readUoTAddr(reader io.Reader) (*tuic.Address, error) {
	var family [1]byte
	if _, err := io.ReadFull(reader, family[:]); err != nil {
		return nil, err
	}
	var host string
	switch family[0] {
	case uotIPv4:
		var ip [4]byte
		if _, err := io.ReadFull(reader, ip[:]); err != nil {
			return nil, err
		}
		host = net.IP(ip[:]).String()
	case uotIPv6:
		var ip [16]byte
		if _, err := io.ReadFull(reader, ip[:]); err != nil {
			return nil, err
		}
		host = net.IP(ip[:]).String()
	case uotDomain:
		var size [1]byte
		if _, err := io.ReadFull(reader, size[:]); err != nil {
			return nil, err
		}
		name := make([]byte, size[0])
		if _, err := io.ReadFull(reader, name); err != nil {
			return nil, err
		}
		host = string(name)
	default:
		return nil, tuic.ErrInvalidAddr
	}
	var port [2]byte
	if _, err := io.ReadFull(reader, port[:]); err != nil {
		return nil, err
	}
	return relaysrv.HostAddress(host, binary.BigEndian.Uint16(port[:])), nil
}

func appendUoTAddr(dst []byte, addr *tuic.Address) []byte {
	switch addr.Type {
	case tuic.AddrTypeIPv4:
		dst = append(dst, uotIPv4)
		dst = append(dst, addr.IP.To4()...)
	case tuic.AddrTypeIPv6:
		dst = append(dst, uotIPv6)
		dst = append(dst, addr.IP.To16()...)
	default:
		dst = append(dst, uotDomain, byte(len(addr.Host)))
		dst = append(dst, addr.Host...)
	}
	return binary.BigEndian.AppendUint16(dst, addr.Port)
}
