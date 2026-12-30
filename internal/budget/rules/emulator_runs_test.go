//go:build firebase

package rules

// The paired device's read of `outcomes` (mobile identity-pairing task J1,
// finding F30, decision D2797, O3 answered by the owner on 2026-11-18), against
// the two documents a phone really meets: the generation the release behind
// deployed, where the outcome node carries no read at all, and the one this
// binary deploys, where it carries `USER` alone. The emulator is the only place
// the claim can be made — the golden reads the same template's text — and it is
// the one the task's acceptance names: a paired device's token reads `outcomes`
// and keeps its read of `spend/$day/runs/$slug/$run`, nothing wider, so the
// phone can derive a run that is still going as a run entry with no outcome.
//
// The document behind is testdata/rules.generation6.json, the frozen copy the
// neighbours use, and neither it nor generation 7 carries a read here: the node
// was a run's write and nothing else from generation 3 on (the older fixture is
// the one on disk, and the claim under test is about a read that appears only in
// this binary's document).

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
)

func TestEmulatorRunsADeviceReadsOutcomes(t *testing.T) {
	previous, err := os.ReadFile("testdata/rules.generation6.json")
	if err != nil {
		t.Fatalf("reading the generation-6 fixture: %v", err)
	}
	current, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	h := newHarnessWithRules(t, previous)

	// Today, this project's repository, and two runs of it: one that has
	// finished (the record the view reads) and one that is still going (the run
	// the phone has to name by its spend entry alone, which is the whole point
	// of the grant — it has no outcome to read).
	day := budget.Day(time.Now())
	const slug = "aurora-app"
	const finished, running = "20261119-100000-ab12", "20261119-130000-cd34"
	outcome := budget.PathOutcome(day, slug, finished)

	// The write half is the run's and does not move: the run files its own
	// outcome under the document behind, which is what puts a record at the node
	// for the read cases below to be about. A write is not enough to read it
	// back — that is the gap J1 closes — so the phone's read of the very node
	// the run just wrote is what the old document refuses.
	h.mustAllow(h.run(slug, finished), "the run's own outcome under the document behind, filed once as it ends",
		map[string]any{outcome: anOutcome()})

	alice := h.phone(mbAlice)
	// The positive control, and it is the acceptance's parenthetical: the
	// device's read of `spend/$day/runs/$slug/$run` is older than this change
	// (generation 2's family, `RUN || USER`) and survives it. A phone under the
	// old document reads a running run's spend and not its record.
	h.set(budget.PathSpendRun(day, slug, running), map[string]any{"reserved": 1, "spent": 0})
	h.mustRead(alice, budget.PathSpendRun(day, slug, running))
	h.mustReadDenied(alice, outcome)

	// The generation this binary deploys, put there the way `fugaro update` puts
	// one: the same database, the same namespace, one document later. The wipe
	// takes the outcome, the spend node and the device allowlist with it, so the
	// run files again, the day counter is written again, and alice pairs again
	// (her token is unchanged; `fugaro pair` writes the node USER requires).
	h.wipe()
	h.deployRules(current)
	h.mustAllow(h.run(slug, finished), "the run's own outcome under this binary's document", map[string]any{outcome: anOutcome()})
	h.set(budget.PathSpendRun(day, slug, running), map[string]any{"reserved": 1, "spent": 0})
	h.pairDevice(mbAlice)

	// The acceptance: the paired device reads the run's outcome, and the child
	// under it, which is what an RTDB read grant on the node does — it cascades
	// down and no further.
	h.mustRead(alice, outcome)
	h.mustRead(alice, outcome+"/status")

	// Nothing wider. The two parents of the granted node are not granted, so
	// the app reads a run it can already name and no list of days or runs; the
	// run's own ledger is still the run's, which is the row the acceptance
	// spells out; and the grant is the *claim's*, so an account with no device
	// node reads none of it (D166) — the node's presence is what admits a
	// phone, and the read does not slip past it.
	h.mustReadDenied(alice, "outcomes")
	h.mustReadDenied(alice, "outcomes/"+budget.DayKey(day))
	h.mustReadDenied(alice, "outcomes/"+budget.DayKey(day)+"/"+slug)
	h.mustReadDenied(alice, budget.PathRun(slug, finished))
	h.mustReadDenied(h.unpaired(mbBob), outcome)

	// And it is a read, not a write, on either node: the outcome is the run's to
	// file once and the ledger is the run's to move, so the phone that can read
	// them writes neither.
	h.mustDeny(alice, "a phone filing an outcome", map[string]any{outcome: anOutcome()})
	h.mustDeny(alice, "a phone rewriting an outcome's status", map[string]any{outcome + "/status": "failed"})
	h.mustDeny(alice, "a phone deleting an outcome", map[string]any{outcome: nil})
	h.mustDeny(alice, "a phone writing the run's ledger", map[string]any{budget.PathRun(slug, finished) + "/reserved": 1})

	// The run's own reach did not widen with the device's: `USER` alone is the
	// grant, and a run token carries no mu claim, so the parent the run never
	// read is still refused to it.
	h.mustReadDenied(h.run(slug, finished), "outcomes")
}

// TestEmulatorRunsADeviceListsLiveRuns: generation 13's grant against the
// document of the release behind and this binary's. A paired phone lists every
// live run of its project and writes none; an unpaired or revoked one reads
// nothing; and a run's own read did not widen with the phone's.
func TestEmulatorRunsADeviceListsLiveRuns(t *testing.T) {
	previous, err := os.ReadFile("testdata/rules.generation12.json")
	if err != nil {
		t.Fatalf("reading the generation-12 fixture: %v", err)
	}
	current, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	h := newHarnessWithRules(t, previous)
	const slug, other = "aurora-app", "aurora-web"
	const run, second = "20261229-100000-ab12", "20261229-110000-cd34"
	entry := map[string]any{"repo": "aurora/app", "title": "Fix the login page", "stage": "review", "requestedBy": "alice@example.invalid"}
	agent := budget.PathAgent(slug, run)

	h.mustAllow(h.run(slug, run), "a run registering under the document behind", map[string]any{agent: entry})
	alice := h.phone(mbAlice)
	h.mustReadDenied(alice, "agents")
	h.mustReadDenied(alice, agent)

	// `fugaro update` deploys the new document under the run: its entry and its
	// writes stand.
	h.deployRules(current)
	h.mustAllow(h.run(slug, run), "the run in flight moving its stage", map[string]any{agent + "/stage": "fix"})
	h.mustAllow(h.run(other, second), "another repository's run registering", map[string]any{budget.PathAgent(other, second): entry})

	for _, p := range []string{"agents", "agents/" + slug, agent, budget.PathAgent(other, second) + "/title"} {
		h.mustRead(alice, p)
		h.mustReadDenied(h.unpaired(mbBob), p)
	}

	h.mustDeny(alice, "a phone registering a run", map[string]any{budget.PathAgent(slug, "20261229-120000-ef56"): entry})
	h.mustDeny(alice, "a phone rewriting a run's stage", map[string]any{agent + "/stage": "done"})
	h.mustDeny(alice, "a phone deleting a run", map[string]any{agent: nil})
	h.mustReadDenied(alice, "runs")
	h.mustReadDenied(alice, budget.PathRun(slug, run))

	c := h.run(slug, run)
	h.mustRead(c, agent)
	for _, p := range []string{"agents", "agents/" + slug, budget.PathAgent(other, second)} {
		h.mustReadDenied(c, p)
	}

	h.unpairDevice(mbAlice)
	h.mustReadDenied(alice, "agents")
	h.mustReadDenied(alice, agent)
}

// anOutcome is a well-formed outcome record: the two fields the node's
// validator requires, with `requestedBy` naming the token's own rb (RBOK).
func anOutcome() map[string]any {
	return map[string]any{"status": "succeeded", "requestedBy": "alice@example.invalid"}
}

// TestEmulatorRunsContextRepos: the registry entry's contextRepos list at the
// database (D3705, plan task FL1). A run reads the repositories beside the one
// it writes, and the runner writes their names on its entry; what this proves
// is that the deployed document admits that write and bounds it — an object
// keyed by index below MaxContextRepos, each value a short string — instead of
// refusing a field the writer needs or storing a list the reader never bounded.
//
// The document behind is this binary's own, which is the point: the field is an
// optional child of the entry (like `recipe`), so it ships with no rules-version
// bump and no migration.
func TestEmulatorRunsContextRepos(t *testing.T) {
	h := newHarness(t)
	const slug, run = "aurora-app", "20261205-100000-ab12"
	c := h.run(slug, run)
	agent := budget.PathAgent(slug, run)

	h.mustAllow(c, "a run's entry naming two context repositories", map[string]any{agent: map[string]any{
		"repo":         "aurora/web",
		"requestedBy":  "alice@example.invalid",
		"contextRepos": map[string]any{"0": "aurora/db", "1": "aurora/api"},
	}})
	h.mustRead(c, agent)

	// A leaf write at an admitted index, the runner's heartbeat shape.
	h.mustAllow(c, "one context repository at index 0", map[string]any{agent + "/contextRepos/0": "aurora/db"})

	// The bound is MaxContextRepos keys, 0..4 (token.MaxContextRepos): the fifth
	// is the last admitted, the sixth is refused.
	full := map[string]any{}
	for i := 0; i < MaxContextRepos; i++ {
		full[strconv.Itoa(i)] = "aurora/repo" + strconv.Itoa(i)
	}
	h.mustAllow(c, "a list of exactly MaxContextRepos", map[string]any{agent: map[string]any{
		"repo": "aurora/web", "requestedBy": "alice@example.invalid", "contextRepos": full,
	}})
	h.mustDeny(c, "a list one over MaxContextRepos", map[string]any{agent + "/contextRepos/" + strconv.Itoa(MaxContextRepos): "aurora/extra"})

	// A scalar in the list's place, a value that is not a string, and an index
	// that is not one of the bound's keys are each something the reader could
	// not use, so the database refuses them rather than storing them.
	h.mustDeny(c, "a scalar contextRepos", map[string]any{agent + "/contextRepos": "aurora/db"})
	h.mustDeny(c, "a context repository that is not a string", map[string]any{agent + "/contextRepos/0": 7})
	h.mustDeny(c, "a context repository at an index past the bound", map[string]any{agent + "/contextRepos/9": "aurora/db"})

	// The list is the run's own entry's, so the run token is what writes and
	// reads it and no other run's token reaches it.
	h.mustDeny(h.run(slug, "20261205-110000-cd34"), "another run's context list", map[string]any{agent + "/contextRepos/0": "aurora/db"})
	// RBOK, like every other child of the entry (`recipe` beside it): a token
	// for this run whose rb names a different launcher writes none of it.
	h.mustDeny(h.as(claims{slug: slug, run: run, rb: "mallory@example.invalid"}), "another launcher's context list", map[string]any{agent + "/contextRepos/0": "aurora/db"})
}
