// Package blockdev enumerates physical block devices for use as ZFS vdev
// candidates (disk replacement, pool creation, pool expansion).
package blockdev

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Device is one physical block device.
type Device struct {
	Name      string `json:"name"`       // short name, e.g. "sdb" / "ada1"
	Path      string `json:"path"`       // device node, e.g. "/dev/sdb"
	SizeBytes uint64 `json:"size_bytes"` // capacity in bytes
	Model     string `json:"model"`      // hardware model string, if known
	InUseBy   string `json:"in_use_by"`  // pool name when the device backs a vdev, "" otherwise
	SystemUse string `json:"system_use,omitempty" doc:"Why the OS is using the device outside ZFS: mounted filesystems, swap, or a holder such as LVM, md or dm-crypt (Linux) or a GEOM class such as ELI or MIRROR (FreeBSD). Disk pickers don't offer it (#320)"`
}

// List returns the physical block devices visible on this host.
func List(goos string) ([]Device, error) {
	if goos == "freebsd" {
		out, err := run("geom", "disk", "list")
		if err != nil {
			return nil, err
		}
		return parseGeomDiskList(out), nil
	}
	return listLinux()
}

// skipLinuxDev matches virtual/pseudo block devices that can never back a vdev:
// loopbacks, ramdisks, zvols, device-mapper nodes, optical drives, floppies,
// network block devices and compressed-RAM devices.
var skipLinuxDev = regexp.MustCompile(`^(loop|ram|zd|dm-|sr|fd|nbd|zram)`)

// listLinux enumerates whole-disk devices from /sys/block.
func listLinux() ([]Device, error) {
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return nil, fmt.Errorf("reading /sys/block: %w", err)
	}
	devs := make([]Device, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if skipLinuxDev.MatchString(name) {
			continue
		}
		dev := Device{Name: name, Path: "/dev/" + name}
		// size is reported in 512-byte sectors regardless of the device's
		// logical block size
		if b, err := os.ReadFile(filepath.Join("/sys/block", name, "size")); err == nil {
			if sectors, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil {
				dev.SizeBytes = sectors * 512
			}
		}
		if b, err := os.ReadFile(filepath.Join("/sys/block", name, "device", "model")); err == nil {
			dev.Model = strings.TrimSpace(string(b))
		}
		devs = append(devs, dev)
	}
	return devs, nil
}

// reOptical matches FreeBSD optical drives (cd0, acd0), which geom disk
// lists like any disk.
var reOptical = regexp.MustCompile(`^a?cd[0-9]+$`)

// parseGeomDiskList parses `geom disk list` output into devices.
func parseGeomDiskList(out string) []Device {
	devs := make([]Device, 0)
	var cur *Device
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "Geom name: "):
			if cur != nil {
				devs = append(devs, *cur)
			}
			name := strings.TrimPrefix(trimmed, "Geom name: ")
			if reOptical.MatchString(name) {
				cur = nil // optical drives can't back a vdev (#236)
				continue
			}
			cur = &Device{Name: name, Path: "/dev/" + name}
		case cur == nil:
			continue
		case strings.HasPrefix(trimmed, "Mediasize: "):
			// "Mediasize: 21474836480 (20G)"
			f := strings.Fields(strings.TrimPrefix(trimmed, "Mediasize: "))
			if len(f) > 0 {
				if v, err := strconv.ParseUint(f[0], 10, 64); err == nil {
					cur.SizeBytes = v
				}
			}
		case strings.HasPrefix(trimmed, "descr: "):
			cur.Model = strings.TrimPrefix(trimmed, "descr: ")
		}
	}
	if cur != nil {
		devs = append(devs, *cur)
	}
	return devs
}

// MarkInUse fills InUseBy on each device by matching pool vdev names against
// the device names. vdevByPool maps a vdev name (as printed by `zpool status`)
// to the pool that contains it. Matching is best-effort: vdev names that are
// symlinks under /dev/disk/* (by-id, by-path, …) are resolved to their target
// device, and partition suffixes are stripped (sdb2 → sdb, nvme0n1p1 → nvme0n1,
// ada0p3 → ada0).
//
// labels maps FreeBSD GEOM label names (gpt/data, diskid/DISK-…, as printed
// by zpool) to their provider (ada0p3); see Labels. A label is a device node,
// not a symlink, so without the map such vdevs never resolved (#236).
func MarkInUse(devs []Device, vdevByPool map[string]string, labels map[string]string) {
	resolved := make(map[string]string, len(vdevByPool))
	for vdev, pool := range vdevByPool {
		if provider, ok := labels[strings.TrimPrefix(vdev, "/dev/")]; ok {
			resolved[provider] = pool
			continue
		}
		resolved[resolveVdevName(vdev)] = pool
	}
	for i := range devs {
		for vdev, pool := range resolved {
			if vdevMatchesDevice(vdev, devs[i].Name) {
				devs[i].InUseBy = pool
				break
			}
		}
	}
}

// resolveVdevName turns a vdev name from `zpool status` into a short device
// name where possible. zpool prints short names (sdb1, ata-FOO-part1, gpt/data)
// relative to the import search path; absolute paths appear when a pool was
// created with explicit paths.
func resolveVdevName(name string) string {
	if strings.HasPrefix(name, "/") {
		if target, err := filepath.EvalSymlinks(name); err == nil {
			return filepath.Base(target)
		}
		return filepath.Base(name)
	}
	for _, dir := range []string{"/dev/disk/by-id", "/dev/disk/by-path", "/dev/disk/by-partlabel", "/dev/gpt", "/dev"} {
		p := filepath.Join(dir, name)
		if target, err := filepath.EvalSymlinks(p); err == nil && target != p {
			return filepath.Base(target)
		}
	}
	return filepath.Base(name)
}

// Partition suffixes. After a name ending in a letter (sdb) a partition is
// plain digits (sdb2). After one ending in a digit (nvme0n1, ada0, mmcblk0)
// it needs a separator: p<n> (nvme0n1p2, ada0p3) or a FreeBSD MBR slice
// s<n>, optionally with a BSD partition letter (ada0s1, ada0s1a). Allowing
// bare digits there made ada10 a "partition" of ada1, nvme0n10 one of
// nvme0n1 (#236).
var (
	reLetterPartSuffix = regexp.MustCompile(`^[0-9]+$`)
	reDigitPartSuffix  = regexp.MustCompile(`^(p[0-9]+|s[0-9]+[a-h]?)$`)
)

// vdevMatchesDevice reports whether a resolved vdev name refers to the whole
// disk dev or one of its partitions.
func vdevMatchesDevice(vdev, dev string) bool {
	if vdev == dev {
		return true
	}
	rest, ok := strings.CutPrefix(vdev, dev)
	if !ok || dev == "" {
		return false
	}
	if last := dev[len(dev)-1]; last >= '0' && last <= '9' {
		return reDigitPartSuffix.MatchString(rest)
	}
	return reLetterPartSuffix.MatchString(rest)
}

// Labels returns FreeBSD's GEOM label → provider map from `glabel status`
// (empty elsewhere, or if glabel fails: matching then falls back to names).
func Labels(goos string) map[string]string {
	if goos != "freebsd" {
		return nil
	}
	out, err := run("glabel", "status")
	if err != nil {
		return nil
	}
	return parseGlabelStatus(out)
}

// parseGlabelStatus parses `glabel status`:
//
//	                Name  Status  Components
//	        gpt/efiboot0     N/A  vtbd0p1
//	diskid/DISK-S3Z8NB0K     N/A  ada1
func parseGlabelStatus(out string) map[string]string {
	m := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] == "Name" {
			continue
		}
		m[f[0]] = f[2]
	}
	return m
}

// MarkSystemUse fills SystemUse on every device the OS is using outside ZFS
// (#320): a disk holding the root filesystem, /boot or swap must never be
// offered as a pool candidate. Pool membership stays MarkInUse's job.
// Best effort: when the sources can't be read, nothing is marked.
func MarkSystemUse(goos string, devs []Device) {
	var uses map[string][]string
	if goos == "freebsd" {
		out, err := run("geom", "-t")
		if err != nil {
			return
		}
		uses = parseGeomTree(out)
	} else {
		mountinfo, _ := os.ReadFile("/proc/self/mountinfo")
		swaps, _ := os.ReadFile("/proc/swaps")
		uses = linuxSystemUse("/sys", string(mountinfo), string(swaps))
	}
	for i := range devs {
		if u := uses[devs[i].Name]; len(u) > 0 {
			devs[i].SystemUse = strings.Join(u, "; ")
		}
	}
}

// linuxSystemUse maps each disk under sysRoot/block to what uses it or its
// partitions: mounts (matched by major:minor, so /dev/mapper, by-uuid and
// extended device numbers need no name resolution), swap, and holders
// (device-mapper, md, bcache). ZFS registers no holders, so pool members
// don't show up here.
func linuxSystemUse(sysRoot, mountinfo, swaps string) map[string][]string {
	mounts := parseMountinfo(mountinfo)
	swapNodes := map[string]bool{}
	for _, p := range parseSwaps(swaps) {
		if target, err := filepath.EvalSymlinks(p); err == nil {
			p = target
		}
		swapNodes[filepath.Base(p)] = true
	}
	entries, err := os.ReadDir(filepath.Join(sysRoot, "block"))
	if err != nil {
		return nil
	}
	uses := map[string][]string{}
	for _, e := range entries {
		disk := e.Name()
		if skipLinuxDev.MatchString(disk) {
			continue
		}
		var mps, holders []string
		swap := false
		for _, node := range linuxNodes(sysRoot, disk) {
			dir := filepath.Join(sysRoot, "block", disk)
			if node != disk {
				dir = filepath.Join(dir, node)
			}
			if b, err := os.ReadFile(filepath.Join(dir, "dev")); err == nil {
				mps = append(mps, mounts[strings.TrimSpace(string(b))]...)
			}
			swap = swap || swapNodes[node]
			hs, _ := os.ReadDir(filepath.Join(dir, "holders"))
			for _, h := range hs {
				holders = append(holders, holderName(sysRoot, h.Name()))
			}
		}
		var u []string
		slices.Sort(mps)
		if mps = slices.Compact(mps); len(mps) > 0 {
			u = append(u, "mounted at "+strings.Join(mps, ", "))
		}
		if swap {
			u = append(u, "swap")
		}
		if len(holders) > 0 {
			u = append(u, "held by "+strings.Join(holders, ", "))
		}
		if len(u) > 0 {
			uses[disk] = u
		}
	}
	return uses
}

// linuxNodes returns the disk and its partitions (sysfs subdirectories named
// after the disk that have a dev file: vda1, nvme0n1p2, mmcblk0p1).
func linuxNodes(sysRoot, disk string) []string {
	nodes := []string{disk}
	entries, _ := os.ReadDir(filepath.Join(sysRoot, "block", disk))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), disk) {
			if _, err := os.Stat(filepath.Join(sysRoot, "block", disk, e.Name(), "dev")); err == nil {
				nodes = append(nodes, e.Name())
			}
		}
	}
	return nodes
}

// holderName names a holder device: the device-mapper name (an LVM volume
// "vg-lv", a dm-crypt mapping) when it has one, else the kernel name (md0).
func holderName(sysRoot, holder string) string {
	if b, err := os.ReadFile(filepath.Join(sysRoot, "block", holder, "dm", "name")); err == nil {
		if name := strings.TrimSpace(string(b)); name != "" {
			return name
		}
	}
	return holder
}

// parseMountinfo maps "major:minor" to the mount points of that device, from
// /proc/self/mountinfo ("36 1 253:1 / / rw,relatime shared:1 - ext4 …").
// Mount points are octal-escaped (\040 for a space).
func parseMountinfo(out string) map[string][]string {
	m := map[string][]string{}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		m[f[2]] = append(m[f[2]], unescapeOctal(f[4]))
	}
	return m
}

// unescapeOctal decodes the \ooo escapes the kernel uses in mountinfo and
// /proc/swaps (\040 for a space).
func unescapeOctal(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// parseSwaps returns the active swap paths from /proc/swaps:
//
//	Filename        Type       Size     Used  Priority
//	/dev/vdc        partition  1048572  0     -2
func parseSwaps(out string) []string {
	var paths []string
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] == "Filename" {
			continue
		}
		paths = append(paths, unescapeOctal(f[0]))
	}
	return paths
}

// geomPlumbing are the GEOM classes that only describe a disk's layout. Any
// other class below a disk (VFS for a mounted filesystem, SWAP, ELI, MIRROR,
// …) means the OS uses it; ZFS::VDEV is pool membership, MarkInUse's job.
var geomPlumbing = map[string]bool{"DISK": true, "DEV": true, "PART": true, "LABEL": true, "ZFS::VDEV": true}

// parseGeomTree maps each disk to what uses it, from FreeBSD's `geom -t`:
//
//	Geom                         Class      Provider
//	vtbd0                        DISK       vtbd0
//	  vtbd0                      PART       vtbd0p1
//	    vtbd0p1                  LABEL      gpt/efiboot0
//	      msdosfs.gpt/efiboot0   VFS
//	      swap                   SWAP
func parseGeomTree(out string) map[string][]string {
	uses := map[string][]string{}
	seen := map[string]bool{}
	disk := ""
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] == "Geom" {
			continue
		}
		name, class := f[0], f[1]
		if !strings.HasPrefix(line, " ") {
			disk = ""
			if class == "DISK" && !reOptical.MatchString(name) {
				disk = name
			}
			continue
		}
		if disk == "" || geomPlumbing[class] {
			continue
		}
		var use string
		switch class {
		case "VFS":
			fs, provider, _ := strings.Cut(name, ".")
			use = "mounted " + fs + " on " + provider
		case "SWAP":
			use = "swap"
		default:
			use = "used by GEOM " + class
		}
		if key := disk + "\x00" + use; !seen[key] {
			seen[key] = true
			uses[disk] = append(uses[disk], use)
		}
	}
	return uses
}

// run executes a command with a timeout and returns its stdout.
func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String(), nil
}
