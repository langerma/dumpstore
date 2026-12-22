package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// tracer resolves through the global provider — a no-op unless the OTEL SDK
// is installed at startup.
var tracer = otel.Tracer("dumpstore")

const (
	defaultTailSize   = 64 * 1024 // 64 KiB stdout + stderr each
	defaultRetention  = 50        // completed-job records to keep
	cancelGracePeriod = 10 * time.Second
	// collectGracePeriod bounds how long RunPipeline waits for the output
	// collectors to drain after both children exited, before force-closing
	// the pipe read ends (only relevant when a lingering grandchild keeps a
	// write end open).
	collectGracePeriod = 2 * time.Second

	// ShutdownGracePeriod is how long Shutdown waits between SIGTERM and the
	// final SIGKILL sweep. Shorter than cancelGracePeriod: the process is
	// exiting anyway, and a job that ignores SIGTERM for five seconds is not
	// going to finish a transfer.
	ShutdownGracePeriod = 5 * time.Second

	// finishWaitPeriod bounds how long Shutdown waits, after its kill sweep,
	// for the jobs' finish() calls to persist their final records. A
	// pipeline drains its output for up to collectGracePeriod first.
	finishWaitPeriod = collectGracePeriod + time.Second
)

// Notifier is invoked when a job's state changes (creation, start, finish).
// Implementations must not block; the broker's PublishNoCache satisfies this.
type Notifier func(Job)

// entry wraps a Job with its mutex and cancel handle. Kept private so the
// public Job type stays a pure serialisable value.
type entry struct {
	mu     sync.Mutex
	job    Job
	cancel func() error
	span   trace.Span // job-lifetime span, ended by finish(); nil-safe no-op when OTEL is off

	// pgid is the children's process-group ID (Setpgid makes it equal to the
	// leader's PID). Set once at creation, never mutated — the shutdown sweep
	// reads it without the entry lock to SIGKILL stragglers (#226). 0 for
	// records loaded from disk (no live children).
	pgid int

	// exited is closed by finish() once the job's children are reaped. The
	// SIGKILL escalation timer waits on it (#222): a process group that is
	// already gone must not be signalled 10 s later, when its PGID may have
	// been reused by an unrelated process. nil for records loaded from disk
	// (they have no cancel handle and never reach finish).
	exited     chan struct{}
	exitedOnce sync.Once
}

// markExited wakes a pending SIGKILL escalation, if any. Safe to call more
// than once and on entries without an exited channel.
func (e *entry) markExited() {
	e.exitedOnce.Do(func() {
		if e.exited != nil {
			close(e.exited)
		}
	})
}

// escalateKill sends SIGKILL to the process group after the grace period —
// but only while the job is still alive. Once e.exited is closed the group
// is gone and a late SIGKILL could only hit a reused PGID (#222).
// afterSigkill, when non-nil, runs alongside the SIGKILL.
func escalateKill(e *entry, pgid int, afterSigkill func()) {
	timer := time.NewTimer(cancelGracePeriod)
	select {
	case <-e.exited:
		timer.Stop()
		return
	case <-timer.C:
	}
	// Re-check: the job may have exited while we were deciding, so a
	// finish() landing concurrently still wins.
	select {
	case <-e.exited:
		return
	default:
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	if afterSigkill != nil {
		afterSigkill()
	}
}

// errJobExiting: the job's process group is already gone, but finish() has
// not recorded the result yet (it drains the output first).
var errJobExiting = errors.New("already exiting")

// terminate sends SIGTERM to the job's process group and arms the SIGKILL
// escalation. It signals the recorded pgid, never Getpgid(leader): the
// leader is reaped as soon as it exits (in a pipeline that is `zfs send`),
// while the rest of the group (`zfs recv`) keeps running, so resolving the
// group through the leader fails with ESRCH and the job could not be
// cancelled at all (#268). Same rule as Shutdown (#226), with the #222
// guard: once e.exited is closed the pgid may have been reused.
func (e *entry) terminate(afterSigkill func()) error {
	select {
	case <-e.exited:
		return errJobExiting
	default:
	}
	if err := syscall.Kill(-e.pgid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			// Every member is gone; finish() is about to settle the job.
			return errJobExiting
		}
		return err
	}
	go escalateKill(e, e.pgid, afterSigkill)
	return nil
}

// startJobSpan opens a root span covering the whole job lifetime. Jobs outlive
// the dispatching HTTP request, so the request's span (if any) is attached as
// a link rather than a parent.
func startJobSpan(ctx context.Context, jobType, id string, args []string) trace.Span {
	opts := []trace.SpanStartOption{
		trace.WithNewRoot(),
		trace.WithAttributes(
			attribute.String("job.type", jobType),
			attribute.String("job.id", id),
			attribute.StringSlice("job.argv", args),
		),
	}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		opts = append(opts, trace.WithLinks(trace.Link{SpanContext: sc}))
	}
	_, span := tracer.Start(ctx, "job."+jobType, opts...)
	return span
}

func (e *entry) snapshot() Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	j := e.job
	j.Args = append([]string(nil), e.job.Args...)
	return j
}

// Manager owns the set of running and completed jobs. Safe for concurrent use.
type Manager struct {
	stateDir string
	tailSize int
	retain   int
	notify   Notifier

	mu      sync.RWMutex
	entries map[string]*entry

	// shuttingDown is set by Shutdown before the sweep: from then on Run and
	// RunPipeline refuse new work, so no job can be dispatched behind the
	// sweep's back and orphaned at exit (#226).
	shuttingDown atomic.Bool

	// monitors counts job monitor goroutines; each is done once finish()
	// has persisted the job's final record. Add runs under mu at insertion,
	// where shuttingDown is checked, so Shutdown never waits on a counter
	// that can still grow.
	monitors sync.WaitGroup
}

// errShuttingDown is returned by Run/RunPipeline once Shutdown has begun.
var errShuttingDown = errors.New("service is shutting down")

// NewManager constructs a manager rooted at stateDir/jobs and reloads any
// existing job records. Jobs whose status was "running" at shutdown are
// rewritten as "interrupted" since the child process died with us.
func NewManager(stateDir string, notify Notifier) (*Manager, error) {
	dir := filepath.Join(stateDir, "jobs")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create jobs dir: %w", err)
	}
	m := &Manager{
		stateDir: dir,
		tailSize: defaultTailSize,
		retain:   defaultRetention,
		notify:   notify,
		entries:  make(map[string]*entry),
	}
	if err := m.loadFromDisk(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) loadFromDisk() error {
	dirEntries, err := os.ReadDir(m.stateDir)
	if err != nil {
		return fmt.Errorf("read jobs dir: %w", err)
	}
	for _, de := range dirEntries {
		if !de.IsDir() && filepath.Ext(de.Name()) == ".tmp" {
			// A writeRecord cut short by a crash (#274). Nothing writes
			// yet — this runs from NewManager — so it is safe to drop.
			_ = os.Remove(filepath.Join(m.stateDir, de.Name()))
			continue
		}
		if de.IsDir() || filepath.Ext(de.Name()) != ".json" {
			continue
		}
		path := filepath.Join(m.stateDir, de.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			slog.Warn("jobs: read record failed", "path", path, "err", err)
			continue
		}
		var j Job
		if err := json.Unmarshal(data, &j); err != nil {
			slog.Warn("jobs: parse record failed", "path", path, "err", err)
			continue
		}
		if j.Status == StatusRunning || j.Status == StatusPending {
			j.Status = StatusInterrupted
			if j.FinishedAt.IsZero() {
				j.FinishedAt = time.Now().UTC()
			}
			if j.Error == "" {
				j.Error = "service restarted while job was running"
			}
			_ = m.writeRecord(j)
		}
		m.entries[j.ID] = &entry{job: j}
	}
	m.pruneLocked()
	return nil
}

// Run spawns argv as a new child process in its own process group and
// returns immediately with the created Job (status=running). The actual
// process is supervised by a background goroutine that updates the job
// record on completion. argv[0] must be an executable.
func (m *Manager) Run(callerCtx context.Context, jobType string, argv []string) (Job, error) {
	if len(argv) == 0 {
		return Job{}, errors.New("argv required")
	}
	if m.shuttingDown.Load() {
		return Job{}, errShuttingDown
	}
	id, err := newID()
	if err != nil {
		return Job{}, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutR, stdoutW := io.Pipe()
	stderrR, stderrW := io.Pipe()
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	e := &entry{
		job: Job{
			ID:        id,
			Type:      jobType,
			Args:      append([]string(nil), argv...),
			Status:    StatusRunning,
			StartedAt: time.Now().UTC(),
		},
		span:   startJobSpan(callerCtx, jobType, id, argv),
		exited: make(chan struct{}),
	}

	if err := cmd.Start(); err != nil {
		cancel()
		e.span.End()
		_ = stdoutW.Close()
		_ = stderrW.Close()
		return Job{}, fmt.Errorf("start: %w", err)
	}

	pid := cmd.Process.Pid
	e.pgid = pid // Setpgid makes the leader's PID the group ID
	// Cancel sends SIGTERM to the whole process group, then escalates to
	// SIGKILL after a grace window. Killing the group rather than the leader
	// catches `bash -c "zfs send | zfs recv"` whose pipeline children would
	// otherwise survive the wrapper's death.
	e.cancel = func() error { return e.terminate(cancel) }

	m.mu.Lock()
	if m.shuttingDown.Load() {
		m.mu.Unlock()
		// Shutdown began between the check at the top and here: kill the
		// child we just started instead of orphaning it (#226).
		cancel()
		e.span.End()
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = stdoutW.Close()
		_ = stderrW.Close()
		return Job{}, errShuttingDown
	}
	m.entries[id] = e
	m.monitors.Add(1)
	m.mu.Unlock()
	snap := e.snapshot()
	if err := m.writeRecord(snap); err != nil {
		slog.Warn("jobs: persist failed", "id", id, "err", err)
	}
	m.fire(snap)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); m.collect(e, stdoutR, true) }()
	go func() { defer wg.Done(); m.collect(e, stderrR, false) }()

	go func() {
		defer m.monitors.Done()
		err := cmd.Wait()
		_ = stdoutW.Close()
		_ = stderrW.Close()
		wg.Wait()
		cancel()
		m.finish(e, err)
	}()

	return snap, nil
}

// RunPipeline spawns `left | right` as two child processes connected by an
// OS pipe, with no shell involved. Both children are placed in the same
// process group so cancel signals reach both. The job's recorded result
// follows pipefail semantics: a non-zero exit on the left (the producer)
// takes precedence over the right's status, since a failed `zfs send`
// usually causes a derived failure on `zfs recv`.
//
// Args is recorded as left + ["|"] + right purely for display.
func (m *Manager) RunPipeline(callerCtx context.Context, jobType string, left, right []string) (Job, error) {
	if len(left) == 0 || len(right) == 0 {
		return Job{}, errors.New("both left and right argv required")
	}
	if m.shuttingDown.Load() {
		return Job{}, errShuttingDown
	}
	id, err := newID()
	if err != nil {
		return Job{}, err
	}

	dataR, dataW, err := os.Pipe()
	if err != nil {
		return Job{}, fmt.Errorf("data pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		dataR.Close()
		dataW.Close()
		return Job{}, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		dataR.Close()
		dataW.Close()
		stdoutR.Close()
		stdoutW.Close()
		return Job{}, fmt.Errorf("stderr pipe: %w", err)
	}

	// Callers build argv from validated input (see validZFSName / validRemoteSpec
	// in internal/api). No shell is involved — argv[0] is a fixed binary name
	// and argv[1:] are passed as discrete arguments, so shell metacharacters
	// cannot reach a parser. CodeQL's taint tracker can't see the validators.
	leftCmd := exec.Command(left[0], left[1:]...) //nolint:gosec // G204: argv pre-validated, no shell
	leftCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	leftCmd.Stdout = dataW
	leftCmd.Stderr = stderrW

	rightCmd := exec.Command(right[0], right[1:]...) //nolint:gosec // G204: argv pre-validated, no shell
	rightCmd.Stdin = dataR
	rightCmd.Stdout = stdoutW
	rightCmd.Stderr = stderrW

	// closeAll closes every pipe end the parent still holds; used on early-exit.
	closeAll := func() {
		_ = dataR.Close()
		_ = dataW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
	}

	if err := leftCmd.Start(); err != nil {
		closeAll()
		return Job{}, fmt.Errorf("start %s: %w", left[0], err)
	}
	rightCmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
		Pgid:    leftCmd.Process.Pid,
	}
	if err := rightCmd.Start(); err != nil {
		_ = leftCmd.Process.Kill()
		_, _ = leftCmd.Process.Wait()
		closeAll()
		return Job{}, fmt.Errorf("start %s: %w", right[0], err)
	}

	// Parent must close its copies of the children's FDs. The child has its
	// own dup; not closing here means the pipe never sees EOF and `zfs recv`
	// hangs forever waiting for more data after `zfs send` exits.
	_ = dataR.Close()
	_ = dataW.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	leaderPid := leftCmd.Process.Pid
	e := &entry{
		job: Job{
			ID:        id,
			Type:      jobType,
			Args:      append(append([]string{}, left...), append([]string{"|"}, right...)...),
			Status:    StatusRunning,
			StartedAt: time.Now().UTC(),
		},
		pgid: leaderPid, // both children share the left's group (Pgid below)
		span: startJobSpan(callerCtx, jobType, id,
			append(append([]string{}, left...), append([]string{"|"}, right...)...)),
		exited: make(chan struct{}),
	}
	e.cancel = func() error { return e.terminate(nil) }

	m.mu.Lock()
	if m.shuttingDown.Load() {
		m.mu.Unlock()
		// Shutdown began after the check at the top: kill both children
		// instead of orphaning them (#226).
		e.span.End()
		_ = syscall.Kill(-leaderPid, syscall.SIGKILL)
		closeAll()
		return Job{}, errShuttingDown
	}
	m.entries[id] = e
	m.monitors.Add(1)
	m.mu.Unlock()
	snap := e.snapshot()
	if err := m.writeRecord(snap); err != nil {
		slog.Warn("jobs: persist failed", "id", id, "err", err)
	}
	m.fire(snap)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); m.collect(e, stdoutR, true) }()
	go func() { defer wg.Done(); m.collect(e, stderrR, false) }()

	go func() {
		defer m.monitors.Done()
		leftErr := leftCmd.Wait()
		rightErr := rightCmd.Wait()
		// Both children are dead, so every write end they held is closed and
		// the collect goroutines drain whatever is buffered in the pipes and
		// then see EOF. Closing the read ends before the collectors finish
		// would discard that buffered output (this was a real race: the final
		// stdout tail was sometimes lost on loaded machines). The force-close
		// after a grace window only exists for the pathological case of a
		// lingering grandchild that inherited a write end and keeps the pipe
		// open — without it this goroutine would hang and the job would stay
		// "running" forever.
		drained := make(chan struct{})
		go func() { wg.Wait(); close(drained) }()
		select {
		case <-drained:
		case <-time.After(collectGracePeriod):
		}
		_ = stdoutR.Close()
		_ = stderrR.Close()
		<-drained
		var runErr error
		switch {
		case leftErr != nil:
			runErr = fmt.Errorf("%s: %w", left[0], leftErr)
		case rightErr != nil:
			runErr = fmt.Errorf("%s: %w", right[0], rightErr)
		}
		m.finish(e, runErr)
	}()

	return snap, nil
}

func (m *Manager) collect(e *entry, r io.Reader, stdout bool) {
	buf := make([]byte, 4096)
	var tail []byte
	for {
		n, err := r.Read(buf)
		if n > 0 {
			tail = append(tail, buf[:n]...)
			if len(tail) > m.tailSize {
				tail = tail[len(tail)-m.tailSize:]
			}
			e.mu.Lock()
			if stdout {
				e.job.Stdout = string(tail)
			} else {
				e.job.Stderr = string(tail)
			}
			e.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (m *Manager) finish(e *entry, runErr error) {
	// The job's children are reaped: stop any pending SIGKILL escalation
	// before it can fire at a possibly reused PGID (#222).
	e.markExited()
	defer func() {
		if e.span == nil {
			return
		}
		final := e.snapshot()
		e.span.SetAttributes(
			attribute.String("job.status", string(final.Status)),
			attribute.Int("job.exit_code", final.ExitCode),
		)
		if final.Status != StatusSuccess {
			e.span.SetStatus(codes.Error, string(final.Status))
			if runErr != nil {
				e.span.RecordError(runErr)
			}
		}
		e.span.End()
	}()
	e.mu.Lock()
	e.job.FinishedAt = time.Now().UTC()
	// The pipeline wrap (RunPipeline) prefixes the child error with the
	// binary name, so a plain type assertion would never see *exec.ExitError
	// there; errors.As unwraps it.
	var exitErr *exec.ExitError
	if runErr != nil {
		errors.As(runErr, &exitErr)
	}
	switch {
	case e.job.Status == StatusInterrupted && runErr == nil:
		// Shutdown marked this job before signalling the children (#226),
		// but the transfer completed successfully inside the grace window:
		// the work is done, so it keeps the success outcome — callers
		// (replication) act on the difference and would otherwise discard a
		// fully sent snapshot as if the run had failed.
		e.job.Status = StatusSuccess
		e.job.ExitCode = 0
	case e.job.Status == StatusInterrupted:
		// Keep the status, record the exit code for the op log. Without
		// this case the signal death would be reclassified as "failed".
		if exitErr != nil {
			e.job.ExitCode = exitErr.ExitCode()
		}
	case e.job.Status == StatusCancelled:
		if exitErr != nil {
			e.job.ExitCode = exitErr.ExitCode()
		}
	case runErr == nil:
		e.job.Status = StatusSuccess
		e.job.ExitCode = 0
	default:
		e.job.Status = StatusFailed
		if exitErr != nil {
			e.job.ExitCode = exitErr.ExitCode()
		} else {
			e.job.ExitCode = -1
		}
		e.job.Error = runErr.Error()
	}
	e.mu.Unlock()

	snap := e.snapshot()
	if err := m.persistIfTracked(e, snap); err != nil {
		slog.Warn("jobs: persist on finish failed", "id", snap.ID, "err", err)
	}
	m.fire(snap)

	m.mu.Lock()
	m.pruneLocked()
	m.mu.Unlock()
}

// persistIfTracked writes snap unless the job was removed meanwhile. The
// job turns terminal inside finish before its record is written, so a
// DELETE /jobs/{id} can land in between; writing afterwards recreated the
// file Remove had just deleted, and the job came back at the next start
// (#281). The map lock is held across check and write: Remove deletes the
// entry under that lock, before it deletes the file.
func (m *Manager) persistIfTracked(e *entry, snap Job) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.entries[snap.ID] != e {
		return nil
	}
	return m.writeRecord(snap)
}

// Cancel signals a running job. Returns an error if the id is unknown or the
// job is already terminal.
//
// The signal is delivered before the status flips to "cancelled", and the
// flip is skipped when the job reached a terminal state in the meantime: a
// transfer that completed on its own must keep its success status, because
// callers (replication) act on the difference — a wrongly-cancelled run
// skips its pruning (#222).
func (m *Manager) Cancel(id string) error {
	m.mu.RLock()
	e, ok := m.entries[id]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("job %q not found", id)
	}
	e.mu.Lock()
	if e.job.Status.terminal() {
		current := e.job.Status
		e.mu.Unlock()
		return fmt.Errorf("job %q already %s", id, current)
	}
	cancel := e.cancel
	e.mu.Unlock()
	if cancel == nil {
		return errors.New("no cancel handle (job not started)")
	}
	if err := cancel(); err != nil {
		if errors.Is(err, errJobExiting) {
			// The status stays as is: finish() records the real result,
			// which may be success (#222).
			return fmt.Errorf("job %q %w", id, errJobExiting)
		}
		return fmt.Errorf("signal: %w", err)
	}
	// Signal delivered. Record the cancellation unless the job finished
	// with a real result in the meantime.
	e.mu.Lock()
	if !e.job.Status.terminal() {
		e.job.Status = StatusCancelled
	}
	e.mu.Unlock()
	return nil
}

// Shutdown terminates every running job and refuses new ones. On Linux the
// systemd unit's default KillMode=control-group already signals all children
// when the service stops; FreeBSD's rc.d only signals the daemon itself, so
// without this the `zfs send`/`zfs recv` children would be orphaned and keep
// writing to the dataset after dumpstore exited (#226).
//
// Jobs still running are marked "interrupted" — the same status a record gets
// when the next start finds it on disk — and their process groups receive
// SIGTERM. After grace elapses any stragglers are SIGKILLed directly, so
// nothing can outlive the process. Jobs that complete on their own in the
// meantime keep their terminal status.
func (m *Manager) Shutdown(grace time.Duration) {
	m.shuttingDown.Store(true)
	// Return only once the jobs' final records are on disk (bounded): finish()
	// runs after e.exited is closed, so without this the process could exit
	// mid-write and the record would lose its exit code.
	defer m.waitMonitors(finishWaitPeriod)

	m.mu.Lock()
	var live []*entry
	var marked []Job
	for _, e := range m.entries {
		if e.job.Status == StatusRunning || e.job.Status == StatusPending {
			live = append(live, e)
		}
	}
	// Mark them interrupted while holding the map lock: a Run racing with
	// us is either swept here or refused by the flag check under this same
	// lock at insertion time. Persist immediately too, so the on-disk
	// record says "interrupted" even if the process is killed before a
	// child's finish() lands.
	for _, e := range live {
		e.mu.Lock()
		if !e.job.Status.terminal() {
			e.job.Status = StatusInterrupted
			e.job.FinishedAt = time.Now().UTC()
		}
		e.mu.Unlock()
		snap := e.snapshot()
		marked = append(marked, snap)
		if err := m.writeRecord(snap); err != nil {
			slog.Warn("jobs: persist interrupted record failed", "id", snap.ID, "err", err)
		}
	}
	m.mu.Unlock()
	// Notify outside the lock: the notifier fans out to arbitrary
	// subscribers and must not run under m.mu.
	for _, snap := range marked {
		m.fire(snap)
	}

	if len(live) == 0 {
		return
	}
	slog.Info("jobs: terminating running jobs on shutdown", "count", len(live))

	// Signal each group by its recorded pgid rather than through e.cancel:
	// the leader may already be dead (Getpgid would fail) while lingering
	// grandchildren remain in the group, and cancel's 10 s escalation is
	// superseded by our own shorter deadline.
	for _, e := range live {
		// Same guard as the SIGKILL sweep below (#281): a job whose
		// children were reaped since we collected it may have a reused pgid.
		select {
		case <-e.exited:
			continue
		default:
		}
		if e.pgid > 0 {
			_ = syscall.Kill(-e.pgid, syscall.SIGTERM)
		}
	}

	// Wait for the groups to drain, bounded by grace.
	deadline := time.Now().Add(grace)
	for _, e := range live {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		timer := time.NewTimer(remaining)
		select {
		case <-e.exited:
		case <-timer.C:
		}
		timer.Stop()
	}

	// Grace exhausted: SIGKILL whatever is left so nothing is orphaned when
	// the process exits. Re-check exited first so a group that just drained
	// is never signalled at a possibly reused PGID (#222 pattern).
	for _, e := range live {
		select {
		case <-e.exited:
			continue
		default:
		}
		if e.pgid > 0 {
			_ = syscall.Kill(-e.pgid, syscall.SIGKILL)
		}
	}
}

// waitMonitors waits up to d for every job monitor to finish.
func (m *Manager) waitMonitors(d time.Duration) {
	done := make(chan struct{})
	go func() { m.monitors.Wait(); close(done) }()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		slog.Warn("jobs: shutdown did not see every job record persisted in time")
	}
}

// Remove drops a terminal job from the manager and deletes its on-disk
// record. Refuses to remove a job that is still running — cancel it first.
func (m *Manager) Remove(id string) error {
	m.mu.Lock()
	e, ok := m.entries[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("job %q not found", id)
	}
	e.mu.Lock()
	if !e.job.Status.terminal() {
		current := e.job.Status
		e.mu.Unlock()
		m.mu.Unlock()
		return fmt.Errorf("job %q is %s — cancel it first", id, current)
	}
	e.mu.Unlock()
	delete(m.entries, id)
	m.mu.Unlock()

	path := filepath.Join(m.stateDir, id+".json")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		slog.Warn("jobs: remove file failed", "id", id, "err", err)
	}
	return nil
}

// Get returns a snapshot of the named job, or false if unknown.
func (m *Manager) Get(id string) (Job, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.entries[id]
	if !ok {
		return Job{}, false
	}
	return e.snapshot(), true
}

// List returns snapshots of all known jobs, newest first by StartedAt.
func (m *Manager) List() []Job {
	m.mu.RLock()
	out := make([]Job, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, e.snapshot())
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, k int) bool {
		return out[i].StartedAt.After(out[k].StartedAt)
	})
	return out
}

// pruneLocked drops the oldest terminal jobs above the retention limit.
// Caller must hold m.mu (write).
func (m *Manager) pruneLocked() {
	if len(m.entries) <= m.retain {
		return
	}
	type item struct {
		id string
		t  time.Time
	}
	var done []item
	for id, e := range m.entries {
		e.mu.Lock()
		if e.job.Status.terminal() {
			done = append(done, item{id, e.job.FinishedAt})
		}
		e.mu.Unlock()
	}
	sort.Slice(done, func(i, k int) bool { return done[i].t.Before(done[k].t) })
	excess := len(m.entries) - m.retain
	if excess > len(done) {
		excess = len(done)
	}
	for i := 0; i < excess; i++ {
		id := done[i].id
		delete(m.entries, id)
		path := filepath.Join(m.stateDir, id+".json")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			slog.Warn("jobs: prune remove failed", "id", id, "err", err)
		}
	}
}

func (m *Manager) writeRecord(j Job) error {
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	// Each writer gets its own temp file (#274): finish, Run and Shutdown
	// persist without a common lock, and a shared "<id>.json.tmp" let two
	// writers interleave into invalid JSON, or rename the file out from
	// under each other. Whichever rename lands last wins, intact.
	f, err := os.CreateTemp(m.stateDir, j.ID+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o640)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(m.stateDir, j.ID+".json"))
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (m *Manager) fire(j Job) {
	if m.notify == nil {
		return
	}
	m.notify(j)
}

func newID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
