package auth

import (
	"crypto/subtle"
	"encoding/json"
	"html"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/langerma/dumpstore/internal/apispec"
)

const sessionCookieName = "dumpstore_session"

// WhoamiResponse is the GET /api/v1/auth/whoami response.
type WhoamiResponse struct {
	User string `json:"user"`
}

// AuthConfigResponse is the GET /api/v1/auth/config response.
type AuthConfigResponse struct {
	Username   string `json:"username"`
	SessionTTL string `json:"session_ttl" doc:"Go duration string, e.g. 24h0m0s"`
}

// loginForm is the POST /auth/login form body.
type loginForm struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginPageParams struct {
	Error string `query:"error" doc:"Message to show above the form"`
}

// RegisterRoutes registers the login/logout and auth config endpoints, with
// their OpenAPI metadata (#181).
func RegisterRoutes(reg *apispec.Registry, cfg *Config, store *SessionStore, rl *RateLimiter) {
	reg.Handle(apispec.Route{
		Method: "GET", Path: "/login", Group: "auth", Name: "loginPage",
		Summary: "HTML login form", Params: reflect.TypeFor[loginPageParams](),
		ResponseType: apispec.HTML, Public: true, Internal: true,
		Handler: handleLoginPage(cfg, store),
	})
	reg.Handle(apispec.Route{
		Method: "POST", Path: "/auth/login", Group: "auth", Name: "login",
		Summary:     "Log in and receive a session cookie",
		Description: "Browser form login: redirects to / on success (setting the dumpstore_session cookie) or back to /login?error=… on failure. Rate-limited per client IP: after 10 failed attempts in 60 s, a client sending Accept: application/json gets 429 with Retry-After; a browser is redirected to /login?error=….",
		Request:     reflect.TypeFor[loginForm](), RequestType: apispec.Form,
		Status: http.StatusFound, Errors: []int{http.StatusTooManyRequests}, Public: true,
		Handler: handleLogin(cfg, store, rl),
	})
	reg.Handle(apispec.Route{
		Method: "POST", Path: "/auth/logout", Group: "auth", Name: "logout",
		Summary: "Log out (clears the session) and redirect to /login",
		Status:  http.StatusFound, Public: true,
		Handler: handleLogout(store, rl.trusted),
	})
	reg.Handle(apispec.Route{
		Method: "GET", Path: "/api/v1/auth/whoami", Group: "auth", Name: "whoami",
		Summary: "The authenticated user", Response: reflect.TypeFor[WhoamiResponse](),
		Handler: handleWhoami(NewMiddleware(cfg, store)),
	})
	reg.Handle(apispec.Route{
		Method: "GET", Path: "/api/v1/auth/config", Group: "auth", Name: "config",
		Summary: "Admin username and session lifetime", Response: reflect.TypeFor[AuthConfigResponse](),
		Handler: handleAuthConfig(cfg),
	})
}

// handleLoginPage serves a self-contained HTML login form.
// Authenticated users are redirected straight to the app.
func handleLoginPage(cfg *Config, store *SessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookieName); err == nil && store.Valid(c.Value) {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		errMsg := r.URL.Query().Get("error")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(loginPage(errMsg)))
	}
}

// handleLogin validates credentials, sets the session cookie, and redirects.
func handleLogin(cfg *Config, store *SessionStore, rl *RateLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if retryAfter, ok := rl.Allow(r); !ok {
			tooManyAttempts(w, r, retryAfter)
			return
		}

		username := r.FormValue("username")
		password := r.FormValue("password")

		var wantUser, hash string
		cfg.View(func(c *Config) { wantUser, hash = c.Username, c.PasswordHash })
		// Check the password even when the username is wrong, and compare
		// the username in constant time: a wrong username must not answer
		// faster than a wrong password, or timing reveals the admin username
		// that the login form no longer pre-fills (#220).
		userOK := subtle.ConstantTimeCompare([]byte(username), []byte(wantUser)) == 1
		passOK := hash != "" && VerifyPassword(hash, []byte(password)) == nil
		valid := userOK && passOK

		if !valid {
			http.Redirect(w, r, "/login?error=Invalid+username+or+password.", http.StatusFound)
			return
		}

		rl.Reset(r)
		token := store.Create()
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    token,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   int(cfg.SessionTTL.Seconds()),
			Secure:   rl.trusted.isHTTPS(r), // HTTPS at a trusted proxy (#280, #190)
		})
		http.Redirect(w, r, "/", http.StatusFound)
	}
}

// tooManyAttempts answers a rate-limited login: 429 with Retry-After for
// API clients (Accept: application/json), a redirect back to the form with
// the message for browsers.
func tooManyAttempts(w http.ResponseWriter, r *http.Request, retryAfter time.Duration) {
	if !strings.Contains(r.Header.Get("Accept"), "application/json") {
		http.Redirect(w, r, "/login?error=Too+many+attempts.+Try+again+later.", http.StatusFound)
		return
	}
	secs := int(math.Ceil(retryAfter.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "too many failed login attempts; try again later"})
}

// handleLogout invalidates the session and clears the cookie.
func handleLogout(store *SessionStore, trusted trustedProxies) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookieName); err == nil {
			store.Delete(c.Value)
		}
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
			Secure:   trusted.isHTTPS(r),
		})
		http.Redirect(w, r, "/login", http.StatusFound)
	}
}

// handleWhoami returns the authenticated username (used by the frontend to
// populate the header badge).
func handleWhoami(m *Middleware) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := m.Identity(r)
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(WhoamiResponse{User: user})
	}
}

// loginPage returns a self-contained HTML login page.
func loginPage(errMsg string) string {
	errHTML := ""
	if errMsg != "" {
		errHTML = `<p class="login-error">` + html.EscapeString(errMsg) + `</p>`
	}
	return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>dumpstore — login</title>
<style>
*,*::before,*::after{box-sizing:border-box;margin:0;padding:0}
:root{
  --bg:#0f1117;--surface:#1a1d27;--surface2:#22263a;--border:#2e3347;
  --accent:#4f9cf9;--text:#e2e8f0;--text-muted:#8892a4;--red:#f87171;
  --radius:8px;--font:'SF Mono','Fira Code','Cascadia Code',monospace;
}
body{background:var(--bg);color:var(--text);font-family:var(--font);
  display:flex;align-items:center;justify-content:center;min-height:100vh;}
.card{background:var(--surface);border:1px solid var(--border);
  border-radius:var(--radius);padding:2rem;width:100%;max-width:380px;}
.login-logo{height:32px;width:auto;display:block;margin:0 auto 1.75rem;}
label{display:block;font-size:12px;color:var(--text-muted);margin-bottom:1rem;}
label span{display:block;margin-bottom:4px;}
input{display:block;width:100%;background:var(--surface2);border:1px solid var(--border);
  border-radius:6px;color:var(--text);padding:7px 10px;font-family:var(--font);
  font-size:13px;outline:none;}
input:focus{border-color:var(--accent);}
button{display:block;width:100%;background:var(--accent);border:none;color:#000;
  padding:8px 14px;border-radius:var(--radius);cursor:pointer;font-family:var(--font);
  font-size:13px;font-weight:600;margin-top:1.25rem;transition:opacity .15s;}
button:hover{opacity:.85;}
.login-error{color:var(--red);font-size:12px;margin-bottom:1rem;
  background:rgba(248,113,113,.1);border:1px solid rgba(248,113,113,.3);
  border-radius:6px;padding:8px 10px;}
</style>
</head>
<body>
<div class="card">
  <img src="/images/dumpstore-blue-dark-lockup.svg" alt="dumpstore" class="login-logo">
  ` + errHTML + `
  <form method="POST" action="/auth/login">
    <label><span>Username</span>
      <input type="text" name="username" autocomplete="username" required autofocus>
    </label>
    <label><span>Password</span>
      <input type="password" name="password" autocomplete="current-password" required>
    </label>
    <button type="submit">Sign in</button>
  </form>
</div>
</body>
</html>`
}
