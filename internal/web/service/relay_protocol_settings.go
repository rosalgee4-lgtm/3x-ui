package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/anytls"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/juicity"
	"github.com/mhsanaei/3x-ui/v3/internal/relaysrv"
	// Linked for its driver registration; the inbound has no settings of its own to check.
	_ "github.com/mhsanaei/3x-ui/v3/internal/naive"
	"github.com/mhsanaei/3x-ui/v3/internal/snell"
)

// relayTransportSecurity lists what each native relay protocol can run over; the first is its default.
var relayTransportSecurity = map[model.Protocol][]string{
	model.AnyTLS:  {"tls", "reality"},
	model.Naive:   {"tls"},
	model.Juicity: {"tls"},
	model.Snell:   {"none"},
}

// validateRelayProtocolSettings refuses a save the native listener could never start from
// and stores protocol defaults the share links depend on.
func validateRelayProtocolSettings(inbound *model.Inbound) error {
	if inbound == nil {
		return nil
	}
	allowed, ok := relayTransportSecurity[inbound.Protocol]
	if !ok {
		return nil
	}
	security, err := streamSecurityKind(inbound.StreamSettings)
	if err != nil {
		return fmt.Errorf("invalid %s stream settings: %w", inbound.Protocol, err)
	}
	if !containsString(allowed, security) {
		return fmt.Errorf("%s inbounds support security %s, not %q", inbound.Protocol, strings.Join(allowed, " or "), security)
	}
	// Settings the listener cannot build would stop a working inbound after the save;
	// a disabled draft may still be incomplete, as with Xray's own TLS check.
	if inbound.Enable {
		if err := relaysrv.CheckTLS(inbound.StreamSettings); err != nil {
			return err
		}
		if err := relaysrv.CheckReality(inbound.StreamSettings); err != nil {
			return err
		}
	}
	switch inbound.Protocol {
	case model.AnyTLS:
		settings, err := anytls.ParseSettings(inbound.Settings)
		if err != nil {
			return err
		}
		return anytls.ParsePaddingScheme(settings.PaddingScheme)
	case model.Juicity:
		settings, err := juicity.ParseSettings(inbound.Settings)
		if err != nil {
			return err
		}
		return storeSettingsDefaults(inbound, map[string]any{"congestionControl": settings.CongestionControl})
	case model.Snell:
		settings, err := snell.ParseSettings(inbound.Settings)
		if err != nil {
			return err
		}
		return storeSettingsDefaults(inbound, map[string]any{
			"version": settings.Version, "obfs": settings.Obfs, "obfsHost": settings.ObfsHost, "udp": settings.UDP,
		})
	}
	return nil
}

// storeSettingsDefaults writes the effective values back so links and the listener read the same ones.
func storeSettingsDefaults(inbound *model.Inbound, effective map[string]any) error {
	stored := map[string]json.RawMessage{}
	if strings.TrimSpace(inbound.Settings) != "" {
		if err := json.Unmarshal([]byte(inbound.Settings), &stored); err != nil {
			return fmt.Errorf("invalid %s settings: %w", inbound.Protocol, err)
		}
	}
	if stored == nil {
		return fmt.Errorf("invalid %s settings: expected a JSON object", inbound.Protocol)
	}
	for key, value := range effective {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		stored[key] = encoded
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	inbound.Settings = string(encoded)
	return nil
}

func streamSecurityKind(streamSettings string) (string, error) {
	var stream struct {
		Security string `json:"security"`
	}
	if strings.TrimSpace(streamSettings) != "" {
		if err := json.Unmarshal([]byte(streamSettings), &stream); err != nil {
			return "", err
		}
	}
	if stream.Security == "" {
		return "none", nil
	}
	return strings.ToLower(stream.Security), nil
}
