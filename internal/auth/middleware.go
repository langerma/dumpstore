package auth

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
)

// Middleware guards all routes, allowing through only:
//   - paths listed in Config.UnprotectedPaths (prefix match)
//   - requests bearing a valid session cookie
//   - requests with X-Remote-User header from a trusted proxy CIDR
type Middleware struct {
	cfg          *Config
	store        *SessionStore
	trustedCIDRs []*net.IPNet
}

// NewMiddleware parses TrustedProxies CIDRs from cfg and returns a Middleware.
// Invalid CIDR strings are silently skipped (they were validated at startup).
func NewMiddleware(cfg *Config, store *SessionStore) *Middleware {
	m := &Middleware{cfg: cfg, store: store}
	for _, cidr := range cfg.TrustedProxies {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err == nil {
			m.trustedCIDRs = append(m.trustedCIDRs, ipNet)
		}
	}
	return m
}

// Wrap returns an http.Handler that enforces authentication before delegating
// to next.
func (m *Middleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 0. Refuse "." and ".." segments in the decoded path (#269). Browsers
		// and HTTP clients resolve literal dot segments before sending, so only
		// crafted requests carry them, typically percent-encoded
		// ("/metrics/..%2fapp.js"). The allowlist below matches the decoded
		// path, which still starts with "/metrics/", while the mux routes on
		// the escaped path to the file server, which resolves the dots and
		// would serve static/ without a session.
		if hasDotSegment(r.URL.Path) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid request path"})
			return
		}

		// 1. Unprotected paths — let through immediately.
		for _, p := range m.cfg.UnprotectedPaths {
			if r.URL.Path == p || strings.HasPrefix(r.URL.Path, p+"/") {
				next.ServeHTTP(w, r)
				return
			}
		}

		// 2. The login page, auth endpoints, and static images are always accessible.
		if r.URL.Path == "/login" ||
			strings.HasPrefix(r.URL.Path, "/auth/") ||
			strings.HasPrefix(r.URL.Path, "/images/") {
			next.ServeHTTP(w, r)
			return
		}

		// 3./4. Trusted-proxy X-Remote-User or a valid session cookie.
		if _, ok := m.Identity(r); ok {
			next.ServeHTTP(w, r)
			return
		}

		// 5. Not authenticated — API clients get 401 JSON; browsers get a redirect.
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.Contains(r.Header.Get("Accept"), "application/json") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		http.Redirect(w, r, "/login", http.StatusFound)
	})
}

// hasDotSegment reports whether p has a "." or ".." path segment. Dots inside
// a segment ("my.data", "..data") are not segments and pass.
func hasDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// Identity returns the authenticated user of r: the X-Remote-User header
// when the request comes from a trusted proxy CIDR, otherwise the admin user
// for a valid session cookie. ok is false for an unauthenticated request.
// X-Remote-User from any other address is ignored (#195) — this is the one
// place that decides who a request is.
func (m *Middleware) Identity(r *http.Request) (user string, ok bool) {
	if u := r.Header.Get("X-Remote-User"); u != "" && m.isTrustedProxy(r) {
		return u, true
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && m.store.Valid(c.Value) {
		m.cfg.View(func(c *Config) { user = c.Username })
		return user, true
	}
	return "", false
}

// isTrustedProxy reports whether the request's remote IP is in a configured
// trusted proxy CIDR.
func (m *Middleware) isTrustedProxy(r *http.Request) bool {
	if len(m.trustedCIDRs) == 0 {
		return false
	}
	ipStr := extractIP(r.RemoteAddr)
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	for _, cidr := range m.trustedCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}
