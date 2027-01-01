package service

import (
	"testing"
)

// The two parsers, against text the two managers really print. The exec around
// them is four lines and cannot be tested here — nothing in a test may run
// launchctl or systemctl — so the reading is a function of the text and this is
// where it is pinned. The fixture bodies are the managers' own shape: `launchctl
// print` indents its keys and writes `state` and `last exit code`, and
// `systemctl show` writes one key=value per line whatever order it likes.

const launchdRestartLoop = `gui/501/dev.fugaro.orchestrator = {
	active count = 0
	path = /Users/someone/Library/LaunchAgents/dev.fugaro.orchestrator.plist
	type = LaunchAgent
	state = not running

	program = /opt/homebrew/opt/fugaro/bin/fugaro
	arguments = {
		/opt/homebrew/opt/fugaro/bin/fugaro
		orchestrator
		run
		--all
		--binary
		/opt/homebrew/opt/fugaro/bin/fugaro
	}

	runs = 55282
	last exit code = 1
}`

const launchdDriving = `gui/501/dev.fugaro.orchestrator = {
	path = /Users/someone/Library/LaunchAgents/dev.fugaro.orchestrator.plist
	state = running

	pid = 4711
	runs = 1
	last exit code = 0
}`

// TestParseLaunchdStatusReadsTheRestartLoop is the 2026-12-06 incident's own
// report: not running, last exit code 1, fifty-five thousand runs. It is the
// one state no file on disk carries.
func TestParseLaunchdStatusReadsTheRestartLoop(t *testing.T) {
	st := parseLaunchdStatus(launchdRestartLoop)
	if !st.Loaded {
		t.Error("a printed label is not read as loaded")
	}
	if st.Running {
		t.Error("a service whose state is not running is read as running")
	}
	if !st.ExitKnown || st.LastExit != 1 {
		t.Errorf("the exit status is %d (known %v), want 1 from `last exit code = 1`", st.LastExit, st.ExitKnown)
	}
}

// TestParseLaunchdStatusReadsADrivingDaemon: a daemon that is going, with the
// clean exit of the run before it, is a healthy unit and not a finding.
func TestParseLaunchdStatusReadsADrivingDaemon(t *testing.T) {
	st := parseLaunchdStatus(launchdDriving)
	if !st.Loaded || !st.Running {
		t.Errorf("a running service is read as %+v", st)
	}
	if !st.ExitKnown || st.LastExit != 0 {
		t.Errorf("the exit status is %d (known %v), want a known 0", st.LastExit, st.ExitKnown)
	}
}

// TestParseLaunchdStatusWithoutAnExit: a service that has never run has no
// exit to report, and 0 is then not the same answer as "no exit yet" — a check
// that read the absence as a clean stop would call a daemon that never started
// healthy.
func TestParseLaunchdStatusWithoutAnExit(t *testing.T) {
	st := parseLaunchdStatus("gui/501/dev.fugaro.orchestrator = {\n\tstate = not running\n}")
	if st.ExitKnown {
		t.Errorf("a service with no exit line reported one: %+v", st)
	}
}

// TestParseLaunchdStatusIgnoresAReportItCannotRead: a launchctl whose shape
// this release does not know leaves the facts at their zero values, which is
// the safe direction — the check says nothing rather than something wrong.
func TestParseLaunchdStatusIgnoresAReportItCannotRead(t *testing.T) {
	st := parseLaunchdStatus("could not find service \"dev.fugaro.orchestrator\" in domain for user\n")
	if st.Running || st.ExitKnown {
		t.Errorf("a report with neither line answered %+v, want the zero status", st)
	}
}

func TestParseSystemdStatusReadsTheRestartLoop(t *testing.T) {
	st := parseSystemdStatus("ActiveState=activating\nSubState=auto-restart\nExecMainStatus=1\n")
	if !st.Loaded {
		t.Error("a unit systemd answered about is not read as loaded")
	}
	if st.Running {
		t.Error("a unit between restarts is read as running")
	}
	if !st.ExitKnown || st.LastExit != 1 {
		t.Errorf("the exit status is %d (known %v), want 1", st.LastExit, st.ExitKnown)
	}
}

func TestParseSystemdStatusReadsADrivingDaemon(t *testing.T) {
	st := parseSystemdStatus("ActiveState=active\nSubState=running\nExecMainStatus=0\n")
	if !st.Loaded || !st.Running {
		t.Errorf("a running unit is read as %+v", st)
	}
	if !st.ExitKnown || st.LastExit != 0 {
		t.Errorf("the exit status is %d (known %v), want a known 0", st.LastExit, st.ExitKnown)
	}
}

// TestParseSystemdStatusWithoutAnExit: the same absence as launchd's, and it
// has to read the same way.
func TestParseSystemdStatusWithoutAnExit(t *testing.T) {
	st := parseSystemdStatus("ActiveState=failed\nSubState=failed\n")
	if st.ExitKnown {
		t.Errorf("a unit with no ExecMainStatus reported an exit: %+v", st)
	}
	if st.Running {
		t.Error("a failed unit is read as running")
	}
}

// systemd answers for every unit, one it never read too, so an answer alone does
// not say that the unit runs or will.
func TestParseSystemdStatusNeedsLoad(t *testing.T) {
	for state, want := range map[string]bool{"active": false, "activating": false, "deactivating": false, "": false, "inactive": true, "failed": true} {
		if st := parseSystemdStatus("ActiveState=" + state + "\nSubState=x\n"); st.NeedsLoad() != want {
			t.Errorf("%q: needs a load: %v, want %v", state, !want, want)
		}
	}
}
