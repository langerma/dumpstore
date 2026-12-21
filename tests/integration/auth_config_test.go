//go:build integration

package integration

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// freshLogin attempts a login on a new, cookie-less client and reports
// whether it succeeded — independent of the shared session.
func freshLogin(t *testing.T, user, pass string) bool {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.PostForm(baseURL+"/auth/login", url.Values{"username": {user}, "password": {pass}})
	if err != nil {
		t.Fatalf("POST /auth/login: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusFound && resp.Header.Get("Location") == "/"
}

// relogin signs the shared client in again. A credential change invalidates
// every session, the harness's own included (#271).
func relogin(t *testing.T, pass string) {
	t.Helper()
	if resp := postLogin(t, adminUser, pass); resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Fatalf("re-login as %s: status %d, Location %q", adminUser, resp.StatusCode, resp.Header.Get("Location"))
	}
}

// TestChangePassword changes the admin password, proves every session —
// the caller's included — is invalidated and only the new password logs in,
// then changes it back (#271).
// A successful change-username is deliberately not covered: a failure
// mid-test would strand the VM with unknown credentials. Its password
// requirement is covered by TestChangeUsernameNeedsPassword, which changes
// nothing.
func TestChangePassword(t *testing.T) {
	const newPass = "itest-new-password"
	backupDumpstoreConf(t)
	change := func(cur, next string) (int, []byte) {
		return api(t, "PUT", "/api/v1/auth/password", map[string]string{
			"current_password": cur, "new_password": next,
		})
	}
	reverted := false
	t.Cleanup(func() {
		// Prefer the API so the running process's in-memory hash is restored
		// too; the conf backup covers the next start if this fails. The
		// change killed the shared session, so sign in with the new password
		// first, and with the original one afterwards for the next tests.
		if !reverted {
			relogin(t, newPass)
			if status, b := change(newPass, adminPass); status != http.StatusOK {
				t.Errorf("reverting admin password failed (%d): %s", status, truncate(b, 500))
			}
			relogin(t, adminPass)
		}
	})

	apiStatus(t, http.StatusUnauthorized, "PUT", "/api/v1/auth/password", map[string]string{
		"current_password": "definitely-wrong", "new_password": newPass,
	})
	apiStatus(t, http.StatusBadRequest, "PUT", "/api/v1/auth/password", map[string]string{
		"current_password": adminPass, "new_password": "",
	})

	status, b := change(adminPass, newPass)
	if status != http.StatusOK {
		reverted = true // nothing changed, nothing to revert
		t.Fatalf("change-password: status %d, body: %s", status, truncate(b, 2000))
	}
	assertTasks(t, b)
	if out := vmExec(t, "cat /etc/dumpstore/dumpstore.conf 2>/dev/null || cat /usr/local/etc/dumpstore/dumpstore.conf"); !strings.Contains(out, `"$argon2id$`) {
		t.Errorf("stored hash is not argon2id")
	}

	// Every session issued under the old password is gone, the caller's too.
	apiStatus(t, http.StatusUnauthorized, "GET", "/api/v1/auth/whoami", nil)
	if freshLogin(t, adminUser, adminPass) {
		t.Errorf("old password still logs in after change")
	}
	if !freshLogin(t, adminUser, newPass) {
		t.Errorf("new password does not log in")
	}

	relogin(t, newPass)
	if status, b := change(newPass, adminPass); status != http.StatusOK {
		t.Fatalf("change back: status %d, body: %s", status, truncate(b, 2000))
	}
	reverted = true
	relogin(t, adminPass)
	apiOK(t, "GET", "/api/v1/auth/whoami", nil)
}

// TestChangeUsernameNeedsPassword: a session alone can't rename the admin
// and lock everyone out (#271). Both requests are refused before anything
// changes, so the session and the username survive.
func TestChangeUsernameNeedsPassword(t *testing.T) {
	for _, body := range []map[string]string{
		{"username": "itest-renamed"},
		{"username": "itest-renamed", "current_password": "definitely-wrong"},
	} {
		apiStatus(t, http.StatusUnauthorized, "PUT", "/api/v1/auth/username", body)
	}
	if !freshLogin(t, adminUser, adminPass) {
		t.Fatalf("admin login broken after refused username changes")
	}
	apiOK(t, "GET", "/api/v1/auth/whoami", nil)
}
