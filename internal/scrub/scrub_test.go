package scrub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/langerma/dumpstore/internal/scheduler"
)

type fakeSched struct {
	mu  sync.Mutex
	reg map[string]scheduler.TaskFunc
}

func (f *fakeSched) Register(id string, _ scheduler.Schedule, fn scheduler.TaskFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reg[id] = fn
}

func (f *fakeSched) Unregister(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.reg, id)
}

// fakeCmds answers commands from a map keyed by "name arg…"; unknown
// commands fail. Calls are recorded.
func fakeCmds(t *testing.T, answers map[string]string, fail map[string]bool) *[]string {
	t.Helper()
	var calls []string
	oldOut, oldCmd := runOut, runCmd
	t.Cleanup(func() { runOut, runCmd = oldOut, oldCmd })
	runOut = func(name string, args ...string) ([]byte, error) {
		c := strings.TrimSpace(name + " " + strings.Join(args, " "))
		calls = append(calls, c)
		if fail[c] {
			return nil, errors.New("exit status 1: " + c)
		}
		if out, ok := answers[c]; ok {
			return []byte(out), nil
		}
		return nil, errors.New("unexpected command: " + c)
	}
	// zpool scrub is a write (runCmd, #228); same recording and answers.
	runCmd = func(name string, args ...string) error {
		_, err := runOut(name, args...)
		return err
	}
	return &calls
}

func TestStoreRoundtripAndRollback(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Schedule{Pool: "tank", Cron: "0 3 * * 0", DebianPropBefore: "-"}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRun("tank", time.Unix(100, 0), "started", nil); err != nil {
		t.Fatal(err)
	}
	again, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if sc, ok := again.Get("tank"); !ok || sc.Cron != "0 3 * * 0" || sc.DebianPropBefore != "-" || sc.LastStatus != "started" {
		t.Fatalf("reloaded %+v (found %v)", sc, ok)
	}

	// A directory where the temp file's rename target is makes saving fail;
	// memory must keep the old state.
	blocked := filepath.Join(t.TempDir(), "state")
	s2, err := NewStore(blocked)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(blocked, fileName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s2.Put(Schedule{Pool: "tank", Cron: "0 3 * * 0"}); err == nil {
		t.Fatal("Put succeeded although the file can't be written")
	}
	if _, ok := s2.Get("tank"); ok {
		t.Fatal("failed Put left the schedule in memory")
	}
}

// TestRunSkipsActiveScrub: like the OS jobs, a scheduled run doesn't
// restart a scrub that is already in progress, and records each outcome.
func TestRunSkipsActiveScrub(t *testing.T) {
	for _, c := range []struct {
		name, status string
		fail         bool
		want         string
	}{
		{"idle pool is scrubbed", "  scan: scrub repaired 0B in 00:00:01", false, "started"},
		{"running scrub is left alone", "  scan: scrub in progress since Sun", false, "skipped"},
		{"zpool scrub fails", "  scan: none requested", true, "failed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := NewStore(t.TempDir())
			r := NewRunner(s, &fakeSched{reg: map[string]scheduler.TaskFunc{}})
			calls := fakeCmds(t, map[string]string{"zpool status tank": c.status, "zpool scrub tank": ""},
				map[string]bool{"zpool scrub tank": c.fail})
			if err := s.Put(Schedule{Pool: "tank", Cron: "0 3 * * 0"}); err != nil {
				t.Fatal(err)
			}
			r.Run(context.Background(), "tank")
			sc, _ := s.Get("tank")
			if sc.LastStatus != c.want || sc.LastRun.IsZero() {
				t.Fatalf("status %q (run %v), want %q", sc.LastStatus, sc.LastRun, c.want)
			}
			if scrubbed := slices.Contains(*calls, "zpool scrub tank"); scrubbed == (c.want == "skipped") {
				t.Fatalf("zpool scrub called=%v for %s: %v", scrubbed, c.want, *calls)
			}
		})
	}
}

func TestSetRemoveRegister(t *testing.T) {
	s, _ := NewStore(t.TempDir())
	fs := &fakeSched{reg: map[string]scheduler.TaskFunc{}}
	r := NewRunner(s, fs)
	if err := r.Set(Schedule{Pool: "tank", Cron: "not cron"}); err == nil {
		t.Fatal("invalid cron accepted")
	}
	if err := r.Set(Schedule{Pool: "tank", Cron: "0 3 * * 0"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := fs.reg["scrub.tank"]; !ok {
		t.Fatal("schedule not registered")
	}
	// A fresh runner over the same store registers it at startup.
	fs2 := &fakeSched{reg: map[string]scheduler.TaskFunc{}}
	NewRunner(s, fs2).LoadAndRegisterAll()
	if _, ok := fs2.reg["scrub.tank"]; !ok {
		t.Fatal("LoadAndRegisterAll didn't register the stored schedule")
	}
	if _, err := r.Remove("tank"); err != nil {
		t.Fatal(err)
	}
	if _, ok := fs.reg["scrub.tank"]; ok {
		t.Fatal("removed schedule still registered")
	}
	if _, err := r.Remove("tank"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Remove: %v, want ErrNotFound", err)
	}
}

// TestDetectZfsutils: Debian/Ubuntu's job covers every pool whose
// org.debian:periodic-scrub isn't "disable".
func TestDetectZfsutils(t *testing.T) {
	dir := t.TempDir()
	cron, script := filepath.Join(dir, "cron"), filepath.Join(dir, "scrub")
	for _, p := range []string{cron, script} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oc, os2, og := zfsutilsCron, zfsutilsScript, goos
	t.Cleanup(func() { zfsutilsCron, zfsutilsScript, goos = oc, os2, og })
	zfsutilsCron, zfsutilsScript, goos = cron, script, "linux"
	fakeCmds(t, map[string]string{
		"zfs get -H -o name,value org.debian:periodic-scrub tank backup": "tank\t-\nbackup\tdisable\n",
	}, nil)
	job := DetectOSJob([]string{"tank", "backup"})
	if job.Mechanism != "zfsutils" || !job.Active || !slices.Equal(job.Pools, []string{"tank"}) {
		t.Fatalf("job = %+v", job)
	}

	zfsutilsCron = filepath.Join(dir, "missing")
	if job := DetectOSJob([]string{"tank"}); job.Mechanism != "none" || job.Active {
		t.Fatalf("without the cron file: %+v", job)
	}
}

// TestDetectPeriodic: FreeBSD's settings are resolved like periodic(8):
// off, on for every pool, or on for a listed subset.
func TestDetectPeriodic(t *testing.T) {
	og := goos
	t.Cleanup(func() { goos = og })
	goos = "freebsd"
	const cmd = "sh -c"
	for _, c := range []struct {
		name, out string
		active    bool
		pools     []string
	}{
		{"off", "NO\n\n35\n", false, []string{}},
		{"all pools", "YES\n\n35\n", true, []string{"tank", "backup"}},
		{"listed pools", "YES\nbackup other\n20\n", true, []string{"backup"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := runOut
			t.Cleanup(func() { runOut = old })
			runOut = func(name string, args ...string) ([]byte, error) {
				if name+" "+args[0] != cmd {
					return nil, errors.New("unexpected")
				}
				return []byte(c.out), nil
			}
			job := DetectOSJob([]string{"tank", "backup"})
			if job.Mechanism != "periodic" || job.Active != c.active || !slices.Equal(job.Pools, c.pools) {
				t.Fatalf("job = %+v", job)
			}
		})
	}
}
