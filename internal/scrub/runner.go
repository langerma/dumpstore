package scrub

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"github.com/langerma/dumpstore/internal/ops"
	"github.com/langerma/dumpstore/internal/scheduler"
)

// Scheduler is the subset of scheduler.Scheduler the runner uses.
type Scheduler interface {
	Register(id string, schedule scheduler.Schedule, fn scheduler.TaskFunc)
	Unregister(id string)
}

// Runner fires `zpool scrub` for each stored schedule.
type Runner struct {
	store *Store
	sched Scheduler
	now   func() time.Time
}

// NewRunner returns a runner over store; call LoadAndRegisterAll at start.
func NewRunner(store *Store, sched Scheduler) *Runner {
	return &Runner{store: store, sched: sched, now: time.Now}
}

func taskID(pool string) string { return "scrub." + pool }

// LoadAndRegisterAll registers every stored schedule. One that doesn't
// parse (hand-edited state) is logged and skipped.
func (r *Runner) LoadAndRegisterAll() {
	for _, sc := range r.store.List() {
		if err := r.register(sc); err != nil {
			slog.Error("scrub: schedule not registered", "pool", sc.Pool, "schedule", sc.Cron, "err", err)
		}
	}
}

func (r *Runner) register(sc Schedule) error {
	s, err := scheduler.Parse(sc.Cron)
	if err != nil {
		return err
	}
	pool := sc.Pool
	r.sched.Register(taskID(pool), s, func(ctx context.Context) { r.Run(ctx, pool) })
	return nil
}

// Set stores pool's schedule (keeping its run history and the recorded
// Debian property) and (re)registers it.
func (r *Runner) Set(sc Schedule) error {
	if _, err := scheduler.Parse(sc.Cron); err != nil {
		return err
	}
	if old, ok := r.store.Get(sc.Pool); ok {
		sc.LastRun, sc.LastStatus, sc.LastError = old.LastRun, old.LastStatus, old.LastError
	}
	if err := r.store.Put(sc); err != nil {
		return err
	}
	return r.register(sc)
}

// Remove unregisters and deletes pool's schedule, returning what it was.
func (r *Runner) Remove(pool string) (Schedule, error) {
	sc, err := r.store.Delete(pool)
	if err != nil {
		return Schedule{}, err
	}
	r.sched.Unregister(taskID(pool))
	return sc, nil
}

// Get returns pool's schedule.
func (r *Runner) Get(pool string) (Schedule, bool) { return r.store.Get(pool) }

// List returns all schedules.
func (r *Runner) List() []Schedule { return r.store.List() }

// Run scrubs pool now unless a scrub is already running, like the OS jobs
// do, and records the outcome.
func (r *Runner) Run(ctx context.Context, pool string) {
	status, err := scrubPool(pool)
	if err != nil {
		slog.ErrorContext(ctx, "scrub: scheduled scrub failed", "pool", pool, "err", err)
	} else {
		slog.InfoContext(ctx, "scrub: scheduled scrub", "pool", pool, "status", status)
	}
	if rerr := r.store.RecordRun(pool, r.now(), status, err); rerr != nil {
		slog.WarnContext(ctx, "scrub: recording the run failed", "pool", pool, "err", rerr)
	}
}

func scrubPool(pool string) (string, error) {
	out, err := runOut("zpool", "status", pool)
	if err != nil {
		return "failed", err
	}
	if strings.Contains(string(out), "scrub in progress") {
		return "skipped", nil
	}
	if err := runCmd("zpool", "scrub", pool); err != nil {
		return "failed", err
	}
	return "started", nil
}

// runOut runs a read, bounded by cmdTimeout (#276); runCmd runs the
// `zpool scrub` write through the ops executor (#228). Variables for tests.
var (
	runOut = execOut
	runCmd = func(name string, args ...string) error {
		return ops.RunBackground(append([]string{name}, args...)...)
	}
)

const cmdTimeout = 2 * time.Minute

func execOut(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
