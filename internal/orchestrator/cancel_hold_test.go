package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// TestASessionCancelsAnItemNothingIsRunning is the stop direction a session
// was missing: an item that is queued, failed or blocked — work nothing is
// doing — goes to cancelled with the reason it was stopped for, carried by a
// person or by the session acting for one, and the same write leaves no
// approval standing for a later tick to launch from.
//
// Mutation: drop mayActForAPerson from applyCancel and the decision agent below
// stops a plan's work; drop the phase switch and an item a run is in flight for
// is cancelled out from under its run.
func TestASessionCancelsAnItemNothingIsRunning(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	const reason = "stale since 2026-11-14: nothing has run for it"

	for _, tc := range []struct {
		name  string
		phase orchestrator.Phase
	}{
		{"a queued item", orchestrator.PhaseQueued},
		{"a failed item", orchestrator.PhaseFailed},
		{"a blocked item", orchestrator.PhaseBlocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stateWithAnItemAt(t, tc.phase, now)
			for _, who := range []struct {
				name  string
				class orchestrator.Class
				actor string
			}{
				{"the person", orchestrator.Person, "owner"},
				{"a session for them", orchestrator.Session, "session:20261208-090000-abcd"},
			} {
				next := mustApply(t, s, who.class, who.actor, now, cancelOp("wi-1", reason))
				w, ok := next.Item("wi-1")
				if !ok {
					t.Fatalf("%s cancelled the item out of the list, and cancelling is not archiving", who.name)
				}
				if w.Phase != orchestrator.PhaseCancelled {
					t.Fatalf("%s cancelling a %s item left it %s", who.name, tc.phase, w.Phase)
				}
				if w.Note != reason {
					t.Errorf("the cancelled item carries the note %q, want the reason %q", w.Note, reason)
				}
				if w.Approved != nil {
					t.Error("the cancelled item still carries an approval, and a finished item with one is a launch a later tick could make")
				}
			}
		})
	}
}

// TestCancelStopsNothingThatIsRunningOrAlreadyOver is the other half of the
// fence: an item a run is in flight for is refused by name — the run is what to
// stop, and `fugaro cancel` stops it — and an item already done or cancelled is
// refused because there is nothing left to stop. Nothing is written either way.
//
// Mutation: let a running item through and the daemon's own outcome for the run
// lands on an item the session cancelled; drop the Done case and a cancelled
// item is cancelled again.
func TestCancelStopsNothingThatIsRunningOrAlreadyOver(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		phase orchestrator.Phase
		says  string
	}{
		{"a running item", orchestrator.PhaseRunning, "fugaro cancel"},
		{"an item in review", orchestrator.PhaseReview, "fugaro cancel"},
		{"a done item", orchestrator.PhaseDone, "already done"},
		{"a cancelled item", orchestrator.PhaseCancelled, "already cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stateWithAnItemAt(t, tc.phase, now)
			before, _ := s.Item("wi-1")
			_, err := applyAs(t, s, orchestrator.Session, "session:20261208-090000-abcd", now,
				cancelOp("wi-1", "stale since 2026-11-14"))
			if !errors.Is(err, orchestrator.ErrInvalid) {
				t.Fatalf("cancelling %s: err = %v, want %v", tc.name, err, orchestrator.ErrInvalid)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("the refusal is %q, and it does not say %q", err, tc.says)
			}
			if after, _ := s.Item("wi-1"); after.Phase != before.Phase || after.Note != before.Note {
				t.Errorf("the refused cancel still wrote: %+v", after)
			}
		})
	}

	// The classes that act with nobody watching are refused, which is what
	// stops an agent's own proposal from becoming a stop: the decision agent
	// proposes and the daemon moves phases through the upsert it already has.
	for _, class := range []orchestrator.Class{orchestrator.DecisionAgent, orchestrator.Daemon} {
		s := stateWithAnItemAt(t, orchestrator.PhaseQueued, now)
		if _, err := applyAs(t, s, class, "orchestrator-a", now, cancelOp("wi-1", "stale")); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
			t.Fatalf("a %s actor stopped a queued item: err = %v, want %v", class, err, orchestrator.ErrActorNotAllowed)
		}
	}

	// An op that names no item there, or carries no reason, is refused before
	// anything is touched: a cancel with no reason is a stop nobody can read.
	// The reason is required the way an archive's outcome is, and no further.
	s := stateWithAnItemAt(t, orchestrator.PhaseQueued, now)
	if _, err := applyAs(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, cancelOp("wi-404", "stale")); !errors.Is(err, orchestrator.ErrNotFound) {
		t.Errorf("cancelling an item that is not there: err = %v, want %v", err, orchestrator.ErrNotFound)
	}
	if _, err := applyAs(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, cancelOp("wi-1", "")); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Errorf("cancelling with no reason: err = %v, want %v", err, orchestrator.ErrInvalid)
	}
}

// TestACancelledItemArchivesWithDependentsFirst is the whole path the owner
// needed: cancelling stops the item where it stands, and the archive that
// already exists takes it out of the work list — after whatever still names it,
// because the fence archivable keeps is not loosened for a cancelled item.
//
// Mutation: make applyCancel drop the item from the list itself and the archive
// op's own rules stop mattering; loosen archivable for cancelled and the
// dependent below is stranded on a reference nothing resolves.
func TestACancelledItemArchivesWithDependentsFirst(t *testing.T) {
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	s := stateWithAQueuedItem(t, now)
	s = mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now,
		upsertOp("wi-2", func(o *orchestrator.WorkItemOp) {
			o.Title = ptr("retire the old node")
			o.Repo = ptr("owner/repo")
			o.Recipe = ptr("standard")
			o.RigorTier = ptr("medium")
			o.Brief = ptr("Once wi-1 has landed, the old node goes.")
			o.DependsOn = &[]string{"wi-1"}
		}))
	s = mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now,
		cancelOp("wi-1", "the plan was dropped"), cancelOp("wi-2", "the plan was dropped"))

	// The dependent is still in the list, so the cancelled item does not leave
	// yet: what names it has to go first.
	_, err := applyAs(t, s, orchestrator.Session, "session:20261208-090000-abcd", now,
		archiveOp("wi-1", "cancelled: the plan was dropped"))
	if !errors.Is(err, orchestrator.ErrInvalid) || !strings.Contains(err.Error(), "wi-2") {
		t.Fatalf("archiving a cancelled item a live dependent still names: err = %v", err)
	}

	s = mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now,
		archiveOp("wi-2", "cancelled: the plan was dropped"))
	s = mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now,
		archiveOp("wi-1", "cancelled: the plan was dropped"))
	if len(s.WorkItems) != 0 {
		t.Fatalf("%d item(s) are left in the work list: %+v", len(s.WorkItems), s.WorkItems)
	}
	if len(s.Archived) != 2 {
		t.Fatalf("the archived list carries %d item(s): %+v", len(s.Archived), s.Archived)
	}
	for _, a := range s.Archived {
		if !strings.Contains(a.Outcome, "the plan was dropped") {
			t.Errorf("%s was archived with %q, and a person reads how the work ended there", a.ID, a.Outcome)
		}
	}
}

// TestAHoldSkipsTheItemAndReleasingItRestoresTheLaunch is the pause: the hold
// is a field of the item's own declaration, so a session sets it and clears it
// through the upsert it already sends, and nothing else about the item moves —
// the phase stays where the loop left it, the spec digest does not move, and
// the approval the person gave still stands. A plan of the daemon's starts
// nothing for a held item, and the very next plan after the release starts the
// work under that same approval.
//
// Mutation: drop the Hold check from nextAttempt and the daemon launches what a
// session paused; digest Hold and the release costs the person a new approval.
func TestAHoldSkipsTheItemAndReleasingItRestoresTheLaunch(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	s := o6Node(t, now, o6Item("wi-1", orchestrator.PhaseQueued, approvedAt))
	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now); len(got) != 1 {
		t.Fatalf("an approved, unheld item plans %d action(s), want one: %+v", len(got), got)
	}
	digest := orchestrator.SpecDigest(s.WorkItems[0])

	held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("wi-1", true))
	if !held.Holds("wi-1") {
		t.Fatal("the session's hold did not land")
	}
	if got := orchestrator.Plan(held, orchestrator.RunView{}, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the plan starts work for an item a session held: %+v", got)
	}
	w := held.WorkItems[0]
	if w.Phase != orchestrator.PhaseQueued {
		t.Errorf("holding moved the phase to %s, and a hold is not a phase", w.Phase)
	}
	if w.Approved == nil {
		t.Fatal("holding dropped the approval, and a hold is not an edit")
	}
	if got := orchestrator.SpecDigest(w); got != digest {
		t.Errorf("holding moved the spec digest to %s, and an approval covers the digest it was given on", got)
	}
	if brief := orchestrator.Summarize(held); !strings.Contains(brief, "held") {
		t.Errorf("the summary does not say the item is held:\n%s", brief)
	}

	released := mustApply(t, held, orchestrator.Person, "owner", now, holdOp("wi-1", false))
	if released.Holds("wi-1") {
		t.Fatal("the release did not clear the hold")
	}
	action := onlyAction(t, orchestrator.Plan(released, orchestrator.RunView{}, o6Caps(), now))
	if action.Kind != orchestrator.ActionLaunch || action.ItemID != "wi-1" {
		t.Fatalf("the release planned %+v, and the launch the approval already covers is what comes back", action)
	}
	if released.WorkItems[0].Approved == nil {
		t.Fatal("the release lost the approval, and releasing a hold needs no new one")
	}
	if brief := orchestrator.Summarize(released); strings.Contains(brief, "held:") {
		t.Errorf("the summary still prints a released item as held:\n%s", brief)
	}
}

// TestAHoldNeverTouchesARunInFlight: a hold stops what would start, and a run
// that is already going is left alone — the recovery that re-issues an attempt
// nothing has reported still plans it, because the alternative is an attempt
// nothing will ever report on.
//
// Mutation: gate the recovery on Hold as well and a held item's run is
// abandoned with its intent open forever.
func TestAHoldNeverTouchesARunInFlight(t *testing.T) {
	now := o6Now()
	approvedAt := now.Add(-time.Hour)
	runID := "20261208-090000-abcd"
	w, it := o6OpenItem("wi-1", runID, approvedAt, now.Add(-time.Hour))
	s := o6Node(t, now, w)
	s.Intents = []orchestrator.Intent{it}
	if got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), now); len(got) != 1 {
		t.Fatalf("an attempt nothing has reported plans %d action(s), want one: %+v", len(got), got)
	}

	held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("wi-1", true))
	if got := orchestrator.Plan(held, orchestrator.RunView{}, o6Caps(), now); len(got) != 1 {
		t.Fatalf("holding an item abandoned the attempt already committed for it: %+v", got)
	}
	if held.WorkItems[0].Phase != orchestrator.PhaseRunning {
		t.Errorf("holding moved a running item to %s, and a hold never touches a run in flight", held.WorkItems[0].Phase)
	}
}

// TestOnlyAPersonOrASessionHoldsAWorkItem is the class side of the pause: it
// is the stop direction, like a cancel, so the daemon and the decision agent
// may carry neither `hold: true` nor `hold: false`. An agent that could clear
// a hold would put back the work the session stopped, and one that could set
// one would stop the plan's own work — the power applyCancel refuses it too.
//
// Mutation: drop the mayActForAPerson check from applyUpsert and the decision
// agent below releases the hold a session placed, so the plan launches work
// the session stopped.
func TestOnlyAPersonOrASessionHoldsAWorkItem(t *testing.T) {
	now := o6Now()
	s := o6Node(t, now, o6Item("wi-1", orchestrator.PhaseQueued, now.Add(-time.Hour)))

	// The item is approved on purpose, and the hold lands before the refusals:
	// under an unapproved item the refusal could come from that rather than
	// from the class, and a fence covered by a second refusal is not covered.
	held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("wi-1", true))
	if !held.Holds("wi-1") {
		t.Fatal("the session's own hold did not land")
	}

	for _, class := range []orchestrator.Class{orchestrator.Daemon, orchestrator.DecisionAgent} {
		for _, hold := range []bool{true, false} {
			if _, err := applyAs(t, held, class, "orchestrator-a", now, holdOp("wi-1", hold)); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
				t.Fatalf("a %s actor set hold=%v: err = %v, want %v", class, hold, err, orchestrator.ErrActorNotAllowed)
			}
		}
		if !held.Holds("wi-1") {
			t.Fatalf("a %s actor's refused hold still cleared the session's: %+v", class, held.WorkItems[0])
		}
	}
	if got := orchestrator.Plan(held, orchestrator.RunView{}, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the plan starts work for an item a refused hold was to release: %+v", got)
	}

	released := mustApply(t, held, orchestrator.Person, "owner", now, holdOp("wi-1", false))
	if released.Holds("wi-1") {
		t.Fatal("the person's release did not clear the hold")
	}
}

// TestAHeldNodeIsTheDocumentTheReleaseBehindWrites is why the pause is a fact
// and not a field of the item. This document is closed: a field added to it is
// a node the release behind refuses (compat_test.go, F35), so an item carrying
// `hold` would make every held node unreadable to a daemon whose image the
// update has not rebuilt and to a member who has not upgraded. The pause
// written as the item's hold fact is a key in a map that release already reads,
// which is why it costs no schema version and no migration.
//
// Mutation: store the hold as a field of WorkItem and the release behind's own
// frozen shape refuses the document below — the four ways the reviewer's
// finding reports.
func TestAHeldNodeIsTheDocumentTheReleaseBehindWrites(t *testing.T) {
	prevState := compileSchema(t, "testdata/prev-release/state.schema.json")
	now := o6Now()
	s := o6Node(t, now, o6Item("wi-1", orchestrator.PhaseQueued, now.Add(-time.Hour)))
	held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("wi-1", true))
	if !held.Holds("wi-1") {
		t.Fatal("the session's hold did not land")
	}
	if held.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("the held node is at schema version %d, want %d, the version this release already wrote", held.SchemaVersion, orchestrator.SchemaVersion)
	}

	raw, err := orchestrator.EncodeState(held)
	if err != nil {
		t.Fatalf("this release refuses the held state it writes: %v", err)
	}
	if err := prevState.Validate(jsonValue(t, raw)); err != nil {
		t.Errorf("the release behind refuses the node a held item is written in: %v", err)
	}

	// The pause is the fact the reader goes by, and the item itself is untouched
	// by it: no field of the twelve the release behind knows carries it.
	doc := document(t, raw)
	facts, ok := doc["facts"].(map[string]any)
	if !ok {
		t.Fatalf("the held node carries no facts map: %v", doc["facts"])
	}
	if _, ok := facts[orchestrator.HoldFactKey("wi-1")]; !ok {
		t.Errorf("the held node carries no %q fact: %v", orchestrator.HoldFactKey("wi-1"), facts)
	}
	item, ok := doc["work_items"].([]any)[0].(map[string]any)
	if !ok {
		t.Fatalf("the held node carries no work item: %v", doc["work_items"])
	}
	if _, ok := item["hold"]; ok {
		t.Error("the item carries a `hold` field, and a field added to this closed document is the node the release behind refuses")
	}

	// And the release behind is not the only reader: this release reads back
	// what it wrote, at the version it wrote it, with no migration to run.
	back, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("the node this release writes is not one it reads: %v", err)
	}
	if !back.Holds("wi-1") {
		t.Fatal("the hold did not survive the write and the read")
	}
	if _, changed := orchestrator.Migrate(back); changed {
		t.Fatal("a node this release wrote is still being migrated, so every start-up would rewrite it")
	}
}

// TestOnlyTheUpsertWritesTheHold: the hold's key is one a reader outside the
// daemon acts on, so the two ops that take a fact by name refuse it for every
// class — a fact_set under that key would pause or unpause an item without
// naming the item it pauses, and without the class fence the upsert keeps.
//
// Mutation: let fact_set through and the decision agent below clears a session's
// hold, so the plan launches work the session stopped.
func TestOnlyTheUpsertWritesTheHold(t *testing.T) {
	now := o6Now()
	key := orchestrator.HoldFactKey("wi-1")
	if key == "" {
		t.Fatal("the hold has no key")
	}
	for _, class := range []orchestrator.Class{orchestrator.Person, orchestrator.Session, orchestrator.Daemon, orchestrator.DecisionAgent} {
		s := o6Node(t, now, o6Item("wi-1", orchestrator.PhaseQueued, now.Add(-time.Hour)))
		held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("wi-1", true))
		for _, op := range []orchestrator.Op{
			{Op: orchestrator.OpFactSet, Fact: &orchestrator.FactOp{Key: key, Value: "released"}},
			{Op: orchestrator.OpFactDelete, Fact: &orchestrator.FactOp{Key: key}},
		} {
			if _, err := applyAs(t, held, class, "orchestrator-a", now, op); !errors.Is(err, orchestrator.ErrInvalid) {
				t.Errorf("a %s actor sent %s under %q: err = %v, want %v", class, op.Op, key, err, orchestrator.ErrInvalid)
			}
		}
		if !held.Holds("wi-1") {
			t.Errorf("a %s actor's refused fact op cleared the session's hold", class)
		}
	}
}

// TestACompactionNeverDropsAHold: the facts map is trimmed to the keys that
// sort first past keptFacts, and a hold is a control rather than history —
// dropping one would start the work a person stopped. The item below is held
// under a key that sorts after every filler, so a trim that did not exempt the
// prefix would drop exactly this one.
//
// Mutation: take the exemption out of retainFacts and the hold is gone from the
// node the compaction wrote, which the plan below then launches.
func TestACompactionNeverDropsAHold(t *testing.T) {
	now := o6Now()
	s := o6Node(t, now, o6Item("zz-1", orchestrator.PhaseQueued, now.Add(-time.Hour)))
	held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("zz-1", true))
	facts := map[string]orchestrator.Fact{}
	for i := 0; i < 40; i++ {
		facts[fmt.Sprintf("a%02d", i)] = orchestrator.Fact{Value: "filler", By: orchestrator.Daemon}
	}
	for k, f := range held.Facts {
		facts[k] = f
	}
	held.Facts = facts
	if len(held.Facts) <= 32 {
		t.Fatalf("the node carries %d facts, and this test needs more than the 32 a trim keeps", len(held.Facts))
	}
	if orchestrator.HoldFactKey("zz-1") <= "a39" {
		t.Fatalf("the hold's key %q does not sort after the fillers, so this test cannot tell the exemption from the trim", orchestrator.HoldFactKey("zz-1"))
	}

	kept := orchestrator.Retain(held, now)
	if !kept.Holds("zz-1") {
		t.Fatalf("the compaction dropped the hold, and the daemon starts what a session paused: %v", kept.Facts)
	}
	if _, ok := kept.Facts["a39"]; ok {
		t.Errorf("the trim kept the fact %q, so nothing was trimmed and this test proves nothing", "a39")
	}
	if got := orchestrator.Plan(kept, orchestrator.RunView{}, o6Caps(), now); len(got) != 0 {
		t.Fatalf("the plan starts work for an item a compaction was to leave held: %+v", got)
	}
}

// TestTheSchemasReadTheCancelOpAndTheHold (G1 at the wire): the two shapes a
// session sends are the ones the published documents describe — the cancel op
// with its id and reason, the hold flag on the upsert — and the shapes that
// mean nothing are refused there as well as in Apply, so a caller that
// validates first is not told to send something the fence then refuses.
//
// Mutation: leave the op out of the schema's oneOf and a validating client
// cannot send a cancel at all; drop the reason's minLength and an empty reason
// is a document the schema reads and Apply refuses.
func TestTheSchemasReadTheCancelOpAndTheHold(t *testing.T) {
	stateSch := compileSchema(t, "../../schemas/orchestrator-state.schema.json")
	patchSch := compileSchema(t, "../../schemas/orchestrator-patch.schema.json")
	validates := func(sch *jsonschema.Schema, raw []byte) error {
		t.Helper()
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(doc)
	}
	patch := func(ops ...any) []byte {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"base_rev": 7, "ops": ops})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	for _, tc := range []struct {
		name string
		raw  []byte
		ok   bool
	}{
		{"a cancel with a reason", patch(map[string]any{"op": "work_item_cancel",
			"cancel": map[string]any{"id": "wi-1", "reason": "stale since 2026-11-14"}}), true},
		{"a cancel with no reason", patch(map[string]any{"op": "work_item_cancel",
			"cancel": map[string]any{"id": "wi-1"}}), false},
		{"a cancel with an empty reason", patch(map[string]any{"op": "work_item_cancel",
			"cancel": map[string]any{"id": "wi-1", "reason": ""}}), false},
		{"a cancel whose id is not a name", patch(map[string]any{"op": "work_item_cancel",
			"cancel": map[string]any{"id": "wi 1", "reason": "stale"}}), false},
		{"a cancel carrying the archive's payload", patch(map[string]any{"op": "work_item_cancel",
			"archive": map[string]any{"id": "wi-1", "outcome": "stale"}}), false},
		{"an upsert holding an item", patch(map[string]any{"op": "work_item_upsert",
			"work_item": map[string]any{"id": "wi-1", "hold": true}}), true},
		{"an upsert releasing one", patch(map[string]any{"op": "work_item_upsert",
			"work_item": map[string]any{"id": "wi-1", "hold": false}}), true},
		{"an upsert whose hold is not a flag", patch(map[string]any{"op": "work_item_upsert",
			"work_item": map[string]any{"id": "wi-1", "hold": "yes"}}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validates(patchSch, tc.raw); (err == nil) != tc.ok {
				t.Errorf("the patch schema reads %s as ok=%v, want %v (err = %v)", tc.name, err == nil, tc.ok, err)
			}
		})
	}

	// The state document carries the hold as a fact and not as a field of the
	// item — the closed shape is what the release behind refuses, and the facts
	// map is what it already reads — so the schema accepts the document a held
	// node is written in, and refuses one that carries the field.
	s := mustDecode(t, readFixture(t), true)
	held := mustApply(t, s, orchestrator.Person, "owner", time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC),
		holdOp(s.WorkItems[0].ID, true))
	raw, err := orchestrator.EncodeState(held)
	if err != nil {
		t.Fatal(err)
	}
	if err := validates(stateSch, raw); err != nil {
		t.Fatalf("a state with a held item is refused: %v", err)
	}
	doc := document(t, raw)
	workItemAt(t, doc, 0)["hold"] = true
	if err := validates(stateSch, remarshal(t, doc)); err == nil {
		t.Error("the state schema reads an item carrying a `hold` field, and the closed shape is what keeps the pause out of the document the release behind refuses")
	}
}

// TestAHeldItemIsNotEscalatedByTheLadder: the hold stops every run the daemon
// would start for the item, and a rung of the ladder is a run — an item a
// person held is left where it stands, ledger and all, until the hold is
// cleared.
//
// Mutation: drop the Holds check from ladderLaunchable and the held item below
// is rebased under the pause.
func TestAHeldItemIsNotEscalatedByTheLadder(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, rebased(now, headA, 1))
	s := stack(t, now, []orchestrator.WorkItem{w}, its)
	read := reading(rigor.POC, 4*time.Hour, headA)

	// The item is one the ladder launches for: a head no rebase has seen, so
	// the unheld cycle below starts one and the held one must not.
	open, launched := ladderHeldTick(t, s, now, o6Caps())
	launched.reads["wi-1"] = read
	if _, err := open.Step(context.Background()); err != nil {
		t.Fatalf("the unheld cycle ended as %v", err)
	}
	if len(launched.launched) != 1 {
		t.Fatalf("the ladder launched %+v for an item a rebase is owed, and this test needs that launch to tell the hold from it", launched.launched)
	}

	held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("wi-1", true))
	tick, l := ladderHeldTick(t, held, now, o6Caps())
	l.reads["wi-1"] = read
	rep, err := tick.Step(context.Background())
	if err != nil {
		t.Fatalf("the held cycle ended as %v", err)
	}
	if len(l.launched) != 0 {
		t.Fatalf("the ladder launched %+v for an item a session held", l.launched)
	}
	if rep.Escalated != 0 {
		t.Fatalf("the held cycle reports %d move(s), and a hold starts nothing", rep.Escalated)
	}
}

// TestAHeldItemIsNotMergedByTheStalledStep: the hold stops the daemon's acts on
// the item, and the stalled step's landing is the one that cannot be taken
// back. A held item whose pull request the rule would land is left as it is,
// and the cycle after the release lands it under the same reading.
//
// Mutation: drop the Holds check from stalledLand and the held item's pull
// request is merged under the pause.
func TestAHeldItemIsNotMergedByTheStalledStep(t *testing.T) {
	now := o6Now()
	w, it := stalledQuietItem(now)
	s := tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it})

	// The same reading lands an unheld item, so the held case below is told
	// apart by the hold and nothing else.
	open := newHarness(t, s, now)
	openSeams := &stalledSeams{read: stalledShipped(42, false)}
	open.tick.Stalled = openSeams.seams()
	if rep := open.step(); len(openSeams.land) != 1 || rep.Stalled != 1 {
		t.Fatalf("the unheld step landed %v and reports %d, and this test needs that landing to tell the hold from it", openSeams.land, rep.Stalled)
	}

	held := mustApply(t, s, orchestrator.Session, "session:20261208-090000-abcd", now, holdOp("wi-1", true))
	h := newHarness(t, held, now)
	seams := &stalledSeams{read: stalledShipped(42, false)}
	h.tick.Stalled = seams.seams()
	rep := h.step()
	if len(seams.land) != 0 {
		t.Fatalf("the stalled step merged %v for an item a session held", seams.land)
	}
	if len(seams.launch) != 0 {
		t.Fatalf("the stalled step started %v for an item a session held", seams.launch)
	}
	if rep.Stalled != 0 {
		t.Fatalf("the held cycle reports %d act(s), and a hold stops every one", rep.Stalled)
	}
}

func cancelOp(id, reason string) orchestrator.Op {
	return orchestrator.Op{Op: orchestrator.OpWorkItemCancel, Cancel: &orchestrator.CancelOp{ID: id, Reason: reason}}
}

func archiveOp(id, outcome string) orchestrator.Op {
	return orchestrator.Op{Op: orchestrator.OpWorkItemArchive, Archive: &orchestrator.ArchiveOp{ID: id, Outcome: outcome}}
}

func holdOp(id string, hold bool) orchestrator.Op {
	return upsertOp(id, func(o *orchestrator.WorkItemOp) { o.Hold = &hold })
}
