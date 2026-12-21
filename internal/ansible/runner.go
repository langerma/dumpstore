package ansible

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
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

// TaskResult holds the raw result fields from a single Ansible task (used by RunAndGetStdout).
type TaskResult struct {
	Stdout      string   `json:"stdout"`
	StdoutLines []string `json:"stdout_lines"`
	Stderr      string   `json:"stderr"`
	Msg         string   `json:"msg"`
	Failed      bool     `json:"failed"`
	Changed     bool     `json:"changed"`
	RC          int      `json:"rc"`
}

// TaskStep is a human-readable summary of one task, suitable for the API response.
type TaskStep struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "changed", "failed", "ignored" (failed under ignore_errors), "skipped"
	Msg    string `json:"msg,omitempty"`
}

// ndjsonLine is the JSON structure emitted by the ndjson callback plugin.
type ndjsonLine struct {
	Task   string `json:"task"`
	Status string `json:"status"`
	Msg    string `json:"msg"`
	Stdout string `json:"stdout"`
}

// PlaybookOutput holds the result of a completed playbook run.
type PlaybookOutput struct {
	steps []TaskStep
}

// Steps returns the ordered list of task steps.
func (o *PlaybookOutput) Steps() []TaskStep {
	return o.steps
}

// maxLineBytes caps one ndjson line. The callback truncates msg/stdout well
// below it; a longer line is skipped, never allowed to stall the run (#277).
const maxLineBytes = 4 * 1024 * 1024

// killGrace is how long a timed-out playbook's process group gets between
// SIGTERM and SIGKILL. A variable for tests.
var killGrace = 10 * time.Second

// Runner executes Ansible playbooks.
type Runner struct {
	PlaybookDir   string
	InventoryPath string
	Timeout       time.Duration // per-playbook timeout; defaults to 5 minutes
}

// NewRunner creates a Runner whose paths are relative to baseDir.
// If baseDir is empty it defaults to the directory of the running executable.
func NewRunner(baseDir string) *Runner {
	if baseDir == "" {
		exe, err := os.Executable()
		if err == nil {
			baseDir = filepath.Dir(exe)
		} else {
			baseDir = "."
		}
	}
	return &Runner{
		PlaybookDir:   filepath.Join(baseDir, "playbooks"),
		InventoryPath: filepath.Join(baseDir, "playbooks", "inventory", "localhost"),
		Timeout:       5 * time.Minute,
	}
}

// Run executes a playbook and returns the parsed output. ctx is used for
// trace-span parenting only — cancellation is deliberately not propagated
// (a client disconnect must not kill a mutating playbook mid-apply).
func (r *Runner) Run(ctx context.Context, playbook string, extraVars map[string]string) (*PlaybookOutput, error) {
	return r.runCore(ctx, playbook, extraVars, nil)
}

// RunStreaming executes a playbook, calling onStep for each task as it completes.
func (r *Runner) RunStreaming(ctx context.Context, playbook string, extraVars map[string]string, onStep func(TaskStep)) (*PlaybookOutput, error) {
	return r.runCore(ctx, playbook, extraVars, onStep)
}

func (r *Runner) runCore(ctx context.Context, playbook string, extraVars map[string]string, onStep func(TaskStep)) (out *PlaybookOutput, err error) {
	playbookPath := filepath.Join(r.PlaybookDir, playbook)
	playbookLabel := strings.TrimSuffix(playbook, ".yml")

	varKeys := make([]string, 0, len(extraVars))
	for k := range extraVars {
		varKeys = append(varKeys, k)
	}
	sort.Strings(varKeys)
	// Keys only — extra-var values may carry passwords.
	ctx, span := tracer.Start(ctx, "ansible.playbook", trace.WithAttributes(
		attribute.String("ansible.playbook", playbookLabel),
		attribute.StringSlice("ansible.extra_var_keys", varKeys),
	))
	defer func() {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}()

	args := []string{"-i", r.InventoryPath, playbookPath}
	if len(extraVars) > 0 {
		// Values go through a 0600 file, not argv (#218), and are tagged
		// !unsafe so Ansible never templates them (#214).
		path, err := writeExtraVars(extraVars)
		if err != nil {
			return nil, err
		}
		defer os.Remove(path)
		args = append(args, "--extra-vars", "@"+path)
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.Timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ansible-playbook", args...)
	cmd.Env = append(os.Environ(),
		"ANSIBLE_STDOUT_CALLBACK=ndjson",
		"ANSIBLE_FORCE_COLOR=false",
	)
	// Own process group (#277): with ansible_connection=local every module
	// runs as a forked child. On timeout the whole group gets SIGTERM, and
	// after killGrace Go kills ansible-playbook itself; whatever is left in
	// the group then is swept below, so no module keeps mutating the system
	// unowned after the API reported the timeout.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = killGrace

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	slog.Debug("ansible-playbook starting", "playbook", playbook, "timeout", r.Timeout)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ansible-playbook: %w", err)
	}

	var steps []TaskStep
	var lastTaskName string
	skipped, readErr := readLines(stdout, maxLineBytes, func(b []byte) {
		var line ndjsonLine
		if err := json.Unmarshal(b, &line); err != nil {
			return // skip non-JSON lines (deprecation warnings etc.)
		}
		step := TaskStep{Name: line.Task, Status: line.Status, Msg: line.Msg}
		steps = append(steps, step)
		lastTaskName = line.Task
		if onStep != nil {
			onStep(step)
		}
	})
	if skipped > 0 {
		slog.Warn("ansible-playbook output line over the size cap skipped", "playbook", playbook, "lines", skipped, "cap_bytes", maxLineBytes)
	}
	if readErr != nil {
		// Keep the child from blocking on a full pipe; Wait (or the
		// timeout) then settles the run.
		slog.Error("ansible-playbook output unreadable", "playbook", playbook, "err", readErr)
		_, _ = io.Copy(io.Discard, stdout)
	}

	runErr := cmd.Wait()
	elapsed := time.Since(start)

	if ctx.Err() == context.DeadlineExceeded {
		// ansible-playbook is reaped. Anything still in its group is an
		// orphaned module; while the group has members its ID can't have
		// been reused, so this can only reach our own leftovers (#277).
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		slog.Error("ansible-playbook timed out", "playbook", playbook, "timeout", r.Timeout)
		recordRun(playbookLabel, elapsed, true)
		return nil, fmt.Errorf("ansible-playbook %s: timed out after %s", playbook, r.Timeout)
	}

	out = &PlaybookOutput{steps: steps}

	// The exit code decides (#273): ansible-playbook exits 0 when every
	// failed task was tolerated (ignore_errors, or a rescue block that
	// recovered), so a "failed" step alone doesn't fail the operation.
	// On a non-zero exit the first failed step explains why.
	if runErr != nil {
		for _, s := range steps {
			if s.Status == "failed" || s.Status == "unreachable" {
				slog.Error("ansible-playbook task failed", "playbook", playbook, "duration_ms", elapsed.Milliseconds(), "task", s.Name)
				recordRun(playbookLabel, elapsed, true)
				return out, fmt.Errorf("task %q failed: %s", s.Name, s.Msg)
			}
		}
	}

	// Non-zero exit without a failed step (e.g. a syntax error).
	if runErr != nil {
		slog.Error("ansible-playbook exited non-zero", "playbook", playbook, "duration_ms", elapsed.Milliseconds(), "err", runErr, "stderr", stderr.String())
		recordRun(playbookLabel, elapsed, true)
		if lastTaskName != "" {
			return out, fmt.Errorf("ansible-playbook %s: %w (last task: %q)\nstderr: %s", playbook, runErr, lastTaskName, stderr.String())
		}
		return out, fmt.Errorf("ansible-playbook %s: %w\nstderr: %s", playbook, runErr, stderr.String())
	}

	slog.Info("ansible-playbook done", "playbook", playbook, "duration_ms", elapsed.Milliseconds())
	recordRun(playbookLabel, elapsed, false)
	return out, nil
}

// readLines calls fn for each newline-terminated line of r (without the line
// ending). A line longer than max is skipped and counted instead of ending
// the read: bufio.Scanner stops at ErrTooLong, after which nothing drained
// the pipe, ansible-playbook blocked on its next write and a healthy run was
// only released by the timeout (#277). io.EOF is not an error.
func readLines(r io.Reader, max int, fn func([]byte)) (skipped int, err error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var line []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong && len(line)+len(chunk) > max {
			tooLong, line = true, line[:0]
		}
		if !tooLong {
			line = append(line, chunk...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue // same line, more to come
		}
		if tooLong {
			skipped++
		} else if l := bytes.TrimRight(line, "\r\n"); len(l) > 0 {
			fn(l)
		}
		line, tooLong = line[:0], false
		if err != nil {
			if errors.Is(err, io.EOF) {
				return skipped, nil
			}
			return skipped, err
		}
	}
}

// RunAndGetStdout runs a playbook and returns the stdout of the named task.
// It looks up the task by name in the NDJSON step output.
func (r *Runner) RunAndGetStdout(ctx context.Context, playbook, taskName string, extraVars map[string]string) (string, error) {
	out, err := r.Run(ctx, playbook, extraVars)
	if err != nil {
		return "", err
	}
	for _, s := range out.steps {
		if s.Name == taskName {
			return s.Msg, nil
		}
	}
	return "", fmt.Errorf("task %q not found in playbook output", taskName)
}
