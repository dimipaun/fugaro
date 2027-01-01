package cli

//fugaro:labels run

// A launch is a work item (SF3 of docs/stalled-pr-follow-up, D3620).
//
// `fugaro run` used to spend the project's money on a run nothing recorded: the
// daemon follows up the items it holds under an approval, and a run started by
// hand was not one of them, so a night of them ended failed with nothing moving
// (F63). What this file pins is the write that closes that gap — the item the
// run is, the implicit approval the launch is, and the attempt that launch
// already started — and the two things it must not do: rewrite an approval a
// person gave, or stand a second item beside the plan's own.
//
// Everything here runs in newCloudFixture's world: the hermetic Realtime
// Database the project's orchestrator nodes live in, and a launch that starts
// against the fakes. Nothing here reaches a network, a credential or a real
// installation.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/tier"
)

// adoptedBudget gives the fixture the budget block an installation `fugaro
// update --firebase-project` leaves behind: the harness's own line plus the
// Firebase project the database belongs to, which here is the installation's
// own GCP project (`budget_test.go`'s newBudgetFixture writes the same one).
//
// A launch's registration is a writer into the budget database, so it asks the
// ownership question every writer into it asks (requireOwnBudgetDB), and the
// config's own half of that question is the Firebase project the harness's
// default block does not name (rulesNoBudget): an installation whose config
// names a database and no Firebase project is one no writer may write through,
// and the harness's default block is the launch fixture's shorthand rather than
// that installation.
func adoptedBudget(t *testing.T, f *cloudFixture) {
	t.Helper()
	setBudgetBlock(t, os.Getenv("FUGARO_CONFIG"),
		"budget: { firebase_api_key: "+f.budget.APIKey+", rtdb_url: "+f.budget.DB.URL+
			", token_signer: "+testutil.BudgetSigner+", firebase_project: proj-1234 }\n")
}

// launchItems is the state the project's own orchestrator node carries after a
// launch, read the way the CLI reads it. A node nobody wrote is this
// orchestrator's empty state, exactly as Load answers.
func launchItems(t *testing.T, f *cloudFixture) orchestrator.State {
	t.Helper()
	return launchItemsAt(t, f, orchestratorPath(t, orchestrator.StateNode))
}

// launchItemsAt is launchItems for one node of the subtree, addressed by its
// path, so a case about an item that belongs to a plan's own node reads the
// node it went to rather than the state node.
func launchItemsAt(t *testing.T, f *cloudFixture, path string) orchestrator.State {
	t.Helper()
	v := f.ledgerDB.Value(path)
	if v == nil {
		return orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	s, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("reading %s back: %v", path, err)
	}
	return s
}

// TestARunLaunchRecordsAnItemWithTwoAttempts is SF3's own test, and its red
// step: a launch writes no item at all today, so the daemon behind the project
// never sees the run, never folds its outcome and never follows it up.
//
// What it wants is the record `nextAttempt` reads (SF4): an item that is
// running with the run id, one committed attempt that has not reported, and an
// approval with the allowance of two — the attempt the launch is, and the one
// automatic retry left in it (D3622).
//
// Mutation (drop the registerLaunchItem call from runRun): the node holds no
// item and the first assertion fails; mutation (write the declaration without
// the approval): the item is queued and unapproved, and nothing follows the
// run up; mutation (skip the intent): the item is running with no attempt
// under it, so the fold reports on no run and the next tick launches a second
// one.
func TestARunLaunchRecordsAnItemWithTwoAttempts(t *testing.T) {
	f := newCloudFixture(t)
	adoptedBudget(t, f)
	const runID = "20261201-120000-a1b2"
	runWithTitle(t, f, runID, nil, "Fix the flaky test\n\nIt fails on CI.")

	s := launchItems(t, f)
	if len(s.WorkItems) != 1 {
		t.Fatalf("the project's orchestrator node holds %d work items after a launch, want the one the run is: %+v", len(s.WorkItems), s.WorkItems)
	}
	w := s.WorkItems[0]
	// The launch logs its own lines, as the person's (SG4).
	log, _ := json.Marshal(f.ledgerDB.Value(orchestratorPath(t, orchestrator.AuditNode)))
	for _, want := range []string{`"actor":"person"`, "approved-a1-r", "running-a1-r"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("the launch's audit log lacks %s: %s", want, log)
		}
	}
	// The item is the run (D2702): its id is the run id, it is running because
	// the run is, and the run id it carries is the one it was launched with.
	if w.ID != runID {
		t.Errorf("the item's id is %q, want the run id %q", w.ID, runID)
	}
	if w.Phase != orchestrator.PhaseRunning || w.RunID != runID {
		t.Errorf("the item is %s with run id %q, want running with %q", w.Phase, w.RunID, runID)
	}
	if w.Title != "Fix the flaky test" || w.Repo != "acme/app" {
		t.Errorf("the item is %q in %q, want the run's own title and repository", w.Title, w.Repo)
	}
	// The approval the launch is. The person asked for the run, and the work
	// they asked for is the work the item declares.
	if w.Approved == nil {
		t.Fatalf("the item carries no approval: the person who launched the run approved the work by asking for it (D3620)")
	}
	if w.Approved.Attempts != orchestrator.ApprovalAttempts {
		t.Errorf("the approval covers %d attempts, want %d: the launch itself and the one automatic retry (D3620, D3622)", w.Approved.Attempts, orchestrator.ApprovalAttempts)
	}
	if w.Approved.By != "someone@example.com" {
		t.Errorf("the approval is by %q, want the person whose launch this is", w.Approved.By)
	}
	if w.Approved.SpecDigest != orchestrator.SpecDigest(w) {
		t.Errorf("the approval's digest is %s and the item's is %s, so the launch is not the spec that was approved", w.Approved.SpecDigest, orchestrator.SpecDigest(w))
	}
	// The attempt the launch already started, committed: without it the run's
	// outcome has nowhere to land and the item looks like work nobody started.
	if w.Attempts != 1 {
		t.Errorf("the item counts %d attempts, want the one this launch is", w.Attempts)
	}
	if len(s.Intents) != 1 {
		t.Fatalf("the node carries %d intents after a launch, want the attempt the launch is: %+v", len(s.Intents), s.Intents)
	}
	it := s.Intents[0]
	if it.ID != orchestrator.IntentID(runID, 1) || it.RunID != runID {
		t.Errorf("the intent is %q for run %q, want %q for %q", it.ID, it.RunID, orchestrator.IntentID(runID, 1), runID)
	}
	if it.Outcome != "" {
		t.Errorf("the attempt already reports %q: a run that is going has reported nothing", it.Outcome)
	}
	if !it.ApprovalAt.Equal(w.Approved.At) {
		t.Errorf("the intent spends the approval from %s and the standing one is from %s", it.ApprovalAt, w.Approved.At)
	}
	// And the allowance the daemon plans against: one of the approval's two
	// attempts is spent, so the stalled pull request has exactly one follow-up
	// left in it (SF4).
	if n := orchestrator.AttemptsUnder(s, runID, w.Approved.At); n != 1 {
		t.Errorf("%d of the approval's %d attempts are committed, want the launch's own one", n, w.Approved.Attempts)
	}
}

// TestARunLaunchRecordsAnItemLeavesAStandingApprovalAlone is the second half of
// SF3's acceptance: a launch of work that already carries an approval changes
// nothing a person read. The item keeps the approval it had — who gave it and
// when — and the launch spends one of its attempts like any other attempt.
//
// Mutation (write the implicit approval over a standing one): the approval's
// By and At are the launch's, and a person's own go is replaced by a name that
// never read the item.
func TestARunLaunchRecordsAnItemLeavesAStandingApprovalAlone(t *testing.T) {
	f := newCloudFixture(t)
	adoptedBudget(t, f)
	const runID = "20261201-120000-b3c4"
	seedApprovedItem(t, f, runID)

	runWithTitle(t, f, runID, nil, "Fix the flaky test")

	s := launchItems(t, f)
	if len(s.WorkItems) != 1 {
		t.Fatalf("the node holds %d items, want the one that was there: %+v", len(s.WorkItems), s.WorkItems)
	}
	w := s.WorkItems[0]
	if w.Approved == nil {
		t.Fatalf("the launch spent the whole approval: %+v", w)
	}
	if w.Approved.By != itemApprover || !w.Approved.At.Equal(orchestratorTestNow) {
		t.Errorf("the approval is by %q at %s, want the one that was there (%q at %s): a launch of work a person approved changes nothing they read",
			w.Approved.By, w.Approved.At, itemApprover, orchestratorTestNow)
	}
	if w.Phase != orchestrator.PhaseRunning || w.RunID != runID || w.Attempts != 1 {
		t.Errorf("the launch left the item %s/%q with %d attempts, want running under %q as its first", w.Phase, w.RunID, w.Attempts, runID)
	}
	if n := orchestrator.AttemptsUnder(s, runID, w.Approved.At); n != 1 {
		t.Errorf("%d attempts are committed under the standing approval, want the launch's own one", n)
	}
}

// TestARunLaunchRecordsAnItemInThePlansOwnNode is where the item goes when the
// launch names a plan task: the plan's own node (D2735), keyed by the node id
// the plan's import writes for that task, so the import meets the item the
// launch wrote instead of standing a second one for the same task beside it
// (D2704, D2746).

// TestARunLaunchRecordsAnItemOnlyIntoItsOwnDatabase: the node a launch writes
// is a node of the budget database, so the registration asks the one ownership
// question every writer into it asks (requireOwnBudgetDB, budgetDBUnadopted).
// A database that is not this installation's is not one a launch records into:
// nothing is written, and the launch itself is untouched — the run is going and
// its money is already spent, so what a refusal costs here is the follow-up and
// never the run (which is why the refusal is a warning and the command still
// exits zero).
//
// The fixture's own block is the world: it names a database and no Firebase
// project, which is the config half of that question (rulesNoBudget).
//
// Mutation (drop the requireOwnBudgetDB call): the item is written into a
// database this installation does not own, and the two assertions below fail.
func TestARunLaunchRecordsAnItemOnlyIntoItsOwnDatabase(t *testing.T) {
	f := newCloudFixture(t)
	const runID = "20261201-120000-a1b2"
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--run-id", runID, "Fix the flaky test")
	if err != nil {
		t.Fatalf("a registration that may not be written refused the launch: %v\n%s", err, errOut)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Errorf("the launch started %d runs, want the one it was asked for", n)
	}
	if s := launchItems(t, f); len(s.WorkItems) != 0 {
		t.Errorf("a database that is not this installation's was written into: %+v", s.WorkItems)
	}
	if !strings.Contains(errOut, "the run was not recorded as a work item") || !strings.Contains(errOut, "firebase_project") {
		t.Errorf("the warning does not say what happened and what to do:\n%s", errOut)
	}
}

// TestALaunchSaysItIsRetried: a launch recorded as a work item says on stderr
// that it is retried, and one that was not recorded promises nothing.
func TestALaunchSaysItIsRetried(t *testing.T) {
	const line = "If it fails, a running orchestrator retries it once, unless the pull request has moved on.\n"
	for _, c := range []struct {
		name    string
		adopted bool
		extra   []string
		want    int
	}{
		{"recorded", true, nil, 1},
		{"recorded, --json", true, []string{"--json"}, 1},
		{"not recorded", false, nil, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCloudFixture(t)
			if c.adopted {
				adoptedBudget(t, f)
			}
			writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
			args := append([]string{"run", "--repo", "acme/app", "--run-id", "20261201-120000-a1b2"}, c.extra...)
			out, errOut, err := execute(t, append(args, "Fix the flaky test")...)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(launchItems(t, f).WorkItems); n != c.want {
				t.Fatalf("%d work items, want %d", n, c.want)
			}
			if n := strings.Count(errOut, line); n != c.want {
				t.Errorf("stderr has the line %d times, want %d:\n%s", n, c.want, errOut)
			}
			if strings.Contains(out, "retries it once") {
				t.Errorf("the line is on stdout:\n%s", out)
			}
			if len(c.extra) > 0 && !json.Valid([]byte(out)) {
				t.Errorf("stdout is not one JSON document:\n%s", out)
			}
		})
	}
}

// itemApprover is the person the seeded item's approval names: a name no launch
// gives, so a case can tell an approval a person gave from the implicit one.
const itemApprover = "the person who read it"

// seedApprovedItem writes one queued, approved item of the project's own
// orchestrator, the way `fugaro orchestrator patch` writes one — through
// Apply, as a session — so a case reads what a person's approval left behind.
func seedApprovedItem(t *testing.T, f *cloudFixture, id string) orchestrator.State {
	t.Helper()
	title, repo, brief := "Fix the flaky test", "acme/app", "Fix the flaky test\n"
	recipeName, tierName := recipe.DefaultName, string(tier.Medium)
	s := orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator}
	session := orchestrator.Actor{Class: orchestrator.Session, Name: itemApprover, Now: orchestratorTestNow}
	upsert := orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{
		ID: id, Title: &title, Repo: &repo, Recipe: &recipeName, RigorTier: &tierName, Brief: &brief,
	}}
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{upsert}}, session)
	if err != nil {
		t.Fatalf("seeding the item: %v", err)
	}
	s = next
	w, ok := s.Item(id)
	if !ok {
		t.Fatalf("the seeded item %q is not in the state", id)
	}
	approve := orchestrator.Op{Op: orchestrator.OpWorkItemApprove, Approve: &orchestrator.ApproveOp{ID: id, SpecDigest: orchestrator.SpecDigest(w)}}
	if s, err = orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{approve}}, session); err != nil {
		t.Fatalf("approving the seeded item: %v", err)
	}
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.ledgerDB.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
	return s
}

// The launch that spends the approval's last attempt is not retried, so it
// promises no retry.
func TestTheLastAttemptPromisesNoRetry(t *testing.T) {
	f := newCloudFixture(t)
	adoptedBudget(t, f)
	const runID = "20261201-120000-b3c4"
	s := seedApprovedItem(t, f, runID)
	w := s.WorkItems[0]
	first, digest, at := "20261201-110000-a1b2", orchestrator.SpecDigest(w), w.Approved.At
	failed, ended, queued := orchestrator.OutcomeFailed, orchestrator.PhaseFailed, orchestrator.PhaseQueued
	for _, op := range []orchestrator.WorkItemOp{
		{ID: runID, Intent: &orchestrator.IntentOp{ID: orchestrator.IntentID(runID, 1), RunID: &first, SpecDigest: &digest, ApprovalAt: &at}},
		{ID: runID, Intent: &orchestrator.IntentOp{ID: orchestrator.IntentID(runID, 1), Outcome: &failed}},
		{ID: runID, Phase: &ended},
		{ID: runID, Phase: &queued},
	} {
		next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{{Op: orchestrator.OpWorkItemUpsert, WorkItem: &op}}},
			orchestrator.Actor{Class: orchestrator.Daemon, Now: orchestratorTestNow})
		if err != nil {
			t.Fatal(err)
		}
		s = next
	}
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.ledgerDB.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--run-id", runID, "Fix the flaky test")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if w := launchItems(t, f).WorkItems[0]; w.RunID != runID || w.Attempts != 2 || w.Approved != nil {
		t.Fatalf("the launch is not the approval's last attempt: %+v\n%s", w, errOut)
	}
	if strings.Contains(errOut, "retries it once") {
		t.Errorf("the launch promises a retry nothing makes:\n%s", errOut)
	}
}

// A launch is its item's approval, so it stores the published limit too.
func TestARunLaunchRecordsAnItemWithTheRunsPerTask(t *testing.T) {
	f := newCloudFixture(t)
	adoptedBudget(t, f)
	node, _ := f.ledgerDB.Value(projectpolicy.PathShared()).(map[string]any)
	if node == nil {
		node = map[string]any{"version": projectpolicy.Version}
	}
	node["orchestrator_runs_per_task"] = 3
	f.ledgerDB.Set(projectpolicy.PathShared(), node)
	f.ledgerDB.Set(orchestrator.RaisedPath, orchestrator.SchemaVersion)
	runWithTitle(t, f, "20261201-120000-a1b2", nil, "Fix the flaky test\n\nIt fails on CI.")
	if w := launchItems(t, f).WorkItems[0]; w.RunsLeft == nil || *w.RunsLeft != 2 {
		t.Errorf("after the launch itself: %+v, want 2 of 3 runs left", w)
	}
}

// The owner's own launch approves an archived task whose runs are used up; an
// agent's session records nothing.
func TestARunLaunchOfAUsedUpTaskIsRecordedForTheOwner(t *testing.T) {
	const runID = "20261201-120000-a1b2"
	for name, agent := range map[string]string{"the owner": "", "an agent": "1"} {
		t.Run(name, func(t *testing.T) {
			f := newCloudFixture(t)
			adoptedBudget(t, f)
			clearAgentMarkers(t)
			t.Setenv("CLAUDECODE", agent)
			f.ledgerDB.Set(orchestrator.RaisedPath, orchestrator.SchemaVersion)
			path := demoPlanPath(t)
			raw, err := orchestrator.EncodeState(orchestrator.State{SchemaVersion: 10, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
				Archived: []orchestrator.Archived{{ID: "wi-1", Outcome: "stopped", At: orchestratorTestNow, RunsKept: new(int)}}})
			if err != nil {
				t.Fatal(err)
			}
			f.ledgerDB.Set(path, json.RawMessage(raw))
			writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
			_, errOut, err := execute(t, "run", "--repo", "acme/app", "--run-id", runID, "--plan-task", "demo/wi-1", "Fix the flaky test")
			if err != nil {
				t.Fatalf("%v\n%s", err, errOut)
			}
			items := launchItemsAt(t, f, path).WorkItems
			if agent != "" {
				if len(items) != 0 {
					t.Errorf("an agent's launch started a new count: %+v", items)
				}
				return
			}
			if len(items) != 1 || items[0].RunID != runID || items[0].RunsLeft == nil || *items[0].RunsLeft != 4 {
				t.Errorf("the owner's launch left %+v\n%s", items, errOut)
			}
		})
	}
}
