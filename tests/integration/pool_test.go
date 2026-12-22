//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

const itestPool = "itestpool"

// base returns the short device name zpool status displays ("/dev/vdd" -> "vdd").
func base(dev string) string {
	return dev[strings.LastIndexByte(dev, '/')+1:]
}

func hasVdev(d poolDetail, name string) bool {
	for _, v := range d.Vdevs {
		if v.Name == name {
			return true
		}
	}
	return false
}

func vdevState(d poolDetail, name string) string {
	for _, v := range d.Vdevs {
		if v.Name == name {
			return v.State
		}
	}
	return ""
}

func cleanupItestPool() {
	_, _ = vmExecErr("zpool destroy -f " + itestPool + " 2>/dev/null || true")
	for _, d := range testDisks {
		clearDiskLabels(d)
	}
}

// clearDiskLabels removes any stale ZFS labels and partition tables so the
// disk can be reused. ZFS labels whole-disk vdevs on partition 1, so both
// locations are cleared. Best-effort: tools or labels may be absent.
func clearDiskLabels(dev string) {
	_, _ = vmExecErr("zpool labelclear -f " + dev + "1 2>/dev/null; " +
		"zpool labelclear -f " + dev + " 2>/dev/null; " +
		"wipefs -a " + dev + " 2>/dev/null; true")
}

// TestPoolLifecycle walks a scratch pool through its whole life on the VM's
// dedicated test disks: create (mirror), device offline/online, disk
// replacement with resilver, spare add/remove, export, import, destroy.
func TestPoolLifecycle(t *testing.T) {
	// Under DUMPSTORE_REQUIRE_TOOLS=1 (CI) missing disks fail the run: a
	// skip here used to leave CI green with the whole pool lifecycle
	// unexercised when the scratch disks weren't provisioned (#283).
	if len(testDisks) < 3 {
		skipMissingTool(t, "need 3 test disks, have %v (set DUMPSTORE_TEST_DISKS)", testDisks)
	}
	for _, d := range testDisks[:3] {
		if _, err := vmExecErr("test -e " + d); err != nil {
			skipMissingTool(t, "test disk %s not attached to VM %s — rebuild it: make vm-linux-destroy vm-linux-start", d, vmName)
		}
	}
	d0, d1, d2 := testDisks[0], testDisks[1], testDisks[2]

	cleanupItestPool()
	t.Cleanup(cleanupItestPool)

	// Create a two-way mirror.
	apiOK(t, "POST", "/api/v1/pools", map[string]any{
		"name": itestPool, "vdev_type": "mirror", "devices": []string{d0, d1},
	})
	if p, ok := poolByName(t, itestPool); !ok || p.Health != "ONLINE" {
		t.Fatalf("pool after create: present=%v health=%q, want ONLINE", ok, p.Health)
	}

	// Creating a pool with a name that already exists must be refused.
	if status, _ := api(t, "POST", "/api/v1/pools", map[string]any{
		"name": itestPool, "vdev_type": "single", "devices": []string{d2},
	}); status != http.StatusConflict {
		t.Fatalf("duplicate pool create: got %d, want 409", status)
	}

	// Offline one side of the mirror, then bring it back.
	apiOK(t, "POST", v1("/pools/%s/devices/%s/offline", itestPool, d1), nil)
	waitFor(t, "vdev offline", 30*time.Second, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && vdevState(d, base(d1)) == "OFFLINE"
	})
	apiOK(t, "POST", v1("/pools/%s/devices/%s/online", itestPool, d1), nil)
	waitFor(t, "pool back to ONLINE", time.Minute, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && d.State == "ONLINE" && vdevState(d, base(d1)) == "ONLINE"
	})

	// Replace the second mirror leg with the third disk and let it resilver.
	apiOK(t, "POST", v1("/pools/%s/devices/%s/replace", itestPool, d1), map[string]string{"new_device": d2})
	waitFor(t, "resilver onto "+d2, 2*time.Minute, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && d.State == "ONLINE" && hasVdev(d, base(d2)) && !hasVdev(d, base(d1))
	})

	// The freed disk becomes a hot spare, then is removed again. The replace
	// detached it with its old label intact, so clear it first.
	clearDiskLabels(d1)
	apiOK(t, "POST", v1("/pools/%s/spare", itestPool), map[string]any{
		"devices": []string{d1},
	})
	waitFor(t, "spare visible", 30*time.Second, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && hasVdev(d, base(d1))
	})
	apiOK(t, "DELETE", v1("/pools/%s/devices/%s", itestPool, base(d1)), nil)
	waitFor(t, "spare removed", 30*time.Second, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && !hasVdev(d, base(d1))
	})

	// Export: pool leaves the active list and shows up as importable.
	apiOK(t, "POST", v1("/pools/%s/export", itestPool), nil)
	if _, ok := poolByName(t, itestPool); ok {
		t.Fatalf("pool %s still active after export", itestPool)
	}
	importable := decode[[]struct {
		Name string `json:"name"`
	}](t, apiOK(t, "GET", "/api/v1/pools/importable", nil))
	found := false
	for _, p := range importable {
		if p.Name == itestPool {
			found = true
		}
	}
	if !found {
		t.Fatalf("pool %s not in importable list after export: %+v", itestPool, importable)
	}

	// Import it back.
	apiOK(t, "POST", "/api/v1/pools/import", map[string]any{"pool": itestPool})
	if p, ok := poolByName(t, itestPool); !ok || p.Health != "ONLINE" {
		t.Fatalf("pool after import: present=%v health=%q, want ONLINE", ok, p.Health)
	}

	// Scrub: on a tiny pool it may finish almost instantly, so assert the
	// scan status mentions a scrub at all (running or completed).
	apiOK(t, "POST", v1("/pools/%s/scrub", itestPool), nil)
	waitFor(t, "scrub to appear in scan status", 30*time.Second, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && strings.Contains(d.Scan, "scrub")
	})
}

// TestPoolDeviceClasses covers the pool write routes the lifecycle test
// doesn't (#235): a disk already in a pool is refused for a new pool and the
// pool stays intact; cache, log and data vdevs are added and removed again;
// a running scrub is cancelled.
func TestPoolDeviceClasses(t *testing.T) {
	if len(testDisks) < 2 {
		skipMissingTool(t, "need 2 test disks, have %v (set DUMPSTORE_TEST_DISKS)", testDisks)
	}
	for _, d := range testDisks[:2] {
		if _, err := vmExecErr("test -e " + d); err != nil {
			skipMissingTool(t, "test disk %s not attached to VM %s", d, vmName)
		}
	}
	d0, d1 := testDisks[0], testDisks[1]
	const other = "itestpool2"
	cleanupItestPool()
	t.Cleanup(cleanupItestPool)
	t.Cleanup(func() { _, _ = vmExecErr("zpool destroy -f " + other + " 2>/dev/null; true") })

	apiOK(t, "POST", "/api/v1/pools", map[string]any{
		"name": itestPool, "vdev_type": "single", "devices": []string{d0},
	})

	// A disk in an active pool can't start another one. dumpstore never
	// passes -f, so zpool refuses and reports why; the pool is untouched.
	body := apiStatus(t, http.StatusInternalServerError, "POST", "/api/v1/pools", map[string]any{
		"name": other, "vdev_type": "single", "devices": []string{d0},
	})
	// Linux: "… is in use and contains a … filesystem"; FreeBSD: "… is
	// part of active pool …".
	if !strings.Contains(string(body), "in use") && !strings.Contains(string(body), "active pool") {
		t.Fatalf("refusal doesn't say the disk is in use: %s", truncate(body, 500))
	}
	if _, ok := poolByName(t, other); ok {
		t.Fatalf("pool %s created on a disk of %s", other, itestPool)
	}
	if d, ok := poolStatus(t, itestPool); !ok || d.State != "ONLINE" || !hasVdev(d, base(d0)) {
		t.Fatalf("%s after the refused create: present=%v %+v", itestPool, ok, d)
	}

	// Cache, log and data vdev on d1 in turn, each removed again.
	for _, add := range []struct {
		what string
		path string
		body map[string]any
	}{
		{"cache", "/pools/%s/cache", map[string]any{"devices": []string{d1}}},
		{"log", "/pools/%s/log", map[string]any{"devices": []string{d1}}},
		{"data vdev", "/pools/%s/vdevs", map[string]any{"vdev_type": "single", "devices": []string{d1}}},
	} {
		clearDiskLabels(d1)
		assertTasks(t, apiOK(t, "POST", v1(add.path, itestPool), add.body))
		waitFor(t, add.what+" visible", 30*time.Second, func() bool {
			d, ok := poolStatus(t, itestPool)
			return ok && hasVdev(d, base(d1))
		})
		assertTasks(t, apiOK(t, "DELETE", v1("/pools/%s/devices/%s", itestPool, base(d1)), nil))
		// A data vdev is evacuated first; on an empty pool that's quick.
		waitFor(t, add.what+" removed", 2*time.Minute, func() bool {
			d, ok := poolStatus(t, itestPool)
			return ok && !hasVdev(d, base(d1))
		})
	}

	// Scrub cancel. On a pool this small a scrub ends before it can be
	// cancelled, so hold it with OpenZFS's scan_suspend_progress tunable
	// (on both Linux and FreeBSD), restored afterwards.
	setScanSuspend(t, true)
	t.Cleanup(func() { setScanSuspend(t, false) })
	assertTasks(t, apiOK(t, "POST", v1("/pools/%s/scrub", itestPool), nil))
	waitFor(t, "scrub in progress", 30*time.Second, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && strings.Contains(d.Scan, "scrub in progress")
	})
	assertTasks(t, apiOK(t, "DELETE", v1("/pools/%s/scrub", itestPool), nil))
	waitFor(t, "scrub canceled", 30*time.Second, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && strings.Contains(d.Scan, "scrub canceled")
	})
}

// setScanSuspend sets OpenZFS's zfs_scan_suspend_progress tunable, which
// keeps a started scrub from making progress.
func setScanSuspend(t *testing.T, on bool) {
	t.Helper()
	v := "0"
	if on {
		v = "1"
	}
	vmExec(t, "if [ \"$(uname -s)\" = FreeBSD ]; then sysctl vfs.zfs.scan_suspend_progress="+v+" >/dev/null; "+
		"else echo "+v+" > /sys/module/zfs/parameters/zfs_scan_suspend_progress; fi")
}

// sectionVdevs returns the top-level vdevs (mirror-N or a single disk) of a
// zpool-status section such as "special" or "dedup".
func sectionVdevs(d poolDetail, section string) []string {
	var cur string
	var out []string
	for _, v := range d.Vdevs {
		switch {
		case v.Depth == 0:
			cur = v.Name
		case v.Depth == 1 && cur == section:
			out = append(out, v.Name)
		}
	}
	return out
}

// TestPoolSpecialDedup covers special and dedup vdevs (#180): a pool created
// with a special mirror and a cache device in one request, ZFS's refusal of a
// single-disk special on a mirror pool, a dedup mirror added via Expand,
// offline/online/replace of a special member, special_small_blocks, removal
// of both classes, and adding a special mirror via Expand.
//
// The class vdevs are sparse files on the VM (validVdevName accepts absolute
// paths; the issue's checks used file vdevs too), so three scratch disks are
// enough. The pool is created with ashift=12 so the file vdevs added later
// match the disks: zpool remove needs one sector size across top-level vdevs.
func TestPoolSpecialDedup(t *testing.T) {
	if len(testDisks) < 3 {
		skipMissingTool(t, "need 3 test disks, have %v (set DUMPSTORE_TEST_DISKS)", testDisks)
	}
	for _, d := range testDisks[:3] {
		if _, err := vmExecErr("test -e " + d); err != nil {
			skipMissingTool(t, "test disk %s not attached to VM %s", d, vmName)
		}
	}
	d0, d1, d2 := testDisks[0], testDisks[1], testDisks[2]
	f := map[string]string{}
	var files []string
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		f[n] = "/var/tmp/itest-cls-" + n + ".img"
		files = append(files, f[n])
	}
	cleanupItestPool()
	t.Cleanup(func() {
		cleanupItestPool()
		_, _ = vmExecErr("rm -f " + strings.Join(files, " "))
	})
	vmExec(t, "rm -f "+strings.Join(files, " ")+" && truncate -s 1G "+strings.Join(files, " "))

	inSection := func(section, dev string) bool {
		d, ok := poolStatus(t, itestPool)
		if !ok {
			return false
		}
		cur := ""
		for _, v := range d.Vdevs {
			if v.Depth == 0 {
				cur = v.Name
			} else if cur == section && v.Name == dev {
				return true
			}
		}
		return false
	}

	// 1. Create with a special mirror and a cache device in one zpool create.
	assertTasks(t, apiOK(t, "POST", "/api/v1/pools", map[string]any{
		"name": itestPool, "vdev_type": "mirror", "devices": []string{d0, d1}, "ashift": "12",
		"special": map[string]any{"devices": []string{f["a"], f["b"]}, "mirror": true},
		"cache":   []string{f["f"]},
	}))
	if !inSection("special", f["a"]) || !inSection("special", f["b"]) || !inSection("cache", f["f"]) {
		d, _ := poolStatus(t, itestPool)
		t.Fatalf("special/cache missing after create: %+v", d.Vdevs)
	}

	// 2. A single-disk special on a mirror pool: zpool refuses (no -f).
	body := apiStatus(t, http.StatusInternalServerError, "POST", v1("/pools/%s/special", itestPool),
		map[string]any{"devices": []string{d2}})
	if !strings.Contains(string(body), "mismatched replication level") {
		t.Fatalf("single-disk special not refused for its replication level: %s", truncate(body, 500))
	}

	// 3. Dedup mirror via Expand.
	assertTasks(t, apiOK(t, "POST", v1("/pools/%s/dedup", itestPool),
		map[string]any{"devices": []string{f["c"], f["d"]}, "mirror": true}))
	waitFor(t, "dedup mirror visible", 30*time.Second, func() bool {
		return inSection("dedup", f["c"]) && inSection("dedup", f["d"])
	})

	// 4. Offline and online a special member.
	apiOK(t, "POST", v1("/pools/%s/devices/%s/offline", itestPool, f["b"]), nil)
	waitFor(t, "special member offline", 30*time.Second, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && vdevState(d, f["b"]) == "OFFLINE"
	})
	apiOK(t, "POST", v1("/pools/%s/devices/%s/online", itestPool, f["b"]), nil)
	waitFor(t, "special member online", time.Minute, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && d.State == "ONLINE" && vdevState(d, f["b"]) == "ONLINE"
	})

	// 5. Replace a special member; it resilvers.
	apiOK(t, "POST", v1("/pools/%s/devices/%s/replace", itestPool, f["a"]), map[string]string{"new_device": f["e"]})
	waitFor(t, "resilver onto "+f["e"], 2*time.Minute, func() bool {
		d, ok := poolStatus(t, itestPool)
		return ok && d.State == "ONLINE" && inSection("special", f["e"]) && !hasVdev(d, f["a"])
	})

	// 6. special_small_blocks: set, read back, refuse garbage, inherit.
	apiOK(t, "PATCH", v1("/datasets/%s", itestPool), map[string]string{"special_small_blocks": "4K"})
	props := decode[map[string]struct {
		Value  string `json:"value"`
		Source string `json:"source"`
	}](t, apiOK(t, "GET", v1("/datasets/%s/properties", itestPool), nil))
	if p := props["special_small_blocks"]; p.Value != "4K" || p.Source != "local" {
		t.Fatalf("special_small_blocks after set: %+v", p)
	}
	apiStatus(t, http.StatusBadRequest, "PATCH", v1("/datasets/%s", itestPool), map[string]string{"special_small_blocks": "abc"})
	apiOK(t, "PATCH", v1("/datasets/%s", itestPool), map[string]string{"special_small_blocks": ""})

	// 7. Remove the special and the dedup vdev (mirror-N from status).
	for _, section := range []string{"special", "dedup"} {
		d, _ := poolStatus(t, itestPool)
		tops := sectionVdevs(d, section)
		if len(tops) != 1 {
			t.Fatalf("%s top-level vdevs: %v, want one", section, tops)
		}
		assertTasks(t, apiOK(t, "DELETE", v1("/pools/%s/devices/%s", itestPool, tops[0]), nil))
		waitFor(t, section+" removed", 2*time.Minute, func() bool {
			d, ok := poolStatus(t, itestPool)
			return ok && len(sectionVdevs(d, section)) == 0
		})
	}

	// 8. Special mirror via Expand, on fresh files.
	assertTasks(t, apiOK(t, "POST", v1("/pools/%s/special", itestPool),
		map[string]any{"devices": []string{f["g"], f["h"]}, "mirror": true}))
	waitFor(t, "special mirror via Expand", 30*time.Second, func() bool {
		return inSection("special", f["g"]) && inSection("special", f["h"])
	})
}
