package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestStateRefusesAnUnknownField is why the validator is the shape check the
// design leans on. The rules refuse a token writer outright (O2), so a
// document that exists at all was written by the person's own credential,
// which IAM lets past those rules; what keeps a malformed or unknown-to-this-
// release one from being read is the strict decode.
//
// Mutation: drop DisallowUnknownFields from decodeStrict and both cases below
// decode, carrying a field a later release will mean something by.
func TestStateRefusesAnUnknownField(t *testing.T) {
	raw := readFixture(t)
	s, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("the fixture is not a state this release reads: %v", err)
	}
	if len(s.WorkItems) != 2 || s.WorkItems[0].ID != "wi-1" {
		t.Fatalf("the fixture decoded as %d work items, first %q", len(s.WorkItems), s.WorkItems[0].ID)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, map[string]any)
	}{
		{"at the top of the document", func(_ *testing.T, m map[string]any) {
			m["status"] = "running"
		}},
		{"beside a work item's phase", func(t *testing.T, m map[string]any) {
			// The item's phase is not called status: the run record has a
			// status of its own, the daemon folds one into the other, and a
			// name that meant two things would be read as the wrong one
			// (TestWorkItemFieldsAreNotTheRunRecordsFields).
			workItemAt(t, m, 0)["status"] = "running"
		}},
		{"on an intent", func(t *testing.T, m map[string]any) {
			listAt(t, m, "intents")[0].(map[string]any)["attempt"] = 1
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := document(t, raw)
			tc.mutate(t, doc)
			_, err := orchestrator.DecodeState(remarshal(t, doc))
			if !errors.Is(err, orchestrator.ErrInvalid) {
				t.Fatalf("a document with an unknown field decoded: err = %v, want it to be refused as %v", err, orchestrator.ErrInvalid)
			}
			if !strings.Contains(err.Error(), "does not model") {
				t.Fatalf("the refusal does not say the field is unknown: %v", err)
			}
		})
	}
}

// TestOversizeOrMalformedStateIsRefusedClientSide is the other half of the
// same check: a document that is the right shape but the wrong size, or the
// right size and no shape at all, is refused where it is read rather than
// carried into a daemon that would act on it.
//
// Mutation: move any of these bounds (a cap, a pattern, the schema version)
// and the case that names it stops failing.
func TestOversizeOrMalformedStateIsRefusedClientSide(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, map[string]any)
		want   error
	}{
		{"a schema version this release does not read", func(_ *testing.T, m map[string]any) {
			m["schema_version"] = orchestrator.SchemaVersion + 1
		}, orchestrator.ErrSchemaVersion},
		{"a phase that is not one of the seven", func(t *testing.T, m map[string]any) {
			workItemAt(t, m, 0)["phase"] = "shipped"
		}, orchestrator.ErrInvalid},
		{"a repository that is not owner/name", func(t *testing.T, m map[string]any) {
			workItemAt(t, m, 1)["repo"] = "owner"
		}, orchestrator.ErrInvalid},
		{"a brief over its cap", func(t *testing.T, m map[string]any) {
			workItemAt(t, m, 1)["brief"] = strings.Repeat("a", orchestrator.MaxBriefRunes+1)
		}, orchestrator.ErrTooLarge},
		{"a decision that waits on nobody in particular", func(t *testing.T, m map[string]any) {
			listAt(t, m, "decisions")[0].(map[string]any)["waiting_on"] = "anyone"
		}, orchestrator.ErrInvalid},
		{"counters that count more calls this hour than today", func(_ *testing.T, m map[string]any) {
			m["counters"] = map[string]any{"decisions_hour": 5, "decisions_day": 1}
		}, orchestrator.ErrInvalid},
		{"a fact key that is not a name", func(_ *testing.T, m map[string]any) {
			m["facts"].(map[string]any)["a:key"] = map[string]any{"value": "x", "by": "daemon"}
		}, orchestrator.ErrInvalid},
		{"a fact with no value at all", func(_ *testing.T, m map[string]any) {
			// A fact is written with a value and removed without one; empty
			// is neither, and a session that reads a fact which is there and
			// says nothing takes the emptiness for an answer.
			m["facts"].(map[string]any)["empty"] = map[string]any{"value": "", "by": "daemon"}
		}, orchestrator.ErrInvalid},
		{"an archived item with no outcome", func(t *testing.T, m map[string]any) {
			listAt(t, m, "archived")[0].(map[string]any)["outcome"] = ""
		}, orchestrator.ErrInvalid},
		{"an intent id that names no attempt", func(t *testing.T, m map[string]any) {
			listAt(t, m, "intents")[0].(map[string]any)["id"] = "wi-1"
		}, orchestrator.ErrInvalid},
		{"an intent id with something after the attempt", func(t *testing.T, m map[string]any) {
			// "wi-1:1x" is not attempt 1: two ids that read as one attempt
			// would have the count an approval is spent against count it twice.
			listAt(t, m, "intents")[0].(map[string]any)["id"] = "wi-1:1x"
		}, orchestrator.ErrInvalid},
		{"two decisions with one id", func(t *testing.T, m map[string]any) {
			// A decision is found by id, and finding is resolving, reading
			// and counting: a second one under the same id is a question
			// nobody can close and a call counted twice.
			ds := listAt(t, m, "decisions")
			m["decisions"] = append(ds, ds[0])
		}, orchestrator.ErrInvalid},
		{"two intents with one id", func(t *testing.T, m map[string]any) {
			// An intent's id is the item and the attempt, unique for the
			// item's whole life: two of them would double-count the
			// allowance and leave one attempt's outcome nowhere to land.
			its := listAt(t, m, "intents")
			m["intents"] = append(its, its[0])
		}, orchestrator.ErrInvalid},
		{"an item with a standing approval and a spent one", func(t *testing.T, m map[string]any) {
			// The marker names the approval a retry spent, and spending it
			// clears the approval in the same write, so both at once is a
			// document that says the item has an allowance and has none.
			workItemAt(t, m, 0)["spent_approval_at"] = "2026-11-07T08:00:00Z"
		}, orchestrator.ErrInvalid},
		{"a document over the size target with every field inside its cap", func(t *testing.T, m map[string]any) {
			// Nothing here breaks a cap of its own: sixty-four facts of the
			// longest value a fact may carry and a work list of the longest
			// briefs an item may carry are a document of forty-odd kilobytes,
			// and the target is what says no.
			facts := map[string]any{}
			for i := range orchestrator.MaxFacts {
				facts[factKey(i)] = map[string]any{
					"value": strings.Repeat("a", orchestrator.MaxFactValueRunes),
					"by":    "daemon",
				}
			}
			m["facts"] = facts
			template := listAt(t, m, "work_items")[1].(map[string]any)
			items := listAt(t, m, "work_items")
			for i := range 24 {
				it := map[string]any{}
				for k, v := range template {
					it[k] = v
				}
				it["id"] = fmt.Sprintf("wi-pad-%02d", i)
				it["brief"] = strings.Repeat("a", orchestrator.MaxBriefRunes)
				it["depends_on"] = []any{}
				items = append(items, it)
			}
			m["work_items"] = items
		}, orchestrator.ErrTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := document(t, readFixture(t))
			tc.mutate(t, doc)
			_, err := orchestrator.DecodeState(remarshal(t, doc))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestTheStateFenceSitsAtThirtyTwoKilobytes is the target's own number, raised
// from 16 KiB to 32 KiB because the project's node reached 16142 of the 16384
// bytes and every launch was refused: a document between the two is one this
// release validates and saves, one byte past 32 KiB is still refused, and a
// compaction still brings an over-target node under the room the loop keeps —
// CompactTarget, three quarters of the target.
//
// Mutation: put MaxStateBytes back to 16 << 10 and the state saved below is
// refused where it is saved.
func TestTheStateFenceSitsAtThirtyTwoKilobytes(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)

	// The document the old target refused and this one takes: 20 KiB, which is
	// over the 16 KiB this release shipped and under the 32 KiB it ships now.
	under := paddedTo(t, mustDecode(t, readFixture(t), true), 20<<10)
	if orchestrator.OverCap(under) {
		t.Fatalf("the state is %d bytes, over the %d target: this case is about one under it", stateBytes(t, under), orchestrator.MaxStateBytes)
	}
	if err := orchestrator.ValidateState(under); err != nil {
		t.Fatalf("a state of %d bytes did not validate: %v", stateBytes(t, under), err)
	}
	f := gcpfake.NewRTDB(t)
	node := mustNode(t, rtdbClient(t, f), nil)
	_, etag, err := node.Load(ctx)
	if err != nil {
		t.Fatalf("reading the empty node: %v", err)
	}
	if err := node.Save(ctx, under, etag); err != nil {
		t.Fatalf("saving a state of %d bytes: %v", stateBytes(t, under), err)
	}
	back, _, err := node.Load(ctx)
	if err != nil {
		t.Fatalf("reading the saved state back: %v", err)
	}
	if got, want := stateBytes(t, back), stateBytes(t, under); got != want {
		t.Fatalf("the node reads back at %d bytes, want the %d it was saved with", got, want)
	}

	// One byte past the target is a document this release still refuses, at
	// the validator and at the node's own write alike.
	over := paddedTo(t, mustDecode(t, readFixture(t), true), orchestrator.MaxStateBytes+1)
	if got := stateBytes(t, over); got != orchestrator.MaxStateBytes+1 {
		t.Fatalf("the state built to sit one byte past the target is %d bytes, want %d", got, orchestrator.MaxStateBytes+1)
	}
	if err := orchestrator.ValidateState(over); !errors.Is(err, orchestrator.ErrTooLarge) {
		t.Fatalf("a state of %d bytes validated as %v, want %v", stateBytes(t, over), err, orchestrator.ErrTooLarge)
	}
	if err := node.Save(ctx, over, etag); !errors.Is(err, orchestrator.ErrTooLarge) {
		t.Fatalf("saving a state of %d bytes ended as %v, want %v", stateBytes(t, over), err, orchestrator.ErrTooLarge)
	}

	// And the compaction the loop's own cycle runs still lands an over-target
	// node under the room it keeps for the next tick's writes.
	compacted, rep := orchestrator.Compact(lapsedWorkspaceState(t, now, 100), now)
	if !rep.Reached || orchestrator.OverCap(compacted) {
		t.Fatalf("the compaction of an over-target node ended as %+v, %d bytes", rep, stateBytes(t, compacted))
	}
	if got := stateBytes(t, compacted); got > orchestrator.CompactTarget {
		t.Fatalf("the compacted node is %d bytes, over the %d compact target", got, orchestrator.CompactTarget)
	}
}

// TestStrictDecodeReadsOneValueAndNoMore is the other half of the strict
// decode: `DisallowUnknownFields` refuses a field a release does not model
// *inside* the value it parsed, and a decoder stops at the end of the first
// value — so `{...}{...}`, or a token after the document, is read as the
// document the validator checked while the rest of the bytes, which are what
// the node really carries and what the next reader sees, go unexamined.
//
// Mutation: drop the end-of-input check from decodeStrict and every case
// below decodes.
func TestStrictDecodeReadsOneValueAndNoMore(t *testing.T) {
	state := readFixture(t)
	patch := []byte(`{"base_rev":7,"ops":[{"op":"goal_set","goal":{"goal":"x"}}]}`)
	after := func(raw []byte, more string) []byte {
		return append(append([]byte{}, raw...), more...)
	}
	for _, tc := range []struct {
		name   string
		raw    []byte
		decode func([]byte) error
	}{
		{"a state and a second document after it", after(state, string(state)), decodeStateErr},
		{"a state and a token after it", after(state, " 1"), decodeStateErr},
		{"a patch and a second document after it", after(patch, string(patch)), decodePatchErr},
		{"a patch and a token after it", after(patch, "\ntrue"), decodePatchErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.decode(tc.raw); !errors.Is(err, orchestrator.ErrInvalid) {
				t.Fatalf("err = %v, want %v", err, orchestrator.ErrInvalid)
			}
		})
	}

	// Whitespace after the value is not a second value, so a document with a
	// trailing newline — which is what a file, or an editor, leaves — is read.
	if _, err := orchestrator.DecodeState(append(append([]byte{}, state...), '\n')); err != nil {
		t.Fatalf("a state with a trailing newline did not decode: %v", err)
	}
}

// TestMigrateFromThePreviousSchemaVersion is what makes `fugaro update` the
// whole upgrade (G11): a node written by the release before this one is raised
// to this schema's version as it is read, so a daemon that starts after an
// update reads the state that is already there. A document from a release
// *after* this one is left alone and the decode refuses it, which is the
// direction that must stop rather than guess.
//
// Mutation: drop the Migrate call from DecodeState and the version-0 document
// below is refused as a schema version this release does not read.
func TestMigrateFromThePreviousSchemaVersion(t *testing.T) {
	current, err := orchestrator.DecodeState(readFixture(t))
	if err != nil {
		t.Fatalf("the fixture is not a state this release reads: %v", err)
	}
	doc := document(t, readFixture(t))
	if doc["schema_version"] == 0 {
		t.Fatal("the fixture does not carry a schema version to step back from")
	}
	doc["schema_version"] = 0
	previous := remarshal(t, doc)

	raised, changed := orchestrator.Migrate(mustDecode(t, previous, false))
	if !changed {
		t.Fatal("Migrate left a document from the previous schema version where it was")
	}
	if raised.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("Migrate raised the version to %d, want %d", raised.SchemaVersion, orchestrator.SchemaVersion)
	}
	if raised.Rev != current.Rev || len(raised.WorkItems) != len(current.WorkItems) {
		t.Fatalf("Migrate changed more than the version: rev %d -> %d, %d items -> %d",
			current.Rev, raised.Rev, len(current.WorkItems), len(raised.WorkItems))
	}
	if got, want := orchestrator.SpecDigest(raised.WorkItems[0]), orchestrator.SpecDigest(current.WorkItems[0]); got != want {
		t.Fatalf("the migrated item digests to %s and the one it came from to %s", got, want)
	}

	decoded, err := orchestrator.DecodeState(previous)
	if err != nil {
		t.Fatalf("a document from the previous schema version did not decode: %v", err)
	}
	if decoded.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Fatalf("the decoded document says version %d, want %d", decoded.SchemaVersion, orchestrator.HeldSchemaVersion)
	}

	// A version that is not a version is left where it is rather than stamped
	// forward: the validator is what refuses it, and it is a number this
	// release has no step for.
	negative := current
	negative.SchemaVersion = -1
	if again, changed := orchestrator.Migrate(negative); changed || again.SchemaVersion != -1 {
		t.Fatalf("Migrate raised a version that is not one: changed = %v, version = %d", changed, again.SchemaVersion)
	}

	future := current
	future.SchemaVersion = orchestrator.SchemaVersion + 1
	if again, changed := orchestrator.Migrate(future); changed || again.SchemaVersion != future.SchemaVersion {
		t.Fatalf("Migrate touched a document from a later release: changed = %v, version = %d", changed, again.SchemaVersion)
	}
	rawFuture, err := json.Marshal(future)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orchestrator.DecodeState(rawFuture); !errors.Is(err, orchestrator.ErrSchemaVersion) {
		t.Fatalf("a document from a later release decoded: err = %v, want %v", err, orchestrator.ErrSchemaVersion)
	}
}

// TestStateV2ApprovalStillLaunches is what a schema bump owes the work already
// in a node (the HARD RULE: `fugaro update` is the whole upgrade, and it is
// safe while runs are in flight). `spec` is digested, so the walk this release
// runs answers something else for an item than the walk of the release that
// wrote version 2 did — and a standing approval whose digest is no longer the
// item's is an approval the launcher refuses, an intent recovery abandons as an
// edited spec, and a ladder with nothing to stand on. A person who approved
// work would come back from an update to work that never starts.
//
// The fix is the migration: a version 2 node's stored digests are rewritten to
// the ones this release computes, and only where they were what the old walk
// answered for that item. The control at the end is the same document read
// without the migration, which is what makes this test measure the step rather
// than the digest.
//
// Mutation: drop redigestV2 from Migrate's 2 -> 3 step and the first two plans
// below read the control's answer — the item is abandoned rather than re-issued
// or launched.
func TestStateV2ApprovalStillLaunches(t *testing.T) {
	// What version 2's walk stored for this fixture's item, which is the value
	// a node written before `spec` existed really carries.
	const digestV2 = orchestrator.Digest("sha256:54c955b7e8d5f1cd02c485fdf7678deb469bc171b6694aa2170e44a0adbd5471")

	// The fixture as a version 2 document: the version, and the digest both the
	// approval and the intent under it carry. Nothing else about it is older —
	// the item itself is the one these digests were computed for.
	version2 := func(t *testing.T, mutate func(map[string]any)) []byte {
		t.Helper()
		doc := document(t, readFixture(t))
		doc["schema_version"] = 2
		workItemAt(t, doc, 0)["approved"].(map[string]any)["spec_digest"] = string(digestV2)
		listAt(t, doc, "intents")[0].(map[string]any)["spec_digest"] = string(digestV2)
		if mutate != nil {
			mutate(doc)
		}
		return remarshal(t, doc)
	}
	planOne := func(t *testing.T, s orchestrator.State) orchestrator.Action {
		t.Helper()
		got := orchestrator.Plan(s, orchestrator.RunView{}, o6Caps(), o6Now())
		if len(got) != 1 {
			t.Fatalf("the plan carries %d action(s), want one: %+v", len(got), got)
		}
		return got[0]
	}
	readsAsTheItem := func(t *testing.T, s orchestrator.State) {
		t.Helper()
		item, ok := s.Item("wi-1")
		if !ok {
			t.Fatal("the migrated node carries no wi-1")
		}
		digest := orchestrator.SpecDigest(item)
		if item.Approved == nil || item.Approved.SpecDigest != digest {
			t.Fatalf("the approval carries %+v, and the item digests to %s", item.Approved, digest)
		}
		for _, it := range s.Intents {
			if it.SpecDigest != digest {
				t.Errorf("the intent %q carries %s and the item digests to %s", it.ID, it.SpecDigest, digest)
			}
		}
	}

	// The fixture's own shape: an item running with the attempt committed under
	// its approval, so what the plan carries is that attempt re-issued. Both
	// digests have to move together, or recovery reads the pair as a spec edited
	// since the attempt was committed and abandons it.
	previous := version2(t, nil)
	migrated, err := orchestrator.DecodeState(previous)
	if err != nil {
		t.Fatalf("a version 2 node did not decode: %v", err)
	}
	if migrated.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Fatalf("the node came back at schema version %d, want %d", migrated.SchemaVersion, orchestrator.HeldSchemaVersion)
	}
	readsAsTheItem(t, migrated)
	if a := planOne(t, migrated); a.Kind != orchestrator.ActionReissue {
		t.Fatalf("the migrated approval plans %q, want the re-issue of the attempt it covers", a.Kind)
	}

	// An item approved and never started: the plan has to be its first attempt,
	// which is the launch a person's update would otherwise have cost them.
	launchable, err := orchestrator.DecodeState(version2(t, func(doc map[string]any) {
		workItemAt(t, doc, 0)["phase"] = "queued"
		doc["intents"] = []any{}
	}))
	if err != nil {
		t.Fatalf("a version 2 node with no attempt did not decode: %v", err)
	}
	readsAsTheItem(t, launchable)
	if a := planOne(t, launchable); a.Kind != orchestrator.ActionLaunch {
		t.Fatalf("the migrated approval plans %q, want the first attempt", a.Kind)
	}

	// The control: the same bytes read as they are, which is the node a release
	// that stamped the version without migrating would plan over.
	if a := planOne(t, mustDecode(t, previous, false)); a.Kind != orchestrator.ActionAbandon {
		t.Fatalf("an unmigrated node plans %q, and it is the abandonment the migration exists to prevent", a.Kind)
	}

	// And the step is exact: a digest that was never this item's is left where
	// it is. Rewriting it would be this release handing the launcher an
	// approval of a spec nobody read, which is the one thing an approval may
	// not become — so an item whose approval was replaced and whose intent
	// lagged behind stays refused rather than being blessed.
	elsewhere := version2(t, func(doc map[string]any) {
		workItemAt(t, doc, 0)["approved"].(map[string]any)["spec_digest"] =
			string(orchestrator.SpecDigest(orchestrator.WorkItem{ID: "another-spec"}))
	})
	foreign, err := orchestrator.DecodeState(elsewhere)
	if err != nil {
		t.Fatalf("a version 2 node carrying another spec's digest did not decode: %v", err)
	}
	item, ok := foreign.Item("wi-1")
	if !ok || item.Approved == nil || item.Approved.SpecDigest == orchestrator.SpecDigest(item) {
		t.Fatalf("the migration blessed an approval of a spec nobody read: %+v", item.Approved)
	}
	for _, a := range orchestrator.Plan(foreign, orchestrator.RunView{}, o6Caps(), o6Now()) {
		if a.Kind != orchestrator.ActionAbandon {
			t.Fatalf("the plan carries %+v over an approval that is not the item's", a)
		}
	}
}

// TestSpentApprovalAtIsBookkeepingAndSurvivesMigrate pins the one field whose
// loss would be expensive out of proportion to its size. SpentApprovalAt is
// what says the retry an approval covered is spent; it moves no digest, since
// it is not part of the spec, and it must survive the raise from the previous
// schema version, or an update would hand a spent approval back to the daemon
// as an unspent one.
//
// Mutation: put spent_approval_at in the digested set and the approve test's
// digest check fails; drop it in Migrate and the round-trip below fails.
func TestSpentApprovalAtIsBookkeepingAndSurvivesMigrate(t *testing.T) {
	s := mustDecode(t, readFixture(t), true)
	spent := time.Date(2026, 11, 7, 6, 0, 0, 0, time.UTC)
	s.WorkItems[0].Approved = nil
	s.WorkItems[0].SpentApprovalAt = &spent
	s.Intents[0].ApprovalAt = spent

	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatalf("the state with a spent approval does not encode: %v", err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("the state with a spent approval does not decode: %v", err)
	}
	if back.WorkItems[0].SpentApprovalAt == nil || !back.WorkItems[0].SpentApprovalAt.Equal(spent) {
		t.Fatalf("the spent approval marker came back as %v", back.WorkItems[0].SpentApprovalAt)
	}

	previous := bytes.Replace(raw, []byte(fmt.Sprintf(`"schema_version":%d`, orchestrator.SchemaVersion)), []byte(`"schema_version":0`), 1)
	raised, err := orchestrator.DecodeState(previous)
	if err != nil {
		t.Fatalf("a document from the previous schema version carrying a spent approval did not decode: %v", err)
	}
	if raised.WorkItems[0].SpentApprovalAt == nil {
		t.Fatal("raising the schema version dropped the spent approval marker")
	}
}

// TestAllowedPhaseTransitions is the phase table, both as a function and
// through Apply: a caller cannot move an item by writing a phase the table
// does not name, because the upsert refuses it rather than storing it.
//
// The retry's own path is here too: failed and blocked go back to queued,
// which is the way a person's new approval re-opens an item.
//
// Mutation: widen any row (say done -> queued) and the transition assertion
// fails; drop the CanMoveTo call from applyUpsert and the Apply case after the
// table does.
func TestAllowedPhaseTransitions(t *testing.T) {
	allowed := map[orchestrator.Phase][]orchestrator.Phase{
		orchestrator.PhaseQueued:    {orchestrator.PhaseRunning, orchestrator.PhaseFailed, orchestrator.PhaseBlocked, orchestrator.PhaseCancelled},
		orchestrator.PhaseRunning:   {orchestrator.PhaseReview, orchestrator.PhaseDone, orchestrator.PhaseFailed, orchestrator.PhaseBlocked, orchestrator.PhaseCancelled},
		orchestrator.PhaseReview:    {orchestrator.PhaseDone, orchestrator.PhaseFailed, orchestrator.PhaseBlocked, orchestrator.PhaseCancelled},
		orchestrator.PhaseDone:      {},
		orchestrator.PhaseFailed:    {orchestrator.PhaseQueued, orchestrator.PhaseCancelled},
		orchestrator.PhaseBlocked:   {orchestrator.PhaseQueued, orchestrator.PhaseCancelled},
		orchestrator.PhaseCancelled: {},
	}
	for _, from := range orchestrator.Phases {
		for _, to := range orchestrator.Phases {
			// A phase may always move to itself: a tick that rewrites what it
			// already recorded changes nothing.
			want := from == to || slices.Contains(allowed[from], to)
			if got := from.CanMoveTo(to); got != want {
				t.Errorf("%s -> %s: CanMoveTo = %v, want %v", from, to, got, want)
			}
		}
	}

	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	s := stateWithAQueuedItem(t, now)
	running, done, queued := orchestrator.PhaseRunning, orchestrator.PhaseDone, orchestrator.PhaseQueued
	runID := "20261107-090000-abcd"

	atRunning := mustApply(t, s, orchestrator.Daemon, "orchestrator-a", now, phaseOp("wi-1", &running, &runID))
	atDone := mustApply(t, atRunning, orchestrator.Daemon, "orchestrator-a", now, phaseOp("wi-1", &done, nil))
	if _, err := applyAs(t, atDone, orchestrator.Daemon, "orchestrator-a", now, phaseOp("wi-1", &queued, nil)); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Fatalf("a done item went back to the queue: err = %v, want %v", err, orchestrator.ErrInvalid)
	}
	if _, err := applyAs(t, s, orchestrator.Daemon, "orchestrator-a", now, phaseOp("wi-1", &done, nil)); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Fatalf("a queued item skipped straight to done: err = %v, want %v", err, orchestrator.ErrInvalid)
	}
}

// TestWorkItemFieldsAreNotTheRunRecordsFields pins the naming rule the phase's
// name comes from. The daemon folds a run record into a work item, a person
// reads both, and the console draws figures from both: a field shared between
// them has to mean the same thing in both, or a figure is read out of the
// wrong document with no error anywhere.
//
// It is reflection rather than a copied list, so a field added to either
// struct lands in the comparison without anyone remembering it.
//
// Mutation: rename the item's phase to status and the shared set grows by one.
func TestWorkItemFieldsAreNotTheRunRecordsFields(t *testing.T) {
	item := jsonNames(reflect.TypeOf(orchestrator.WorkItem{}))
	record := jsonNames(reflect.TypeOf(runstore.Record{}))

	// The three shared names mean the same thing on both sides: the repository
	// the work is in, the recipe it is carried out with, and the run doing it.
	// Nothing else may.
	if shared := intersect(item, record); !slices.Equal(shared, []string{"recipe", "repo", "run_id"}) {
		t.Fatalf("a work item and a run record share %v, want [recipe repo run_id]", shared)
	}
	if got := intersect(jsonNames(reflect.TypeOf(orchestrator.State{})), record); len(got) != 0 {
		t.Fatalf("the state document and the run record share %v, and neither name means the same in both", got)
	}
	if slices.Contains(item, "status") {
		t.Fatal("a work item carries a status: the run record's status is a different thing and the item's phase has its own name")
	}
}

// TestSchemasMatchTheStructs keeps the two documents the wire format is
// described by honest. Nothing generates them from the structs, and a console
// or a doc reader that trusts the schema would be wrong in a way nothing else
// catches: a field that is written and not declared, a field declared but
// never written, a required list that does not match what the encoder omits.
//
// The patch schema's op branches are checked against the op vocabulary too,
// because one shape cannot carry two payloads and the schema is the only place
// that says so to a reader who is not the Go compiler.
//
// Mutation: add a field to WorkItem and not to the schema, or mark the item's
// attempts optional in the schema, and this fails.
func TestSchemasMatchTheStructs(t *testing.T) {
	for _, tc := range []struct {
		file  string
		root  reflect.Type
		defs  map[string]reflect.Type
		extra []string
	}{
		{
			file: "orchestrator-state.schema.json",
			root: reflect.TypeOf(orchestrator.State{}),
			defs: map[string]reflect.Type{
				"work_item":  reflect.TypeOf(orchestrator.WorkItem{}),
				"escalation": reflect.TypeOf(orchestrator.Escalation{}),
				"transition": reflect.TypeOf(orchestrator.Transition{}),
				"approval":   reflect.TypeOf(orchestrator.Approval{}),
				"decision":   reflect.TypeOf(orchestrator.Decision{}),
				"fact":       reflect.TypeOf(orchestrator.Fact{}),
				"archived":   reflect.TypeOf(orchestrator.Archived{}),
				"intent":     reflect.TypeOf(orchestrator.Intent{}),
				"counters":   reflect.TypeOf(orchestrator.Counters{}),
			},
		},
		{
			file:  "orchestrator-patch.schema.json",
			root:  reflect.TypeOf(orchestrator.Patch{}),
			extra: []string{"op"},
			defs: map[string]reflect.Type{
				"work_item_op":      reflect.TypeOf(orchestrator.WorkItemOp{}),
				"escalation":        reflect.TypeOf(orchestrator.Escalation{}),
				"transition":        reflect.TypeOf(orchestrator.Transition{}),
				"intent_op":         reflect.TypeOf(orchestrator.IntentOp{}),
				"approve_op":        reflect.TypeOf(orchestrator.ApproveOp{}),
				"plan_approve_op":   reflect.TypeOf(orchestrator.PlanApproveOp{}),
				"plan_approve_item": reflect.TypeOf(orchestrator.PlanApproveItem{}),
				"land_op":           reflect.TypeOf(orchestrator.LandOp{}),
				"inherit_op":        reflect.TypeOf(orchestrator.InheritOp{}),
				"cancel_op":         reflect.TypeOf(orchestrator.CancelOp{}),
				"archive_op":        reflect.TypeOf(orchestrator.ArchiveOp{}),
				"decision_op":       reflect.TypeOf(orchestrator.DecisionOp{}),
				"resolve_op":        reflect.TypeOf(orchestrator.ResolveOp{}),
				"fact_op":           reflect.TypeOf(orchestrator.FactOp{}),
				"goal_op":           reflect.TypeOf(orchestrator.GoalOp{}),
			},
		},
	} {
		t.Run(tc.file, func(t *testing.T) {
			doc := schemaDocument(t, "../../schemas/"+tc.file)
			sch := compileSchema(t, "../../schemas/"+tc.file)
			checkSchemaObject(t, tc.file, doc, tc.root)
			if tc.file == "orchestrator-state.schema.json" {
				checkFreshStateMatchesTheSchema(t, sch)
			}
			if tc.file == "orchestrator-patch.schema.json" {
				// The op cap is published in the schema and enforced in
				// ValidatePatch: a patch this release refuses is one its own
				// schema reads, and the two drifting apart is how a caller
				// that validates first is told to send something that is then
				// refused.
				ops := doc["properties"].(map[string]any)["ops"].(map[string]any)
				if got := ops["maxItems"]; got != float64(orchestrator.MaxOps) {
					t.Fatalf("the schema bounds a patch at %v ops, and this release at %d", got, orchestrator.MaxOps)
				}
			}
			defs := doc["$defs"].(map[string]any)
			if len(defs) != len(tc.defs)+len(tc.extra) {
				t.Fatalf("the schema has %d definitions, and this release names %d structs and %v among its shapes", len(defs), len(tc.defs), tc.extra)
			}
			for name, typ := range tc.defs {
				def, ok := defs[name].(map[string]any)
				if !ok {
					t.Fatalf("the schema has no definitions.%s", name)
				}
				if props, _ := def["properties"].(map[string]any); typ == reflect.TypeFor[orchestrator.WorkItemOp]() {
					// The CLI's own: it replaces brief_file before the patch is decoded.
					if _, ok := props["brief_file"]; !ok {
						t.Errorf("%s does not describe brief_file", tc.file)
					}
					delete(props, "brief_file")
				}
				checkSchemaObject(t, tc.file+" $defs."+name, def, typ)
			}
			for _, name := range tc.extra {
				if _, ok := defs[name]; !ok {
					t.Fatalf("%s has no definitions.%s", tc.file, name)
				}
			}
			if op, ok := defs["op"].(map[string]any); ok {
				checkSchemaOps(t, tc.file, op)
			}
		})
	}
}

// checkFreshStateMatchesTheSchema is the writer's half of the contract the
// schema describes: a state this release writes is a document the schema
// accepts. The fresh node is where it is not obvious — a Go caller builds one
// with slices and maps nobody has appended to yet, a nil one marshals as
// null, and null is neither an array nor an object, so a schema that is only
// checked against what is already there would describe a document the first
// write of a new node does not produce.
func checkFreshStateMatchesTheSchema(t *testing.T, sch *jsonschema.Schema) {
	t.Helper()
	fresh := orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		AgentID:       "orchestrator-a",
		Role:          orchestrator.RoleOrchestrator,
		Goal:          "keep the repository's pull requests moving without a person watching",
		WorkItems:     []orchestrator.WorkItem{workItemOf("wi-1")},
	}
	raw, err := orchestrator.EncodeState(fresh)
	if err != nil {
		t.Fatalf("a fresh state is not one this release writes: %v", err)
	}
	if bytes.Contains(raw, []byte("null")) {
		t.Fatalf("a fresh state carries null where the schema declares an array or an object: %s", raw)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(doc); err != nil {
		t.Fatalf("a fresh state is not a document the schema accepts: %v", err)
	}

	// And the direction the other way, for the one invariant the schema states
	// as well as the validator: a consumer that checks the schema before it
	// reads is not told an item with a standing approval and a spent one — a
	// document this release never writes — is fine.
	carried := document(t, readFixture(t))
	workItemAt(t, carried, 0)["spent_approval_at"] = "2026-11-07T08:00:00Z"
	paired, err := jsonschema.UnmarshalJSON(bytes.NewReader(remarshal(t, carried)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(paired); err == nil {
		t.Fatal("the schema accepts an item that carries a standing approval and a spent one at once")
	}
}

// TestWorkItemSpecRoundTrip is the spec field's whole life: the name a
// session wrote in the patch is what comes back out of the document, and it
// is digested like every other declarative field, so what a person approved
// and what the label says cannot drift apart. An item with none is the item
// it was: the field is optional, the encoder writes no `spec` for it, and
// nothing about such an item changes (T8).
//
// Mutation: leave `spec` out of the digested fields (put it on
// bookkeepingFields) and the two digests below stop differing, so a spec
// edited under a standing approval would launch the work the person never saw.
func TestWorkItemSpecRoundTrip(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	s := stateWithAQueuedItem(t, now)
	s.WorkItems[0].Spec = "forge-labels"

	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatalf("a state carrying a spec is not one this release writes: %v", err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("a state this release wrote is not one it reads: %v", err)
	}
	if got := back.WorkItems[0].Spec; got != "forge-labels" {
		t.Fatalf("the spec came back as %q, want %q", got, "forge-labels")
	}
	if got, want := orchestrator.SpecDigest(back.WorkItems[0]), orchestrator.SpecDigest(s.WorkItems[0]); got != want {
		t.Fatalf("the spec does not survive the wire with the digest it had: %s, want %s", got, want)
	}

	// The digest covers it: another spec is another spec, which is what makes
	// an edit to it revoke a standing approval like any other declaration.
	other := s.WorkItems[0]
	other.Spec = "outer-loop-escalation"
	if orchestrator.SpecDigest(other) == orchestrator.SpecDigest(s.WorkItems[0]) {
		t.Fatal("changing the spec left the digest alone, and the approval binds the digest")
	}

	// No spec, no field: an item without one is written exactly as this
	// release wrote it before the field existed.
	s.WorkItems[0].Spec = ""
	raw, err = orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"spec":`)) {
		t.Fatalf("an item with no spec carries the field:\n%s", raw)
	}
	if err := orchestrator.ValidateState(s); err != nil {
		t.Fatalf("an item with no spec is not a state this release reads: %v", err)
	}
}

// TestStateSchemasAcceptSpec is the reader's half of the field the writer
// adds: both documents describe it and neither bumps its version, because a
// field this release writes and the schema does not describe is a document a
// consumer that validates before it reads would refuse.
//
// The two schemas differ in one place on purpose: a patch may write the name
// in either case and the upsert folds it, while a document stores the folded
// one and nothing else, so an upper-case name is a patch this release takes and
// a state it refuses. The remaining cases land on the Go check's own boundary —
// 44 characters is a name, 45 is not — so the patterns and the checks
// ValidateState applies cannot drift apart silently.
//
// Mutation: drop `spec` from either schema and the property is refused in both
// documents whatever its name; widen a pattern and a name the daemon refuses
// (or a 45-character one) is a document the schema calls good.
func TestStateSchemasAcceptSpec(t *testing.T) {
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

	for _, tc := range []struct {
		name             string
		spec             string
		stateOK, patchOK bool
	}{
		{"a plan folder", "forge-labels", true, true},
		{"a name at the 44-character bound", strings.Repeat("a", 44), true, true},
		{"a name in either case", "Forge-Labels", false, true},
		{"a name one past it", strings.Repeat("a", 45), false, false},
		{"a path under docs", "docs/forge-labels", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			carried := document(t, readFixture(t))
			workItemAt(t, carried, 0)["spec"] = tc.spec
			if err := validates(stateSch, remarshal(t, carried)); (err == nil) != tc.stateOK {
				t.Errorf("the state schema reads the spec %q as ok=%v, want %v (err = %v)", tc.spec, err == nil, tc.stateOK, err)
			}

			patch, err := json.Marshal(map[string]any{
				"base_rev": 7,
				"ops": []any{map[string]any{
					"op":        "work_item_upsert",
					"work_item": map[string]any{"id": "wi-1", "spec": tc.spec},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := validates(patchSch, patch); (err == nil) != tc.patchOK {
				t.Errorf("the patch schema reads the spec %q as ok=%v, want %v (err = %v)", tc.spec, err == nil, tc.patchOK, err)
			}
		})
	}

	// Optional on both sides: the fixture, which carries none, and an upsert
	// that carries none are documents this release reads and writes.
	if err := validates(stateSch, readFixture(t)); err != nil {
		t.Fatalf("the state schema refuses an item with no spec: %v", err)
	}
	plain, err := json.Marshal(map[string]any{
		"base_rev": 7,
		"ops": []any{map[string]any{
			"op":        "work_item_upsert",
			"work_item": map[string]any{"id": "wi-1"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := validates(patchSch, plain); err != nil {
		t.Fatalf("the patch schema refuses an upsert that carries no spec: %v", err)
	}
}

// TestStateSchemasAcceptItemRefs is the reader's half of what depends_on
// gained (D3208): both documents describe a `<orchestrator>/<item>` reference
// and neither bumps its version, because a state this release writes and the
// schema refuses is a document a consumer that validates before it reads would
// refuse — which is what the bare-id pattern alone does to a reference.
//
// Every case is asked of both readers, the schema's pattern and the rule
// ValidateState applies (validate.go's depRef), and the test fails naming the
// side that drifted. The bare-id cases are ones the document really carries:
// the validator resolves a bare name in the node, so a case about the shape of
// one must not be refused for naming nothing.
//
// Mutation: put either pattern back to the bare-id shape and the reference
// cases fail on the schema's side; widen it to something that admits a space
// and the refused ones do.
func TestStateSchemasAcceptItemRefs(t *testing.T) {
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

	for _, tc := range []struct {
		name string
		dep  string
		ok   bool
	}{
		{"a work item id of the document", "wi-1", true},
		{"a reference to another orchestrator's item", "beta/wi-9", true},
		{"a reference whose item half is a plan task", "beta/demo/C", true},
		{"a reference to a named orchestrator", "fugaro~beta/wi-9", true},
		{"an orchestrator half in upper case", "Beta/wi-9", false},
		{"a reference that names no item", "beta/", false},
		{"an item half that is neither an id nor a plan task", "beta/wi 9", false},
		{"an orchestrator half that is an item id", "wi-9/", false},
		{"an orchestrator half one past its bound", strings.Repeat("a", 41) + "/wi-9", false},
		{"a work item id one past its bound", strings.Repeat("a", 65), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The fixture carries wi-1 and wi-2, and wi-2 is the item that
			// depends, so a bare id resolves against a document that has it.
			s := mustDecode(t, readFixture(t), false)
			s.WorkItems[1].DependsOn = []string{tc.dep}
			if got := orchestrator.ValidateState(s) == nil; got != tc.ok {
				t.Errorf("ValidateState reads the dependency %q as ok=%v, want %v", tc.dep, got, tc.ok)
			}

			carried := document(t, readFixture(t))
			workItemAt(t, carried, 1)["depends_on"] = []any{tc.dep}
			if err := validates(stateSch, remarshal(t, carried)); (err == nil) != tc.ok {
				t.Errorf("the state schema reads the dependency %q as ok=%v, want %v (err = %v)", tc.dep, err == nil, tc.ok, err)
			}

			patch, err := json.Marshal(map[string]any{
				"base_rev": 7,
				"ops": []any{map[string]any{
					"op":        "work_item_upsert",
					"work_item": map[string]any{"id": "wi-2", "depends_on": []any{tc.dep}},
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := validates(patchSch, patch); (err == nil) != tc.ok {
				t.Errorf("the patch schema reads the dependency %q as ok=%v, want %v (err = %v)", tc.dep, err == nil, tc.ok, err)
			}
		})
	}
}

// TestSpecDigestCoversEveryFieldButTheBookkeepingList is what makes an
// approval mean one spec and not another. Every field that describes the work
// moves the digest when it changes, the bookkeeping fields move it not at
// all, and the two sets together are every field of the struct — so a field
// added to a work item is digested by default and only leaves the digest on
// purpose. That is what an edit to a brief, a repository or a dependency does:
// it makes the approval off (TestEditAfterApprovalRevokes).
//
// Mutation: drop a field from the digesting loop (say rigor_tier) and the
// digest stops moving for it; add one to bookkeepingFields by mistake and the
// same assertion fails from the other side.
func TestSpecDigestCoversEveryFieldButTheBookkeepingList(t *testing.T) {
	want := []string{"adopted", "approved", "attempts", "bump", "escalation", "footprint", "land", "landing", "last_move", "note", "phase",
		"run_id", "runs_left", "runs_spent", "spent_approval_at", "spent_approval_by", "split_from"}
	got := orchestrator.BookkeepingFields()
	sort.Strings(got)
	if !slices.Equal(got, want) {
		t.Fatalf("the bookkeeping list is %v, want %v", got, want)
	}

	base := orchestrator.WorkItem{
		ID:        "wi-1",
		Title:     "land the state migration",
		Repo:      "owner/repo",
		Recipe:    "standard",
		RigorTier: "medium",
		Brief:     "Move the sweep onto the daemon.",
		DependsOn: []string{"wi-0"},
		Phase:     orchestrator.PhaseQueued,
	}
	digest := orchestrator.SpecDigest(base)
	typ := reflect.TypeOf(base)
	for i := range typ.NumField() {
		f := typ.Field(i)
		name := jsonName(f)
		moved := orchestrator.SpecDigest(changedField(t, base, f))
		if slices.Contains(want, name) {
			if moved != digest {
				t.Errorf("changing %s moved the spec digest, and it is bookkeeping", name)
			}
			continue
		}
		if moved == digest {
			t.Errorf("changing %s left the spec digest alone, and an approval covers it", name)
		}
	}

	// The list has to name fields the struct has: a name on it that no field
	// carries would silently digest nothing at all.
	fields := jsonNames(typ)
	for _, name := range want {
		if !slices.Contains(fields, name) {
			t.Fatalf("%q is on the bookkeeping list and is not a field of a work item", name)
		}
	}
}

// TestExternalIDShapeUniqueAndDaemonOnly is the dedupe key and its fence. An
// external id is what says two items are one ticket (D2728): the mirroring loop
// that reads a project's issues closes by finding the item that already carries
// the key, so one ticket spelled two ways would be two items, two runs and two
// pull requests on one piece of work. The shape is one spelling and nothing
// else, and the key is the daemon's alone to write — a session that could write
// it could claim the ticket another item holds, or take an item off the one it
// came from.
//
// The uniqueness the key needs is across a project's nodes, which no one node
// can see; what a node can hold is its own items, and that is what the
// validator refuses to let two of them share (the ingest is the other half).
//
// Mutation: drop External from the daemon-only set and the session's upsert
// lands; drop the seen map and two items on one ticket are a state this release
// reads and writes; widen the pattern and an id for another host, or the
// clone's `.git` suffix, is stored as a key no ingest will ever match.
func TestExternalIDShapeUniqueAndDaemonOnly(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	const ticket = "github:owner/repo#1234"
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
	upsert := func(id string) []byte {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"base_rev": 7,
			"ops": []any{map[string]any{
				"op":        "work_item_upsert",
				"work_item": map[string]any{"id": "wi-1", "external": id},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	// One spelling: lower-case as the installation's own App answers the names,
	// GitHub the only host the ingest reads, and the issue's number from one.
	// The document's validator and both schemas read the list the same way, so
	// a pattern that drifted from the check shows up here.
	for _, tc := range []struct {
		name string
		id   string
		ok   bool
	}{
		{"a ticket", ticket, true},
		{"the first issue", "github:owner/repo#1", true},
		{"a nineteen-digit issue number", "github:owner/repo#" + strings.Repeat("9", 19), true},
		{"another host", "gitlab:owner/repo#1", false},
		{"a capitalised host", "GitHub:owner/repo#1", false},
		{"a capitalised owner", "github:Owner/repo#1", false},
		{"no issue number", "github:owner/repo", false},
		{"no host", "owner/repo#1", false},
		{"issue zero", "github:owner/repo#0", false},
		{"a name spelled with dots", "github:owner/repo.js#1", true},
		{"a twenty-digit issue number", "github:owner/repo#" + strings.Repeat("9", 20), false},
		{"a space in the number", "github:owner/repo#12 34", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			carried := document(t, readFixture(t))
			workItemAt(t, carried, 0)["external"] = tc.id
			if err := validates(stateSch, remarshal(t, carried)); (err == nil) != tc.ok {
				t.Errorf("the state schema reads the external id %q as ok=%v, want %v (err = %v)", tc.id, err == nil, tc.ok, err)
			}
			if err := validates(patchSch, upsert(tc.id)); (err == nil) != tc.ok {
				t.Errorf("the patch schema reads the external id %q as ok=%v, want %v (err = %v)", tc.id, err == nil, tc.ok, err)
			}

			s := stateWithAQueuedItem(t, now)
			s.WorkItems[0].External = tc.id
			if err := orchestrator.ValidateState(s); (err == nil) != tc.ok {
				t.Errorf("a node carrying the external id %q validates as ok=%v, want %v (err = %v)", tc.id, err == nil, tc.ok, err)
			}
		})
	}

	// An item with none is exactly the item this release wrote before the field
	// existed: no key, and no field on the wire.
	bare := stateWithAQueuedItem(t, now)
	raw, err := orchestrator.EncodeState(bare)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"external":`)) {
		t.Fatalf("an item with no external id carries the field:\n%s", raw)
	}

	// The daemon's alone: the ingest is what holds the key, and the item it
	// names is what a session would be claiming.
	s := stateWithAQueuedItem(t, now)
	if _, err := applyAs(t, s, orchestrator.Session, "session:20261107-090000-abcd", now,
		upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.External = ptr(ticket) })); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
		t.Fatalf("a session wrote a work item's external id: err = %v, want %v", err, orchestrator.ErrActorNotAllowed)
	}

	written := mustApply(t, s, orchestrator.Daemon, "orchestrator-a", now,
		upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.External = ptr(ticket) }))
	if got := written.WorkItems[0].External; got != ticket {
		t.Fatalf("the external id came back as %q, want %q", got, ticket)
	}
	encoded, err := orchestrator.EncodeState(written)
	if err != nil {
		t.Fatalf("a state carrying an external id is not one this release writes: %v", err)
	}
	back, err := orchestrator.DecodeState(encoded)
	if err != nil {
		t.Fatalf("a state this release wrote is not one it reads: %v", err)
	}
	if got := back.WorkItems[0].External; got != ticket {
		t.Fatalf("the external id did not survive the wire: %q", got)
	}

	// Unique: a second item on the same ticket is the duplicate the key exists
	// to close, whichever write makes it.
	twins := stateWithAQueuedItem(t, now)
	twins.WorkItems = append(twins.WorkItems, workItemOf("wi-2"))
	twins.WorkItems[0].External, twins.WorkItems[1].External = ticket, ticket
	if err := orchestrator.ValidateState(twins); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Fatalf("a node with two items on one ticket is one this release reads: err = %v, want %v", err, orchestrator.ErrInvalid)
	}
	onOne := stateWithAQueuedItem(t, now)
	onOne.WorkItems = append(onOne.WorkItems, workItemOf("wi-2"))
	onOne.WorkItems[0].External = ticket
	if _, err := applyAs(t, onOne, orchestrator.Daemon, "orchestrator-a", now,
		upsertOp("wi-2", func(op *orchestrator.WorkItemOp) { op.External = ptr(ticket) })); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Fatalf("the daemon put a second item on a ticket another item holds: err = %v, want %v", err, orchestrator.ErrInvalid)
	}
}

// TestBodySHA256Shape holds the body hash's shape together in the four places
// it is written: the check a stored item passes, the check an upsert passes,
// and the pattern each schema declares. The hash is a hash of text read from
// outside (D2720), so it is a shape and never free text: it is what says the
// body a run is briefed with is the body a person approved, and a second
// spelling of the same sum -- upper case, a `sha256:` prefix, a digit short or
// long -- is a value nothing compares equal to the one the ingest wrote.
//
// The item's field and the op's are both fed, and both schemas with them,
// because a pattern that drifted from the check is a document the daemon writes
// and then refuses to read back.
//
// Mutation: relax bodySHA256RE or either schema's pattern (accept upper case,
// or drop an anchor) and the case that feeds it lands here.
func TestBodySHA256Shape(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	const hash = "0f3d1c2b4a5968778695a4b3c2d1e0f19a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d"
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
	upsert := func(sum string) []byte {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"base_rev": 7,
			"ops": []any{map[string]any{
				"op":        "work_item_upsert",
				"work_item": map[string]any{"id": "wi-1", "body_sha256": sum},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	// An item no ticket was read for carries no key at all -- the field is
	// `omitempty` -- so the empty string is not a value either schema ever
	// reads: it is absent from both, and the shape is what is left.
	for _, tc := range []struct {
		name string
		sum  string
		ok   bool
	}{
		{"a body's hash", hash, true},
		{"sixty-four zeroes", strings.Repeat("0", 64), true},
		{"upper case", strings.ToUpper(hash), false},
		{"the prefixed digest this package writes for a spec", "sha256:" + hash, false},
		{"a digit short", hash[:63], false},
		{"a digit long", hash + "0", false},
		{"a letter that is not hex", hash[:63] + "g", false},
		{"a space where a digit belongs", hash[:63] + " ", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			carried := document(t, readFixture(t))
			workItemAt(t, carried, 0)["body_sha256"] = tc.sum
			if err := validates(stateSch, remarshal(t, carried)); (err == nil) != tc.ok {
				t.Errorf("the state schema reads the body hash %q as ok=%v, want %v (err = %v)", tc.sum, err == nil, tc.ok, err)
			}
			if err := validates(patchSch, upsert(tc.sum)); (err == nil) != tc.ok {
				t.Errorf("the patch schema reads the body hash %q as ok=%v, want %v (err = %v)", tc.sum, err == nil, tc.ok, err)
			}

			s := stateWithAQueuedItem(t, now)
			s.WorkItems[0].BodySHA256 = tc.sum
			if err := orchestrator.ValidateState(s); (err == nil) != tc.ok {
				t.Errorf("a node carrying the body hash %q validates as ok=%v, want %v (err = %v)", tc.sum, err == nil, tc.ok, err)
			}
			op := upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.BodySHA256 = ptr(tc.sum) })
			if err := orchestrator.ValidatePatch(orchestrator.Patch{BaseRev: 7, Ops: []orchestrator.Op{op}}); (err == nil) != tc.ok {
				t.Errorf("an upsert carrying the body hash %q validates as ok=%v, want %v (err = %v)", tc.sum, err == nil, tc.ok, err)
			}
		})
	}
}

// TestAdoptedIsDaemonOnlyBookkeeping is the mark D2702 puts on an item the
// daemon wrote for a run that was already in flight, and the two things it must
// not do.
//
// It must not be a session's to write: adoption is what the daemon knows about
// a run it found and the launch it already has, and an item marked adopted is
// one the ladder treats differently — a session that could forge the mark could
// hold work still.
//
// And it must not move the digest. It says how the item entered the node rather
// than what the work is, so it is bookkeeping, and an item adopted under a
// standing approval keeps that approval: a person who approved the brief in
// front of them approved exactly the work the adopted run is carrying out.
//
// Mutation: add Adopted to the daemon-only set's complement (let a session
// write it) and the first case lands; take `adopted` off bookkeepingFields and
// the digest moves, the approval falls off the item the daemon just adopted.
func TestAdoptedIsDaemonOnlyBookkeeping(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	approved, digest := approvedState(t, now)

	if _, err := applyAs(t, approved, orchestrator.Session, "session:20261107-090000-abcd", now,
		upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Adopted = ptr(true) })); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
		t.Fatalf("a session wrote a work item's adoption mark: err = %v, want %v", err, orchestrator.ErrActorNotAllowed)
	}

	adopted := mustApply(t, approved, orchestrator.Daemon, "orchestrator-a", now,
		upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.Adopted = ptr(true) }))
	item := adopted.WorkItems[0]
	if !item.Adopted {
		t.Fatal("the daemon's adoption mark did not land")
	}
	if got := orchestrator.SpecDigest(item); got != digest {
		t.Fatalf("adopting an item moved its spec digest from %s to %s, and the approval a person gave is no longer the item's", digest, got)
	}
	if item.Approved == nil || item.Approved.SpecDigest != orchestrator.SpecDigest(item) {
		t.Fatalf("the approval fell off the item the daemon adopted: %+v", item.Approved)
	}
	if !slices.Contains(orchestrator.BookkeepingFields(), "adopted") {
		t.Fatal("adopted is not on the bookkeeping list the digest skips, and every adoption would revoke an approval")
	}

	// It is on the wire, and an item the daemon has not adopted is the item
	// this release wrote before the field existed.
	encoded, err := orchestrator.EncodeState(adopted)
	if err != nil {
		t.Fatalf("a state carrying an adoption mark is not one this release writes: %v", err)
	}
	back, err := orchestrator.DecodeState(encoded)
	if err != nil {
		t.Fatalf("a state this release wrote is not one it reads: %v", err)
	}
	if !back.WorkItems[0].Adopted {
		t.Fatal("the adoption mark did not survive the wire")
	}
	plain, err := orchestrator.EncodeState(approved)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(plain, []byte(`"adopted":`)) {
		t.Fatalf("an item nobody adopted carries the field:\n%s", plain)
	}
}

// TestPlanTaskShape is the plan node an item is, in the one shape both ends of
// the field accept. The item names the node the plan's dependency graph spells,
// and the launch record names the same one (task.Spec.PlanTask), so the two
// have one rule between them rather than two that drift: task.PlanTaskProblem,
// which the launcher applies on write and the runner on read.
//
// The document's pattern is that rule, and the same one the task schema
// carries; the cases below sit on its boundaries, so a pattern widened on one
// side of the wire is caught here rather than by a run that refuses its own
// task.
//
// Mutation: widen the pattern and an id with an absolute path or a `.` element
// is a document this release reads and the runner refuses; drop plan_task from
// validateItem and a plan import writes a node the graph cannot name.
func TestPlanTaskShape(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	atBound := "plan/" + strings.Repeat("a", 123)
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
	upsert := func(task string) []byte {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"base_rev": 7,
			"ops": []any{map[string]any{
				"op":        "work_item_upsert",
				"work_item": map[string]any{"id": "wi-1", "plan_task": task},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	if len(atBound) != 128 {
		t.Fatalf("the boundary case is %d bytes, and the bound it is about is 128", len(atBound))
	}
	for _, tc := range []struct {
		name string
		task string
		ok   bool
	}{
		{"a plan's task", "orchestrator-graph-estimates/X1", true},
		{"a task three deep", "docs/plans/x", true},
		{"a name at the 128-byte bound", atBound, true},
		{"a name one byte past it", atBound + "a", false},
		{"a plan with no task", "orchestrator-graph-estimates", false},
		{"an absolute path", "/orchestrator-graph-estimates/X1", false},
		{"a trailing slash", "orchestrator-graph-estimates/", false},
		{"a parent element", "orchestrator-graph-estimates/../X1", false},
		{"a space", "orchestrator graph estimates/X1", false},
		{"a newline", "orchestrator-graph-estimates/X1\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			carried := document(t, readFixture(t))
			workItemAt(t, carried, 0)["plan_task"] = tc.task
			if err := validates(stateSch, remarshal(t, carried)); (err == nil) != tc.ok {
				t.Errorf("the state schema reads the plan task %q as ok=%v, want %v (err = %v)", tc.task, err == nil, tc.ok, err)
			}
			if err := validates(patchSch, upsert(tc.task)); (err == nil) != tc.ok {
				t.Errorf("the patch schema reads the plan task %q as ok=%v, want %v (err = %v)", tc.task, err == nil, tc.ok, err)
			}

			s := stateWithAQueuedItem(t, now)
			s.WorkItems[0].PlanTask = tc.task
			if err := orchestrator.ValidateState(s); (err == nil) != tc.ok {
				t.Errorf("a node carrying the plan task %q validates as ok=%v, want %v (err = %v)", tc.task, err == nil, tc.ok, err)
			}
			// The upsert is the writer's half of the same rule, and it refuses
			// an empty id as well: a plan import that names nothing is a bug in
			// the import, not an item without a task.
			op := upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.PlanTask = ptr(tc.task) })
			err := orchestrator.ValidatePatch(orchestrator.Patch{BaseRev: 7, Ops: []orchestrator.Op{op}})
			if (err == nil) != tc.ok {
				t.Errorf("an upsert carrying the plan task %q validates as ok=%v, want %v (err = %v)", tc.task, err == nil, tc.ok, err)
			}
		})
	}

	if err := orchestrator.ValidatePatch(orchestrator.Patch{BaseRev: 7, Ops: []orchestrator.Op{
		upsertOp("wi-1", func(op *orchestrator.WorkItemOp) { op.PlanTask = ptr("") }),
	}}); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Fatalf("an upsert naming an empty plan task landed: err = %v, want %v", err, orchestrator.ErrInvalid)
	}

	// An item no plan named is the item this release wrote before the field
	// existed: the field is absent, and the graph reads no node for it.
	plain := stateWithAQueuedItem(t, now)
	raw, err := orchestrator.EncodeState(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(`"plan_task":`)) {
		t.Fatalf("an item no plan named carries the field:\n%s", raw)
	}
}

// TestDigestCoversExternalBodyAndPlanTask is what makes the three fields X1
// adds to the walk an approval's business. Each of them is a declaration: the
// ticket the item is, the body of that ticket as it was read, and the plan node
// it is. A person approves the work they were shown, so writing any of the
// three is an edit, and an edit takes the standing approval off the item —
// which is the same rule every other declaration follows, and the reason the
// walk is a skip list rather than a list of fields somebody remembers to add.
//
// The three are in the walk by default and not only in the migration: an item
// carrying them is a different spec from the same item with any one of them
// cleared, which is what a digest that quietly skipped them would not say.
//
// Mutation: name any of the three in bookkeepingFields and the approval stands
// on a spec nobody read; drop one from the struct's walk (a skip that outlives
// its migration step) and the cleared-and-carried digests are one.
func TestDigestCoversExternalBodyAndPlanTask(t *testing.T) {
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	const (
		ticket = "github:owner/repo#1234"
		hash   = "0f3d1c2b4a5968778695a4b3c2d1e0f19a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d"
		task   = "orchestrator-graph-estimates/X1"
	)

	// Writing one under a standing approval is an edit: the approval is off.
	for _, tc := range []struct {
		name  string
		write func(*orchestrator.WorkItemOp)
	}{
		{"an external id", func(op *orchestrator.WorkItemOp) { op.External = ptr(ticket) }},
		{"a ticket body's hash", func(op *orchestrator.WorkItemOp) { op.BodySHA256 = ptr(hash) }},
		{"a plan task", func(op *orchestrator.WorkItemOp) { op.PlanTask = ptr(task) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			approved, digest := approvedState(t, now)
			edited := mustApply(t, approved, orchestrator.Daemon, "orchestrator-a", now, upsertOp("wi-1", tc.write))
			item := edited.WorkItems[0]
			if got := orchestrator.SpecDigest(item); got == digest {
				t.Fatalf("writing %s left the spec digest alone, and the approval a person gave would stand on it", tc.name)
			}
			if item.Approved != nil {
				t.Fatalf("writing %s left the approval standing on an item the person never read", tc.name)
			}
		})
	}

	// Each of the three is a declaration of its own, and the whole item is one
	// spec: clearing any one of them is another edit, and an item that carries
	// none is what this release wrote before the fields existed.
	carried := stateWithAQueuedItem(t, now).WorkItems[0]
	carried.External, carried.BodySHA256, carried.PlanTask = ticket, hash, task
	whole := orchestrator.SpecDigest(carried)
	if whole == orchestrator.SpecDigest(stateWithAQueuedItem(t, now).WorkItems[0]) {
		t.Fatal("an item carrying an external id, a body hash and a plan task digests as one carrying none")
	}
	for _, tc := range []struct {
		name  string
		clear func(*orchestrator.WorkItem)
	}{
		{"the external id", func(w *orchestrator.WorkItem) { w.External = "" }},
		{"the body hash", func(w *orchestrator.WorkItem) { w.BodySHA256 = "" }},
		{"the plan task", func(w *orchestrator.WorkItem) { w.PlanTask = "" }},
	} {
		t.Run("without "+tc.name, func(t *testing.T) {
			cleared := carried
			tc.clear(&cleared)
			if orchestrator.SpecDigest(cleared) == whole {
				t.Errorf("clearing %s left the spec digest alone, and an approval covers it", tc.name)
			}
		})
	}

	// And the walk reads the item as it is written: an item carrying all three
	// digests the same after a trip through the wire, so the digest a person
	// approved and the digest a launcher computes cannot drift.
	s := stateWithAQueuedItem(t, now)
	s.WorkItems[0] = carried
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatalf("a state carrying all three is not one this release writes: %v", err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("a state this release wrote is not one it reads: %v", err)
	}
	if got := orchestrator.SpecDigest(back.WorkItems[0]); got != whole {
		t.Fatalf("the item digests to %s on the wire and to %s in Go", got, whole)
	}
}

// TestMigrateToCurrentRewritesOnlyOwnDigests is X1's schema bump, which is the
// one that reaches work already in a node (the HARD RULE: `fugaro update` is
// the whole upgrade, and it never rewrites what a run in flight holds). The
// walk gained three fields, so every digest a version 4 node stored for an item
// is now a digest of something else: an approval whose digest is no longer the
// item's is an approval the launcher refuses, an intent recovery abandons as an
// edited spec, and a ladder with nothing to stand on.
//
// The step rewrites a stored digest only where it is what release 4's walk
// answered for that item, which is what keeps it exact in the other direction:
// an approval an edit has already moved past is left as it is, because
// rewriting it would be this release blessing an approval of a spec nobody
// read. Both halves are below — the one that moves, and the one that does not.
//
// Mutation: drop `case 4` and the migrated node keeps release 4's digests,
// which are no item's; rewrite every digest rather than the ones equal to the
// old walk's answer and the foreign approval is blessed.
func TestMigrateToCurrentRewritesOnlyOwnDigests(t *testing.T) {
	// What release 4's walk stored for the fixture's item: the digest a node
	// written before the external id, the body hash and the plan task joined
	// the walk really carries.
	const digestV4 = orchestrator.Digest("sha256:b56fc366cac5a65c96d4aaee38d43bbae825f8230991c3348e5e3c8dd951d1de")

	version4 := func(t *testing.T, mutate func(map[string]any)) []byte {
		t.Helper()
		doc := document(t, readFixture(t))
		doc["schema_version"] = 4
		workItemAt(t, doc, 0)["approved"].(map[string]any)["spec_digest"] = string(digestV4)
		listAt(t, doc, "intents")[0].(map[string]any)["spec_digest"] = string(digestV4)
		if mutate != nil {
			mutate(doc)
		}
		return remarshal(t, doc)
	}

	// The fixture as release 5 wrote it: the same item, the digest this
	// release's walk computes for it. The migration has to land on it exactly.
	current, err := orchestrator.DecodeState(readFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	want := orchestrator.SpecDigest(current.WorkItems[0])
	if want == digestV4 {
		t.Fatalf("this release's walk answers %s for the fixture's item, which is what release 4's answered: the walk did not change", want)
	}

	raised, err := orchestrator.DecodeState(version4(t, nil))
	if err != nil {
		t.Fatalf("a version 4 node did not decode: %v", err)
	}
	if raised.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Fatalf("the node came back at schema version %d, want %d", raised.SchemaVersion, orchestrator.HeldSchemaVersion)
	}
	item, ok := raised.Item("wi-1")
	if !ok {
		t.Fatal("the raised node carries no wi-1")
	}
	if item.Approved == nil || item.Approved.SpecDigest != want {
		t.Fatalf("the approval a person gave before the update carries %+v, and the item digests to %s", item.Approved, want)
	}
	if got := orchestrator.SpecDigest(item); got != want {
		t.Fatalf("the raised item digests to %s, and this release's walk answers %s for it", got, want)
	}
	// The intent moves with the approval: recovery reads the pair, and one that
	// moved without the other is a spec edited since the attempt was committed.
	for _, it := range raised.Intents {
		if it.SpecDigest != want {
			t.Fatalf("the intent %q carries %s and the item it is under digests to %s", it.ID, it.SpecDigest, want)
		}
	}

	// Exact: an approval that was never this item's is left where it is, and
	// the intent beside it — which did carry the old walk's answer — moves to
	// the item's own digest. Same document, two stored digests, and only the
	// one the old walk wrote is rewritten.
	elsewhere := version4(t, func(doc map[string]any) {
		workItemAt(t, doc, 0)["approved"].(map[string]any)["spec_digest"] =
			string(orchestrator.SpecDigest(orchestrator.WorkItem{ID: "another-spec"}))
	})
	foreign, err := orchestrator.DecodeState(elsewhere)
	if err != nil {
		t.Fatalf("a version 4 node carrying another spec's digest did not decode: %v", err)
	}
	kept, ok := foreign.Item("wi-1")
	if !ok || kept.Approved == nil {
		t.Fatalf("the raised node carries no approved wi-1: %+v", kept.Approved)
	}
	if kept.Approved.SpecDigest == want || kept.Approved.SpecDigest == digestV4 {
		t.Fatalf("the migration blessed an approval of a spec nobody read: %s", kept.Approved.SpecDigest)
	}
	if got := foreign.Intents[0].SpecDigest; got != want {
		t.Fatalf("the intent that carried the old walk's answer was left at %s, want the item's own %s", got, want)
	}

	// And a node this release already wrote is not touched again: the step is
	// for the version it raises from, and running it twice is running it once.
	raised, _ = orchestrator.Migrate(raised)
	again, changed := orchestrator.Migrate(raised)
	if changed || again.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("Migrate touched a node already at this release's version: changed = %v, version = %d", changed, again.SchemaVersion)
	}
	if got := again.WorkItems[0].Approved.SpecDigest; got != want {
		t.Fatalf("the second Migrate moved the digest to %s, want %s", got, want)
	}
}

// TestRetentionKeepsStateUnderTheCap is the size target's other end: a node
// that has grown past it is brought back by ageing out history, in the order
// that costs least, and the work itself survives. What must not happen is the
// reverse — a live item dropped, or an approval taken away, to make room for
// a pile of facts.
//
// Mutation: stop calling Retain from the daemon's write path and the node
// stays over the target; make shrink drop a live item and the survival
// assertions fail.
func TestRetentionKeepsStateUnderTheCap(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	s := bloatedState(t, now)
	if !orchestrator.OverCap(s) {
		t.Fatalf("the state this test built is %d bytes and not over the target, so retention has nothing to do", stateBytes(t, s))
	}

	// The state this test passed in is not the one retention changed. Its
	// passes free room in place — a slice shortened through its own backing
	// array, a fact deleted from the map — so a caller that kept the state it
	// handed over would go on reading a document that no longer matches what
	// is stored, down to a digest it hands a launcher.
	was := s.Clone()
	kept := orchestrator.Retain(s, now)
	if !reflect.DeepEqual(was, s.Clone()) {
		t.Fatal("Retain changed the state it was given")
	}

	if orchestrator.OverCap(kept) {
		t.Fatalf("retention left the node at %d bytes, over the target of %d", stateBytes(t, kept), orchestrator.MaxStateBytes)
	}
	if _, err := orchestrator.EncodeState(kept); err != nil {
		t.Fatalf("the state retention produced is not one this release reads back: %v", err)
	}
	if kept.Goal != s.Goal {
		t.Fatal("retention dropped the goal")
	}
	for _, id := range []string{"wi-live", "wi-approved"} {
		if _, ok := kept.Item(id); !ok {
			t.Fatalf("retention dropped %s, which is work rather than history", id)
		}
	}
	if kept.Decisions[0].Resolved() {
		t.Fatal("retention dropped the open decision, which is what the node is for")
	}
	if _, ok := kept.Decision("ask-counted"); !ok {
		t.Fatal("retention dropped a resolved decision from inside the window, and the call count is read off the decisions the document carries")
	}
	if want, got := orchestrator.DecisionCalls(s, now), orchestrator.DecisionCalls(kept, now); want != got {
		t.Fatalf("retention moved the call counts from %+v to %+v, and making room must never raise what a cycle has left", want, got)
	}
	if len(kept.Facts) >= len(s.Facts) {
		t.Fatalf("retention kept all %d facts of a node that was over the target", len(kept.Facts))
	}
}

// TestRetentionKeepsTheDecisionsTheCountReads pins the window retention
// protects to the window the call count reads, at the boundary where the two
// can part. A resolved decision is un-evictable because the count is derived
// from the decisions the document carries (countedDecision), so what retention
// may drop is exactly what DecisionCalls already ignores — the day now falls
// in, whose first instant belongs to it. A window that started later, or a
// rolling one of a different length, would let retention drop a decision the
// daily cap still counts: the count falls with it, and the loop is handed
// calls the cap has already spent.
//
// Mutation: read RetentionWindow again instead of the day and the decision
// from just before midnight is protected, so it is still there when the drop
// assertion runs; move the boundary to dayStart(now)+1h and the decision at
// midnight goes with the earlier one, which the survival assertion catches
// before the count equality below can.
func TestRetentionKeepsTheDecisionsTheCountReads(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	midnight, hour := now.Truncate(24*time.Hour), now.Truncate(time.Hour)
	answered := func(id string, at time.Time) orchestrator.Decision {
		return orchestrator.Decision{
			ID:         id,
			Question:   strings.Repeat("q", orchestrator.MaxQuestionRunes),
			WaitingOn:  orchestrator.OnPerson,
			At:         at,
			Answer:     strings.Repeat("a", orchestrator.MaxAnswerRunes),
			By:         orchestrator.Person,
			ResolvedAt: ptr(at.Add(time.Second)),
		}
	}

	s := stateWithAQueuedItem(t, now)
	s.Decisions = []orchestrator.Decision{
		// The newest decision the day's count leaves out, and the oldest one it
		// reads: midnight itself is inside the day, a second earlier is not. The
		// first is the room retention may spend, the second is off limits.
		answered("ask-just-before", midnight.Add(-time.Second)),
		answered("ask-midnight", midnight),
		answered("ask-this-hour", hour),
		{
			ID: "ask-open", Question: "does the sweep keep its own script?",
			WaitingOn: orchestrator.OnPerson, At: now.Add(-time.Minute),
		},
	}
	long := strings.Repeat("filler ", 280)
	for i := range 12 {
		w := workItemOf(intentItemID(i))
		w.Phase = orchestrator.PhaseDone
		w.Brief = long
		// A note at its cap too, so the eight items retention keeps carry enough
		// to leave the node over the target even once the passes above have run:
		// the shrink step is what drops the decision past the day's count.
		w.Note = strings.Repeat("n", orchestrator.MaxNoteRunes)
		s.WorkItems = append(s.WorkItems, w)
	}
	s.Facts = map[string]orchestrator.Fact{}
	for i := range orchestrator.MaxFacts {
		s.Facts[factKey(i)] = orchestrator.Fact{Value: strings.Repeat("v", orchestrator.MaxFactValueRunes), By: orchestrator.Daemon}
	}
	if !orchestrator.OverCap(s) {
		t.Fatalf("the state this test built is %d bytes and inside the target, so retention has nothing to do", stateBytes(t, s))
	}

	// The count first, on its own side of the boundary: midnight is read, a
	// second before it is not, and the open question is counted like any other
	// decision — the count bounds the money rather than the answers.
	if got := orchestrator.DecisionCalls(s, now); got.DecisionsDay != 3 || got.DecisionsHour != 1 {
		t.Fatalf("the call counts are %+v, want 3 today (midnight, this hour, the open question) and 1 in the hour", got)
	}

	kept := orchestrator.Retain(s, now)
	if _, ok := kept.Decision("ask-just-before"); ok {
		t.Error("retention kept a decision from before the day the count reads, which is the room the node needed")
	}
	for _, id := range []string{"ask-midnight", "ask-this-hour", "ask-open"} {
		if _, ok := kept.Decision(id); !ok {
			t.Fatalf("retention dropped %s, and making room must never take a decision the count reads", id)
		}
	}
	if want, got := orchestrator.DecisionCalls(s, now), orchestrator.DecisionCalls(kept, now); want != got {
		t.Fatalf("retention moved the call counts from %+v to %+v, and making room must never raise what a cycle has left", want, got)
	}
	if _, err := orchestrator.EncodeState(kept); err != nil {
		t.Fatalf("the state retention produced is not one this release reads back: %v", err)
	}
}

// TestRetentionNeverStrandsADependency is what keeps the state retention
// produces one this release reads back. A work item names its dependencies by
// id, and the validator refuses a document whose item names an item that is
// not there, so an item may only leave the list once nothing left in it names
// it — the finished dependents included, not just the live ones. A chain of
// finished items therefore comes apart from its end inwards, one pass at a
// time, rather than a middle link going first and stranding the rest.
//
// Mutation: archive on the phase alone (the shape a first pass has) and the
// retained document names wi-chain-00 while no longer carrying it, which the
// encode below refuses.
func TestRetentionNeverStrandsADependency(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = append(s.WorkItems, func() []orchestrator.WorkItem {
		live := workItemOf("wi-live")
		items := []orchestrator.WorkItem{live}
		previous := ""
		for i := range orchestrator.MaxWorkItems / 10 {
			w := workItemOf(intentItemID(i))
			w.Phase = orchestrator.PhaseDone
			if previous != "" {
				w.DependsOn = []string{previous}
			} else {
				// The first link is the one the live item waits on.
				live.DependsOn = []string{w.ID}
				items[0] = live
			}
			previous = w.ID
			items = append(items, w)
		}
		return items
	}()...)

	kept := orchestrator.Retain(s, now)
	if len(kept.WorkItems) >= len(s.WorkItems) {
		t.Fatalf("retention kept all %d items of a node past its finished-items bound", len(kept.WorkItems))
	}
	for _, w := range kept.WorkItems {
		for _, dep := range w.DependsOn {
			if _, ok := kept.Item(dep); !ok {
				t.Fatalf("%s is still there and depends on %s, which retention took away", w.ID, dep)
			}
		}
	}
	raw, err := orchestrator.EncodeState(kept)
	if err != nil {
		t.Fatalf("the state retention produced is not one this release writes: %v", err)
	}
	if _, err := orchestrator.DecodeState(raw); err != nil {
		t.Fatalf("the state retention produced is not one this release reads back: %v", err)
	}
}

// TestRetentionKeepsTheItemARunIsStillGoingIn is the archive rule read from
// retention's side: Retain ages finished items out past its bound, and an item
// whose attempt has not reported is not one it may age out. The attempt would
// keep the item's run id and the phase its outcome lands in, both of which
// leave with the item, so the run's result would be an upsert against an item
// the document no longer carries — refused, with nothing left to relaunch
// under and nothing to report to.
//
// Mutation: drop the open-attempt rule from archivable and the item goes while
// its attempt stays, which is the state this refuses to produce.
func TestRetentionKeepsTheItemARunIsStillGoingIn(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = nil
	for i := range 12 {
		w := workItemOf(intentItemID(i))
		w.Phase = orchestrator.PhaseDone
		s.WorkItems = append(s.WorkItems, w)
	}
	// The fourth item's attempt has not reported, and it is inside the window,
	// so the intent stays either way: what must not happen is the item going
	// without it.
	running := intentItemID(3)
	s.Intents = []orchestrator.Intent{intentFor(t, running, 1, now.Add(-2*time.Hour), now.Add(-time.Hour))}

	kept := orchestrator.Retain(s, now)
	if _, ok := kept.Item(running); !ok {
		t.Fatalf("retention archived %s out from under its attempt, which has not reported", running)
	}
	if len(kept.WorkItems) >= len(s.WorkItems) {
		t.Fatalf("retention kept all %d finished items, so it never reached the one whose run is going", len(kept.WorkItems))
	}
	if len(kept.Intents) != 1 || kept.Intents[0].Outcome != "" {
		t.Fatalf("the open attempt was taken as well: %+v", kept.Intents)
	}
}

// TestRetentionKeepsAnOpenAttemptPastTheWindow is the in-flight rule again,
// and the case none of the other retention rules reaches: the attempt has not
// reported, the item's approval is gone — the daemon cancelled the item under
// the run — and the intent is older than the window, so nothing else is
// holding it. An intent is the record of a run: with it evicted, the result
// has nowhere to land (an outcome is an upsert against a declared intent), the
// item can be archived out from under the run that is still going, and the
// attempt number can be handed out again — the three things declaring the
// intent first exists to prevent.
//
// Mutation: drop the no-outcome rule from protectedIntent and wi-1:1 is
// evicted, after which the archive below lands.
func TestRetentionKeepsAnOpenAttemptPastTheWindow(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	s := cancelledUnderAnOpenAttempt(t, now)
	historic := now.Add(-48 * time.Hour)
	for i := range orchestrator.MaxIntents {
		s.Intents = append(s.Intents, reportedIntentFor(t, "wi-long-gone", i+1, historic, historic))
	}

	kept := orchestrator.Retain(s, now.Add(48*time.Hour))
	if !slices.Contains(intentIDs(kept), "wi-1:1") {
		t.Fatalf("retention evicted an attempt that has not reported, past the window and with no approval left to hold it: %v", intentIDs(kept))
	}
	if _, ok := kept.Item("wi-1"); !ok {
		t.Fatal("retention took the item away, and its run's outcome has nowhere to land without it")
	}
	if len(kept.Intents) >= len(s.Intents) {
		t.Fatalf("retention kept all %d intents, so it never reached the room it needed", len(kept.Intents))
	}

	// What the eviction would have cost, read off the state retention
	// produced: the item may not leave while the run is going, and the run's
	// outcome still has a declared attempt to land on.
	if _, err := applyAs(t, kept, orchestrator.Session, "session-a", now.Add(48*time.Hour),
		orchestrator.Op{Op: orchestrator.OpWorkItemArchive, Archive: &orchestrator.ArchiveOp{ID: "wi-1", Outcome: "cancelled"}}); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Fatalf("the item left the list with its run still going: err = %v, want %v", err, orchestrator.ErrInvalid)
	}
	reported := mustApply(t, kept, orchestrator.Daemon, "orchestrator-a", now.Add(48*time.Hour),
		intentOutcomeOp("wi-1:1", orchestrator.OutcomeFailed))
	for _, it := range reported.Intents {
		if it.ID == "wi-1:1" && it.Outcome != orchestrator.OutcomeFailed {
			t.Fatalf("the run reported %q onto its attempt", it.Outcome)
		}
	}
}

// TestRetentionNeverDropsAnIntentInsideTheCapWindow is the first of the three
// never-evict rules, and the reason the caps can be trusted: they are derived
// from the committed intents, so an intent that is inside the window a cap
// counts over must not be evicted to make room — a session that inflates its
// own facts could otherwise raise the allowance a cycle has left.
//
// The node is left over MaxIntents on purpose when everything in the window is
// all there is: fail closed, with the daemon not spawning, rather than a count
// moving.
//
// Mutation: drop the RetentionWindow rule from protectedIntent and the
// in-window intents below are evicted, which is the cap resetting itself.
func TestRetentionNeverDropsAnIntentInsideTheCapWindow(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	s := stateWithAQueuedItem(t, now)
	s.Intents = nil
	s.WorkItems = nil
	var inWindow, old []string
	for i := range orchestrator.MaxIntents + 6 {
		it := intentFor(t, "wi-gone", i+1, now.Add(-time.Hour), now.Add(-time.Hour))
		s.Intents = append(s.Intents, it)
		inWindow = append(inWindow, it.ID)
	}
	for i := range 20 {
		it := intentFor(t, "wi-long-gone", i+1, now.Add(-48*time.Hour), now.Add(-48*time.Hour))
		s.Intents = append(s.Intents, it)
		old = append(old, it.ID)
	}

	kept := orchestrator.Retain(s, now)
	ids := intentIDs(kept)
	for _, id := range inWindow {
		if !slices.Contains(ids, id) {
			t.Fatalf("retention evicted %s, an intent younger than the %s a cap counts over", id, orchestrator.RetentionWindow)
		}
	}
	for _, id := range old {
		if slices.Contains(ids, id) {
			t.Fatalf("retention kept %s, which is past the window and protects nothing", id)
		}
	}
}

// TestRetentionKeepsTheIntentsOfAStandingApproval is the other two rules: the
// intents an item's standing approval could still spend, and the retry the
// spent marker names. An item paused by a cap or by the kill switch for longer
// than the window must not come back with its count reset and spend the same
// retry twice, so neither of those intents ages out with the window.
//
// Mutation: drop either clause from protectedIntent and the intent it protects
// is evicted below, which is a spent approval being handed back unspent.
func TestRetentionKeepsTheIntentsOfAStandingApproval(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	standing := now.Add(-72 * time.Hour)
	spent := now.Add(-96 * time.Hour)

	s := stateWithAQueuedItem(t, now)
	s.WorkItems = []orchestrator.WorkItem{
		approvedItem(t, "wi-approved", now, standing),
		spentItem(t, "wi-spent", now, spent),
	}
	// Reported, so the only thing keeping either of them is the rule under
	// test here: an intent that has not reported is protected on its own.
	s.Intents = []orchestrator.Intent{
		reportedIntentFor(t, "wi-approved", 1, standing, now.Add(-72*time.Hour)),
		reportedIntentFor(t, "wi-spent", 1, spent, now.Add(-96*time.Hour)),
	}
	protected := []string{s.Intents[0].ID, s.Intents[1].ID}
	for i := range orchestrator.MaxIntents {
		s.Intents = append(s.Intents, intentFor(t, "wi-long-gone", i+1, now.Add(-48*time.Hour), now.Add(-48*time.Hour)))
	}

	kept := orchestrator.Retain(s, now)
	ids := intentIDs(kept)
	for _, id := range protected {
		if !slices.Contains(ids, id) {
			t.Fatalf("retention evicted %s, an intent its item's approval still names", id)
		}
	}
	if len(kept.Intents) > orchestrator.MaxIntents {
		t.Fatalf("retention kept %d intents, and %d of the others could be dropped", len(kept.Intents), orchestrator.MaxIntents)
	}
}

// stateWithAQueuedItem is the smallest state the validator accepts: one queued
// work item and nothing else. Tests that need more start here and change the
// one thing they are about.
func stateWithAQueuedItem(t *testing.T, now time.Time) orchestrator.State {
	t.Helper()
	return orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion,
		Rev:           7,
		AgentID:       "orchestrator-a",
		Role:          orchestrator.RoleOrchestrator,
		Goal:          "keep the repository's pull requests moving without a person watching",
		WorkItems: []orchestrator.WorkItem{{
			ID:        "wi-1",
			Title:     "land the state migration",
			Repo:      "owner/repo",
			Recipe:    "standard",
			RigorTier: "medium",
			Brief:     "Move the sweep to the daemon.",
			Phase:     orchestrator.PhaseQueued,
		}},
		Decisions: []orchestrator.Decision{},
		Facts:     map[string]orchestrator.Fact{},
		Archived:  []orchestrator.Archived{},
		Intents:   []orchestrator.Intent{},
	}
}

// approvedItem is an item a person has approved and nothing has launched yet.
func approvedItem(t *testing.T, id string, now, approvedAt time.Time) orchestrator.WorkItem {
	t.Helper()
	w := workItemOf(id)
	w.Phase = orchestrator.PhaseFailed
	w.Approved = &orchestrator.Approval{
		By:         "owner",
		At:         approvedAt.UTC(),
		SpecDigest: orchestrator.SpecDigest(w),
		Attempts:   orchestrator.ApprovalAttempts,
	}
	return w
}

// spentItem is an item whose approval is spent: the retry it covered already
// ran, and the marker is what says so.
func spentItem(t *testing.T, id string, now, spentAt time.Time) orchestrator.WorkItem {
	t.Helper()
	w := workItemOf(id)
	w.Phase = orchestrator.PhaseRunning
	w.RunID = "20261107-090000-abcd"
	w.Attempts = 2
	at := spentAt.UTC()
	w.SpentApprovalAt = &at
	return w
}

func workItemOf(id string) orchestrator.WorkItem {
	return orchestrator.WorkItem{
		ID:        id,
		Title:     "work that outlives its approval",
		Repo:      "owner/repo",
		Recipe:    "standard",
		RigorTier: "medium",
		Brief:     "The brief of " + id + ".",
		Phase:     orchestrator.PhaseQueued,
	}
}

// intentFor is a committed intent: the id names the item and the attempt, and
// the approval it spends is the At it carries.
func intentFor(t *testing.T, item string, attempt int, approvalAt, at time.Time) orchestrator.Intent {
	t.Helper()
	w := workItemOf(item)
	return orchestrator.Intent{
		ID:         orchestrator.IntentID(item, attempt),
		RunID:      "20261107-090000-abcd",
		SpecDigest: orchestrator.SpecDigest(w),
		ApprovalAt: approvalAt.UTC(),
		At:         at.UTC(),
	}
}

// reportedIntentFor is intentFor once the run has reported. What an intent
// records is a run, so one that reported is history retention may age out,
// while one that has not is a run in flight and is protected wherever its item
// still is.
func reportedIntentFor(t *testing.T, item string, attempt int, approvalAt, at time.Time) orchestrator.Intent {
	t.Helper()
	it := intentFor(t, item, attempt, approvalAt, at)
	it.Outcome = orchestrator.OutcomeFailed
	return it
}

// bloatedState is a node that has grown past the size target the way one does:
// a couple of live items with long briefs, and a long tail of history a
// session and the daemon have written.
func bloatedState(t *testing.T, now time.Time) orchestrator.State {
	t.Helper()
	long := strings.Repeat("filler ", 250)
	s := stateWithAQueuedItem(t, now)
	s.WorkItems = []orchestrator.WorkItem{
		{ID: "wi-live", Title: "work in flight", Repo: "owner/repo", Recipe: "standard", RigorTier: "medium",
			Brief: long, Note: strings.Repeat("n", orchestrator.MaxNoteRunes), Phase: orchestrator.PhaseQueued},
		approvedItem(t, "wi-approved", now, now.Add(-30*time.Minute)),
	}
	s.WorkItems[1].Brief = long
	for i := range 12 {
		w := workItemOf(intentItemID(i))
		w.Phase = orchestrator.PhaseDone
		w.Brief = long
		// The attempt-1 intent the node carries below is the one the item spent,
		// or the document retention trims into does not validate: the pair is kept
		// or dropped whole.
		w.Attempts = 1
		s.WorkItems = append(s.WorkItems, w)
	}
	s.Decisions = []orchestrator.Decision{{
		ID:        "ask-open",
		Question:  "does the sweep keep its own script?",
		WaitingOn: orchestrator.OnPerson,
		At:        now.Add(-time.Hour),
	}}
	for i := range 20 {
		// Asked past the window a cap counts over: inside it a resolved
		// decision is part of the call count and retention may not drop it,
		// so ageing these out to make room is the last thing a node has room
		// for, not the first. The one below is inside the window and stays.
		at := now.Add(-orchestrator.RetentionWindow - time.Duration(i+1)*time.Hour)
		answered := at.Add(time.Minute)
		s.Decisions = append(s.Decisions, orchestrator.Decision{
			ID:         decisionID(i),
			Question:   strings.Repeat("q", orchestrator.MaxQuestionRunes),
			WaitingOn:  orchestrator.OnPerson,
			At:         at,
			Answer:     strings.Repeat("a", orchestrator.MaxAnswerRunes),
			By:         orchestrator.Person,
			ResolvedAt: &answered,
		})
	}
	s.Decisions = append(s.Decisions, orchestrator.Decision{
		ID:         "ask-counted",
		Question:   "is the sweep the only thing on this node?",
		WaitingOn:  orchestrator.OnPerson,
		At:         now.Add(-2 * time.Hour),
		Answer:     "yes",
		By:         orchestrator.Person,
		ResolvedAt: ptr(now.Add(-90 * time.Minute)),
	})
	s.Facts = map[string]orchestrator.Fact{}
	for i := range orchestrator.MaxFacts {
		s.Facts[factKey(i)] = orchestrator.Fact{Value: strings.Repeat("v", orchestrator.MaxFactValueRunes), By: orchestrator.Daemon}
	}
	for i := range 40 {
		s.Archived = append(s.Archived, orchestrator.Archived{ID: intentItemID(i), Outcome: "done", At: now.Add(-time.Duration(i) * time.Hour)})
	}
	for i := range 40 {
		s.Intents = append(s.Intents, reportedIntentFor(t, intentItemID(i), 1, now.Add(-49*time.Hour), now.Add(-48*time.Hour)))
	}
	return s
}

func intentItemID(i int) string { return "wi-old-" + twoDigits(i) }
func decisionID(i int) string   { return "ask-" + twoDigits(i) }
func factKey(i int) string      { return "fact-" + twoDigits(i) }
func twoDigits(i int) string    { return string(rune('a'+i/10)) + string(rune('a'+i%10)) }

func intentIDs(s orchestrator.State) []string {
	ids := make([]string, 0, len(s.Intents))
	for _, it := range s.Intents {
		ids = append(ids, it.ID)
	}
	return ids
}

func stateBytes(t *testing.T, s orchestrator.State) int {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return len(raw)
}

// paddedTo is the state the caller hands in, grown to exactly want bytes with
// filler items: every one carries a one-rune brief until the node is within
// one brief of the size, and the last one carries the remainder, so the size
// is reached rather than approached. The fillers are queued items, so nothing
// a compaction may drop is what a test's own state is built from.
func paddedTo(t *testing.T, s orchestrator.State, want int) orchestrator.State {
	t.Helper()
	s = s.Clone()
	template := s.WorkItems[1]
	template.DependsOn = []string{}
	template.Brief = "x"
	for i := 0; stateBytes(t, s) < want-orchestrator.MaxBriefRunes+1; i++ {
		w := template
		w.ID = fmt.Sprintf("wi-pad-%03d", i)
		s.WorkItems = append(s.WorkItems, w)
	}
	tail := len(s.WorkItems) - 1
	// The tail's own one-rune brief is already in the count, so the brief that
	// lands the node on want carries that rune and the remainder together.
	add := want - stateBytes(t, s) + 1
	if add < 1 || add > orchestrator.MaxBriefRunes {
		t.Fatalf("the state is %d bytes with %d of brief to add, which this helper cannot place", stateBytes(t, s), add)
	}
	s.WorkItems[tail].Brief = strings.Repeat("x", add)
	if got := stateBytes(t, s); got != want {
		t.Fatalf("the padded state is %d bytes, want the %d it was built for", got, want)
	}
	return s
}

// readFixture is the state document under testdata, which is the one the
// reader, the migration and the schemas are all checked against.
func decodeStateErr(raw []byte) error { _, err := orchestrator.DecodeState(raw); return err }

func decodePatchErr(raw []byte) error { _, err := orchestrator.DecodePatch(raw); return err }

func readFixture(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/state-a.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// mustDecode decodes the fixture, and validates it only when asked: a test
// that is about what a document with one thing wrong does with it needs the
// state before the validator sees it.
func mustDecode(t *testing.T, raw []byte, validate bool) orchestrator.State {
	t.Helper()
	if validate {
		s, err := orchestrator.DecodeState(raw)
		if err != nil {
			t.Fatalf("the document does not decode: %v", err)
		}
		return s
	}
	var s orchestrator.State
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("the document does not parse: %v", err)
	}
	return s
}

func document(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("the document does not parse: %v", err)
	}
	return m
}

func remarshal(t *testing.T, m map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func workItemAt(t *testing.T, m map[string]any, i int) map[string]any {
	t.Helper()
	return listAt(t, m, "work_items")[i].(map[string]any)
}

func listAt(t *testing.T, m map[string]any, name string) []any {
	t.Helper()
	list, ok := m[name].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("the document carries no %s", name)
	}
	return list
}

// jsonName is a field's name in a document.
func jsonName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	return name
}

// jsonNames is every name a struct writes.
func jsonNames(typ reflect.Type) []string {
	names := make([]string, 0, typ.NumField())
	for i := range typ.NumField() {
		if name := jsonName(typ.Field(i)); name != "" && name != "-" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// jsonOptional are the names the encoder leaves out when they are empty.
func jsonOptional(typ reflect.Type) []string {
	names := make([]string, 0, typ.NumField())
	for i := range typ.NumField() {
		f := typ.Field(i)
		name, rest, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		if slices.Contains(strings.Split(rest, ","), "omitempty") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func intersect(a, b []string) []string {
	out := []string{}
	for _, name := range a {
		if slices.Contains(b, name) {
			out = append(out, name)
		}
	}
	return out
}

// changedField is the work item with one field set to something else, which is
// what the digest test changes it by.
func changedField(t *testing.T, w orchestrator.WorkItem, f reflect.StructField) orchestrator.WorkItem {
	t.Helper()
	v := reflect.ValueOf(&w).Elem().FieldByName(f.Name)
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + " (changed)")
	case reflect.Int:
		v.SetInt(v.Int() + 1)
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Slice:
		v.Set(reflect.ValueOf([]string{"wi-changed"}))
	case reflect.Pointer:
		v.Set(reflect.New(f.Type.Elem()))
		if p, ok := v.Interface().(*orchestrator.Approval); ok {
			p.By = "someone"
			p.At = time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
			p.SpecDigest = orchestrator.SpecDigest(w)
			p.Attempts = orchestrator.ApprovalAttempts
		}
	default:
		t.Fatalf("the digest test does not know how to change a %s field", f.Type)
	}
	return w
}

// schemaDocument reads a schema file as a document.
func schemaDocument(t *testing.T, file string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return document(t, raw)
}

// compileSchema compiles a schema under its own $id, which is what catches a
// $ref that names nothing: the file is what a consumer outside this repository
// compiles, and it has to be one.
func compileSchema(t *testing.T, file string) *jsonschema.Schema {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s is not a JSON Schema document: %v", file, err)
	}
	id, _ := doc.(map[string]any)["$id"].(string)
	if id == "" {
		t.Fatalf("%s carries no $id", file)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(id, doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile(id)
	if err != nil {
		t.Fatalf("%s does not compile: %v", file, err)
	}
	return sch
}

// checkSchemaObject is one object's half of TestSchemasMatchTheStructs: the
// properties are the struct's fields, the required list is exactly what the
// encoder never omits, and the object is closed.
func checkSchemaObject(t *testing.T, where string, obj map[string]any, typ reflect.Type) {
	t.Helper()
	props := make([]string, 0)
	raw, ok := obj["properties"].(map[string]any)
	if !ok {
		t.Fatalf("%s declares no properties", where)
	}
	for name := range raw {
		props = append(props, name)
	}
	sort.Strings(props)
	if fields := jsonNames(typ); !slices.Equal(props, fields) {
		t.Fatalf("%s declares %v and %s writes %v", where, props, typ, fields)
	}

	required := make([]string, 0)
	list, ok := obj["required"].([]any)
	if !ok {
		t.Fatalf("%s declares no required list", where)
	}
	for _, name := range list {
		required = append(required, name.(string))
	}
	sort.Strings(required)
	always := without(jsonNames(typ), jsonOptional(typ))
	if !slices.Equal(required, always) {
		t.Fatalf("%s requires %v and the encoder always writes %v", where, required, always)
	}

	if closed, ok := obj["additionalProperties"].(bool); !ok || closed {
		t.Fatalf("%s is not closed: a document this release would refuse must not be described as one it reads", where)
	}
}

// checkSchemaOps is the patch schema's op vocabulary: one branch per op kind,
// each requiring the payload that kind takes — the schema's copy of the map
// Apply reads a patch by.
func checkSchemaOps(t *testing.T, where string, op map[string]any) {
	t.Helper()
	branches, ok := op["oneOf"].([]any)
	if !ok {
		t.Fatalf("%s definitions.op is not a choice of op kinds", where)
	}
	if len(branches) != len(orchestrator.OpKinds) {
		t.Fatalf("%s declares %d op branches and this release has %d ops", where, len(branches), len(orchestrator.OpKinds))
	}
	seen := make([]string, 0, len(branches))
	for _, b := range branches {
		branch, ok := b.(map[string]any)
		if !ok {
			t.Fatalf("%s has an op branch that is not an object", where)
		}
		props, ok := branch["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s has an op branch with no properties", where)
		}
		const_, ok := props["op"].(map[string]any)
		if !ok {
			t.Fatalf("%s has an op branch that does not name its kind", where)
		}
		kind, _ := const_["const"].(string)
		payload := orchestrator.OpPayload(orchestrator.OpKind(kind))
		if payload == "" {
			if orchestrator.OpKind(kind) != orchestrator.OpCompact {
				t.Fatalf("%s declares the op %q, which this release does not have", where, kind)
			}
			// The compaction carries no payload: what to drop is Compact's and
			// not the caller's, so its branch names the op and requires
			// nothing beside it.
			required := branch["required"].([]any)
			if len(required) != 1 || required[0] != "op" {
				t.Fatalf("%s declares %q requiring %v, want [op]", where, kind, required)
			}
			seen = append(seen, kind)
			continue
		}
		if _, ok := props[payload]; !ok {
			t.Fatalf("%s declares %q carrying no %s", where, kind, payload)
		}
		required := branch["required"].([]any)
		if len(required) != 2 || required[0] != "op" || required[1] != payload {
			t.Fatalf("%s declares %q requiring %v, want [op %s]", where, kind, required, payload)
		}
		seen = append(seen, kind)
	}
	sort.Strings(seen)
	kinds := make([]string, 0, len(orchestrator.OpKinds))
	for _, k := range orchestrator.OpKinds {
		kinds = append(kinds, string(k))
	}
	sort.Strings(kinds)
	if !slices.Equal(seen, kinds) {
		t.Fatalf("%s declares the ops %v and this release has %v", where, seen, kinds)
	}
}

func without(names, drop []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if !slices.Contains(drop, name) {
			out = append(out, name)
		}
	}
	return out
}
