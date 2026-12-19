package cli

//fugaro:labels managed

import (
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const uncoveredPlanCause = "the plan is outside what the review announced (a destroy of one resource)"

func TestUpdateWithNoTerminalAppliesAnUncoveredPlan(t *testing.T) {
	for _, managed := range []bool{false, true} {
		_, e, out, _ := managedTerminalUpdate(t, managed, false)
		e.r.review = &runReview{state: reviewTaken}
		ok, err := e.r.askOrdinary("applies the plan as shown", uncoveredPlanCause)
		if err != nil || !ok {
			t.Fatalf("managed=%v: update with no terminal did not apply (ok=%v err=%v):\n%s", managed, ok, err, out)
		}
		if !strings.Contains(out.String(), "⚠ CONFIRM") {
			t.Errorf("managed=%v: the step was not shown:\n%s", managed, out)
		}
	}
}

func TestSetupWithNoTerminalStillRefusesAnUncoveredPlan(t *testing.T) {
	for _, door := range []string{"setup", ""} {
		_, e, out, _ := managedTerminalUpdate(t, false, false)
		e.r.o.door = door
		e.r.review = &runReview{state: reviewTaken}
		if ok, err := e.r.askOrdinary("applies the plan as shown", uncoveredPlanCause); err != nil || ok {
			t.Fatalf("door %q applied with no terminal (ok=%v err=%v):\n%s", door, ok, err, out)
		}
	}
}

func TestManagedUpdateWithNoTerminalAppliesWhatTheGateAdmits(t *testing.T) {
	_, e, _, _ := managedTerminalUpdate(t, true, false)
	if !e.r.gateAdmits(initflow.Managed{Managed: true, Admitted: true}, nil) {
		t.Error("an admitted plan was not applied by update with no terminal")
	}
	e.r.o.door = "setup"
	if e.r.gateAdmits(initflow.Managed{Managed: true, Admitted: true}, nil) {
		t.Error("setup applied an admitted plan with no terminal")
	}
}

func TestUpdateWithNoTerminalStillStopsWhereTheGateRefuses(t *testing.T) {
	_, e, _, _ := managedTerminalUpdate(t, true, false)
	for name, m := range map[string]initflow.Managed{
		"not admitted": {Managed: true},
		"fallback":     {Managed: true, Admitted: true, Fallback: true},
		"not managed":  {Admitted: true},
	} {
		if e.r.gateAdmits(m, nil) {
			t.Errorf("%s: applied with no terminal", name)
		}
	}
	e.r.o.ask = true
	if e.r.gateAdmits(initflow.Managed{Managed: true, Admitted: true}, nil) {
		t.Error("--ask was skipped with no terminal")
	}
}

func TestManagedApplyWithNoTerminalStillRefuses(t *testing.T) {
	_, e, _, _ := managedTerminalUpdate(t, true, false)
	e.r.o.door = applyName
	if e.r.updateNobodyAt() || initflow.GateStandsIn(e.r.conditions(), initflow.Managed{Managed: true, Admitted: true}) {
		t.Error("managed apply, or GateStandsIn, widened to a session nobody is at")
	}
}

func TestUpdateWithNoTerminalStopsOnAnUnannouncedUserGrant(t *testing.T) {
	_, e, out, _ := managedTerminalUpdate(t, false, false)
	e.r.accessHeldRead = true
	plan := &tf.Plan{ResourceChanges: []tf.ResourceChange{{
		Address: "module.x.google_project_iam_member.z", Type: "google_project_iam_member",
		Change: tf.Change{Actions: []string{"create"}, After: map[string]any{"member": "user:eve@example.com"}},
	}}}
	err := e.r.confirmPlanned("applies the plan", "nothing was applied", plan, "")
	if err == nil || !strings.Contains(err.Error(), "user:eve@example.com") || !strings.Contains(err.Error(), "fugaro update") {
		t.Fatalf("an unannounced grant did not stop naming the member and the command: %v\n%s", err, out)
	}
}

// jobDeletePlan replaces a project job, with the job's launcher grant beside it.
func jobDeletePlan(r *initRig, job string) []planChange {
	mod := `module.project["` + testutil.ProjectJobNamed("standard", "github", "") + `"]`
	return []planChange{
		change(mod+`.google_cloud_run_v2_job_iam_member.launcher["user:launcher@example.com"]`, "delete"),
		{"address": mod + ".google_cloud_run_v2_job.this", "type": "google_cloud_run_v2_job",
			"change": map[string]any{"actions": []string{"delete"},
				"before": map[string]any{"name": job}, "after": map[string]any{}}},
	}
}

func TestManagedUpdateWithNoTerminalStopsOnAnUnannouncedUserGrant(t *testing.T) {
	const ops = "user:ops@example.com"
	r, db := accessRig(t, nil, nil, []string{ops}, nil)
	db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(ops, accesslib.RoleAdmin)))
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	updating(t, r)
	r.setPlanAt(t, "installation", grantChange("runs_object_admin", ops, "roles/storage.objectAdmin", "create"))
	got, err := updateRun(t, r, "update")
	if err == nil || !strings.Contains(got, "no terminal: ") || !strings.Contains(got, "run fugaro update at the terminal") {
		t.Fatalf("the gate admitted an unannounced user grant with no terminal: %v\n%s", err, got)
	}
	if slices.Contains(subcommands(r.calls(t)), "apply") {
		t.Errorf("the grant was applied with no terminal:\n%s", got)
	}
}

func TestUpdateWithNoTerminalStillStopsWhereTheGuardRefuses(t *testing.T) {
	const job = "fugaro-p-acme-standard-github-0123456789ab"
	for _, managed := range []bool{false, true} {
		r, _ := accessRig(t, nil, nil, nil, nil)
		if managed {
			r.managedRuns(t, initProjectName, initProject)
			isolateGateCredentials(t)
		}
		updating(t, r)
		r.setPlanAt(t, "installation", jobDeletePlan(r, job)...)
		got, err := updateRun(t, r, "update")
		if err == nil || !strings.Contains(got, "this run did not retire") {
			t.Errorf("managed=%v: a project-job delete was not refused with no terminal: %v\n%s", managed, err, got)
		}
		if slices.Contains(subcommands(r.calls(t)), "apply") {
			t.Errorf("managed=%v: the plan was applied with no terminal:\n%s", managed, got)
		}
	}
	// A run in flight on the job defers the root instead (unmanaged: the guard).
	r, _ := accessRig(t, nil, nil, nil, nil)
	updating(t, r)
	r.setPlanAt(t, "installation", jobDeletePlan(r, job)...)
	r.run.Project, r.run.Region = initProject, "us-east5"
	r.run.SetJob(job, nil, "")
	r.run.Start(job)
	got, _ := updateRun(t, r, "update")
	if slices.Contains(subcommands(r.calls(t)), "apply") || !r.run.HasJob(job) {
		t.Errorf("a job with a run on it was applied away with no terminal:\n%s", got)
	}
}

func TestUpdateWithNoTerminalIsNotAnAgentSession(t *testing.T) {
	_, e, _, _ := managedTerminalUpdate(t, true, false)
	t.Setenv(agentMarkers[0], "1")
	if e.r.updateNobodyAt() {
		t.Error("a coding agent's session was taken for one nobody is at")
	}
	if ok, err := e.r.askBanner("applies the plan as shown"); ok || err == nil {
		t.Errorf("an agent's session was confirmed (ok=%v err=%v)", ok, err)
	}
}
