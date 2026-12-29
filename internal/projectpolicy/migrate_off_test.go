package projectpolicy

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/policy"
)

// migrate_off_test.go holds the migration's steps that run AT a version rather
// than across two (migrateRemovedMode and migrateRetiredPauseSwitch, AB8a): a
// published member that says a spelling the vocabulary dropped — the budget mode
// observe replaced (D3009), the pause block's `mode` switch (T1 of
// docs/credsrv-on-exhausted/) — is rewritten in place, the node keeps its
// version (R4, D3025), and the `fugaro update` that runs it is the one command
// the upgrade is (CLAUDE.md).
//
// Every node here is one an installation can hold: a version-14 node this
// release's own CLI published and an administrator edited by hand, and — one
// version behind — a version-13 node the walk carries over before the same step
// reads it.

// offNode is such a node, written with the spacing and the members a published
// node carries: the block no release of this CLI models is there so the step's
// byte-for-byte promise can be pinned rather than argued.
const offNode = `{"version": 16, "budget": {"mode": "off", "per_run_usd": 5}, "allow_repos": ["github/owner/repo-a"], "future_release_block": {"escaped": "a & b <c>"}}`

// TestThePolicyMigrationRewritesOffInPlace: a published node that says the word
// is the node of F22 — the migration used to key on the version, so nothing
// reached a node already at version 10, and a node that says the word is one no
// reader of this release serves. The step rewrites it in place: the version
// stays where it is (D3025 is that no reader of version 10 breaks and no image
// is rebuilt for it), the word becomes the mode a reader serves, and every
// other byte of the owner's document survives.
func TestThePolicyMigrationRewritesOffInPlace(t *testing.T) {
	raw := []byte(offNode)

	migrated, changes, err := Migrate(raw)
	if err != nil {
		t.Fatalf("Migrate = %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want the one step that rewrites the word", changes)
	}
	if ch := changes[0]; ch.From != Version || ch.To != Version {
		t.Errorf("the step is reported as %d to %d, want it run at version %d: a node already at this version may not be reported as a version move (R4, D3025)", ch.From, ch.To, Version)
	}
	if ch := changes[0]; !strings.Contains(ch.Changed, policy.ModeObserve) {
		t.Errorf("the step's diff line %q does not name the mode the node now says", ch.Changed)
	}

	// In place means in place: the node with the one member rewritten and
	// nothing else, which is what a caller diffs and what a step that decoded
	// the node and encoded it again could not promise (it would sort the keys,
	// compact the spacing and escape the unmodelled block's & and <).
	want := bytes.Replace(raw, []byte(`"mode": "off"`), []byte(`"mode": "observe"`), 1)
	if !bytes.Equal(migrated, want) {
		t.Errorf("the migrated node is not the node with its mode rewritten:\n got %s\nwant %s", migrated, want)
	}
	if !bytes.Contains(migrated, []byte(`"future_release_block": {"escaped": "a & b <c>"}`)) {
		t.Error("the migrated node does not carry the unmodelled block's own bytes, so the step re-encoded the document rather than editing it")
	}

	p, found, err := Decode(migrated)
	if err != nil || !found || p == nil {
		t.Fatalf("the migrated node does not decode: Decode = (%v, %v, %v)", p, found, err)
	}
	if p.Version != Version {
		t.Errorf("the migrated node is version %d, want %d", p.Version, Version)
	}
	if p.Budget.Mode != policy.ModeObserve {
		t.Errorf("the migrated node's budget mode is %q, want %q", p.Budget.Mode, policy.ModeObserve)
	}
	if p.Budget.PerRunUSD != 5 {
		t.Errorf("the migrated node's per-run ceiling is %v, want the node's own 5", p.Budget.PerRunUSD)
	}

	// A fixed point: migrating the node again is the no-op, which is what keeps
	// `fugaro update` from rewriting a node it has already converged on every
	// run of it.
	again, nochanges, err := Migrate(migrated)
	if err != nil {
		t.Fatalf("Migrate(the migrated node) = %v", err)
	}
	if len(nochanges) != 0 {
		t.Errorf("Migrate(the migrated node) reported %+v, want no changes", nochanges)
	}
	if !bytes.Equal(again, migrated) {
		t.Errorf("Migrate(the migrated node) = %s, want it back byte for byte", again)
	}
}

// TestAMigratedNodeIsAValidVersion10Node: what R4 and D3025 buy is that the
// step is not a bump — a node it writes is a version-10 node a version-10
// reader serves, whether the node was already at version 10 or the walk
// carried it there first. A step that wrote any other number would leave the
// release's own reader refusing the node it had just written.
func TestAMigratedNodeIsAValidVersion10Node(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"a node already at this version", offNode},
		{"a node one version behind", `{"version": 14, "budget": {"mode": "off", "per_run_usd": 5}, "allow_repos": ["github/owner/repo-a"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			migrated, changes, err := Migrate([]byte(tc.raw))
			if err != nil {
				t.Fatalf("Migrate = %v", err)
			}
			p, found, err := Decode(migrated)
			if err != nil || !found || p == nil {
				t.Fatalf("the migrated node is not one this reader serves: Decode = (%v, %v, %v)", p, found, err)
			}
			if p.Version != Version {
				t.Errorf("the migrated node is version %d, want %d", p.Version, Version)
			}
			if p.Budget.Mode != policy.ModeObserve {
				t.Errorf("the migrated node's budget mode is %q, want %q", p.Budget.Mode, policy.ModeObserve)
			}
			if len(changes) == 0 {
				t.Fatal("the migration reported no step for a node that says the word")
			}
			if last := changes[len(changes)-1]; last.From != Version || last.To != Version {
				t.Errorf("the last step is reported as %d to %d, want the one that runs at version %d", last.From, last.To, Version)
			}
		})
	}
}

// TestAnOffNodeStillLoadsForTheMigration: the node the migration exists for is
// one the readers around it refuse — the publish door refuses the word (AB8a,
// internal/cli's TestPublishingTheOldWordIsRefused) and the node's decoder stops
// knowing it once validation moves (AB2's validBudget). The migration reads the
// mode out of the node's own bytes, before the reader is asked anything, so it
// loads the node the decoder refuses — and it is the only thing that does: no
// other reader of this package is asked to tolerate the word.
//
// The caps the block carries travel with it, because the step rewrites the mode
// member and nothing beside it: a migration that re-derived a budget block would
// be writing a policy the owner did not publish.
func TestAnOffNodeStillLoadsForTheMigration(t *testing.T) {
	raw := []byte(`{"version": 16, "budget": {"mode": "off", "per_run_usd": 5, "allowed_models": ["claude-sonnet-5"]}, "allow_repos": ["github/owner/repo-a"]}`)

	migrated, changes, err := Migrate(raw)
	if err != nil {
		t.Fatalf("the migration cannot load a node that says the word the vocabulary dropped (F22): %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want the one step that rewrites the word", changes)
	}
	p, found, err := Decode(migrated)
	if err != nil || !found || p == nil {
		t.Fatalf("the migrated node does not decode: Decode = (%v, %v, %v)", p, found, err)
	}
	if p.Budget.Mode != policy.ModeObserve {
		t.Errorf("the migrated node's budget mode is %q, want %q", p.Budget.Mode, policy.ModeObserve)
	}
	if p.Budget.PerRunUSD != 5 || p.Budget.MaxRunTokens != 0 {
		t.Errorf("the migrated node's budget block is %+v, want the node's own ceiling and no token cap the node did not state", p.Budget)
	}
	if !slices.Equal(p.Budget.AllowedModels, []string{"claude-sonnet-5"}) {
		t.Errorf("the migrated node's allowed_models = %v, want the list the node carried", p.Budget.AllowedModels)
	}
}

// pauseOffNode is the other spelling the step above reaches: a node whose pause
// block turns pausing off the way version 12 spelled it. The unmodelled block is
// there for the byte-for-byte promise, as in offNode.
const pauseOffNode = `{"version": 16, "pause": {"mode": "off", "wait_in_job": "5m"}, "allow_repos": ["github/owner/repo-a"], "future_release_block": {"escaped": "a & b <c>"}}`

// TestThePauseSwitchIsRewrittenInPlace: `mode: off` and `on_exhausted: [halt]`
// are one policy — the service halts rather than suspends either way (D3853) —
// so the member version 12 spelled the halt with is retired by writing the list
// in its own place, and a node that carries it converges without its version
// moving (T1 of docs/credsrv-on-exhausted/).
//
// The step runs at a version rather than across two for migrateRemovedMode's
// reason: version 12's node is carried over by a shape-free step, so a node
// already migrated keeps whatever the block says and the switch is reached here
// or nowhere — while `fugaro update` is the one command the upgrade is.
func TestThePauseSwitchIsRewrittenInPlace(t *testing.T) {
	raw := []byte(pauseOffNode)

	migrated, changes, err := Migrate(raw)
	if err != nil {
		t.Fatalf("Migrate = %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want the one step that retires the switch", changes)
	}
	ch := changes[0]
	if ch.From != Version || ch.To != Version {
		t.Errorf("the step is reported as %d to %d, want it run at version %d: the switch left the format without a bump (T1)", ch.From, ch.To, Version)
	}
	if !strings.Contains(ch.Changed, "on_exhausted") || !strings.Contains(ch.Changed, PauseStepHalt) {
		t.Errorf("the step's diff line %q does not name the list and the step the node now says", ch.Changed)
	}

	// In place means in place: the switch member replaced by the list and every
	// other byte of the owner's document left where it was.
	want := bytes.Replace(raw, []byte(`"mode": "off"`), []byte(`"on_exhausted": ["halt"]`), 1)
	if !bytes.Equal(migrated, want) {
		t.Errorf("the migrated node is not the node with its switch rewritten:\n got %s\nwant %s", migrated, want)
	}
	if !bytes.Contains(migrated, []byte(`"future_release_block": {"escaped": "a & b <c>"}`)) {
		t.Error("the migrated node does not carry the unmodelled block's own bytes, so the step re-encoded the document rather than editing it")
	}

	p, found, err := Decode(migrated)
	if err != nil || !found || p == nil {
		t.Fatalf("the migrated node does not decode: Decode = (%v, %v, %v)", p, found, err)
	}
	if p.Version != Version {
		t.Errorf("the migrated node is version %d, want %d", p.Version, Version)
	}
	if !slices.Equal(p.Pause.OnExhaustedSteps(), []string{PauseStepHalt}) {
		t.Errorf("the migrated node's pause.on_exhausted = %v, want [%s]: the halt the switch meant", p.Pause.OnExhaustedSteps(), PauseStepHalt)
	}
	if p.Pause.Mode != "" {
		t.Errorf("the migrated node's pause.mode = %q, want the member retired", p.Pause.Mode)
	}
	if p.Pause.WaitInJob != "5m" {
		t.Errorf("the migrated node's pause.wait_in_job = %q, want the node's own 5m", p.Pause.WaitInJob)
	}

	// A fixed point: a repeat `fugaro update` republishes nothing, because the
	// node it left carries no member the step reads.
	again, nochanges, err := Migrate(migrated)
	if err != nil {
		t.Fatalf("Migrate(the migrated node) = %v", err)
	}
	if len(nochanges) != 0 {
		t.Errorf("Migrate(the migrated node) reported %+v, want no changes", nochanges)
	}
	if !bytes.Equal(again, migrated) {
		t.Errorf("Migrate(the migrated node) = %s, want it back byte for byte", again)
	}
}

// TestThePauseSwitchIsDroppedWhereItSaidOn: `mode: on` is the pausing every
// release has done — the same answer an absent member gives — so the step takes
// the member out and leaves the block's other members where they are. The block
// then reads exactly as OnExhaustedSteps answers for one that states nothing.
func TestThePauseSwitchIsDroppedWhereItSaidOn(t *testing.T) {
	raw := []byte(`{"version": 16, "pause": {"mode": "on", "min_pause": "10m", "max_pause": "2h"}, "allow_repos": ["github/owner/repo-a"]}`)

	migrated, changes, err := Migrate(raw)
	if err != nil {
		t.Fatalf("Migrate = %v", err)
	}
	if len(changes) != 1 || changes[0].From != Version {
		t.Fatalf("changes = %+v, want the one step that runs at version %d", changes, Version)
	}
	want := bytes.Replace(raw, []byte(`"mode": "on", `), nil, 1)
	if !bytes.Equal(migrated, want) {
		t.Errorf("the migrated node is not the node with its switch dropped:\n got %s\nwant %s", migrated, want)
	}
	p, found, err := Decode(migrated)
	if err != nil || !found || p == nil {
		t.Fatalf("the migrated node does not decode: Decode = (%v, %v, %v)", p, found, err)
	}
	if p.Pause.Mode != "" {
		t.Errorf("the migrated node's pause.mode = %q, want the member retired", p.Pause.Mode)
	}
	if !slices.Equal(p.Pause.OnExhaustedSteps(), []string{PauseStepPause}) {
		t.Errorf("the migrated node's pause.on_exhausted = %v, want the [%s] a block that states none reads as", p.Pause.OnExhaustedSteps(), PauseStepPause)
	}
	if p.Pause.MinPause != "10m" || p.Pause.MaxPause != "2h" {
		t.Errorf("the migrated node's durations = (%q, %q), want the node's own (10m, 2h)", p.Pause.MinPause, p.Pause.MaxPause)
	}
}

// TestThePauseSwitchIsReachedThroughTheWalk: the same step reaches a node one
// version behind, because Migrate runs the at-version steps after the chain has
// carried it over. A node the middle of the walk leaves at an earlier version is
// the case the at-version step exists for rather than a step across two: the
// steps from 14 leave the pause block alone, so the switch travels over it
// untouched and is retired here.
func TestThePauseSwitchIsReachedThroughTheWalk(t *testing.T) {
	raw := []byte(`{"version": 14, "pause": {"mode": "off"}, "allow_repos": ["github/owner/repo-a"]}`)

	migrated, changes, err := Migrate(raw)
	if err != nil {
		t.Fatalf("Migrate = %v", err)
	}
	if len(changes) != Version-14+1 {
		t.Fatalf("changes = %+v, want the version moves and the step that retires the switch", changes)
	}
	if last := changes[len(changes)-1]; last.From != Version || last.To != Version {
		t.Errorf("the last step is reported as %d to %d, want the one that runs at version %d", last.From, last.To, Version)
	}
	p, found, err := Decode(migrated)
	if err != nil || !found || p == nil {
		t.Fatalf("the migrated node does not decode: Decode = (%v, %v, %v)", p, found, err)
	}
	if p.Version != Version {
		t.Errorf("the migrated node is version %d, want %d", p.Version, Version)
	}
	if !slices.Equal(p.Pause.OnExhaustedSteps(), []string{PauseStepHalt}) {
		t.Errorf("the migrated node's pause.on_exhausted = %v, want [%s]", p.Pause.OnExhaustedSteps(), PauseStepHalt)
	}
}

// TestAHaltKeepsTheDurationsTheSwitchWasAcceptedWith: the halt a migrating node
// becomes reads neither min_pause nor max_pause — that is what accepted them
// beside `mode: off` (the block's doc, contract-pause.md) — so the step must not
// turn a node this release served into one ValidPause refuses. A block whose
// written pair is out of order is the case: it is accepted while the switch says
// off, and it is still accepted once the list says halt (HaltsOnExhaustion).
func TestAHaltKeepsTheDurationsTheSwitchWasAcceptedWith(t *testing.T) {
	raw := []byte(`{"version": 12, "pause": {"mode": "off", "wait_in_job": "45m", "min_pause": "8h", "max_pause": "20m"}, "allow_repos": ["github/owner/repo-a"]}`)

	migrated, _, err := Migrate(raw)
	if err != nil {
		t.Fatalf("Migrate = %v: the pair is one this release accepts beside a halt", err)
	}
	p, found, err := Decode(migrated)
	if err != nil || !found || p == nil {
		t.Fatalf("the migrated node is not one this reader serves: Decode = (%v, %v, %v)", p, found, err)
	}
	if !p.Pause.HaltsOnExhaustion() {
		t.Errorf("the migrated block = %+v, want one that can only halt", p.Pause)
	}
	if p.Pause.MinPause != "8h" || p.Pause.MaxPause != "20m" || p.Pause.WaitInJob != "45m" {
		t.Errorf("the migrated node's durations = (%q, %q, %q), want the node's own", p.Pause.WaitInJob, p.Pause.MinPause, p.Pause.MaxPause)
	}
}
