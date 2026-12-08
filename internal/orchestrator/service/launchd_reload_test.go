package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The launchd Reload's wait and retry (the owner's `fugaro update` of
// 2026-12-08): bootout returns before launchd has finished unloading a running
// job, so a bootstrap sent straight after it failed with exit 5 and the login
// unit was never loaded. Every test here scripts launchctl and drives the clock
// itself — runManager, launchdNow and launchdSleep are the seams — so none runs
// launchctl and none waits for real.

// launchdFake is a scripted launchctl: the answers `print` and `bootstrap`
// give, in order, and every command the package asked for. A `print` past the
// end of loaded stays "still loaded", so a test that forgot to say the label
// left sees the timeout error rather than a false pass.
type launchdFake struct {
	loaded     []bool  // print answers: true = launchd still holds the label
	bootstraps []error // bootstrap answers; past the end is success
	calls      []string
	waits      []time.Duration
	now        time.Time
}

// scriptLaunchd puts the fake behind the package's seams and returns it.
func scriptLaunchd(t *testing.T, f *launchdFake) *launchdFake {
	t.Helper()
	if f == nil {
		f = &launchdFake{}
	}
	oldRun, oldNow, oldSleep := runManager, launchdNow, launchdSleep
	runManager = func(_ context.Context, name string, args ...string) error {
		if name != "launchctl" || len(args) == 0 {
			t.Fatalf("the package ran %s %v, and only launchctl is scripted", name, args)
		}
		f.calls = append(f.calls, args[0])
		switch args[0] {
		case "bootout":
			return nil
		case "print":
			if len(f.loaded) == 0 {
				return nil
			}
			held := f.loaded[0]
			f.loaded = f.loaded[1:]
			if held {
				return nil
			}
			return errors.New("Could not find service")
		case "bootstrap":
			if len(f.bootstraps) == 0 {
				return nil
			}
			err := f.bootstraps[0]
			f.bootstraps = f.bootstraps[1:]
			return err
		}
		return nil
	}
	launchdNow = func() time.Time { return f.now }
	launchdSleep = func(_ context.Context, d time.Duration) error {
		f.waits = append(f.waits, d)
		f.now = f.now.Add(d)
		return nil
	}
	t.Cleanup(func() { runManager, launchdNow, launchdSleep = oldRun, oldNow, oldSleep })
	return f
}

// order is every command the package ran, in order, joined for a test to read.
func (f *launchdFake) order() string { return strings.Join(f.calls, " ") }

// launchdExit is a failed command's exit status, shaped like exec.ExitError's
// ExitCode so launchdRaced reads it exactly as it reads a real launchctl's.
type launchdExit int

func (e launchdExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e launchdExit) ExitCode() int { return int(e) }

func reloadUnit() Unit {
	return Unit{Platform: "launchd", Name: Label, Path: "/Users/someone/Library/LaunchAgents/" + Label + ".plist"}
}

// TestLaunchdReloadWaitsForTheLabelToLeave: bootout returning does not mean the
// label is gone. The bootstrap runs only after a print says it is, and the
// prints that still find it make the reload wait.
func TestLaunchdReloadWaitsForTheLabelToLeave(t *testing.T) {
	u := reloadUnit()
	f := scriptLaunchd(t, &launchdFake{loaded: []bool{true, true, false}})
	if err := (launchd{}).Reload(t.Context(), u); err != nil {
		t.Fatalf("Reload = %v, want nil once the label left", err)
	}
	if got, want := f.order(), "bootout print print print bootstrap"; got != want {
		t.Errorf("the commands were %q, want %q: the bootstrap has to wait for the label to leave", got, want)
	}
	if len(f.waits) != 2 {
		t.Errorf("the reload waited %d times, want 2 — one per print that still found the label", len(f.waits))
	}
}

// TestLaunchdReloadRetriesABootstrapThatRacedTheUnload: the label left between
// the check and the call, so bootstrap still saw it and failed with exit 5. The
// reload waits again, confirms the label is gone and retries once.
func TestLaunchdReloadRetriesABootstrapThatRacedTheUnload(t *testing.T) {
	u := reloadUnit()
	f := scriptLaunchd(t, &launchdFake{loaded: []bool{false, false}, bootstraps: []error{launchdExit(launchdRaceExit), nil}})
	if err := (launchd{}).Reload(t.Context(), u); err != nil {
		t.Fatalf("Reload = %v, want nil after the retry", err)
	}
	if got, want := f.order(), "bootout print bootstrap print bootstrap"; got != want {
		t.Errorf("the commands were %q, want %q", got, want)
	}
	if len(f.waits) != 1 || f.waits[0] != launchdBootstrapRetry {
		t.Errorf("the retry waited %v, want one wait of %v", f.waits, launchdBootstrapRetry)
	}
}

// TestLaunchdReloadRefusesALabelThatNeverLeaves: a label launchd never lets go
// of is bounded, and the refusal names the real cause — still loaded — and the
// command that is the way out, never a generic "try again".
func TestLaunchdReloadRefusesALabelThatNeverLeaves(t *testing.T) {
	u := reloadUnit()
	f := scriptLaunchd(t, &launchdFake{}) // print past the script: still loaded
	err := (launchd{}).Reload(t.Context(), u)
	if err == nil {
		t.Fatal("Reload returned nil although the label never left")
	}
	for _, want := range []string{
		"loading the login unit at " + u.Path,
		"the login unit is still loaded after " + launchdUnloadTimeout.String(),
		"run launchctl bootout " + launchdTarget(u),
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not name %q", err, want)
		}
	}
	if strings.Contains(f.order(), "bootstrap") {
		t.Errorf("the bootstrap ran although the label never left: %s", f.order())
	}
}

// TestLaunchdReloadDoesNotWaitOnAFirstInstall: a machine with no unit has
// nothing to boot out, so bootout fails and the first print says the label is
// not there. That is the ordinary first install, and it waits for nothing.
func TestLaunchdReloadDoesNotWaitOnAFirstInstall(t *testing.T) {
	u := reloadUnit()
	f := scriptLaunchd(t, &launchdFake{loaded: []bool{false}})
	if err := (launchd{}).Reload(t.Context(), u); err != nil {
		t.Fatalf("Reload = %v, want nil", err)
	}
	if got, want := f.order(), "bootout print bootstrap"; got != want {
		t.Errorf("the commands were %q, want %q: a label that is not loaded waits for nothing", got, want)
	}
	if len(f.waits) != 0 {
		t.Errorf("the first install waited %v, want no wait at all", f.waits)
	}
}

// TestLaunchdReloadDoesNotRetryARefusalThatIsNotTheRace: a bootstrap launchd
// refuses for another reason — a plist it will not read — is returned at once.
// A retry cures the exit-5 race and nothing else.
func TestLaunchdReloadDoesNotRetryARefusalThatIsNotTheRace(t *testing.T) {
	u := reloadUnit()
	bad := launchdExit(78)
	f := scriptLaunchd(t, &launchdFake{loaded: []bool{false}, bootstraps: []error{bad}})
	err := (launchd{}).Reload(t.Context(), u)
	if err == nil {
		t.Fatal("Reload returned nil although the bootstrap was refused")
	}
	if !errors.Is(err, bad) {
		t.Errorf("Reload = %v, want it to carry the bootstrap's own refusal %v", err, bad)
	}
	if got, want := f.order(), "bootout print bootstrap"; got != want {
		t.Errorf("the commands were %q, want %q: a refusal that is not the race is not retried", got, want)
	}
	if len(f.waits) != 0 {
		t.Errorf("a refusal that is not the race waited %v, want no wait", f.waits)
	}
}

// TestLaunchdReloadStopsWaitingWhenTheContextEnds: the waits are bounded by the
// context as well as the clock, so a run that is canceled stops at once rather
// than waiting out the bound.
func TestLaunchdReloadStopsWaitingWhenTheContextEnds(t *testing.T) {
	u := reloadUnit()
	f := scriptLaunchd(t, &launchdFake{}) // print would say still loaded
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (launchd{}).Reload(ctx, u)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Reload = %v, want the context's own error", err)
	}
	if strings.Contains(f.order(), "bootstrap") {
		t.Errorf("the bootstrap ran with a canceled context: %s", f.order())
	}
	if len(f.waits) != 0 {
		t.Errorf("a canceled run waited %v, want no wait", f.waits)
	}
}
