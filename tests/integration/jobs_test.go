//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestJobCancel cancels a running background job through
// POST /api/v1/jobs/{id}/cancel (#235). The job is a snapshot send to a
// remote whose SSH connection never completes: root's ssh config points
// the host at `ProxyCommand sleep 60`, so ssh waits out its 15 s
// ConnectTimeout — long enough to cancel, with no network involved. After
// the cancel, the job is "cancelled" and none of its processes remain.
func TestJobCancel(t *testing.T) {
	const host = "itest-hang"
	vmExec(t, "mkdir -p /root/.ssh && touch /root/.ssh/config && cp -p /root/.ssh/config /root/.ssh/config.itest-bak && "+
		"printf 'Host "+host+"\\n  ProxyCommand sleep 60\\n' >> /root/.ssh/config")
	t.Cleanup(func() { _, _ = vmExecErr("mv /root/.ssh/config.itest-bak /root/.ssh/config") })

	ds := testPool + "/itest-jobcancel"
	createDataset(t, ds)
	apiOK(t, "POST", "/api/v1/snapshots", map[string]any{"dataset": ds, "snapname": "s1"})

	res := decode[struct {
		JobID string `json:"job_id"`
	}](t, apiStatus(t, http.StatusAccepted, "POST", v1("/snapshots/%s/send", ds+"@s1"), map[string]any{
		"target": "backup/itest-jobcancel", "remote": "itest@" + host,
	}))
	if j := decode[job](t, apiOK(t, "GET", v1("/jobs/%s", res.JobID), nil)); j.Status != "running" {
		t.Fatalf("job before cancel: %+v, want running", j)
	}

	apiStatus(t, http.StatusNoContent, "POST", v1("/jobs/%s/cancel", res.JobID), nil)
	if j := waitJob(t, res.JobID, 30*time.Second); j.Status != "cancelled" {
		t.Fatalf("job after cancel: %+v, want cancelled", j)
	}
	waitFor(t, "the job's ssh and sleep processes to exit", 10*time.Second, func() bool {
		// [i]/[s]: the pattern must not match the shell running pgrep.
		out, _ := vmExecErr("pgrep -f '[i]test-hang|[s]leep 60' || true")
		return strings.TrimSpace(out) == ""
	})

	// A finished job can't be cancelled again, and an unknown one isn't there.
	apiStatus(t, http.StatusBadRequest, "POST", v1("/jobs/%s/cancel", res.JobID), nil)
	apiStatus(t, http.StatusBadRequest, "POST", v1("/jobs/%s/cancel", "itest-no-such-job"), nil)
	apiStatus(t, http.StatusNoContent, "DELETE", v1("/jobs/%s", res.JobID), nil)
}
