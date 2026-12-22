package auth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestWrapRejectsEncodedDotSegments: the allowlist is matched on the decoded
// path, but the mux routes on the escaped one, so "/metrics/..%2fapp.js"
// used to pass as a /metrics request and reach the file server, which cleans
// the decoded path to "/app.js" and served static/ without a session (#269).
// The handler chain mirrors main.go: auth middleware → ServeMux → FileServer.
func TestWrapRejectsEncodedDotSegments(t *testing.T) {
	static := t.TempDir()
	for name, body := range map[string]string{
		"index.html":      "INDEX",
		"app.js":          "APPJS",
		"js/utils.js":     "UTILS",
		"images/logo.svg": "LOGO",
	} {
		p := filepath.Join(static, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/datasets/{name}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "DATASET "+r.PathValue("name"))
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "METRICS")
	})
	mux.Handle("/", http.FileServer(http.Dir(static)))

	cfg := &Config{Fields: Fields{Username: "admin", UnprotectedPaths: []string{"/metrics"}}}
	store := NewSessionStore(time.Hour)
	session := store.Create()
	h := NewMiddleware(cfg, store).Wrap(mux)

	do := func(target string, withSession bool) (int, string) {
		r := httptest.NewRequest("GET", target, nil)
		if withSession {
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}

	// Encoded dot segments are refused, with or without a session.
	for _, target := range []string{
		"/metrics/..%2fapp.js",
		"/metrics/..%2F",
		"/metrics/%2e%2e/app.js",
		"/metrics/%2e%2e%2fapp.js",
		"/images/..%2f..%2fapp.js",
		"/auth/..%2fapp.js",
		"/metrics/.%2f..%2fapp.js",
	} {
		for _, withSession := range []bool{false, true} {
			if code, body := do(target, withSession); code != http.StatusBadRequest {
				t.Errorf("GET %s (session=%v): status %d, body %q; want 400", target, withSession, code, body)
			}
		}
	}

	// Everything legitimate keeps working.
	for _, c := range []struct {
		target      string
		withSession bool
		wantCode    int
		wantBody    string
	}{
		{"/metrics", false, http.StatusOK, "METRICS"},
		{"/images/logo.svg", false, http.StatusOK, "LOGO"},
		{"/app.js", false, http.StatusFound, ""}, // unauthenticated → /login
		{"/api/v1/datasets/tank", false, http.StatusUnauthorized, ""},
		{"/app.js", true, http.StatusOK, "APPJS"},
		{"/js/utils.js", true, http.StatusOK, "UTILS"},
		{"/", true, http.StatusOK, "INDEX"},
		{"/js/", true, http.StatusOK, ""}, // trailing slash: path.Clean would strip it
		// Dataset names travel percent-encoded as one segment (#181).
		{"/api/v1/datasets/tank%2Fdata", true, http.StatusOK, "DATASET tank/data"},
		{"/api/v1/datasets/tank%2Fdata%40snap", true, http.StatusOK, "DATASET tank/data@snap"},
		// Dots inside a name are not dot segments.
		{"/api/v1/datasets/tank%2Fmy.data", true, http.StatusOK, "DATASET tank/my.data"},
		{"/api/v1/datasets/tank%2F..data", true, http.StatusOK, "DATASET tank/..data"},
	} {
		code, body := do(c.target, c.withSession)
		if code != c.wantCode || (c.wantBody != "" && body != c.wantBody) {
			t.Errorf("GET %s (session=%v): status %d, body %q; want %d %q", c.target, c.withSession, code, body, c.wantCode, c.wantBody)
		}
	}
}
