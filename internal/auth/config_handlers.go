package auth

import (
	"encoding/json"
	"net/http"
)

// handleAuthConfig returns non-sensitive config: username and session TTL.
func handleAuthConfig(cfg *Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var resp AuthConfigResponse
		cfg.View(func(c *Config) {
			resp = AuthConfigResponse{Username: c.Username, SessionTTL: c.SessionTTL.String()}
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}
