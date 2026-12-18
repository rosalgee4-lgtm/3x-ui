package juicity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

func TestPanelReusesListenerOnlyForNonStructuralEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cert.pem")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("first")
	inbound := &model.Inbound{
		Protocol: model.Juicity, Port: 9443,
		StreamSettings: `{"security":"tls","tlsSettings":{"certificates":[{"certificateFile":"` + filepath.ToSlash(path) + `"}]}}`,
	}
	fingerprint := func(settings string) string {
		t.Helper()
		inbound.Settings = settings
		inst, ok := tuic.InstanceFromInbound(inbound)
		if !ok {
			t.Fatal("panel could not build a Juicity instance")
		}
		return inst.StructuralFingerprint()
	}
	initial := fingerprint(`{"clients":[]}`)
	if got := fingerprint(`{"congestionControl":"bbr","clients":[{"id":"44e420b6-c924-492b-912f-7fa107654a3f","password":"secret","email":"client@example.test"}],"log_level":"warn"}`); got != initial {
		t.Fatalf("runtime edits restarted listener: %q -> %q", initial, got)
	}
	if got := fingerprint(`{"congestionControl":"new_reno"}`); got == initial {
		t.Fatal("congestion control change missed")
	}
	write("renewed")
	if got := fingerprint(`{}`); got == initial {
		t.Fatal("certificate renewal missed")
	}
}
