package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCrossOriginGuard covers #219: a cross-site or same-site browser write
// is refused (403, JSON body) before auth, whatever credentials it carries;
// same-origin writes, safe methods and non-browser clients pass.
func TestCrossOriginGuard(t *testing.T) {
	h := CrossOriginGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, c := range []struct {
		name, method string
		headers      map[string]string
		want         int
	}{
		{"same-origin write", "POST", map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusNoContent},
		{"cross-site write", "POST", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"same-site sibling app", "DELETE", map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{"cross-site read", "GET", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusNoContent},
		{"old browser, foreign Origin", "PUT", map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
		{"old browser, own Origin", "PUT", map[string]string{"Origin": "http://nas.example"}, http.StatusNoContent},
		{"curl / scripts (no headers)", "POST", nil, http.StatusNoContent},
	} {
		r := httptest.NewRequest(c.method, "http://nas.example/api/v1/groups", strings.NewReader("{}"))
		for k, v := range c.headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
		if w.Code == http.StatusForbidden && !strings.Contains(w.Body.String(), `"error":"cross-origin request refused"`) {
			t.Errorf("%s: body %q, want the JSON error", c.name, w.Body.String())
		}
	}
}
