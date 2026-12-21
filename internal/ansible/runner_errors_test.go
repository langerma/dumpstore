package ansible

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// stubAnsible puts an ansible-playbook stub running script on PATH.
func stubAnsible(t *testing.T, script string, timeout time.Duration) *Runner {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ansible-playbook"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &Runner{PlaybookDir: "pb", InventoryPath: "inv", Timeout: timeout}
}

// TestRunnerExitCodeDecides covers #273: a "failed" step in a playbook that
// exits 0 (a tolerated failure) is not an error; with a non-zero exit the
// failed step explains it.
func TestRunnerExitCodeDecides(t *testing.T) {
	const lines = `echo '{"task":"Delete default portal","status":"failed","msg":"no such portal"}'
echo '{"task":"Save config","status":"changed","msg":""}'
`
	out, err := stubAnsible(t, lines+"exit 0\n", time.Minute).Run(context.Background(), "x.yml", nil)
	if err != nil {
		t.Fatalf("rc 0 with a tolerated failed step: err = %v, want nil", err)
	}
	if n := len(out.Steps()); n != 2 {
		t.Fatalf("steps = %d, want 2", n)
	}

	_, err = stubAnsible(t, lines+"exit 2\n", time.Minute).Run(context.Background(), "x.yml", nil)
	if err == nil || !strings.Contains(err.Error(), `task "Delete default portal" failed: no such portal`) {
		t.Fatalf("rc 2: err = %v, want the failed step's message", err)
	}
}

// TestRunnerSkipsOversizedLine covers #277: one line over the cap used to
// stop the scanner; nothing drained the pipe, ansible-playbook blocked on
// its next write, and a healthy run ended as a timeout with later steps lost.
func TestRunnerSkipsOversizedLine(t *testing.T) {
	r := stubAnsible(t, `head -c 5000000 /dev/zero | tr '\0' 'x'; echo
echo '{"task":"After the big one","status":"ok","msg":""}'
head -c 200000 /dev/zero | tr '\0' 'y'; echo
exit 0
`, 20*time.Second)
	start := time.Now()
	out, err := r.Run(context.Background(), "x.yml", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("Run took %s: the oversized line stalled the pipe", d)
	}
	if steps := out.Steps(); len(steps) != 1 || steps[0].Name != "After the big one" {
		t.Fatalf("steps = %+v, want the step after the oversized line", steps)
	}
}

// TestRunnerTimeoutKillsProcessGroup covers #277: on timeout only
// ansible-playbook was killed; module children (forked under
// ansible_connection=local) kept running unowned. Here the child even
// ignores SIGTERM, so only the post-Wait SIGKILL sweep can stop it.
func TestRunnerTimeoutKillsProcessGroup(t *testing.T) {
	old := killGrace
	killGrace = 300 * time.Millisecond
	t.Cleanup(func() { killGrace = old })
	rec := t.TempDir()
	r := stubAnsible(t, `sh -c 'trap "" TERM; while :; do sleep 1; done' &
echo $! > "`+rec+`/child"
sleep 300
`, 500*time.Millisecond)

	_, err := r.Run(context.Background(), "x.yml", nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("Run: err = %v, want a timeout", err)
	}
	b, err := os.ReadFile(filepath.Join(rec, "child"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		// The orphan is reparented to init, which reaps it once killed.
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("module child %d survived the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestReadLines(t *testing.T) {
	in := "a\r\n" + strings.Repeat("x", 100) + "\n\nb\n" + strings.Repeat("y", 30) + "\nc"
	var got []string
	skipped, err := readLines(strings.NewReader(in), 20, func(b []byte) { got = append(got, string(b)) })
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "c"}; !slices.Equal(got, want) || skipped != 2 {
		t.Fatalf("got %q (skipped %d), want %q (skipped 2)", got, skipped, want)
	}
}

// TestRunnerIgnoredErrorsReal runs a real ansible-playbook (skipped when it
// is not installed): a failing ignore_errors task inside an otherwise
// successful playbook is reported as "ignored" and the run succeeds (#273);
// a list msg still yields a step (#282).
func TestRunnerIgnoredErrorsReal(t *testing.T) {
	if _, err := exec.LookPath("ansible-playbook"); err != nil {
		t.Skip("ansible-playbook not in PATH")
	}
	base := t.TempDir()
	pbDir := filepath.Join(base, "playbooks")
	cb, err := os.ReadFile("../../playbooks/callback_plugins/ndjson.py")
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"callback_plugins/ndjson.py": string(cb),
		"inventory/localhost":        "localhost ansible_connection=local ansible_python_interpreter=auto_silent\n",
		"tolerated.yml": `- hosts: localhost
  gather_facts: false
  tasks:
    - name: Tolerated failure
      command: "false"
      ignore_errors: true
    - name: List message
      debug:
        msg: ["one", "two"]
    - name: Still runs
      command: "true"
`,
	} {
		p := filepath.Join(pbDir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := NewRunner(base)
	r.Timeout = 2 * time.Minute
	out, err := r.Run(context.Background(), "tolerated.yml", nil)
	if err != nil {
		t.Fatalf("playbook with a tolerated failure: %v", err)
	}
	var got []string
	for _, s := range out.Steps() {
		got = append(got, s.Name+"="+s.Status)
	}
	want := []string{"Tolerated failure=ignored", "List message=ok", "Still runs=changed"}
	if !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
	if msg := out.Steps()[1].Msg; !bytes.Contains([]byte(msg), []byte("two")) {
		t.Errorf("list msg = %q, want it rendered as text", msg)
	}
}
