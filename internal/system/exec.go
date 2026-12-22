package system

import (
	"context"
	"os/exec"
	"time"
)

// cmdTimeout bounds every command this package runs (#314): systemctl,
// service, sysrc, pgrep, pdbedit, ifconfig, sysctl, kldstat and the version
// probes. They normally return in milliseconds; a wedged dbus, a broken rc.d
// script or a locked Samba tdb must not pin the request that asked. Same
// bound as internal/zfs's read commands. A variable for tests.
var cmdTimeout = 30 * time.Second

// cmdWaitDelay lets Wait return even if a grandchild keeps an output pipe
// open after the command was killed. A variable for tests.
var cmdWaitDelay = 5 * time.Second

// command returns name+args bounded by cmdTimeout. The caller sets Stdout or
// Stderr if needed, runs it, and must call cancel afterwards.
func command(name string, args ...string) (*exec.Cmd, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = cmdWaitDelay
	return cmd, cancel
}

// run runs a bounded command and returns its error (exit status included).
func run(name string, args ...string) error {
	cmd, cancel := command(name, args...)
	defer cancel()
	return cmd.Run()
}

// output runs a bounded command and returns its stdout.
func output(name string, args ...string) ([]byte, error) {
	cmd, cancel := command(name, args...)
	defer cancel()
	return cmd.Output()
}
