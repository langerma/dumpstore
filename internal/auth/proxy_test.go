package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func proxyReq(remote string, headers map[string]string) *http.Request {
	r := httptest.NewRequest("POST", "/auth/login", nil)
	r.RemoteAddr = remote
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// TestClientIP covers #280: behind a trusted proxy the client comes from
// X-Forwarded-For — the rightmost hop that isn't a trusted proxy, so a
// client can't pick its own address by sending the header itself.
func TestClientIP(t *testing.T) {
	tp := parseTrustedProxies([]string{"10.0.0.0/8"})
	for _, c := range []struct {
		name, remote, xff, want string
	}{
		{"direct client", "192.0.2.7:5000", "", "192.0.2.7"},
		{"untrusted peer's header ignored", "192.0.2.7:5000", "198.51.100.1", "192.0.2.7"},
		{"proxy, one hop", "10.0.0.2:5000", "198.51.100.1", "198.51.100.1"},
		{"forged leftmost ignored", "10.0.0.2:5000", "1.2.3.4, 198.51.100.1", "198.51.100.1"},
		{"proxy chain", "10.0.0.2:5000", "198.51.100.1, 10.0.0.9", "198.51.100.1"},
		{"hop with port", "10.0.0.2:5000", "198.51.100.1:4711", "198.51.100.1"},
		{"garbage stops the walk", "10.0.0.2:5000", "198.51.100.1, junk", "10.0.0.2"},
		{"proxy without header", "10.0.0.2:5000", "", "10.0.0.2"},
	} {
		h := map[string]string{}
		if c.xff != "" {
			h["X-Forwarded-For"] = c.xff
		}
		if got := tp.clientIP(proxyReq(c.remote, h)).String(); got != c.want {
			t.Errorf("%s: clientIP = %s, want %s", c.name, got, c.want)
		}
	}
}

func TestIsHTTPS(t *testing.T) {
	tp := parseTrustedProxies([]string{"10.0.0.0/8"})
	for _, c := range []struct {
		remote, proto string
		want          bool
	}{
		{"10.0.0.2:5000", "https", true},
		{"10.0.0.2:5000", "HTTPS, http", true},
		{"10.0.0.2:5000", "http", false},
		{"10.0.0.2:5000", "", false},
		{"192.0.2.7:5000", "https", false}, // untrusted peer
	} {
		if got := tp.isHTTPS(proxyReq(c.remote, map[string]string{"X-Forwarded-Proto": c.proto})); got != c.want {
			t.Errorf("isHTTPS(%s, %q) = %v, want %v", c.remote, c.proto, got, c.want)
		}
	}
}

// TestRateLimitBehindProxy covers #280: behind a trusted proxy every client
// used to share the proxy's bucket, so one attacker locked out every login.
// Each forwarded client now gets its own; IPv6 clients share their /64.
func TestRateLimitBehindProxy(t *testing.T) {
	rl := NewRateLimiter([]string{"10.0.0.0/8"})
	via := func(client string) *http.Request {
		return proxyReq("10.0.0.2:5000", map[string]string{"X-Forwarded-For": client})
	}
	for range loginRateLimit {
		rl.Allow(via("198.51.100.1"))
	}
	if _, ok := rl.Allow(via("198.51.100.1")); ok {
		t.Fatal("attacker not limited")
	}
	if _, ok := rl.Allow(via("198.51.100.2")); !ok {
		t.Fatal("another client behind the same proxy is locked out")
	}

	for range loginRateLimit {
		rl.Allow(via("2001:db8:1:2::1"))
	}
	if _, ok := rl.Allow(via("2001:db8:1:2::ffff")); ok {
		t.Fatal("rotating within the same /64 escapes the limit")
	}
	if _, ok := rl.Allow(via("2001:db8:1:3::1")); !ok {
		t.Fatal("a different /64 is locked out")
	}
}

// TestLoginSecureCookieBehindProxy covers #280: with TLS terminated at a
// trusted proxy the session cookie used to go out without Secure.
func TestLoginSecureCookieBehindProxy(t *testing.T) {
	hash, err := HashPassword([]byte("pw"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Fields: Fields{Username: "admin", PasswordHash: hash, TrustedProxies: []string{"10.0.0.0/8"}}}
	login := handleLogin(cfg, NewSessionStore(time.Hour), NewRateLimiter(cfg.TrustedProxies))
	for _, c := range []struct {
		remote, proto string
		want          bool
	}{
		{"10.0.0.2:5000", "https", true},
		{"192.0.2.7:5000", "https", false}, // header from an untrusted peer
	} {
		r := httptest.NewRequest("POST", "/auth/login", strings.NewReader(url.Values{"username": {"admin"}, "password": {"pw"}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("X-Forwarded-Proto", c.proto)
		r.RemoteAddr = c.remote
		w := httptest.NewRecorder()
		login(w, r)
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Secure != c.want {
			t.Errorf("%s: cookies %+v, want one with Secure=%v", c.remote, cookies, c.want)
		}
	}
}
