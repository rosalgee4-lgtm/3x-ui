package tuic

import (
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
)

var (
	ErrUserNotFound    = errors.New("tuic: user not found")
	ErrAuthFailed      = errors.New("tuic: authentication failed")
	ErrInvalidTLSState = errors.New("tuic: TLS connection state not available")
)

// One credential's limits across all its connections: each UDP relay holds a host port, so
// a per-connection cap alone lets one client take the host's whole ephemeral range.
const (
	maxUserSessions  = 32
	maxUserUdpRelays = 512
)

// User represents a configured TUIC client for authentication and billing.
type User struct {
	TrafficID int
	UUID      [16]byte
	UUIDStr   string
	Password  string
	Email     string
	Traffic   *UserTraffic
	sessions  atomic.Int64
	// udpRelays counts the open UDP relays over all the client's connections.
	udpRelays atomic.Int64
}

type UserTraffic struct {
	BytesUp   atomic.Int64
	BytesDown atomic.Int64
}

// UserRegistry is a thread-safe registry of TUIC users for an inbound.
type UserRegistry struct {
	mu      sync.RWMutex
	users   map[[16]byte]*User
	retired map[*User]struct{}
}

// NewUserRegistry creates an empty UserRegistry.
func NewUserRegistry() *UserRegistry {
	return &UserRegistry{
		users:   make(map[[16]byte]*User),
		retired: make(map[*User]struct{}),
	}
}

func (ur *UserRegistry) hasClient(email string) bool {
	ur.mu.RLock()
	defer ur.mu.RUnlock()
	for _, user := range ur.users {
		if user.Email == email {
			return true
		}
	}
	return false
}

// HasClient reports whether a live registration carries the email.
func (ur *UserRegistry) HasClient(email string) bool { return ur.hasClient(email) }

// Snapshot returns the current registrations for a driver to index its own way.
func (ur *UserRegistry) Snapshot() []*User {
	ur.mu.RLock()
	defer ur.mu.RUnlock()
	users := make([]*User, 0, len(ur.users))
	for _, user := range ur.users {
		users = append(users, user)
	}
	return users
}

// BeginSession counts one live connection against limit; zero or less means no cap.
func (u *User) BeginSession(limit int64) bool {
	for {
		current := u.sessions.Load()
		if limit > 0 && current >= limit {
			return false
		}
		if u.sessions.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func (u *User) EndSession() { u.sessions.Add(-1) }

// BeginUDPRelay counts one open UDP relay against the client's cap over all its connections.
func (u *User) BeginUDPRelay() bool {
	if u.udpRelays.Add(1) > maxUserUdpRelays {
		u.udpRelays.Add(-1)
		return false
	}
	return true
}

func (u *User) EndUDPRelay() { u.udpRelays.Add(-1) }

// SetUsers updates the user list atomically in memory, preserving counters and
// pointer stability for active sessions. It returns any users removed from the registry.
func (ur *UserRegistry) SetUsers(clients []TuicClientSettings) (revoked []*User) {
	ur.mu.Lock()
	defer ur.mu.Unlock()

	newMap := make(map[[16]byte]*User, len(clients))
	for _, c := range clients {
		parsed, err := uuid.Parse(c.UUID)
		if err != nil {
			continue
		}
		if existing, ok := ur.users[parsed]; ok && existing.Password == c.Password && existing.Email == c.Email && existing.TrafficID == c.TrafficID {
			newMap[parsed] = existing
		} else if ok {
			ur.retired[existing] = struct{}{}
			revoked = append(revoked, existing)
			newMap[parsed] = newUser(parsed, c)
		} else {
			newMap[parsed] = newUser(parsed, c)
		}
	}
	for id, oldUser := range ur.users {
		if _, ok := newMap[id]; !ok {
			revoked = append(revoked, oldUser)
			ur.retired[oldUser] = struct{}{}
		}
	}
	ur.users = newMap
	return revoked
}

func newUser(id [16]byte, c TuicClientSettings) *User {
	return &User{
		TrafficID: c.TrafficID, UUID: id, UUIDStr: uuid.UUID(id).String(), Password: c.Password, Email: c.Email,
		Traffic: &UserTraffic{},
	}
}

// AddTestTraffic adds traffic counters to a user by email for testing purposes.
func (ur *UserRegistry) AddTestTraffic(email string, up, down int64) bool {
	ur.mu.RLock()
	defer ur.mu.RUnlock()
	for _, u := range ur.users {
		if u.Email == email {
			u.Traffic.BytesUp.Add(up)
			u.Traffic.BytesDown.Add(down)
			return true
		}
	}
	return false
}

// ClientTrafficDelta represents the traffic delta for a user.
type ClientTrafficDelta struct {
	TrafficID int
	Email     string
	UUID      string
	InboundID int
	Up        int64
	Down      int64
}

// CollectTrafficDeltas drains and returns byte deltas for all users since the last call.
func (ur *UserRegistry) CollectTrafficDeltas() []ClientTrafficDelta {
	ur.mu.Lock()
	defer ur.mu.Unlock()

	var deltas []ClientTrafficDelta
	collect := func(u *User, retired bool) {
		// Read before the swap: a session ending in between would add bytes nobody collects.
		drained := u.sessions.Load() == 0
		up := u.Traffic.BytesUp.Swap(0)
		down := u.Traffic.BytesDown.Swap(0)
		if up > 0 || down > 0 {
			deltas = append(deltas, ClientTrafficDelta{
				TrafficID: u.TrafficID,
				Email:     u.Email,
				UUID:      u.UUIDStr,
				Up:        up,
				Down:      down,
			})
		}
		if retired && drained {
			delete(ur.retired, u)
		}
	}
	for _, u := range ur.users {
		collect(u, false)
	}
	for u := range ur.retired {
		collect(u, true)
	}
	return deltas
}

func (ur *UserRegistry) sessionEnded(user *User) {
	if user != nil {
		user.sessions.Add(-1)
	}
}

// Authenticate verifies the client's token using RFC 5705 Keying Material Exporter.
// According to TUIC v5 specification:
// - label: client UUID
// - context: raw password
// - length: 32 bytes
func (ur *UserRegistry) Authenticate(cs *tls.ConnectionState, rawUUID [16]byte, token [32]byte) (*User, error) {
	return ur.authenticate(cs, rawUUID, token, nil)
}

// AuthenticateAndRegister holds the registry read lock through connection
// registration, making successful authentication atomic with user revocation.
func (ur *UserRegistry) AuthenticateAndRegister(cs *tls.ConnectionState, rawUUID [16]byte, token [32]byte, register func(*User) bool) (*User, error) {
	return ur.authenticate(cs, rawUUID, token, register)
}

func (ur *UserRegistry) authenticate(cs *tls.ConnectionState, rawUUID [16]byte, token [32]byte, register func(*User) bool) (*User, error) {
	if cs == nil {
		return nil, ErrInvalidTLSState
	}

	ur.mu.RLock()
	defer ur.mu.RUnlock()
	user, exists := ur.users[rawUUID]

	if !exists {
		return nil, ErrUserNotFound
	}
	if !cs.HandshakeComplete {
		return nil, ErrInvalidTLSState
	}

	// Try with raw 16-byte UUID as label
	expectedToken, err := cs.ExportKeyingMaterial(string(rawUUID[:]), []byte(user.Password), 32)
	if err == nil && subtle.ConstantTimeCompare(token[:], expectedToken) == 1 {
		if register != nil && !register(user) {
			return nil, ErrUserNotFound
		}
		return user, nil
	}

	// Fallback to formatted 36-char string representation of UUID as label
	expectedTokenStr, errStr := cs.ExportKeyingMaterial(user.UUIDStr, []byte(user.Password), 32)
	if errStr == nil && subtle.ConstantTimeCompare(token[:], expectedTokenStr) == 1 {
		if register != nil && !register(user) {
			return nil, ErrUserNotFound
		}
		return user, nil
	}

	if err != nil && errStr != nil {
		return nil, fmt.Errorf("%w: export keying material: %w", ErrAuthFailed, err)
	}

	return nil, ErrAuthFailed
}

func ValidateClients(clients []TuicClientSettings) error {
	seen := make(map[uuid.UUID]bool, len(clients))
	for _, client := range clients {
		id, err := uuid.Parse(client.UUID)
		if err != nil {
			return errors.New("tuic: invalid client UUID")
		}
		if seen[id] {
			return errors.New("tuic: duplicate client UUID")
		}
		seen[id] = true
	}
	return nil
}
