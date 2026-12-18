package sub

import (
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// buildRelayProxy renders the native relay protocols mihomo can dial; nil leaves the inbound out.
func (s *SubClashService) buildRelayProxy(subReq *SubService, inbound *model.Inbound, client model.Client, stream map[string]any, ep map[string]any) map[string]any {
	if client.Password == "" {
		return nil
	}
	proxy := map[string]any{
		"name":   subReq.endpointRemark(inbound, client.Email, ep, ""),
		"server": inbound.Listen,
		"port":   inbound.Port,
	}
	switch inbound.Protocol {
	case model.AnyTLS:
		// mihomo's AnyTLS outbound has no REALITY option, so such an inbound cannot be offered.
		if security, _ := stream["security"].(string); !strings.EqualFold(security, "tls") {
			return nil
		}
		proxy["type"] = "anytls"
		proxy["password"] = client.Password
		proxy["udp"] = true
		s.applySecurity(proxy, "tls", stream)
		delete(proxy, "tls")
		if name, ok := proxy["servername"]; ok {
			proxy["sni"] = name
			delete(proxy, "servername")
		}
		// mihomo's AnyTLS reads one cert pin from `fingerprint`; a host's pin replaces the inbound's.
		inboundPins := proxy["pin-sha256"]
		delete(proxy, "pin-sha256")
		if fingerprint := mihomoCertFingerprint(ep["pinnedPeerCertSha256"]); fingerprint != "" {
			proxy["fingerprint"] = fingerprint
		} else if fingerprint := mihomoCertFingerprint(inboundPins); fingerprint != "" {
			proxy["fingerprint"] = fingerprint
		}
	case model.Snell:
		settings := subReq.linkSettings(inbound)
		proxy["type"] = "snell"
		proxy["psk"] = client.Password
		proxy["version"] = snellVersion(settings)
		proxy["udp"] = snellUDPEnabled(settings)
		if obfs, _ := settings["obfs"].(string); obfs != "" {
			options := map[string]any{"mode": obfs}
			if host, _ := settings["obfsHost"].(string); host != "" {
				options["host"] = host
			}
			proxy["obfs-opts"] = options
		}
	default:
		return nil
	}
	if sni, ok := externalProxySNI(ep); ok && inbound.Protocol == model.AnyTLS {
		proxy["sni"] = sni
	}
	if insecure, ok := ep["allowInsecure"].(bool); ok && insecure && inbound.Protocol == model.AnyTLS {
		proxy["skip-cert-verify"] = true
	}
	return proxy
}
