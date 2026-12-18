package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func relayTLSStream(t *testing.T) string {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "relay.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	lines := func(kind string, body []byte) []string {
		return strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: body}))), "\n")
	}
	stream, err := json.Marshal(map[string]any{
		"network":  "tcp",
		"security": "tls",
		"tlsSettings": map[string]any{"certificates": []map[string]any{{
			"certificate": lines("CERTIFICATE", der),
			"key":         lines("EC PRIVATE KEY", keyDER),
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(stream)
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func TestAddInboundRejectsSecurityTheRelayProtocolCannotServe(t *testing.T) {
	setupConflictDB(t)
	clients := `"clients":[{"id":"a0000000-0000-4000-8000-000000000001","password":"p1","email":"u@relay.test","enable":true}]`
	for _, tt := range []struct {
		name     string
		protocol model.Protocol
		settings string
		stream   string
		want     string
		enabled  bool
	}{
		{name: "naive with only an issuing certificate", protocol: model.Naive, settings: `{` + clients + `}`, enabled: true,
			stream: `{"security":"tls","tlsSettings":{"certificates":[{"usage":"issue","certificate":["x"],"key":["y"]}]}}`,
			want:   `tls: this inbound needs a server certificate with usage encipherment`},
		{name: "anytls reality without server settings", protocol: model.AnyTLS, settings: `{` + clients + `}`, enabled: true,
			stream: `{"security":"reality","realitySettings":{}}`, want: `reality: target is required`},
		{name: "anytls without tls", protocol: model.AnyTLS, settings: `{` + clients + `}`, stream: `{"security":"none"}`, want: `anytls inbounds support security tls or reality, not "none"`},
		{name: "naive over reality", protocol: model.Naive, settings: `{` + clients + `}`, stream: `{"security":"reality"}`, want: `naive inbounds support security tls, not "reality"`},
		{name: "juicity without tls", protocol: model.Juicity, settings: `{` + clients + `}`, stream: ``, want: `juicity inbounds support security tls, not "none"`},
		{name: "snell over tls", protocol: model.Snell, settings: `{` + clients + `}`, stream: `{"security":"tls"}`, want: `snell inbounds support security none, not "tls"`},
		{name: "anytls padding scheme without stop", protocol: model.AnyTLS, settings: `{"paddingScheme":"0=10-20",` + clients + `}`, stream: `{"security":"tls"}`, want: `anytls: padding scheme has no stop line`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := (&InboundService{}).AddInbound(&model.Inbound{
				Tag: "relay-reject-" + strconv.Itoa(len(tt.name)), Protocol: tt.protocol, Port: 40000 + len(tt.name),
				Settings: tt.settings, StreamSettings: tt.stream, Enable: tt.enabled,
			})
			if err == nil || strings.TrimSpace(err.Error()) != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestAnyTLSInboundIsServedNativelyAndRelayedThroughXray(t *testing.T) {
	setupConflictDB(t)
	reconciles := 0
	runtime.SetManager(runtime.NewManager(runtime.LocalDeps{APIPort: func() int { return 0 }, RequestReconcile: func() { reconciles++ }}))
	t.Cleanup(func() {
		tuic.GetManager().StopAll()
		runtime.SetManager(nil)
	})

	port := freeTCPPort(t)
	created, _, err := (&InboundService{}).AddInbound(&model.Inbound{
		Tag: "anytls-in", Protocol: model.AnyTLS, Listen: "127.0.0.1", Port: port, Enable: true,
		Settings:       `{"clients":[{"id":"a0000000-0000-4000-8000-000000000001","password":"p1","email":"u@relay.test","enable":true}]}`,
		StreamSettings: relayTLSStream(t),
	})
	if err != nil {
		t.Fatalf("AddInbound: %v", err)
	}
	if reconciles == 0 {
		t.Fatal("adding a relay inbound must ask Xray to pick up its SOCKS relay")
	}
	if !tuic.GetManager().HasClient("u@relay.test") {
		t.Fatal("the native listener does not know the inbound's client")
	}
	conn, err := tls.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatalf("the AnyTLS listener is not serving TLS on the inbound port: %v", err)
	}
	_ = conn.Close()

	desired, err := (&InboundService{}).DesiredTuicInstances()
	if err != nil {
		t.Fatal(err)
	}
	if len(desired) != 1 || desired[0].Protocol != model.AnyTLS || desired[0].Id != created.Id {
		t.Fatalf("desired instances = %+v, want the AnyTLS inbound", desired)
	}

	cfg := &xray.Config{}
	if err := injectTuicRelay(cfg, desired); err != nil {
		t.Fatal(err)
	}
	if len(cfg.InboundConfigs) != 1 {
		t.Fatalf("relay inbounds = %d, want 1", len(cfg.InboundConfigs))
	}
	relay := cfg.InboundConfigs[0]
	if relay.Protocol != "socks" || relay.Tag != "anytls-in" || relay.Port != tuic.SOCKSPortForInbound(created.Id) {
		t.Fatalf("relay = %s %q on %d, want socks %q on %d", relay.Protocol, relay.Tag, relay.Port, "anytls-in", tuic.SOCKSPortForInbound(created.Id))
	}
	var settings struct {
		Accounts []struct {
			User string `json:"user"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(relay.Settings, &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Accounts) != 1 || settings.Accounts[0].User != "u@relay.test" {
		t.Fatalf("relay accounts = %+v, want the client email as the SOCKS user", settings.Accounts)
	}
}

func TestRelayProtocolsStayOutOfTheXrayInboundList(t *testing.T) {
	for _, protocol := range model.NativeRelayProtocols() {
		if !servedOutsideXray(protocol) {
			t.Errorf("%s would be handed to Xray, which cannot serve it", protocol)
		}
	}
	if servedOutsideXray(model.VLESS) {
		t.Error("vless is an Xray inbound")
	}
}

func TestSharedPasswordIsRefusedWhereThePasswordIsTheIdentity(t *testing.T) {
	setupBulkDB(t)
	clients, inbounds := &ClientService{}, &InboundService{}
	for index, tt := range []struct {
		protocol model.Protocol
		refused  bool
	}{
		{model.AnyTLS, true},
		{model.Snell, true},
		{model.Naive, false},
		{model.Juicity, false},
	} {
		t.Run(string(tt.protocol), func(t *testing.T) {
			inbound := mkInbound(t, 29001+index, tt.protocol, `{"clients":[]}`)
			create := func(email, id string) error {
				_, err := clients.Create(inbounds, &ClientCreatePayload{
					Client:     model.Client{Email: email, ID: id, Password: "shared-secret", Enable: true},
					InboundIds: []int{inbound.Id},
				})
				return err
			}
			first := "a" + strconv.Itoa(index) + "@relay.test"
			if err := create(first, "a0000000-0000-4000-8000-00000000000"+strconv.Itoa(index)); err != nil {
				t.Fatalf("first client: %v", err)
			}
			err := create("b"+strconv.Itoa(index)+"@relay.test", "b0000000-0000-4000-8000-00000000000"+strconv.Itoa(index))
			if tt.refused && !errors.Is(err, errRelayDuplicatePassword) {
				t.Fatalf("err = %v, want the shared password refused", err)
			}
			if !tt.refused && err != nil {
				t.Fatalf("a uuid identifies this protocol's clients, yet the shared password was refused: %v", err)
			}
		})
	}
}

func TestSnellInboundStoresItsEffectiveSettings(t *testing.T) {
	setupConflictDB(t)
	clients := `"clients":[{"id":"a0000000-0000-4000-8000-000000000001","password":"p1","email":"u@relay.test","enable":true}]`
	created, _, err := (&InboundService{}).AddInbound(&model.Inbound{
		Tag: "snell-in", Protocol: model.Snell, Port: 44046, Settings: `{"obfs":"HTTP",` + clients + `}`, StreamSettings: `{"security":"none"}`,
	})
	if err != nil {
		t.Fatalf("AddInbound: %v", err)
	}
	var stored struct {
		Version  int    `json:"version"`
		Obfs     string `json:"obfs"`
		ObfsHost string `json:"obfsHost"`
		UDP      *bool  `json:"udp"`
		Clients  []any  `json:"clients"`
	}
	if err := json.Unmarshal([]byte(created.Settings), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Version != 4 || stored.Obfs != "http" || stored.ObfsHost != "bing.com" || stored.UDP == nil || !*stored.UDP {
		t.Fatalf("stored = %+v, want version 4, obfs http, the default obfs host and udp on", stored)
	}
	if len(stored.Clients) != 1 {
		t.Fatalf("clients = %d, want the inbound's client kept", len(stored.Clients))
	}

	_, _, err = (&InboundService{}).AddInbound(&model.Inbound{
		Tag: "snell-bad", Protocol: model.Snell, Port: 44047, Settings: `{"version":3,` + clients + `}`, StreamSettings: `{"security":"none"}`,
	})
	if err == nil || strings.TrimSpace(err.Error()) != "snell: version 3 is not supported, use 4 or 5" {
		t.Fatalf("err = %v, want the unsupported version refused", err)
	}
}

// startLocalAnyTLS creates an enabled AnyTLS inbound with clients a and b and starts its listener.
func startLocalAnyTLS(t *testing.T) *model.Inbound {
	t.Helper()
	runtime.SetManager(runtime.NewManager(runtime.LocalDeps{APIPort: func() int { return 0 }, RequestReconcile: func() {}}))
	t.Cleanup(func() {
		tuic.GetManager().StopAll()
		runtime.SetManager(nil)
	})
	created, _, err := (&InboundService{}).AddInbound(&model.Inbound{
		Tag: "anytls-bulk", Protocol: model.AnyTLS, Listen: "127.0.0.1", Port: freeTCPPort(t), Enable: true,
		Settings: `{"clients":[
			{"id":"a0000000-0000-4000-8000-000000000001","password":"pa","email":"a@relay.test","enable":true},
			{"id":"b0000000-0000-4000-8000-000000000002","password":"pb","email":"b@relay.test","enable":true}]}`,
		StreamSettings: relayTLSStream(t),
	})
	if err != nil {
		t.Fatalf("AddInbound: %v", err)
	}
	if !tuic.GetManager().HasClient("a@relay.test") || !tuic.GetManager().HasClient("b@relay.test") {
		t.Fatal("the listener does not serve both clients")
	}
	return created
}

// The reconcile job would revoke them only on its next tick; until then a removed client kept working.
func TestBulkRemovalRevokesNativeRelayClientsAtOnce(t *testing.T) {
	for _, tt := range []struct {
		name   string
		remove func(t *testing.T, inbound *model.Inbound)
	}{
		{"bulk delete", func(t *testing.T, _ *model.Inbound) {
			if _, _, err := (&ClientService{}).BulkDelete(&InboundService{}, []string{"a@relay.test"}, false); err != nil {
				t.Fatalf("BulkDelete: %v", err)
			}
		}},
		{"bulk detach", func(t *testing.T, inbound *model.Inbound) {
			if _, _, err := (&ClientService{}).BulkDetach(&InboundService{}, []string{"a@relay.test"}, []int{inbound.Id}); err != nil {
				t.Fatalf("BulkDetach: %v", err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupConflictDB(t)
			inbound := startLocalAnyTLS(t)
			tt.remove(t, inbound)
			if tuic.GetManager().HasClient("a@relay.test") {
				t.Fatal("the removed client can still authenticate on the running listener")
			}
			if !tuic.GetManager().HasClient("b@relay.test") {
				t.Fatal("the client that was kept lost access")
			}
		})
	}
}

func TestPasswordChangeThroughAnotherInboundCannotDuplicateOneOnAnyTLS(t *testing.T) {
	setupBulkDB(t)
	clients, inbounds := &ClientService{}, &InboundService{}
	vless := mkInbound(t, 29101, model.VLESS, `{"clients":[],"decryption":"none"}`)
	anytls := mkInbound(t, 29102, model.AnyTLS, `{"clients":[]}`)
	create := func(email, id, password string, inboundIds ...int) int {
		t.Helper()
		if _, err := clients.Create(inbounds, &ClientCreatePayload{
			Client: model.Client{Email: email, ID: id, Password: password, Enable: true}, InboundIds: inboundIds,
		}); err != nil {
			t.Fatalf("create %s: %v", email, err)
		}
		var record model.ClientRecord
		if err := database.GetDB().Where("email = ?", email).First(&record).Error; err != nil {
			t.Fatal(err)
		}
		return record.Id
	}
	create("bob@relay.test", "b0000000-0000-4000-8000-000000000001", "bobs-secret", anytls.Id)
	alice := create("alice@relay.test", "a0000000-0000-4000-8000-000000000001", "alices-secret", vless.Id, anytls.Id)

	_, err := clients.Update(inbounds, alice, model.Client{
		Email: "alice@relay.test", ID: "a0000000-0000-4000-8000-000000000001", Password: "bobs-secret", Enable: true,
	}, 0, vless.Id)
	if !errors.Is(err, errRelayDuplicatePassword) {
		t.Fatalf("err = %v, want the AnyTLS inbound's shared password refused", err)
	}
	var stored model.ClientRecord
	if err := database.GetDB().First(&stored, alice).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Password != "alices-secret" {
		t.Fatalf("alice's password = %q, want it unchanged after the refusal", stored.Password)
	}
}

func TestUpdatingAnInboundClientRefusesToDropARelayCredential(t *testing.T) {
	setupBulkDB(t)
	clients, inbounds := &ClientService{}, &InboundService{}
	anytls := mkInbound(t, 29201, model.AnyTLS, `{"clients":[]}`)
	if _, err := clients.Create(inbounds, &ClientCreatePayload{
		Client:     model.Client{Email: "alice@relay.test", ID: "a0000000-0000-4000-8000-000000000001", Password: "alices-secret", Enable: true},
		InboundIds: []int{anytls.Id},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		client string
		want   string
	}{
		{"empty password", `{"id":"a0000000-0000-4000-8000-000000000001","password":"","email":"alice@relay.test","enable":true}`, "anytls client requires a password"},
		{"password omitted", `{"id":"a0000000-0000-4000-8000-000000000001","email":"alice@relay.test","enable":true}`, "anytls client requires a password"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := clients.UpdateInboundClient(inbounds, &model.Inbound{Id: anytls.Id, Settings: `{"clients":[` + tt.client + `]}`}, "alice@relay.test")
			if err == nil || strings.TrimSpace(err.Error()) != tt.want {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
	var stored model.ClientRecord
	if err := database.GetDB().Where("email = ?", "alice@relay.test").First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Password != "alices-secret" {
		t.Fatalf("password = %q, want it kept", stored.Password)
	}
}

func TestEnablingARelayDraftAppliesTheSaveTimeChecks(t *testing.T) {
	setupConflictDB(t)
	clients := `"clients":[{"id":"a0000000-0000-4000-8000-000000000001","password":"p1","email":"u@relay.test","enable":true}]`
	draft, _, err := (&InboundService{}).AddInbound(&model.Inbound{
		Tag: "anytls-draft", Protocol: model.AnyTLS, Port: 29301, Enable: false,
		Settings: `{` + clients + `}`, StreamSettings: `{"security":"reality","realitySettings":{}}`,
	})
	if err != nil {
		t.Fatalf("a disabled draft must save: %v", err)
	}
	if _, err := (&InboundService{}).SetInboundEnable(draft.Id, true); err == nil || err.Error() != "reality: target is required" {
		t.Fatalf("err = %v, want the incomplete REALITY block refused on enable", err)
	}
	stored, err := (&InboundService{}).GetInbound(draft.Id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Enable {
		t.Fatal("the refused inbound was left enabled")
	}
}

func TestStreamHintsReportTheRelayListenersTransport(t *testing.T) {
	for _, tt := range []struct {
		protocol, stream, settings string
		network, security          string
	}{
		{"juicity", `{"network":"tcp","security":"tls"}`, `{}`, "udp", "tls"},
		{"tuic", ``, `{}`, "udp", ""},
		{"snell", `{"network":"tcp","security":"none"}`, `{"udp":true}`, "tcp", "none"},
		{"anytls", `{"network":"tcp","security":"reality"}`, `{}`, "tcp", "reality"},
		{"naive", `{"network":"tcp","security":"tls"}`, `{}`, "tcp", "tls"},
	} {
		network, security := inboundStreamHints(tt.protocol, tt.stream, tt.settings)
		if network != tt.network || security != tt.security {
			t.Errorf("%s: hints = %s/%s, want %s/%s", tt.protocol, network, security, tt.network, tt.security)
		}
	}
}

func TestRelayBindIgnoresV6OnlyItsListenerDoesNotHonour(t *testing.T) {
	relay := &model.Inbound{Protocol: model.AnyTLS, Listen: "::", StreamSettings: `{"sockopt":{"v6only":true}}`}
	if !listenOverlaps(inboundBindAddr(relay), loopbackBind) {
		t.Fatal("a dual-stack relay listener on :: must conflict with an IPv4 loopback listener on the same port")
	}
	xrayInbound := &model.Inbound{Protocol: model.VLESS, Listen: "::", StreamSettings: `{"sockopt":{"v6only":true}}`}
	if listenOverlaps(inboundBindAddr(xrayInbound), loopbackBind) {
		t.Fatal("an Xray inbound with v6only must keep its IPv6-only binding")
	}
}

func TestJuicityInboundStoresItsNormalisedCongestionControl(t *testing.T) {
	setupConflictDB(t)
	for index, tt := range []struct{ given, stored string }{
		{`"congestionControl":"Reno",`, "new_reno"},
		{``, "bbr"},
	} {
		created, _, err := (&InboundService{}).AddInbound(&model.Inbound{
			Tag: "juicity-cc-" + strconv.Itoa(index), Protocol: model.Juicity, Port: 29401 + index,
			Settings: `{` + tt.given + `"clients":[{"id":"a0000000-0000-4000-8000-00000000000` + strconv.Itoa(index) +
				`","password":"p1","email":"u` + strconv.Itoa(index) + `@relay.test","enable":true}]}`,
			StreamSettings: `{"security":"tls"}`,
		})
		if err != nil {
			t.Fatalf("AddInbound: %v", err)
		}
		var stored struct {
			CongestionControl string `json:"congestionControl"`
		}
		if err := json.Unmarshal([]byte(created.Settings), &stored); err != nil {
			t.Fatal(err)
		}
		if stored.CongestionControl != tt.stored {
			t.Errorf("given %q, stored %q, want %q", tt.given, stored.CongestionControl, tt.stored)
		}
	}
}
