package api

import (
	"strings"
	"testing"

	"dumpstore/internal/replication"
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
