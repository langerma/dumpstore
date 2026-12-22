package scrub

import (
	"os"
	"runtime"
	"strings"
)

// DebianProp is the per-pool switch of Debian/Ubuntu's zfsutils-linux
// monthly scrub (/usr/lib/zfs-linux/scrub): "disable" excludes the pool;
// unset, "auto" and "enable" include it. Set on the pool's root dataset.
const DebianProp = "org.debian:periodic-scrub"

// OSJob describes the operating system's own scrub job. dumpstore only
// reads it (#223): /etc/default/zfs and periodic.conf belong to the package
// and the admin.
type OSJob struct {
	// Mechanism is "zfsutils" (Debian/Ubuntu cron job), "periodic"
	// (FreeBSD periodic(8)) or "none".
	Mechanism string `json:"mechanism"`
	// Active: the job is installed and switched on.
	Active      bool   `json:"active"`
	Description string `json:"description"`
	// Pools the job scrubs, of the pools that exist. Empty when inactive.
	Pools []string `json:"pools"`
}

// Paths of the Debian/Ubuntu zfsutils-linux scrub job. Variables for tests.
var (
	zfsutilsCron   = "/etc/cron.d/zfsutils-linux"
	zfsutilsScript = "/usr/lib/zfs-linux/scrub"
	goos           = runtime.GOOS
)

// DetectOSJob reports the OS scrub job and which of pools it covers.
func DetectOSJob(pools []string) OSJob {
	if goos == "freebsd" {
		return detectPeriodic(pools)
	}
	if !exists(zfsutilsCron) || !exists(zfsutilsScript) {
		return OSJob{Mechanism: "none", Pools: []string{}}
	}
	job := OSJob{
		Mechanism: "zfsutils",
		Active:    true,
		Description: "zfsutils-linux scrubs every healthy pool on the second Sunday of the month, " +
			"except pools whose " + DebianProp + " is \"disable\".",
		Pools: []string{},
	}
	values := debianProps(pools)
	for _, p := range pools {
		if values[p] != "disable" {
			job.Pools = append(job.Pools, p)
		}
	}
	return job
}

// DebianPropValue returns pool's org.debian:periodic-scrub ("-" if unset).
func DebianPropValue(pool string) (string, error) {
	out, err := runOut("zfs", "get", "-H", "-o", "value", DebianProp, pool)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func debianProps(pools []string) map[string]string {
	m := map[string]string{}
	if len(pools) == 0 {
		return m
	}
	out, err := runOut("zfs", append([]string{"get", "-H", "-o", "name,value", DebianProp}, pools...)...)
	if err != nil {
		return m
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if name, val, ok := strings.Cut(line, "\t"); ok {
			m[name] = val
		}
	}
	return m
}

// detectPeriodic resolves FreeBSD's periodic scrub settings the way
// periodic(8) does — defaults plus every file in periodic_conf_files
// (/etc/periodic.conf, periodic.conf.local) — instead of parsing one file.
func detectPeriodic(pools []string) OSJob {
	job := OSJob{Mechanism: "periodic", Pools: []string{}}
	out, err := runOut("sh", "-c",
		`. /etc/defaults/periodic.conf && source_periodic_confs && `+
			`printf '%s\n%s\n%s\n' "$daily_scrub_zfs_enable" "$daily_scrub_zfs_pools" "$daily_scrub_zfs_default_threshold"`)
	if err != nil {
		job.Description = "periodic(8) settings could not be read: " + err.Error()
		return job
	}
	lines := strings.SplitN(strings.TrimRight(string(out), "\n"), "\n", 3)
	for len(lines) < 3 {
		lines = append(lines, "")
	}
	enable, listed, threshold := strings.TrimSpace(lines[0]), strings.Fields(lines[1]), strings.TrimSpace(lines[2])
	if threshold == "" {
		threshold = "35"
	}
	if !strings.EqualFold(enable, "YES") {
		job.Description = "periodic(8) daily scrub is off (daily_scrub_zfs_enable=\"NO\")."
		return job
	}
	job.Active = true
	if len(listed) == 0 {
		job.Pools = append(job.Pools, pools...)
		job.Description = "periodic(8) scrubs every pool once its last scrub is older than " + threshold + " days."
		return job
	}
	for _, p := range pools {
		for _, l := range listed {
			if p == l {
				job.Pools = append(job.Pools, p)
			}
		}
	}
	job.Description = "periodic(8) scrubs " + strings.Join(listed, ", ") + " once the last scrub is older than " + threshold +
		" days. To stop it, set daily_scrub_zfs_enable=\"NO\" (or adjust daily_scrub_zfs_pools) in /etc/periodic.conf."
	return job
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
