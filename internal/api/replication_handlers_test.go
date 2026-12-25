package api

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/langerma/dumpstore/internal/replication"
)

// TestCheckReplicationPair covers #222: a local target inside the source's
// subtree (or equal to it) would replicate into itself on every run.
func TestCheckReplicationPair(t *testing.T) {
	cases := []struct {
		name   string
		task   replication.Task
		wantOK bool
	}{
		{"different pools", replication.Task{Source: "tank/data", Target: "backup/data"}, true},
		{"sibling datasets", replication.Task{Source: "tank/data", Target: "tank/backup"}, true},
		{"shared prefix is not a subtree", replication.Task{Source: "tank/data", Target: "tank/database"}, true},
		{"same dataset", replication.Task{Source: "tank/data", Target: "tank/data"}, false},
		{"child of source", replication.Task{Source: "tank/data", Target: "tank/data/child"}, false},
		{"deep descendant", replication.Task{Source: "tank/data", Target: "tank/data/a/b"}, false},
		{"remote target is not checked", replication.Task{Source: "tank/data", Target: "tank/data", Remote: "user@host"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkReplicationPair(tc.task)
			if tc.wantOK {
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("want an error, got nil")
			}
			if !strings.Contains(err.Error(), "target") {
				t.Errorf("error should mention the target: %v", err)
			}
		})
	}
}

// TestListReplicationKeepsLatestRun covers #321: the list used to strip
// last_runs entirely, so the Replication tab's "Last run" always said
// "never". It now carries exactly the latest run; tasks without runs have
// none.
func TestListReplicationKeepsLatestRun(t *testing.T) {
	store, err := replication.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ran, err := store.Create(replication.Task{Name: "ran", Source: "tank/a", Target: "backup/a", Schedule: "0 3 * * *", RetentionCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(replication.Task{Name: "idle", Source: "tank/b", Target: "backup/b", Schedule: "0 3 * * *", RetentionCount: 1}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	for i, status := range []string{"failed", "success"} {
		rec := replication.RunRecord{JobID: "job" + status, StartedAt: start.Add(time.Duration(i) * time.Minute), Status: status}
		if err := store.AppendRun(ran.ID, rec); err != nil {
			t.Fatal(err)
		}
	}

	h := &Handler{repl: replication.NewRunner(store, nil, nil, nil)}
	tasks, err := h.listReplication(context.Background(), struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("got %d tasks, want 2", len(tasks))
	}
	for _, task := range tasks {
		switch task.Name {
		case "ran":
			if len(task.LastRuns) != 1 || task.LastRuns[0].Status != "success" {
				t.Errorf("ran: last_runs = %+v, want only the latest (success) run", task.LastRuns)
			}
		case "idle":
			if len(task.LastRuns) != 0 {
				t.Errorf("idle: last_runs = %+v, want none", task.LastRuns)
			}
		}
	}

	// The full history is untouched in the store.
	full, err := store.Get(ran.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.LastRuns) != 2 {
		t.Errorf("store history = %d runs, want 2", len(full.LastRuns))
	}
}
