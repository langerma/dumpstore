//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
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
// A successful username change is covered by TestChangeUsername.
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

// TestChangeUsername renames the admin, proves every session ends and only
// the new name logs in, then renames it back (#235). If the API revert
// fails, the cleanup restores dumpstore.conf and restarts the service, so
// the VM never keeps unknown credentials.
func TestChangeUsername(t *testing.T) {
	const newUser = "itest-renamed"
	backupDumpstoreConf(t)
	rename := func(to string) (int, []byte) {
		return api(t, "PUT", "/api/v1/auth/username", map[string]string{
			"username": to, "current_password": adminPass,
		})
	}
	reverted := false
	t.Cleanup(func() {
		if reverted {
			return
		}
		if resp := postLogin(t, newUser, adminPass); resp.StatusCode == http.StatusFound {
			if status, _ := rename(adminUser); status == http.StatusOK {
				relogin(t, adminPass)
				return
			}
		}
		t.Errorf("reverting the username over the API failed; restoring dumpstore.conf and restarting dumpstore")
		vmExec(t, "cp -p /tmp/itest-dumpstore.conf \"$(ls "+confPaths+" 2>/dev/null | head -1)\"")
		restartDumpstore(t)
	})

	apiStatus(t, http.StatusBadRequest, "PUT", "/api/v1/auth/username", map[string]string{
		"username": "bad name!", "current_password": adminPass,
	})
	status, b := rename(newUser)
	if status != http.StatusOK {
		reverted = true // nothing changed
		t.Fatalf("rename: status %d, body: %s", status, truncate(b, 2000))
	}
	assertTasks(t, b)

	apiStatus(t, http.StatusUnauthorized, "GET", "/api/v1/auth/whoami", nil)
	if freshLogin(t, adminUser, adminPass) {
		t.Errorf("old username still logs in after the rename")
	}
	if !freshLogin(t, newUser, adminPass) {
		t.Fatalf("new username does not log in")
	}
	postLogin(t, newUser, adminPass) // sign the shared client in under the new name
	cfg := decode[struct {
		Username string `json:"username"`
	}](t, apiOK(t, "GET", "/api/v1/auth/config", nil))
	if cfg.Username != newUser {
		t.Errorf("auth config username = %q, want %q", cfg.Username, newUser)
	}

	if status, b := rename(adminUser); status != http.StatusOK {
		t.Fatalf("rename back: status %d, body: %s", status, truncate(b, 2000))
	}
	reverted = true
	relogin(t, adminPass)
	apiOK(t, "GET", "/api/v1/auth/whoami", nil)
}

// TestLogout: logging out ends the session on the server, not just the
// cookie in the browser — the old cookie no longer works (#235). A separate
// client is used so the suite's shared session survives.
func TestLogout(t *testing.T) {
	c := newClient(t)
	u, _ := url.Parse(baseURL)
	var session *http.Cookie
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == "dumpstore_session" {
			session = ck
		}
	}
	if session == nil {
		t.Fatalf("no session cookie after login")
	}
	whoami := func(ck *http.Cookie) int {
		req, _ := http.NewRequest("GET", baseURL+"/api/v1/auth/whoami", nil)
		req.AddCookie(ck)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if s := whoami(session); s != http.StatusOK {
		t.Fatalf("whoami before logout: %d", s)
	}

	noRedirect := *c
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirect.Post(baseURL+"/auth/logout", "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("logout: status %d, Location %q; want 302 -> /login", resp.StatusCode, resp.Header.Get("Location"))
	}
	if s := whoami(session); s != http.StatusUnauthorized {
		t.Fatalf("old session cookie after logout: %d, want 401", s)
	}
	apiOK(t, "GET", "/api/v1/auth/whoami", nil) // the shared session is unaffected
}

// TestRemoteUserTrust: trusted_proxies covers only the forwarding headers;
// X-Remote-User from such an address is ignored unless remote_user_proxies
// lists it too (#336). The lists are read at startup, so each case rewrites
// dumpstore.conf and restarts. Every address is listed, so the test's own
// requests count as coming from the proxy whatever the VM sees as their
// source.
func TestRemoteUserTrust(t *testing.T) {
	// Cleanups run last-in first-out: the file is restored, then the service
	// restarts on it.
	t.Cleanup(func() { restartDumpstore(t) })
	backupDumpstoreConf(t)

	everyone := []string{"0.0.0.0/0", "::/0"}
	for _, c := range []struct {
		name       string
		remoteUser []string
		want       int
	}{
		{"trusted_proxies only", nil, http.StatusUnauthorized},
		{"remote_user_proxies set", everyone, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			conf := decode[map[string]any](t, []byte(vmExec(t, "cat \"$(ls "+confPaths+" 2>/dev/null | head -1)\"")))
			conf["trusted_proxies"] = everyone
			conf["remote_user_proxies"] = c.remoteUser
			b, err := json.Marshal(conf)
			if err != nil {
				t.Fatal(err)
			}
			vmExec(t, "cat > \"$(ls "+confPaths+" 2>/dev/null | head -1)\" <<'EOF'\n"+string(b)+"\nEOF")
			restartDumpstore(t)

			req, _ := http.NewRequest("GET", baseURL+"/api/v1/auth/whoami", nil)
			req.Header.Set("X-Remote-User", "itest-sso")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != c.want {
				t.Fatalf("whoami with X-Remote-User: status %d, want %d: %s", resp.StatusCode, c.want, body)
			}
			if c.want == http.StatusOK && !strings.Contains(string(body), "itest-sso") {
				t.Errorf("whoami = %s, want the X-Remote-User name", body)
			}
		})
	}
}

// confPaths are the places dumpstore.conf can be, for `ls … | head -1`.
const confPaths = "/etc/dumpstore/dumpstore.conf /usr/local/etc/dumpstore/dumpstore.conf"

// restartDumpstore restarts the service, waits until it answers again and
// signs the shared client in again (a restart ends every session).
func restartDumpstore(t *testing.T) {
	t.Helper()
	vmExec(t, "if command -v systemctl >/dev/null; then systemctl restart dumpstore; "+
		"else service dumpstore restart >/dev/null 2>&1 </dev/null; fi")
	waitFor(t, "dumpstore back after the restart", time.Minute, func() bool {
		resp, err := http.Get(baseURL + "/login")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	relogin(t, adminPass)
}

// backupDumpstoreConf copies dumpstore.conf aside and restores it
// byte-for-byte when the test ends, so config-writing endpoints (password,
// username) cannot leave the VM configured differently for the next deploy.
// The running process keeps its in-memory copy until restarted; the file is
// what the next start reads.
func backupDumpstoreConf(t *testing.T) {
	t.Helper()
	const backup = "/tmp/itest-dumpstore.conf"
	conf := "$(ls " + confPaths + " 2>/dev/null | head -1)"
	vmExec(t, "c="+conf+"; [ -n \"$c\" ] && cp -p \"$c\" "+backup)
	t.Cleanup(func() {
		if out, err := vmExecErr("c=" + conf + "; mv " + backup + " \"$c\""); err != nil {
			t.Errorf("restoring dumpstore.conf failed — fix the VM by hand: %v\n%s", err, out)
		}
	})
}
