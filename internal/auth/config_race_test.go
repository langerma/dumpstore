package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConfigConcurrentAccess covers #270: internal/api changes the username
// and password hash while every authenticated request reads the username and
// every login reads both. Run under -race (make ci does): before Config
// carried its own lock, these reads raced with the writes.
func TestConfigConcurrentAccess(t *testing.T) {
	hash, err := HashPassword([]byte("pw"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Fields: Fields{Username: "admin", PasswordHash: hash}}
	store := NewSessionStore(time.Hour)
	session := store.Create()
	m := NewMiddleware(cfg, store)
	login := handleLogin(cfg, store, NewRateLimiter(nil))
	authCfg := handleAuthConfig(cfg)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() { // the api side: username and password changes
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			cfg.Update(func(c *Config) {
				c.Username = []string{"admin", "root2"}[i%2]
				c.PasswordHash = hash
			})
		}
	}()
	for range 20 {
		r := httptest.NewRequest("GET", "/api/v1/auth/whoami", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
		if _, ok := m.Identity(r); !ok {
			t.Fatal("valid session not recognised")
		}
		authCfg(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/auth/config", nil))
	}
	// One login reads both fields (and runs argon2, so keep it to one).
	lr := httptest.NewRequest("POST", "/auth/login", strings.NewReader(url.Values{"username": {"admin"}, "password": {"pw"}}.Encode()))
	lr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	login(httptest.NewRecorder(), lr)
	close(stop)
	wg.Wait()
}

// TestLoginPageHidesUsername covers #220: the login form no longer hands the
// admin username to unauthenticated visitors.
func TestLoginPageHidesUsername(t *testing.T) {
	cfg := &Config{Fields: Fields{Username: "secret-admin-name"}}
	w := httptest.NewRecorder()
	handleLoginPage(cfg, NewSessionStore(time.Hour))(w, httptest.NewRequest("GET", "/login", nil))
	if strings.Contains(w.Body.String(), "secret-admin-name") {
		t.Fatal("login page contains the admin username")
	}
	if !strings.Contains(w.Body.String(), `name="username"`) {
		t.Fatal("login page lost its username field")
	}
}
