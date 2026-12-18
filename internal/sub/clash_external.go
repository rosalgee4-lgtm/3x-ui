package sub

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// clashProxyFromExternal converts a pasted share link into a mihomo/Clash proxy
// entry, or nil when Clash can't represent it — the same gate getProxies runs.
func (s *SubClashService) clashProxyFromExternal(rawLink, name string) map[string]any {
	if scheme, _, _ := strings.Cut(strings.TrimSpace(rawLink), "://"); strings.EqualFold(scheme, "anytls") {
		return clashAnyTLSFromExternal(rawLink, name)
	} else if strings.EqualFold(scheme, "snell") {
		return clashSnellFromExternal(rawLink, name)
	}
	ob := parseExternalLink(rawLink)
	if ob == nil {
		return nil
	}
	protocol, _ := ob["protocol"].(string)
	settings, _ := ob["settings"].(map[string]any)
	stream, _ := ob["streamSettings"].(map[string]any)
	if stream == nil {
		stream = map[string]any{}
	}
	if settings == nil {
		return nil
	}

	proxy := map[string]any{"name": name, "udp": true}

	switch protocol {
	case "vmess":
		vnext, _ := settings["vnext"].([]any)
		if len(vnext) == 0 {
			return nil
		}
		vn, _ := vnext[0].(map[string]any)
		users, _ := vn["users"].([]any)
		if vn == nil || len(users) == 0 {
			return nil
		}
		user, _ := users[0].(map[string]any)
		proxy["type"] = "vmess"
		proxy["server"] = fmt.Sprint(vn["address"])
		proxy["port"] = clashInt(vn["port"])
		proxy["uuid"] = fmt.Sprint(user["id"])
		proxy["alterId"] = 0
		cipher, _ := user["security"].(string)
		if cipher == "" {
			cipher = "auto"
		}
		proxy["cipher"] = cipher
	case "vless":
		proxy["type"] = "vless"
		proxy["server"] = fmt.Sprint(settings["address"])
		proxy["port"] = clashInt(settings["port"])
		proxy["uuid"] = fmt.Sprint(settings["id"])
		if flow, _ := settings["flow"].(string); flow != "" {
			proxy["flow"] = flow
		}
		if encryption, ok := settings["encryption"].(string); ok {
			encryption = strings.TrimSpace(encryption)
			if encryption != "" && encryption != "none" {
				proxy["encryption"] = encryption
			}
		}
	case "trojan":
		server := firstServer(settings)
		if server == nil {
			return nil
		}
		proxy["type"] = "trojan"
		proxy["server"] = fmt.Sprint(server["address"])
		proxy["port"] = clashInt(server["port"])
		proxy["password"] = fmt.Sprint(server["password"])
	case "shadowsocks":
		server := firstServer(settings)
		if server == nil {
			server = settings
		}
		method, _ := server["method"].(string)
		if method == "" {
			return nil
		}
		proxy["type"] = "ss"
		proxy["server"] = fmt.Sprint(server["address"])
		proxy["port"] = clashInt(server["port"])
		proxy["cipher"] = method
		proxy["password"] = fmt.Sprint(server["password"])
		// No early return: the shared transport/security tail is what drops an
		// obfs node Clash cannot express, exactly as buildProxy does for inbounds.
	case "hysteria":
		return clashHysteriaFromExternal(settings, stream, name)
	case "wireguard":
		return clashWireguardFromExternal(settings, name)
	default:
		return nil
	}

	network, _ := stream["network"].(string)
	if !s.applyTransport(proxy, network, stream) {
		return nil
	}
	security, _ := stream["security"].(string)
	if !s.applySecurity(proxy, security, stream) {
		return nil
	}
	return proxy
}

func firstServer(settings map[string]any) map[string]any {
	servers, _ := settings["servers"].([]any)
	if len(servers) == 0 {
		return nil
	}
	server, _ := servers[0].(map[string]any)
	return server
}

func clashHysteriaFromExternal(settings, stream map[string]any, name string) map[string]any {
	hy, _ := stream["hysteriaSettings"].(map[string]any)
	auth := ""
	if hy != nil {
		auth, _ = hy["auth"].(string)
	}
	if auth == "" {
		return nil
	}
	proxy := map[string]any{
		"name":     name,
		"type":     "hysteria2",
		"server":   fmt.Sprint(settings["address"]),
		"port":     clashInt(settings["port"]),
		"password": auth,
		"udp":      true,
	}
	tls, _ := stream["tlsSettings"].(map[string]any)
	applyHysteriaTLS(proxy, tls, tls)
	applyHysteriaFinalMask(proxy, stream)
	return proxy
}

// relayLinkServer splits a native relay link into its URL and dialable server, or nil.
func relayLinkServer(rawLink string) (*url.URL, string, int) {
	link, err := url.Parse(strings.TrimSpace(rawLink))
	if err != nil || link.User == nil || link.Hostname() == "" {
		return nil, "", 0
	}
	port, err := strconv.Atoi(link.Port())
	if err != nil || port <= 0 || port > 65535 {
		return nil, "", 0
	}
	return link, link.Hostname(), port
}

// clashAnyTLSFromExternal reads an anytls:// link the way mihomo's own converter does,
// plus the alpn/fp keys the panel writes; mihomo has no AnyTLS REALITY, so those drop.
func clashAnyTLSFromExternal(rawLink, name string) map[string]any {
	link, server, port := relayLinkServer(rawLink)
	if link == nil {
		return nil
	}
	query := link.Query()
	if security := query.Get("security"); security != "" && !strings.EqualFold(security, "tls") {
		return nil
	}
	password, ok := link.User.Password()
	if !ok {
		password = link.User.Username()
	}
	if password == "" {
		return nil
	}
	proxy := map[string]any{"name": name, "type": "anytls", "server": server, "port": port, "password": password, "udp": true}
	if sni := query.Get("sni"); sni != "" {
		proxy["sni"] = sni
	}
	if alpn := clashStringList(query.Get("alpn")); len(alpn) > 0 {
		proxy["alpn"] = alpn
	}
	if fp := query.Get("fp"); fp != "" {
		proxy["client-fingerprint"] = fp
	}
	if query.Get("insecure") == "1" {
		proxy["skip-cert-verify"] = true
	}
	if fingerprint := mihomoCertFingerprint(query.Get("hpkp")); fingerprint != "" {
		proxy["fingerprint"] = fingerprint
	}
	return proxy
}

// clashSnellFromExternal reads the snell:// form genRelayLink writes: psk userinfo, version,
// obfs, obfs-host and udp.
func clashSnellFromExternal(rawLink, name string) map[string]any {
	link, server, port := relayLinkServer(rawLink)
	if link == nil || link.User.Username() == "" {
		return nil
	}
	query := link.Query()
	version, err := strconv.Atoi(query.Get("version"))
	if err != nil || version < 1 || version > 5 {
		return nil
	}
	// mihomo refuses the whole proxy when UDP is asked of Snell v1/v2.
	udp, _ := strconv.ParseBool(query.Get("udp"))
	udp = udp && version >= 3
	proxy := map[string]any{
		"name": name, "type": "snell", "server": server, "port": port,
		"psk": link.User.Username(), "version": version, "udp": udp,
	}
	if obfs := query.Get("obfs"); obfs != "" {
		options := map[string]any{"mode": obfs}
		if host := query.Get("obfs-host"); host != "" {
			options["host"] = host
		}
		proxy["obfs-opts"] = options
	}
	return proxy
}

func clashWireguardFromExternal(settings map[string]any, name string) map[string]any {
	peers, _ := settings["peers"].([]any)
	if len(peers) == 0 {
		return nil
	}
	peer, _ := peers[0].(map[string]any)
	if peer == nil {
		return nil
	}
	host, port := splitClashHostPort(fmt.Sprint(peer["endpoint"]))
	if host == "" || port == 0 {
		return nil
	}
	proxy := map[string]any{
		"name":   name,
		"type":   "wireguard",
		"server": host,
		"port":   port,
		"udp":    true,
	}
	if sk, _ := settings["secretKey"].(string); sk != "" {
		proxy["private-key"] = sk
	}
	if pk, _ := peer["publicKey"].(string); pk != "" {
		proxy["public-key"] = pk
	}
	if psk, _ := peer["preSharedKey"].(string); psk != "" {
		proxy["pre-shared-key"] = psk
	}
	for _, addr := range clashStringList(settings["address"]) {
		ip := stripCIDR(addr)
		if strings.Contains(ip, ":") {
			proxy["ipv6"] = ip
		} else {
			proxy["ip"] = ip
		}
	}
	return proxy
}

func clashInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	default:
		return 0
	}
}

func clashStringList(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return x
	case string:
		if x == "" {
			return nil
		}
		return strings.Split(x, ",")
	default:
		return nil
	}
}

func stripCIDR(addr string) string {
	if before, _, ok := strings.Cut(addr, "/"); ok {
		return before
	}
	return addr
}

func splitClashHostPort(endpoint string) (string, int) {
	endpoint = strings.TrimSpace(endpoint)
	i := strings.LastIndex(endpoint, ":")
	if i < 0 {
		return endpoint, 0
	}
	host := strings.Trim(endpoint[:i], "[]")
	port, _ := strconv.Atoi(endpoint[i+1:])
	return host, port
}
