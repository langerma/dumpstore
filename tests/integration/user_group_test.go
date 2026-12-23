//go:build integration

package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

type sysUser struct {
	Username string `json:"username"`
	UID      int    `json:"uid"`
	Shell    string `json:"shell"`
	Home     string `json:"home"`
}

type sysGroup struct {
	Name    string   `json:"name"`
	GID     int      `json:"gid"`
	Members []string `json:"members"`
}

func userByName(t *testing.T, name string) (sysUser, bool) {
	t.Helper()
	for _, u := range decode[[]sysUser](t, apiOK(t, "GET", "/api/v1/users", nil)) {
		if u.Username == name {
			return u, true
		}
	}
	return sysUser{}, false
}

func groupByName(t *testing.T, name string) (sysGroup, bool) {
	t.Helper()
	for _, g := range decode[[]sysGroup](t, apiOK(t, "GET", "/api/v1/groups", nil)) {
		if g.Name == name {
			return g, true
		}
	}
	return sysGroup{}, false
}

// TestUserLifecycle creates a user, manages its SSH keys, modifies it, and
// deletes it — verifying /etc/passwd state via the API and `id` in the VM.
func TestUserLifecycle(t *testing.T) {
	const name = "itest-user"
	const extra = "itest-extra"
	removeGroupInVM(extra)
	t.Cleanup(func() { removeGroupInVM(extra) })

	createUser(t, name)
	u, ok := userByName(t, name)
	if !ok || u.Shell != "/bin/sh" {
		t.Fatalf("user after create: %+v (found %v), want shell /bin/sh", u, ok)
	}
	vmExec(t, "id "+name)

	// SSH keys: empty → add → listed with ssh-keygen's fingerprint → remove
	// by fingerprint. This key's fingerprint contains both '/' and '+', so
	// the DELETE path only resolves if the segment is percent-encoded.
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOKtWwfbM2iF+MtO37AgDseyCwAS8RAERcXAj41LUEHu itest@host"
	type sshKey struct {
		Key         string `json:"key"`
		Type        string `json:"type"`
		Fingerprint string `json:"fingerprint"`
		Comment     string `json:"comment"`
	}
	keys := func() []sshKey {
		return decode[struct {
			Keys []sshKey `json:"keys"`
		}](t, apiOK(t, "GET", v1("/users/%s/ssh-keys", name), nil)).Keys
	}
	if k := keys(); len(k) != 0 {
		t.Fatalf("fresh user has keys: %v", k)
	}
	assertTasks(t, apiOK(t, "POST", v1("/users/%s/ssh-keys", name), map[string]string{"key": key}))
	i := slices.IndexFunc(keys(), func(k sshKey) bool { return k.Key == key })
	if i < 0 {
		t.Fatalf("key not listed after add: %v", keys())
	}
	got := keys()[i]
	wantFP := strings.Fields(vmExec(t, "f=$(mktemp) && echo '"+key+"' > $f && ssh-keygen -lf $f; rc=$?; rm -f $f; exit $rc"))
	if len(wantFP) < 2 || got.Fingerprint != wantFP[1] || got.Type != "ssh-ed25519" || got.Comment != "itest@host" {
		t.Fatalf("listed key %+v, want type ssh-ed25519, comment itest@host, fingerprint from ssh-keygen -lf: %v", got, wantFP)
	}
	assertTasks(t, apiOK(t, "DELETE", v1("/users/%s/ssh-keys/%s", name, got.Fingerprint), nil))
	if k := keys(); len(k) != 0 {
		t.Fatalf("key still listed after delete: %v", k)
	}
	apiStatus(t, http.StatusNotFound, "DELETE", v1("/users/%s/ssh-keys/%s", name, got.Fingerprint), nil)
	apiStatus(t, http.StatusBadRequest, "POST", v1("/users/%s/ssh-keys", name), map[string]string{"key": "not-a-key"})

	// Modify: shell + supplementary group. nologin isn't in /etc/shells on
	// either platform but is an allowed no-login shell (#315); bash isn't
	// listed on stock FreeBSD.
	apiStatus(t, http.StatusCreated, "POST", "/api/v1/groups", map[string]string{"groupname": extra})
	assertTasks(t, apiOK(t, "PUT", v1("/users/%s", name), map[string]string{
		"shell": "/usr/sbin/nologin", "user_groups": extra,
	}))
	if u, _ := userByName(t, name); u.Shell != "/usr/sbin/nologin" {
		t.Errorf("shell after modify: %q, want /usr/sbin/nologin", u.Shell)
	}
	if out := vmExec(t, "id -nG "+name); !strings.Contains(out, extra) {
		t.Errorf("user not in %s after modify: %q", extra, out)
	}

	// Omitting user_groups leaves the supplementary groups alone (#267):
	// a shell-only change used to run `usermod -G ''` and drop them all.
	assertTasks(t, apiOK(t, "PUT", v1("/users/%s", name), map[string]string{"shell": "/bin/sh"}))
	if out := vmExec(t, "id -nG "+name); !strings.Contains(out, extra) {
		t.Errorf("shell-only modify dropped supplementary group %s: %q", extra, out)
	}
	// An explicit empty user_groups still clears them: the edit dialog
	// relies on this to remove a user's last supplementary group.
	assertTasks(t, apiOK(t, "PUT", v1("/users/%s", name), map[string]string{"user_groups": ""}))
	if out := vmExec(t, "id -nG "+name); strings.Contains(out, extra) {
		t.Errorf("user still in %s after user_groups=\"\": %q", extra, out)
	}

	assertTasks(t, apiOK(t, "DELETE", v1("/users/%s", name), nil))
	if _, ok := userByName(t, name); ok {
		t.Fatalf("user still present after delete")
	}
	apiStatus(t, http.StatusNotFound, "DELETE", v1("/users/%s", name), nil)
}

// TestSSHKeyForeignPrimaryGroup adds a key for a user whose primary group is
// not named after the user (#197): .ssh must get the user's primary GID.
func TestSSHKeyForeignPrimaryGroup(t *testing.T) {
	const name = "itest-sshuser"
	const grp = "itest-sshgrp"
	removeUserInVM(name)
	removeGroupInVM(grp)
	t.Cleanup(func() { removeUserInVM(name); removeGroupInVM(grp) })

	apiStatus(t, http.StatusCreated, "POST", "/api/v1/groups", map[string]string{"groupname": grp})
	assertTasks(t, apiStatus(t, http.StatusCreated, "POST", "/api/v1/users", map[string]any{
		"username": name, "shell": "/bin/sh", "group": grp, "create_group": false,
	}))
	if _, ok := groupByName(t, name); ok {
		t.Fatalf("group %s exists; the test needs a user without a same-named group", name)
	}

	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOKtWwfbM2iF+MtO37AgDseyCwAS8RAERcXAj41LUEHu itest@host"
	assertTasks(t, apiOK(t, "POST", v1("/users/%s/ssh-keys", name), map[string]string{"key": key}))
	// GNU stat -c, BSD stat -f — whichever works.
	home := strings.TrimSpace(vmExec(t, "getent passwd "+name+" | cut -d: -f6"))
	owner := strings.TrimSpace(vmExec(t, "f="+home+"/.ssh/authorized_keys; stat -c '%U:%G' $f 2>/dev/null || stat -f '%Su:%Sg' $f"))
	if owner != name+":"+grp {
		t.Fatalf("authorized_keys owned by %q, want %s:%s", owner, name, grp)
	}
}

// TestExtraVarsNotTemplated (#214): Jinja syntax in a value must reach the
// playbook as literal text. Before the fix Ansible evaluated it — the key
// comment came back as "xxx" and the password was set to "pwd!".
func TestExtraVarsNotTemplated(t *testing.T) {
	const name = "itest-jinja"
	const password = `p{{ "w" }}d{% if 1 %}!{% endif %}`
	removeUserInVM(name)
	t.Cleanup(func() { removeUserInVM(name) })
	assertTasks(t, apiStatus(t, http.StatusCreated, "POST", "/api/v1/users", map[string]any{
		"username": name, "shell": "/bin/sh", "password": password, "create_group": true,
	}))

	// Compare the stored hash with crypt(3) of the literal password; the
	// password goes through the environment, so no shell quoting is involved.
	hash := "h=$(getent shadow " + name + " 2>/dev/null | cut -d: -f2); " +
		"[ -n \"$h\" ] || h=$(pw usershow " + name + " | cut -d: -f2); "
	check := hash + `H="$h" P='` + password + `' python3 -W ignore -c ` +
		`'import crypt, os; print("match" if crypt.crypt(os.environ["P"], os.environ["H"]) == os.environ["H"] else "nomatch")'`
	if out := strings.TrimSpace(vmExec(t, check)); out != "match" {
		t.Errorf("stored password does not match the literal %q: %s", password, out)
	}

	const comment = "{{ 'x' * 3 }}"
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOKtWwfbM2iF+MtO37AgDseyCwAS8RAERcXAj41LUEHu " + comment
	assertTasks(t, apiOK(t, "POST", v1("/users/%s/ssh-keys", name), map[string]string{"key": key}))
	keys := decode[struct {
		Keys []struct {
			Comment string `json:"comment"`
		} `json:"keys"`
	}](t, apiOK(t, "GET", v1("/users/%s/ssh-keys", name), nil)).Keys
	if len(keys) != 1 || keys[0].Comment != comment {
		t.Errorf("key comments = %+v, want one literal %q", keys, comment)
	}
}

// TestUserNegatives covers the guards: invalid names, system users, missing users.
func TestUserNegatives(t *testing.T) {
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/users", map[string]string{"username": "bad name"})
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/users", map[string]string{"username": ""})
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/users", map[string]string{"username": "itest-x", "shell": "bin/sh"})
	// #315: a shell must be listed in /etc/shells or an installed no-login
	// shell, and a home must be a clean path.
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/users", map[string]string{"username": "itest-x", "shell": "/tmp/itest-shell"})
	apiStatus(t, http.StatusBadRequest, "PUT", "/api/v1/users/itest-nonexistent", map[string]string{"home": "/home/../etc"})
	// daemon (uid 1 on Linux and FreeBSD) is a system user.
	apiStatus(t, http.StatusForbidden, "DELETE", "/api/v1/users/daemon", nil)
	apiStatus(t, http.StatusForbidden, "PUT", "/api/v1/users/daemon", map[string]string{"shell": "/bin/sh"})
	apiStatus(t, http.StatusNotFound, "PUT", "/api/v1/users/itest-nonexistent", map[string]string{"shell": "/bin/sh"})
	apiStatus(t, http.StatusNotFound, "GET", "/api/v1/users/itest-nonexistent/ssh-keys", nil)
}

// TestGroupLifecycle creates, modifies (members, rename), and deletes a group.
func TestGroupLifecycle(t *testing.T) {
	const name = "itest-group"
	const renamed = "itest-group2"
	const member = "itest-member"
	removeGroupInVM(name)
	removeGroupInVM(renamed)
	t.Cleanup(func() { removeGroupInVM(name); removeGroupInVM(renamed) })
	createUser(t, member)

	assertTasks(t, apiStatus(t, http.StatusCreated, "POST", "/api/v1/groups", map[string]string{"groupname": name}))
	if _, ok := groupByName(t, name); !ok {
		t.Fatalf("group %s not listed after create", name)
	}

	apiStatus(t, http.StatusBadRequest, "PUT", v1("/groups/%s", name), map[string]string{"members": "itest-nobody-here"})

	assertTasks(t, apiOK(t, "PUT", v1("/groups/%s", name), map[string]string{"members": member, "new_name": renamed}))
	g, ok := groupByName(t, renamed)
	if !ok || !slices.Contains(g.Members, member) {
		t.Fatalf("group after modify: %+v (found %v), want renamed with member %s", g, ok, member)
	}
	if _, ok := groupByName(t, name); ok {
		t.Fatalf("old group name %s still present after rename", name)
	}

	assertTasks(t, apiOK(t, "DELETE", v1("/groups/%s", renamed), nil))
	if _, ok := groupByName(t, renamed); ok {
		t.Fatalf("group still present after delete")
	}

	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/groups", map[string]string{"groupname": "bad name"})
	apiStatus(t, http.StatusForbidden, "DELETE", "/api/v1/groups/daemon", nil)
	apiStatus(t, http.StatusNotFound, "DELETE", v1("/groups/%s", renamed), nil)
}

// TestMoveHome covers #229: moving a home copies the old directory into the
// new one and deletes the old one as root, with the old path read from
// /etc/passwd. That is refused — before anything changes — when the new
// home lies inside the old one or the old home is a mountpoint (here a ZFS
// dataset); a plain move still works.
func TestMoveHome(t *testing.T) {
	const name = "itest-mover"
	createUser(t, name)
	u, ok := userByName(t, name)
	if !ok || u.Home == "" {
		t.Fatalf("user %s has no home: %+v", name, u)
	}
	old := u.Home
	moved := old + "-moved"
	t.Cleanup(func() { vmExec(t, "rm -rf "+moved+"; true") })
	vmExec(t, "mkdir -p "+old+" && echo keep > "+old+"/.marker && chown -R "+name+" "+old)
	setHome := func(p string) { vmExec(t, "usermod -d "+p+" "+name+" 2>/dev/null || pw usermod "+name+" -d "+p) }
	move := func(to string) (int, []byte) {
		return api(t, "PUT", v1("/users/%s", name), map[string]any{"home": to, "move_home": true})
	}

	// The new home inside the old one: deleting the old would delete the copy.
	if code, b := move(old + "/sub"); code != http.StatusInternalServerError || !strings.Contains(string(b), "Refusing to move") {
		t.Fatalf("move into a subdirectory: %d %s", code, truncate(b, 500))
	}
	if u, _ := userByName(t, name); u.Home != old {
		t.Fatalf("passwd home changed to %q although the move was refused", u.Home)
	}
	if out := strings.TrimSpace(vmExec(t, "cat "+old+"/.marker")); out != "keep" {
		t.Fatalf("old home damaged: %q", out)
	}

	// The old home is a dataset mountpoint: refuse, leave the dataset alone.
	ds := testPool + "/itest-movehome"
	mp := createDataset(t, ds)
	vmExec(t, "echo dataset > "+mp+"/.marker")
	setHome(mp)
	if code, b := move(mp + "-moved"); code != http.StatusInternalServerError || !strings.Contains(string(b), "Refusing to move") {
		t.Fatalf("move of a mountpoint: %d %s", code, truncate(b, 500))
	}
	if out := strings.TrimSpace(vmExec(t, "cat "+mp+"/.marker")); out != "dataset" {
		t.Fatalf("dataset contents damaged: %q", out)
	}
	vmExec(t, "rm -rf "+mp+"-moved; true")

	// A plain move: contents (dotfiles included) arrive, the old dir is gone.
	setHome(old)
	assertTasks(t, apiOK(t, "PUT", v1("/users/%s", name), map[string]any{"home": moved, "move_home": true}))
	if out := strings.TrimSpace(vmExec(t, "cat "+moved+"/.marker")); out != "keep" {
		t.Fatalf("moved home missing its files: %q", out)
	}
	if _, err := vmExecErr("test -e " + old); err == nil {
		t.Fatalf("old home %s still exists after the move", old)
	}
	if u, _ := userByName(t, name); u.Home != moved {
		t.Fatalf("passwd home = %q, want %q", u.Home, moved)
	}
}
