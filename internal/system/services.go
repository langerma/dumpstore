package system

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ServiceStatus describes a managed sharing service.
type ServiceStatus struct {
	Name        string `json:"name"`         // logical name: "samba", "nfs", "iscsi"
	DisplayName string `json:"display_name"` // human-readable label
	UnitName    string `json:"unit_name"`    // platform-specific unit/service name
	Active      bool   `json:"active"`
	Enabled     bool   `json:"enabled"`
	State       string `json:"state"`     // "active", "inactive", "failed", "unknown"
	Installed   bool   `json:"installed"` // unit file / rc.d script present
}

// managedServiceDef maps a logical service name to platform-specific unit names.
type managedServiceDef struct {
	name    string
	display string
	linux   []string // candidate systemd units, first installed one wins
	freebsd string
	// freebsdProc is the main daemon's process name on FreeBSD, used to
	// tell whether the service runs (see serviceStatusFreeBSD). Empty:
	// ask rc.d with onestatus.
	freebsdProc string
}

var managedServices = []managedServiceDef{
	{"samba", "Samba (SMB)", []string{"smbd"}, "samba_server", "smbd"},
	{"nfs", "NFS Server", []string{"nfs-kernel-server"}, "nfsd", "nfsd"},
	// The LIO target config (targetcli saveconfig) is restored at boot by
	// rtslib-fb-targetctl on Debian/Ubuntu and by target.service elsewhere.
	// Not iscsid — that is the open-iscsi initiator.
	{"iscsi", "iSCSI Target", []string{"rtslib-fb-targetctl", "target"}, "ctld", "ctld"},
	// Debian/Ubuntu ship the daemon unit in the wsdd-server package;
	// upstream and other distros name it wsdd.service.
	{"wsdd", "WS-Discovery (wsdd)", []string{"wsdd-server", "wsdd"}, "wsdd", ""},
}

// unitFor returns the platform-specific unit name for svc.
func (svc managedServiceDef) unitFor() string {
	if runtime.GOOS == "freebsd" {
		return svc.freebsd
	}
	return resolveLinuxUnit(svc.linux)
}

// resolveLinuxUnit returns the first candidate systemd knows about, or the
// first candidate when none is installed (reported as inactive).
func resolveLinuxUnit(candidates []string) string {
	if len(candidates) > 1 {
		for _, u := range candidates {
			if linuxUnitLoaded(u) {
				return u
			}
		}
	}
	return candidates[0]
}

// linuxUnitLoaded reports whether systemd has a unit file for u.
func linuxUnitLoaded(u string) bool {
	return systemdProp(u, "LoadState") == "loaded"
}

// systemdProp returns the value of a single unit property, or "" on error.
func systemdProp(unit, prop string) string {
	out, err := exec.Command("systemctl", "show", "-p", prop, "--value", unit).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// LookupService returns the status of one managed service. ok is false for
// unknown logical names; check st.Installed before acting on the unit.
func LookupService(logical string) (st ServiceStatus, ok bool) {
	for _, svc := range managedServices {
		if svc.name == logical {
			return svc.status(), true
		}
	}
	return ServiceStatus{}, false
}

// rcScriptExists reports whether a base or ports rc.d script exists for name.
func rcScriptExists(name string) bool {
	for _, dir := range []string{"/etc/rc.d/", "/usr/local/etc/rc.d/"} {
		if _, err := os.Stat(dir + name); err == nil {
			return true
		}
	}
	return false
}

// UnitParamsFile returns the EnvironmentFile of a systemd unit whose ExecStart
// expands $<variable>, or "" if the unit does not take its arguments that way.
// Used to locate a daemon's options file instead of hardcoding distro paths.
func UnitParamsFile(unit, variable string) string {
	if !strings.Contains(systemdProp(unit, "ExecStart"), "$"+variable) {
		return ""
	}
	// Format: "/etc/default/wsdd (ignore_errors=no)", possibly several.
	fields := strings.Fields(systemdProp(unit, "EnvironmentFiles"))
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return ""
	}
	return fields[0]
}

// ListServices returns the current status of all managed sharing services.
// Failures for individual services are swallowed; the state is set to "unknown".
func ListServices() []ServiceStatus {
	out := make([]ServiceStatus, 0, len(managedServices))
	for _, svc := range managedServices {
		out = append(out, svc.status())
	}
	return out
}

// status queries the platform service manager for svc.
func (svc managedServiceDef) status() ServiceStatus {
	unit := svc.unitFor()
	st := ServiceStatus{
		Name:        svc.name,
		DisplayName: svc.display,
		UnitName:    unit,
		State:       "unknown",
	}
	if runtime.GOOS == "freebsd" {
		st.Installed = rcScriptExists(unit)
		st.Active, st.Enabled, st.State = serviceStatusFreeBSD(unit, svc.freebsdProc)
	} else {
		st.Installed = linuxUnitLoaded(unit)
		st.Active, st.Enabled, st.State = serviceStatusLinux(unit)
	}
	return st
}

// serviceStatusLinux queries systemd for the unit's active and enabled states.
func serviceStatusLinux(unit string) (active, enabled bool, state string) {
	state = "unknown"
	if err := exec.Command("systemctl", "is-active", "--quiet", unit).Run(); err == nil {
		active = true
		state = "active"
	} else {
		// is-active exits 3 for inactive, 1 for failed/other — distinguish them.
		if svcExitCode(err) == 3 {
			state = "inactive"
		} else {
			// Check whether it's explicitly failed.
			if exec.Command("systemctl", "is-failed", "--quiet", unit).Run() == nil {
				state = "failed"
			} else {
				state = "inactive"
			}
		}
	}
	if exec.Command("systemctl", "is-enabled", "--quiet", unit).Run() == nil {
		enabled = true
	}
	return
}

// serviceStatusFreeBSD reports whether the service runs and is enabled.
// "Runs" means its main daemon process exists. rc.d's `status` exit code
// can't tell: for a service not enabled in rc.conf samba_server's exits 0
// with no output, so a stopped Samba looked running; when enabled it fails
// unless every enabled Samba daemon runs (nmbd too), and `onestatus` fails
// because winbindd isn't running (#306). Services without a known process
// name fall back to onestatus, which works whether or not they're enabled.
func serviceStatusFreeBSD(unit, proc string) (active, enabled bool, state string) {
	state = "unknown"
	running := exec.Command("service", unit, "onestatus")
	if proc != "" {
		running = exec.Command("pgrep", "-x", proc)
	}
	if running.Run() == nil {
		active = true
		state = "active"
	} else {
		state = "inactive"
	}
	// sysrc -n <key> prints the value from rc.conf; "YES" means enabled.
	key := strings.ReplaceAll(unit, "-", "_") + "_enable"
	if out, err := exec.Command("sysrc", "-n", key).Output(); err == nil {
		if strings.TrimSpace(string(out)) == "YES" {
			enabled = true
		}
	}
	return
}

// svcExitCode extracts the process exit code from an *exec.ExitError.
func svcExitCode(err error) int {
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	return -1
}
