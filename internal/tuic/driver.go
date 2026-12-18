package tuic

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// RelayServer is a native listener the manager supervises; TUIC's own Server is one.
type RelayServer interface {
	Start() error
	Close() error
	IsRunning() bool
	UpdateRuntimeSettings(tag, congestionControl, logLevel string)
	UpdateUsers(clients []TuicClientSettings)
	HasClient(email string) bool
	GetActiveEmails(window time.Duration) []string
	CollectClientTraffic() []ClientTrafficDelta
	CollectAllTraffic() (int64, int64, []ClientTrafficDelta)
	AddTestTraffic(email string, up, down int64) bool
}

// Driver serves one native relay protocol other than TUIC through the shared manager.
type Driver struct {
	// ValidateClients adds protocol rules on top of the shared unique-UUID check.
	ValidateClients func(clients []TuicClientSettings) error
	// Fingerprint covers every setting whose change needs a fresh listener.
	Fingerprint func(inst Instance) string
	NewServer   func(inst Instance, relay *SocksRelay) (RelayServer, error)
}

var (
	driversMu sync.RWMutex
	drivers   = map[model.Protocol]Driver{}
)

func RegisterDriver(protocol model.Protocol, driver Driver) {
	driversMu.Lock()
	defer driversMu.Unlock()
	drivers[protocol] = driver
}

func driverFor(protocol model.Protocol) (Driver, bool) {
	driversMu.RLock()
	defer driversMu.RUnlock()
	driver, ok := drivers[protocol]
	return driver, ok
}

// ValidateClients applies the shared identity rules, then the protocol's own.
func (inst Instance) ValidateClients() error {
	if err := ValidateClients(inst.Clients); err != nil {
		return err
	}
	if driver, ok := driverFor(inst.Protocol); ok && driver.ValidateClients != nil {
		return driver.ValidateClients(inst.Clients)
	}
	return nil
}

func driverInstanceFromInbound(ib *model.Inbound, includeDisabled bool) (Instance, bool) {
	if _, ok := driverFor(ib.Protocol); !ok {
		return Instance{}, false
	}
	var parsed struct {
		LogLevel string `json:"log_level"`
		Clients  []struct {
			TrafficID int    `json:"traffic_id"`
			UUID      string `json:"uuid"`
			ID        string `json:"id"`
			Password  string `json:"password"`
			Email     string `json:"email"`
			Enable    *bool  `json:"enable"`
		} `json:"clients"`
	}
	if ib.Settings != "" {
		if err := json.Unmarshal([]byte(ib.Settings), &parsed); err != nil {
			return Instance{}, false
		}
	}
	clients := make([]TuicClientSettings, 0, len(parsed.Clients))
	for _, c := range parsed.Clients {
		if !includeDisabled && c.Enable != nil && !*c.Enable {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(c.UUID))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(c.ID))
		}
		if id == "" || c.Password == "" {
			continue
		}
		clients = append(clients, TuicClientSettings{TrafficID: c.TrafficID, UUID: id, Password: c.Password, Email: c.Email})
	}
	logLevel := parsed.LogLevel
	if logLevel == "" {
		logLevel = "info"
	}
	return Instance{
		Id:             ib.Id,
		Protocol:       ib.Protocol,
		Tag:            ib.Tag,
		Listen:         ib.Listen,
		Port:           ib.Port,
		LogLevel:       logLevel,
		Settings:       ib.Settings,
		StreamSettings: ib.StreamSettings,
		Clients:        clients,
	}, true
}
