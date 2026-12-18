// Ported from mihomo (GPL-3.0) transport/snell/snell.go and listener/snell/server.go, commit 52edebd.
package snell

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"

	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	requestVersion byte = 1

	commandPing      byte = 0
	commandConnect   byte = 1
	commandConnectV2 byte = 5
	commandUDP       byte = 6

	replyTunnel byte = 0
	replyPong   byte = 1
	replyError  byte = 2

	// The code mihomo's server reports; clients only show it next to the message.
	errorCodeUnreachable byte = 0x65

	udpForward byte = 1
	udpIPv4    byte = 4
	udpIPv6    byte = 6
)

var (
	errRequestVersion = errors.New("snell: unsupported request version")
	errEmptyHost      = errors.New("snell: connect host is empty")
	errUDPRequest     = errors.New("snell: malformed UDP request")
)

type request struct {
	command byte
	// target is set for the two connect commands only.
	target *tuic.Address
}

func readRequest(r io.Reader) (request, error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return request{}, err
	}
	if head[0] != requestVersion {
		return request{}, errRequestVersion
	}
	req := request{command: head[1]}
	if req.command == commandPing {
		return req, nil
	}
	if _, err := readSized(r); err != nil {
		return request{}, fmt.Errorf("snell: client id: %w", err)
	}
	if req.command != commandConnect && req.command != commandConnectV2 {
		return req, nil
	}
	host, err := readSized(r)
	if err != nil {
		return request{}, fmt.Errorf("snell: connect host: %w", err)
	}
	if len(host) == 0 {
		return request{}, errEmptyHost
	}
	var port [2]byte
	if _, err := io.ReadFull(r, port[:]); err != nil {
		return request{}, fmt.Errorf("snell: connect port: %w", err)
	}
	req.target = relaysrv.HostAddress(string(host), binary.BigEndian.Uint16(port[:]))
	return req, nil
}

func readSized(r io.Reader) ([]byte, error) {
	var size [1]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	value := make([]byte, size[0])
	if _, err := io.ReadFull(r, value); err != nil {
		return nil, err
	}
	return value, nil
}

func errorReply(message string) []byte {
	message = message[:min(len(message), 255)]
	return append([]byte{replyError, errorCodeUnreachable, byte(len(message))}, message...)
}

// parseUDPRequest splits one uplink frame; the payload aliases packet.
func parseUDPRequest(packet []byte) (*tuic.Address, []byte, error) {
	if len(packet) < 2 || packet[0] != udpForward {
		return nil, nil, errUDPRequest
	}
	if hostSize := int(packet[1]); hostSize != 0 {
		rest := packet[2:]
		if len(rest) < hostSize+2 {
			return nil, nil, errUDPRequest
		}
		port := binary.BigEndian.Uint16(rest[hostSize:])
		return relaysrv.HostAddress(string(rest[:hostSize]), port), rest[hostSize+2:], nil
	}
	if len(packet) < 3 {
		return nil, nil, errUDPRequest
	}
	ipSize := 0
	switch packet[2] {
	case udpIPv4:
		ipSize = 4
	case udpIPv6:
		ipSize = 16
	default:
		return nil, nil, errUDPRequest
	}
	rest := packet[3:]
	if len(rest) < ipSize+2 {
		return nil, nil, errUDPRequest
	}
	ip, _ := netip.AddrFromSlice(rest[:ipSize])
	port := binary.BigEndian.Uint16(rest[ipSize:])
	return relaysrv.HostAddress(ip.String(), port), rest[ipSize+2:], nil
}

// appendUDPResponse frames one downlink datagram; it does not fit when it exceeds one frame.
func appendUDPResponse(dst []byte, source netip.AddrPort, payload []byte) (packet []byte, fits bool) {
	version := udpIPv6
	if source.Addr().Is4() {
		version = udpIPv4
	}
	dst = append(dst, version)
	dst = append(dst, source.Addr().AsSlice()...)
	dst = binary.BigEndian.AppendUint16(dst, source.Port())
	dst = append(dst, payload...)
	return dst, len(dst) <= maxPayload
}
