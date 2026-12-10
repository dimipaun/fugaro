package cli

//fugaro:labels init

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// convergeConfig makes the local config already the one this door would write,
// at a terminal, and turns the node's Bitbucket proxy on afterwards. The
// standalone --repo door carries no managed gate (runInitRepo runs repoEngine
// directly), so a local config it has to change is written behind a
// confirmation a coding agent's session or --json cannot give — and the
// retirement this test is about would never be reached. The first run holds
// the proxy off, so it retires nothing and converges the config; the second,
// the session under test, finds nothing to write and reaches the retirement.
func (r *sharedRetireRig) convergeConfig(t *testing.T) {
	t.Helper()
	if out, err := r.update(t); err != nil {
		t.Fatalf("the run that converges the local config failed: %v\n%s", err, out)
	}
	publishMigratedNode(t, r.db, projectpolicy.Version, true, proxiedRepoCanonical(t))
}

// AS3 (D3682, R8): the whole-root retirement asks nothing, in every session.
// The typed confirmations of design §4.2 had one thing the earlier sessions
// could not give — a person — so a run in a coding agent's session, under
// --json, with no terminal or under --non-interactive held the retirement and
// left it to a later update. The one command the upgrade is (CLAUDE.md's HARD
// RULE) converges a migrated repository in that session too: the banner prints,
// the destroy plan is applied under the guard bounded to the retirement's own
// deletes, and a plan beyond them is refused with one line. The ordinary
// retirement's confirmations are untouched (retireByItself, retireConfirm).
//
// The agent's session: the checkout door, a coding agent's marker set, and no
// terminal.
func TestAgentUpdateRetiresTheRoot(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: false})
	r.convergeConfig(t)
	noTerminal(t)
	t.Setenv("CLAUDECODE", "1")
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("an agent's session did not retire a migrated repository's root: %v\n%s", err, out)
	}
	if n := len(r.ran(t, "apply")); n != 1 {
		t.Errorf("the destroy plan was applied %d time(s), want the retirement's one: %q", n, r.retireCalls(t))
	}
	if !callsPlanDestroy(r.calls(t)) {
		t.Errorf("the retirement planned with no -destroy:\n%s", strings.Join(r.retireCalls(t), "\n"))
	}
	for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
		if r.run.HasJob(job) {
			t.Errorf("%s is still there after the update", job)
		}
	}
	// A step that needs no answer may not read as a question (docs/no-prompt-policy).
	if strings.Contains(out, "CONFIRM") {
		t.Errorf("the whole-root retirement reads as a question in an agent's session:\n%s", out)
	}
}

// TestJSONUpdateRetiresTheRoot is the same retirement under --json: the machine
// contract, not a person, and the retirement happens all the same. The result
// object carries the set and the delete, so a surface reads a retirement it did
// not have to confirm.
func TestJSONUpdateRetiresTheRoot(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: false})
	r.convergeConfig(t)
	out, errOut, err := executeStdin(t, "", "update", "--repo", "--json")
	if err != nil {
		t.Fatalf("--json did not retire a migrated repository's root: %v\n%s%s", err, out, errOut)
	}
	if n := len(r.ran(t, "apply")); n != 1 {
		t.Errorf("the destroy plan was applied %d time(s), want the retirement's one: %q", n, r.retireCalls(t))
	}
	for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
		if r.run.HasJob(job) {
			t.Errorf("%s is still there after the --json update", job)
		}
	}
	var res initResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("--json did not print one result object: %v\n%s", err, out)
	}
	if !res.Applied {
		t.Errorf("the result object says the retirement was not applied: %+v", res)
	}
	if len(res.Retire) == 0 {
		t.Errorf("the result object carries no retirement set: %+v", res)
	}
	deleted := strings.Join(r.run.JobDeletes(), " ")
	for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
		if !strings.Contains(deleted, job) {
			t.Errorf("the --json run did not delete %s through the API: %v", job, r.run.JobDeletes())
		}
	}
}

// TestPlanOnlyRetiresNothing: --plan-only is the one run that retires nothing,
// in every session. It reads the state, prints the summary and stops before the
// first removal — which is the whole of what a reading run owes a repository
// whose root is still deployed.
func TestPlanOnlyRetiresNothing(t *testing.T) {
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true, forget: true})
	out, err := r.updateReadOnly(t)
	if err != nil {
		t.Fatalf("--plan-only: %v\n%s", err, out)
	}
	if !strings.Contains(out, "This change retires") {
		t.Errorf("the reading run does not print the retirement's summary:\n%s", out)
	}
	for _, sub := range []string{"state rm", "apply"} {
		if got := r.ran(t, sub); len(got) != 0 {
			t.Errorf("--plan-only ran terraform %s: %q", sub, got)
		}
	}
	if callsPlanDestroy(r.calls(t)) {
		t.Errorf("--plan-only planned the destroy: %q", r.retireCalls(t))
	}
	if got := r.run.JobDeletes(); len(got) != 0 {
		t.Errorf("--plan-only deleted %v through the Cloud Run API", got)
	}
	for _, job := range []string{sharedWorkflowJobName, sharedCheckJobName} {
		if !r.run.HasJob(job) {
			t.Errorf("%s is gone, and a reading run deletes nothing", job)
		}
	}
	if names := r.stateObjects(t); len(names) == 0 {
		t.Errorf("--plan-only forgot the state object, so the next run has nothing to retire")
	}
}

// TestRetireRefusesAPlanBeyondItsDeletes: R8. The confirmation this path used
// to ask was also the thing that caught a destroy plan reaching past the
// retirement's own deletes. With no confirmation, the plan is judged here: a
// delete the retirement did not announce — a job of this root the set does not
// name — refuses the run with one line and applies nothing.
func TestRetireRefusesAPlanBeyondItsDeletes(t *testing.T) {
	const stray = `module.repo.google_cloud_run_v2_job.stray`
	r := newSharedRetireRig(t, sharedRetireOpts{proxy: true})
	r.script["show@repo"] = map[string]any{"stdout": planJSON(t,
		retireChange(sharedRegistryAddr, "google_artifact_registry_repository", "delete"),
		retireChange(sharedBuildSaAddr, "google_service_account", "delete"),
		retireChange(sharedJobSaAddr, "google_service_account", "delete"),
		retireChange(stray, "google_cloud_run_v2_job", "delete"),
	)}
	r.save(t)
	out, err := r.update(t)
	if err == nil {
		t.Fatalf("the retirement applied a plan beyond its own deletes:\n%s", out)
	}
	if !strings.Contains(err.Error(), stray) {
		t.Errorf("the refusal does not name the delete it refused (%s): %v", stray, err)
	}
	if n := len(r.ran(t, "apply")); n != 0 {
		t.Errorf("apply ran %d time(s) on a plan the retirement refused: %q", n, r.retireCalls(t))
	}
	if got := r.run.JobDeletes(); len(got) != 0 {
		t.Errorf("the run deleted a job through the API after refusing the plan: %v", got)
	}
}
