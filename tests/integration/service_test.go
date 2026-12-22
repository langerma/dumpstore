//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
)

type service struct {
	Name    string `json:"name"`
	Active  bool   `json:"active"`
	Enabled bool   `json:"enabled"`
	State   string `json:"state"`
}

// TestServices restarts and enables Samba through the service-control
// endpoint. stop/disable are deliberately not exercised — they would leave
// the shared VM without a running smbd for the rest of the suite.
func TestServices(t *testing.T) {
	skipUnlessVMTool(t, "smbd")
	samba := func() service {
		for _, s := range decode[[]service](t, apiOK(t, "GET", "/api/v1/services", nil)) {
			if s.Name == "samba" {
				return s
			}
		}
		t.Fatalf("samba not in /api/v1/services")
		return service{}
	}

	assertTasks(t, apiOK(t, "POST", "/api/v1/services/samba/restart", nil))
	if s := samba(); !s.Active || s.State != "active" {
		t.Fatalf("samba after restart: %+v, want active", s)
	}
	assertTasks(t, apiOK(t, "POST", "/api/v1/services/samba/enable", nil))
	if s := samba(); !s.Enabled {
		t.Fatalf("samba after enable: %+v, want enabled", s)
	}

	apiStatus(t, http.StatusNotFound, "POST", "/api/v1/services/itest-nope/restart", nil)
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/services/samba/explode", nil)
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/services/Bad_Name/restart", nil)
}

// TestServicesFreeBSDDisabled covers #229: rc.d refuses `start`/`stop` for
// a service not enabled in rc.conf, where Linux has no such rule. Stopping
// a disabled service now works (onestop, and a no-op when it isn't
// running); starting one is refused with a message saying to enable it,
// instead of rc.d's error. ctld is used: nothing else in the suite needs it
// running. Its state is restored afterwards.
func TestServicesFreeBSDDisabled(t *testing.T) {
	if out, _ := vmExecErr("uname -s"); strings.TrimSpace(out) != "FreeBSD" {
		t.Skip("rc.d enable rules are FreeBSD-only")
	}
	iscsi := func() service {
		for _, s := range decode[[]service](t, apiOK(t, "GET", "/api/v1/services", nil)) {
			if s.Name == "iscsi" {
				return s
			}
		}
		t.Fatalf("iscsi not in /api/v1/services")
		return service{}
	}
	before := iscsi()
	t.Cleanup(func() {
		switch {
		case before.Enabled:
			apiOK(t, "POST", "/api/v1/services/iscsi/enable", nil)
			if before.Active {
				apiOK(t, "POST", "/api/v1/services/iscsi/start", nil)
			}
		case before.Active:
			vmExec(t, "service ctld onestart")
		}
	})

	assertTasks(t, apiOK(t, "POST", "/api/v1/services/iscsi/disable", nil))
	// Twice: the second stop finds it already stopped and must still succeed.
	for range 2 {
		assertTasks(t, apiOK(t, "POST", "/api/v1/services/iscsi/stop", nil))
	}
	if s := iscsi(); s.Active {
		t.Fatalf("ctld still active after stop: %+v", s)
	}
	code, b := api(t, "POST", "/api/v1/services/iscsi/start", nil)
	if code != http.StatusInternalServerError || !strings.Contains(string(b), "disabled in rc.conf") {
		t.Fatalf("start of a disabled service: %d %s, want the enable-first message", code, truncate(b, 500))
	}
}
