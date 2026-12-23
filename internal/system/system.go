// Package system collects host and process information without external dependencies.
package system

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var startTime = time.Now()

// User represents a local user from /etc/passwd.
type User struct {
	Username string `json:"username"`
	UID      int    `json:"uid"`
	GID      int    `json:"gid"`
	Home     string `json:"home"`
	Shell    string `json:"shell"`
}

// Group represents a local group from /etc/group.
type Group struct {
	Name    string   `json:"name"`
	GID     int      `json:"gid"`
	Members []string `json:"members"`
}

// ListUsers parses /etc/passwd and returns all local users.
func ListUsers() ([]User, error) {
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return nil, err
	}
	return parsePasswd(string(data)), nil
}

// parsePasswd parses passwd(5) content. A line whose UID or GID isn't a
// number is skipped: it used to become UID 0, i.e. root (#235).
func parsePasswd(data string) []User {
	users := make([]User, 0)
	for _, line := range strings.Split(data, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.SplitN(line, ":", 7)
		if len(f) < 7 {
			continue
		}
		uid, uerr := strconv.Atoi(f[2])
		gid, gerr := strconv.Atoi(f[3])
		if uerr != nil || gerr != nil {
			continue
		}
		users = append(users, User{
			Username: f[0],
			UID:      uid,
			GID:      gid,
			Home:     f[5],
			Shell:    strings.TrimSpace(f[6]),
		})
	}
	return users
}

// ListGroups parses /etc/group and returns all local groups.
func ListGroups() ([]Group, error) {
	data, err := os.ReadFile("/etc/group")
	if err != nil {
		return nil, err
	}
	return parseGroup(string(data)), nil
}

// parseGroup parses group(5) content; a line with a non-numeric GID is
// skipped (#235).
func parseGroup(data string) []Group {
	groups := make([]Group, 0)
	for _, line := range strings.Split(data, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		f := strings.SplitN(line, ":", 4)
		if len(f) < 4 {
			continue
		}
		gid, err := strconv.Atoi(f[2])
		if err != nil {
			continue
		}
		members := make([]string, 0)
		if f[3] != "" {
			for _, m := range strings.Split(f[3], ",") {
				if m = strings.TrimSpace(m); m != "" {
					members = append(members, m)
				}
			}
		}
		groups = append(groups, Group{Name: f[0], GID: gid, Members: members})
	}
	return groups
}

// ErrSambaNotAvailable is returned by ListSambaUsers when pdbedit is not in PATH.
var ErrSambaNotAvailable = fmt.Errorf("pdbedit not found in PATH — is Samba installed?")

// ListSambaUsers runs pdbedit -L and returns the usernames registered in the
// Samba tdbsam database. Returns ErrSambaNotAvailable when pdbedit is absent.
func ListSambaUsers() ([]string, error) {
	if _, err := exec.LookPath("pdbedit"); err != nil {
		return nil, ErrSambaNotAvailable
	}
	out, err := output("pdbedit", "-L")
	if err != nil {
		return nil, err
	}
	var users []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// pdbedit -L format: "username:uid:Full Name"
		parts := strings.SplitN(line, ":", 2)
		if len(parts) >= 1 && parts[0] != "" {
			users = append(users, parts[0])
		}
	}
	return users, nil
}

// shellsFile is /etc/shells; a variable for tests.
var shellsFile = "/etc/shells"

// noLoginShells are the shells of accounts that must not log in, such as
// Samba-only users. Neither Linux nor FreeBSD lists them in /etc/shells,
// yet most system accounts use one (#315). Only those present on the host
// count.
var noLoginShells = []string{"/usr/sbin/nologin", "/sbin/nologin", "/usr/bin/false", "/bin/false"}

// ListShells returns the shells a user may be given: the login shells in
// /etc/shells, then the no-login shells present on the host. A no-login
// shell that is a symlink to one already listed (/sbin/nologin on merged-/usr
// systems) is left out, so the UI offers each once. Falls back to a minimal
// list if /etc/shells is missing.
func ListShells() []string {
	var shells []string
	if data, err := os.ReadFile(shellsFile); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line[0] == '#' {
				continue
			}
			shells = append(shells, line)
		}
	} else {
		shells = []string{"/bin/sh"}
	}
	seen := map[string]bool{}
	for _, sh := range shells {
		seen[resolvePath(sh)] = true
	}
	for _, sh := range noLoginShells {
		if _, err := os.Stat(sh); err != nil {
			continue
		}
		if r := resolvePath(sh); !seen[r] {
			seen[r] = true
			shells = append(shells, sh)
		}
	}
	return shells
}

// ValidShell reports whether sh may be set as a user's shell: listed in
// /etc/shells, or a no-login shell present on the host (#315).
func ValidShell(sh string) bool {
	if slices.Contains(ListShells(), sh) {
		return true
	}
	if slices.Contains(noLoginShells, sh) {
		_, err := os.Stat(sh)
		return err == nil
	}
	return false
}

// resolvePath follows symlinks, returning p itself when that fails.
func resolvePath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// UIDMin returns the minimum UID for regular users from /etc/login.defs
// (default 1000; FreeBSD has no login.defs).
func UIDMin() int {
	data, err := os.ReadFile("/etc/login.defs")
	if err != nil {
		return 1000
	}
	return parseUIDMin(string(data))
}

// parseUIDMin returns the UID_MIN value from login.defs(5) content, or 1000.
// Only the exact key counts: a key that merely starts with UID_MIN used to
// match too (#235).
func parseUIDMin(data string) int {
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "UID_MIN" {
			if v, err := strconv.Atoi(f[1]); err == nil {
				return v
			}
		}
	}
	return 1000
}

// SoftwareTool holds the name and detected version of an external tool.
// Version is empty when the tool is not found (rendered as N/A in the UI).
type SoftwareTool struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Required bool   `json:"required"`          // dumpstore core does not function without it
	Feature  string `json:"feature,omitempty"` // what the tool enables when optional
}

// NetworkInterface holds information about a single network interface.
type NetworkInterface struct {
	Name      string   `json:"name"`
	State     string   `json:"state"` // "up" | "down"
	MAC       string   `json:"mac"`
	MTU       int      `json:"mtu"`
	Addrs     []string `json:"addrs"`      // IPv4 and IPv6 CIDRs
	SpeedMbps int      `json:"speed_mbps"` // -1 if unknown
	RxBytes   int64    `json:"rx_bytes"`
	TxBytes   int64    `json:"tx_bytes"`
	Virtual   bool     `json:"virtual"` // loopback or known virtual prefix
}

// GetNetworkInterfaces returns a snapshot of all network interfaces.
func GetNetworkInterfaces() ([]NetworkInterface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	// On FreeBSD, gather speeds for all interfaces in one exec.
	var bsdSpeeds map[string]int
	if runtime.GOOS == "freebsd" {
		bsdSpeeds = parseBSDIfaceSpeeds()
	}
	result := make([]NetworkInterface, 0, len(ifaces))
	for _, iface := range ifaces {
		ni := NetworkInterface{
			Name:      iface.Name,
			MAC:       iface.HardwareAddr.String(),
			MTU:       iface.MTU,
			SpeedMbps: -1,
		}
		if iface.Flags&net.FlagUp != 0 {
			ni.State = "up"
		} else {
			ni.State = "down"
		}
		ni.Virtual = iface.Flags&net.FlagLoopback != 0 || isVirtualIface(iface.Name)
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ni.Addrs = append(ni.Addrs, a.String())
		}
		switch runtime.GOOS {
		case "linux":
			ni.SpeedMbps = linuxIfaceSpeed(iface.Name)
			ni.RxBytes = linuxIfaceStat(iface.Name, "rx_bytes")
			ni.TxBytes = linuxIfaceStat(iface.Name, "tx_bytes")
		case "freebsd":
			if s, ok := bsdSpeeds[iface.Name]; ok {
				ni.SpeedMbps = s
			}
		}
		result = append(result, ni)
	}
	return result, nil
}

var virtualIfacePrefixes = []string{"docker", "virbr", "veth", "br-", "tun", "tap"}

func isVirtualIface(name string) bool {
	for _, pfx := range virtualIfacePrefixes {
		if strings.HasPrefix(name, pfx) {
			return true
		}
	}
	return false
}

func linuxIfaceSpeed(name string) int {
	data, err := os.ReadFile("/sys/class/net/" + name + "/speed")
	if err != nil {
		return -1
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || v < 0 {
		return -1
	}
	return v
}

func linuxIfaceStat(name, stat string) int64 {
	data, err := os.ReadFile("/sys/class/net/" + name + "/statistics/" + stat)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	return v
}

// parseBSDIfaceSpeeds runs a single "ifconfig -a" and returns a map of
// interface name → link speed in Mbps. Returns nil on error.
func parseBSDIfaceSpeeds() map[string]int {
	out, err := output("ifconfig", "-a")
	if err != nil {
		return nil
	}
	speeds := make(map[string]int)
	var cur string
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' {
			if idx := strings.IndexByte(line, ':'); idx > 0 {
				cur = line[:idx]
			}
			continue
		}
		if cur == "" {
			continue
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "media:") {
			continue
		}
		for _, p := range strings.Fields(line) {
			if idx := strings.Index(p, "base"); idx > 0 {
				if v, err := strconv.Atoi(p[:idx]); err == nil {
					speeds[cur] = v
				}
			}
		}
	}
	return speeds
}

// Info holds a snapshot of host and process statistics.
type Info struct {
	// Host
	Hostname   string  `json:"hostname"`
	OS         string  `json:"os"`
	Arch       string  `json:"arch"`
	Kernel     string  `json:"kernel"`
	CPUCount   int     `json:"cpu_count"`
	UptimeSecs float64 `json:"uptime_secs"`
	Load1      float64 `json:"load1"`
	Load5      float64 `json:"load5"`
	Load15     float64 `json:"load15"`

	// Process (dumpstore itself)
	PID            int     `json:"pid"`
	ProcUptimeSecs float64 `json:"proc_uptime_secs"`
	HeapAllocMB    float64 `json:"heap_alloc_mb"`
	SysMB          float64 `json:"sys_mb"`
	Goroutines     int     `json:"goroutines"`
	NumGC          uint32  `json:"num_gc"`

	// External software
	Software []SoftwareTool `json:"software"`

	// Platform warnings (e.g. misconfigured services)
	Warnings []string `json:"warnings,omitempty"`
}

// Get collects and returns current system and process information.
func Get() Info {
	hostname, _ := os.Hostname()

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	info := Info{
		Hostname:       hostname,
		OS:             runtime.GOOS,
		Arch:           runtime.GOARCH,
		Kernel:         kernelRelease(),
		CPUCount:       runtime.NumCPU(),
		UptimeSecs:     systemUptime(),
		PID:            os.Getpid(),
		ProcUptimeSecs: time.Since(startTime).Seconds(),
		HeapAllocMB:    float64(ms.HeapAlloc) / 1024 / 1024,
		SysMB:          float64(ms.Sys) / 1024 / 1024,
		Goroutines:     runtime.NumGoroutine(),
		NumGC:          ms.NumGC,
	}
	info.Load1, info.Load5, info.Load15 = loadAverages()
	info.Software, info.Warnings = cachedProbes()
	return info
}

// probeTTL bounds how stale the Installed Software list and platform warnings
// may be. The probes exec ~13 external binaries (seconds in total, #139) and
// the frontend polls sysinfo every 60s per tab, while installed software
// changes rarely.
const probeTTL = 5 * time.Minute

// collectProbes runs the expensive probes; a variable so tests can count calls.
var collectProbes = func() ([]SoftwareTool, []string) {
	return softwareVersions(), platformWarnings()
}

var probeCache struct {
	mu       sync.Mutex
	at       time.Time
	software []SoftwareTool
	warnings []string
}

// cachedProbes returns the probe results, re-running them once probeTTL has
// elapsed. The lock is held across the refresh so concurrent requests wait
// for one probe round instead of each starting their own.
func cachedProbes() ([]SoftwareTool, []string) {
	probeCache.mu.Lock()
	defer probeCache.mu.Unlock()
	if probeCache.at.IsZero() || time.Since(probeCache.at) >= probeTTL {
		probeCache.software, probeCache.warnings = collectProbes()
		probeCache.at = time.Now()
	}
	return probeCache.software, probeCache.warnings
}

func kernelRelease() string {
	out, err := runCmd("uname", "-r")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func systemUptime() float64 {
	switch runtime.GOOS {
	case "linux":
		// /proc/uptime: "12345.67 23456.78\n"
		data, err := os.ReadFile("/proc/uptime")
		if err == nil {
			if parts := strings.Fields(string(data)); len(parts) >= 1 {
				v, _ := strconv.ParseFloat(parts[0], 64)
				return v
			}
		}
	default:
		// FreeBSD/others: sysctl -n kern.boottime → "{ sec = 1234567890, usec = 0 } ..."
		out, err := runCmd("sysctl", "-n", "kern.boottime")
		if err == nil {
			if i := strings.Index(out, "sec = "); i >= 0 {
				s := out[i+6:]
				if j := strings.IndexAny(s, ", }"); j >= 0 {
					s = s[:j]
				}
				if sec, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
					return time.Since(time.Unix(sec, 0)).Seconds()
				}
			}
		}
	}
	return 0
}

func loadAverages() (load1, load5, load15 float64) {
	switch runtime.GOOS {
	case "linux":
		// /proc/loadavg: "0.52 0.58 0.59 1/312 12345\n"
		data, err := os.ReadFile("/proc/loadavg")
		if err == nil {
			if parts := strings.Fields(string(data)); len(parts) >= 3 {
				load1, _ = strconv.ParseFloat(parts[0], 64)
				load5, _ = strconv.ParseFloat(parts[1], 64)
				load15, _ = strconv.ParseFloat(parts[2], 64)
			}
		}
	default:
		// FreeBSD: "{ 0.52 0.58 0.59 }"
		out, err := runCmd("sysctl", "-n", "vm.loadavg")
		if err == nil {
			s := strings.Trim(strings.TrimSpace(out), "{}")
			if parts := strings.Fields(s); len(parts) >= 3 {
				load1, _ = strconv.ParseFloat(parts[0], 64)
				load5, _ = strconv.ParseFloat(parts[1], 64)
				load15, _ = strconv.ParseFloat(parts[2], 64)
			}
		}
	}
	return
}

func runCmd(name string, args ...string) (string, error) {
	out, err := output(name, args...)
	return string(out), err
}

// probeVersion runs cmd with args and returns the first non-empty line of
// combined stdout+stderr. Returns "" if the binary is not found.
func probeVersion(cmd string, args ...string) string {
	if _, err := exec.LookPath(cmd); err != nil {
		return ""
	}
	var out bytes.Buffer
	c, cancel := command(cmd, args...)
	defer cancel()
	c.Stdout = &out
	c.Stderr = &out
	_ = c.Run() // ignore exit code — many tools exit non-zero for --version
	for _, line := range strings.Split(out.String(), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return "installed"
}

// probePresence returns "installed" if cmd is found in PATH, "" otherwise.
func probePresence(cmd string) string {
	if _, err := exec.LookPath(cmd); err != nil {
		return ""
	}
	return "installed"
}

// probePython probes for a Python 3 interpreter.
// On FreeBSD python3 may not be in the service PATH; try versioned names
// and the /usr/local/bin prefix as fallbacks.
func probePython() string {
	if v := probeVersion("python3", "--version"); v != "" {
		return v
	}
	if runtime.GOOS == "freebsd" {
		for _, name := range []string{
			"/usr/local/bin/python3",
			"python3.13", "python3.12", "python3.11",
		} {
			if v := probeVersion(name, "--version"); v != "" {
				return v
			}
		}
	}
	return ""
}

// detectPkgManager returns the name+version of the first known package manager found.
func detectPkgManager() string {
	managers := []struct{ cmd, varg string }{
		{"apt", "--version"},
		{"dnf", "--version"},
		{"yum", "--version"},
		{"pacman", "--version"},
		{"zypper", "--version"},
		{"apk", "--version"},
		{"pkg", "--version"},
	}
	for _, m := range managers {
		if v := probeVersion(m.cmd, m.varg); v != "" {
			return v
		}
	}
	return ""
}

// SambaInstallHint returns a distro-specific install command when smbd is not
// found. Returns "" if smbd is already available in PATH or at the FreeBSD
// default path.
func SambaInstallHint() string {
	// Check standard PATH first, then FreeBSD default location.
	if _, err := exec.LookPath("smbd"); err == nil {
		return ""
	}
	if _, err := os.Stat("/usr/local/sbin/smbd"); err == nil {
		return ""
	}

	managers := []struct {
		cmd  string
		hint string
	}{
		{"apt", "apt install samba"},
		{"dnf", "dnf install samba"},
		{"yum", "yum install samba"},
		{"pacman", "pacman -S samba"},
		{"zypper", "zypper install samba"},
		{"apk", "apk add samba"},
		{"pkg", "pkg install samba416"},
	}
	for _, m := range managers {
		if _, err := exec.LookPath(m.cmd); err == nil {
			return m.hint
		}
	}
	return "install the samba package for your distribution"
}

// WSDDInstallHint returns a distro-specific install command for the wsdd
// daemon. Debian/Ubuntu split the service unit into the wsdd-server package.
func WSDDInstallHint() string {
	managers := []struct {
		cmd  string
		hint string
	}{
		{"apt", "apt install wsdd-server"},
		{"dnf", "dnf install wsdd"},
		{"pacman", "pacman -S wsdd"},
		{"zypper", "zypper install wsdd"},
		{"apk", "apk add wsdd"},
		{"pkg", "pkg install -g 'py3*-wsdd'"}, // flavor tracks the ports' default Python
	}
	for _, m := range managers {
		if _, err := exec.LookPath(m.cmd); err == nil {
			return m.hint
		}
	}
	return "install the wsdd package for your distribution"
}

// probeISCSIBackend returns "targetcli <version>" on Linux or "ctld (installed)"
// on FreeBSD, whichever is found first. Returns "" if neither is present.
func probeISCSIBackend() string {
	if v := probeVersion("targetcli", "version"); v != "" {
		return "targetcli — " + v
	}
	if v := probePresence("ctld"); v != "" {
		return "ctld — " + v
	}
	return ""
}

// probeNFSServer returns "installed" when the platform NFS server tool is present.
// Linux uses exportfs (from nfs-kernel-server/nfs-utils).
// FreeBSD ships nfsd in the base system, so we probe mountd instead.
func probeNFSServer() string {
	if runtime.GOOS == "freebsd" {
		return probePresence("mountd")
	}
	return probePresence("exportfs")
}

// reverseProxies are the proxies detected for the Installed Software list,
// with the arguments that print their version. dumpstore serves plain HTTP
// (built-in TLS was removed, #190); HTTPS comes from one of these in front
// of it. Detection only: dumpstore doesn't configure them.
var reverseProxies = []struct{ name, versionArg string }{
	{"caddy", "version"},
	{"nginx", "-v"},
	{"haproxy", "-v"},
}

// probeReverseProxy names every installed reverse proxy with its version
// line ("caddy v2.6.2 …; nginx version: nginx/1.24.0"), or "" for none.
func probeReverseProxy() string {
	var found []string
	for _, p := range reverseProxies {
		v := probeVersion(p.name, p.versionArg)
		if v == "" {
			continue
		}
		if !strings.Contains(strings.ToLower(v), p.name) {
			v = p.name + " " + v
		}
		found = append(found, v)
	}
	return strings.Join(found, "; ")
}

func softwareVersions() []SoftwareTool {
	return []SoftwareTool{
		{Name: "ZFS", Version: probeVersion("zfs", "version"), Required: true},
		{Name: "Ansible", Version: probeVersion("ansible-playbook", "--version"), Required: true},
		{Name: "Python", Version: probePython(), Required: true},
		{Name: "smartctl", Version: probeVersion("smartctl", "--version"), Feature: "SMART drive health"},
		{Name: "NFS server", Version: probeNFSServer(), Feature: "NFS sharing"},
		{Name: "nfs4-acl-tools", Version: probePresence("nfs4_setfacl"), Feature: "NFSv4 ACLs"},
		{Name: "setfacl (ACL)", Version: probePresence("setfacl"), Feature: "POSIX ACLs"},
		{Name: "zfs-auto-snapshot", Version: probePresence("zfs-auto-snapshot"), Feature: "Auto-snapshots"},
		{Name: "Samba (smbd)", Version: probeVersion("smbd", "--version"), Feature: "SMB shares"},
		{Name: "wsdd (WS-Discovery)", Version: probePresence("wsdd"), Feature: "Windows share discovery"},
		{Name: "iSCSI backend", Version: probeISCSIBackend(), Feature: "iSCSI targets"},
		{Name: "Reverse proxy", Version: probeReverseProxy(), Feature: "HTTPS in front of dumpstore"},
		{Name: "Package manager", Version: detectPkgManager(), Feature: "Install hints"},
	}
}

// platformWarnings returns warnings for common misconfigurations.
func platformWarnings() []string {
	var w []string
	if runtime.GOOS == "freebsd" {
		// #136: userland binaries can be present while the kernel module is not
		// loaded. -q also matches modules compiled into a custom kernel.
		if err := run("kldstat", "-q", "-m", "zfs"); err != nil {
			w = append(w, "ZFS kernel module is not loaded — run 'kldload zfs' or set zfs_enable=YES in rc.conf")
		}

		// #76: Check zfs_enable in rc.conf — pools won't mount after reboot without it.
		out, err := output("sysrc", "-n", "zfs_enable")
		if err != nil || strings.TrimSpace(string(out)) != "YES" {
			w = append(w, "zfs_enable is not set to YES in rc.conf — ZFS pools will not mount after reboot")
		}
	}
	return w
}
