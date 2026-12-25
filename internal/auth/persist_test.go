package auth

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func writeConf(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "dumpstore.conf")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestPersistWritesWholeFile covers #227 — Persist writes every field — and
// #190: a config from before built-in TLS was removed still loads, its
// tls_*/acme_* keys are reported, and the next write drops them.
func TestPersistWritesWholeFile(t *testing.T) {
	old := `{"username":"admin","password_hash":"h","trusted_proxies":["10.0.0.0/8"],` +
		`"tls_enabled":true,"tls_cert_path":"/etc/dumpstore/tls/cert.pem","tls_key_path":"/etc/dumpstore/tls/key.pem",` +
		`"acme_enabled":true,"acme_email":"a@example.org","acme_domain":"nas.example.org"}`
	if got := removedTLSKeys([]byte(old)); len(got) != 6 {
		t.Fatalf("removedTLSKeys = %v, want all six tls_/acme_ keys", got)
	}
	p := writeConf(t, old)
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatalf("a config with removed TLS keys must still load: %v", err)
	}
	if err := cfg.Persist(p, func(c *Config) { c.Username = "root2" }); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if keys := removedTLSKeys(raw); len(keys) != 0 {
		t.Fatalf("removed keys survived the write: %v\n%s", keys, raw)
	}
	got, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Username != "root2" || got.PasswordHash != "h" || got.TrustedProxies[0] != "10.0.0.0/8" {
		t.Fatalf("reloaded %+v", got.Fields)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", fi.Mode().Perm())
	}
}

// TestPersistConcurrent covers #227: concurrent changes to different keys
// are serialised, so none is lost and the file matches memory.
func TestPersistConcurrent(t *testing.T) {
	p := writeConf(t, `{"username":"admin","password_hash":"h0"}`)
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = cfg.Persist(p, func(c *Config) {
				if i%2 == 0 {
					c.Username = fmt.Sprintf("user%d", i)
				} else {
					c.PasswordHash = fmt.Sprintf("hash%d", i)
				}
			})
		}()
	}
	wg.Wait()
	got, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.View(func(c *Config) {
		if got.Username != c.Username || got.PasswordHash != c.PasswordHash {
			t.Fatalf("file %+v differs from memory %+v", got.Fields, c.Fields)
		}
		if c.Username == "admin" || c.PasswordHash == "h0" {
			t.Fatalf("a change was lost: %+v", c.Fields)
		}
	})
}

// TestPersistRollsBack: if the file can't be written, memory keeps the old
// values, so the running process never disagrees with the disk.
func TestPersistRollsBack(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Fields: Fields{Username: "admin", PasswordHash: "old"}}
	if err := cfg.Persist(filepath.Join(blocker, "dumpstore.conf"), func(c *Config) { c.PasswordHash = "new" }); err == nil {
		t.Fatal("Persist succeeded into a path below a file")
	}
	cfg.View(func(c *Config) {
		if c.PasswordHash != "old" {
			t.Fatalf("PasswordHash = %q after a failed write, want old", c.PasswordHash)
		}
	})
}

// TestUnprotectedPathsEmptyKept: an explicit [] means "no unprotected
// paths" (require auth for /metrics too) and survives load and save; only
// a missing key gets the /metrics default (#227).
func TestUnprotectedPathsEmptyKept(t *testing.T) {
	cfg, err := LoadConfig(writeConf(t, `{"username":"admin"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.UnprotectedPaths) != 1 || cfg.UnprotectedPaths[0] != "/metrics" {
		t.Fatalf("missing key: %v, want the /metrics default", cfg.UnprotectedPaths)
	}

	p := writeConf(t, `{"username":"admin","unprotected_paths":[]}`)
	cfg, err = LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UnprotectedPaths == nil || len(cfg.UnprotectedPaths) != 0 {
		t.Fatalf("explicit []: %v, want empty", cfg.UnprotectedPaths)
	}
	if err := cfg.Persist(p, func(c *Config) { c.Username = "root2" }); err != nil {
		t.Fatal(err)
	}
	if again, _ := LoadConfig(p); len(again.UnprotectedPaths) != 0 {
		t.Fatalf("[] lost on save: %v", again.UnprotectedPaths)
	}
}

// TestProxyWarnings: trusted_proxies without remote_user_proxies warns, so a
// setup that relied on X-Remote-User notices the split (#336); an explicit
// list, [] included, is a decision and stays silent, also after a save.
func TestProxyWarnings(t *testing.T) {
	for _, c := range []struct {
		name, conf string
		want       []string // substrings, one per warning
	}{
		{"no proxy", `{}`, nil},
		{"empty trusted_proxies", `{"trusted_proxies":[]}`, nil},
		{"trusted_proxies only", `{"trusted_proxies":["10.0.0.0/8"]}`, []string{"remote_user_proxies"}},
		{"opted out", `{"trusted_proxies":["10.0.0.0/8"],"remote_user_proxies":[]}`, nil},
		{"opted in", `{"trusted_proxies":["10.0.0.0/8"],"remote_user_proxies":["10.0.0.0/8"]}`, nil},
		{"not a CIDR", `{"remote_user_proxies":["10.0.0.5"]}`, []string{`"10.0.0.5" is not a CIDR`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := writeConf(t, c.conf)
			for _, step := range []string{"loaded", "saved and reloaded"} {
				cfg, err := LoadConfig(p)
				if err != nil {
					t.Fatal(err)
				}
				got := proxyWarnings(cfg)
				if len(got) != len(c.want) {
					t.Fatalf("%s: warnings %q, want %d", step, got, len(c.want))
				}
				for i, w := range c.want {
					if !strings.Contains(got[i], w) {
						t.Errorf("%s: warning %q does not mention %q", step, got[i], w)
					}
				}
				if err := SaveConfig(p, cfg); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
