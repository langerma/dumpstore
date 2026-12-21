package ansible

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// secretVar matches a Jinja expression that references a secret extra var
// (password, chap_password, smb_password, password_hash, …).
var secretVar = regexp.MustCompile(`\{\{[^}]*(password|secret|passphrase)[^}]*\}\}`)

var taskStart = regexp.MustCompile(`^(\s*)- name:`)

// TestSecretTasksHaveNoLog fails when a playbook task templates a secret
// extra var without `no_log: true` (#272). Without it, Ansible's result for
// the task (module args, stdout, stderr, error text) can carry the secret
// into the ndjson step message, and from there into the op-log, SSE, the
// operations registry and journald.
//
// The playbooks share one layout ("- name:" starts every task; nested
// block/rescue tasks are indented deeper), so a line scan is enough: each
// line belongs to the innermost task that encloses it, and a no_log on an
// enclosing task covers the tasks nested in it.
func TestSecretTasksHaveNoLog(t *testing.T) {
	files, err := filepath.Glob("../../playbooks/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no playbooks found: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range secretTasksWithoutNoLog(string(b)) {
			t.Errorf("%s: task %q templates a secret without no_log: true", filepath.Base(f), bad)
		}
	}
}

type pbTask struct {
	name   string
	indent int
	parent *pbTask
	noLog  bool
	secret bool
}

func secretTasksWithoutNoLog(src string) []string {
	var tasks []*pbTask
	var stack []*pbTask // enclosing tasks, innermost last
	for line := range strings.SplitSeq(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		// Leaving a task: any non-blank line at or left of its dash.
		for len(stack) > 0 && indent <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
		if m := taskStart.FindStringSubmatch(line); m != nil {
			task := &pbTask{name: strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:")), indent: len(m[1])}
			if len(stack) > 0 {
				task.parent = stack[len(stack)-1]
			}
			tasks = append(tasks, task)
			stack = append(stack, task)
			continue
		}
		if len(stack) == 0 {
			continue
		}
		owner := stack[len(stack)-1]
		if trimmed == "no_log: true" {
			owner.noLog = true
		}
		if secretVar.MatchString(line) {
			owner.secret = true
		}
	}
	var bad []string
	for _, task := range tasks {
		if !task.secret {
			continue
		}
		covered := false
		for p := task; p != nil; p = p.parent {
			covered = covered || p.noLog
		}
		if !covered {
			bad = append(bad, task.name)
		}
	}
	return bad
}

func TestSecretTasksWithoutNoLogScanner(t *testing.T) {
	src := `- name: Play
  hosts: localhost
  tasks:
    - name: Leaks
      ansible.builtin.command:
        argv: [tool]
        stdin: "{{ password }}"

    - name: Hidden
      ansible.builtin.command:
        argv: [tool]
        stdin: "{{ chap_password }}"
      no_log: true

    - name: Harmless
      ansible.builtin.command: echo "{{ username }}"

    - name: Wrapper
      block:
        - name: Nested leak
          ansible.builtin.shell: "x {{ smb_password }}"
        - name: Nested hidden
          ansible.builtin.shell: "x {{ password_hash }}"
          no_log: true

    - name: Covered wrapper
      no_log: true
      block:
        - name: Covered by parent
          ansible.builtin.shell: "x {{ password }}"
`
	got := strings.Join(secretTasksWithoutNoLog(src), ",")
	if want := "Leaks,Nested leak"; got != want {
		t.Fatalf("flagged %q, want %q", got, want)
	}
}
