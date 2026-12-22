package zfs

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDevZFSStub runs the readers against dev/bin/zfs and dev/bin/zpool,
// the `make dev` mocks. The zfs stub had fallen behind ListDatasets' -o
// list (sharenfs, sharesmb, acltype were added), so every line was skipped
// and the dev UI showed "No datasets found" (#285, same drift as #279).
func TestDevZFSStub(t *testing.T) {
	devBin, err := filepath.Abs("../../dev/bin")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", devBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ds, err := ListDatasets()
	if err != nil {
		t.Fatal(err)
	}
	var data *Dataset
	for i := range ds {
		if ds[i].Name == "tank/data" {
			data = &ds[i]
		}
	}
	if len(ds) < 5 || data == nil || data.Mountpoint != "/mnt/data" {
		t.Fatalf("ListDatasets via the stub = %+v, want the stub's datasets incl. tank/data at /mnt/data", ds)
	}
	if snaps, err := ListSnapshots(); err != nil || len(snaps) == 0 {
		t.Fatalf("ListSnapshots via the stub: %v, %d snapshots", err, len(snaps))
	}
	if pools, err := ListPools(); err != nil || len(pools) == 0 {
		t.Fatalf("ListPools via the stub: %v, %d pools", err, len(pools))
	}
}
