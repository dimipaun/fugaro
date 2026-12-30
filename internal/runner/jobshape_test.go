package runner_test

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// jobShapePolicy is the published policy the tests below run against, and
// the name "big" is the one the fixture's workflow selects in them.
const (
	jobShapePolicy = `{"version":16,"allow_repos":["github/acme/*"],"job_shapes":{` +
		`"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"},` +
		`"big":{"provider":"github","cpu":4,"memory":"8Gi","timeout_class":"12h"}}}`

	jobShapePolicyWithoutBig = `{"version":16,"allow_repos":["github/acme/*"],"job_shapes":{` +
		`"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h"}}}`
)

// refusedJobShape fails unless the run stopped on the job shape check: an
// infra error, no stage run, and a one-line reason holding every want. The
// check runs after the clone (the workflow is only known once the config is
// resolved), so — unlike refusedAdmission — this does not assert that no
// credential was requested; what matters is that nothing of the run's own work
// started.
func refusedJobShape(t *testing.T, b *bk, rec *runstore.Record, err error, want ...string) {
	t.Helper()
	if err == nil || rec == nil || rec.Status != runstore.StatusInfraError || rec.Outcome != runstore.OutcomeNone {
		t.Fatalf("rec = %+v, err = %v: the run was not refused", rec, err)
	}
	for _, w := range want {
		if !strings.Contains(rec.Reason, w) {
			t.Errorf("reason %q lacks %q", rec.Reason, w)
		}
	}
	if strings.Contains(rec.Reason, "\n") {
		t.Errorf("the reason is not one line: %q", rec.Reason)
	}
	if len(b.agent.calls) != 0 {
		t.Errorf("%d stages ran after the refusal", len(b.agent.calls))
	}
}

// TestRunnerRefusesAJobShapeThePolicyDoesNotDefine: a run's job is the one
// its workflow's selection built (the launcher computes the profile job's name
// from it, J5d-a), so a run whose workflow selects a job shape the job it is in
// does not serve stops: the two disagreeing means the selection changed after
// the launch, or the job was chosen by hand, and neither is a job the owner
// selected for this work. The mutation is dropping the checkJobShape call
// from bootstrap: the first run below reaches success on the wrong job shape's
// job.
func TestRunnerRefusesAJobShapeThePolicyDoesNotDefine(t *testing.T) {
	const heavy = "big"
	t.Run("the workflow selects a profile the job is not", func(t *testing.T) {
		// The policy defines the standard job shape and no other, so the job the
		// run is in is the standard one; the workflow selects big.
		b := admissionRunCfg(t, "github", "acme/app", "off", "", selectingProfile(t, heavy), jobShapePolicyWithoutBig)
		rec, err := b.run(t)
		refusedJobShape(t, b, rec, err, "big", "standard", "selects the job shape")
	})
	t.Run("the workflow selects the profile its job serves", func(t *testing.T) {
		// The control: the same selection on the profile job a launch computes
		// for it — the run proceeds, so the test above rests on the mismatch
		// and not on the config being rejected wholesale.
		b := profileJobRun(t, heavy, config.DefaultCatalogEntry, selectingProfile(t, heavy), "off", "", jobShapePolicy)
		projectHost(t, b)
		if rec, err := b.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v: a selection the policy defines must run", rec, err)
		}
	})
}

// TestRunnerRunsAWorkflowThatNamesNoJobShape: the default. A workflow that
// names no job shape runs on the default one, whatever else the policy holds —
// the fixture's node always defines it (admittingTheFixtureOn), so neither row
// is refused. The mutation is checking the *default* instead of the written
// selection (JobShapeFor(wf.JobShapeOrDefault()) unconditionally): a run on a
// job of another job shape then halts.
func TestRunnerRunsAWorkflowThatNamesNoJobShape(t *testing.T) {
	t.Run("a policy with profiles", func(t *testing.T) {
		b := admissionRun(t, "github", "acme/app", "off", "", jobShapePolicy)
		if rec, err := b.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v: the default profile is defined", rec, err)
		}
	})
	t.Run("a policy with no profiles block", func(t *testing.T) {
		b := admissionRun(t, "github", "acme/app", "off", "", `{"version":16,"allow_repos":["github/acme/*"]}`)
		if rec, err := b.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v: a policy that sets no profile refuses nothing", rec, err)
		}
	})
}

// TestRunnerRunsAnExplicitStandardJobShapeLikeTheDefault: a workflow that
// writes `job_shape: standard` says what omitting the key says
// (docs/repo-settings.md: a workflow that names none runs on standard), so it
// runs wherever the omission runs — on the standard profile job, whatever else
// the policy carries. The mutation is checking every written name: the two runs
// below then halt on a selection identical to the default.
func TestRunnerRunsAnExplicitStandardJobShapeLikeTheDefault(t *testing.T) {
	cfg := gwConfig(t, "")
	standard := strings.Replace(cfg, "  app:\n", "  app:\n    job_shape: standard\n", 1)
	if standard == cfg {
		t.Fatal("the fixture has no app: workflow to put a job_shape under")
	}
	for _, tc := range []struct{ what, policy string }{
		{"a policy with no profiles block", `{"version":16,"allow_repos":["github/acme/*"]}`},
		{"a policy with profiles", jobShapePolicy},
	} {
		t.Run(tc.what, func(t *testing.T) {
			b := admissionRunCfg(t, "github", "acme/app", "off", "", standard, tc.policy)
			if rec, err := b.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
				t.Fatalf("rec = %+v, err = %v: an explicit standard must run where the default runs", rec, err)
			}
		})
	}
}
