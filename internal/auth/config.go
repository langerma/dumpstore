package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
// internal/api (password, username and TLS changes), so every access to the
// fields that change at runtime — Username, PasswordHash and the TLS/ACME
// settings — goes through View or Update (#270). SessionTTL, TrustedProxies
// and UnprotectedPaths are fixed after load and read directly.
type Config struct {
	mu sync.RWMutex

	Username         string   `json:"username"`
	PasswordHash     string   `json:"password_hash"`
	SessionTTL       Duration `json:"session_ttl"`
	TrustedProxies   []string `json:"trusted_proxies"`
	UnprotectedPaths []string `json:"unprotected_paths"`

	// TLS configuration
	TLSEnabled  bool   `json:"tls_enabled"`
	TLSCertPath string `json:"tls_cert_path"`
	TLSKeyPath  string `json:"tls_key_path"`

	// ACME (Let's Encrypt via lego)
	ACMEEnabled bool   `json:"acme_enabled"`
	ACMEEmail   string `json:"acme_email"`
	ACMEDomain  string `json:"acme_domain"`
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

// defaults fills zero-value fields with sensible defaults.
func (c *Config) defaults() {
	if c.Username == "" {
		c.Username = "admin"
	}
	if c.SessionTTL.Duration == 0 {
		c.SessionTTL = Duration{24 * time.Hour}
	}
	if len(c.UnprotectedPaths) == 0 {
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

	var cfg Config
	if err := json.NewDecoder(f).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	cfg.defaults()
	return &cfg, nil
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
