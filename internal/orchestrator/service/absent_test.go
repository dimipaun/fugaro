package service

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"testing"
)

// Only a manager that is not there is an absence.
func TestSystemdAbsent(t *testing.T) {
	failed := func(msg string) error { return errors.New("systemctl --user show: exit status 1: " + msg) }
	const noSession = "this login has no systemd user session"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{fmt.Errorf("systemctl --user show: %w", &exec.Error{Name: "systemctl", Err: exec.ErrNotFound}), "systemctl is not installed"},
		{failed("System has not been booted with systemd as init system (PID 1). Can't operate.\nFailed to connect to bus: Host is down"), "systemd is not running here"},
		{failed("Failed to connect to bus: No medium found"), noSession},
		{failed("Failed to connect to bus: No such file or directory"), noSession},
		{failed("Failed to connect to user scope bus via local transport: $DBUS_SESSION_BUS_ADDRESS and $XDG_RUNTIME_DIR not defined (consider using --machine=<user>@.host --user to connect to bus of other user)"), noSession},
		{failed("Failed to connect to bus: Permission denied"), ""},
		{failed("Failed to connect to bus: Operation not permitted"), ""},
		{failed("Unit is masked."), ""},
		{context.DeadlineExceeded, ""},
	} {
		old := runManager
		runManager = func(context.Context, string, ...string) error { return tc.err }
		if got := (systemd{}).Absent(t.Context()); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.err, got, tc.want)
		}
		runManager = old
	}
}
