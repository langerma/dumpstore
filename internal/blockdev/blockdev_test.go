package blockdev

import (
	"reflect"
	"testing"
)

func TestParseGeomDiskList(t *testing.T) {
	out := `Geom name: ada0
Providers:
1. Name: ada0
   Mediasize: 21474836480 (20G)
   Sectorsize: 512
   Mode: r2w2e3
   descr: VBOX HARDDISK
   ident: VB1234-5678
   rotationrate: unknown
   fwsectors: 63
   fwheads: 16

Geom name: ada1
Providers:
1. Name: ada1
   Mediasize: 10737418240 (10G)
   Sectorsize: 512
   Mode: r0w0e0
   descr: VBOX HARDDISK
`
	devs := parseGeomDiskList(out)
	want := []Device{
		{Name: "ada0", Path: "/dev/ada0", SizeBytes: 21474836480, Model: "VBOX HARDDISK"},
		{Name: "ada1", Path: "/dev/ada1", SizeBytes: 10737418240, Model: "VBOX HARDDISK"},
	}
	if !reflect.DeepEqual(devs, want) {
		t.Errorf("parseGeomDiskList = %+v, want %+v", devs, want)
	}
}

func TestParseGeomDiskListEmpty(t *testing.T) {
	if devs := parseGeomDiskList(""); len(devs) != 0 {
		t.Errorf("expected no devices, got %+v", devs)
	}
}

func TestVdevMatchesDevice(t *testing.T) {
	cases := []struct {
		vdev, dev string
		want      bool
	}{
		{"sdb", "sdb", true},
		{"sdb1", "sdb", true},
		{"sdb12", "sdb", true},
		{"sdba", "sdb", false},
		{"nvme0n1p2", "nvme0n1", true},
		{"nvme0n1", "nvme0n1", true},
		{"nvme0n12", "nvme0n1", false}, // namespace 12, not a partition (#236)
		{"nvme0n10", "nvme0n1", false},
		{"ada10", "ada1", false}, // #236: ada10 was a "partition" of ada1
		{"da10", "da1", false},
		{"da1p1", "da1", true},
		{"ada0s1", "ada0", true},  // MBR slice
		{"ada0s1a", "ada0", true}, // slice with BSD partition
		{"vtbd0s3", "vtbd0", true},
		{"mmcblk0p1", "mmcblk0", true},
		{"mmcblk01", "mmcblk0", false},
		{"ada0p3", "ada0", true},
		{"ada1", "ada0", false},
		{"sdc", "sdb", false},
		{"sd", "sdb", false},
	}
	for _, c := range cases {
		if got := vdevMatchesDevice(c.vdev, c.dev); got != c.want {
			t.Errorf("vdevMatchesDevice(%q, %q) = %v, want %v", c.vdev, c.dev, got, c.want)
		}
	}
}

func TestMarkInUse(t *testing.T) {
	devs := []Device{
		{Name: "sda", Path: "/dev/sda"},
		{Name: "sdb", Path: "/dev/sdb"},
		{Name: "sdc", Path: "/dev/sdc"},
	}
	// mirror-0 is a grouping vdev and matches nothing; sdb2 is a partition.
	MarkInUse(devs, map[string]string{
		"mirror-0": "tank",
		"sda":      "tank",
		"sdb2":     "tank",
	}, nil)
	if devs[0].InUseBy != "tank" {
		t.Errorf("sda InUseBy = %q, want tank", devs[0].InUseBy)
	}
	if devs[1].InUseBy != "tank" {
		t.Errorf("sdb InUseBy = %q, want tank", devs[1].InUseBy)
	}
	if devs[2].InUseBy != "" {
		t.Errorf("sdc InUseBy = %q, want empty", devs[2].InUseBy)
	}
}

// TestMarkInUseFreeBSDLabels covers #236: vdevs named by GEOM label
// (gpt/…, diskid/…) resolve to their disk through glabel status, and a
// free ada1 isn't marked in use because ada10 is.
func TestMarkInUseFreeBSDLabels(t *testing.T) {
	labels := parseGlabelStatus(`                                      Name  Status  Components
                              gpt/data0     N/A  ada0p3
                  diskid/DISK-S3Z8NB0K     N/A  ada2
                            iso9660/CIDATA     N/A  cd0
`)
	if labels["gpt/data0"] != "ada0p3" || labels["diskid/DISK-S3Z8NB0K"] != "ada2" {
		t.Fatalf("labels = %v", labels)
	}
	devs := []Device{{Name: "ada0"}, {Name: "ada1"}, {Name: "ada2"}, {Name: "ada10"}}
	MarkInUse(devs, map[string]string{
		"gpt/data0":            "tank",
		"diskid/DISK-S3Z8NB0K": "backup",
		"ada10":                "scratch",
	}, labels)
	want := []string{"tank", "", "backup", "scratch"}
	for i, d := range devs {
		if d.InUseBy != want[i] {
			t.Errorf("%s InUseBy = %q, want %q", d.Name, d.InUseBy, want[i])
		}
	}
}

// TestParseGeomDiskListSkipsOptical: cd0 was offered as a pool disk (#236).
func TestParseGeomDiskListSkipsOptical(t *testing.T) {
	devs := parseGeomDiskList("Geom name: vtbd0\nMediasize: 1024 (1K)\n\nGeom name: cd0\nMediasize: 2048 (2K)\n\nGeom name: vtbd1\n")
	if len(devs) != 2 || devs[0].Name != "vtbd0" || devs[1].Name != "vtbd1" {
		t.Fatalf("devs = %+v", devs)
	}
}
