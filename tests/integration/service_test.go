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

	// Enable first: FreeBSD's rc.d only restarts enabled services, and a
	// restart of a disabled one is now reported as the failure it is (#229).
	assertTasks(t, apiOK(t, "POST", "/api/v1/services/samba/enable", nil))
	if s := samba(); !s.Enabled {
		t.Fatalf("samba after enable: %+v, want enabled", s)
	}
	assertTasks(t, apiOK(t, "POST", "/api/v1/services/samba/restart", nil))
	if s := samba(); !s.Active || s.State != "active" {
		t.Fatalf("samba after restart: %+v, want active", s)
	}

	apiStatus(t, http.StatusNotFound, "POST", "/api/v1/services/itest-nope/restart", nil)
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/services/samba/explode", nil)
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/services/Bad_Name/restart", nil)
}

// TestServicesFreeBSDDisabled covers #229: rc.d refuses `start`/`stop` for
// a service not enabled in rc.conf — and exits 0 doing so, so a start used
// to be reported as successful while nothing ran. Stopping a disabled
// service now works (onestop, also when it isn't running); starting one
// fails with rc.d's own "Cannot 'start' …" message. ctld is used: nothing
// else in the suite needs it running. Its state is restored afterwards.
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
	if code != http.StatusInternalServerError || !strings.Contains(string(b), "Cannot 'start' ctld") {
		t.Fatalf("start of a disabled service: %d %s, want rc.d's Cannot 'start' message", code, truncate(b, 500))
	}
	if s := iscsi(); s.Active {
		t.Fatalf("ctld running after a refused start: %+v", s)
	}
}
