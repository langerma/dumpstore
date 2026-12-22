package autosnap

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Status describes who currently owns auto-snapshot execution on the host.
// Used both by the startup decision (register the scheduler tasks?) and by
// the UI banner.
type Status struct {
	OSDaemon         string   `json:"os_daemon"`         // "zfs-auto-snapshot" | "zfs-periodic" | "zfstools" | ""
	OSDaemonActive   bool     `json:"os_daemon_active"`  // daemon is enabled and would run
	DumpstoreManaged bool     `json:"dumpstore_managed"` // dumpstore's scheduler tasks are registered
	CronFiles        []string `json:"cron_files,omitempty" doc:"FreeBSD: crontab files with zfstools (zfs-auto-snapshot) lines. dumpstore never edits a crontab, so takeover is refused until these lines are removed"`
}

// DetectStatus inspects the host to determine whether the OS auto-snapshot
// daemon is currently active. It does NOT decide what's registered with the
// scheduler — that's the runner's job; DumpstoreManaged is populated by the
// handler from Runner.IsRegistered().
//
// Linux: any of the five `zfs-auto-snapshot-*.timer` units being enabled,
// OR any of the package's cron entry points existing, counts as active.
// FreeBSD: zfstools when a crontab runs zfs-auto-snapshot (ZfstoolsCronFiles);
// otherwise zfs-periodic, active when any of
// {hourly,daily,weekly,monthly}_zfs_snapshot_enable is effectively YES in
// PeriodicConfFiles.
func DetectStatus() Status {
	switch runtime.GOOS {
	case "linux":
		return detectLinux()
	case "freebsd":
		return detectFreeBSD()
	default:
		return Status{}
	}
}

func detectLinux() Status {
	s := Status{OSDaemon: "zfs-auto-snapshot"}

	// systemd timers shipped with the zfs-auto-snapshot package.
	for _, unit := range []string{
		"zfs-auto-snapshot-frequent.timer",
		"zfs-auto-snapshot-hourly.timer",
		"zfs-auto-snapshot-daily.timer",
		"zfs-auto-snapshot-weekly.timer",
		"zfs-auto-snapshot-monthly.timer",
	} {
		// `is-enabled` returns 0 for enabled (incl. static/alias), non-zero
		// otherwise. We only care about explicitly enabled timers.
		// Bounded by cmdTimeout (#314); a disabled unit exits non-zero and
		// returns no output, which is the same "not enabled" as before.
		out, _ := execOut("systemctl", "is-enabled", unit)
		if strings.TrimSpace(string(out)) == "enabled" {
			s.OSDaemonActive = true
			return s
		}
	}
	// Debian/Ubuntu packaging uses cron rather than systemd. Takeover renames
	// these to <file>.dumpstore-disabled, so existence means active.
	for _, path := range CronFiles {
		if _, err := os.Stat(path); err == nil {
			s.OSDaemonActive = true
			return s
		}
	}
	return s
}

// CronFiles are the cron entry points of the cron-based zfs-auto-snapshot
// packaging: frequent in cron.d, the other buckets as run-parts scripts.
var CronFiles = []string{
	"/etc/cron.d/zfs-auto-snapshot",
	"/etc/cron.hourly/zfs-auto-snapshot",
	"/etc/cron.daily/zfs-auto-snapshot",
	"/etc/cron.weekly/zfs-auto-snapshot",
	"/etc/cron.monthly/zfs-auto-snapshot",
}

// PeriodicConfFiles are FreeBSD's periodic_conf_files, in the order
// periodic(8) sources them: a later file overrides an earlier one.
var PeriodicConfFiles = []string{
	"/etc/periodic.conf",
	"/etc/periodic.conf.local",
	"/usr/local/etc/periodic.conf",
}

// periodicSnapshotVars are the switches of the zfs-periodic package's
// hourly/daily/weekly/monthly periodic(8) snapshot scripts.
var periodicSnapshotVars = []string{
	"hourly_zfs_snapshot_enable",
	"daily_zfs_snapshot_enable",
	"weekly_zfs_snapshot_enable",
	"monthly_zfs_snapshot_enable",
}

func detectFreeBSD() Status {
	if files := ZfstoolsCronFiles(); len(files) > 0 {
		return Status{OSDaemon: "zfstools", OSDaemonActive: true, CronFiles: files}
	}
	return Status{OSDaemon: "zfs-periodic", OSDaemonActive: periodicSnapshotsEnabled(PeriodicConfFiles)}
}

// cronPaths are the crontabs FreeBSD's cron(8) reads: the system crontab,
// the cron.d directories, and the per-user tabs. zfstools has no periodic
// or rc.d hook; its pkg-message tells the admin to add crontab lines.
var cronPaths = []string{"/etc/crontab", "/etc/cron.d/*", "/usr/local/etc/cron.d/*", "/var/cron/tabs/*"}

// ZfstoolsCronFiles returns the crontab files that run zfstools'
// zfs-auto-snapshot. dumpstore does not own crontabs, so these lines are
// the admin's to remove before takeover.
func ZfstoolsCronFiles() []string {
	return cronFilesRunning(cronPaths, "zfs-auto-snapshot")
}

// cronFilesRunning returns the files matching patterns that have a
// non-comment line containing cmd.
func cronFilesRunning(patterns []string, cmd string) []string {
	var found []string
	for _, pattern := range patterns {
		paths, _ := filepath.Glob(pattern)
		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if !strings.HasPrefix(line, "#") && strings.Contains(line, cmd) {
					found = append(found, path)
					break
				}
			}
		}
	}
	return found
}

// periodicSnapshotsEnabled reports whether any periodic snapshot switch is
// effectively YES after sourcing files in order. Missing files are skipped.
func periodicSnapshotsEnabled(files []string) bool {
	vals := map[string]string{}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		parsePeriodicConf(string(data), vals)
	}
	for _, v := range periodicSnapshotVars {
		if strings.EqualFold(vals[v], "YES") {
			return true
		}
	}
	return false
}

// parsePeriodicConf records the `name=value` assignments of one sh-style
// conf file into vals, later lines overriding earlier ones. Crude but
// sufficient: comment lines are skipped and one level of quotes stripped.
func parsePeriodicConf(data string, vals map[string]string) {
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		vals[strings.TrimSpace(name)] = strings.Trim(strings.TrimSpace(val), "\"'")
	}
}
