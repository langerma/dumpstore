package smart

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeSmartctl puts a smartctl stub on PATH. `--scan` prints scan; `-a DEV`
// prints the fixture for DEV's base name (a missing fixture means no output
// and exit 4, like a device smartctl can't open). The stub sees "-j" first.
func fakeSmartctl(t *testing.T, scan string, drives map[string]string) {
	t.Helper()
	bin, fx := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(fx, "scan"), []byte(scan), 0o644); err != nil {
		t.Fatal(err)
	}
	for dev, out := range drives {
		if err := os.WriteFile(filepath.Join(fx, filepath.Base(dev)), []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
shift # -j
case "$1" in
  --scan) cat "` + fx + `/scan" ;;
  -a) f="` + fx + `/$(basename "$2")"; [ -f "$f" ] && cat "$f" && exit 0; exit 4 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "smartctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

const scanThree = `{"devices":[{"name":"/dev/sda"},{"name":"/dev/nvme0"},{"name":"/dev/sdb"},{"name":"/dev/sdc"}]}`

const ataDrive = `smartctl 7.4: warning: some firmware chatter before the JSON
{"device":{"name":"/dev/sda","protocol":"ATA"},"model_name":"WDC WD40","serial_number":"WD-1",
 "user_capacity":{"bytes":4000787030016},"temperature":{"current":34},"power_on_time":{"hours":12345},
 "smart_status":{"passed":true},
 "ata_smart_attributes":{"table":[{"id":5,"raw":{"value":8}},{"id":9,"raw":{"value":12345}},
   {"id":197,"raw":{"value":2}},{"id":198,"raw":{"value":1}}]}}`

const nvmeDrive = `{"device":{"name":"/dev/nvme0","protocol":"NVMe"},"model_name":"Samsung 980",
 "serial_number":"S1","smart_status":{"passed":false},
 "nvme_smart_health_information_log":{"media_errors":3}}`

// TestCollectParsesAndSkipsBadDrives: smartctl output is external input. A
// device with malformed JSON or no output is skipped; the others are still
// reported, with the fields mapped (#283).
func TestCollectParsesAndSkipsBadDrives(t *testing.T) {
	fakeSmartctl(t, scanThree, map[string]string{
		"/dev/sda":   ataDrive,
		"/dev/nvme0": nvmeDrive,
		"/dev/sdb":   `{"device":{"name":"/dev/sdb"}, "model_name": "trunc`, // cut off mid-JSON
		// /dev/sdc: no fixture → no output, exit 4
	})
	res := Collect()
	if !res.Available {
		t.Fatal("Available = false with smartctl on PATH")
	}
	if len(res.Drives) != 2 {
		t.Fatalf("drives = %+v, want sda and nvme0 only", res.Drives)
	}
	ata, nvme := res.Drives[0], res.Drives[1]
	want := DriveInfo{
		Device: "/dev/sda", Model: "WDC WD40", Serial: "WD-1", Protocol: "ATA",
		CapacityBytes: 4000787030016, TempC: 34, PowerOnHours: 12345, Passed: true,
		ReallocatedSectors: 8, PendingSectors: 2, UncorrectableErrors: 1,
	}
	if ata != want {
		t.Errorf("ATA drive = %+v\nwant %+v", ata, want)
	}
	if nvme.Device != "/dev/nvme0" || nvme.Protocol != "NVMe" || nvme.MediaErrors != 3 || nvme.Passed {
		t.Errorf("NVMe drive = %+v, want media_errors 3, not passed", nvme)
	}
}

// TestCollectGarbledScan: unusable --scan output is reported as "smartctl
// present, no drives" — an empty list, never nil (the API returns it as []).
func TestCollectGarbledScan(t *testing.T) {
	for name, scan := range map[string]string{
		"not json":   "smartctl: unknown option --scan\n",
		"empty":      "",
		"truncated":  `{"devices":[{"name":"/dev/sda"`,
		"no devices": `{"devices":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			fakeSmartctl(t, scan, nil)
			res := Collect()
			if !res.Available || res.Drives == nil || len(res.Drives) != 0 {
				t.Fatalf("Collect() = %+v, want available with an empty (non-nil) drive list", res)
			}
		})
	}
}

// TestCollectWithoutSmartctl: no smartctl on PATH means unavailable.
func TestCollectWithoutSmartctl(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if res := Collect(); res.Available {
		t.Fatalf("Collect() = %+v, want unavailable", res)
	}
}
