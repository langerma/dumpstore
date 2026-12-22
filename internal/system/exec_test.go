package system

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeBin puts an executable shell script called name first on PATH.
func fakeBin(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// shortTimeouts shrinks the command bounds for the test.
func shortTimeouts(t *testing.T) {
	t.Helper()
	oldTimeout, oldDelay := cmdTimeout, cmdWaitDelay
	cmdTimeout, cmdWaitDelay = 200*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { cmdTimeout, cmdWaitDelay = oldTimeout, oldDelay })
}

// TestServiceStatusHungSystemctl covers #314: a systemctl that never returns
// (a wedged dbus) used to pin the request forever. Every call is now bounded,
// and the status degrades to "not active, not enabled".
func TestServiceStatusHungSystemctl(t *testing.T) {
	shortTimeouts(t)
	fakeBin(t, "systemctl", "sleep 30")

	start := time.Now()
	active, enabled, state := serviceStatusLinux("smbd.service")
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("serviceStatusLinux took %s with a hung systemctl", elapsed)
	}
	if active || enabled || state == "active" {
		t.Errorf("hung systemctl: active=%v enabled=%v state=%q, want not active, not enabled", active, enabled, state)
	}
}

// TestOutputGrandchildHoldsPipe: a command killed at the timeout whose child
// still holds stdout open must not block output() until the child exits.
func TestOutputGrandchildHoldsPipe(t *testing.T) {
	shortTimeouts(t)
	fakeBin(t, "pdbedit", "sleep 30 &\nsleep 30")

	start := time.Now()
	if _, err := output("pdbedit", "-L"); err == nil {
		t.Error("want an error from a killed command")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("output took %s: WaitDelay didn't cut the held pipe", elapsed)
	}
}
