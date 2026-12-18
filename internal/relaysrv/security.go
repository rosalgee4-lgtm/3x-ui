package relaysrv

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	goreality "github.com/xtls/reality"
	"github.com/xtls/xray-core/infra/conf"
	xrayreality "github.com/xtls/xray-core/transport/internet/reality"

	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const (
	SecurityNone    = "none"
	SecurityTLS     = "tls"
	SecurityReality = "reality"

	handshakeTimeout = 10 * time.Second
)

// Security is the transport layer an inbound's streamSettings asks for.
type Security struct {
	kind    string
	tls     *tls.Config
	reality *goreality.Config
}

type streamSecurity struct {
	Security    string `json:"security"`
	TLSSettings *struct {
		Certificates []certificateEntry `json:"certificates"`
		ALPN         []string           `json:"alpn"`
		MinVersion   string             `json:"minVersion"`
	} `json:"tlsSettings"`
	RealitySettings json.RawMessage `json:"realitySettings"`
}

type certificateEntry struct {
	CertificateFile string   `json:"certificateFile"`
	KeyFile         string   `json:"keyFile"`
	Certificate     []string `json:"certificate"`
	Key             []string `json:"key"`
	Usage           string   `json:"usage"`
}

// servesHandshakes is false for the CA-only entries Xray keeps for verifying or issuing.
func (entry certificateEntry) servesHandshakes() bool {
	return entry.Usage == "" || strings.EqualFold(entry.Usage, "encipherment")
}

func parseStreamSecurity(streamSettings string) (streamSecurity, error) {
	var stream streamSecurity
	if strings.TrimSpace(streamSettings) == "" {
		return stream, nil
	}
	if err := json.Unmarshal([]byte(streamSettings), &stream); err != nil {
		return stream, fmt.Errorf("stream settings: %w", err)
	}
	return stream, nil
}

// LoadSecurity builds the server side of streamSettings; alpn applies when the inbound names none.
func LoadSecurity(streamSettings string, alpn []string) (*Security, error) {
	stream, err := parseStreamSecurity(streamSettings)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(stream.Security) {
	case "", SecurityNone:
		return &Security{kind: SecurityNone}, nil
	case SecurityTLS:
		config, err := buildTLSConfig(stream, alpn)
		if err != nil {
			return nil, err
		}
		return &Security{kind: SecurityTLS, tls: config}, nil
	case SecurityReality:
		config, err := buildRealityConfig(stream.RealitySettings)
		if err != nil {
			return nil, err
		}
		return &Security{kind: SecurityReality, reality: config}, nil
	default:
		return nil, fmt.Errorf("unsupported security %q", stream.Security)
	}
}

func buildTLSConfig(stream streamSecurity, alpn []string) (*tls.Config, error) {
	if stream.TLSSettings == nil || len(stream.TLSSettings.Certificates) == 0 {
		return nil, errors.New("tls: no certificate configured")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: alpn}
	if len(stream.TLSSettings.ALPN) > 0 {
		config.NextProtos = stream.TLSSettings.ALPN
	}
	if stream.TLSSettings.MinVersion == "1.3" {
		config.MinVersion = tls.VersionTLS13
	}
	for index, entry := range stream.TLSSettings.Certificates {
		if !entry.servesHandshakes() {
			continue
		}
		certificate, key, err := entry.material()
		if err != nil {
			return nil, fmt.Errorf("tls: certificate %d: %w", index+1, err)
		}
		pair, err := tls.X509KeyPair(certificate, key)
		if err != nil {
			return nil, fmt.Errorf("tls: certificate %d: %w", index+1, err)
		}
		config.Certificates = append(config.Certificates, pair)
	}
	if len(config.Certificates) == 0 {
		return nil, errors.New("tls: no server certificate configured")
	}
	return config, nil
}

// material reads the PEM pair; a file path wins over inline lines, as in Xray.
func (entry certificateEntry) material() (certificate, key []byte, err error) {
	if certificate, err = readPEM(entry.CertificateFile, entry.Certificate); err != nil {
		return nil, nil, err
	}
	if key, err = readPEM(entry.KeyFile, entry.Key); err != nil {
		return nil, nil, err
	}
	return certificate, key, nil
}

func readPEM(path string, inline []string) ([]byte, error) {
	if path == "" {
		if len(inline) == 0 {
			return nil, errors.New("certificate or key is empty")
		}
		return []byte(strings.Join(inline, "\n")), nil
	}
	// Same resolution and bounds the save-time check uses, so a row it accepted loads here.
	return xray.ReadInboundTLSFile(path)
}

func buildRealityConfig(raw json.RawMessage) (config *goreality.Config, err error) {
	if len(raw) == 0 {
		return nil, errors.New("reality: settings missing")
	}
	var settings conf.REALITYConfig
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, errRealityInvalid
	}
	switch {
	case len(settings.Target) == 0 && len(settings.Dest) == 0:
		return nil, errors.New("reality: target is required")
	case settings.PrivateKey == "":
		return nil, errors.New("reality: private key is required")
	case len(settings.ServerNames) == 0:
		return nil, errors.New("reality: at least one server name is required")
	case settings.MasterKeyLog != "":
		return nil, errors.New("reality: masterKeyLog is not supported on this inbound")
	}
	// Upstream both panics on some malformed input and quotes key material in its errors.
	defer func() {
		if recovered := recover(); recovered != nil {
			config, err = nil, errRealityInvalid
		}
	}()
	built, err := settings.Build()
	if err != nil {
		return nil, errRealityInvalid
	}
	config = built.(*xrayreality.Config).GetREALITYConfig()
	config.DialContext = dialRealityTarget
	return config, nil
}

var errRealityInvalid = errors.New("reality: settings are invalid, check the target, private key, server names and short ids")

// CheckTLS refuses a TLS stream whose only entries are CA material Xray keeps for verifying
// or issuing: the native listener needs a pair it can present itself.
func CheckTLS(streamSettings string) error {
	stream, err := parseStreamSecurity(streamSettings)
	if err != nil {
		return err
	}
	if !strings.EqualFold(stream.Security, SecurityTLS) {
		return nil
	}
	if stream.TLSSettings != nil {
		for _, entry := range stream.TLSSettings.Certificates {
			if entry.servesHandshakes() {
				return nil
			}
		}
	}
	return errors.New("tls: this inbound needs a server certificate with usage encipherment")
}

// CheckReality validates REALITY server settings without dialling the target or touching files.
func CheckReality(streamSettings string) error {
	stream, err := parseStreamSecurity(streamSettings)
	if err != nil {
		return err
	}
	if !strings.EqualFold(stream.Security, SecurityReality) {
		return nil
	}
	_, err = buildRealityConfig(stream.RealitySettings)
	return err
}

const (
	realityDialTimeout = 10 * time.Second
	// A visitor proxied to the target may browse it, but a silent leg must not live forever.
	realityIdleTimeout = 5 * time.Minute
)

// dialRealityTarget bounds what reality.Server leaves open: it closes the target leg when
// ctx ends, since Server itself would wait on a target that never answers or closes.
func dialRealityTarget(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: realityDialTimeout}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	target := &realityTarget{Conn: conn}
	target.stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	return target, nil
}

type realityTarget struct {
	net.Conn
	stop func() bool
}

func (t *realityTarget) Read(p []byte) (int, error) {
	_ = t.Conn.SetReadDeadline(time.Now().Add(realityIdleTimeout))
	return t.Conn.Read(p)
}

func (t *realityTarget) Close() error {
	t.stop()
	return t.Conn.Close()
}

// CloseWrite keeps the half close reality.Server sends the target when a visitor finishes.
func (t *realityTarget) CloseWrite() error {
	if half, ok := t.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}

// Warm starts the REALITY probe of the target that Handshake waits for; call it once the
// listener is up, so a rejected configuration never reaches out.
func (s *Security) Warm() {
	if s.kind == SecurityReality {
		go goreality.DetectPostHandshakeRecordsLens(s.reality)
	}
}

func (s *Security) Kind() string { return s.kind }

// TLSConfig is the plain TLS configuration, for QUIC listeners that run their own handshake.
func (s *Security) TLSConfig() *tls.Config { return s.tls }

// Handshake upgrades an accepted connection; a REALITY visitor that is no client ends as an error.
func (s *Security) Handshake(ctx context.Context, conn net.Conn) (net.Conn, error) {
	switch s.kind {
	case SecurityTLS:
		_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
		secured := tls.Server(conn, s.tls)
		if err := secured.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		_ = conn.SetDeadline(time.Time{})
		return secured, nil
	case SecurityReality:
		// Server dials the target before reading anything, so a silent connection would hold
		// two sockets for the decoy's idle time; wait for the first byte of a ClientHello first.
		opened, err := awaitFirstByte(conn)
		if err != nil {
			return nil, err
		}
		// No deadline after that: a visitor that is not a client is proxied to the target while it stays.
		secured, err := goreality.Server(ctx, opened, s.reality)
		if err != nil {
			return nil, err
		}
		return secured, nil
	default:
		return conn, nil
	}
}

// SecurityFingerprint changes whenever the listener must reload: settings text or a renewed file.
func SecurityFingerprint(streamSettings string) string {
	hash := sha256.New()
	hash.Write([]byte(streamSettings))
	if stream, err := parseStreamSecurity(streamSettings); err == nil && stream.TLSSettings != nil {
		for _, entry := range stream.TLSSettings.Certificates {
			for _, path := range []string{entry.CertificateFile, entry.KeyFile} {
				if path == "" {
					continue
				}
				if content, err := xray.ReadInboundTLSFile(path); err == nil {
					hash.Write(content)
				}
			}
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// awaitFirstByte reads one byte under the handshake deadline and returns a conn that replays it.
func awaitFirstByte(conn net.Conn) (net.Conn, error) {
	_ = conn.SetReadDeadline(time.Now().Add(handshakeTimeout))
	var first [1]byte
	if _, err := io.ReadFull(conn, first[:]); err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Time{})
	return &replayConn{Conn: conn, pending: first[:]}, nil
}

// replayConn keeps CloseWrite visible: reality.Server type-asserts it on the conn it is given.
type replayConn struct {
	net.Conn
	pending []byte
}

func (c *replayConn) Read(p []byte) (int, error) {
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		c.pending = c.pending[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

func (c *replayConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}
