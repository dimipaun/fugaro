package orchestrator_test

import (
	"bytes"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/task"
)

// The two heads these tests write into a ledger, as a provider reports them:
// forty lower-hex characters, which is what git writes and what the ledger
// accepts.
const (
	headA = "9f2c1ab4d5e60718293a4b5c6d7e8f9012345678"
	headB = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"
)

// hexHead is the shape a head in the ledger has: lower hex, possibly
// abbreviated, as the validator and the schema both state it. Bitbucket
// reports twelve characters, which is why the floor is not forty.
var hexHead = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// step is one move on the ladder. The rung it leaves is the zero Rung on the
// first move — an item entering the ladder — as the document spells "none".
func step(from, to escalation.Rung, reason escalation.Reason, at time.Time, head string) orchestrator.Transition {
	return orchestrator.Transition{From: from, To: to, Reason: reason, At: at.UTC(), HeadSHA: head}
}

// ledger is a ledger whose EnteredAt is the last transition's own time, which
// is the one invariant the validator states about the two halves of the block.
func ledger(rung escalation.Rung, outer int, transitions ...orchestrator.Transition) orchestrator.Escalation {
	e := orchestrator.Escalation{Rung: rung, OuterAttempts: outer, Transitions: transitions}
	if len(transitions) > 0 {
		e.EnteredAt = transitions[len(transitions)-1].At
	}
	return e
}

// withLedger is s with the ledger an earlier release wrote on one item.
func withLedger(t *testing.T, s orchestrator.State, id string, e orchestrator.Escalation) orchestrator.State {
	t.Helper()
	s = s.Clone()
	for i := range s.WorkItems {
		if s.WorkItems[i].ID == id {
			s.WorkItems[i].Escalation = &e
		}
	}
	if err := orchestrator.ValidateState(s); err != nil {
		t.Fatal(err)
	}
	return s
}

// escalationAt is the ledger a document carries on one of its work items.
func escalationAt(t *testing.T, doc map[string]any, i int) map[string]any {
	t.Helper()
	e, ok := workItemAt(t, doc, i)["escalation"].(map[string]any)
	if !ok {
		t.Fatalf("the work item %d carries no escalation", i)
	}
	return e
}

// lastTransition is the transition the ledger ends on: the one whose time the
// block's entered-at is.
func lastTransition(t *testing.T, e map[string]any) map[string]any {
	t.Helper()
	list, ok := e["transitions"].([]any)
	if !ok || len(list) == 0 {
		t.Fatal("the ledger carries no transition")
	}
	return list[len(list)-1].(map[string]any)
}

// chainOf is n transitions one after another on one rung: the shape the bound
// tests need, where what matters is the count and not the moves.
func chainOf(n int) []any {
	transitions := make([]any, 0, n)
	from := ""
	for range n {
		tr := map[string]any{"to": "R0", "reason": "rebase", "at": "2026-11-07T07:00:00Z"}
		if from != "" {
			tr["from"] = from
		}
		transitions = append(transitions, tr)
		from = "R0"
	}
	return transitions
}

// TestStateEscalationRoundTrip is the ledger as a document: what the daemon
// writes is what this release reads back, field for field, and the schema
// describes the block the encoder writes rather than a shape near it.
//
// Mutation: drop the Escalation field from WorkItem (or its json tag) and the
// block comes back empty; widen the schema's escalation object and the fixture
// stops being the document it describes.
func TestStateEscalationRoundTrip(t *testing.T) {
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	s := stateWithAQueuedItem(t, now)
	s = withLedger(t, s, "wi-1", ledger(
		escalation.R2, 2,
		step("", escalation.R0, escalation.ReasonRebase, now, headA),
		step(escalation.R0, escalation.R2, escalation.ReasonAttempts, now.Add(time.Hour), ""),
	))

	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatalf("a state carrying a ledger does not encode: %v", err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatalf("a state carrying a ledger does not decode: %v", err)
	}
	got := back.WorkItems[0].Escalation
	if got == nil {
		t.Fatal("the ledger the daemon wrote came back as nothing at all")
	}
	if got.Rung != escalation.R2 || got.OuterAttempts != 2 {
		t.Fatalf("the ledger came back at rung %s with %d ladder runs, want R2 and 2", got.Rung, got.OuterAttempts)
	}
	if !got.EnteredAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("the ledger entered its rung at %s, want the last transition's own time %s", got.EnteredAt, now.Add(time.Hour))
	}
	if len(got.Transitions) != 2 {
		t.Fatalf("the ledger came back with %d transitions, want the two that were written", len(got.Transitions))
	}
	if got.Transitions[0].HeadSHA != headA || got.Transitions[0].Reason != escalation.ReasonRebase {
		t.Fatalf("the first transition came back as %+v", got.Transitions[0])
	}
	if got.Transitions[1].From != escalation.R0 || got.Transitions[1].To != escalation.R2 || got.Transitions[1].Reason != escalation.ReasonAttempts {
		t.Fatalf("the second transition came back as %+v", got.Transitions[1])
	}

	// Both documents the schema is about: the fixture, which carries a ledger,
	// and the one just written by this release.
	sch := compileSchema(t, "../../schemas/orchestrator-state.schema.json")
	for _, tc := range []struct {
		name string
		raw  []byte
	}{{"the fixture", readFixture(t)}, {"a state this release wrote", raw}} {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(doc); err != nil {
			t.Errorf("%s is not a document the schema accepts: %v", tc.name, err)
		}
	}
}

// TestValidateEscalationBounds is the ledger as a document this release reads
// back: a rung or a reason it has never heard of, a chain with a gap in it, a
// block whose halves disagree, and a ledger past its own bounds are all
// refused where they are read rather than carried into a daemon that would act
// on them.
//
// Mutation: drop any check in validateEscalation and the case that names it
// stops failing; move MaxEscalationTransitions or MaxOuterAttempts and the
// boundary case after the table does.
func TestValidateEscalationBounds(t *testing.T) {
	raw := readFixture(t)
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, map[string]any)
		want   error
	}{
		{"more transitions than the ledger may hold", func(_ *testing.T, e map[string]any) {
			e["transitions"] = chainOf(orchestrator.MaxEscalationTransitions + 1)
		}, orchestrator.ErrTooLarge},
		{"more ladder runs than an item may spend", func(_ *testing.T, e map[string]any) {
			e["outer_attempts"] = orchestrator.MaxOuterAttempts + 1
		}, orchestrator.ErrTooLarge},
		{"a negative count of ladder runs", func(_ *testing.T, e map[string]any) {
			e["outer_attempts"] = -1
		}, orchestrator.ErrTooLarge},
		{"a ledger with no transition at all", func(_ *testing.T, e map[string]any) {
			delete(e, "transitions")
		}, orchestrator.ErrInvalid},
		{"a chain with a gap in it", func(t *testing.T, e map[string]any) {
			lastTransition(t, e)["from"] = "R1"
		}, orchestrator.ErrInvalid},
		{"a rung that is not one", func(_ *testing.T, e map[string]any) {
			e["rung"] = "R9"
		}, orchestrator.ErrInvalid},
		{"a reason that is not one", func(t *testing.T, e map[string]any) {
			lastTransition(t, e)["reason"] = "the reviewer asked for it"
		}, orchestrator.ErrInvalid},
		{"a head that is not a git object name", func(t *testing.T, e map[string]any) {
			lastTransition(t, e)["head_sha"] = "refs/heads/retry-loop"
		}, orchestrator.ErrInvalid},
		{"a rung the last transition never entered", func(_ *testing.T, e map[string]any) {
			e["rung"] = "R4"
		}, orchestrator.ErrInvalid},
		{"an entered-at that is not the last transition's time", func(_ *testing.T, e map[string]any) {
			e["entered_at"] = "2026-11-07T08:00:00Z"
		}, orchestrator.ErrInvalid},
		{"no time it entered its rung", func(_ *testing.T, e map[string]any) {
			delete(e, "entered_at")
		}, orchestrator.ErrInvalid},
		{"a transition with no time", func(t *testing.T, e map[string]any) {
			delete(lastTransition(t, e), "at")
		}, orchestrator.ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := document(t, raw)
			tc.mutate(t, escalationAt(t, doc, 0))
			if _, err := orchestrator.DecodeState(remarshal(t, doc)); !errors.Is(err, tc.want) {
				t.Fatalf("a document with %s decoded: err = %v, want %v", tc.name, err, tc.want)
			}
		})
	}

	// A bound is a bound and not a wall one short of it: a ledger holding
	// exactly MaxEscalationTransitions, at exactly MaxOuterAttempts, is one
	// this release reads.
	doc := document(t, raw)
	e := escalationAt(t, doc, 0)
	e["transitions"] = chainOf(orchestrator.MaxEscalationTransitions)
	e["rung"] = "R0"
	e["outer_attempts"] = orchestrator.MaxOuterAttempts
	e["entered_at"] = "2026-11-07T07:00:00Z"
	if _, err := orchestrator.DecodeState(remarshal(t, doc)); err != nil {
		t.Fatalf("a ledger at exactly its bounds did not decode: %v", err)
	}
}

// TestStateV1MigratesToV2 is the raise the ladder's ledger needed: the release
// that added it wrote schema version 2, a node written by the release before it
// — version 1, and the version 0 node before the schema carried a version at
// all — is raised by Migrate, and the raise is the whole of it. It is what
// makes `fugaro update` the whole upgrade: the daemon runs Migrate on its own
// state at start-up (internal/cli), so a person runs one command and nothing
// else. A later release's own step sits above these in the same chain, and what
// this test holds is that the steps below the current version still run.
//
// Mutation: leave Migrate at 0 -> 1 and a version 1 node is refused as a
// version this release does not read.
func TestStateV1MigratesToV2(t *testing.T) {
	if orchestrator.SchemaVersion < 2 {
		t.Fatalf("this release writes schema version %d, and the ladder's ledger was added in 2", orchestrator.SchemaVersion)
	}
	current, err := orchestrator.DecodeState(readFixture(t))
	if err != nil {
		t.Fatalf("the fixture is not a state this release reads: %v", err)
	}

	doc := document(t, readFixture(t))
	doc["schema_version"] = 1
	previous := remarshal(t, doc)

	raised, err := orchestrator.DecodeState(previous)
	if err != nil {
		t.Fatalf("a node from the release before this one did not decode: %v", err)
	}
	if raised.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Fatalf("the node came back at schema version %d, want %d", raised.SchemaVersion, orchestrator.HeldSchemaVersion)
	}

	// Nothing but the version moved: the ledger on the item is the one that was
	// there, the approval stands, and the digest it binds is the same — the
	// ledger is bookkeeping, so an update does not revoke a person's go.
	if raised.Rev != current.Rev || len(raised.WorkItems) != len(current.WorkItems) || len(raised.Intents) != len(current.Intents) {
		t.Fatalf("the raise changed more than the version: rev %d -> %d, %d items -> %d, %d intents -> %d",
			current.Rev, raised.Rev, len(current.WorkItems), len(raised.WorkItems), len(current.Intents), len(raised.Intents))
	}
	was, is := current.WorkItems[0].Escalation, raised.WorkItems[0].Escalation
	if is == nil || !reflect.DeepEqual(*was, *is) {
		t.Fatalf("the ledger did not survive the raise: %+v, want %+v", is, was)
	}
	if got, want := orchestrator.SpecDigest(raised.WorkItems[0]), orchestrator.SpecDigest(current.WorkItems[0]); got != want {
		t.Fatalf("the migrated item digests to %s and the one it came from to %s", got, want)
	}
	if raised.WorkItems[0].Approved == nil {
		t.Fatal("the raise dropped the approval the item carried")
	}

	// One call from the version before the ladder kept its ledger, and one call
	// from the version before the schema carried a version: Migrate steps, and
	// the daemon's start-up does not have to know which node it found.
	direct, changed := orchestrator.Migrate(mustDecode(t, previous, false))
	if !changed || direct.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("Migrate over a version 1 node: changed = %v, version = %d", changed, direct.SchemaVersion)
	}
	doc["schema_version"] = 0
	oldest := remarshal(t, doc)
	both, changed := orchestrator.Migrate(mustDecode(t, oldest, false))
	if !changed || both.SchemaVersion != orchestrator.SchemaVersion {
		t.Fatalf("Migrate over a version 0 node: changed = %v, version = %d", changed, both.SchemaVersion)
	}
	if _, err := orchestrator.DecodeState(oldest); err != nil {
		t.Fatalf("a node from before the schema carried a version did not decode: %v", err)
	}
}

// TestStateV3MigratesToV4 is the raise the reports job's read needed (E12,
// F27): the release that gave the ledger the item's repository and the run its
// last move was about wrote schema version 4, and a version 3 node — a ledger
// carrying the four fields the block had until then — comes back with those
// two names filled in from the item the block sits on. Nothing else of the
// ledger moves, and a block that already names either value keeps it.
//
// Mutation: drop the 3 -> 4 step from Migrate and a version 3 node is refused
// as a version this release does not read; drop fillEscalationV3 and the two
// names stay empty, which is a ledger the reports job cannot place.
func TestStateV3MigratesToV4(t *testing.T) {
	if orchestrator.SchemaVersion < 4 {
		t.Fatalf("this release writes schema version %d, and the ledger's two names were added in 4", orchestrator.SchemaVersion)
	}
	current, err := orchestrator.DecodeState(readFixture(t))
	if err != nil {
		t.Fatalf("the fixture is not a state this release reads: %v", err)
	}
	doc := document(t, readFixture(t))
	doc["schema_version"] = 3
	block := escalationAt(t, doc, 0)
	delete(block, "repo")
	delete(block, "run_id")

	raised, err := orchestrator.DecodeState(remarshal(t, doc))
	if err != nil {
		t.Fatalf("a node from the release before this one did not decode: %v", err)
	}
	if raised.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Fatalf("the node came back at schema version %d, want %d", raised.SchemaVersion, orchestrator.HeldSchemaVersion)
	}
	w := raised.WorkItems[0]
	if w.Escalation == nil {
		t.Fatal("the raise dropped the ledger")
	}
	if e := w.Escalation; e.Repo != w.Repo || e.RunID != w.RunID {
		t.Fatalf("the raised ledger is on %q and names the run %q; the item it sits on says %q and %q",
			e.Repo, e.RunID, w.Repo, w.RunID)
	}
	if e := w.Escalation; e.Rung != escalation.R2 || e.OuterAttempts != 2 || len(e.Transitions) != 2 {
		t.Fatalf("the raise changed the ledger itself: rung %s, %d ladder runs, %d transitions", e.Rung, e.OuterAttempts, len(e.Transitions))
	}
	// The ledger is bookkeeping (G12): filling the two names does not move the
	// spec digest, so a standing approval survives the update.
	if got, want := orchestrator.SpecDigest(w), orchestrator.SpecDigest(current.WorkItems[0]); got != want {
		t.Fatalf("the migrated item digests to %s and the one it came from to %s", got, want)
	}
	if w.Approved == nil {
		t.Fatal("the raise dropped the approval the item carried")
	}

	// A block that already names either value keeps it: this release's own
	// ledger has both, and neither is overwritten with a guess.
	doc = document(t, readFixture(t))
	doc["schema_version"] = 3
	block = escalationAt(t, doc, 0)
	block["repo"] = "owner/other"
	block["run_id"] = "20261107-074500-5c0d"
	kept, err := orchestrator.DecodeState(remarshal(t, doc))
	if err != nil {
		t.Fatalf("a version 3 node that already names them did not decode: %v", err)
	}
	if e := kept.WorkItems[0].Escalation; e == nil || e.Repo != "owner/other" || e.RunID != "20261107-074500-5c0d" {
		t.Fatalf("the raise overwrote a name the ledger already carried: %+v", e)
	}
}

// TestOldDaemonStopsOnNewerVersion is the direction that must stop rather than
// guess. A node written by a release after this one is refused — the daemon
// reports an update being due and writes nothing — and the same is true of a
// ledger this release's vocabulary cannot place: a rung its ladder has never
// heard of, or a field a later release added to the block, is refused rather
// than read as the nearest thing to it.
//
// Mutation: make the version check "different" rather than "newer" and the
// raise of TestStateV1MigratesToV2 fails; drop the closed vocabularies and a
// rung from a later release is read as the zero rung.
func TestOldDaemonStopsOnNewerVersion(t *testing.T) {
	doc := document(t, readFixture(t))
	doc["schema_version"] = orchestrator.SchemaVersion + 1
	future := remarshal(t, doc)

	if _, err := orchestrator.DecodeState(future); !errors.Is(err, orchestrator.ErrSchemaVersion) {
		t.Fatalf("a node from a later release decoded: err = %v, want %v", err, orchestrator.ErrSchemaVersion)
	}
	if _, err := orchestrator.DecodeState(future); err == nil || !strings.Contains(err.Error(), "this release writes") {
		t.Fatalf("the refusal does not name the version this release writes: %v", err)
	}
	if again, changed := orchestrator.Migrate(mustDecode(t, future, false)); changed || again.SchemaVersion != orchestrator.SchemaVersion+1 {
		t.Fatalf("Migrate touched a node from a later release: changed = %v, version = %d", changed, again.SchemaVersion)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, map[string]any)
	}{
		{"a rung this release's ladder has never heard of", func(t *testing.T, e map[string]any) {
			e["rung"] = "R9"
		}},
		{"a field a later release added to the block", func(t *testing.T, e map[string]any) {
			e["judge"] = "blocked on the flaky test"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := document(t, readFixture(t))
			tc.mutate(t, escalationAt(t, doc, 0))
			_, err := orchestrator.DecodeState(remarshal(t, doc))
			if !errors.Is(err, orchestrator.ErrInvalid) {
				t.Fatalf("a document with %s decoded: err = %v, want %v", tc.name, err, orchestrator.ErrInvalid)
			}
		})
	}
}

// TestEscalationNotInSpecDigest is what makes the ladder usable at all: the
// ledger is bookkeeping, so the ladder acting on an item does not move the
// spec digest and does not take a standing approval away. The alternative is a
// daemon that asks a person for a go on work they already approved, every time
// the ladder moves (D2042).
//
// Mutation: drop escalation from bookkeepingFields and the first half fails;
// clear Approved when a ledger lands and the second half does.
func TestEscalationNotInSpecDigest(t *testing.T) {
	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	base := workItemOf("wi-1")
	digest := orchestrator.SpecDigest(base)

	for _, tc := range []struct {
		name string
		e    orchestrator.Escalation
	}{
		{"the first move on the ladder", ledger(escalation.R0, 1,
			step("", escalation.R0, escalation.ReasonRebase, now, headA))},
		{"a stronger pass", ledger(escalation.R2, 2,
			step("", escalation.R0, escalation.ReasonRebase, now, headA),
			step(escalation.R0, escalation.R2, escalation.ReasonAttempts, now.Add(time.Hour), ""))},
		{"a merge with follow-ups", ledger(escalation.R3, 3,
			step("", escalation.R0, escalation.ReasonRebase, now, headA),
			step(escalation.R0, escalation.R2, escalation.ReasonAttempts, now.Add(time.Hour), ""),
			step(escalation.R2, escalation.R3, escalation.ReasonR2Findings, now.Add(2*time.Hour), headB))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := base
			e := tc.e
			w.Escalation = &e
			if got := orchestrator.SpecDigest(w); got != digest {
				t.Fatalf("the ledger moved the spec digest: %s, want %s", got, digest)
			}
		})
	}

	// The fixture's own approval is the digest of its item, ledger and all: the
	// ledger it carries is not part of the spec the person read.
	fixture, err := orchestrator.DecodeState(readFixture(t))
	if err != nil {
		t.Fatalf("the fixture is not a state this release reads: %v", err)
	}
	if fixture.WorkItems[0].Escalation == nil {
		t.Fatal("the fixture carries no ledger, so it does not prove the digest leaves one out")
	}
	if got := orchestrator.SpecDigest(fixture.WorkItems[0]); got != fixture.WorkItems[0].Approved.SpecDigest {
		t.Fatalf("the fixture's item digests to %s and the approval it carries binds %s", got, fixture.WorkItems[0].Approved.SpecDigest)
	}

	// And the approval itself survives the daemon writing the ledger, which is
	// the thing the digest rule is for.
	approved, digest := approvedState(t, now)
	next := withLedger(t, approved, "wi-1", ledger(escalation.R0, 1,
		step("", escalation.R0, escalation.ReasonRebase, now, headA)))
	if next.WorkItems[0].Approved == nil {
		t.Fatal("the ladder moving took a standing approval away")
	}
	if got := next.WorkItems[0].Approved.SpecDigest; got != digest {
		t.Fatalf("the standing approval binds %s after the ladder moved and %s before", got, digest)
	}
}

// TestLedgerHoldsNoPromptOrDiff is G8: the ledger is a record of moves, not a
// place text sits. Its shape is the first half — there is no field a prompt, a
// finding or a diff could be written into — and its values are the second:
// every string is a value of a closed vocabulary, a server time, a git object
// name, an owner/name repository or a run id, and anything else is refused
// rather than stored. The last two are the names the reports job's read made
// necessary (E12, F27), and they are held to their shapes for the same reason
// as the rest.
//
// Mutation: add a free-text field to Transition (say a summary) and the shape
// check fails; drop KnownReason from the validator and a finding is stored in
// the reason field; drop the repository or the run-id check and the two cases
// below store a sentence and a path.
func TestLedgerHoldsNoPromptOrDiff(t *testing.T) {
	if got, want := jsonNames(reflect.TypeOf(orchestrator.Transition{})), []string{"at", "from", "head_sha", "reason", "to"}; !slices.Equal(got, want) {
		t.Fatalf("a transition writes %v, and the ledger's fields are %v: nothing else may sit in one", got, want)
	}
	if got, want := jsonNames(reflect.TypeOf(orchestrator.Escalation{})), []string{"entered_at", "outer_attempts", "repo", "run_id", "rung", "transitions"}; !slices.Equal(got, want) {
		t.Fatalf("a ledger writes %v, and its fields are %v", got, want)
	}

	// The fixture's ledger is walked value by value: a string that is none of
	// the kinds below would be text this document has nowhere to put.
	e := escalationAt(t, document(t, readFixture(t)), 0)
	if rung, _ := e["rung"].(string); !escalation.KnownRung(escalation.Rung(rung)) {
		t.Errorf("the ledger is at %q, which is not a rung", rung)
	}
	if at, _ := e["entered_at"].(string); !isServerTime(at) {
		t.Errorf("the ledger entered its rung at %q, which is not a server time", at)
	}
	if repo, _ := e["repo"].(string); repo != "" {
		if _, err := task.CanonicalRepo(repo); err != nil {
			t.Errorf("the ledger is on %q, which is not an owner/name repository", repo)
		}
	}
	if id, _ := e["run_id"].(string); id != "" && !task.ValidRunID(id) {
		t.Errorf("the ledger names the run %q, which is not a run id", id)
	}
	for i, raw := range e["transitions"].([]any) {
		tr := raw.(map[string]any)
		for _, name := range []string{"from", "to"} {
			if v, ok := tr[name].(string); ok && !escalation.KnownRung(escalation.Rung(v)) {
				t.Errorf("the transition %d has %s %q, which is not a rung", i+1, name, v)
			}
		}
		if v, _ := tr["reason"].(string); !escalation.KnownReason(escalation.Reason(v)) {
			t.Errorf("the transition %d is %q, which is not a reason code", i+1, v)
		}
		if v, _ := tr["at"].(string); !isServerTime(v) {
			t.Errorf("the transition %d is stamped %q, which is not a server time", i+1, v)
		}
		if v, ok := tr["head_sha"].(string); ok && !hexHead.MatchString(v) {
			t.Errorf("the transition %d names the head %q, which is not a git object name", i+1, v)
		}
	}

	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, map[string]any)
	}{
		{"a reason that is the finding itself", func(t *testing.T, e map[string]any) {
			lastTransition(t, e)["reason"] = "the reviewer said the retry loop leaks a file descriptor"
		}},
		{"a rung that is a sentence", func(_ *testing.T, e map[string]any) {
			e["rung"] = "escalate to the strong model"
		}},
		{"a head that is a branch name", func(t *testing.T, e map[string]any) {
			lastTransition(t, e)["head_sha"] = "refs/heads/retry-loop"
		}},
		{"a repository that is a sentence", func(_ *testing.T, e map[string]any) {
			e["repo"] = "the repository the reviewer was looking at"
		}},
		{"a run id that is a path", func(_ *testing.T, e map[string]any) {
			e["run_id"] = "../../runs/20261107-090000-abcd"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := document(t, readFixture(t))
			tc.mutate(t, escalationAt(t, doc, 0))
			if _, err := orchestrator.DecodeState(remarshal(t, doc)); !errors.Is(err, orchestrator.ErrInvalid) {
				t.Fatalf("a document with %s decoded: err = %v, want %v", tc.name, err, orchestrator.ErrInvalid)
			}
		})
	}
}

// isServerTime reports whether s is a time this document writes.
func isServerTime(s string) bool {
	at, err := time.Parse(time.RFC3339, s)
	return err == nil && !at.IsZero()
}

// TestStatePreviousVersionConverges is the whole of the update, end to end: a
// node written by the release before this one — version 1, and no ledger
// anywhere, because that release had none — is read by this one, comes back at
// version 2 with everything it carried intact, and is written back in a form
// that is read as it stands. A second read changes nothing, so `fugaro update`
// converges an installation rather than rewriting its node on every start-up.
//
// Mutation: drop the Migrate call from DecodeState and the first read is
// refused; make Migrate stamp the version without reading the document and the
// round trip below stops being byte for byte the same.
func TestStatePreviousVersionConverges(t *testing.T) {
	doc := document(t, readFixture(t))
	doc["schema_version"] = 1
	for _, raw := range listAt(t, doc, "work_items") {
		delete(raw.(map[string]any), "escalation")
	}
	previous := remarshal(t, doc)
	if bytes.Contains(previous, []byte("escalation")) {
		t.Fatal("the document still carries a ledger, so it is not a node from the release before this one")
	}
	before := mustDecode(t, previous, false)

	converged, err := orchestrator.DecodeState(previous)
	if err != nil {
		t.Fatalf("a node from the previous release did not decode: %v", err)
	}
	if converged.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Fatalf("the node came back at schema version %d, want %d", converged.SchemaVersion, orchestrator.HeldSchemaVersion)
	}
	for i, w := range converged.WorkItems {
		if w.Escalation != nil {
			t.Fatalf("the item %d came back carrying a ledger, and the release before this one wrote none", i)
		}
	}
	if converged.Rev != before.Rev || len(converged.WorkItems) != len(before.WorkItems) ||
		len(converged.Intents) != len(before.Intents) || len(converged.Decisions) != len(before.Decisions) {
		t.Fatalf("the raise changed more than the version: rev %d -> %d, %d items -> %d, %d intents -> %d",
			before.Rev, converged.Rev, len(before.WorkItems), len(converged.WorkItems), len(before.Intents), len(converged.Intents))
	}
	if got, want := orchestrator.SpecDigest(converged.WorkItems[0]), orchestrator.SpecDigest(before.WorkItems[0]); got != want {
		t.Fatalf("the migrated item digests to %s and the one it came from to %s", got, want)
	}
	if converged.WorkItems[0].Approved == nil || !converged.WorkItems[0].Approved.At.Equal(before.WorkItems[0].Approved.At) {
		t.Fatalf("the approval the node carried came back as %+v", converged.WorkItems[0].Approved)
	}

	written, err := orchestrator.EncodeState(converged)
	if err != nil {
		t.Fatalf("the converged node does not encode: %v", err)
	}
	again, err := orchestrator.DecodeState(written)
	if err != nil {
		t.Fatalf("the node this release writes is not one it reads: %v", err)
	}
	if again.SchemaVersion != converged.SchemaVersion {
		t.Fatal("a node this release wrote is still being migrated, so every start-up would rewrite it")
	}
	rewritten, err := orchestrator.EncodeState(again)
	if err != nil {
		t.Fatalf("the converged node does not encode a second time: %v", err)
	}
	if !bytes.Equal(written, rewritten) {
		t.Fatalf("the node keeps changing as it is read:\nfirst  %s\nsecond %s", written, rewritten)
	}

}

// rebased is the ledger of an item whose cheap step is spent: it is at rung 0,
// and the transition records the head the rebase ran at, which is what stops
// the ladder from rebasing that head again.
func rebased(now time.Time, head string, outer int) *orchestrator.Escalation {
	e := ledger(escalation.R0, outer, step("", escalation.R0, escalation.ReasonRebase, now.Add(-time.Hour), head))
	return &e
}

// itemAt is one work item of a state a test read back.
func itemAt(t *testing.T, s orchestrator.State, id string) orchestrator.WorkItem {
	t.Helper()
	w, ok := s.Item(id)
	if !ok {
		t.Fatalf("the node carries no work item %q", id)
	}
	return w
}
