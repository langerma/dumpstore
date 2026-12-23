package system

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// fakeShells points shellsFile at a temp /etc/shells and noLoginShells at
// a real nologin, a symlink to it (merged-/usr /sbin/nologin) and a missing
// false.
func fakeShells(t *testing.T) (nologin, link, missing string) {
	t.Helper()
	dir := t.TempDir()
	shells := filepath.Join(dir, "shells")
	if err := os.WriteFile(shells, []byte("# comment\n/bin/sh\n\n/bin/bash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nologin = filepath.Join(dir, "usr-sbin-nologin")
	if err := os.WriteFile(nologin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(dir, "sbin-nologin")
	if err := os.Symlink(nologin, link); err != nil {
		t.Fatal(err)
	}
	missing = filepath.Join(dir, "bin-false")

	oldFile, oldNoLogin := shellsFile, noLoginShells
	shellsFile, noLoginShells = shells, []string{nologin, link, missing}
	t.Cleanup(func() { shellsFile, noLoginShells = oldFile, oldNoLogin })
	return nologin, link, missing
}

func TestListShells(t *testing.T) {
	nologin, _, _ := fakeShells(t)
	want := []string{"/bin/sh", "/bin/bash", nologin}
	if got := ListShells(); !reflect.DeepEqual(got, want) {
		t.Errorf("ListShells = %q, want %q (symlinked duplicate and missing shell left out)", got, want)
	}
}

func TestValidShell(t *testing.T) {
	nologin, link, missing := fakeShells(t)
	for sh, want := range map[string]bool{
		"/bin/sh":       true,  // listed
		nologin:         true,  // installed no-login shell
		link:            true,  // installed, only hidden from the list as a duplicate
		missing:         false, // a no-login shell that isn't installed
		"/tmp/evil":     false, // #315: any absolute path used to pass
		"/usr/bin/sync": false,
	} {
		if got := ValidShell(sh); got != want {
			t.Errorf("ValidShell(%q) = %v, want %v", sh, got, want)
		}
	}
}
