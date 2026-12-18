package anytls

import (
	"net"
	"net/netip"
	"sync"
)

// preauthGate bounds connections still in the TLS/REALITY handshake or the password
// check, overall and per source (an IPv4 address or IPv6 /64); loopback counts only overall.
type preauthGate struct {
	total, perSource int

	mu       sync.Mutex
	open     int
	bySource map[netip.Prefix]int
}

func newPreauthGate(total, perSource int) *preauthGate {
	return &preauthGate{total: total, perSource: perSource, bySource: map[netip.Prefix]int{}}
}

// acquire reports false when addr's slot is not available; the caller then drops the connection.
func (g *preauthGate) acquire(addr net.Addr) (release func(), ok bool) {
	source, counted := preauthSource(addr)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.open >= g.total || (counted && g.bySource[source] >= g.perSource) {
		return nil, false
	}
	g.open++
	if counted {
		g.bySource[source]++
	}
	var once sync.Once
	return func() { once.Do(func() { g.release(source, counted) }) }, true
}

func (g *preauthGate) release(source netip.Prefix, counted bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open--
	if counted {
		if g.bySource[source]--; g.bySource[source] <= 0 {
			delete(g.bySource, source)
		}
	}
}

func preauthSource(addr net.Addr) (netip.Prefix, bool) {
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.Prefix{}, false
	}
	ip := ap.Addr().Unmap()
	if ip.IsLoopback() {
		return netip.Prefix{}, false
	}
	bits := 32
	if ip.Is6() {
		bits = 64
	}
	prefix, err := ip.Prefix(bits)
	return prefix, err == nil
}
