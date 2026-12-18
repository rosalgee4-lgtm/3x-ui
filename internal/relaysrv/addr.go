package relaysrv

import (
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// SOCKS5 address types, shared by AnyTLS, Snell's UDP frames and UDP-over-TCP.
const (
	socksIPv4   byte = 0x01
	socksDomain byte = 0x03
	socksIPv6   byte = 0x04
)

// ReadSocksAddr decodes ATYP + address + port as RFC 1928 section 5 lays them out.
func ReadSocksAddr(r io.Reader) (*tuic.Address, error) {
	var kind [1]byte
	if _, err := io.ReadFull(r, kind[:]); err != nil {
		return nil, err
	}
	return readSocksAddrBody(r, kind[0])
}

func readSocksAddrBody(r io.Reader, kind byte) (*tuic.Address, error) {
	addr := &tuic.Address{}
	switch kind {
	case socksIPv4:
		var ip [4]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return nil, err
		}
		addr.Type, addr.IP = tuic.AddrTypeIPv4, net.IP(ip[:])
		addr.Host = addr.IP.String()
	case socksIPv6:
		var ip [16]byte
		if _, err := io.ReadFull(r, ip[:]); err != nil {
			return nil, err
		}
		addr.Type, addr.IP = tuic.AddrTypeIPv6, net.IP(ip[:])
		addr.Host = addr.IP.String()
	case socksDomain:
		var size [1]byte
		if _, err := io.ReadFull(r, size[:]); err != nil {
			return nil, err
		}
		if size[0] == 0 {
			return nil, tuic.ErrInvalidAddr
		}
		host := make([]byte, size[0])
		if _, err := io.ReadFull(r, host); err != nil {
			return nil, err
		}
		return readPort(r, HostAddress(string(host), 0))
	default:
		return nil, tuic.ErrInvalidAddr
	}
	return readPort(r, addr)
}

func readPort(r io.Reader, addr *tuic.Address) (*tuic.Address, error) {
	var port [2]byte
	if _, err := io.ReadFull(r, port[:]); err != nil {
		return nil, err
	}
	addr.Port = binary.BigEndian.Uint16(port[:])
	return addr, nil
}

// AppendSocksAddr encodes addr in the same layout ReadSocksAddr decodes.
func AppendSocksAddr(dst []byte, addr *tuic.Address) []byte {
	switch addr.Type {
	case tuic.AddrTypeIPv4:
		dst = append(dst, socksIPv4)
		dst = append(dst, addr.IP.To4()...)
	case tuic.AddrTypeIPv6:
		dst = append(dst, socksIPv6)
		dst = append(dst, addr.IP.To16()...)
	default:
		dst = append(dst, socksDomain, byte(len(addr.Host)))
		dst = append(dst, addr.Host...)
	}
	return binary.BigEndian.AppendUint16(dst, addr.Port)
}

// HostAddress builds an Address from a host that may be an IP literal or a domain.
func HostAddress(host string, port uint16) *tuic.Address {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Is4() {
			raw := ip.As4()
			return &tuic.Address{Type: tuic.AddrTypeIPv4, IP: net.IP(raw[:]), Host: ip.String(), Port: port}
		}
		raw := ip.As16()
		return &tuic.Address{Type: tuic.AddrTypeIPv6, IP: net.IP(raw[:]), Host: ip.String(), Port: port}
	}
	return &tuic.Address{Type: tuic.AddrTypeDomain, Host: host, Port: port}
}

// ParseHostPort splits "host:port" as HTTP CONNECT and Snell carry it.
func ParseHostPort(hostport string) (*tuic.Address, error) {
	host, portText, err := net.SplitHostPort(hostport)
	if err != nil {
		return nil, tuic.ErrInvalidAddr
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 || host == "" || len(host) > 255 {
		return nil, tuic.ErrInvalidAddr
	}
	return HostAddress(host, uint16(port)), nil
}
