package autosnap

import (
	"strings"
	"testing"
	"time"
)

// TestRunOutTimesOut covers #276: a hung zfs command is killed after
// cmdTimeout instead of pinning the schedule bucket in "running" forever.
func TestRunOutTimesOut(t *testing.T) {
	old := cmdTimeout
	cmdTimeout = 100 * time.Millisecond
	t.Cleanup(func() { cmdTimeout = old })

	start := time.Now()
	_, err := runOut("sleep", "30")
	if err == nil || !strings.Contains(err.Error(), "timed out after 100ms") {
		t.Fatalf("err = %v, want a timed-out error", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("runOut returned after %s, want ~100ms", d)
	}
	if err := runCmd("true"); err != nil {
		t.Fatalf("fast command: %v", err)
	}
}
