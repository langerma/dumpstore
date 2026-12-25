package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Duration is a time.Duration that marshals/unmarshals as a human-readable string
// (e.g. "24h", "30m") in JSON.
type Duration struct{ time.Duration }

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.String())
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	d.Duration = v
	return nil
}

// Config holds all authentication configuration persisted to disk.
//
// One Config is shared by internal/auth (login, session identity) and
// internal/api (password and username changes), so every access to the
// fields that change at runtime — Username and PasswordHash — goes through
// View or Update (#270). SessionTTL, TrustedProxies, RemoteUserProxies
// and UnprotectedPaths are fixed after load and read directly.
type Config struct {
	mu sync.RWMutex
	Fields
}

// Fields are the persisted settings. They're embedded in Config, so
// cfg.Username etc. and the JSON names are unchanged; Persist copies them
// to roll back a failed write.
type Fields struct {
	Username     string   `json:"username"`
	PasswordHash string   `json:"password_hash"`
	SessionTTL   Duration `json:"session_ttl"`
	// TrustedProxies are CIDRs whose X-Forwarded-For and X-Forwarded-Proto
	// are believed. They grant no identity.
	TrustedProxies []string `json:"trusted_proxies"`
	// RemoteUserProxies are CIDRs whose X-Remote-User is accepted as the
	// logged-in user: full access without a password (#336). Empty by default
	// and independent of TrustedProxies.
	RemoteUserProxies []string `json:"remote_user_proxies"`
	UnprotectedPaths  []string `json:"unprotected_paths"`
}

// View calls fn with the config read-locked. fn must not retain c.
func (c *Config) View(fn func(c *Config)) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	fn(c)
}

// Update calls fn with the config write-locked.
func (c *Config) Update(fn func(c *Config)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn(c)
}

// Persist applies mutate and writes the whole file to path, all under the
// write lock, so concurrent changes are serialised and the file always
// matches memory (#227). dumpstore.conf used to be patched key by key by
// three playbooks plus Go, with no shared lock, so concurrent changes could
// lose one another. If the write fails, the previous values are restored.
func (c *Config) Persist(path string, mutate func(c *Config)) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	prev := c.Fields
	mutate(c)
	if err := SaveConfig(path, c); err != nil {
		c.Fields = prev
		return err
	}
	return nil
}

// defaults fills zero-value fields with sensible defaults.
func (c *Config) defaults() {
	if c.Username == "" {
		c.Username = "admin"
	}
	if c.SessionTTL.Duration == 0 {
		c.SessionTTL = Duration{24 * time.Hour}
	}
	// nil means "not set": an explicit [] requires auth everywhere,
	// including /metrics (#227 — it used to be replaced by the default).
	if c.UnprotectedPaths == nil {
		c.UnprotectedPaths = []string{"/metrics"}
	}
}

// LoadConfig reads the config file at path. If the file does not exist, a
// default Config is returned (no error). Other I/O errors are returned.
func LoadConfig(path string) (*Config, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		cfg := &Config{}
		cfg.defaults()
		return cfg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()

	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if keys := removedTLSKeys(raw); len(keys) > 0 {
		slog.Warn("built-in TLS was removed (#190): these dumpstore.conf settings are ignored and dropped at the next settings change; put a reverse proxy in front for HTTPS",
			"keys", strings.Join(keys, " "))
	}
	for _, w := range proxyWarnings(&cfg) {
		slog.Warn(w)
	}
	cfg.defaults()
	return &cfg, nil
}

// proxyWarnings returns the startup warnings for the proxy settings: entries
// that aren't CIDRs, which are ignored, and trusted_proxies without
// remote_user_proxies. Before #336 trusted_proxies also enabled X-Remote-User,
// so a setup that relied on it falls back to dumpstore's own login. An
// explicit remote_user_proxies ([] included) means the admin decided.
func proxyWarnings(cfg *Config) []string {
	var warnings []string
	for _, l := range []struct {
		key   string
		cidrs []string
	}{
		{"trusted_proxies", cfg.TrustedProxies},
		{"remote_user_proxies", cfg.RemoteUserProxies},
	} {
		for _, cidr := range l.cidrs {
			if _, _, err := net.ParseCIDR(cidr); err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: %q is not a CIDR (a single address needs /32 or /128) and is ignored", l.key, cidr))
			}
		}
	}
	if len(cfg.TrustedProxies) > 0 && cfg.RemoteUserProxies == nil {
		warnings = append(warnings, "trusted_proxies no longer enables X-Remote-User (#336): if your proxy logs users in, add its CIDR to remote_user_proxies in dumpstore.conf; if it doesn't, set remote_user_proxies to [] to silence this warning")
	}
	return warnings
}

// removedTLSKeys returns the TLS and ACME settings of the built-in TLS that
// #190 removed, if the config file still has them. Unknown keys are ignored
// when decoding; these get a warning so the admin knows HTTPS is gone.
func removedTLSKeys(raw []byte) []string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	var keys []string
	for _, k := range []string{"tls_enabled", "tls_cert_path", "tls_key_path", "acme_enabled", "acme_email", "acme_domain"} {
		if _, ok := m[k]; ok {
			keys = append(keys, k)
		}
	}
	return keys
}

// SaveConfig writes cfg to path atomically (temp file + rename).
// The directory is created with mode 0700 if it does not exist.
// The file is written with mode 0600.
func SaveConfig(path string, cfg *Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}

	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("encode config: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}
