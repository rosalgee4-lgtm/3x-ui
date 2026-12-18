package sub

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

const relayClientsJSON = `"clients":[{"id":"11111111-1111-4111-8111-111111111111","password":"secret","email":"alice@example.test"}]`

var relayClient = model.Client{ID: "11111111-1111-4111-8111-111111111111", Password: "secret", Email: "alice@example.test"}

func TestRelayLinkPerExternalProxyOverridesNameAndTrust(t *testing.T) {
	inbound := &model.Inbound{
		Protocol: model.AnyTLS, Port: 8443, Remark: "edge",
		Settings: `{` + relayClientsJSON + `}`,
		StreamSettings: `{"security":"tls","tlsSettings":{"serverName":"origin.example.test"},
			"externalProxy":[
				{"dest":"cdn-a.example.test","port":443,"remark":"a","sni":"front.example.test","allowInsecure":true},
				{"dest":"cdn-b.example.test","port":2053,"remark":"b"}
			]}`,
	}
	links := strings.Split((&SubService{address: "panel.example.test"}).GetLink(inbound, "alice@example.test"), "\n")
	if len(links) != 2 {
		t.Fatalf("links = %d, want one per external proxy: %v", len(links), links)
	}
	type want struct{ host, sni, insecure string }
	for index, expected := range []want{
		{"cdn-a.example.test:443", "front.example.test", "1"},
		{"cdn-b.example.test:2053", "origin.example.test", "0"},
	} {
		parsed, err := url.Parse(links[index])
		if err != nil {
			t.Fatalf("link %d does not parse: %v", index, err)
		}
		got := want{parsed.Host, parsed.Query().Get("sni"), parsed.Query().Get("insecure")}
		if got != expected {
			t.Errorf("link %d = %+v, want %+v", index, got, expected)
		}
	}
}

func TestRelayLinkNeedsTheCredentialsItsProtocolUses(t *testing.T) {
	for _, tt := range []struct {
		name     string
		protocol model.Protocol
		client   string
	}{
		{"anytls without a password", model.AnyTLS, `{"id":"11111111-1111-4111-8111-111111111111","email":"alice@example.test"}`},
		{"naive without a uuid", model.Naive, `{"password":"secret","email":"alice@example.test"}`},
		{"juicity without a uuid", model.Juicity, `{"password":"secret","email":"alice@example.test"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inbound := &model.Inbound{Protocol: tt.protocol, Port: 443, Settings: `{"clients":[` + tt.client + `]}`, StreamSettings: `{"security":"tls"}`}
			if link := (&SubService{address: "panel.example.test"}).GetLink(inbound, "alice@example.test"); link != "" {
				t.Fatalf("link = %q, want none for an unusable client", link)
			}
		})
	}
}

func TestClashRendersTheRelayProtocolsMihomoCanDial(t *testing.T) {
	tlsStream := map[string]any{"security": "tls", "tlsSettings": map[string]any{"serverName": "anytls.example.test", "alpn": []any{"h2"}, "fingerprint": "chrome"}}
	for _, tt := range []struct {
		name     string
		inbound  *model.Inbound
		stream   map[string]any
		endpoint map[string]any
		want     map[string]any
	}{
		{
			name:     "anytls over tls",
			inbound:  &model.Inbound{Protocol: model.AnyTLS, Listen: "edge.example.test", Port: 8443, Settings: `{` + relayClientsJSON + `}`},
			stream:   tlsStream,
			endpoint: map[string]any{"remark": "any"},
			want: map[string]any{
				"name": "any-alice@example.test", "type": "anytls", "server": "edge.example.test", "port": 8443, "password": "secret",
				"udp": true, "sni": "anytls.example.test", "alpn": []string{"h2"}, "client-fingerprint": "chrome",
			},
		},
		{
			name:     "anytls behind an untrusted front",
			inbound:  &model.Inbound{Protocol: model.AnyTLS, Listen: "front.example.test", Port: 443, Settings: `{` + relayClientsJSON + `}`},
			stream:   tlsStream,
			endpoint: map[string]any{"remark": "front", "sni": "cdn.example.test", "allowInsecure": true},
			want: map[string]any{
				"name": "front-alice@example.test", "type": "anytls", "server": "front.example.test", "port": 443, "password": "secret",
				"udp": true, "sni": "cdn.example.test", "alpn": []string{"h2"}, "client-fingerprint": "chrome", "skip-cert-verify": true,
			},
		},
		{
			name:     "snell v5 with http obfs",
			inbound:  &model.Inbound{Protocol: model.Snell, Listen: "edge.example.test", Port: 44046, Settings: `{"version":5,"obfs":"http","obfsHost":"bing.com","udp":false,` + relayClientsJSON + `}`},
			stream:   map[string]any{"security": "none"},
			endpoint: map[string]any{"remark": "snell"},
			want: map[string]any{
				"name": "snell-alice@example.test", "type": "snell", "server": "edge.example.test", "port": 44046, "psk": "secret",
				"version": 5, "udp": false, "obfs-opts": map[string]any{"mode": "http", "host": "bing.com"},
			},
		},
		{
			name:     "snell defaults",
			inbound:  &model.Inbound{Protocol: model.Snell, Listen: "edge.example.test", Port: 44046, Settings: `{` + relayClientsJSON + `}`},
			stream:   map[string]any{"security": "none"},
			endpoint: map[string]any{"remark": "snell"},
			want:     map[string]any{"name": "snell-alice@example.test", "type": "snell", "server": "edge.example.test", "port": 44046, "psk": "secret", "version": 4, "udp": true},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := (&SubClashService{}).buildProxy(&SubService{}, tt.inbound, relayClient, tt.stream, tt.endpoint)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("proxy differs\n got: %#v\nwant: %#v", got, tt.want)
			}
		})
	}
}

func TestClashOmitsRelayInboundsMihomoCannotDial(t *testing.T) {
	for _, tt := range []struct {
		name    string
		inbound *model.Inbound
		stream  map[string]any
	}{
		{"anytls over reality", &model.Inbound{Protocol: model.AnyTLS, Port: 443}, map[string]any{"security": "reality"}},
		{"naive", &model.Inbound{Protocol: model.Naive, Port: 443}, map[string]any{"security": "tls"}},
		{"juicity", &model.Inbound{Protocol: model.Juicity, Port: 443}, map[string]any{"security": "tls"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if proxy := (&SubClashService{}).buildProxy(&SubService{}, tt.inbound, relayClient, tt.stream, map[string]any{}); proxy != nil {
				t.Fatalf("proxy = %#v, want the inbound left out", proxy)
			}
		})
	}
}

// relayLinkQuery returns the query of the single link GetLink renders for alice.
func relayLinkQuery(t *testing.T, s *SubService, inbound *model.Inbound) (*url.URL, url.Values) {
	t.Helper()
	link := s.GetLink(inbound, "alice@example.test")
	if strings.Contains(link, "\n") || link == "" {
		t.Fatalf("link = %q, want exactly one", link)
	}
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatalf("link %q does not parse: %v", link, err)
	}
	return parsed, parsed.Query()
}

const anytlsRealityStream = `"security":"%s","realitySettings":{"serverNames":["origin.example.test"],"shortIds":["a3f1"],
	"settings":{"publicKey":"pbk-value","fingerprint":"chrome"}}`

func TestAnyTLSRealityLinkAppliesHostRealityOverrides(t *testing.T) {
	inbound := &model.Inbound{
		Protocol: model.AnyTLS, Port: 443, Remark: "edge",
		Settings: `{` + relayClientsJSON + `}`,
		StreamSettings: `{` + strings.Replace(anytlsRealityStream, "%s", "reality", 1) + `,"externalProxy":[
			{"dest":"host.example.test","port":443,"isHost":true,"sni":"host-sni.example.test","fingerprint":"safari","mihomoX25519":true}]}`,
	}
	_, query := relayLinkQuery(t, &SubService{}, inbound)
	got := map[string]string{"sni": query.Get("sni"), "fp": query.Get("fp"), "mlkem": query.Get("support-x25519mlkem768")}
	want := map[string]string{"sni": "host-sni.example.test", "fp": "safari", "mlkem": ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("host reality params = %v, want %v", got, want)
	}
}

func TestAnyTLSLinkReadsSecurityCaseInsensitively(t *testing.T) {
	inbound := &model.Inbound{
		Protocol: model.AnyTLS, Port: 443, Settings: `{` + relayClientsJSON + `}`,
		StreamSettings: `{` + strings.Replace(anytlsRealityStream, "%s", "REALITY", 1) + `}`,
	}
	_, query := relayLinkQuery(t, &SubService{address: "panel.example.test"}, inbound)
	if got := []string{query.Get("security"), query.Get("pbk"), query.Get("support-x25519mlkem768")}; !reflect.DeepEqual(got, []string{"reality", "pbk-value", "true"}) {
		t.Fatalf("security, pbk, mlkem = %v, want a REALITY link", got)
	}
}

func TestRelayLinkCarriesHostServerDescription(t *testing.T) {
	inbound := &model.Inbound{
		Protocol: model.Snell, Port: 44046, Remark: "edge",
		Settings:       `{` + relayClientsJSON + `}`,
		StreamSettings: `{"security":"none","externalProxy":[{"dest":"host.example.test","port":44046,"remark":"h","serverDescription":"desc"}]}`,
	}
	for _, tt := range []struct {
		name string
		omit bool
		want string
	}{
		{"happ", false, "edge-h-alice@example.test?serverDescription=ZGVzYw=="},
		{"other clients", true, "edge-h-alice@example.test"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parsed, _ := relayLinkQuery(t, &SubService{omitServerDescription: tt.omit}, inbound)
			if parsed.Fragment != tt.want {
				t.Fatalf("remark = %q, want %q", parsed.Fragment, tt.want)
			}
		})
	}
}

func TestRelayLinkSkipsAnExternalProxyWithoutAPort(t *testing.T) {
	inbound := &model.Inbound{
		Protocol: model.Snell, Port: 44046, Settings: `{` + relayClientsJSON + `}`,
		StreamSettings: `{"security":"none","externalProxy":[{"dest":"a.example.test","port":0},{"dest":"b.example.test","port":44046}]}`,
	}
	parsed, _ := relayLinkQuery(t, &SubService{}, inbound)
	if parsed.Host != "b.example.test:44046" {
		t.Fatalf("host = %q, want only the endpoint with a port", parsed.Host)
	}
}

// pinAABase64 is the panel's base64 form of a SHA-256 made of 0xAA bytes.
const pinAABase64 = "qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqo="

func mihomoFingerprintOf(octet string) string {
	return strings.TrimSuffix(strings.Repeat(octet+":", 32), ":")
}

func TestClashAnyTLSRendersPinsAsMihomoFingerprint(t *testing.T) {
	stream := `{"security":"tls","tlsSettings":{"serverName":"anytls.example.test","settings":{"pinnedPeerCertSha256":["` + pinAABase64 + `"]}}%s}`
	for _, tt := range []struct {
		name, external, want string
	}{
		{"inbound pin", "", mihomoFingerprintOf("AA")},
		{"host pin wins", `,"externalProxy":[{"dest":"front.example.test","port":443,"pinnedPeerCertSha256":["` + strings.Repeat("bb", 32) + `"]}]`, mihomoFingerprintOf("BB")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inbound := &model.Inbound{
				Protocol: model.AnyTLS, Port: 443, Settings: `{` + relayClientsJSON + `}`,
				StreamSettings: strings.Replace(stream, "%s", tt.external, 1),
			}
			proxies := (&SubClashService{}).getProxies(&SubService{address: "panel.example.test"}, inbound, relayClient, "panel.example.test")
			if len(proxies) != 1 {
				t.Fatalf("proxies = %#v, want one", proxies)
			}
			if pins, ok := proxies[0]["pin-sha256"]; ok {
				t.Errorf("pin-sha256 = %v, a key mihomo's AnyTLS outbound does not read", pins)
			}
			if got := proxies[0]["fingerprint"]; got != tt.want {
				t.Errorf("fingerprint = %v, want %s", got, tt.want)
			}
		})
	}
}

func TestClashRelayIgnoresHostForceTls(t *testing.T) {
	for _, tt := range []struct {
		name, stream string
		wantSNI      any
	}{
		{"reality is not rewritten to tls", strings.Replace(anytlsRealityStream, "%s", "reality", 1) + `,"externalProxy":[{"dest":"f.example.test","port":443,"forceTls":"tls"}]`, nil},
		{"tls survives forceTls none", `"security":"tls","tlsSettings":{"serverName":"anytls.example.test"},"externalProxy":[{"dest":"f.example.test","port":443,"forceTls":"none"}]`, "anytls.example.test"},
		{"upper-case TLS", `"security":"TLS","tlsSettings":{"serverName":"anytls.example.test"}`, "anytls.example.test"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inbound := &model.Inbound{Protocol: model.AnyTLS, Port: 443, Settings: `{` + relayClientsJSON + `}`, StreamSettings: `{` + tt.stream + `}`}
			proxies := (&SubClashService{}).getProxies(&SubService{address: "panel.example.test"}, inbound, relayClient, "panel.example.test")
			if tt.wantSNI == nil {
				if len(proxies) != 0 {
					t.Fatalf("proxies = %#v, want the REALITY inbound left out", proxies)
				}
				return
			}
			if len(proxies) != 1 || proxies[0]["sni"] != tt.wantSNI || proxies[0]["type"] != "anytls" {
				t.Fatalf("proxies = %#v, want one anytls proxy with sni %v", proxies, tt.wantSNI)
			}
		})
	}
}

func TestExternalSubscriptionKeepsSnellLinks(t *testing.T) {
	link := "snell://psk@203.0.113.5:44046?version=4#remote"
	if got := decodeSubscriptionBody([]byte(link)); !reflect.DeepEqual(got, []string{link}) {
		t.Fatalf("links = %v, want the snell link kept", got)
	}
}

func TestClashConvertsExternalRelayLinks(t *testing.T) {
	for _, tt := range []struct {
		name, link string
		want       map[string]any
	}{
		{
			name: "anytls over tls",
			link: "anytls://p%40ss@203.0.113.5:8443/?alpn=h2%2Chttp%2F1.1&fp=chrome&hpkp=" + strings.Repeat("aa", 32) + "&insecure=1&security=tls&sni=anytls.example.test#remote",
			want: map[string]any{
				"name": "remote", "type": "anytls", "server": "203.0.113.5", "port": 8443, "password": "p@ss", "udp": true,
				"sni": "anytls.example.test", "alpn": []string{"h2", "http/1.1"}, "client-fingerprint": "chrome",
				"skip-cert-verify": true, "fingerprint": mihomoFingerprintOf("AA"),
			},
		},
		{
			name: "snell with obfs",
			link: "snell://snell%20psk@[2001:db8::5]:44046?obfs=http&obfs-host=bing.com&udp=true&version=5#remote",
			want: map[string]any{
				"name": "remote", "type": "snell", "server": "2001:db8::5", "port": 44046, "psk": "snell psk", "version": 5,
				"udp": true, "obfs-opts": map[string]any{"mode": "http", "host": "bing.com"},
			},
		},
		{
			name: "snell without udp",
			link: "snell://psk@203.0.113.5:44046?version=4",
			want: map[string]any{"name": "remote", "type": "snell", "server": "203.0.113.5", "port": 44046, "psk": "psk", "version": 4, "udp": false},
		},
		{name: "anytls over reality", link: "anytls://pass@203.0.113.5:443/?pbk=k&security=reality&sni=yahoo.com"},
		{name: "juicity", link: "juicity://11111111-1111-4111-8111-111111111111:pass@203.0.113.5:443?congestion_control=bbr"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := (&SubClashService{}).clashProxyFromExternal(tt.link, "remote")
			if tt.want == nil {
				if got != nil {
					t.Fatalf("proxy = %#v, want the link left out", got)
				}
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("proxy differs\n got: %#v\nwant: %#v", got, tt.want)
			}
		})
	}
}
