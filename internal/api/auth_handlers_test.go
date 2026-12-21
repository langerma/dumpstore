package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"dumpstore/internal/auth"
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
	cfg := &auth.Config{Username: "admin", PasswordHash: hash}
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
