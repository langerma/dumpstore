package ansible

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDevAnsibleStub runs dev/bin/ansible-playbook (the `make dev` mock)
// through the real runner for every playbook. The stub had drifted to the
// legacy json-callback shape, so every write in dev mode showed one blank
// op-log step (#279); this pins the stub to the format the runner parses.
func TestDevAnsibleStub(t *testing.T) {
	devBin, err := filepath.Abs("../../dev/bin")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", devBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DEV_ANSIBLE_STEP_DELAY", "0")
	pbDir, err := filepath.Abs("../../playbooks")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{PlaybookDir: pbDir, InventoryPath: "inv", Timeout: time.Minute}

	files, _ := filepath.Glob(filepath.Join(pbDir, "*.yml"))
	if len(files) == 0 {
		t.Fatal("no playbooks found")
	}
	for _, f := range files {
		pb := filepath.Base(f)
		out, err := r.Run(context.Background(), pb, map[string]string{"x": "y"})
		if err != nil {
			t.Fatalf("%s: %v", pb, err)
		}
		if len(out.Steps()) == 0 {
			t.Fatalf("%s: no steps", pb)
		}
		for _, s := range out.Steps() {
			if s.Name == "" || (s.Status != "ok" && s.Status != "changed") || strings.Contains(s.Name, "#") {
				t.Fatalf("%s: step %+v, want a named ok/changed step", pb, s)
			}
		}
	}

	// The steps are the playbook's own tasks — the runner also passes an
	// "@<tmp>.yml" extra-vars file, which the stub must not mistake for it.
	out, err := r.Run(context.Background(), "group_create.yml", map[string]string{"groupname": "g"})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range out.Steps() {
		names = append(names, s.Name)
	}
	if want := "Assert required vars,Assert gid is safe if provided,Create group"; strings.Join(names, ",") != want {
		t.Fatalf("group_create.yml steps = %q, want %q", names, want)
	}

	t.Setenv("DEV_ANSIBLE", "ignored")
	out, err = r.Run(context.Background(), "user_create.yml", map[string]string{"username": "u"})
	if err != nil || out.Steps()[1].Status != "ignored" {
		t.Fatalf("DEV_ANSIBLE=ignored: err %v, steps %+v; want success with an ignored second step", err, out.Steps())
	}
	t.Setenv("DEV_ANSIBLE", "fail")
	if _, err := r.Run(context.Background(), "user_create.yml", map[string]string{"username": "u"}); err == nil || !strings.Contains(err.Error(), "simulated failure") {
		t.Fatalf("DEV_ANSIBLE=fail: err = %v, want the simulated failure", err)
	}
}
