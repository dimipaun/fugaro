package cli

//fugaro:labels update,apply

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/settings"
)

var heldBy = infra.UpdateLeaseHolder{Host: "builder-7", PID: 4211, Command: "fugaro update"}

// TestEveryConvergingDoorRefusesAHeldLease: a door that converges is refused at
// once, in one line without --wait, while another machine's update holds the
// lease, and nothing runs (R22).
func TestEveryConvergingDoorRefusesAHeldLease(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)

	t.Run("apply", func(t *testing.T) {
		owed(t, initflow.Rules, apply.Change{Kind: apply.Resource, Key: apply.ResourceRepo})
		before := len(r.calls(t))
		out, errOut, err := executeStdin(t, "", "apply", "--json")
		if err == nil {
			t.Fatalf("apply ran beside another machine's update:\n%s%s", out, errOut)
		}
		if got := ErrorText(err); !strings.Contains(got, "builder-7 (pid 4211) holds the update lease of project") || strings.Contains(got, "--wait") {
			t.Errorf("the refusal is %q", got)
		}
		if got := len(r.calls(t)); got != before {
			t.Errorf("the refused apply ran terraform: %q", r.calls(t)[before:])
		}
	})
	for _, door := range []string{"setup", updateDoor.name, "accounts add"} {
		t.Run(door, func(t *testing.T) {
			e := rigEngine(t, r, &initOptions{yes: true, door: door})
			unlock, err := e.r.lockTheDoor(t.Context(), e.lc)
			if err == nil {
				unlock()
				t.Fatal("the door took its locks beside another machine's update")
			}
			if got := ErrorText(err); !strings.Contains(got, "builder-7 (pid 4211)") || (door != updateDoor.name && strings.Contains(got, "--wait")) {
				t.Errorf("the refusal is %q", got)
			}
			if _, _, ok := leaseOf(t, r); !ok {
				t.Error("the refused door left no lease behind it: it deleted the holder's")
			}
		})
	}
}

// TestPublishOnlyApplyTakesNoLease: an apply that owes only the layer and the
// policy step is a publish; it runs beside an update and leaves the holder's
// lease alone (R14).
func TestPublishOnlyApplyTakesNoLease(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)
	owed(t, initflow.Policy, apply.Change{Kind: apply.Setting, Key: "orchestrator.max_running"})

	out, errOut, err := executeStdin(t, "", "apply", "--json")
	if err != nil {
		t.Fatalf("a publish-only apply was refused: %v\n%s%s", err, out, errOut)
	}
	if holder, _, ok := leaseOf(t, r); !ok || holder != heldBy {
		t.Errorf("the lease is %+v (there=%v), want the update's own", holder, ok)
	}
	if !strings.Contains(errOut, "run `fugaro update` after it ends to apply this change") {
		t.Errorf("no line says an update is running:\n%s", errOut)
	}
}

// TestUnknownStepTakesTheLease: R14's list is an allowlist, so a step it does
// not name takes the lease.
func TestUnknownStepTakesTheLease(t *testing.T) {
	for _, n := range []string{"no-such-step", initflow.Rules, initflow.Workspace} {
		if !stepsNeedLease([]string{initflow.Policy, n}) {
			t.Errorf("%q beside the policy step took no lease", n)
		}
	}
	for _, n := range []string{initflow.Layer, initflow.Policy, "config-mirror"} {
		if stepsNeedLease([]string{n}) {
			t.Errorf("%q is on the list and took the lease", n)
		}
	}
}

// TestSettingsSetDuringUpdateOwesTheSteps: a write whose steps converge saves
// the change and leaves the steps owed, ending on the one line naming apply
// (R11).
func TestSettingsSetDuringUpdateOwesTheSteps(t *testing.T) {
	r, _ := afterWriteFixture(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)
	cmd, out := afterWriteCmd(t, "settings", "set")
	change := afterWriteChange{Key: "workspace_cap.web", Store: settings.StoreLocal}
	before := len(r.calls(t))
	err := publishAfterWrite(t.Context(), cmd, change)
	if err == nil {
		t.Fatalf("the write went live beside another machine's update:\n%s", out.String())
	}
	if got, want := ErrorText(err), ErrorText(afterWriteNotLive(change)); got != want {
		t.Errorf("the write ends on %q, want %q", got, want)
	}
	if got := len(r.calls(t)); got != before {
		t.Errorf("the write ran terraform: %q", r.calls(t)[before:])
	}
	if p := record(t); len(p.Steps) == 0 {
		t.Error("the steps the write owes were not recorded")
	}
}

// TestPublishDuringUpdateSaysSo: a publish while the lease is held goes live
// and says in one line that it applies at the update's next run (R18).
func TestPublishDuringUpdateSaysSo(t *testing.T) {
	r, db := afterWriteFixture(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)
	cmd, out := afterWriteCmd(t, "settings", "set")
	change := afterWriteChange{Key: "orchestrator.max_running", Store: settings.StoreLocal}
	if err := publishAfterWrite(t.Context(), cmd, change); err != nil {
		t.Fatalf("the publish was refused: %v\n%s", err, out.String())
	}
	if v := nodeVersionOn(t, db); v == 3 {
		t.Error("the publish did not reach the node")
	}
	if want := "another fugaro update on builder-7 (pid 4211) is updating project " + initProject + " from earlier settings; run `fugaro update` after it ends to apply this change"; !strings.Contains(out.String(), want) {
		t.Errorf("the output lacks %q:\n%s", want, out.String())
	}
}

// TestConvergingDoorsUnderTheManagedGate: an agent's session takes the lease
// only under the managed gate, for every door, as the update's does.
func TestConvergingDoorsUnderTheManagedGate(t *testing.T) {
	r, _ := applyWorld(t)
	for _, door := range []string{"setup", applyName} {
		for _, tc := range []struct {
			name         string
			marker, gate bool
			want         bool
		}{{"terminal", false, false, true}, {"agent", true, false, false}, {"agent under the gate", true, true, true}} {
			t.Run(door+" "+tc.name, func(t *testing.T) {
				noAgentSession(t)
				if tc.marker {
					t.Setenv("CLAUDECODE", "1")
				}
				e := rigEngine(t, r, &initOptions{yes: true, door: door})
				if tc.gate {
					e.r.gate = &initGate{managed: true}
				}
				if err := e.r.holdUpdateLease(t.Context(), e.lc); err != nil {
					t.Fatal(err)
				}
				if _, _, ok := leaseOf(t, r); ok != tc.want {
					t.Errorf("lease held = %v, want %v", ok, tc.want)
				}
				e.r.releaseUpdateLease(t.Context())
			})
		}
	}
}

// TestDoorsThatLockOnlyTheWorkdirsGiveTheLeaseBack: the loop takes the lease at
// its head for a door that locked only the workdirs, and the door's unlock is
// the one place that gives it back. Rigs with no state bucket take none and
// cannot see a stranded lease, so each of these has one.
func TestDoorsThatLockOnlyTheWorkdirsGiveTheLeaseBack(t *testing.T) {
	t.Run("project repos add", func(t *testing.T) {
		r := enrolRig(t)
		if out, errOut, err := r.enrol(t, enrolRepo); err != nil {
			t.Fatalf("repos add: %v\n%s%s", err, out, errOut)
		}
		if _, _, ok := leaseOf(t, r.initRig); ok {
			t.Error("project repos add left the update lease behind")
		}
	})
	t.Run("accounts add and rm", func(t *testing.T) {
		r := newAddRig(t)
		r.installationState(t)
		r.save(t)
		r.add(t, "team-a")
		if _, _, ok := leaseOf(t, r.initRig); ok {
			t.Error("accounts add left the update lease behind")
		}
		r.rm(t, "team-a")
		if _, _, ok := leaseOf(t, r.initRig); ok {
			t.Error("accounts rm (chainApply) left the update lease behind")
		}
	})
}

// TestWorkdirLockFailureGivesTheLeaseBack: a door that took the lease and then
// lost the workdir lock must not keep the lease.
func TestWorkdirLockFailureGivesTheLeaseBack(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	lock, err := infra.LockWorkdirs(os.Getenv, initProject, "fugaro update")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	e := rigEngine(t, r, &initOptions{yes: true, door: "setup"})
	if unlock, err := e.r.lockTheDoor(t.Context(), e.lc); err == nil {
		unlock()
		t.Fatal("the door took the workdirs another run holds")
	}
	if _, _, ok := leaseOf(t, r); ok {
		t.Error("the refused door kept the lease")
	}
}

// TestHostileEnvIsRefusedBeforeTheLease: the lease is a cloud write, so a
// hostile environment is refused by update and apply before any lease object
// is read or written.
func TestHostileEnvIsRefusedBeforeTheLease(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	t.Setenv("GOOGLE_IMPERSONATE_SERVICE_ACCOUNT", "someone@proj-1234.iam.gserviceaccount.com")
	owed(t, initflow.Rules, apply.Change{Kind: apply.Resource, Key: apply.ResourceRepo})
	for _, args := range [][]string{{"apply", "--json"}, {updateDoor.name}} {
		t.Run(args[0], func(t *testing.T) {
			before := len(r.gcs.Requests())
			_, _, err := executeStdin(t, "", args...)
			if err == nil || !strings.Contains(ErrorText(err), "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT") {
				t.Fatalf("the run was not refused for the environment: %v", err)
			}
			for _, rq := range r.gcs.Requests()[before:] {
				t.Errorf("a cloud request before the gate: %s %s", rq.Method, rq.Path)
			}
		})
	}
}

// TestHoldUpdateLeaseAsksTheEnvironmentFirst: the doors that lock workdirs and
// then run stages, and an agent session's loop head, reach the lease only
// through holdUpdateLease, whose own environment check is the one guard there.
func TestHoldUpdateLeaseAsksTheEnvironmentFirst(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	t.Setenv("GOOGLE_IMPERSONATE_SERVICE_ACCOUNT", "someone@proj-1234.iam.gserviceaccount.com")
	e := rigEngine(t, r, &initOptions{yes: true, door: "accounts add"})
	before := len(r.gcs.Requests())
	err := e.r.holdUpdateLease(t.Context(), e.lc)
	if err == nil || !strings.Contains(ErrorText(err), "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT") {
		t.Fatalf("the lease was not refused for the environment: %v", err)
	}
	if got := len(r.gcs.Requests()); got != before {
		t.Errorf("%d cloud request(s) before the gate", got-before)
	}
}

// TestApplyOwingOnlyAPublishRunsUnderAForeignEnv: the environment is refused
// before the lease, and a publish-only apply takes none.
func TestApplyOwingOnlyAPublishRunsUnderAForeignEnv(t *testing.T) {
	applyWorld(t)
	fakeTerminal(t)
	t.Setenv("GOOGLE_CLOUD_PROJECT", "other-project")
	owed(t, initflow.Policy, apply.Change{Kind: apply.Setting, Key: "orchestrator.max_running"})
	if out, errOut, err := executeStdin(t, "", "apply", "--json"); err != nil {
		t.Fatalf("a publish-only apply was refused: %v\n%s%s", err, out, errOut)
	}
}
