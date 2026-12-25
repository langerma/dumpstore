package auth

import (
	"encoding/json"
	"net/http"
)

// CrossOriginGuard rejects cross-origin state-changing browser requests
// (#219). SameSite=Strict on the session cookie only covers that cookie:
// with remote_user_proxies the proxy usually authenticates with HTTP Basic or an
// SSO cookie the browser attaches to cross-site requests, and a sibling app
// on another port or subdomain is same-site, so the Strict cookie goes along.
// Either way any page the admin visits could drive the API — and the API
// runs as root.
//
// It is net/http's CrossOriginProtection: POST, PUT, PATCH and DELETE from
// a browser are refused unless Sec-Fetch-Site says same-origin (or, in
// browsers older than 2023 that don't send it, Origin matches Host). Safe
// methods pass, and so do requests with neither header — curl, scripts and
// other non-browser clients, which can't be made to send someone else's
// credentials. Behind a reverse proxy Sec-Fetch-Site is computed by the
// browser from the page and request URLs, so a rewritten Host header
// doesn't matter. Refusals get the API's usual JSON error body.
func CrossOriginGuard(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "cross-origin request refused"})
	}))
	return cop.Handler(next)
}
