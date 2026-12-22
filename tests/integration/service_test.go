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

// TestServices drives the service-control endpoint on Samba: disable,
// enable and restart, then the original enablement is restored. Disable
// runs first so enable has something to change: Ubuntu's package already
// enables smbd, so an enable-only test passed without doing anything
// (#235). Disable doesn't stop the daemon on either OS.
//
// After the enable, the service manager must still track the running
// smbd and a restart must work. On Ubuntu a plain enable broke both when
// systemd had run since samba was installed — every fresh CI VM (#306) —
// so the playbook stops smbd for the enable. stop is not exercised: it
// would leave the shared VM without a daemon for the rest of the suite.
func TestServices(t *testing.T) {
	skipUnlessVMTool(t, "smbd")
	get := func(name string) service { return getService(t, name) }
	const toggled = "samba"

	// Start from a running Samba. A fresh FreeBSD VM has it installed but
	// neither enabled nor running, and rc.d only starts enabled services.
	ensureServiceEnabled(t, toggled)
	if !get(toggled).Active {
		assertTasks(t, apiOK(t, "POST", v1("/services/%s/start", toggled), nil))
	}
	assertTasks(t, apiOK(t, "POST", v1("/services/%s/disable", toggled), nil))
	if s := get(toggled); s.Enabled || !s.Active {
		t.Fatalf("%s after disable: %+v, want disabled and still running", toggled, s)
	}
	// Enable before the restart: FreeBSD's rc.d only restarts enabled
	// services, and a restart of a disabled one is reported as the failure
	// it is (#229).
	assertTasks(t, apiOK(t, "POST", v1("/services/%s/enable", toggled), nil))
	if s := get(toggled); !s.Enabled {
		t.Fatalf("%s after enable: %+v, want enabled", toggled, s)
	}
	if s := get(toggled); !s.Active {
		t.Fatalf("%s after enable: %+v, want still running and tracked by the service manager", toggled, s)
	}
	assertTasks(t, apiOK(t, "POST", v1("/services/%s/restart", toggled), nil))
	if s := get(toggled); !s.Active || s.State != "active" {
		t.Fatalf("%s after restart: %+v, want active", toggled, s)
	}

	apiStatus(t, http.StatusNotFound, "POST", "/api/v1/services/itest-nope/restart", nil)
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/services/samba/explode", nil)
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/services/Bad_Name/restart", nil)
}

// getService returns one entry of GET /api/v1/services.
func getService(t *testing.T, name string) service {
	t.Helper()
	for _, s := range decode[[]service](t, apiOK(t, "GET", "/api/v1/services", nil)) {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("%s not in /api/v1/services", name)
	return service{}
}

// ensureServiceEnabled enables a service for the test and restores its
// original enablement afterwards. Tests must not rely on an earlier test
// having left a service enabled: a fresh FreeBSD VM has samba_server
// disabled in rc.conf, and rc.d won't start a disabled service.
func ensureServiceEnabled(t *testing.T, name string) {
	t.Helper()
	if getService(t, name).Enabled {
		return
	}
	assertTasks(t, apiOK(t, "POST", v1("/services/%s/enable", name), nil))
	t.Cleanup(func() { _, _ = api(t, "POST", v1("/services/%s/disable", name), nil) })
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
