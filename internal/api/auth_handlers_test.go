package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/langerma/dumpstore/internal/auth"
)

// TestCredentialChangesNeedCurrentPassword covers #271: renaming the admin
// needed no password, so a stolen or abandoned session could lock the real
// admin out. Both changes now fail with 401 before anything runs — no
// playbook (the Handler has no runner; reaching it would panic), no config
// change, no session dropped.
func TestCredentialChangesNeedCurrentPassword(t *testing.T) {
	hash, err := auth.HashPassword([]byte("right"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &auth.Config{Fields: auth.Fields{Username: "admin", PasswordHash: hash}}
	store := auth.NewSessionStore(time.Hour)
	session := store.Create()
	h := &Handler{authCfg: cfg, authStore: store}

	for _, pw := range []string{"", "wrong"} {
		_, err := h.changeUsername(context.Background(), struct {
			Body ChangeUsernameRequest `body:""`
		}{Body: ChangeUsernameRequest{Username: "mallory", CurrentPassword: pw}})
		assertStatus(t, err, http.StatusUnauthorized)

		_, err = h.changePassword(context.Background(), struct {
			Body ChangePasswordRequest `body:""`
		}{Body: ChangePasswordRequest{CurrentPassword: pw, NewPassword: "new"}})
		assertStatus(t, err, http.StatusUnauthorized)
	}
	cfg.View(func(c *auth.Config) {
		if c.Username != "admin" || c.PasswordHash != hash {
			t.Errorf("config changed by refused requests: %q", c.Username)
		}
	})
	if !store.Valid(session) {
		t.Error("refused request dropped a session")
	}
}

func assertStatus(t *testing.T, err error, want int) {
	t.Helper()
	var he *httpError
	if !errors.As(err, &he) || he.code != want {
		t.Fatalf("err = %v, want HTTP %d", err, want)
	}
}

// TestCredentialChangesPersist covers #227: password and username changes
// are written to dumpstore.conf by Go, whole and under the config lock —
// no playbook — and the running config and the file agree afterwards.
func TestCredentialChangesPersist(t *testing.T) {
	hash, err := auth.HashPassword([]byte("right"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "dumpstore.conf")
	cfg := &auth.Config{Fields: auth.Fields{Username: "admin", PasswordHash: hash}}
	h := &Handler{authCfg: cfg, authStore: auth.NewSessionStore(time.Hour), configPath: path}

	res, err := h.changePassword(context.Background(), struct {
		Body ChangePasswordRequest `body:""`
	}{Body: ChangePasswordRequest{CurrentPassword: "right", NewPassword: "next"}})
	if err != nil || len(res.Tasks) != 1 || res.Tasks[0].Status != "changed" {
		t.Fatalf("changePassword: %v %+v", err, res)
	}
	if _, err := h.changeUsername(context.Background(), struct {
		Body ChangeUsernameRequest `body:""`
	}{Body: ChangeUsernameRequest{Username: "storage-admin", CurrentPassword: "next"}}); err != nil {
		t.Fatalf("changeUsername: %v", err)
	}

	onDisk, err := auth.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.Username != "storage-admin" || auth.VerifyPassword(onDisk.PasswordHash, []byte("next")) != nil {
		t.Fatalf("file has username %q and a hash that doesn't match the new password", onDisk.Username)
	}
}
