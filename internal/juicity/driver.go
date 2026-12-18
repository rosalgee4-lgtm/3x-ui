// Package juicity serves Juicity over QUIC using the published Juicity protocol specification.
package juicity

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

type Settings struct {
	CongestionControl string `json:"congestionControl"`
}

func ParseSettings(raw string) (Settings, error) {
	var settings Settings
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			return Settings{}, fmt.Errorf("juicity: settings: %w", err)
		}
	}
	controller, err := tuic.NormalizeCongestionControl(settings.CongestionControl)
	if err != nil {
		return Settings{}, fmt.Errorf("juicity: unsupported congestion controller %q", settings.CongestionControl)
	}
	settings.CongestionControl = controller
	return settings, nil
}

func init() {
	tuic.RegisterDriver(model.Juicity, tuic.Driver{
		Fingerprint: func(inst tuic.Instance) string {
			settings, _ := ParseSettings(inst.Settings)
			return settings.CongestionControl + "|" + relaysrv.SecurityFingerprint(inst.StreamSettings)
		},
		NewServer: func(inst tuic.Instance, relay *tuic.SocksRelay) (tuic.RelayServer, error) {
			return NewServer(inst, relay)
		},
	})
}
