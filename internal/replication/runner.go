package replication

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/langerma/dumpstore/internal/jobs"
	"github.com/langerma/dumpstore/internal/scheduler"
)

// ErrRunInProgress is returned when a run of the task is already in flight —
// snapshot held, transfer not settled yet. The scheduler skips the fire; the
// manual "Run now" handler answers 409 (#222). Without the guard a transfer
// slower than the schedule interval would get a second `zfs send | zfs recv`
// into the same target.
var ErrRunInProgress = errors.New("a replication run for this task is already in progress")

// tracer resolves through the global provider — a no-op unless the OTEL SDK
// is installed at startup.
var tracer = otel.Tracer("dumpstore")

// Publisher is the subset of broker.Broker the runner uses to push UI updates.
// Decoupling keeps the package independent of the broker concrete type and
// makes unit testing trivial.
type Publisher interface {
	Publish(topic string, data any)
}

// JobsRunner is the subset of jobs.Manager the runner depends on. Mirrors the
// Publisher pattern so tests can swap in a fake.
type JobsRunner interface {
	RunPipeline(ctx context.Context, jobType string, left, right []string) (jobs.Job, error)
	Run(ctx context.Context, jobType string, argv []string) (jobs.Job, error)
	Get(id string) (jobs.Job, bool)
}

// Runner glues Store + Scheduler + JobsRunner together. It owns the policy
// for what a scheduled replication run actually does: snapshot, hold, send,
// release, prune.
type Runner struct {
	store *Store
	sched Scheduler
	jobs  JobsRunner
	pub   Publisher
	poll  time.Duration // job-completion poll interval

	// inFlight tracks task IDs with a run in flight — from execute's first
	// step until the job settles. The scheduler's own guard only covers
	// dispatch (execute returns once the transfer is handed to the jobs
	// manager), and "Run now" has no guard at all; this closes both gaps
	// (#222).
	mu       sync.Mutex
	inFlight map[string]bool

	// settling counts afterJob goroutines, so shutdown (and tests) can wait
	// for their run records — the interrupted record (#281) is written
	// after the scheduler context is cancelled.
	settling sync.WaitGroup
}

// Scheduler is the cron-firing engine. Defined as an interface here so a test
// can drive scheduling synchronously without spinning up the real loop.
type Scheduler interface {
	Register(id string, schedule scheduler.Schedule, fn scheduler.TaskFunc)
	Unregister(id string)
}

// NewRunner constructs a Runner. pub may be nil (no SSE updates).
func NewRunner(store *Store, sched Scheduler, j JobsRunner, pub Publisher) *Runner {
	return &Runner{
		store:    store,
		sched:    sched,
		jobs:     j,
		pub:      pub,
		poll:     2 * time.Second,
		inFlight: make(map[string]bool),
	}
}

// beginRun marks the task in flight and reports whether the caller won the
// claim; false means a run is already in progress and must not be stacked
// on top of (#222).
func (r *Runner) beginRun(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inFlight[id] {
		return false
	}
	r.inFlight[id] = true
	return true
}

// endRun releases an in-flight claim. Idempotent; safe to call from every
// exit path of a run.
func (r *Runner) endRun(id string) {
	r.mu.Lock()
	delete(r.inFlight, id)
	r.mu.Unlock()
}

// Store returns the underlying task store. Handlers use it for read-only
// access (List, Get, history) and for direct Create/Update/Delete; the runner
// itself only mutates the store via AppendRun.
func (r *Runner) Store() *Store { return r.store }

// LoadAndRegisterAll registers every Enabled task with the scheduler and
// releases any orphaned `dumpstore-repl` holds left behind by runs that were
// interrupted (service crash, OS reboot, kill -9) between `zfs hold` and the
// matching `zfs release` in afterJob. Call once at startup after the Store
// is loaded — at this point no runs are in flight, so every dumpstore-repl
// hold is by definition stale.
func (r *Runner) LoadAndRegisterAll() error {
	r.releaseOrphanedHolds()
	for _, t := range r.store.List() {
		if !t.Enabled {
			continue
		}
		if err := r.register(t); err != nil {
			slog.Error("replication: register failed at startup", "task", t.ID, "err", err)
		}
	}
	return nil
}

// releaseOrphanedHolds drops the dumpstore-repl hold from every snapshot that
// still carries it after a run was interrupted (service crash, OS reboot,
// kill -9) between `zfs hold` and the matching `zfs release` in afterJob.
// Without this, such a snapshot cannot be destroyed from the UI (`zfs
// destroy` reports "dataset is busy") and accumulates indefinitely.
//
// It used to run one `zfs release -r` per dumpstore-repl snapshot, almost
// all of them unheld (#316). Now: one listing with userrefs, one `zfs holds`
// for the replication snapshots that hold anything, and one `zfs release`
// for those carrying our tag — each in chunks of holdBatch names. Children
// of recursive tasks are listed (and released) individually, and a hold
// with another tag is left alone.
func (r *Runner) releaseOrphanedHolds() {
	out, err := runOut("zfs", "list", "-H", "-t", "snapshot", "-o", "name,userrefs")
	if err != nil {
		slog.Warn("replication: list snapshots for hold cleanup failed", "err", err)
		return
	}
	var candidates []string
	for line := range strings.SplitSeq(string(out), "\n") {
		name, refs, ok := strings.Cut(line, "\t")
		if !ok || !strings.Contains(name, "@"+SnapshotPrefix) || refs == "0" || refs == "-" {
			continue
		}
		candidates = append(candidates, name)
	}
	var held []string
	for chunk := range slices.Chunk(candidates, holdBatch) {
		out, err := runOut("zfs", append([]string{"holds", "-H"}, chunk...)...)
		if err != nil {
			slog.Warn("replication: list holds for hold cleanup failed", "err", err)
			return
		}
		held = append(held, parseHolds(string(out), HoldTag)...)
	}
	released := 0
	for chunk := range slices.Chunk(held, holdBatch) {
		if err := runCmd("zfs", append([]string{"release", HoldTag}, chunk...)...); err != nil {
			slog.Warn("replication: release orphaned holds failed", "err", err)
			continue
		}
		released += len(chunk)
	}
	if released > 0 {
		slog.Info("replication: released orphaned holds from prior runs", "count", released)
	}
}

// holdBatch bounds the snapshot names per `zfs holds` / `zfs release` call,
// so a host with thousands of them never builds an oversized argv.
const holdBatch = 100

// parseHolds returns the snapshots that carry tag, from `zfs holds -H`
// ("name<TAB>tag<TAB>time", one line per hold).
func parseHolds(out, tag string) []string {
	var snaps []string
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) >= 2 && f[1] == tag && !slices.Contains(snaps, f[0]) {
			snaps = append(snaps, f[0])
		}
	}
	return snaps
}

// RegisterEnabled (re)registers a task with the scheduler if Enabled is set,
// or unregisters it if not. Idempotent.
func (r *Runner) RegisterEnabled(t Task) error {
	if !t.Enabled {
		r.sched.Unregister(t.ID)
		return nil
	}
	return r.register(t)
}

// Unregister removes a task from the scheduler (called from the delete handler).
func (r *Runner) Unregister(id string) {
	r.sched.Unregister(id)
}

// ReleaseHoldsFor drops the dumpstore-repl hold from any of the given full
// snapshot names that look like one of ours (`*@dumpstore-repl-*`). Called
// from the snapshot batch-destroy handler so that user-initiated deletes of
// our held snapshots succeed instead of failing with "dataset is busy".
//
// Non-dumpstore snapshots are skipped; snapshots without our hold are a
// silent no-op (releaseSnapshot swallows "no such tag").
func (r *Runner) ReleaseHoldsFor(snapshots []string) {
	for _, snap := range snapshots {
		i := strings.IndexByte(snap, '@')
		if i < 0 {
			continue
		}
		if !strings.HasPrefix(snap[i+1:], SnapshotPrefix) {
			continue
		}
		_ = releaseSnapshot(HoldTag, snap, true)
	}
}

// RunOnce fires the task immediately, off-schedule, in a new goroutine. It
// returns the snapshot name the run will create and the kicking-off job_id
// once the send/recv has been dispatched — or an error if a hard precondition
// fails (task missing, snapshot creation failed, a run already in flight —
// ErrRunInProgress, etc.).
//
// Because the actual send may take hours, RunOnce does not wait for it. The
// caller subscribes to the jobs topic for completion.
func (r *Runner) RunOnce(ctx context.Context, id string) (snap string, jobID string, err error) {
	t, err := r.store.Get(id)
	if err != nil {
		return "", "", err
	}
	return r.execute(ctx, t)
}

func (r *Runner) register(t Task) error {
	sch, err := scheduler.Parse(t.Schedule)
	if err != nil {
		return fmt.Errorf("parse schedule %q: %w", t.Schedule, err)
	}
	id := t.ID
	r.sched.Register(id, sch, func(ctx context.Context) {
		// Re-load the task to pick up any updates since registration.
		current, err := r.store.Get(id)
		if err != nil {
			slog.Warn("replication: task vanished before run", "task", id)
			return
		}
		if !current.Enabled {
			return
		}
		if _, _, err := r.execute(ctx, current); err != nil {
			if errors.Is(err, ErrRunInProgress) {
				// The previous fire's transfer is still running; skip this
				// one rather than stacking a second send into the target (#222).
				slog.Info("replication: skipping fire, previous run still in progress", "task", id)
			} else {
				slog.Error("replication: run failed", "task", id, "err", err)
			}
		}
	})
	return nil
}

// execute performs a single replication run end-to-end. Returns the source
// snapshot name and the dispatched job_id once the send/recv is in flight,
// then spawns a goroutine to wait for completion and record the outcome.
// At most one run per task is in flight at a time (#222): a second call
// while the first has not settled returns ErrRunInProgress.
func (r *Runner) execute(ctx context.Context, t Task) (_ string, _ string, err error) {
	// Root span when fired by the scheduler (no span in ctx); child of the
	// request span on a manual "run now". The hours-long transfer itself is
	// covered by the linked job span — this one covers the orchestration.
	ctx, span := tracer.Start(ctx, "replication.run", trace.WithAttributes(
		attribute.String("replication.task_id", t.ID),
		attribute.String("replication.source", t.Source),
		attribute.String("replication.target", t.Target),
	))
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()

	// One run at a time per task (#222). The claim is released on every
	// error path below and, once the job is dispatched, by afterJob.
	if !r.beginRun(t.ID) {
		return "", "", ErrRunInProgress
	}
	dispatched := false
	defer func() {
		if !dispatched {
			r.endRun(t.ID)
		}
	}()

	now := time.Now().UTC()
	snap := snapName(now, t.ID)
	srcSnap := t.Source + "@" + snap

	if err := createSnapshot(t.Source, snap, t.Recursive); err != nil {
		return "", "", fmt.Errorf("create snapshot: %w", err)
	}
	if err := holdSnapshot(HoldTag, srcSnap, t.Recursive); err != nil {
		// Best effort: try to clean up the snapshot we just made so we don't
		// leave a tombstone on the source. Recursive tasks snapshot with -r,
		// so the cleanup has to destroy their children too (#222).
		_ = destroyRemoteOrLocal(srcSnap, "", t.Recursive)
		return "", "", fmt.Errorf("hold snapshot: %w", err)
	}

	prev, err := findLastCommon(t.Source, t.Target, t.Remote)
	if err != nil {
		discardRunSnapshot(srcSnap, t.Recursive)
		return "", "", fmt.Errorf("find common snapshot: %w", err)
	}

	send := []string{"zfs", "send"}
	if t.Raw {
		send = append(send, "--raw")
	}
	if t.Recursive {
		send = append(send, "-R")
	}
	if prev != "" {
		send = append(send, "-i", prev)
	}
	send = append(send, srcSnap)

	// `-F` rolls the destination forward over any incidental local changes and
	// is required for `-R` property updates to apply cleanly. `-u` skips
	// mounting on receive — the destination is meant to be a passive mirror,
	// not a live filesystem on the backup host. Replication tools (zettarepl,
	// TrueNAS) use these flags unconditionally; we match.
	recvArgs := []string{"zfs", "recv", "-F", "-u", t.Target}
	var recv []string
	if t.Remote != "" {
		recv = SSHCommand(t.Remote, recvArgs...)
	} else {
		recv = recvArgs
	}

	job, err := r.jobs.RunPipeline(ctx, "replication.run", send, recv)
	if err != nil {
		discardRunSnapshot(srcSnap, t.Recursive)
		return "", "", fmt.Errorf("dispatch job: %w", err)
	}

	// Wait for completion in a goroutine so the caller (scheduler tick or
	// the manual-run handler) returns immediately. The wait is bounded only
	// by the job itself; cancel propagates via the jobs manager.
	dispatched = true
	r.settling.Add(1)
	go r.afterJob(ctx, t.ID, srcSnap, t, job.ID, now)

	return srcSnap, job.ID, nil
}

// discardRunSnapshot releases the hold on a run's snapshot and destroys it,
// best effort. Used when the run did not transfer it (#275): pruneSource only
// runs after a success, so a task that keeps failing (unreachable target,
// failing `zfs recv`) would otherwise leave one snapshot per run on the
// source, each pinning deleted data. Release comes first — ZFS refuses to
// destroy a held snapshot. Recursive tasks snapshot with -r, so the destroy
// takes the children too (#222).
func discardRunSnapshot(srcSnap string, recursive bool) {
	_ = releaseSnapshot(HoldTag, srcSnap, recursive)
	_ = destroyRemoteOrLocal(srcSnap, "", recursive)
}

// Wait blocks until every dispatched run has recorded its outcome, at most
// d, and reports whether they all did. main calls it at shutdown, after the
// scheduler context is cancelled and the jobs manager has stopped the
// transfers, so "interrupted" records (#281) reach disk before the process
// exits.
func (r *Runner) Wait(d time.Duration) bool {
	done := make(chan struct{})
	go func() { r.settling.Wait(); close(done) }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}

func (r *Runner) afterJob(ctx context.Context, taskID, srcSnap string, t Task, jobID string, startedAt time.Time) {
	defer r.settling.Done()
	// The in-flight claim is held from execute until here; release it on
	// every exit path, including the ones below that return early (#222).
	defer r.endRun(taskID)
	ticker := time.NewTicker(r.poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// Shutdown or a cancelled orchestration context. One last look:
			// a job that already settled must not leak its hold. A job still
			// transferring keeps the hold until the transfer ends — destroying
			// mid-stream is exactly what the hold prevents — and
			// releaseOrphanedHolds clears it at the next startup.
			if j, ok := r.jobs.Get(jobID); ok && isTerminal(j.Status) {
				r.settleJob(ctx, t, srcSnap, jobID, startedAt, j)
				return
			}
			// Still transferring as dumpstore stops: the jobs manager marks
			// the job interrupted, and the run history must say so too —
			// it used to get no entry at all (#281). Nothing is pruned.
			r.finishRun(context.WithoutCancel(ctx), t, srcSnap, jobID, startedAt, string(jobs.StatusInterrupted),
				errors.New("dumpstore shut down during the transfer"))
			return
		case <-ticker.C:
		}
		j, ok := r.jobs.Get(jobID)
		if !ok {
			// The record vanished — the job reached a terminal state and was
			// removed (DELETE /jobs/{id}) inside the poll window. The hold
			// must go either way; the outcome is unknowable, so the run is
			// recorded failed and nothing is pruned (#222).
			_ = releaseSnapshot(HoldTag, srcSnap, t.Recursive)
			r.finishRun(ctx, t, srcSnap, jobID, startedAt, "failed", errors.New("job record disappeared"))
			return
		}
		if !isTerminal(j.Status) {
			continue
		}
		r.settleJob(ctx, t, srcSnap, jobID, startedAt, j)
		return
	}
}

// settleJob releases the hold and, on success, prunes destination and source
// snapshots, then records the run outcome. Called exactly once per run, from
// the single exit path of afterJob.
func (r *Runner) settleJob(ctx context.Context, t Task, srcSnap, jobID string, startedAt time.Time, j jobs.Job) {
	// Drop the in-flight claim as the transfer is over and cleanup begins —
	// before the run record is appended, so the next run is never refused
	// on the strength of a record the UI has already seen.
	r.endRun(t.ID)
	// Release the hold either way. Pruning only on success; a run that did
	// not succeed left nothing on the target (`zfs recv` without -s is all or
	// nothing), so its snapshot is no incremental base and goes too (#275).
	var runErr error
	if j.Status != jobs.StatusSuccess {
		runErr = errors.New(string(j.Status))
		if j.Error != "" {
			runErr = errors.New(j.Error)
		}
		discardRunSnapshot(srcSnap, t.Recursive)
	} else {
		_ = releaseSnapshot(HoldTag, srcSnap, t.Recursive)
	}
	if j.Status == jobs.StatusSuccess {
		// Recursive tasks destroy with -r, which also takes the child
		// snapshots `zfs snapshot -r` created on the target (#222).
		// Task-scoped (#221 applies on the target too): the snapshot just
		// received keeps the same label on target and source.
		var keep string
		if i := strings.IndexByte(srcSnap, '@'); i >= 0 {
			keep = t.Target + "@" + srcSnap[i+1:]
		}
		if destroyed, err := pruneTarget(t.Target, t.Remote, t.ID, keep, t.RetentionCount, t.Recursive); err != nil {
			slog.WarnContext(ctx, "replication: prune failed", "task", t.ID, "err", err)
		} else if len(destroyed) > 0 {
			slog.InfoContext(ctx, "replication: pruned destination snapshots",
				"task", t.ID, "count", len(destroyed))
		}
		// Source side too (#221): without it every run leaves a snapshot
		// that keeps deleted data referenced until the pool fills.
		destroyed, err := pruneSource(t.Source, t.ID, t.Recursive, t.RetentionCount, srcSnap)
		if err != nil {
			slog.WarnContext(ctx, "replication: source prune incomplete", "task", t.ID, "err", err)
		}
		if len(destroyed) > 0 {
			slog.InfoContext(ctx, "replication: pruned source snapshots",
				"task", t.ID, "count", len(destroyed))
		}
	}
	r.finishRun(ctx, t, srcSnap, jobID, startedAt, string(j.Status), runErr)
}

func (r *Runner) finishRun(ctx context.Context, t Task, srcSnap, jobID string, startedAt time.Time, status string, runErr error) {
	rec := RunRecord{
		JobID:      jobID,
		Snapshot:   srcSnap,
		StartedAt:  startedAt,
		FinishedAt: time.Now().UTC(),
		Status:     status,
	}
	if runErr != nil {
		rec.Error = runErr.Error()
	}
	if err := r.store.AppendRun(t.ID, rec); err != nil {
		slog.WarnContext(ctx, "replication: append run record failed", "task", t.ID, "err", err)
	}
	if r.pub != nil {
		r.pub.Publish("replication.update", r.store.List())
	}
}

func isTerminal(s jobs.Status) bool {
	switch s {
	case jobs.StatusSuccess, jobs.StatusFailed, jobs.StatusCancelled, jobs.StatusInterrupted:
		return true
	}
	return false
}
