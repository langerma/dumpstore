package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func newTestManager(t *testing.T) *Manager {
	t.Helper()
	dir := t.TempDir()
	m, err := NewManager(dir, nil)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return m
}

func waitTerminal(t *testing.T, m *Manager, id string) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := m.Get(id)
		if !ok {
			t.Fatalf("job %s vanished", id)
		}
		if j.Status.terminal() && !j.FinishedAt.IsZero() {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish in time", id)
	return Job{}
}

func TestRun_Success(t *testing.T) {
	m := newTestManager(t)
	j, err := m.Run(context.Background(), "test", []string{"sh", "-c", "echo hello; echo err >&2; exit 0"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	final := waitTerminal(t, m, j.ID)
	if final.Status != StatusSuccess {
		t.Fatalf("status = %s, want success", final.Status)
	}
	if !strings.Contains(final.Stdout, "hello") {
		t.Errorf("stdout = %q, want to contain hello", final.Stdout)
	}
	if !strings.Contains(final.Stderr, "err") {
		t.Errorf("stderr = %q, want to contain err", final.Stderr)
	}
}

func TestRun_Failure(t *testing.T) {
	m := newTestManager(t)
	j, _ := m.Run(context.Background(), "test", []string{"sh", "-c", "exit 7"})
	final := waitTerminal(t, m, j.ID)
	if final.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", final.Status)
	}
	if final.ExitCode != 7 {
		t.Errorf("exit code = %d, want 7", final.ExitCode)
	}
}

func TestRunPipeline_FailureRecordsExitCode(t *testing.T) {
	// finish() must unwrap the pipeline error (the left/right binary name is
	// prefixed to it) before reading the exit code, or every pipeline job —
	// replication transfers — records exit code -1.
	m := newTestManager(t)
	j, _ := m.RunPipeline(context.Background(), "test",
		[]string{"sh", "-c", "exit 5"},
		[]string{"cat"},
	)
	final := waitTerminal(t, m, j.ID)
	if final.ExitCode != 5 {
		t.Errorf("exit code = %d, want 5", final.ExitCode)
	}
}

func TestFinish_ShutdownCompletedIsSuccess(t *testing.T) {
	// Shutdown pre-marks running jobs interrupted before signalling (#226).
	// A transfer that completed successfully inside the grace window keeps
	// the success outcome: replication discards the run snapshot for any
	// non-success status, so downgrading it would waste a fully sent
	// incremental base.
	m := newTestManager(t)
	e := &entry{
		job:    Job{ID: "j1", Type: "test", Status: StatusInterrupted, StartedAt: time.Now().UTC()},
		exited: make(chan struct{}),
	}
	m.mu.Lock()
	m.entries[e.job.ID] = e
	m.mu.Unlock()
	m.finish(e, nil)
	got, ok := m.Get(e.job.ID)
	if !ok {
		t.Fatal("job vanished")
	}
	if got.Status != StatusSuccess || got.ExitCode != 0 {
		t.Errorf("status = %s, exit code = %d; want success/0", got.Status, got.ExitCode)
	}
}

func TestCancel(t *testing.T) {
	m := newTestManager(t)
	ready := filepath.Join(t.TempDir(), "ready")
	j, _ := m.Run(context.Background(), "test", []string{"sh", "-c", "touch " + ready + "; sleep 30"})
	waitFile(t, ready)
	if err := m.Cancel(j.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	final := waitTerminal(t, m, j.ID)
	if final.Status != StatusCancelled {
		t.Fatalf("status = %s, want cancelled", final.Status)
	}
}

// TestCancel_AlreadyFinished covers #222: a job that completed on its own
// keeps its terminal status — Cancel reports it instead of flipping the
// record, because callers (replication) act on the difference.
func TestCancel_AlreadyFinished(t *testing.T) {
	m := newTestManager(t)
	j, _ := m.Run(context.Background(), "test", []string{"sh", "-c", "exit 0"})
	waitTerminal(t, m, j.ID)
	err := m.Cancel(j.ID)
	if err == nil || !strings.Contains(err.Error(), "already success") {
		t.Fatalf("Cancel on finished job: err = %v, want an already-success error", err)
	}
}

// TestShutdown_InterruptsRunning covers #226: a job still running at
// shutdown is marked "interrupted" in memory and on disk, mirroring what
// the next start does with a record it finds on disk.
func TestShutdown_InterruptsRunning(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(dir, "ready")
	j, err := m.Run(context.Background(), "test", []string{"sh", "-c", "touch " + ready + "; sleep 30"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	waitFile(t, ready)
	m.Shutdown(2 * time.Second)

	got, ok := m.Get(j.ID)
	if !ok {
		t.Fatal("job vanished")
	}
	if got.Status != StatusInterrupted {
		t.Errorf("status = %s, want interrupted", got.Status)
	}
	if got.FinishedAt.IsZero() {
		t.Error("FinishedAt not set")
	}
	data, err := os.ReadFile(filepath.Join(dir, "jobs", j.ID+".json"))
	if err != nil {
		t.Fatalf("record not persisted: %v", err)
	}
	var rec Job
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Status != StatusInterrupted {
		t.Errorf("persisted status = %s, want interrupted", rec.Status)
	}
}

// TestShutdown_KillsStubbornChild covers #226 end to end: the child
// ignores SIGTERM, so only the post-grace SIGKILL sweep can stop it. The
// orphan that issue is about kept writing to the dataset after dumpstore
// exited, so the test checks that no process of the job's group survives:
// not the shell and not its sleep child.
func TestShutdown_KillsStubbornChild(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	heartbeat := filepath.Join(dir, "heartbeat")
	cmd := fmt.Sprintf("trap '' TERM; while :; do echo beat >> %s; sleep 0.1; done", heartbeat)
	j, err := m.Run(context.Background(), "test", []string{"sh", "-c", cmd})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	waitFile(t, heartbeat) // the trap is set before the first beat
	m.Shutdown(300 * time.Millisecond)

	final := waitTerminal(t, m, j.ID)
	if final.Status != StatusInterrupted {
		t.Errorf("status = %s, want interrupted", final.Status)
	}
	// The shell is reaped by now; its sleep child got the group-wide
	// SIGKILL. Nothing whose command line names the heartbeat may remain.
	waitGone(t, heartbeat)
}

// waitFile waits until path exists: the child signals it has started.
func waitFile(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Fatalf("%s did not appear", path)
}

// waitGone waits until no process has pattern in its command line.
func waitGone(t *testing.T, pattern string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if exec.Command("pgrep", "-f", pattern).Run() != nil { // exit 1: no match
			return
		}
	}
	out, _ := exec.Command("pgrep", "-fl", pattern).CombinedOutput()
	t.Fatalf("processes still running after shutdown:\n%s", out)
}

// TestShutdown_RejectsNewJobs covers the race where a scheduler firing or
// an in-flight handler dispatches a job while the sweep is running: after
// Shutdown begins, Run/RunPipeline must refuse instead of orphaning the
// child behind the sweep's back.
func TestShutdown_RejectsNewJobs(t *testing.T) {
	m := newTestManager(t)
	m.Shutdown(time.Second)
	if _, err := m.Run(context.Background(), "test", []string{"sh", "-c", "true"}); err != errShuttingDown {
		t.Errorf("Run after shutdown: err = %v, want errShuttingDown", err)
	}
	if _, err := m.RunPipeline(context.Background(), "test",
		[]string{"sh", "-c", "true"}, []string{"cat"}); err != errShuttingDown {
		t.Errorf("RunPipeline after shutdown: err = %v, want errShuttingDown", err)
	}
}

// TestShutdown_KeepsFinishedStatus: a job that completed on its own before
// the sweep keeps its success status — Shutdown must not reclassify it.
func TestShutdown_KeepsFinishedStatus(t *testing.T) {
	m := newTestManager(t)
	j, _ := m.Run(context.Background(), "test", []string{"sh", "-c", "exit 0"})
	waitTerminal(t, m, j.ID)
	m.Shutdown(time.Second)
	got, ok := m.Get(j.ID)
	if !ok {
		t.Fatal("job vanished")
	}
	if got.Status != StatusSuccess {
		t.Errorf("status = %s, want success", got.Status)
	}
}

func TestPersistence_Reload(t *testing.T) {
	dir := t.TempDir()
	// finish() publishes the terminal status in memory before persisting it,
	// and notifies only after the record is written — so wait for the
	// notification, not waitTerminal, before reading the record back.
	persisted := make(chan Job, 8)
	m1, err := NewManager(dir, func(j Job) {
		if j.Status.terminal() {
			persisted <- j
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	j, _ := m1.Run(context.Background(), "test", []string{"sh", "-c", "exit 0"})
	select {
	case <-persisted:
	case <-time.After(5 * time.Second):
		t.Fatalf("job %s did not finish in time", j.ID)
	}

	// New manager over the same dir loads the record.
	m2, err := NewManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := m2.Get(j.ID)
	if !ok {
		t.Fatalf("job not reloaded")
	}
	if got.Status != StatusSuccess {
		t.Errorf("reloaded status = %s, want success", got.Status)
	}
}

func TestPersistence_RunningBecomesInterrupted(t *testing.T) {
	dir := t.TempDir()
	jobsDir := filepath.Join(dir, "jobs")
	if err := os.MkdirAll(jobsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	stub := Job{
		ID:        "abc123",
		Type:      "test",
		Args:      []string{"sh", "-c", "true"},
		Status:    StatusRunning,
		StartedAt: time.Now().UTC().Add(-time.Hour),
	}
	data, _ := json.Marshal(stub)
	if err := os.WriteFile(filepath.Join(jobsDir, "abc123.json"), data, 0o640); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := m.Get("abc123")
	if !ok {
		t.Fatalf("job not loaded")
	}
	if got.Status != StatusInterrupted {
		t.Errorf("status = %s, want interrupted", got.Status)
	}
}

func TestRunPipeline_Success(t *testing.T) {
	m := newTestManager(t)
	// `printf hello | tr a-z A-Z` should write HELLO to stdout.
	j, err := m.RunPipeline(context.Background(), "test",
		[]string{"sh", "-c", "printf hello"},
		[]string{"tr", "a-z", "A-Z"},
	)
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	final := waitTerminal(t, m, j.ID)
	if final.Status != StatusSuccess {
		t.Fatalf("status = %s, want success", final.Status)
	}
	if !strings.Contains(final.Stdout, "HELLO") {
		t.Errorf("stdout = %q, want to contain HELLO", final.Stdout)
	}
}

func TestRunPipeline_LeftFails(t *testing.T) {
	m := newTestManager(t)
	// Left exits non-zero; the right side may or may not have produced output,
	// but the job result must be failure.
	j, _ := m.RunPipeline(context.Background(), "test",
		[]string{"sh", "-c", "exit 5"},
		[]string{"cat"},
	)
	final := waitTerminal(t, m, j.ID)
	if final.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", final.Status)
	}
	if !strings.Contains(final.Error, "exit status 5") {
		t.Errorf("error = %q, want to mention exit status 5", final.Error)
	}
}

func TestRemove_RefusesRunning(t *testing.T) {
	m := newTestManager(t)
	ready := filepath.Join(t.TempDir(), "ready")
	j, _ := m.Run(context.Background(), "test", []string{"sh", "-c", "touch " + ready + "; sleep 5"})
	waitFile(t, ready)
	if err := m.Remove(j.ID); err == nil {
		t.Fatalf("Remove on running job should fail")
	}
	_ = m.Cancel(j.ID)
	final := waitTerminal(t, m, j.ID)
	if !final.Status.terminal() {
		t.Fatalf("job did not terminate")
	}
	if err := m.Remove(j.ID); err != nil {
		t.Fatalf("Remove on terminal job: %v", err)
	}
	if _, ok := m.Get(j.ID); ok {
		t.Errorf("job still present after Remove")
	}
}

func TestNotifier_FiresOnStartAndFinish(t *testing.T) {
	dir := t.TempDir()
	var (
		mu     sync.Mutex
		events []Status
	)
	notify := func(j Job) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, j.Status)
	}
	m, err := NewManager(dir, notify)
	if err != nil {
		t.Fatal(err)
	}
	j, _ := m.Run(context.Background(), "test", []string{"sh", "-c", "exit 0"})
	waitTerminal(t, m, j.ID)

	// m.fire(snap) for the terminal event runs after the job's status becomes
	// visible to m.Get, so waitTerminal can return before the notifier has
	// observed the finish. Poll the events slice until we see both edges.
	snapshot := func() []Status {
		mu.Lock()
		defer mu.Unlock()
		return append([]Status(nil), events...)
	}
	deadline := time.Now().Add(2 * time.Second)
	var evs []Status
	for time.Now().Before(deadline) {
		evs = snapshot()
		if len(evs) >= 2 && evs[len(evs)-1].terminal() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(evs) < 2 {
		t.Fatalf("got %d events, want >= 2: %v", len(evs), evs)
	}
	if evs[0] != StatusRunning {
		t.Errorf("first event = %s, want running", evs[0])
	}
	if last := evs[len(evs)-1]; last != StatusSuccess {
		t.Errorf("last event = %s, want success", last)
	}
}

// waitLeaderReaped blocks until the job's group leader is gone (reaped), so
// Getpgid on it fails — the state in which #268's cancel used to break.
func waitLeaderReaped(t *testing.T, m *Manager, id string) {
	t.Helper()
	m.mu.RLock()
	e := m.entries[id]
	m.mu.RUnlock()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := syscall.Getpgid(e.pgid); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("leader of job %s still alive", id)
}

// TestRunPipeline_CancelAfterProducerExit covers #268: once `zfs send` (the
// group leader) has exited and been reaped, cancel must still reach
// `zfs recv`. It used to resolve the group via Getpgid(leader), which fails
// with ESRCH then, so the consumer could not be stopped at all.
func TestRunPipeline_CancelAfterProducerExit(t *testing.T) {
	m := newTestManager(t)
	j, err := m.RunPipeline(context.Background(), "test", []string{"true"}, []string{"sleep", "30"})
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	waitLeaderReaped(t, m, j.ID)
	if err := m.Cancel(j.ID); err != nil {
		t.Fatalf("Cancel after producer exit: %v", err)
	}
	if final := waitTerminal(t, m, j.ID); final.Status != StatusCancelled {
		t.Fatalf("status = %s, want cancelled", final.Status)
	}
}

// TestRun_CancelAfterLeaderExit is the Run variant of #268: the leader
// shell exits, a background child keeps the group (and the job) alive.
func TestRun_CancelAfterLeaderExit(t *testing.T) {
	m := newTestManager(t)
	j, err := m.Run(context.Background(), "test", []string{"sh", "-c", "sleep 30 & exit 0"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	waitLeaderReaped(t, m, j.ID)
	if err := m.Cancel(j.ID); err != nil {
		t.Fatalf("Cancel after leader exit: %v", err)
	}
	if final := waitTerminal(t, m, j.ID); final.Status != StatusCancelled {
		t.Fatalf("status = %s, want cancelled", final.Status)
	}
}

// TestCancel_GroupAlreadyGone: between the last child being reaped and
// finish() closing e.exited, the group no longer exists. Cancel must say so
// and leave the status alone — the job may have succeeded on its own, and
// callers act on the difference (#222).
func TestCancel_GroupAlreadyGone(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	m := newTestManager(t)
	e := &entry{
		job:    Job{ID: "gone", Type: "test", Status: StatusRunning, StartedAt: time.Now().UTC()},
		pgid:   cmd.Process.Pid, // reaped: no such group
		exited: make(chan struct{}),
	}
	e.cancel = func() error { return e.terminate(nil) }
	m.mu.Lock()
	m.entries[e.job.ID] = e
	m.mu.Unlock()

	err := m.Cancel("gone")
	if err == nil || !strings.Contains(err.Error(), "already exiting") {
		t.Fatalf("Cancel on vanished group: err = %v, want an already-exiting error", err)
	}
	if j, _ := m.Get("gone"); j.Status != StatusRunning {
		t.Fatalf("status = %s, want running (left for finish to settle)", j.Status)
	}
}

// TestWriteRecord_ConcurrentWriters covers #274: finish, Run and Shutdown
// persist without a common lock. With one shared temp path, two writers of
// different lengths could interleave into invalid JSON, which loadFromDisk
// then drops. Every write must land as one writer's complete record.
func TestWriteRecord_ConcurrentWriters(t *testing.T) {
	m := newTestManager(t)
	long := Job{ID: "rec", Type: "test", Status: StatusRunning, Stdout: strings.Repeat("x", 256*1024)}
	short := Job{ID: "rec", Type: "test", Status: StatusSuccess}
	path := filepath.Join(m.stateDir, "rec.json")
	for i := 0; i < 200; i++ {
		var wg sync.WaitGroup
		for _, j := range []Job{long, short, long, short} {
			wg.Add(1)
			go func(j Job) {
				defer wg.Done()
				if err := m.writeRecord(j); err != nil {
					t.Errorf("writeRecord: %v", err)
				}
			}(j)
		}
		wg.Wait()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got Job
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("iteration %d: record is not valid JSON (%d bytes): %v", i, len(b), err)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(m.stateDir, "*tmp*")); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

// TestLoadFromDisk_DropsStaleTemps: per-writer temp files (#274) left by a
// crash mid-write are removed at startup instead of piling up.
func TestLoadFromDisk_DropsStaleTemps(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "jobs")
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(stateDir, "abc.123456.tmp")
	if err := os.WriteFile(stale, []byte(`{"id":"ab`), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManager(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale temp file still present: %v", err)
	}
}

// TestPersistIfTrackedSkipsRemovedJob covers #281: finish must not write
// the record of a job removed (DELETE /jobs/{id}) after it turned terminal,
// or the deleted file comes back and the job reappears at the next start.
func TestPersistIfTrackedSkipsRemovedJob(t *testing.T) {
	m := newTestManager(t)
	path := filepath.Join(m.stateDir, "gone.json")
	e := &entry{job: Job{ID: "gone", Type: "test", Status: StatusSuccess}}

	if err := m.persistIfTracked(e, e.job); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("record written for a job no longer tracked: %v", err)
	}

	// A different entry under the same ID (not ours any more) is skipped too.
	m.mu.Lock()
	m.entries["gone"] = &entry{job: Job{ID: "gone"}}
	m.mu.Unlock()
	if err := m.persistIfTracked(e, e.job); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("record written for a replaced entry: %v", err)
	}

	m.mu.Lock()
	m.entries["gone"] = e
	m.mu.Unlock()
	if err := m.persistIfTracked(e, e.job); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("tracked job not persisted: %v", err)
	}
}
