package api

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// TestSafeMountpoint covers #220: root chown/setfacl must not run on an
// unmounted dataset's mountpoint, or on a mountpoint path that is a
// symlink — a local user who owns the parent directory could plant one and
// redirect the root operation to any file.
func TestSafeMountpoint(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "data")
	link := filepath.Join(dir, "link")
	file := filepath.Join(dir, "file")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc", link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mounted := true
	old := datasetMounted
	datasetMounted = func(string) (bool, error) { return mounted, nil }
	t.Cleanup(func() { datasetMounted = old })

	for _, c := range []struct {
		name     string
		mp       string
		mounted  bool
		wantCode int // 0: allowed
	}{
		{"mounted plain directory", real, true, 0},
		{"not mounted", real, false, http.StatusConflict},
		{"mountpoint is a symlink", link, true, http.StatusConflict},
		{"mountpoint is a file", file, true, http.StatusConflict},
		{"mountpoint missing", filepath.Join(dir, "gone"), true, http.StatusConflict},
		{"no mountpoint", "none", true, http.StatusBadRequest},
		{"legacy", "legacy", true, http.StatusBadRequest},
	} {
		mounted = c.mounted
		err := safeMountpoint("tank/x", c.mp)
		if c.wantCode == 0 {
			if err != nil {
				t.Errorf("%s: %v, want allowed", c.name, err)
			}
			continue
		}
		var he *httpError
		if !errors.As(err, &he) || he.code != c.wantCode {
			t.Errorf("%s: err = %v, want HTTP %d", c.name, err, c.wantCode)
		}
	}
}
