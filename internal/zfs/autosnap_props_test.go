package zfs

import (
	"os"
	"path/filepath"
	"testing"
)

// TestListAutoSnapshotPropsSingleGet covers #224: the properties come from
// one `zfs get -t filesystem,volume` with no dataset names. A `zfs list`
// followed by `zfs get <every name>` failed the whole auto-snapshot tick
// when a dataset was renamed or destroyed in between.
func TestListAutoSnapshotPropsSingleGet(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
[ "$1" = get ] && [ "$2" = -H ] && [ "$3" = -t ] && [ "$4" = filesystem,volume ] && [ "$#" -eq 5 ] || {
  echo "unexpected: zfs $*" >&2; exit 1; }
printf 'tank/a\tcom.sun:auto-snapshot\ttrue\tlocal\n'
printf 'tank/a\tcom.sun:auto-snapshot:hourly\t24\tlocal\n'
printf 'tank/b\tcom.sun:auto-snapshot\ttrue\tinherited from tank\n'
printf 'tank/b\tcom.sun:auto-snapshot:daily\t-\t-\n'
`
	if err := os.WriteFile(filepath.Join(bin, "zfs"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	props, err := ListAutoSnapshotProps()
	if err != nil {
		t.Fatal(err)
	}
	if len(props) != 2 || props["tank/a"].Hourly.Value != "24" || props["tank/b"].Master.Source != "inherited from tank" {
		t.Fatalf("props = %+v", props)
	}
}
