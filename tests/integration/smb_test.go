//go:build integration

package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// TestSMBSurface drives the Samba endpoints: init, usershares, Samba users,
// [homes], and Time Machine shares. smb.conf is fully owned by dumpstore, so
// every write re-renders it and restarts smbd — the VM is a disposable host.
func TestSMBSurface(t *testing.T) {
	skipUnlessVMTool(t, "smbd")

	type smbStatus struct {
		Initialized bool   `json:"initialized"`
		ConfPath    string `json:"conf_path"`
	}
	conf := decode[smbStatus](t, apiOK(t, "GET", "/api/v1/smb/status", nil)).ConfPath

	// Init gate (#193): a distro-default smb.conf (no dumpstore header) is
	// not initialised; init backs it up to .pre-dumpstore and renders ours.
	// The VM's smb.conf and backup are set aside and restored afterwards.
	const distro = "# Sample configuration file for the Samba suite.\n[global]\n   workgroup = ITESTGROUP\n"
	vmExec(t, "for f in "+conf+" "+conf+".pre-dumpstore; do rm -f $f.itest-bak; [ -e $f ] && cp -p $f $f.itest-bak; done; true")
	t.Cleanup(func() {
		_, _ = vmExecErr("for f in " + conf + " " + conf + ".pre-dumpstore; do if [ -e $f.itest-bak ]; then mv $f.itest-bak $f; else rm -f $f; fi; done; smbcontrol all reload-config >/dev/null 2>&1; true")
	})
	vmExec(t, "rm -f "+conf+".pre-dumpstore; printf '"+distro+"' > "+conf)
	if decode[smbStatus](t, apiOK(t, "GET", "/api/v1/smb/status", nil)).Initialized {
		t.Fatalf("distro-default %s counted as initialized", conf)
	}
	apiStatus(t, http.StatusConflict, "GET", "/api/v1/smb/shares", nil)

	assertTasks(t, apiOK(t, "POST", "/api/v1/smb/init", nil))
	if !decode[smbStatus](t, apiOK(t, "GET", "/api/v1/smb/status", nil)).Initialized {
		t.Fatalf("smb not initialized after POST /api/v1/smb/init")
	}
	if got := vmExec(t, "cat "+conf+".pre-dumpstore"); strings.TrimSpace(got) != strings.TrimSpace(distro) {
		t.Fatalf("%s.pre-dumpstore = %q, want the distro file", conf, got)
	}
	if got := vmExec(t, "grep -c 'workgroup = ITESTGROUP' "+conf); strings.TrimSpace(got) != "1" {
		t.Fatalf("init did not carry the workgroup over into %s", conf)
	}
	smbdPID := smbdMainPID(t)

	t.Run("usershare", func(t *testing.T) {
		ds := testPool + "/itest-smb"
		const share = "itest-share"
		mp := createDataset(t, ds)
		t.Cleanup(func() { _, _ = vmExecErr("net usershare delete " + share + " 2>/dev/null; true") })

		assertTasks(t, apiOK(t, "PUT", v1("/smb/shares/%s", share), map[string]string{"dataset": ds}))
		if !hasUsershare(t, share) {
			t.Fatalf("share %s not listed after create", share)
		}
		b := apiOK(t, "DELETE", v1("/smb/shares/%s", share), nil)
		assertTasks(t, b)
		if r := decode[struct {
			Sharename string `json:"sharename"`
			Path      string `json:"path"`
		}](t, b); r.Sharename != share || r.Path != mp {
			t.Fatalf("delete response %+v, want sharename %s path %s", r, share, mp)
		}
		if hasUsershare(t, share) {
			t.Fatalf("share %s still listed after delete", share)
		}
		apiStatus(t, http.StatusNotFound, "DELETE", v1("/smb/shares/%s", share), nil)
		apiStatus(t, http.StatusBadRequest, "PUT", v1("/smb/shares/%s", "bad share!"), map[string]string{"dataset": ds})
		apiStatus(t, http.StatusBadRequest, "PUT", v1("/smb/shares/%s", share), map[string]string{})
	})

	t.Run("users", func(t *testing.T) {
		const user = "itest-smbuser"
		createUser(t, user)
		smbUsers := func() []string {
			r := decode[struct {
				Available bool     `json:"available"`
				Users     []string `json:"users"`
			}](t, apiOK(t, "GET", "/api/v1/smb/users", nil))
			if !r.Available {
				t.Fatalf("smb-users reports pdbedit unavailable")
			}
			return r.Users
		}
		assertTasks(t, apiOK(t, "PUT", v1("/smb/users/%s", user), map[string]string{"password": "itest-smb-pw"}))
		if !slices.Contains(smbUsers(), user) {
			t.Fatalf("%s not registered in Samba after add", user)
		}
		assertTasks(t, apiOK(t, "DELETE", v1("/smb/users/%s", user), nil))
		if slices.Contains(smbUsers(), user) {
			t.Fatalf("%s still registered in Samba after remove", user)
		}
		apiStatus(t, http.StatusBadRequest, "PUT", v1("/smb/users/%s", user), map[string]string{})
	})

	t.Run("homes", func(t *testing.T) {
		ds := testPool + "/itest-homes"
		createDataset(t, ds)
		t.Cleanup(func() {
			if status, _ := api(t, "DELETE", "/api/v1/smb/homes", nil); status != http.StatusOK {
				t.Logf("homes cleanup: DELETE returned %d", status)
			}
		})
		assertTasks(t, apiOK(t, "PUT", "/api/v1/smb/homes", map[string]string{"dataset": ds, "browseable": "yes"}))
		h := decode[struct {
			Enabled    bool   `json:"enabled"`
			Path       string `json:"path"`
			Browseable string `json:"browseable"`
		}](t, apiOK(t, "GET", "/api/v1/smb/homes", nil))
		if !h.Enabled || h.Browseable != "yes" || h.Path == "" {
			t.Fatalf("homes after enable: %+v", h)
		}
		assertTasks(t, apiOK(t, "DELETE", "/api/v1/smb/homes", nil))
		if decode[map[string]any](t, apiOK(t, "GET", "/api/v1/smb/homes", nil))["enabled"] != false {
			t.Fatalf("homes still enabled after delete")
		}
		apiStatus(t, http.StatusBadRequest, "PUT", "/api/v1/smb/homes", map[string]string{"dataset": ds, "browseable": "maybe"})
	})

	t.Run("timemachine", func(t *testing.T) {
		ds := testPool + "/itest-tm"
		const share = "itest-tm"
		createDataset(t, ds)
		t.Cleanup(func() { _, _ = api(t, "DELETE", v1("/smb/timemachine/%s", share), nil) })

		assertTasks(t, apiOK(t, "PUT", v1("/smb/timemachine/%s", share), map[string]string{
			"dataset": ds, "max_size": "10G",
		}))
		if !hasTimeMachine(t, share) {
			t.Fatalf("Time Machine share %s not listed after create", share)
		}
		assertTasks(t, apiOK(t, "DELETE", v1("/smb/timemachine/%s", share), nil))
		if hasTimeMachine(t, share) {
			t.Fatalf("Time Machine share %s still listed after delete", share)
		}
		apiStatus(t, http.StatusBadRequest, "PUT", v1("/smb/timemachine/%s", "bad share!"), map[string]string{"dataset": ds})
	})

	// Every write above re-rendered smb.conf. Samba must have been reloaded,
	// not restarted: a restart drops clients, and a few in quick succession
	// trip systemd's start limit and leave smbd failed.
	if smbdPID != "" {
		if after := smbdMainPID(t); after != smbdPID {
			t.Fatalf("smbd restarted by config writes: MainPID %s → %s", smbdPID, after)
		}
	}
}

// smbdMainPID returns smbd's systemd MainPID, or "" on non-systemd hosts.
func smbdMainPID(t *testing.T) string {
	t.Helper()
	if _, err := vmExecErr("command -v systemctl"); err != nil {
		return ""
	}
	pid := strings.TrimSpace(vmExec(t, "systemctl show -p MainPID --value smbd"))
	if pid == "" || pid == "0" {
		t.Fatalf("smbd not running (MainPID %q)", pid)
	}
	return pid
}

func hasUsershare(t *testing.T, name string) bool {
	t.Helper()
	// null when no usershares exist.
	for _, s := range decode[[]struct {
		Name string `json:"name"`
	}](t, apiOK(t, "GET", "/api/v1/smb/shares", nil)) {
		if s.Name == name {
			return true
		}
	}
	return false
}

func hasTimeMachine(t *testing.T, name string) bool {
	t.Helper()
	for _, s := range decode[[]struct {
		Name string `json:"name"`
	}](t, apiOK(t, "GET", "/api/v1/smb/timemachine", nil)) {
		if s.Name == name {
			return true
		}
	}
	return false
}

// TestSMBWriteWhileStopped: a config write must succeed while Samba is
// stopped and leave it running (#196). On FreeBSD `service samba_server
// reload` fails when Samba isn't running, so the apply playbook starts
// stopped services instead of reloading them. It only starts enabled ones
// (rc.d refuses the rest, #229), so Samba is enabled for the test rather
// than relying on an earlier test having left it enabled.
func TestSMBWriteWhileStopped(t *testing.T) {
	skipUnlessVMTool(t, "smbd")
	assertTasks(t, apiOK(t, "POST", "/api/v1/smb/init", nil))
	ensureServiceEnabled(t, "samba")

	stop := "systemctl stop smbd nmbd"
	running := "systemctl is-active --quiet smbd"
	if _, err := vmExecErr("command -v systemctl"); err != nil {
		// onestop works whether or not samba_server is enabled in rc.conf
		// (a plain stop of a disabled one prints "Cannot 'stop'" and exits
		// 0), and exits 1 for the never-running winbindd. status/onestatus
		// can't tell either: pgrep can (#229).
		stop = "service samba_server onestop >/dev/null 2>&1; true"
		running = "pgrep -x smbd >/dev/null"
	}
	// Leave Samba running for whatever runs next, whatever happens here.
	t.Cleanup(func() {
		if _, err := vmExecErr(running); err != nil {
			_, _ = vmExecErr("systemctl start smbd nmbd 2>/dev/null || { service samba_server start 2>&1 | grep -q Cannot && service samba_server onestart; }; true")
		}
	})

	vmExec(t, stop)
	if _, err := vmExecErr(running); err == nil {
		t.Fatal("Samba still running after stop — test setup failed")
	}

	// A usershare must not need a running smbd either: `net usershare add`
	// with the name "everyone" in its ACL asked smbd for the SID and failed
	// while Samba was stopped (every fresh FreeBSD VM). Usershare writes don't
	// touch the service, so Samba is still stopped here.
	usDS := testPool + "/itest-us-stopped"
	const usShare = "itest-us-stopped"
	createDataset(t, usDS)
	t.Cleanup(func() { _, _ = vmExecErr("net usershare delete " + usShare + " 2>/dev/null; true") })
	assertTasks(t, apiOK(t, "PUT", v1("/smb/shares/%s", usShare), map[string]string{"dataset": usDS}))
	assertTasks(t, apiOK(t, "DELETE", v1("/smb/shares/%s", usShare), nil))

	ds := testPool + "/itest-tm-stopped"
	const share = "itest-tm-stopped"
	createDataset(t, ds)
	t.Cleanup(func() { _, _ = api(t, "DELETE", v1("/smb/timemachine/%s", share), nil) })
	assertTasks(t, apiOK(t, "PUT", v1("/smb/timemachine/%s", share), map[string]string{"dataset": ds}))

	if _, err := vmExecErr(running); err != nil {
		t.Fatalf("Samba not running after a config write while it was stopped: %v", err)
	}
}

// ensureSMBInit initialises Samba for tests that need the init-gated SMB
// routes (#193) without depending on an earlier test having done it: a fresh
// CI VM ships the distro smb.conf, which is not initialised. When it has to
// initialise, the VM's smb.conf and any .pre-dumpstore backup are set aside
// first and restored on cleanup, so the host is left as it was. Returns false
// when Samba is not installed.
func ensureSMBInit(t *testing.T) bool {
	t.Helper()
	if _, err := vmExecErr("command -v smbd"); err != nil {
		return false
	}
	st := decode[struct {
		Initialized bool   `json:"initialized"`
		ConfPath    string `json:"conf_path"`
	}](t, apiOK(t, "GET", "/api/v1/smb/status", nil))
	if st.Initialized {
		return true
	}
	conf := st.ConfPath
	vmExec(t, "for f in "+conf+" "+conf+".pre-dumpstore; do rm -f $f.itest-bak; [ -e $f ] && cp -p $f $f.itest-bak; done; true")
	t.Cleanup(func() {
		_, _ = vmExecErr("for f in " + conf + " " + conf + ".pre-dumpstore; do if [ -e $f.itest-bak ]; then mv $f.itest-bak $f; else rm -f $f; fi; done; smbcontrol all reload-config >/dev/null 2>&1; true")
	})
	assertTasks(t, apiOK(t, "POST", "/api/v1/smb/init", nil))
	return true
}

// TestSMBApplyValidatesAndRollsBack covers #229 by running the installed
// smb_apply.yml directly, entirely on temp files: the VM's smb.conf and
// Samba are never touched. A rendered file testparm can't load is refused
// before anything is copied, and when (re)loading Samba fails after the
// copy, the previous file is put back.
func TestSMBApplyValidatesAndRollsBack(t *testing.T) {
	skipUnlessVMTool(t, "testparm")
	const dir = "/tmp/itest-smbapply"
	t.Cleanup(func() { vmExec(t, "rm -rf "+dir) })
	manager := "systemd"
	if out, _ := vmExecErr("uname -s"); strings.TrimSpace(out) == "FreeBSD" {
		manager = "rc"
	}
	const orig = "[global]\n  workgroup = ORIGINAL\n"
	vmExec(t, "rm -rf "+dir+" && mkdir -p "+dir+" && printf '"+orig+"' > "+dir+"/smb.conf"+
		" && printf '[global]\\n  workgroup = NEW\\n' > "+dir+"/good.conf"+
		" && printf '[global]\\n  workgroup = X\\n[broken\\n' > "+dir+"/bad.conf")
	apply := func(src, service string) (string, error) {
		vars := `{"src":"` + dir + "/" + src + `","smb_conf":"` + dir + `/smb.conf","dirs":"[]",` +
			`"samba_services":"[\"` + service + `\"]","service_manager":"` + manager + `"}`
		return vmExecErr("printf '%s' '" + vars + "' > " + dir + "/vars.json && " +
			"ansible-playbook -i /usr/local/lib/dumpstore/playbooks/inventory/localhost " +
			"/usr/local/lib/dumpstore/playbooks/smb_apply.yml -e @" + dir + "/vars.json 2>&1")
	}
	unchanged := func(what string) {
		t.Helper()
		if out := vmExec(t, "cat "+dir+"/smb.conf"); !strings.Contains(out, "ORIGINAL") || strings.Contains(out, "NEW") {
			t.Fatalf("%s: smb.conf = %q, want the original", what, out)
		}
	}

	out, err := apply("bad.conf", "itest-nosuchsvc")
	if err == nil || !strings.Contains(out, "Validate rendered smb.conf") {
		t.Fatalf("malformed config was not refused by testparm: err=%v\n%s", err, truncate([]byte(out), 1500))
	}
	unchanged("after a malformed config")

	out, err = apply("good.conf", "itest-nosuchsvc")
	if err == nil || !strings.Contains(out, "rolled back") {
		t.Fatalf("failed start was not rolled back: err=%v\n%s", err, truncate([]byte(out), 1500))
	}
	unchanged("after a failed start")
}

// TestWSDDApply covers POST /api/v1/smb/wsdd/apply (#235). Where the wsdd
// unit reads its options from a file (Linux, wsdd-server), the apply renders
// that file with Samba's workgroup and wsdd reports as managed. Where it
// doesn't (FreeBSD's rc.d reads smb4.conf itself) or wsdd is missing, the
// documented 409 comes back. The options file is restored afterwards.
func TestWSDDApply(t *testing.T) {
	if !ensureSMBInit(t) {
		skipMissingTool(t, "smbd not in VM %s", vmName)
	}
	type wsddStatus struct {
		Installed bool   `json:"installed"`
		ConfPath  string `json:"conf_path"`
		Managed   bool   `json:"managed"`
		Workgroup string `json:"workgroup"`
	}
	status := func() wsddStatus {
		st := decode[struct {
			WSDD *wsddStatus `json:"wsdd"`
		}](t, apiOK(t, "GET", "/api/v1/smb/status", nil))
		if st.WSDD == nil {
			t.Fatalf("smb status has no wsdd part")
		}
		return *st.WSDD
	}
	before := status()
	if !before.Installed || before.ConfPath == "" {
		body := apiStatus(t, http.StatusConflict, "POST", "/api/v1/smb/wsdd/apply", nil)
		if !strings.Contains(string(body), "wsdd") {
			t.Fatalf("409 doesn't explain itself: %s", truncate(body, 300))
		}
		if out, _ := vmExecErr("uname -s"); strings.TrimSpace(out) == "Linux" {
			skipMissingTool(t, "wsdd-server not installed in VM %s (only the 409 was checked)", vmName)
		}
		return
	}

	conf := before.ConfPath
	vmExec(t, "cp -p "+conf+" "+conf+".itest-bak")
	t.Cleanup(func() { _, _ = vmExecErr("mv " + conf + ".itest-bak " + conf) })

	assertTasks(t, apiOK(t, "POST", "/api/v1/smb/wsdd/apply", nil))
	after := status()
	if !after.Managed {
		t.Errorf("wsdd after apply: %+v, want managed", after)
	}
	got := vmExec(t, "cat "+conf)
	if !strings.Contains(got, "WSDD_PARAMS=") || !strings.Contains(got, "--workgroup "+after.Workgroup) {
		t.Fatalf("%s after apply:\n%s\nwant WSDD_PARAMS with --workgroup %s", conf, got, after.Workgroup)
	}
}
