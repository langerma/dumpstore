package auth

import (
	"fmt"
	"os"
	"path/filepath"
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

// TestPersistWritesWholeFile covers #227: ACME settings used to stay in
// memory only (renewal broke after a restart); Persist writes every field.
func TestPersistWritesWholeFile(t *testing.T) {
	p := writeConf(t, `{"username":"admin","password_hash":"h","trusted_proxies":["10.0.0.0/8"]}`)
	cfg, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Persist(p, func(c *Config) {
		c.ACMEEnabled, c.ACMEEmail, c.ACMEDomain = true, "a@example.org", "nas.example.org"
	}); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ACMEEnabled || got.ACMEDomain != "nas.example.org" || got.PasswordHash != "h" || got.TrustedProxies[0] != "10.0.0.0/8" {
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
				switch i % 3 {
				case 0:
					c.Username = fmt.Sprintf("user%d", i)
				case 1:
					c.PasswordHash = fmt.Sprintf("hash%d", i)
				default:
					c.TLSCertPath = fmt.Sprintf("/cert%d", i)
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
		if got.Username != c.Username || got.PasswordHash != c.PasswordHash || got.TLSCertPath != c.TLSCertPath {
			t.Fatalf("file %+v differs from memory %+v", got.Fields, c.Fields)
		}
		if c.Username == "admin" || c.PasswordHash == "h0" || c.TLSCertPath == "" {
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
