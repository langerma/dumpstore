package autosnap

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"dumpstore/internal/zfs"
)

// fakeZFS replaces runCmd/runOut, listSnapshots and listProps: the snapshot
// listing is the given lines, `zfs destroy` of a name in failDestroy fails,
// every command is recorded.
type fakeZFS struct {
	mu          sync.Mutex
	listing     []string
	failDestroy string
	cmds        []string
}

func installFake(t *testing.T, f *fakeZFS, props map[string]zfs.AutoSnapshotProps) {
	t.Helper()
	oldCmd, oldOut, oldSnaps, oldProps := runCmd, runOut, listSnapshots, listProps
	t.Cleanup(func() { runCmd, runOut, listSnapshots, listProps = oldCmd, oldOut, oldSnaps, oldProps })
	runOut = func(name string, args ...string) ([]byte, error) {
		return []byte(strings.Join(f.listing, "\n") + "\n"), nil
	}
	runCmd = func(name string, args ...string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		c := name + " " + strings.Join(args, " ")
		f.cmds = append(f.cmds, c)
		if f.failDestroy != "" && c == "zfs destroy "+f.failDestroy {
			return errors.New("dataset is busy")
		}
		return nil
	}
	listSnapshots = func() ([]zfs.Snapshot, error) { return []zfs.Snapshot{{Name: "tank/a@x"}}, nil }
	listProps = func() (map[string]zfs.AutoSnapshotProps, error) { return props, nil }
}

func (f *fakeZFS) destroyed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.cmds {
		if s, ok := strings.CutPrefix(c, "zfs destroy "); ok {
			out = append(out, s)
		}
	}
	return out
}

const h = "tank/data@zfs-auto-snap_hourly-2026-05-24-"

// TestPruneBucket drives the production prune path (#224): only the
// dataset's own snapshots of this bucket count, the oldest beyond keep go,
// and keep larger than the count or < 1 destroys nothing.
func TestPruneBucket(t *testing.T) {
	listing := []string{
		h + "1000", h + "1100",
		"tank/data@zfs-auto-snap_daily-2026-05-24-0000", // other bucket
		h + "1200",
		"tank/data@manual",                                    // not auto-snapshot
		"tank/data/child@zfs-auto-snap_hourly-2026-05-24-0900", // child dataset
		h + "1300",
	}
	for _, c := range []struct {
		name string
		keep int
		want []string
	}{
		{"keep 2 destroys the two oldest", 2, []string{h + "1000", h + "1100"}},
		{"keep larger than the count", 10, nil},
		{"keep equal to the count", 4, nil},
		{"keep 0 destroys nothing", 0, nil},
		{"negative keep destroys nothing", -1, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeZFS{listing: listing}
			installFake(t, f, nil)
			n, err := pruneBucket("tank/data", BucketHourly, c.keep)
			if err != nil {
				t.Fatal(err)
			}
			if got := f.destroyed(); !slices.Equal(got, c.want) || n != len(c.want) {
				t.Fatalf("destroyed %v (n=%d), want %v", got, n, c.want)
			}
		})
	}

	t.Run("a failed destroy stops and reports", func(t *testing.T) {
		f := &fakeZFS{listing: listing, failDestroy: h + "1000"}
		installFake(t, f, nil)
		if _, err := pruneBucket("tank/data", BucketHourly, 2); err == nil {
			t.Fatal("no error for a failed destroy")
		}
		if got := f.destroyed(); len(got) != 1 {
			t.Fatalf("kept destroying after a failure: %v", got)
		}
	})
}

// recordPub captures published payloads.
type recordPub struct {
	mu   sync.Mutex
	data map[string]any
}

func (p *recordPub) Publish(topic string, data any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.data[topic] = data
}

// TestProcessBucketUpstreamTrue covers #224 end to end: a dataset configured
// for zfs-auto-snapshot (hourly=true) is snapshotted and pruned to the
// upstream keep count, and the UI refresh publishes the real snapshot list,
// not null.
func TestProcessBucketUpstreamTrue(t *testing.T) {
	var listing []string
	for i := range 30 {
		listing = append(listing, h+fmt.Sprintf("%04d", i))
	}
	prop := func(v string) zfs.DatasetProp { return zfs.DatasetProp{Value: v} }
	f := &fakeZFS{listing: listing}
	installFake(t, f, map[string]zfs.AutoSnapshotProps{
		"tank/data": {Master: prop("true"), Hourly: prop("true")},
		"tank/off":  {Master: prop("true")}, // unset bucket: off (dumpstore's convention)
	})
	pub := &recordPub{data: map[string]any{}}
	r := New(nil, pub)
	r.processBucket(t.Context(), BucketHourly)

	var snapshots []string
	for _, c := range f.cmds {
		if s, ok := strings.CutPrefix(c, "zfs snapshot "); ok {
			snapshots = append(snapshots, s)
		}
	}
	if len(snapshots) != 1 || !strings.HasPrefix(snapshots[0], "tank/data@zfs-auto-snap_hourly-") {
		t.Fatalf("snapshots taken: %v, want one of tank/data", snapshots)
	}
	if got := f.destroyed(); len(got) != 30-24 {
		t.Fatalf("destroyed %d, want %d (upstream hourly keep 24)", len(got), 30-24)
	}
	if v, ok := pub.data["snapshot.query"]; !ok || v == nil {
		t.Fatalf("snapshot.query published %v, want the snapshot list", v)
	}
}

