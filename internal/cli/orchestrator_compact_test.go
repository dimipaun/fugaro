package cli

//fugaro:labels orchestrator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// overTargetState is a node past its size target: a valid state document whose
// bulk is a hundred lapsed workspace-pause questions, the shape the live node
// grew into and the one a compaction is for. It is built here rather than
// seeded through Apply because Apply refuses the write that would take a node
// over the target — which is exactly the corner this command is the way out of.
func overTargetState(t *testing.T, n int) orchestrator.State {
	t.Helper()
	s := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           7,
		AgentID:       orchestratorTestID,
		Role:          orchestrator.RoleOrchestrator,
		Goal:          "keep the repository's pull requests moving without a person watching",
		WorkItems: []orchestrator.WorkItem{{
			ID: "wi-1", Title: "land the state migration", Repo: "owner/repo", Recipe: "standard",
			RigorTier: "medium", Brief: "Move the sweep to the daemon.", Phase: orchestrator.PhaseQueued,
		}},
		Decisions: make([]orchestrator.Decision, 0, n),
		Facts:     map[string]orchestrator.Fact{},
		Archived:  []orchestrator.Archived{},
		Intents:   []orchestrator.Intent{},
	}
	for i := range n {
		s.Decisions = append(s.Decisions, orchestrator.Decision{
			ID:        fmt.Sprintf("%s-20260101T%06dZ", orchestrator.WorkspaceDecisionID, i),
			Question:  strings.Repeat("the workspace refused; a person is asked to look ", 8),
			WaitingOn: orchestrator.OnPerson,
			At:        orchestratorTestNow.Add(-2 * time.Hour),
		})
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is over its target as it must be")
	}
	return s
}

// queuedOverTargetState is a node over its size target whose only content is
// queued work, which nothing a compaction drops: no finished item to archive, no
// decision, fact or intent to age out. A compaction leaves it over the target,
// which is the node the command must not call already compacted.
func queuedOverTargetState(t *testing.T) orchestrator.State {
	t.Helper()
	s := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           7,
		AgentID:       orchestratorTestID,
		Role:          orchestrator.RoleOrchestrator,
		Goal:          "keep the repository's pull requests moving without a person watching",
		Facts:         map[string]orchestrator.Fact{},
		Archived:      []orchestrator.Archived{},
		Intents:       []orchestrator.Intent{},
	}
	for i := range 40 {
		s.WorkItems = append(s.WorkItems, orchestrator.WorkItem{
			ID: fmt.Sprintf("wi-%02d", i), Title: "queued work", Repo: "owner/repo",
			Recipe: "standard", RigorTier: "medium", Phase: orchestrator.PhaseQueued,
			Brief: strings.Repeat("queued work not yet started ", 40),
		})
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is over its target as it must be")
	}
	return s
}

// abandonedItemsState is a node past its size target whose bulk is a long tail
// of failed items nothing waits on: the shape the live node grew into, and the
// one a compaction could not shrink while a failed item was never droppable.
// The failed items carry no intent, so they are past the grace the aging rule
// keeps and are exactly what a compaction may take; the queued item is work
// still in flight and must survive it.
func abandonedItemsState(t *testing.T, n int) orchestrator.State {
	t.Helper()
	s := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           7,
		AgentID:       orchestratorTestID,
		Role:          orchestrator.RoleOrchestrator,
		Goal:          "keep the repository's pull requests moving without a person watching",
		WorkItems: []orchestrator.WorkItem{{
			ID: "wi-1", Title: "queued work still to do", Repo: "owner/repo", Recipe: "standard",
			RigorTier: "medium", Brief: "Work still queued, and nothing a compaction may drop.", Phase: orchestrator.PhaseQueued,
		}},
		Decisions: []orchestrator.Decision{},
		Facts:     map[string]orchestrator.Fact{},
		Archived:  []orchestrator.Archived{},
		Intents:   []orchestrator.Intent{},
	}
	for i := range n {
		s.WorkItems = append(s.WorkItems, orchestrator.WorkItem{
			ID: fmt.Sprintf("wi-old-%02d", i), Title: "work a run abandoned", Repo: "owner/repo",
			Recipe: "standard", RigorTier: "medium", Phase: orchestrator.PhaseFailed,
			RunID: fmt.Sprintf("20261107-%06d-abcd", i), Attempts: 1,
			Brief: strings.Repeat("finished long ago ", 30),
		})
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the node under test is over its target as it must be")
	}
	return s
}

// seedOverTargetState writes a document this release would refuse to publish,
// which is what a node that grew under an older release or through a path this
// one does not have looks like: it goes in through the fake database's own
// write, under the path the node's reader uses.
func seedOverTargetState(t *testing.T, f *budgetFixture, s orchestrator.State) orchestrator.State {
	t.Helper()
	raw, err := json.Marshal(s.Clone())
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
	return s
}

// rawStateNode is the state node's document as the database holds it, for a
// node that is over its target and so has no reader in this package: the store
// leaves the size target out of its own read, and DecodeState does not.
func rawStateNode(t *testing.T, f *budgetFixture) []byte {
	t.Helper()
	v := f.db.Value(orchestratorPath(t, orchestrator.StateNode))
	if v == nil {
		t.Fatal("the state node is not written")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// shardPathOf is one of the nodes beside the state node, built by the package
// that owns the path rather than spelled here.
func shardPathOf(t *testing.T, shard orchestrator.Shard) string {
	t.Helper()
	if shard == orchestrator.ShardBacklog {
		return orchestratorPath(t, orchestrator.BacklogNode)
	}
	plan, ok := strings.CutPrefix(string(shard), orchestrator.PlansNode+"/")
	if !ok {
		t.Fatalf("%q is not one of the nodes beside the state node", shard)
	}
	return planImportPath(t, plan)
}

// seedShardOverTarget writes a document this release would refuse to publish at
// one of the nodes beside the state node, under the path that node's own reader
// uses: the same corner a plan node really grew into on the live project.
func seedShardOverTarget(t *testing.T, f *budgetFixture, shard orchestrator.Shard, s orchestrator.State) orchestrator.State {
	t.Helper()
	if shard == orchestrator.ShardBacklog {
		s.AgentID = orchestratorTestProject
	}
	raw, err := json.Marshal(s.Clone())
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(shardPathOf(t, shard), json.RawMessage(raw))
	return s
}

// storedShardState reads one of the nodes beside the state node back the way
// the CLI reads it.
func storedShardState(t *testing.T, f *budgetFixture, shard orchestrator.Shard) orchestrator.State {
	t.Helper()
	v := f.db.Value(shardPathOf(t, shard))
	if v == nil {
		t.Fatalf("the %q node is not written", shard)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	s, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("reading the %q node back: %v", shard, err)
	}
	return s
}

// TestOrchestratorCompactAPlanNodeByName: --plan compacts the plan's own node —
// the node a plan's items live in and the one a full project really fills — and
// names it in the line, because a person reading the state node's bytes would
// look at the wrong document.
func TestOrchestratorCompactAPlanNodeByName(t *testing.T) {
	const plan = "job-model"
	f := newOrchestratorFixture(t)
	seedShardOverTarget(t, f, orchestrator.PlanShard(plan), overTargetState(t, 100))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact", "--plan", plan)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, plan) {
		t.Errorf("the compaction does not name the node it compacted:\n%s", out)
	}
	after := storedShardState(t, f, orchestrator.PlanShard(plan))
	if orchestrator.OverCap(after) {
		t.Errorf("the plan node is still over its target after the compaction")
	}
	if len(after.Decisions) != 0 {
		t.Errorf("the lapsed questions survived the plan node's compaction: %d decision(s)", len(after.Decisions))
	}
	if v := f.db.Value(orchestratorPath(t, orchestrator.StateNode)); v != nil {
		t.Errorf("compacting the plan node wrote the state node too")
	}
	// The audit line's subject is the plan's own name: the log refuses a subject
	// carrying `/`, so the path would have been refused and the write would have
	// been reported as unaudited.
	events, _, err := runOrchestrator(t, "", "orchestrator", "events", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, events)
	}
	var log struct {
		Events []orchestrator.Entry `json:"events"`
	}
	if err := json.Unmarshal([]byte(events), &log); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range log.Events {
		if e.Subject == plan && strings.HasPrefix(e.Transition, "compacted-") {
			found = true
		}
	}
	if !found {
		t.Errorf("the plan node's compaction left no audit line under the plan's name; the log is %+v", log.Events)
	}
}

// TestOrchestratorCompactTheBacklogNode: --backlog compacts the standing
// backlog's node and names it `backlog`.
func TestOrchestratorCompactTheBacklogNode(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedShardOverTarget(t, f, orchestrator.ShardBacklog, overTargetState(t, 100))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact", "--backlog")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "backlog") {
		t.Errorf("the compaction does not name the backlog node:\n%s", out)
	}
	if after := storedShardState(t, f, orchestrator.ShardBacklog); orchestrator.OverCap(after) {
		t.Errorf("the backlog node is still over its target after the compaction")
	}
	if v := f.db.Value(orchestratorPath(t, orchestrator.StateNode)); v != nil {
		t.Errorf("compacting the backlog node wrote the state node too")
	}
}

// TestOrchestratorCompactRefusesTwoNodes: --plan and --backlog name two
// different nodes, so giving both is refused rather than silently resolved to
// one of them — and the refusal comes before the write, so it costs nothing.
func TestOrchestratorCompactRefusesTwoNodes(t *testing.T) {
	const plan = "job-model"
	f := newOrchestratorFixture(t)
	seedShardOverTarget(t, f, orchestrator.PlanShard(plan), overTargetState(t, 100))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact", "--plan", plan, "--backlog")
	if err == nil {
		t.Fatalf("a compaction naming two nodes was accepted:\n%s", out)
	}
	if !strings.Contains(err.Error(), "--plan and --backlog") || !strings.Contains(err.Error(), "give one of them") {
		t.Errorf("the refusal does not name the two flags and what to do: %v", err)
	}
	// The node is over its target and so has no reader in this package, so the
	// revision is read off the document the database holds.
	var got struct {
		Rev int64 `json:"rev"`
	}
	raw, err := json.Marshal(f.db.Value(shardPathOf(t, orchestrator.PlanShard(plan))))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Rev != 7 {
		t.Errorf("a refused compaction moved the plan node to revision %d", got.Rev)
	}
}

// TestOrchestratorCompactJsonNamesTheNode: a consumer that dropped the node
// would read a plan node's report as the state node's, so the document carries
// it.
func TestOrchestratorCompactJsonNamesTheNode(t *testing.T) {
	const plan = "job-model"
	f := newOrchestratorFixture(t)
	seedShardOverTarget(t, f, orchestrator.PlanShard(plan), overTargetState(t, 100))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact", "--plan", plan, "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc orchestratorCompactDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Node != plan || doc.Kind != "compact" || doc.Rev == nil {
		t.Errorf("the document is %+v, and it names the node it acted on", doc)
	}
}

// TestOrchestratorCompactDryRunWritesNothing: --dry-run reports what a
// compaction would drop and leaves the node exactly as it read it, revision
// included.
func TestOrchestratorCompactDryRunWritesNothing(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedOverTargetState(t, f, overTargetState(t, 100))
	// The node is over its target, so it is read as the bytes the database
	// holds rather than through the node's reader: the store's own read leaves
	// the size target out, and DecodeState does not.
	before := rawStateNode(t, f)

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact", "--dry-run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "nothing was written") {
		t.Errorf("a dry run does not say it wrote nothing:\n%s", out)
	}
	if !strings.Contains(out, "decisions 100") {
		t.Errorf("the dry run does not name what it would drop:\n%s", out)
	}
	if after := rawStateNode(t, f); !bytes.Equal(after, before) {
		t.Errorf("the dry run changed the node's bytes")
	}
}

// TestOrchestratorCompactShrinksTheNodeByHand is the command's whole job: a node
// over its target, every write refused, is brought back under it by hand — with
// no confirmation and nothing on stdin, because only ever shrinking it is the
// fence (the no-prompt policy).
func TestOrchestratorCompactShrinksTheNodeByHand(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOverTargetState(t, f, overTargetState(t, 100))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "CONFIRM") || strings.Contains(strings.ToLower(out), "are you sure") {
		t.Errorf("the run asked for a confirmation:\n%s", out)
	}
	if !strings.Contains(out, "compacted") {
		t.Errorf("the write is not reported as a compaction:\n%s", out)
	}
	after := storedOrchestratorState(t, f)
	if orchestrator.OverCap(after) {
		t.Errorf("the node is still over its target after the compaction")
	}
	if after.Rev != s.Rev+1 {
		t.Errorf("the node is at revision %d, and the compaction is one write from %d", after.Rev, s.Rev)
	}
	if len(after.Decisions) != 0 {
		t.Errorf("the lapsed questions survived: %d decision(s)", len(after.Decisions))
	}
	if _, ok := after.Item("wi-1"); !ok {
		t.Errorf("the queued item did not survive the compaction")
	}
	// One audit line per compaction, the same one the daemon writes, so
	// `fugaro orchestrator events` shows what the write did.
	events, _, err := runOrchestrator(t, "", "orchestrator", "events", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, events)
	}
	var log struct {
		Events []orchestrator.Entry `json:"events"`
	}
	if err := json.Unmarshal([]byte(events), &log); err != nil {
		t.Fatal(err)
	}
	audited := false
	for _, e := range log.Events {
		if e.Subject == "state" && strings.HasPrefix(e.Transition, "compacted-") && strings.Contains(e.Text, "decisions") {
			audited = true
		}
	}
	if !audited {
		t.Errorf("the compaction left no audit line; the log is %+v", log.Events)
	}
	// The command is idempotent: a second run has nothing to drop and writes
	// nothing, so the revision does not move.
	out, _, err = runOrchestrator(t, "", "orchestrator", "compact")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "nothing to compact") {
		t.Errorf("a second compaction does not report nothing to do:\n%s", out)
	}
	if got := storedOrchestratorState(t, f); got.Rev != after.Rev {
		t.Errorf("a compaction with nothing to drop moved the node to revision %d", got.Rev)
	}
}

// TestOrchestratorCompactSaysWhenNothingDroppableIsLeft: a node over its target
// whose only content is work in flight cannot be compacted, and the command says
// the node stays over the target rather than reporting it already under one.
func TestOrchestratorCompactSaysWhenNothingDroppableIsLeft(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedOverTargetState(t, f, queuedOverTargetState(t))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "nothing to compact") {
		t.Errorf("the command called an over-target node compacted:\n%s", out)
	}
	if !strings.Contains(out, "over the compact target") {
		t.Errorf("the command did not report the node staying over its target:\n%s", out)
	}
	// `reached: false` alone is not an answer: the command names the section
	// holding the bytes, so a person knows where the room has to come from.
	if !strings.Contains(out, "most of it is work_items") {
		t.Errorf("the command did not name the section holding the bytes:\n%s", out)
	}
	// The node stays over its target, so it is read as the database's own bytes:
	// DecodeState refuses the size a compaction could not get under.
	var got struct {
		Rev int64 `json:"rev"`
	}
	if err := json.Unmarshal(rawStateNode(t, f), &got); err != nil {
		t.Fatal(err)
	}
	if got.Rev != 7 {
		t.Errorf("a compaction with nothing droppable moved the node to revision %d", got.Rev)
	}
}

// TestOrchestratorCompactJsonReportsTheDrops: the --json document is the
// contract, and it says what left the node and where the write landed.
func TestOrchestratorCompactJsonReportsTheDrops(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedOverTargetState(t, f, overTargetState(t, 100))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc orchestratorCompactDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Kind != "compact" || doc.Rev == nil {
		t.Fatalf("the document is %+v, and a write carries its kind and its revision", doc)
	}
	if doc.After >= doc.Before || !doc.Reached {
		t.Errorf("the report is %+v, and the node was brought under its target", doc)
	}
	if len(doc.Dropped) != 1 || doc.Dropped[0].Kind != "decisions" || doc.Dropped[0].Count != 100 {
		t.Errorf("the report names %+v, and the hundred lapsed questions are what left", doc.Dropped)
	}
}

// TestOrchestratorCompactAgesOutFinishedItems: a node whose bulk is a long tail
// of failed items nothing waits on is one a compaction must be able to bring
// under its target. The command ages them out of the live list, says so by
// section in both the report and the --json document, keeps the work still in
// flight, and leaves one `aged-out` line per item in the audit log so
// `fugaro orchestrator events` still accounts for it. The document is the
// contract, so it is held to the schema with the new fields present.
func TestOrchestratorCompactAgesOutFinishedItems(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedOverTargetState(t, f, abandonedItemsState(t, 48))

	out, _, err := runOrchestrator(t, "", "orchestrator", "compact", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc orchestratorCompactDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Reached {
		t.Errorf("the compaction did not bring the node under its target: %+v", doc)
	}
	droppedItems := false
	for _, d := range doc.Dropped {
		if d.Kind == "items" {
			droppedItems = true
		}
	}
	if !droppedItems {
		t.Errorf("the report names no items drop: %+v", doc.Dropped)
	}
	if len(doc.Aged) == 0 {
		t.Fatalf("the report names no aged item: %+v", doc)
	}
	for _, a := range doc.Aged {
		if !strings.HasPrefix(a.ID, "wi-old-") || a.Outcome != "failed" || a.RunID == "" {
			t.Errorf("an aged item is %+v, and it names the item, its run and its outcome", a)
		}
	}

	after := storedOrchestratorState(t, f)
	if _, ok := after.Item("wi-1"); !ok {
		t.Errorf("the queued work did not survive the aging")
	}
	for _, a := range doc.Aged {
		if _, ok := after.Item(a.ID); ok {
			t.Errorf("the aged item %s is still in the live work list", a.ID)
		}
	}

	// One audit line per aged item, so `fugaro orchestrator events` shows an
	// item the work list has forgotten.
	events, _, err := runOrchestrator(t, "", "orchestrator", "events", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, events)
	}
	var log struct {
		Events []orchestrator.Entry `json:"events"`
	}
	if err := json.Unmarshal([]byte(events), &log); err != nil {
		t.Fatal(err)
	}
	audited := map[string]bool{}
	for _, e := range log.Events {
		if e.Transition == orchestrator.AgedTransition {
			audited[e.Subject] = true
		}
	}
	for _, a := range doc.Aged {
		if !audited[a.ID] {
			t.Errorf("the aged item %s left no audit line; the log is %+v", a.ID, log.Events)
		}
	}
}

// TestOrchestratorStateSizesPrintsTheSections: step 0 of the work, the reading
// that says which section fills a node. It prints per section and the biggest
// entries, and the document matches the schema.
func TestOrchestratorStateSizesPrintsTheSections(t *testing.T) {
	f := newOrchestratorFixture(t)
	seedOrchestratorState(t, f, workItemUpsert("wi-1", "one"))

	out, _, err := runOrchestrator(t, "", "orchestrator", "state", "--sizes", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc struct {
		Sizes *orchestratorStateSizes `json:"sizes"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Sizes == nil {
		t.Fatalf("--sizes wrote no sizes section:\n%s", out)
	}
	if doc.Sizes.Target != orchestrator.MaxStateBytes || doc.Sizes.CompactTarget != orchestrator.CompactTarget {
		t.Errorf("the sizes are against %+v, and the two targets are the state's own", doc.Sizes)
	}
	if doc.Sizes.Total <= 0 || doc.Sizes.Items <= 0 {
		t.Errorf("the sizes report %+v, and the node carries an item", doc.Sizes)
	}

	txt, _, err := runOrchestrator(t, "", "orchestrator", "state", "--sizes")
	if err != nil {
		t.Fatalf("%v\n%s", err, txt)
	}
	for _, want := range []string{"sizes: total", "work_items", "biggest entries:"} {
		if !strings.Contains(txt, want) {
			t.Errorf("the text output has no %q:\n%s", want, txt)
		}
	}
}
