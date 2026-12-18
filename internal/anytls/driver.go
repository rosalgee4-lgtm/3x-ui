// Package anytls serves AnyTLS inbounds in-process, over TLS or REALITY, written from the
// protocol's published description (anytls-go docs/protocol.md).
package anytls

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

// Settings is the protocol part of an AnyTLS inbound's settings JSON.
type Settings struct {
	PaddingScheme string `json:"paddingScheme"`
}

func ParseSettings(raw string) (Settings, error) {
	var settings Settings
	if strings.TrimSpace(raw) == "" {
		return settings, nil
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return settings, fmt.Errorf("anytls: settings: %w", err)
	}
	return settings, nil
}

func init() {
	tuic.RegisterDriver(model.AnyTLS, tuic.Driver{
		ValidateClients: ValidateClients,
		Fingerprint:     fingerprint,
		NewServer: func(inst tuic.Instance, relay *tuic.SocksRelay) (tuic.RelayServer, error) {
			return NewServer(inst, relay)
		},
	})
}

// ValidateClients rejects a shared password: the password alone identifies the client.
func ValidateClients(clients []tuic.TuicClientSettings) error {
	seen := make(map[string]struct{}, len(clients))
	for _, client := range clients {
		if _, duplicate := seen[client.Password]; duplicate {
			return errors.New("anytls: two clients share one password")
		}
		seen[client.Password] = struct{}{}
	}
	return nil
}

func fingerprint(inst tuic.Instance) string {
	settings, _ := ParseSettings(inst.Settings)
	return settings.PaddingScheme + "|" + relaysrv.SecurityFingerprint(inst.StreamSettings)
}
