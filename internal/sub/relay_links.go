package sub

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// genRelayLink builds the share link of an AnyTLS, NaiveProxy, Juicity or Snell client.
func (s *SubService) genRelayLink(inbound *model.Inbound, email string) string {
	client, ok := s.clientForLink(inbound, email)
	if !ok || client.Password == "" {
		return ""
	}
	stream := unmarshalStreamSettings(inbound.StreamSettings)
	settings := s.linkSettings(inbound)
	links := make([]string, 0, 1)
	for _, endpoint := range s.advertisedEndpoints(inbound) {
		if endpoint.Address == "" || endpoint.Port == 0 {
			continue
		}
		var link string
		params := map[string]string{}
		switch inbound.Protocol {
		case model.AnyTLS:
			link = anytlsLink(client, endpoint, stream, params)
		case model.Naive:
			link = naiveLink(client, endpoint, stream, params)
		case model.Juicity:
			link = juicityLink(client, endpoint, stream, settings, params)
		case model.Snell:
			link = snellLink(client, endpoint, settings, params)
		}
		if link == "" {
			continue
		}
		remark := s.endpointRemark(inbound, email, endpoint.ep, "")
		if !s.omitServerDescription {
			remark = appendHappServerDescription(remark, endpoint.ServerDescription)
		}
		links = append(links, buildLinkWithParams(link, params, remark))
	}
	return strings.Join(links, "\n")
}

// relayTLSParams fills sni/alpn/fp from tlsSettings, letting an external proxy override each.
func relayTLSParams(stream map[string]any, endpoint ShareEndpoint, params map[string]string) {
	tlsParams := map[string]string{}
	applyShareTLSParams(stream, tlsParams)
	applyEndpointTLSParams(endpoint, tlsParams, "tls")
	for _, key := range []string{"sni", "alpn", "fp"} {
		if value := tlsParams[key]; value != "" {
			params[key] = value
		}
	}
}

func endpointInsecure(endpoint ShareEndpoint) string {
	if insecure, _ := endpoint.ep["allowInsecure"].(bool); insecure {
		return "1"
	}
	return "0"
}

// anytlsLink follows anytls-go's URI scheme and adds the REALITY keys v2ray-style clients read.
func anytlsLink(client model.Client, endpoint ShareEndpoint, stream map[string]any, params map[string]string) string {
	if security, _ := stream["security"].(string); strings.EqualFold(security, "reality") {
		applyShareRealityParams(stream, params, subKey(client))
		delete(params, "spx")
		// The REALITY server drops a ClientHello without an X25519MLKEM768 key share.
		params["support-x25519mlkem768"] = "true"
		applyEndpointRealityParams(endpoint, params, "reality")
	} else {
		params["security"] = "tls"
		relayTLSParams(stream, endpoint, params)
		params["insecure"] = endpointInsecure(endpoint)
	}
	return fmt.Sprintf("anytls://%s@%s/", encodeUserinfo(client.Password), joinHostPort(endpoint.Address, endpoint.Port))
}

func naiveLink(client model.Client, endpoint ShareEndpoint, stream map[string]any, params map[string]string) string {
	if client.ID == "" {
		return ""
	}
	relayTLSParams(stream, endpoint, params)
	delete(params, "alpn")
	delete(params, "fp")
	return fmt.Sprintf("naive+https://%s:%s@%s/", encodeUserinfo(client.ID), encodeUserinfo(client.Password), joinHostPort(endpoint.Address, endpoint.Port))
}

func juicityLink(client model.Client, endpoint ShareEndpoint, stream, settings map[string]any, params map[string]string) string {
	if client.ID == "" {
		return ""
	}
	relayTLSParams(stream, endpoint, params)
	delete(params, "alpn")
	delete(params, "fp")
	congestion, _ := settings["congestionControl"].(string)
	if normalized, err := tuic.NormalizeCongestionControl(congestion); err == nil {
		congestion = normalized
	}
	params["congestion_control"] = congestion
	params["allow_insecure"] = endpointInsecure(endpoint)
	return fmt.Sprintf("juicity://%s:%s@%s", encodeUserinfo(client.ID), encodeUserinfo(client.Password), joinHostPort(endpoint.Address, endpoint.Port))
}

// snellLink has no upstream standard; it mirrors the snell:// form subscription converters accept.
func snellLink(client model.Client, endpoint ShareEndpoint, settings map[string]any, params map[string]string) string {
	params["version"] = strconv.Itoa(snellVersion(settings))
	if obfs, _ := settings["obfs"].(string); obfs != "" {
		params["obfs"] = obfs
		if host, _ := settings["obfsHost"].(string); host != "" {
			params["obfs-host"] = host
		}
	}
	// Converters read an absent udp as off, so only the enabled state is spelled out.
	if snellUDPEnabled(settings) {
		params["udp"] = "true"
	}
	return fmt.Sprintf("snell://%s@%s", encodeUserinfo(client.Password), joinHostPort(endpoint.Address, endpoint.Port))
}

func snellVersion(settings map[string]any) int {
	if version, ok := settings["version"].(float64); ok && version == 5 {
		return 5
	}
	return 4
}

func snellUDPEnabled(settings map[string]any) bool {
	enabled, set := settings["udp"].(bool)
	return !set || enabled
}
