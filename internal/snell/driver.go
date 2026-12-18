// Package snell serves Snell v4/v5 inbounds in-process, with one PSK per panel client.
// Ported from mihomo (GPL-3.0), commit 52edebd "feat: add snell version 4/5 outbound and inbound".
package snell

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
)

const (
	Version4       = 4
	Version5       = 5
	DefaultVersion = Version4

	ObfsNone = ""
	ObfsHTTP = "http"
	ObfsTLS  = "tls"
	// The server ignores the host; this is what mihomo's client sends when none is set.
	DefaultObfsHost = "bing.com"
)

// ErrSharedPassword rejects a client list in which the PSK no longer identifies one client.
var ErrSharedPassword = errors.New("snell: two clients share one password")

// Settings is the protocol part of a Snell inbound's settings JSON, defaults applied.
type Settings struct {
	Version  int
	Obfs     string
	ObfsHost string
	UDP      bool
}

func ParseSettings(raw string) (Settings, error) {
	var parsed struct {
		Version  int    `json:"version"`
		Obfs     string `json:"obfs"`
		ObfsHost string `json:"obfsHost"`
		UDP      *bool  `json:"udp"`
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return Settings{}, fmt.Errorf("snell: settings: %w", err)
		}
	}
	settings := Settings{
		Version:  parsed.Version,
		Obfs:     strings.ToLower(strings.TrimSpace(parsed.Obfs)),
		ObfsHost: strings.TrimSpace(parsed.ObfsHost),
		UDP:      parsed.UDP == nil || *parsed.UDP,
	}
	if settings.Version == 0 {
		settings.Version = DefaultVersion
	}
	if settings.Version != Version4 && settings.Version != Version5 {
		return Settings{}, fmt.Errorf("snell: version %d is not supported, use 4 or 5", settings.Version)
	}
	switch settings.Obfs {
	case ObfsNone:
		settings.ObfsHost = ""
	case ObfsHTTP, ObfsTLS:
		if settings.ObfsHost == "" {
			settings.ObfsHost = DefaultObfsHost
		}
	default:
		return Settings{}, fmt.Errorf("snell: obfs %q is not supported, use http or tls", settings.Obfs)
	}
	return settings, nil
}

func init() {
	tuic.RegisterDriver(model.Snell, tuic.Driver{
		ValidateClients: ValidateClients,
		Fingerprint:     fingerprint,
		NewServer: func(inst tuic.Instance, relay *tuic.SocksRelay) (tuic.RelayServer, error) {
			return NewServer(inst, relay)
		},
	})
}

// ValidateClients rejects a shared password: the PSK alone identifies the client.
func ValidateClients(clients []tuic.TuicClientSettings) error {
	seen := make(map[string]struct{}, len(clients))
	for _, client := range clients {
		if _, duplicate := seen[client.Password]; duplicate {
			return ErrSharedPassword
		}
		seen[client.Password] = struct{}{}
	}
	return nil
}

// fingerprint leaves out ObfsHost: only clients send it, so a new one needs no fresh listener.
func fingerprint(inst tuic.Instance) string {
	settings, err := ParseSettings(inst.Settings)
	if err != nil {
		return "invalid"
	}
	return fmt.Sprintf("%d|%s|%t", settings.Version, settings.Obfs, settings.UDP)
}
