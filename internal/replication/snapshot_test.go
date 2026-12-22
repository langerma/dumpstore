package replication

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// cmdLog records zfs/ssh invocations. Safe for concurrent use: the runner
// mutates state from its own goroutine (afterJob), which the runner tests
// below exercise.
type cmdLog struct {
	mu   sync.Mutex
	cmds []string
}

func (l *cmdLog) record(name string, args []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cmds = append(l.cmds, name+" "+strings.Join(args, " "))
}

func (l *cmdLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.cmds...)
}

func (l *cmdLog) contains(s string) bool {
	for _, c := range l.all() {
		if c == s {
			return true
		}
	}
	return false
}

// fakeZFS replaces runOut/runCmd: list returns the given snapshot names, every
// other command is recorded; destroy fails for names in busy.
func fakeZFS(t *testing.T, list []string, busy ...string) *cmdLog {
	t.Helper()
	log := &cmdLog{}
	oldOut, oldCmd := runOut, runCmd
	t.Cleanup(func() { runOut, runCmd = oldOut, oldCmd })
	runOut = func(name string, args ...string) ([]byte, error) {
		return []byte(strings.Join(list, "\n") + "\n"), nil
	}
	runCmd = func(name string, args ...string) error {
		c := name + " " + strings.Join(args, " ")
		log.record(name, args)
		for _, b := range busy {
			if strings.HasSuffix(c, " "+b) {
				return errors.New("dataset is busy")
			}
		}
		return nil
	}
	return log
}

// fakeZFSPerDataset keys `zfs list` output by the dataset argument — the last
// argument of the list commands — so source and target listings can differ.
// Unlisted datasets report "does not exist", like an uninitialised target.
func fakeZFSPerDataset(t *testing.T, byDataset map[string][]string) *cmdLog {
	t.Helper()
	log := &cmdLog{}
	oldOut, oldCmd := runOut, runCmd
	t.Cleanup(func() { runOut, runCmd = oldOut, oldCmd })
	runOut = func(name string, args ...string) ([]byte, error) {
		ds := args[len(args)-1]
		list, ok := byDataset[ds]
		if !ok {
			return nil, fmt.Errorf("%s: dataset does not exist", ds)
		}
		return []byte(strings.Join(list, "\n") + "\n"), nil
	}
	runCmd = func(name string, args ...string) error {
		log.record(name, args)
		return nil
	}
	return log
}

const (
	task  = "aaaaaaaaaaaaaaaa"
	other = "bbbbbbbbbbbbbbbb"
)

func own(ts string) string    { return "tank/data@dumpstore-repl-" + task + "-" + ts }
func their(ts string) string  { return "tank/data@dumpstore-repl-" + other + "-" + ts }
func legacy(ts string) string { return "tank/data@dumpstore-repl-" + ts }

func TestSnapNameCarriesTaskID(t *testing.T) {
	got := snapName(time.Date(2026, 11, 23, 9, 30, 0, 0, time.UTC), task)
	if got != "dumpstore-repl-"+task+"-2026-11-23_09-30-00" {
		t.Fatalf("snapName = %q", got)
	}
}

func TestPruneSourceOnlyOwnOldest(t *testing.T) {
	list := []string{ // oldest first, as `zfs list -s creation`
		legacy("20261101T000000Z"),
		own("2026-11-02_00-00-00"),
		their("2026-11-02_00-00-01"),
		own("2026-11-03_00-00-00"),
		own("2026-11-04_00-00-00"),
		their("2026-11-04_00-00-01"),
		own("2026-11-05_00-00-00"),
		"tank/data@manual",
		"tank/data/child@dumpstore-repl-" + task + "-2026-11-02_00-00-00", // child: not this dataset
	}
	cmds := fakeZFS(t, list)
	destroyed, err := pruneSource("tank/data", task, false, 2, own("2026-11-05_00-00-00"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{own("2026-11-02_00-00-00"), own("2026-11-03_00-00-00")}
	if !slices.Equal(destroyed, want) {
		t.Fatalf("destroyed %v, want %v", destroyed, want)
	}
	for _, c := range cmds.all() {
		if strings.Contains(c, other) || strings.Contains(c, "@manual") || !strings.Contains(c, "@dumpstore-repl-"+task+"-") {
			t.Errorf("destroyed something not its own: %q", c)
		}
		if strings.Contains(c, " -r ") {
			t.Errorf("non-recursive task used -r: %q", c)
		}
	}
}

func TestPruneSourceNeverDestroysKeep(t *testing.T) {
	// keep is unusually not the newest (e.g. a later run's snapshot appeared);
	// it must survive anyway.
	list := []string{own("2026-11-01_00-00-00"), own("2026-11-02_00-00-00"), own("2026-11-03_00-00-00")}
	fakeZFS(t, list)
	destroyed, err := pruneSource("tank/data", task, false, 1, own("2026-11-01_00-00-00"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(destroyed, []string{own("2026-11-02_00-00-00")}) {
		t.Fatalf("destroyed %v", destroyed)
	}
}

func TestPruneSourceRetainAtLeastOne(t *testing.T) {
	list := []string{own("2026-11-01_00-00-00"), own("2026-11-02_00-00-00")}
	fakeZFS(t, list)
	for _, retain := range []int{0, -3} {
		destroyed, err := pruneSource("tank/data", task, false, retain, own("2026-11-02_00-00-00"))
		if err != nil || !slices.Equal(destroyed, []string{own("2026-11-01_00-00-00")}) {
			t.Errorf("retain %d: destroyed %v, err %v — the newest snapshot must survive", retain, destroyed, err)
		}
	}
}

func TestPruneSourceRecursiveUsesR(t *testing.T) {
	list := []string{own("2026-11-01_00-00-00"), own("2026-11-02_00-00-00")}
	cmds := fakeZFS(t, list)
	if _, err := pruneSource("tank/data", task, true, 1, own("2026-11-02_00-00-00")); err != nil {
		t.Fatal(err)
	}
	all := cmds.all()
	if len(all) != 1 || all[0] != "zfs destroy -r "+own("2026-11-01_00-00-00") {
		t.Fatalf("commands %v", all)
	}
}

func TestPruneSourceSkipsBusyAndContinues(t *testing.T) {
	list := []string{own("2026-11-01_00-00-00"), own("2026-11-02_00-00-00"), own("2026-11-03_00-00-00")}
	fakeZFS(t, list, own("2026-11-01_00-00-00"))
	destroyed, err := pruneSource("tank/data", task, false, 1, own("2026-11-03_00-00-00"))
	if err == nil || !strings.Contains(err.Error(), "busy") {
		t.Errorf("err = %v, want the busy error reported", err)
	}
	if !slices.Equal(destroyed, []string{own("2026-11-02_00-00-00")}) {
		t.Fatalf("destroyed %v, want the non-busy one", destroyed)
	}
}

func TestPruneSourceNothingToDo(t *testing.T) {
	cmds := fakeZFS(t, []string{legacy("20261101T000000Z"), their("2026-11-02_00-00-00"), own("2026-11-03_00-00-00")})
	destroyed, err := pruneSource("tank/data", task, false, 1, own("2026-11-03_00-00-00"))
	if err != nil || len(destroyed) != 0 || len(cmds.all()) != 0 {
		t.Fatalf("destroyed %v, cmds %v, err %v", destroyed, cmds.all(), err)
	}
}

func TestFindLastCommonPicksNewestCommonLabel(t *testing.T) {
	fakeZFSPerDataset(t, map[string][]string{
		"tank/data": {
			"tank/data@dumpstore-repl-2026-11-01_00-00-00",
			"tank/data@dumpstore-repl-2026-11-02_00-00-00",
			"tank/data@dumpstore-repl-2026-11-03_00-00-00", // newest — target never received it
		},
		"tank/backup": {
			"tank/backup@dumpstore-repl-2026-11-01_00-00-00",
			"tank/backup@dumpstore-repl-2026-11-02_00-00-00",
		},
	})
	got, err := findLastCommon("tank/data", "tank/backup", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := "tank/data@dumpstore-repl-2026-11-02_00-00-00"; got != want {
		t.Fatalf("findLastCommon = %q, want %q", got, want)
	}
}

func TestFindLastCommonNoOverlap(t *testing.T) {
	fakeZFSPerDataset(t, map[string][]string{
		"tank/data":   {"tank/data@dumpstore-repl-a"},
		"tank/backup": {"tank/backup@dumpstore-repl-z"},
	})
	got, err := findLastCommon("tank/data", "tank/backup", "")
	if err != nil || got != "" {
		t.Fatalf("findLastCommon = %q, err %v; want empty with no error", got, err)
	}
}

func TestFindLastCommonMissingTarget(t *testing.T) {
	// An uninitialised target: the listing fails with "does not exist" and
	// the first run must proceed as a full send rather than erroring.
	fakeZFSPerDataset(t, map[string][]string{
		"tank/data": {"tank/data@dumpstore-repl-a"},
	})
	got, err := findLastCommon("tank/data", "tank/backup", "")
	if err != nil || got != "" {
		t.Fatalf("findLastCommon = %q, err %v; want empty with no error", got, err)
	}
}

func TestPruneTargetRemovesOldest(t *testing.T) {
	list := []string{
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-01_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-02_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-03_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-04_00-00-00",
	}
	cmds := fakeZFS(t, list)
	destroyed, err := pruneTarget("tank/backup", "", "1a2b3c4d", list[3], 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(destroyed, list[:2]) {
		t.Fatalf("destroyed %v, want %v", destroyed, list[:2])
	}
	for _, c := range cmds.all() {
		if strings.Contains(c, " -r ") {
			t.Errorf("non-recursive task used -r: %q", c)
		}
	}
}

func TestPruneTargetScopedToOwnTask(t *testing.T) {
	// Several tasks may share one destination: task A's prune must never
	// touch task B's snapshots — B's newest is its incremental base, and
	// destroying it forces a full resend into the shared target (#221 on
	// the target side).
	own := []string{
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-01_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-02_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-03_00-00-00",
	}
	others := []string{
		"tank/backup@dumpstore-repl-9f8e7d6c-2026-11-02_00-00-00",
		"tank/backup@dumpstore-repl-9f8e7d6c-2026-11-03_00-00-00",
	}
	fakeZFS(t, append(append([]string{}, own...), others...))
	destroyed, err := pruneTarget("tank/backup", "", "1a2b3c4d", own[2], 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := own[:2]; !slices.Equal(destroyed, want) {
		t.Fatalf("destroyed %v, want %v", destroyed, want)
	}
}

func TestPruneTargetKeepsIncrementalBase(t *testing.T) {
	// keep — the snapshot just received — is never destroyed, even when a
	// skewed creation order would place it inside the excess window.
	list := []string{
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-01_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-02_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-03_00-00-00",
	}
	keep := "tank/backup@dumpstore-repl-1a2b3c4d-2026-11-02_00-00-00"
	fakeZFS(t, list)
	destroyed, err := pruneTarget("tank/backup", "", "1a2b3c4d", keep, 1, false)
	if err != nil || !slices.Equal(destroyed, list[:1]) {
		t.Fatalf("destroyed %v, err %v — the incremental base must survive", destroyed, err)
	}
}

func TestPruneTargetRetainAtLeastOne(t *testing.T) {
	// retention_count 0 must never destroy everything (#222): the newest
	// snapshot is the incremental base for the next run.
	list := []string{
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-01_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-02_00-00-00",
	}
	for _, retain := range []int{0, -3} {
		fakeZFS(t, list)
		destroyed, err := pruneTarget("tank/backup", "", "1a2b3c4d", "", retain, false)
		if err != nil || !slices.Equal(destroyed, list[:1]) {
			t.Errorf("retain %d: destroyed %v, err %v — the newest snapshot must survive", retain, destroyed, err)
		}
	}
}

func TestPruneTargetRecursiveDestroysWithR(t *testing.T) {
	// Recursive tasks snapshot with -r; destroying the parent with -r also
	// takes the child snapshots on the target (#222).
	list := []string{
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-01_00-00-00",
		"tank/backup@dumpstore-repl-1a2b3c4d-2026-11-02_00-00-00",
	}
	cmds := fakeZFS(t, list)
	if _, err := pruneTarget("tank/backup", "", "1a2b3c4d", "", 1, true); err != nil {
		t.Fatal(err)
	}
	want := "zfs destroy -r tank/backup@dumpstore-repl-1a2b3c4d-2026-11-01_00-00-00"
	all := cmds.all()
	if len(all) != 1 || all[0] != want {
		t.Fatalf("commands %v, want [%q]", all, want)
	}
}
