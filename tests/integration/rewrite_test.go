//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestRewrite runs `zfs rewrite` on a small dataset as a background job.
// On an OpenZFS without the rewrite subcommand (Ubuntu 24.04 ships 2.2) the
// request must be refused with the documented 409 instead of starting a
// job that can only fail (#235).
func TestRewrite(t *testing.T) {
	caps := decode[struct {
		Capabilities map[string]bool `json:"capabilities"`
	}](t, apiOK(t, "GET", "/api/v1/system/schema", nil)).Capabilities

	ds := testPool + "/itest-rewrite"
	mp := createDataset(t, ds)
	if !caps["rewrite"] {
		body := apiStatus(t, http.StatusConflict, "POST", v1("/datasets/%s/rewrite", ds), map[string]any{})
		if !strings.Contains(string(body), "not supported") {
			t.Fatalf("409 body does not explain the refusal: %s", truncate(body, 300))
		}
		return
	}
	vmExec(t, fmt.Sprintf("dd if=/dev/urandom of=%s/blob bs=1M count=4 2>/dev/null", mp))

	res := decode[struct {
		JobID string `json:"job_id"`
		Type  string `json:"type"`
	}](t, apiStatus(t, http.StatusAccepted, "POST", v1("/datasets/%s/rewrite", ds), map[string]any{}))
	if res.Type != "dataset.rewrite" {
		t.Errorf("job type %q, want dataset.rewrite", res.Type)
	}
	if j := waitJob(t, res.JobID, 2*time.Minute); j.Status != "success" {
		t.Fatalf("rewrite job ended %q (error %q, stderr %q)", j.Status, j.Error, j.Stderr)
	}

	vol := testPool + "/itest-rewrite-vol"
	destroyDatasetInVM(vol)
	t.Cleanup(func() { destroyDatasetInVM(vol) })
	apiOK(t, "POST", "/api/v1/datasets", map[string]any{"name": vol, "type": "volume", "volsize": "16M"})
	apiStatus(t, http.StatusBadRequest, "POST", v1("/datasets/%s/rewrite", vol), map[string]any{})
	apiStatus(t, http.StatusNotFound, "POST", v1("/datasets/%s/rewrite", testPool+"/itest-nonexistent"), map[string]any{})
}
