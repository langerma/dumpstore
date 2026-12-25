package autosnap

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/langerma/dumpstore/internal/ops"
	"github.com/langerma/dumpstore/internal/scheduler"
	"github.com/langerma/dumpstore/internal/zfs"
)

// tracer resolves through the global provider — a no-op unless the OTEL SDK
// is installed at startup.
var tracer = otel.Tracer("dumpstore")

// Publisher is the subset of broker.Broker used to push status updates.
type Publisher interface {
	Publish(topic string, data any)
}

// schedulerIface is the local view of scheduler.Scheduler. Lets tests inject
// a fake.
type schedulerIface interface {
	Register(id string, schedule scheduler.Schedule, fn scheduler.TaskFunc)
	Unregister(id string)
}

// Runner owns the five cron tasks and the per-bucket processing logic. It is
// safe for concurrent use; Register/Unregister are guarded by a mutex.
type Runner struct {
	sched schedulerIface
	pub   Publisher

	mu         sync.Mutex
	registered bool
	lastRun    map[Bucket]time.Time
}

// New constructs a Runner. pub may be nil.
func New(sched schedulerIface, pub Publisher) *Runner {
	return &Runner{sched: sched, pub: pub, lastRun: make(map[Bucket]time.Time)}
}

// taskID is the scheduler key for a bucket. Stable so re-registration is idempotent.
func taskID(b Bucket) string { return "autosnap." + string(b) }

// Register attaches the five bucket tasks to the scheduler. Idempotent.
// Returns nil even if already registered.
func (r *Runner) Register() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range AllBuckets {
		sch, err := scheduler.Parse(b.CronExpression())
		if err != nil {
			return fmt.Errorf("parse %s: %w", b, err)
		}
		bucket := b
		r.sched.Register(taskID(bucket), sch, func(ctx context.Context) {
			r.processBucket(ctx, bucket)
		})
	}
	r.registered = true
	return nil
}

// Unregister removes all five tasks from the scheduler. Idempotent.
func (r *Runner) Unregister() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range AllBuckets {
		r.sched.Unregister(taskID(b))
	}
	r.registered = false
}

// IsRegistered reports whether the scheduler is currently running bucket tasks.
func (r *Runner) IsRegistered() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registered
}

// LastRuns returns a copy of the per-bucket last-run timestamps, for the
// status endpoint.
func (r *Runner) LastRuns() map[Bucket]time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[Bucket]time.Time, len(r.lastRun))
	for k, v := range r.lastRun {
		out[k] = v
	}
	return out
}

// processBucket runs one tick of one bucket: for every dataset with that
// bucket enabled, create a new snapshot and prune the oldest beyond keep.
//
// Iteration is sequential per dataset — these are sub-second operations and
// avoiding goroutine fan-out keeps logs / failure handling simple. Errors on
// one dataset don't stop the rest.
func (r *Runner) processBucket(ctx context.Context, b Bucket) {
	// Root span per scheduled fire (the scheduler ctx carries no parent span).
	ctx, span := tracer.Start(ctx, "autosnap.run",
		trace.WithAttributes(attribute.String("autosnap.bucket", string(b))))
	defer span.End()

	props, err := listProps()
	if err != nil {
		slog.ErrorContext(ctx, "autosnap: list props failed", "bucket", b, "err", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return
	}
	now := time.Now()
	label := b.SnapshotLabel(now)

	created, pruned := 0, 0
	for dataset, p := range props {
		enabled, keep := evalBucket(p, b)
		if !enabled {
			continue
		}
		snap := dataset + "@" + label
		if err := runCmd("zfs", "snapshot", snap); err != nil {
			slog.ErrorContext(ctx, "autosnap: snapshot failed", "dataset", dataset, "bucket", b, "err", err)
			continue
		}
		created++
		if destroyed, err := pruneBucket(dataset, b, keep); err != nil {
			slog.WarnContext(ctx, "autosnap: prune failed", "dataset", dataset, "bucket", b, "err", err)
		} else {
			pruned += destroyed
		}
	}
	r.mu.Lock()
	r.lastRun[b] = now.UTC()
	r.mu.Unlock()
	if created > 0 || pruned > 0 {
		slog.InfoContext(ctx, "autosnap: tick complete",
			"bucket", b, "created", created, "pruned", pruned)
		// Publish the fresh list, like the write handlers do. Publishing
		// nil did nothing for the UI and left null in the broker cache for
		// new subscribers (#224).
		if r.pub != nil {
			if snaps, err := listSnapshots(); err == nil {
				r.pub.Publish("snapshot.query", snaps)
			}
		}
	}
}

// evalBucket is a pure helper that returns (enabled, keepN) for the given
// bucket on a dataset whose effective properties are p. Pulled out for unit
// testing — covers the master=true gate, the per-bucket positive-int parse,
// and the all-false/missing/zero rejections.
func evalBucket(p zfs.AutoSnapshotProps, b Bucket) (bool, int) {
	if p.Master.Value != "true" {
		return false, 0
	}
	var v string
	switch b {
	case BucketFrequent:
		v = p.Frequent.Value
	case BucketHourly:
		v = p.Hourly.Value
	case BucketDaily:
		v = p.Daily.Value
	case BucketWeekly:
		v = p.Weekly.Value
	case BucketMonthly:
		v = p.Monthly.Value
	}
	keep, ok := keepFromValue(b, v)
	if !ok {
		return false, 0
	}
	return true, keep
}

// pruneBucket lists the dataset's snapshots in the bucket (by prefix match,
// sorted oldest first) and destroys those pruneSelection picks. Returns the
// number destroyed. It used to make its own selection while the tested
// pruneSelection went unused (#224).
func pruneBucket(dataset string, b Bucket, keep int) (int, error) {
	names, err := listBucketSnapshots(dataset, b)
	if err != nil {
		return 0, err
	}
	excess := pruneSelection(names, keep)
	for _, snap := range excess {
		if err := runCmd("zfs", "destroy", snap); err != nil {
			return 0, fmt.Errorf("destroy %s: %w", snap, err)
		}
	}
	return len(excess), nil
}

// listBucketSnapshots returns snapshots of `dataset` whose label starts with
// the bucket's prefix, sorted oldest first by creation time. Recursive
// listings (children) are deliberately excluded — auto-snapshot operates
// per-dataset (children get their own snapshots via property inheritance).
func listBucketSnapshots(dataset string, b Bucket) ([]string, error) {
	out, err := runOut("zfs", "list", "-H", "-t", "snapshot",
		"-o", "name", "-s", "creation", "-d", "1", dataset)
	if err != nil {
		return nil, err
	}
	prefix := dataset + "@" + b.SnapshotPrefix()
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, prefix) {
			names = append(names, line)
		}
	}
	return names, nil
}

// pruneSelection picks the snapshots pruneBucket destroys: the oldest ones
// beyond keep, oldest first. keep < 1 selects nothing — keepFromValue never
// yields it, and a bad value must not wipe a whole bucket.
func pruneSelection(sortedOldestFirst []string, keep int) []string {
	if keep < 1 || len(sortedOldestFirst) <= keep {
		return nil
	}
	return slices.Clone(sortedOldestFirst[:len(sortedOldestFirst)-keep])
}

// cmdTimeout bounds each zfs command (snapshot, destroy, list) so a hung one
// can't pin a schedule bucket in "running" forever (#276). Generous, so a slow
// destroy on a busy pool isn't cut off. A zfs process blocked uninterruptibly
// in the kernel can't be killed by anything; this bounds userland hangs. A
// variable for tests.
var cmdTimeout = 2 * time.Minute

// cmdWaitDelay lets Wait return even if a grandchild keeps an output pipe
// open after the command was killed.
const cmdWaitDelay = 5 * time.Second

// runCmd, runOut, listSnapshots and listProps are variables so tests can record
// commands and return canned listings. runCmd is for writes (zfs snapshot /
// destroy): they go through the ops executor like every other local zfs
// write (#228). runOut reads.
var (
	runCmd        = opsCmd
	runOut        = execOut
	listSnapshots = zfs.ListSnapshots
	listProps     = zfs.ListAutoSnapshotProps
)

func opsCmd(name string, args ...string) error {
	return ops.RunBackground(append([]string{name}, args...)...)
}

func execOut(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = cmdWaitDelay
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = fmt.Errorf("timed out after %s", cmdTimeout)
		}
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
