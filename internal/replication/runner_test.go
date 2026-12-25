package replication

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/langerma/dumpstore/internal/jobs"
	"github.com/langerma/dumpstore/internal/scheduler"
)

// stubJobs is a JobsRunner whose Get answers from a map the test controls;
// RunPipeline registers a running job so execute can dispatch.
type stubJobs struct {
	mu           sync.Mutex
	seen         map[string]jobs.Job
	n            int
	dispatchFail error // RunPipeline returns it when set
}

func newStubJobs() *stubJobs {
	return &stubJobs{seen: make(map[string]jobs.Job)}
}

func (s *stubJobs) RunPipeline(_ context.Context, jobType string, _, _ []string) (jobs.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dispatchFail != nil {
		return jobs.Job{}, s.dispatchFail
	}
	s.n++
	j := jobs.Job{
		ID:     fmt.Sprintf("job-%d", s.n),
		Type:   jobType,
		Status: jobs.StatusRunning,
	}
	s.seen[j.ID] = j
	return j, nil
}

func (s *stubJobs) Run(context.Context, string, []string) (jobs.Job, error) {
	return jobs.Job{}, errors.New("unexpected Run")
}

func (s *stubJobs) Get(id string) (jobs.Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.seen[id]
	return j, ok
}

func (s *stubJobs) set(id string, j jobs.Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen[id] = j
}

func (s *stubJobs) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.seen, id)
}

// noopScheduler satisfies the Scheduler interface without firing anything.
type noopScheduler struct{}

func (noopScheduler) Register(string, scheduler.Schedule, scheduler.TaskFunc) {}
func (noopScheduler) Unregister(string)                                       {}

// newTestRunner builds a Runner over a temp store with one enabled task
// (tank/data → tank/backup) and fast polling.
func newTestRunner(t *testing.T) (*Runner, *Store, Task, *stubJobs) {
	t.Helper()
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tk, err := store.Create(Task{
		Name:           "test",
		Source:         "tank/data",
		Target:         "tank/backup",
		Schedule:       "0 3 * * *",
		RetentionCount: 7,
		Enabled:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	j := newStubJobs()
	r := NewRunner(store, noopScheduler{}, j, nil)
	r.poll = 5 * time.Millisecond
	return r, store, tk, j
}

// runCtx returns the context a test dispatches runs with. Its cleanup
// cancels it (as shutdown does) and waits for the runs to record their
// outcome, so no store write outlives the test's temp dir. Call it after
// fakeZFS: cleanups run in reverse, so this one goes first and settling
// runs still see the fake zfs.
func runCtx(t *testing.T, r *Runner) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		if !r.Wait(5 * time.Second) {
			t.Error("dispatched runs did not settle")
		}
	})
	return ctx
}

// waitRuns waits until the task has recorded at least n runs.
func waitRuns(t *testing.T, store *Store, taskID string, n int) []RunRecord {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tk, err := store.Get(taskID)
		if err != nil {
			t.Fatal(err)
		}
		if len(tk.LastRuns) >= n {
			return tk.LastRuns
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("task %s did not record %d run(s) in time", taskID, n)
	return nil
}

// TestRunOnceRefusesOverlappingRun covers #222: a second run of a task whose
// transfer is still in flight must be refused, not dispatched into the same
// target.
func TestRunOnceRefusesOverlappingRun(t *testing.T) {
	r, _, tk, _ := newTestRunner(t)
	fakeZFS(t, nil)
	ctx := runCtx(t, r)

	if _, _, err := r.RunOnce(ctx, tk.ID); err != nil {
		t.Fatalf("first run: %v", err)
	}
	// The stub job never settles, so the first run stays in flight.
	if _, _, err := r.RunOnce(ctx, tk.ID); !errors.Is(err, ErrRunInProgress) {
		t.Fatalf("second run: err = %v, want ErrRunInProgress", err)
	}
}

// TestAfterJobReleasesHoldWhenRecordVanishes covers #222: a finished job
// removed inside the poll window (DELETE /jobs/{id}) must not leak the hold —
// the run is recorded failed and the hold is dropped.
func TestAfterJobReleasesHoldWhenRecordVanishes(t *testing.T) {
	r, store, tk, j := newTestRunner(t)
	cmds := fakeZFS(t, nil)
	ctx := runCtx(t, r)

	snap, jobID, err := r.RunOnce(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	j.remove(jobID) // finished and deleted inside the poll window

	runs := waitRuns(t, store, tk.ID, 1)
	if runs[0].Status != "failed" {
		t.Errorf("status = %q (err %q), want failed", runs[0].Status, runs[0].Error)
	}
	if !cmds.contains("zfs release " + HoldTag + " " + snap) {
		t.Errorf("hold never released; commands: %v", cmds.all())
	}
}

// TestAfterJobSuccessSettles covers the happy path of #222: the hold is
// released, a recursive task prunes the destination with -r (retention 1
// keeps only the newest), the run is recorded, and the in-flight claim is
// released so the next run dispatches.
func TestAfterJobSuccessSettles(t *testing.T) {
	r, store, tk, j := newTestRunner(t)
	tk, err := store.Update(tk.ID, func(t *Task) {
		t.Recursive = true
		t.RetentionCount = 1
	})
	if err != nil {
		t.Fatal(err)
	}
	// Three target snapshots of this task; retention 1 destroys the two
	// oldest, with -r because the task is recursive.
	cmds := fakeZFS(t, []string{
		"tank/backup@" + ownPrefix(tk.ID) + "2026-11-01_00-00-00",
		"tank/backup@" + ownPrefix(tk.ID) + "2026-11-02_00-00-00",
		"tank/backup@" + ownPrefix(tk.ID) + "2026-11-03_00-00-00",
	})
	ctx := runCtx(t, r)

	snap, jobID, err := r.RunOnce(ctx, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	j.set(jobID, jobs.Job{ID: jobID, Status: jobs.StatusSuccess})

	runs := waitRuns(t, store, tk.ID, 1)
	if runs[0].Status != "success" {
		t.Fatalf("status = %q (err %q), want success", runs[0].Status, runs[0].Error)
	}
	if !cmds.contains("zfs release -r " + HoldTag + " " + snap) {
		t.Errorf("hold never released; commands: %v", cmds.all())
	}
	for _, want := range []string{
		"zfs destroy -r tank/backup@" + ownPrefix(tk.ID) + "2026-11-01_00-00-00",
		"zfs destroy -r tank/backup@" + ownPrefix(tk.ID) + "2026-11-02_00-00-00",
	} {
		if !cmds.contains(want) {
			t.Errorf("missing %q; commands: %v", want, cmds.all())
		}
	}
	if cmds.contains("zfs destroy -r tank/backup@" + ownPrefix(tk.ID) + "2026-11-03_00-00-00") {
		t.Errorf("the newest target snapshot must survive; commands: %v", cmds.all())
	}

	// The claim is released once the job settles: a second run dispatches
	// instead of being refused.
	if _, _, err := r.RunOnce(ctx, tk.ID); err != nil {
		t.Fatalf("run after settle: %v, want dispatch", err)
	}
}

// assertDiscarded checks that the run snapshot's hold was released and the
// snapshot then destroyed — in that order, since a held snapshot can't be
// destroyed (#275).
func assertDiscarded(t *testing.T, cmds *cmdLog, snap string) {
	t.Helper()
	all := cmds.all()
	rel, des := -1, -1
	for i, c := range all {
		switch c {
		case "zfs release " + HoldTag + " " + snap:
			rel = i
		case "zfs destroy " + snap:
			des = i
		}
	}
	if rel < 0 || des < 0 || rel > des {
		t.Fatalf("want release then destroy of %s; commands: %v", snap, all)
	}
}

// runSnapshot returns the snapshot execute created, from the recorded
// `zfs snapshot` command.
func runSnapshot(t *testing.T, cmds *cmdLog) string {
	t.Helper()
	for _, c := range cmds.all() {
		if rest, ok := strings.CutPrefix(c, "zfs snapshot "); ok {
			return rest
		}
	}
	t.Fatalf("no zfs snapshot recorded: %v", cmds.all())
	return ""
}

// TestExecuteDiscardsSnapshotWhenTargetListFails covers #275: an unreachable
// target fails findLastCommon on every fire. The run's snapshot must not be
// kept — pruneSource only runs after a success, so each failed fire used to
// leave one more snapshot pinning deleted data on the source.
func TestExecuteDiscardsSnapshotWhenTargetListFails(t *testing.T) {
	r, _, tk, _ := newTestRunner(t)
	cmds := fakeZFS(t, nil)
	runOut = func(name string, args ...string) ([]byte, error) {
		if args[len(args)-1] == tk.Target {
			return nil, errors.New("ssh: connect to host backup: Connection refused")
		}
		return nil, nil
	}

	if _, _, err := r.RunOnce(context.Background(), tk.ID); err == nil || !strings.Contains(err.Error(), "find common snapshot") {
		t.Fatalf("RunOnce: err = %v, want a find-common-snapshot error", err)
	}
	assertDiscarded(t, cmds, runSnapshot(t, cmds))
}

// TestExecuteDiscardsSnapshotWhenDispatchFails covers the second #275 path:
// the jobs manager refuses the pipeline (e.g. shutting down).
func TestExecuteDiscardsSnapshotWhenDispatchFails(t *testing.T) {
	r, _, tk, j := newTestRunner(t)
	cmds := fakeZFS(t, nil)
	j.dispatchFail = errors.New("jobs manager shutting down")

	if _, _, err := r.RunOnce(context.Background(), tk.ID); err == nil || !strings.Contains(err.Error(), "dispatch job") {
		t.Fatalf("RunOnce: err = %v, want a dispatch error", err)
	}
	assertDiscarded(t, cmds, runSnapshot(t, cmds))
}

// TestSettleDiscardsSnapshotOfFailedTransfer: the same leak after dispatch.
// A transfer that failed (or was cancelled) left nothing on the target —
// `zfs recv` without -s is all or nothing — so its snapshot is no use as an
// incremental base and must go, or a task whose transfers keep failing
// accumulates one per run.
func TestSettleDiscardsSnapshotOfFailedTransfer(t *testing.T) {
	for _, status := range []jobs.Status{jobs.StatusFailed, jobs.StatusCancelled} {
		t.Run(string(status), func(t *testing.T) {
			r, store, tk, j := newTestRunner(t)
			cmds := fakeZFS(t, nil)
			ctx := runCtx(t, r)

			snap, jobID, err := r.RunOnce(ctx, tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			j.set(jobID, jobs.Job{ID: jobID, Status: status, Error: "zfs recv: cannot receive"})
			if runs := waitRuns(t, store, tk.ID, 1); runs[0].Status != string(status) {
				t.Fatalf("run status = %q, want %s", runs[0].Status, status)
			}
			assertDiscarded(t, cmds, snap)
		})
	}
}

// TestAfterJobRecordsInterruptedOnShutdown covers #281: a scheduled run
// still transferring when dumpstore stops (its context is cancelled) used to
// leave no entry in the run history. It is recorded as interrupted, and
// nothing is pruned.
func TestAfterJobRecordsInterruptedOnShutdown(t *testing.T) {
	r, store, tk, _ := newTestRunner(t)
	cmds := fakeZFS(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); r.Wait(5 * time.Second) })

	if _, _, err := r.RunOnce(ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	cancel() // shutdown while the stub job is still running

	runs := waitRuns(t, store, tk.ID, 1)
	if runs[0].Status != string(jobs.StatusInterrupted) || !strings.Contains(runs[0].Error, "shut down") {
		t.Fatalf("run record = %+v, want interrupted", runs[0])
	}
	for _, c := range cmds.all() {
		if strings.HasPrefix(c, "zfs destroy") {
			t.Errorf("pruned on an interrupted run: %q", c)
		}
	}
}
