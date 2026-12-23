package replication

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Recorded on the Linux dev VM (#316): two task snapshots and a manual one
// on a dataset with a child; the newer task snapshot held recursively by
// dumpstore-repl, the older one by another tool ("keepme").
const (
	vmSnapshotRefs = "tank/itest316@dumpstore-repl-t1-2026-12-23_00-00-00\t1\n" +
		"tank/itest316@dumpstore-repl-t1-2026-12-23_01-00-00\t1\n" +
		"tank/itest316@manual\t0\n" +
		"tank/itest316/child@dumpstore-repl-t1-2026-12-23_00-00-00\t0\n" +
		"tank/itest316/child@dumpstore-repl-t1-2026-12-23_01-00-00\t1\n"
	vmHolds = "tank/itest316@dumpstore-repl-t1-2026-12-23_00-00-00\tkeepme\tWed Dec 23 10:19 2026\n" +
		"tank/itest316@dumpstore-repl-t1-2026-12-23_01-00-00\tdumpstore-repl\tWed Dec 23 10:19 2026\n" +
		"tank/itest316/child@dumpstore-repl-t1-2026-12-23_01-00-00\tdumpstore-repl\tWed Dec 23 10:19 2026\n"
)

// fakeHoldsZFS answers `zfs list … userrefs` with list and `zfs holds -H`
// with holds, recording every command.
func fakeHoldsZFS(t *testing.T, list, holds string) *cmdLog {
	t.Helper()
	log := &cmdLog{}
	oldOut, oldCmd := runOut, runCmd
	t.Cleanup(func() { runOut, runCmd = oldOut, oldCmd })
	runOut = func(name string, args ...string) ([]byte, error) {
		log.record(name, args)
		if len(args) > 0 && args[0] == "holds" {
			// Like zfs, report only the snapshots asked about.
			var b strings.Builder
			for line := range strings.SplitSeq(holds, "\n") {
				if name, _, ok := strings.Cut(line, "\t"); ok && slices.Contains(args[2:], name) {
					b.WriteString(line + "\n")
				}
			}
			return []byte(b.String()), nil
		}
		return []byte(list), nil
	}
	runCmd = func(name string, args ...string) error {
		log.record(name, args)
		return nil
	}
	return log
}

func TestReleaseOrphanedHolds(t *testing.T) {
	log := fakeHoldsZFS(t, vmSnapshotRefs, vmHolds)
	(&Runner{}).releaseOrphanedHolds()

	want := []string{
		"zfs list -H -t snapshot -o name,userrefs",
		// Only replication snapshots that hold anything are asked about.
		"zfs holds -H tank/itest316@dumpstore-repl-t1-2026-12-23_00-00-00 " +
			"tank/itest316@dumpstore-repl-t1-2026-12-23_01-00-00 " +
			"tank/itest316/child@dumpstore-repl-t1-2026-12-23_01-00-00",
		// Only our tag is released; keepme stays.
		"zfs release dumpstore-repl tank/itest316@dumpstore-repl-t1-2026-12-23_01-00-00 " +
			"tank/itest316/child@dumpstore-repl-t1-2026-12-23_01-00-00",
	}
	if got := log.all(); !slices.Equal(got, want) {
		t.Errorf("commands:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// No replication snapshot holds anything — the usual startup: one listing,
// nothing else.
func TestReleaseOrphanedHoldsNothingHeld(t *testing.T) {
	log := fakeHoldsZFS(t, "tank/a@dumpstore-repl-t1-x\t0\ntank/a@manual\t2\n", "")
	(&Runner{}).releaseOrphanedHolds()
	if got := log.all(); len(got) != 1 {
		t.Errorf("want only the listing, got %q", got)
	}
}

// Many held snapshots are handled in batches of holdBatch, not one process
// per snapshot (#316).
func TestReleaseOrphanedHoldsBatches(t *testing.T) {
	var list, holds strings.Builder
	const n = 250
	for i := range n {
		name := fmt.Sprintf("tank/a@dumpstore-repl-t1-%03d", i)
		fmt.Fprintf(&list, "%s\t1\n", name)
		fmt.Fprintf(&holds, "%s\t%s\tWed Dec 23 10:19 2026\n", name, HoldTag)
	}
	log := fakeHoldsZFS(t, list.String(), holds.String())
	(&Runner{}).releaseOrphanedHolds()

	calls := map[string]int{}
	for _, c := range log.all() {
		calls[strings.Fields(c)[1]]++
	}
	// 250 snapshots: 1 listing, 3 holds batches, 3 release batches.
	if calls["list"] != 1 || calls["holds"] != 3 || calls["release"] != 3 {
		t.Errorf("calls = %v, want list 1, holds 3, release 3", calls)
	}
	released := 0
	for _, c := range log.all() {
		if strings.HasPrefix(c, "zfs release ") {
			released += len(strings.Fields(c)) - 3
		}
	}
	if released != n {
		t.Errorf("released %d snapshots, want %d", released, n)
	}
}

func TestParseHolds(t *testing.T) {
	got := parseHolds(vmHolds, HoldTag)
	want := []string{
		"tank/itest316@dumpstore-repl-t1-2026-12-23_01-00-00",
		"tank/itest316/child@dumpstore-repl-t1-2026-12-23_01-00-00",
	}
	if !slices.Equal(got, want) {
		t.Errorf("parseHolds = %q, want %q", got, want)
	}
}
