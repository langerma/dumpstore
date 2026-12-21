package replication

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestExecOutTimesOut covers #276: a hung command is killed after
// cmdTimeout instead of pinning the task in "running" forever.
func TestExecOutTimesOut(t *testing.T) {
	old := cmdTimeout
	cmdTimeout = 100 * time.Millisecond
	t.Cleanup(func() { cmdTimeout = old })

	start := time.Now()
	_, err := execOut("sleep", "30")
	if err == nil || !strings.Contains(err.Error(), "timed out after 100ms") {
		t.Fatalf("err = %v, want a timed-out error", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("execOut returned after %s, want ~100ms", d)
	}
	if err := execCmd("true"); err != nil {
		t.Fatalf("fast command: %v", err)
	}
}

// TestSSHCommand: every remote call fails fast on an unreachable or dead
// peer (#276) and never prompts.
func TestSSHCommand(t *testing.T) {
	got := SSHCommand("backup@nas", "zfs", "recv", "-F", "tank/b")
	for _, opt := range []string{"BatchMode=yes", "ConnectTimeout=15", "ServerAliveInterval=15", "ServerAliveCountMax=3"} {
		i := slices.Index(got, opt)
		if i < 1 || got[i-1] != "-o" {
			t.Errorf("missing -o %s in %v", opt, got)
		}
	}
	if got[0] != "ssh" || !slices.Equal(got[len(got)-5:], []string{"backup@nas", "zfs", "recv", "-F", "tank/b"}) {
		t.Errorf("argv = %v, want ssh [opts] backup@nas zfs recv -F tank/b", got)
	}
}

// TestRemoteCommandsUseSSHCommand: the runner's own remote calls (target
// listing and destroy) carry the same options as the transfer.
func TestRemoteCommandsUseSSHCommand(t *testing.T) {
	var argvs [][]string
	oldOut, oldCmd := runOut, runCmd
	t.Cleanup(func() { runOut, runCmd = oldOut, oldCmd })
	runOut = func(name string, args ...string) ([]byte, error) {
		argvs = append(argvs, append([]string{name}, args...))
		return nil, nil
	}
	runCmd = func(name string, args ...string) error {
		argvs = append(argvs, append([]string{name}, args...))
		return nil
	}

	if _, err := listTargetSnaps("tank/b", "backup@nas"); err != nil {
		t.Fatal(err)
	}
	if err := destroyRemoteOrLocal("tank/b@s1", "backup@nas", false); err != nil {
		t.Fatal(err)
	}
	if len(argvs) != 2 {
		t.Fatalf("recorded %d commands, want 2: %v", len(argvs), argvs)
	}
	for _, a := range argvs {
		if a[0] != "ssh" || !slices.Contains(a, "ConnectTimeout=15") {
			t.Errorf("remote command without SSHCommand options: %v", a)
		}
	}
}
