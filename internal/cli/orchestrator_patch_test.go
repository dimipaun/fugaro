package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// orchestratorPerson is the email the fixture's own credentials belong to: the
// name an approval is recorded with. Tests replace the seam, never the network.
const orchestratorPerson = "person@example.com"

// asPerson makes the run's own credentials a person's, the way a real
// installation's ADC is.
func asPerson(t *testing.T) {
	t.Helper()
	old := authenticatedUser
	authenticatedUser = func(ctx context.Context, lc *localcfg.Config) (string, error) {
		return orchestratorPerson, nil
	}
	t.Cleanup(func() { authenticatedUser = old })
}

// patchDoc is the patch a run hands the command, built by the same encoder the
// format's readers use.
func patchDoc(t *testing.T, rev int64, ops ...orchestrator.Op) string {
	t.Helper()
	raw, err := json.Marshal(orchestrator.Patch{BaseRev: rev, Ops: ops})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// patchFile writes a patch document where the command reads it.
func patchFile(t *testing.T, doc string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "patch.json")
	if err := os.WriteFile(p, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// goalPatch is the simplest op that used to need the person's own word.
func goalPatch(t *testing.T, rev int64, goal string) string {
	t.Helper()
	return patchDoc(t, rev, orchestrator.Op{Op: orchestrator.OpGoalSet, Goal: &orchestrator.GoalOp{Goal: goal}})
}

// personDecision is a question that waits on a person.
func personDecision(id string) orchestrator.Op {
	return orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
		ID: id, Question: "which repository do we cut first?", WaitingOn: orchestrator.OnPerson,
	}}
}

// TestASessionLandsEveryOpWithNoConfirmation (D1225 as amended 2026-11-29):
// the typed confirmation is gone, so a session with no terminal, a --json run
// and a pipe land the ops that used to be a person's — closing a decision that
// waits on a person and setting the goal — and the write reports itself as a
// session's. No credential is read for either: only an approval needs a name.
func TestASessionLandsEveryOpWithNoConfirmation(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, personDecision("pick-a-repo"))
	doc := patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpDecisionResolve,
		Resolve: &orchestrator.ResolveOp{ID: "pick-a-repo", Answer: "the web one"}})
	path := patchFile(t, doc)

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "CONFIRM") || strings.Contains(out, "real terminal") {
		t.Errorf("the run asked for a confirmation:\n%s", out)
	}
	if !strings.Contains(out, "as a session") {
		t.Errorf("the write is not reported as a session's:\n%s", out)
	}
	d, ok := storedOrchestratorState(t, f).Decision("pick-a-repo")
	if !ok || !d.Resolved() || d.Answer != "the web one" {
		t.Fatalf("the decision is %+v, and a session closes it now", d)
	}
	if d.By != orchestrator.Session {
		t.Errorf("the decision was closed by a %s, and the run acts as a session", d.By)
	}

	// The goal, with --json and nothing on stdin: the two shapes that used to be
	// refused are ordinary runs.
	cur := storedOrchestratorState(t, f)
	path = patchFile(t, goalPatch(t, cur.Rev, "ship slice one"))
	out, _, err = runOrchestrator(t, "", "orchestrator", "patch", "-f", path, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc2 struct {
		Actor string `json:"actor"`
		Rev   int64  `json:"rev"`
	}
	if err := json.Unmarshal([]byte(out), &doc2); err != nil {
		t.Fatal(err)
	}
	if doc2.Actor != string(orchestrator.Session) || doc2.Rev != cur.Rev+1 {
		t.Errorf("the document says %+v, and a session set the goal", doc2)
	}
	if got := storedOrchestratorState(t, f).Goal; got != "ship slice one" {
		t.Errorf("the goal that landed is %q", got)
	}
	// Each write left a line naming a person (SG4).
	out, _, err = runOrchestrator(t, "", "orchestrator", "events", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	if !strings.Contains(out, `"actor": "person"`) || !strings.Contains(out, "goal_set") {
		t.Errorf("the goal patch left no line naming a person:\n%s", out)
	}
}

// digestAfter is the digest of an item as the patch under test leaves it: the
// upsert applied first, as a session, so the test computes what the command
// computes rather than spelling a digest out.
func digestAfter(t *testing.T, s orchestrator.State, up orchestrator.Op, id string) orchestrator.Digest {
	t.Helper()
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{up}},
		orchestrator.Actor{Class: orchestrator.Session, Name: "session", Now: orchestratorTestNow})
	if err != nil {
		t.Fatalf("applying the upsert: %v", err)
	}
	w, ok := next.Item(id)
	if !ok {
		t.Fatalf("the upsert left no item %s", id)
	}
	return orchestrator.SpecDigest(w)
}

// planItemUpsert is one item of an imported plan: a work item tagged with the
// plan's folder and carrying the plan task the import writes.
func planItemUpsert(id, plan, title string) orchestrator.Op {
	op := workItemUpsert(id, title)
	op.WorkItem.Spec = strPtr(plan)
	op.WorkItem.PlanTask = strPtr(plan + "/" + id)
	return op
}

// planApprove is the op an import's own `--json` list becomes: the ids and the
// digests the person was shown.
func planApprove(t *testing.T, s orchestrator.State, node string, ids ...string) orchestrator.Op {
	t.Helper()
	items := make([]orchestrator.PlanApproveItem, 0, len(ids))
	for _, id := range ids {
		w, ok := s.Item(id)
		if !ok {
			t.Fatalf("the state carries no item %s", id)
		}
		items = append(items, orchestrator.PlanApproveItem{ID: id, Digest: orchestrator.SpecDigest(w)})
	}
	return orchestrator.Op{Op: orchestrator.OpPlanApprove, PlanApprove: &orchestrator.PlanApproveOp{Node: node, Items: items}}
}

// TestPatchCountsTheApprovalsItHasToReadIssuesFor (G4, D2741): the count is
// what sends a document through the issue read and through the credential read
// that names the approver. It turns on the payload the op carries — an op with
// no approval behind it approves nothing — and on the list, because the list is
// the whole of what a plan approval approves.
func TestPatchCountsTheApprovalsItHasToReadIssuesFor(t *testing.T) {
	approve := orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
		Approve: &orchestrator.ApproveOp{ID: "plan-a", SpecDigest: "sha256:00"}}
	if got := approvalOps(orchestrator.Patch{Ops: []orchestrator.Op{approve}}); got != 1 {
		t.Errorf("a document carrying one approval counts %d", got)
	}
	goal := orchestrator.Op{Op: orchestrator.OpGoalSet, Goal: &orchestrator.GoalOp{Goal: "ship the plan"}}
	if got := approvalOps(orchestrator.Patch{Ops: []orchestrator.Op{goal, approve}}); got != 1 {
		t.Errorf("a document carrying a goal and an approval counts %d, and only the approval is one", got)
	}
	if got := approvalOps(orchestrator.Patch{Ops: []orchestrator.Op{{Op: orchestrator.OpPlanApprove}}}); got != 0 {
		t.Errorf("a plan approval with no list counts %d, and it approves nothing", got)
	}
}

// TestAPlanApprovalLandsOnItsOwnNode (D1225 as amended 2026-11-29, D2706,
// D2717): a session approves a plan's imported items in one op, with no
// terminal and nothing typed, and the approval lands on the node the list
// names, under the name the credentials carry. One document lands on one node,
// so an approval riding beside an op of the state node is refused whole.
func TestAPlanApprovalLandsOnItsOwnNode(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	s := seedPlanNode(t, f, "graph-import",
		planItemUpsert("plan-a", "graph-import", "the plan's first task"),
		planItemUpsert("plan-b", "graph-import", "the plan's second task"))
	path := patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "graph-import", "plan-a", "plan-b")))

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "CONFIRM") {
		t.Errorf("the run asked for a confirmation:\n%s", out)
	}
	for _, id := range []string{"plan-a", "plan-b"} {
		w, _ := storedPlanState(t, f, "graph-import").Item(id)
		if w.Approved == nil || w.Approved.By != orchestratorPerson {
			t.Fatalf("%s carries %+v, and the approval is the person's, carried by a session", id, w.Approved)
		}
	}

	// A document that would land on two nodes is refused rather than guessed
	// at, and it is refused whole: the approval beside the goal does not land
	// either, and the plan's node is not written.
	mixed := patchFile(t, patchDoc(t, s.Rev,
		planApprove(t, s, "graph-import", "plan-a"),
		orchestrator.Op{Op: orchestrator.OpGoalSet, Goal: &orchestrator.GoalOp{Goal: "carry the plan to merged pull requests"}}))
	before := storedPlanState(t, f, "graph-import")
	out, _, err = runOrchestrator(t, "", "orchestrator", "patch", "-f", mixed)
	if err == nil {
		t.Fatalf("a document naming two nodes was applied:\n%s", out)
	}
	for _, want := range []string{"one document lands on one node", "graph-import"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if after := storedPlanState(t, f, "graph-import"); after.Rev != before.Rev {
		t.Errorf("the refused document wrote the plan's node: rev %d, and it was at %d", after.Rev, before.Rev)
	}
}

// TestASessionClosesAnyDecision (D1225 as amended 2026-11-29): a session closes
// a decision whatever class it waits on — a person's and the daemon's alike —
// and every op of one document is attributed to the session that landed it.
func TestASessionClosesAnyDecision(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f,
		workItemUpsert("web-fix", "fix the flaky test"),
		personDecision("pick-a-repo"),
		orchestrator.Op{Op: orchestrator.OpDecisionAdd, Decision: &orchestrator.DecisionOp{
			ID: "daemon-stuck", Question: "which branch should the retry cut from?", WaitingOn: orchestrator.OnDaemon,
		}})
	doc := patchDoc(t, s.Rev,
		orchestrator.Op{Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{
			ID: "pick-a-repo", Answer: "the web one"}},
		orchestrator.Op{Op: orchestrator.OpDecisionResolve, Resolve: &orchestrator.ResolveOp{
			ID: "daemon-stuck", Answer: "cut from main and say so in the note"}},
		orchestrator.Op{Op: orchestrator.OpFactSet, Fact: &orchestrator.FactOp{Key: "branch", Value: "release/1.2"}})
	path := patchFile(t, doc)

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := storedOrchestratorState(t, f)
	for _, tc := range []struct{ id, answer string }{
		{"pick-a-repo", "the web one"},
		{"daemon-stuck", "cut from main and say so in the note"},
	} {
		d, ok := after.Decision(tc.id)
		if !ok || !d.Resolved() || d.Answer != tc.answer || d.By != orchestrator.Session {
			t.Errorf("the decision %s is %+v, and a session closed it", tc.id, d)
		}
	}
	if got := after.Facts["branch"]; got.Value != "release/1.2" || got.By != orchestrator.Session {
		t.Errorf("the fact that landed is %+v, and the session that set it is recorded", got)
	}
}

// TestAnswerClosesADecisionWithNoRevision: answer is the line the breaker
// notice prints, so it runs as printed — it takes no revision and no document.
// Only a breaker question has a default answer.
func TestAnswerClosesADecisionWithNoRevision(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedOrchestratorState(t, f, personDecision("pick-a-repo"), personDecision("pick-a-branch"))

	if _, _, err := runOrchestrator(t, "", "orchestrator", "answer", "pick-a-repo"); err == nil || !strings.Contains(err.Error(), "takes an answer") {
		t.Fatalf("a person's question was answered with the breaker's default: %v", err)
	}
	if out, _, err := runOrchestrator(t, "", "orchestrator", "answer", "pick-a-repo", "resume"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := runOrchestrator(t, "", "orchestrator", "answer", "pick-a-branch", "main"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := storedOrchestratorState(t, f)
	for id, want := range map[string]string{"pick-a-repo": "resume", "pick-a-branch": "main"} {
		if d, ok := after.Decision(id); !ok || !d.Resolved() || d.Answer != want || d.By != orchestrator.Session {
			t.Errorf("the decision %s is %+v, want answered %q by a session", id, d, want)
		}
	}
	if _, _, err := runOrchestrator(t, "", "orchestrator", "answer", "breaker-tripped-nope"); err == nil {
		t.Error("answering a decision the node does not hold returned success")
	}
}

// TestAnAgentSessionLandsTheSameOps (D1225 as amended 2026-11-29): a coding
// agent's session is the case the fence existed for, and it is gone — the
// marker in the environment changes nothing, because what keeps an approval
// honest is the digest it binds and not the class of the actor.
func TestAnAgentSessionLandsTheSameOps(t *testing.T) {
	f := newOrchestratorFixture(t)
	clearAgentMarkers(t)
	t.Setenv("CLAUDECODE", "1")
	s := seedOrchestratorState(t, f, personDecision("pick-a-repo"))
	path := patchFile(t, goalPatch(t, s.Rev, "ship slice one"))

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := storedOrchestratorState(t, f).Goal; got != "ship slice one" {
		t.Errorf("the goal that landed is %q", got)
	}
}

// TestPatchRejectsAStaleRev: a patch built against another revision is refused
// rather than landed on top of it (G9, F5), and the node is left as it was.
func TestPatchRejectsAStaleRev(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, workItemUpsert("web-fix", "fix the flaky test"))
	path := patchFile(t, patchDoc(t, s.Rev-1, orchestrator.Op{Op: orchestrator.OpFactSet,
		Fact: &orchestrator.FactOp{Key: "branch", Value: "main"}}))

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err == nil {
		t.Fatalf("a patch from a stale revision landed:\n%s", out)
	}
	if !strings.Contains(err.Error(), "revision") {
		t.Errorf("the refusal does not name the revision: %v", err)
	}
	if after := storedOrchestratorState(t, f); after.Rev != s.Rev || len(after.Facts) != 0 {
		t.Errorf("the refused patch wrote something: rev %d, %d facts", after.Rev, len(after.Facts))
	}

	// The same patch at the revision the node is really at lands.
	path = patchFile(t, patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpFactSet,
		Fact: &orchestrator.FactOp{Key: "branch", Value: "main"}}))
	out, _, err = runOrchestrator(t, "", "orchestrator", "patch", "-f", path, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc struct {
		Kind  string `json:"kind"`
		Rev   int64  `json:"rev"`
		Actor string `json:"actor"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Kind != "patch" || doc.Rev != s.Rev+1 || doc.Actor != string(orchestrator.Session) {
		t.Errorf("the document says %+v, and a session's patch landed at rev %d", doc, s.Rev+1)
	}
	if after := storedOrchestratorState(t, f); after.Rev != s.Rev+1 {
		t.Errorf("the node is at rev %d after a patch from rev %d", after.Rev, s.Rev)
	}
}

// TestAnApprovalLandsAsASessionUnderTheOwnersName (D1225 as amended
// 2026-11-29, D1238): an approval is the one op that still needs a name, and a
// session reads it from the credentials it carries and records it — so a run
// with no terminal approves an item for the person, at the item's own digest.
func TestAnApprovalLandsAsASessionUnderTheOwnersName(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	s := seedOrchestratorState(t, f, workItemUpsert("web-fix", "fix the flaky test"))
	item, ok := s.Item("web-fix")
	if !ok {
		t.Fatal("the fixture has no item")
	}
	digest := orchestrator.SpecDigest(item)
	path := patchFile(t, patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
		Approve: &orchestrator.ApproveOp{ID: "web-fix", SpecDigest: digest}}))

	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "CONFIRM") {
		t.Errorf("the run asked for a confirmation:\n%s", out)
	}
	approved, _ := storedOrchestratorState(t, f).Item("web-fix")
	if approved.Approved == nil {
		t.Fatal("the approval was not written")
	}
	if approved.Approved.SpecDigest != digest || approved.Approved.By != orchestratorPerson {
		t.Errorf("the approval is %+v, and it is the item's digest under the name the credentials carry", approved.Approved)
	}

	// An edit to the spec revokes it: the same approval, at the digest the item
	// had before the edit, is refused and nothing is written.
	before := storedOrchestratorState(t, f)
	up := orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{
		ID: "web-fix", Title: strPtr("the title nobody approved"),
	}}
	path = patchFile(t, patchDoc(t, before.Rev, up, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
		Approve: &orchestrator.ApproveOp{ID: "web-fix", SpecDigest: digest}}))
	out, _, err = runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err == nil {
		t.Fatalf("an approval of the spec the item no longer has landed:\n%s", out)
	}
	if !strings.Contains(err.Error(), "digest") {
		t.Errorf("the refusal does not say the spec is not the item's: %v", err)
	}
	if after := storedOrchestratorState(t, f); after.Rev != before.Rev {
		t.Error("the refused approval wrote something")
	}

	// A digest that is not the item's at all is refused too, and the approval
	// that already stands is left alone.
	cur := storedOrchestratorState(t, f)
	path = patchFile(t, patchDoc(t, cur.Rev, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
		Approve: &orchestrator.ApproveOp{ID: "web-fix", SpecDigest: orchestrator.SpecDigest(orchestrator.WorkItem{ID: "other"})}}))
	out, _, err = runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err == nil {
		t.Fatalf("an approval of another spec landed:\n%s", out)
	}
	if !strings.Contains(err.Error(), "digest") {
		t.Errorf("the refusal does not say the spec is not the item's: %v", err)
	}
	if after := storedOrchestratorState(t, f); after.Rev != cur.Rev {
		t.Error("the refused approval wrote something")
	}
}

// TestPatchNeverActsAsTheDaemon: the bookkeeping only the daemon writes is
// refused from a session, and nothing a caller can set — a flag, an
// environment variable, a field in the document — makes this command the
// daemon or the decision agent (G1, O5's interface).
func TestPatchNeverActsAsTheDaemon(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, workItemUpsert("web-fix", "fix the flaky test"))

	// A phase is the daemon's, whoever asks for it.
	phase := orchestrator.PhaseRunning
	doc := patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{
		ID: "web-fix", Phase: &phase,
	}})
	path := patchFile(t, doc)
	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err == nil {
		t.Fatalf("a session wrote a work item's phase:\n%s", out)
	}
	if !strings.Contains(err.Error(), "phase") {
		t.Errorf("the refusal does not name what a session may not write: %v", err)
	}
	if item, _ := storedOrchestratorState(t, f).Item("web-fix"); item.Phase != orchestrator.PhaseQueued {
		t.Errorf("the item's phase is %q after a refused patch", item.Phase)
	}

	// An environment variable that names a class changes nothing: the class is
	// the command's own, and a fact records which one wrote it.
	for _, name := range []string{"FUGARO_ORCHESTRATOR_ACTOR", "FUGARO_ACTOR", "ORCHESTRATOR_ACTOR"} {
		t.Setenv(name, "daemon")
	}
	t.Setenv("FUGARO_ORCHESTRATOR_ROLE", "daemon")
	path = patchFile(t, patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpFactSet,
		Fact: &orchestrator.FactOp{Key: "branch", Value: "main"}}))
	out, _, err = runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "as a session") {
		t.Errorf("the run does not say which class wrote:\n%s", out)
	}
	after := storedOrchestratorState(t, f)
	if got := after.Facts["branch"].By; got != orchestrator.Session {
		t.Errorf("the fact was written by a %s, and the command acts as a session", got)
	}

	// No flag names one either: an argument the tree does not know is refused
	// rather than guessed at.
	if _, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path, "--actor", "daemon"); err == nil {
		t.Error("--actor daemon was accepted, and no flag selects the class")
	}
}

// TestPatchReadsTheDocumentStrictlyAndRefusesTheRest: the format is the schema
// O0 pins, and a document that is not one is refused before anything is read
// from the node.
func TestPatchReadsTheDocumentStrictlyAndRefusesTheRest(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, workItemUpsert("web-fix", "fix the flaky test"))
	for _, tc := range []struct {
		name string
		doc  string
	}{
		{"an unknown field", `{"base_rev":` + orchNum(int(s.Rev)) + `,"ops":[],"who":"me"}`},
		{"an unknown op", `{"base_rev":` + orchNum(int(s.Rev)) + `,"ops":[{"op":"state_replace"}]}`},
		{"no document at all", `not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := patchFile(t, tc.doc)
			out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path)
			if err == nil {
				t.Fatalf("the patch landed:\n%s", out)
			}
			if after := storedOrchestratorState(t, f); after.Rev != s.Rev {
				t.Errorf("the refused patch wrote something: rev %d", after.Rev)
			}
		})
	}

	// -f is the document's own source, and a run with none says so.
	out, _, err := runOrchestrator(t, "", "orchestrator", "patch")
	if err == nil {
		t.Fatalf("a patch with no document returned success:\n%s", out)
	}
	if !strings.Contains(err.Error(), "-f") {
		t.Errorf("the refusal does not name the flag the document comes from: %v", err)
	}
}

// TestPatchRefusesATerminalStdin: -f - with nothing piped in would wait on the
// terminal for a document nobody is typing, so it refuses at once instead.
func TestPatchRefusesATerminalStdin(t *testing.T) {
	newOrchestratorFixture(t)
	pinStdinTerminal(t, true)
	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", "-")
	if err == nil {
		t.Fatalf("a patch from a terminal stdin returned success:\n%s", out)
	}
	if !strings.Contains(err.Error(), "stdin is a terminal") {
		t.Errorf("the refusal does not say why: %v", err)
	}
}

// TestPatchCancelsAndHoldsAWorkItem is the whole path the owner needed, in one
// session: an item that is queued and will never run is held (so nothing
// starts for it while somebody looks), then cancelled with the reason, then
// archived — the three writes being an upsert, the cancel op and the archive
// the vocabulary already had. Nothing here asks the person anything, and every
// document is the shape the published schema describes.
func TestPatchCancelsAndHoldsAWorkItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, workItemUpsert("stale-a", "the plan that was dropped"))

	hold := true
	path := patchFile(t, patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert,
		WorkItem: &orchestrator.WorkItemOp{ID: "stale-a", Hold: &hold}}))
	if out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if held := storedOrchestratorState(t, f); !held.Holds("stale-a") {
		t.Fatalf("the item is not held, and the session's hold is what it wrote: %+v", held.Facts)
	}

	// Both surfaces say so: the brief prints it as held, and --json carries the
	// same fact on the item, which is where a consumer reads the items.
	brief, _, err := runOrchestrator(t, "", "orchestrator", "state")
	if err != nil {
		t.Fatalf("%v\n%s", err, brief)
	}
	if !strings.Contains(brief, "held:") {
		t.Errorf("the state summary does not say the item is held:\n%s", brief)
	}
	stateOut, _, err := runOrchestrator(t, "", "orchestrator", "state", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, stateOut)
	}
	orchestratorDocMatchesSchema(t, stateOut)
	var stateDoc struct {
		Items []struct {
			ID   string `json:"id"`
			Held bool   `json:"held"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(stateOut), &stateDoc); err != nil {
		t.Fatalf("%v\n%s", err, stateOut)
	}
	if len(stateDoc.Items) != 1 || stateDoc.Items[0].ID != "stale-a" || !stateDoc.Items[0].Held {
		t.Errorf("the state document's items are %+v, and the held item is what a consumer reads", stateDoc.Items)
	}

	const reason = "stale since 2026-11-14: nothing has run for it"
	cur := storedOrchestratorState(t, f)
	path = patchFile(t, patchDoc(t, cur.Rev, orchestrator.Op{Op: orchestrator.OpWorkItemCancel,
		Cancel: &orchestrator.CancelOp{ID: "stale-a", Reason: reason}}))
	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	w, ok := storedOrchestratorState(t, f).Item("stale-a")
	if !ok || w.Phase != orchestrator.PhaseCancelled {
		t.Fatalf("the item is %+v, and a session's cancel put it in cancelled", w)
	}
	if w.Note != reason {
		t.Errorf("the cancelled item carries %q, want the reason the patch gave", w.Note)
	}

	cur = storedOrchestratorState(t, f)
	path = patchFile(t, patchDoc(t, cur.Rev, orchestrator.Op{Op: orchestrator.OpWorkItemArchive,
		Archive: &orchestrator.ArchiveOp{ID: "stale-a", Outcome: "cancelled: " + reason}}))
	if out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", path); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	after := storedOrchestratorState(t, f)
	if len(after.WorkItems) != 0 {
		t.Fatalf("the work list still carries %+v", after.WorkItems)
	}
	if len(after.Archived) != 1 || !strings.Contains(after.Archived[0].Outcome, reason) {
		t.Fatalf("the archived record is %+v, and it carries how the work ended", after.Archived)
	}
}

// TestPatchStopsAnItemOfAnotherNode: --plan and --backlog cancel and archive an
// item of that node, take nothing else, and state reads the same node.
func TestPatchStopsAnItemOfAnotherNode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		node  string
	}{
		{"a plan", []string{"--plan", "graph-import"}, "graph-import"},
		{"the backlog", []string{"--backlog"}, orchestrator.BacklogNode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newOrchestratorFixture(t)
			asPerson(t)
			seedOrchestratorState(t, f, workItemUpsert("T1", "the state node's own T1"))
			run := func(args ...string) (string, error) {
				t.Helper()
				out, _, err := runOrchestrator(t, "", append(append([]string{"orchestrator"}, args...), tc.flags...)...)
				return out, err
			}
			path := orchestratorPath(t, orchestrator.BacklogNode)
			if tc.node != orchestrator.BacklogNode {
				path = planImportPath(t, tc.node)
			}
			seed := workItemUpsert("T1", "work that merged by another route")
			if tc.node != orchestrator.BacklogNode {
				seed = planItemUpsert("T1", tc.node, "work that merged by another route")
			}
			owner := orchestratorTestID
			if tc.node == orchestrator.BacklogNode {
				owner = orchestratorTestProject
			}
			s, err := orchestrator.Apply(orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: owner, Role: orchestrator.RoleOrchestrator},
				orchestrator.Patch{Ops: []orchestrator.Op{seed}}, orchestrator.Actor{Class: orchestrator.Session, Now: orchestratorTestNow})
			if err != nil {
				t.Fatal(err)
			}
			s.WorkItems[0].Approved = &orchestrator.Approval{By: "owner", At: orchestratorTestNow, SpecDigest: specDigest(s.WorkItems[0]), Attempts: orchestrator.ApprovalAttempts}
			raw, err := orchestrator.EncodeState(s)
			if err != nil {
				t.Fatal(err)
			}
			f.db.Set(path, json.RawMessage(raw))
			read := func() orchestrator.State {
				t.Helper()
				raw, err := json.Marshal(f.db.Value(path))
				if err != nil {
					t.Fatal(err)
				}
				s, err := orchestrator.DecodeState(raw)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}

			out, err := run("state", "--json")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			orchestratorDocMatchesSchema(t, out)
			var doc orchestratorStateDoc
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			if doc.Rev == nil || *doc.Rev != s.Rev || len(doc.Items) != 1 || !doc.Items[0].Approved {
				t.Fatalf("state read %+v, want the node's one approved item at rev %d", doc, s.Rev)
			}

			fact := patchFile(t, patchDoc(t, s.Rev, orchestrator.Op{Op: orchestrator.OpFactSet, Fact: &orchestrator.FactOp{Key: "k", Value: "v"}}))
			if _, err := run("patch", "-f", fact); err == nil || !strings.Contains(err.Error(), "fact_set") {
				t.Errorf("an op that stops nothing: %v", err)
			}
			if out, err := run("patch", "-f", patchFile(t, patchDoc(t, s.Rev+7, orchestrator.Op{Op: orchestrator.OpWorkItemCancel, Cancel: &orchestrator.CancelOp{ID: "T1", Reason: "merged"}}))); err == nil || !strings.Contains(err.Error(), "orchestrator state "+strings.Join(tc.flags, " ")) {
				t.Errorf("a stale patch does not name the read of this node: %v\n%s", err, out)
			}

			if _, _, err := runOrchestrator(t, "", "orchestrator", "patch", "--plan", "", "-f", fact); err == nil || !strings.Contains(err.Error(), "--plan needs") {
				t.Errorf("an empty --plan fell through to the state node: %v", err)
			}

			stop := patchFile(t, patchDoc(t, s.Rev,
				orchestrator.Op{Op: orchestrator.OpWorkItemCancel, Cancel: &orchestrator.CancelOp{ID: "T1", Reason: "merged as #1"}},
				orchestrator.Op{Op: orchestrator.OpWorkItemArchive, Archive: &orchestrator.ArchiveOp{ID: "T1", Outcome: "merged as #1"}}))
			if out, err := run("patch", "-f", stop); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if after := read(); len(after.WorkItems) != 0 || len(after.Archived) != 1 {
				t.Errorf("the node carries %+v and archived %+v", after.WorkItems, after.Archived)
			}
			if _, ok := storedOrchestratorState(t, f).Item("T1"); !ok {
				t.Error("the state node's item of the same id was stopped instead")
			}
		})
	}
}
