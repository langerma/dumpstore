package blockdev

import (
	"os"
	"path/filepath"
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

// Recorded on the Linux dev VM (Ubuntu 24.04, #320): vda holds /, /boot
// and /boot/efi; vdb is a pool member; swap was enabled on vdc and an LVM
// volume created on vdd to capture their real output.
const linuxMountinfo = `32 1 253:1 / / rw,relatime shared:1 - ext4 /dev/vda1 rw,discard,errors=remount-ro,commit=30
48 32 259:0 / /boot rw,relatime shared:30 - ext4 /dev/vda16 rw
50 48 253:15 / /boot/efi rw,relatime shared:47 - vfat /dev/vda15 rw,fmask=0077,dmask=0077,codepage=437,iocharset=iso8859-1,shortname=mixed,errors=remount-ro
67 32 11:0 / /mnt/lima-cidata ro,relatime shared:306 - iso9660 /dev/sr0 ro,nojoliet,overriderockperm,check=s,map=n,blocksize=2048,uid=0,dmode=700,fmode=700,iocharset=utf8
360 32 0:53 / /tank rw,relatime shared:308 - zfs tank rw,xattr,noacl,casesensitive
383 360 0:54 / /tank/data rw,relatime shared:354 - zfs tank/data rw,xattr,noacl,casesensitive
`

const linuxSwaps = `Filename				Type		Size		Used		Priority
/dev/vdc                                partition	1048572		0		-2
`

// fakeSysfs builds the /sys/block layout of the recorded VM under a temp dir.
func fakeSysfs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkdir := func(rel string) {
		if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for disk, nodes := range map[string]map[string]string{
		"vda": {"vda": "253:0", "vda1": "253:1", "vda15": "253:15", "vda16": "259:0"},
		"vdb": {"vdb": "253:16", "vdb1": "253:17", "vdb9": "253:25"},
		"vdc": {"vdc": "253:32"},
		"vdd": {"vdd": "253:48"},
		"vde": {"vde": "253:64"},
		"sr0": {"sr0": "11:0"},
	} {
		for node, dev := range nodes {
			dir := filepath.Join("block", disk)
			if node != disk {
				dir = filepath.Join(dir, node)
			}
			write(filepath.Join(dir, "dev"), dev)
			mkdir(filepath.Join(dir, "holders"))
		}
	}
	mkdir("block/vdd/holders/dm-0")
	write("block/dm-0/dev", "252:0")
	write("block/dm-0/dm/name", "demovg-lv")
	return root
}

func TestLinuxSystemUse(t *testing.T) {
	got := linuxSystemUse(fakeSysfs(t), linuxMountinfo, linuxSwaps)
	want := map[string][]string{
		"vda": {"mounted at /, /boot, /boot/efi"},
		"vdc": {"swap"},
		"vdd": {"held by demovg-lv"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("linuxSystemUse = %v, want %v", got, want)
	}
}

func TestParseMountinfoUnescapes(t *testing.T) {
	m := parseMountinfo(`40 32 8:1 / /mnt/my\040disk rw - ext4 /dev/sda1 rw` + "\n")
	if got := m["8:1"]; len(got) != 1 || got[0] != "/mnt/my disk" {
		t.Errorf("mount points = %q, want [/mnt/my disk]", got)
	}
}

// Recorded on the FreeBSD 15.0 dev VM (#320): vtbd0 holds the EFI
// partition, swap and the zroot pool; vtbd1 is a pool member.
const geomTree = `Geom                                             Class      Provider
vtbd0                                            DISK       vtbd0
  vtbd0                                          DEV       
  vtbd0                                          PART       vtbd0p1
    vtbd0p1                                      DEV       
    vtbd0p1                                      LABEL      gpt/efiboot0
      gpt/efiboot0                               DEV       
      msdosfs.gpt/efiboot0                       VFS       
  vtbd0                                          PART       vtbd0p2
    vtbd0p2                                      DEV       
    vtbd0p2                                      LABEL      gpt/swapfs
      gpt/swapfs                                 DEV       
      swap                                       SWAP      
  vtbd0                                          PART       vtbd0s3
    vtbd0s3                                      DEV       
    vtbd0s3                                      LABEL      gpt/config-drive
      gpt/config-drive                           DEV       
    vtbd0s3                                      LABEL      gptid/0976eeda-cc1b-11f0-17a5-d14fff7c5968
      gptid/0976eeda-cc1b-11f0-17a5-d14fff7c5968 DEV       
  vtbd0                                          PART       vtbd0p4
    vtbd0p4                                      DEV       
    zfs::vdev                                    ZFS::VDEV 
vtbd1                                            DISK       vtbd1
  vtbd1                                          DEV       
  zfs::vdev                                      ZFS::VDEV 
vtbd2                                            DISK       vtbd2
  vtbd2                                          DEV       
cd0                                              DISK       cd0
  cd0                                            DEV       
  cd0                                            LABEL      iso9660/CIDATA
    iso9660/CIDATA                               DEV       
    cd9660.iso9660/CIDATA                        VFS       
`

func TestParseGeomTree(t *testing.T) {
	got := parseGeomTree(geomTree)
	want := map[string][]string{
		"vtbd0": {"mounted msdosfs on gpt/efiboot0", "swap"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseGeomTree = %v, want %v", got, want)
	}
	// A class that isn't layout plumbing (geli here) counts as system use.
	eli := "Geom  Class  Provider\nada1  DISK  ada1\n  ada1  DEV\n  ada1.eli  ELI  ada1.eli\n"
	if got := parseGeomTree(eli); !reflect.DeepEqual(got["ada1"], []string{"used by GEOM ELI"}) {
		t.Errorf("geli disk: %v", got)
	}
}
