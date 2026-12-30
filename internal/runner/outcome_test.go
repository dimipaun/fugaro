package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// The mode's thresholds decide which findings block, inside Decide
// (docs/rigor-modes/implementation-plan.md T3.1; reconciliation.md D4, D7,
// D9). These tests hold the one change in the plan that can make a pull
// request ready that was not ready before, in both directions: what a mode
// tolerates, and that Critical — and every run whose filing cannot carry a
// tolerated finding — tolerates nothing at all.

// optedIn is a repository that named a level of its own, which is D9's first
// condition for filing a tolerated finding and therefore for tolerating one.
// The level is the scalar shorthand a repository's file may still write: an
// empty rigor: block names none and is no opt-in from release B on (XB3).
var optedIn = rigor.Config{Repo: rigor.Pro}

// The scores the table reads, as the reviewer writes them: three anchored
// axes and a class (D2). Risk is likelihood × impact, which is the axis every
// mode's floor is stated against.
var (
	// risk 3: below Startup's floor and below Pro's, so both tolerate it on
	// the risk axis alone. Its fix cost is 1, so it never reaches Pro's escape
	// — that case is rareExpensive, not this one.
	tiny = rigor.Score{Likelihood: 1, Impact: 3, FixCost: 1, Class: rigor.Correctness}
	// risk 4, which Pro blocks at, and the one finding Pro's escape is for:
	// likelihood 1 and fix cost 4 are the edges that sentence names, "at most
	// 1" and "4 or more" (table.go).
	rareExpensive = rigor.Score{Likelihood: 1, Impact: 4, FixCost: 4, Class: rigor.Correctness}
	// risk 4: Pro's floor itself, at a likelihood the escape does not reach.
	small = rigor.Score{Likelihood: 2, Impact: 2, FixCost: 1, Class: rigor.Correctness}
	// risk 9: above every on-axis floor.
	big = rigor.Score{Likelihood: 3, Impact: 3, FixCost: 2, Class: rigor.Correctness}
	// risk 1 with an ordinary class: the same axes as catastrophic below, so
	// the pair of rows says the override reads the class and not the numbers.
	// It is the mildest finding the scale carries, which is what Hotfix's rows
	// use — Hotfix tolerates the set POC does.
	benign = rigor.Score{Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Correctness}
	// the spec's severity override: risk 1, and catastrophic by its class.
	catastrophic = rigor.Score{Likelihood: 1, Impact: 1, FixCost: 1, Class: rigor.Security}
	// a finding the reviewer left unscored, which is the zero Score (D3, D4).
	unscored = rigor.Score{}
)

// TestDecideByMode is the headline test: for each mode, what a round whose
// findings it tolerates decides, and what one it does not decides. The
// Critical rows are today's behaviour, held here so a later edit that moves
// them is caught rather than argued about (implementation-plan §5).
func TestDecideByMode(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	fail := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true}
	dirty := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", Passed: true}
	cases := []struct {
		name     string
		records  []verify.Record
		mode     rigor.Rigor
		round    int
		verdict  string
		findings []rigor.Score
		ready    bool
		reason   string
	}{
		// Critical tolerates nothing: every row here is Decide's answer
		// before modes existed, reason string included.
		{"critical blocks what every other mode tolerates", []verify.Record{pass}, rigor.Critical, 2, "changes", []rigor.Score{small, small, small}, false, "review round 2 still has 3 findings"},
		{"critical blocks pro's rare expensive escape", []verify.Record{pass}, rigor.Critical, 2, "changes", []rigor.Score{rareExpensive}, false, "review round 2 still has 1 finding"},
		{"critical blocks an unscored finding", []verify.Record{pass}, rigor.Critical, 2, "changes", []rigor.Score{unscored}, false, "review round 2 still has 1 finding"},
		{"critical with nothing left is still a draft", []verify.Record{pass}, rigor.Critical, 2, "changes", nil, false, "review round 2 still has 0 findings"},

		{"startup tolerates below its floor", []verify.Record{pass}, rigor.Startup, 2, "changes", []rigor.Score{small}, true, "review round 2 left 1 finding, tolerated at startup"},
		{"startup tolerates a whole round", []verify.Record{pass}, rigor.Startup, 3, "changes", []rigor.Score{small, tiny, rareExpensive}, true, "review round 3 left 3 findings, tolerated at startup"},
		{"startup blocks at its floor", []verify.Record{pass}, rigor.Startup, 2, "changes", []rigor.Score{big}, false, "review round 2 still has 1 finding"},
		{"startup blocks the one finding it does not tolerate", []verify.Record{pass}, rigor.Startup, 2, "changes", []rigor.Score{small, big}, false, "review round 2 still has 2 findings"},
		{"startup blocks the severity override", []verify.Record{pass}, rigor.Startup, 2, "changes", []rigor.Score{catastrophic}, false, "review round 2 still has 1 finding"},

		{"pro tolerates below its floor", []verify.Record{pass}, rigor.Pro, 2, "changes", []rigor.Score{tiny}, true, "review round 2 left 1 finding, tolerated at pro"},
		{"pro tolerates the rare expensive case", []verify.Record{pass}, rigor.Pro, 2, "changes", []rigor.Score{rareExpensive}, true, "review round 2 left 1 finding, tolerated at pro"},
		{"pro blocks at its floor", []verify.Record{pass}, rigor.Pro, 2, "changes", []rigor.Score{small}, false, "review round 2 still has 1 finding"},

		// Hotfix's row is empty like POC's — "only findings that make the fix
		// wrong or unsafe block" is the same set once catastrophic is read the
		// way the spec reads it — so a benign finding is tolerated there too.
		// Its row is the only one that is both Tolerated and Deferred (D30),
		// which is why the run-level test beside this one is about Hotfix: the
		// tolerated round makes the pull request ready *and* is the second item
		// the run files.
		{"hotfix tolerates a benign finding", []verify.Record{pass}, rigor.Hotfix, 2, "changes", []rigor.Score{benign}, true, "review round 2 left 1 finding, tolerated at hotfix"},
		{"hotfix blocks the severity override", []verify.Record{pass}, rigor.Hotfix, 2, "changes", []rigor.Score{catastrophic}, false, "review round 2 still has 1 finding"},

		// POC files nothing — its account is its pull request body's own
		// line (D30) — so D9 leaves it nothing to tolerate.
		{"poc files nothing so it tolerates nothing", []verify.Record{pass}, rigor.POC, 2, "changes", []rigor.Score{small}, false, "review round 2 still has 1 finding"},
		// A mode the table does not hold blocks on everything: the zero Mode
		// a record written before the mode existed carries, and a name that
		// arrived unparsed (F3).
		{"a mode the table does not know blocks on everything", []verify.Record{pass}, rigor.Rigor("wild"), 2, "changes", []rigor.Score{tiny}, false, "review round 2 still has 1 finding"},

		// The gates Decide already had outrank the mode: a tolerated round
		// is still a draft when the run did not verify it.
		{"a failing test outranks the mode", []verify.Record{fail}, rigor.Startup, 2, "changes", []rigor.Score{small}, false, "tests failing on the final commit"},
		{"no clean test outranks the mode", []verify.Record{dirty}, rigor.Startup, 2, "changes", []rigor.Score{small}, false, ReasonNoVerifiedTest},
		{"no verdict outranks the mode", []verify.Record{pass}, rigor.Startup, 2, "", []rigor.Score{small}, false, "no review verdict"},
		{"a shipped round is ready whatever the mode", []verify.Record{pass}, rigor.Critical, 1, "ship", nil, true, ""},
	}
	for _, tc := range cases {
		var last *runstore.ReviewSummary
		if tc.verdict != "" {
			last = &runstore.ReviewSummary{Round: tc.round, Verdict: tc.verdict, Findings: len(tc.findings)}
		}
		dec := decide(tc.records, "abc", last, findingsPolicyOf(optedIn, "", tc.mode, tc.round, tc.findings, ""), nil)
		ready, reason := dec.Ready, dec.Reason
		if ready != tc.ready || reason != tc.reason {
			t.Errorf("%s: Decide = %v %q, want %v %q", tc.name, ready, reason, tc.ready, tc.reason)
		}
	}
}

// TestDecideAtTheStop is the owner's ruling of 2026-11-08 read through Decide
// (item 3): a run whose review rounds are spent, or whose clock has reached the
// configured share of its budget, does not stay a draft because a finding is
// left — its mode accepts what the last round left, the run is ready and the
// reason says which half of the stop rule ended the review. The stop widens the
// mode's own row and nothing else: the gates above the verdict still hold, a
// mode whose row names no stop keeps the draft it always had, and the findings
// no mode accepts at its stop are the catastrophic ones.
func TestDecideAtTheStop(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	fail := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true}
	dirty := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", Passed: true}
	// A finding above every axis of Startup's ordinary row and below the
	// override: risk 9 blocks a round, and at the stop it is exactly what
	// "merge as-is, follow up the rest" accepts.
	overStartupsFloor := rigor.Score{Likelihood: 3, Impact: 3, FixCost: 1, Class: rigor.Correctness}
	// Impact 5 with an ordinary class: catastrophic reads the axis, so this
	// blocks in a round and at the stop alike, and the stop accepts nothing the
	// override covers.
	impactFive := rigor.Score{Likelihood: 1, Impact: 5, FixCost: 1, Class: rigor.Correctness}
	dataLoss := rigor.Score{Likelihood: 1, Impact: 2, FixCost: 1, Class: rigor.DataLoss}
	cases := []struct {
		name     string
		records  []verify.Record
		cfg      rigor.Config
		mode     rigor.Rigor
		findings []rigor.Score
		at       string
		owner    *runstore.OwnerDecisions
		ready    bool
		reason   string
	}{
		// Startup's at-the-stop row is stopCatastrophic, so a round it would
		// have bought another fix round for is accepted once the rounds are
		// gone — the whole point of the ruling, and of the run merging as-is.
		{"startup accepts a finding its rounds block on", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{overStartupsFloor}, runstore.StopRoundsSpent, nil, true, "review round 2 left 1 finding, accepted at startup (rounds spent)"},
		{"startup accepts a whole round at the time threshold", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{overStartupsFloor, small, tiny}, runstore.StopTimeThreshold, nil, true, "review round 2 left 3 findings, accepted at startup (time threshold)"},
		{"startup blocks impact 5 at the stop", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{impactFive}, runstore.StopRoundsSpent, nil, false, "review round 2 still has 1 finding"},
		// A round the mode's own rule lets through is the round's own answer and
		// not the stop's, whatever the clock or the rounds did: the stop renames
		// nothing the mode already decided, and its reason is the tolerance's.
		{"a round startup tolerates reads as a tolerance at the stop", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{tiny}, runstore.StopRoundsSpent, nil, true, "review round 2 left 1 finding, tolerated at startup"},
		{"a round pro tolerates below its floor reads as a tolerance at the stop", []verify.Record{pass}, optedIn, rigor.Pro, []rigor.Score{tiny}, runstore.StopTimeThreshold, nil, true, "review round 2 left 1 finding, tolerated at pro"},
		// The stop is the mode's, and a task that named a mode is a run in that
		// mode: D9's opt-in is about filing an item, and the stop files none.
		{"a task-named startup accepts without the repository opting in", []verify.Record{pass}, rigor.Config{}, rigor.Startup, []rigor.Score{overStartupsFloor}, runstore.StopRoundsSpent, nil, true, "review round 2 left 1 finding, accepted at startup (rounds spent)"},
		{"poc accepts at its stop too", []verify.Record{pass}, optedIn, rigor.POC, []rigor.Score{overStartupsFloor}, runstore.StopRoundsSpent, nil, true, "review round 2 left 1 finding, accepted at poc (rounds spent)"},

		// The catastrophic finding is the one no stop row accepts, whichever
		// half of the rule ended the run: the reason is the count's own, and
		// the pull request stays a draft.
		{"startup blocks the severity override at the stop", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{catastrophic}, runstore.StopRoundsSpent, nil, false, "review round 2 still has 1 finding"},
		{"startup blocks a data loss class at the stop", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{dataLoss}, runstore.StopTimeThreshold, nil, false, "review round 2 still has 1 finding"},
		{"startup blocks a finding it cannot read at the stop", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{unscored}, runstore.StopRoundsSpent, nil, false, "review round 2 still has 1 finding"},
		{"a catastrophic finding blocks beside an accepted one", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{overStartupsFloor, catastrophic}, runstore.StopRoundsSpent, nil, false, "review round 2 still has 2 findings"},
		{"hotfix blocks a security class at the stop", []verify.Record{pass}, optedIn, rigor.Hotfix, []rigor.Score{catastrophic}, runstore.StopRoundsSpent, nil, false, "review round 2 still has 1 finding"},

		// Pro and Critical name no stop row, so the draft stopDraft is their
		// answer: they stop and finalize, and the reason is the count's own.
		{"pro keeps its draft at the stop", []verify.Record{pass}, optedIn, rigor.Pro, []rigor.Score{small}, runstore.StopRoundsSpent, nil, false, "review round 2 still has 1 finding"},
		{"critical keeps its draft at the stop", []verify.Record{pass}, optedIn, rigor.Critical, []rigor.Score{small}, runstore.StopTimeThreshold, nil, false, "review round 2 still has 1 finding"},
		{"a mode the table does not know keeps its draft", []verify.Record{pass}, optedIn, rigor.Rigor("wild"), []rigor.Score{tiny}, runstore.StopRoundsSpent, nil, false, "review round 2 still has 1 finding"},

		// The gates above the verdict outrank the stop, exactly as they outrank
		// the mode's ordinary tolerance: a run that stopped is not a run that
		// verified, and a question only the owner can answer is not a finding.
		{"a failing test outranks the stop", []verify.Record{fail}, optedIn, rigor.Startup, []rigor.Score{overStartupsFloor}, runstore.StopRoundsSpent, nil, false, "tests failing on the final commit"},
		{"no clean test outranks the stop", []verify.Record{dirty}, optedIn, rigor.Startup, []rigor.Score{overStartupsFloor}, runstore.StopRoundsSpent, nil, false, ReasonNoVerifiedTest},
		{"an owner decision outranks the stop", []verify.Record{pass}, optedIn, rigor.Startup, []rigor.Score{overStartupsFloor}, runstore.StopRoundsSpent, runstore.NewOwnerDecisions([]runstore.OwnerDecision{{Summary: "clear the licence with legal"}}), false, ownerWaitingReason(1)},
	}
	for _, tc := range cases {
		last := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: len(tc.findings)}
		dec := decide(tc.records, "abc", last, findingsPolicyOf(tc.cfg, "", tc.mode, 2, tc.findings, tc.at), tc.owner)
		ready, reason := dec.Ready, dec.Reason
		if ready != tc.ready || reason != tc.reason {
			t.Errorf("%s: Decide = %v %q, want %v %q", tc.name, ready, reason, tc.ready, tc.reason)
		}
	}
}

// TestDecideUnscoredFindingBlocksEveryMode is D4: a reviewer that stops
// emitting scores must not turn a strict mode into a lenient one, so a
// finding the table cannot read blocks wherever it appears — including beside
// one the same mode tolerates once it is scored.
func TestDecideUnscoredFindingBlocksEveryMode(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	last := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 2}
	for _, mode := range rigor.Rigors {
		dec := decide([]verify.Record{pass}, "abc", last, findingsPolicyOf(optedIn, "", mode, 2, []rigor.Score{unscored, small}, ""), nil)
		ready, reason := dec.Ready, dec.Reason
		if ready || reason != "review round 2 still has 2 findings" {
			t.Errorf("%s: an unscored finding was tolerated: Decide = %v %q", mode, ready, reason)
		}
	}
}

// TestDecideStopBlockingNamesTheLevelThatLeftTheCatastrophicFinding is the
// stop's one exception read across the run's levels rather than across the one
// round Decide is given (item 1's "every remaining finding that is not
// catastrophic"): the round readiness reads is the highest enabled level's, so
// an enabled level under it that left a finding no mode's stop row takes is a
// draft whose reason names that level. The count's own reason would point a
// reader at the deciding round, which holds nothing blocking, which is why this
// case exists at all.
func TestDecideStopBlockingNamesTheLevelThatLeftTheCatastrophicFinding(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	// Startup at its stop accepts this round whole; the run is a draft because
	// of what the level under it left, and the reason has to say so.
	last := &runstore.ReviewSummary{Round: 1, Verdict: "changes", Findings: 1}
	accepted := rigor.Score{Likelihood: 3, Impact: 3, FixCost: 1, Class: rigor.Correctness}
	for _, tc := range []struct {
		name     string
		blocking []runstore.ReviewSummary
		reason   string
	}{
		{"one level", []runstore.ReviewSummary{{Round: 1, Verdict: "changes", Findings: 3, Tier: runstore.TierSenior, Head: "0123456789abcdef0123456789abcdef01234567"}},
			"review level 2 left a finding the stop does not accept in round 1 on 0123456, so the pull request is a draft"},
		{"two levels", []runstore.ReviewSummary{
			{Round: 2, Verdict: "changes", Findings: 1, Tier: runstore.TierSenior, Head: "0123456789abcdef0123456789abcdef01234567"},
			{Round: 3, Verdict: "changes", Findings: 2, Tier: runstore.TierAdversarial},
		}, "review level 2 left a finding the stop does not accept in round 2 on 0123456 and review level 3 left a finding the stop does not accept in round 3, so the pull request is a draft"},
	} {
		pol := findingsPolicyOf(optedIn, "", rigor.Startup, 1, []rigor.Score{accepted}, runstore.StopRoundsSpent)
		pol.StopBlocking = tc.blocking
		dec := decide([]verify.Record{pass}, "abc", last, pol, nil)
		ready, reason, class := dec.Ready, dec.Reason, dec.Class
		if ready || reason != tc.reason {
			t.Errorf("%s: Decide = %v %q, want a draft %q", tc.name, ready, reason, tc.reason)
		}
		if class != failure.ReviewNotConverged {
			t.Errorf("%s: class = %q, want %q", tc.name, class, failure.ReviewNotConverged)
		}
	}
	// Without it, the same round and policy are the acceptance itself.
	pol := findingsPolicyOf(optedIn, "", rigor.Startup, 1, []rigor.Score{accepted}, runstore.StopRoundsSpent)
	if !decide([]verify.Record{pass}, "abc", last, pol, nil).Ready {
		t.Error("startup did not accept the round it stopped on, so the case above proves nothing")
	}
}

// TestDecideToleratesOnlyWhatTheRunCanFile is D9: a mode may not tolerate a
// finding it cannot file, so tolerance is taken only for a repository that
// opted in and a mode whose rigor.Files row files what it tolerates. Every
// other run decides by the count on the record, exactly as it did before
// modes existed.
func TestDecideToleratesOnlyWhatTheRunCanFile(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	last := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 1}
	for _, tc := range []struct {
		name      string
		cfg       rigor.Config
		mode      rigor.Rigor
		tolerated bool
	}{
		{"a repository that configured a mode", optedIn, rigor.Startup, true},
		{"a repository that configured pro", optedIn, rigor.Pro, true},
		{"a repository that configured hotfix", optedIn, rigor.Hotfix, true},
		{"a project layer that set a rigor default", rigor.Config{Project: rigor.Pro}, rigor.Pro, true},
		{"a repository that configured poc", optedIn, rigor.POC, false},
		{"a repository that configured critical", optedIn, rigor.Critical, false},
		{"a repository that configured nothing", rigor.Config{}, rigor.Pro, false},
	} {
		dec := decide([]verify.Record{pass}, "abc", last, findingsPolicyOf(tc.cfg, "", tc.mode, 2, []rigor.Score{tiny}, ""), nil)
		ready, reason := dec.Ready, dec.Reason
		if ready != tc.tolerated {
			t.Errorf("%s: Decide = %v %q, want tolerated %v", tc.name, ready, reason, tc.tolerated)
			continue
		}
		want := "review round 2 still has 1 finding"
		if tc.tolerated {
			want = "review round 2 left 1 finding, tolerated at " + string(tc.mode)
		}
		if reason != want {
			t.Errorf("%s: reason = %q, want %q", tc.name, reason, want)
		}
	}
}

// TestDecideBlocksAPolicyItCannotPlace: a split that is not the round the
// record counts is a policy that cannot decide, and one that cannot decide
// blocks (F3, D4) rather than tolerating a round nothing measured.
func TestDecideBlocksAPolicyItCannotPlace(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	last := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 1}
	for _, tc := range []struct {
		name string
		pol  FindingsPolicy
	}{
		{"a split from another round", findingsPolicyOf(optedIn, "", rigor.Startup, 1, []rigor.Score{tiny}, "")},
		{"a split from fewer findings than the record counts", findingsPolicyOf(optedIn, "", rigor.Startup, 2, nil, "")},
	} {
		dec := decide([]verify.Record{pass}, "abc", last, tc.pol, nil)
		ready, reason := dec.Ready, dec.Reason
		if ready || reason != "review round 2 still has 1 finding" {
			t.Errorf("%s: Decide = %v %q, want false with the count's own reason", tc.name, ready, reason)
		}
	}
}

// TestToleratedRecordKeepsWhatTheModeLetThrough is T3.4 at the runner: the
// record keeps the findings the mode let through — each with the reviewer's
// own words for it, the word for its score and the mode that tolerated it —
// and nothing at all when the mode tolerated none (D9, F19). The blocking
// finding of the same round is not in it, and the titles are the tolerated
// findings' own, which is what pairs the split back with the round.
func TestToleratedRecordKeepsWhatTheModeLetThrough(t *testing.T) {
	findings := []Finding{
		{Severity: "minor", Summary: "the retry loop has no backoff", Likelihood: 1, Impact: 3, FixCost: 2, Class: "correctness"},
		{Severity: "major", Summary: "the handler ignores the error", Likelihood: 4, Impact: 4, FixCost: 2, Class: "correctness"},
		{Severity: "minor", Summary: "a long comment restates the function", Likelihood: 2, Impact: 2, FixCost: 1, Class: "cosmetic"},
	}
	r := &run{lastSenior: seniorRound{Round: 2, Findings: findings}}
	pol := findingsPolicyOf(optedIn, "", rigor.Startup, 2, scoresOf(findings), "")
	// The deciding round is the second argument because the stop reads it and
	// these policies carry no stop: nil is the whole of what they ask it for.
	got := r.toleratedRecord(pol, nil)
	want := []runstore.ToleratedFinding{
		{Title: "the retry loop has no backoff", Label: rigor.Nit, Mode: rigor.Startup, Likelihood: 1, Impact: 3, FixCost: 2, Class: rigor.Correctness},
		{Title: "a long comment restates the function", Label: rigor.Low, Mode: rigor.Startup, Likelihood: 2, Impact: 2, FixCost: 1, Class: rigor.Cosmetic},
	}
	if got == nil || !reflect.DeepEqual(got.Findings, want) {
		t.Fatalf("toleratedRecord = %+v, want %+v", got, want)
	}
	if got.Total != 2 {
		t.Errorf("total = %d, want the 2 findings the mode tolerated", got.Total)
	}

	// A reviewer's words are agent text on a record the repository can read,
	// so what is stored is redacted like everything else the run publishes.
	const secret = "super-secret-token"
	r.addSecret(secret)
	r.lastSenior.Findings = []Finding{{Summary: "the token " + secret + " is logged", Likelihood: 1, Impact: 1, FixCost: 1, Class: "correctness"}}
	got = r.toleratedRecord(findingsPolicyOf(optedIn, "", rigor.Startup, 2, scoresOf(r.lastSenior.Findings), ""), nil)
	if got == nil || strings.Contains(got.Findings[0].Title, secret) {
		t.Fatalf("toleratedRecord left a credential in the record: %+v", got)
	}

	// A mode that tolerates nothing — and every run whose filing cannot carry
	// a tolerated finding — writes no block at all (D9).
	for _, tc := range []struct {
		name string
		cfg  rigor.Config
		mode rigor.Rigor
	}{
		{"critical tolerates nothing", optedIn, rigor.Critical},
		{"poc files nothing so it tolerates nothing", optedIn, rigor.POC},
		{"a repository that configured nothing", rigor.Config{}, rigor.Pro},
	} {
		if pol := findingsPolicyOf(tc.cfg, "", tc.mode, 2, scoresOf(findings), ""); r.toleratedRecord(pol, nil) != nil {
			t.Errorf("%s: the record kept findings the mode did not tolerate", tc.name)
		}
	}
}

// TestOutcomeReadsTheScoredFields pins the seam between the reviewer's
// finding and the table: the three anchored axes and the class are read, and
// the free-form severity word beside them is not (D2).
func TestOutcomeReadsTheScoredFields(t *testing.T) {
	got := scoresOf([]Finding{
		{Severity: "blocker", Likelihood: 2, Impact: 3, FixCost: 4, Class: "maintainability", Summary: "x"},
		{Severity: "blocker", Summary: "unscored"},
	})
	want := []rigor.Score{
		{Likelihood: 2, Impact: 3, FixCost: 4, Class: rigor.Maintainability},
		{},
	}
	if len(got) != len(want) {
		t.Fatalf("scoresOf = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("scoresOf[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// The raise a run's mode takes during the run decides readiness, and names
// itself in the reason (docs/rigor-modes/implementation-plan.md T3.5; D22,
// D19). A raise the run's own diff made — at D22's round moment, or at
// finalize — is a mode the review round the run ends on was not necessarily
// held at, and the reason a reader gets says which mode, which rule and which
// moment. A run whose mode never rose is unchanged, and so is a repository
// that configured no rigor at all.

// The findings these cases split on, as the reviewer writes them: risk 4 is
// below Startup's floor and blocks at Critical, and risk 9 is above every
// on-axis floor (the same two scores as `small` and `big` above).
var (
	riskThree = Finding{Likelihood: 1, Impact: 3, FixCost: 1, Class: "correctness", Summary: "the message names the raw id"}
	riskFour  = Finding{Likelihood: 2, Impact: 2, FixCost: 1, Class: "correctness", Summary: "the handler ignores the error"}
	riskNine  = Finding{Likelihood: 3, Impact: 3, FixCost: 2, Class: "correctness", Summary: "the retry loop never stops"}
)

// raisedBase is a repository whose base branch carries block as its rigor
// configuration, with the rest of a valid fugaro.yaml around it: the mode's
// configuration comes from the base branch (D25), so the block has to be in
// the remote's fugaro.yaml rather than in a layer a test hands the run.
// raisedBase is the remote such a run clones and the project layer that carries
// what the repository's file may no longer decide: `block` is a rigor: block as
// a test writes it, and since S1 (D3237) the level and the areas are the
// project's, so the block moves into the layer and the file is written without
// it (testutil.FixturePins).
func raisedBase(t *testing.T, block string) (remote, layer string) {
	t.Helper()
	testutil.IsolateGit(t)
	const head = "version: 1\nproject: aurora\ngit: { provider: github }\n"
	const tail = "workflows:\n  server: { commands: { build: make, test: make test } }\n"
	file, layer := testutil.FixturePins(head+block+tail, config.LiftedKeyPaths())
	return testutil.NewRemote(t, map[string]string{"README.md": "hello\n", "fugaro.yaml": file}), layer
}

// rigorLayerSpec is a task carrying the layer a fixture's lifted keys moved to
// (testutil.FixturePins): nil for a fixture that named none of them.
func rigorLayerSpec(spec *task.Spec, layer string) *task.Spec {
	if layer != "" {
		spec.ProjectLayer = &task.ProjectLayer{SHA256: config.LayerSum([]byte(layer)), YAML: layer}
	}
	return spec
}

// raisedCase is one run's inputs: the repository's rigor block, the paths the
// task declared (`fugaro run --path`), the paths the run's own work measured,
// the last senior review round's findings, and the moments after bootstrap to
// resolve the mode at, in D22's order.
type raisedCase struct {
	block    string
	declared []string
	paths    []string
	findings []Finding
	// deferred is the round's judge-deferred findings, as the loop keeps them
	// beside the round's own (T-TR7b, seniorRound.Deferred). It is empty for a
	// case whose round no judge was asked about.
	deferred []rigor.Score
	moments  []string
}

// raisedRun is one run whose mode is resolved at D22's first moment from the
// paths the case declares and then at each moment it names, from the paths its
// work measured. Its last senior review is round 2, carrying findings, which is
// the round Decide reads.
func raisedRun(t *testing.T, tc raisedCase) *run {
	t.Helper()
	remote, layer := raisedBase(t, tc.block)
	testutil.IsolateGit(t)
	ctx := context.Background()
	repo, err := gitops.OpenOrClone(ctx, filepath.Join(t.TempDir(), "work"), remote, gitops.IdentityEnv())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Git.BaseBranch = "main"
	r := &run{
		repo: repo, cfg: cfg,
		spec: rigorLayerSpec(&task.Spec{RequestedBy: "person-1", Paths: tc.declared}, layer),
		rec: &runstore.Record{
			Version: 1, RunID: "20261024-120000-abcd", Branch: "fugaro/x", BaseBranch: "main",
			Status: runstore.StatusRunning, Outcome: runstore.OutcomeNone,
			Reviews: []runstore.ReviewSummary{{Round: 2, Tier: runstore.TierSenior, Verdict: "changes", Findings: len(tc.findings)}},
		},
		d: Deps{Log: slog.New(slog.DiscardHandler)},
	}
	r.lastSenior = seniorRound{Round: 2, Findings: tc.findings, Deferred: tc.deferred}
	r.bootstrapRigor(ctx)
	paths := tc.paths
	if len(paths) == 0 {
		paths = []string{"internal/payments/20261024-120000-abcd.go"}
	}
	for _, at := range tc.moments {
		r.recordRigor(at, paths)
	}
	return r
}

// decideOf is Decide's answer for r, asked as finalize's own call site asks it
// (runner.go): the run's last senior review, a passing clean-tree test on the
// commit it ran on, and the policy the run's mode gives.
func decideOf(t *testing.T, r *run) (bool, string) {
	t.Helper()
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	dec := decide([]verify.Record{pass}, "abc", seniorReview(r.rec.Reviews), r.findingsPolicy(), nil)
	ready, reason := dec.Ready, dec.Reason
	return ready, reason
}

// TestRaisedModeByAreaKeepsDraft: an area rule raises the run's mode at D22's
// round moment, and the last review round carries a finding the raised mode
// does not tolerate. The pull request stays a draft, and the reason says which
// mode rose, which rule raised it and at which moment — a reader of the record
// can go and look at the rule rather than guess.
func TestRaisedModeByAreaKeepsDraft(t *testing.T) {
	r := raisedRun(t, raisedCase{
		block:    "rigor:\n  default: poc\n  areas:\n    - { name: payments, match: \"internal/payments/**\", level: critical }\n",
		findings: []Finding{riskFour},
		moments:  []string{runstore.RigorAtRound},
	})
	if got := r.reachedRigor(); got != rigor.Critical {
		t.Fatalf("the run resolved %q; want critical, or the case proves nothing", got)
	}
	ready, reason := decideOf(t, r)
	if ready {
		t.Fatalf("a round the raised mode does not tolerate made the pull request ready: %q", reason)
	}
	const want = "review round 2 still has 1 finding, and the mode was raised to critical by area payments after a review round"
	if reason != want {
		t.Errorf("reason = %q, want %q", reason, want)
	}
}

// TestModeRaisedAtFinalizeLeavesDraft: the mode rises at D22's third moment,
// after every review round, so no round was held at the mode the run ends at
// — and the round the run ends on is one the raised mode tolerates, which is
// the case that would otherwise become ready (T3.5, D22's "too late to buy
// rounds"). The pull request stays a draft and the reason says why.
//
// The second half is the same raise one moment earlier: a raise the last
// review round was held at is a raise that round answered, so a round the
// raised mode tolerates still becomes ready.
func TestModeRaisedAtFinalizeLeavesDraft(t *testing.T) {
	const block = "rigor:\n  default: poc\n  areas:\n    - { name: payments, match: \"internal/payments/**\", level: startup }\n"
	late := raisedRun(t, raisedCase{block: block, findings: []Finding{riskFour}, moments: []string{runstore.RigorAtFinalize}})
	if got := late.reachedRigor(); got != rigor.Startup {
		t.Fatalf("the run resolved %q; want startup, or the case proves nothing", got)
	}
	ready, reason := decideOf(t, late)
	if ready {
		t.Fatalf("a mode raised at finalize made the pull request ready: %q", reason)
	}
	const want = "the mode was raised to startup by area payments at finalize, after the last review round"
	if reason != want {
		t.Errorf("reason = %q, want %q", reason, want)
	}

	held := raisedRun(t, raisedCase{block: block, findings: []Finding{riskFour}, moments: []string{runstore.RigorAtRound}})
	if ready, reason := decideOf(t, held); !ready {
		t.Errorf("a raise the last review round was held at left the pull request a draft: %q", reason)
	}
}

// TestTriageDeferralsVoidedByFinalizeRaise is F31: the mode's reading of a
// round now has two halves — what its own table tolerates and what a judge
// deferred (T-TR7b) — and the raise at finalize withdraws both. The round below
// is one the run does not block on any more, because every finding in it was
// deferred, and the mode rose after it: the pull request stays a draft on the
// raise's own reason, and not ready on a deferral made under a mode the run
// does not publish under.
//
// The second half is the same round one moment earlier, which is the case the
// deferral does make ready: the raise happened at a review round, so that round
// was held at the raised mode and its deferral is an answer the run publishes
// under.
func TestTriageDeferralsVoidedByFinalizeRaise(t *testing.T) {
	const block = "rigor:\n  default: poc\n  areas:\n    - { name: payments, match: \"internal/payments/**\", level: startup }\n"
	late := raisedRun(t, raisedCase{
		block: block, findings: []Finding{riskNine}, deferred: []rigor.Score{scoreOf(riskNine)},
		moments: []string{runstore.RigorAtFinalize},
	})
	if got := late.reachedRigor(); got != rigor.Startup {
		t.Fatalf("the run resolved %q; want startup, or the case proves nothing", got)
	}
	ready, reason := decideOf(t, late)
	if ready {
		t.Fatalf("a mode raised at finalize published a round it took only through a judge's deferrals: %q", reason)
	}
	const want = "the mode was raised to startup by area payments at finalize, after the last review round"
	if reason != want {
		t.Errorf("reason = %q, want %q", reason, want)
	}

	held := raisedRun(t, raisedCase{
		block: block, findings: []Finding{riskNine}, deferred: []rigor.Score{scoreOf(riskNine)},
		moments: []string{runstore.RigorAtRound},
	})
	if ready, reason := decideOf(t, held); !ready {
		t.Errorf("a raise the round carrying the deferral was held at left the pull request a draft: %q", reason)
	}
}

// TestAllDeferredRoundReadsAsTolerated is the policy half of T-TR7b's loop
// rule: tolerates lets a round through when its findings all sit in one of the
// policy's two letting-through halves — the mode's own tolerance and the
// judge's deferrals — and not otherwise. The count is read against the record,
// so a policy whose halves do not add up to the round it is given blocks, which
// is the case that keeps a split from another round from deciding anything
// (D4).
func TestAllDeferredRoundReadsAsTolerated(t *testing.T) {
	cases := []struct {
		name     string
		findings []rigor.Score
		deferred []rigor.Score
		ready    bool
		reason   string
	}{
		{
			"a round the mode's own table tolerates",
			[]rigor.Score{tiny}, nil, true,
			"review round 2 left 1 finding, tolerated at startup",
		},
		{
			"a round whose findings a judge deferred whole",
			[]rigor.Score{big}, []rigor.Score{big}, true,
			"review round 2 left 1 finding, tolerated at startup",
		},
		{
			"a round with one finding in neither half",
			[]rigor.Score{big, big}, []rigor.Score{big}, false,
			"review round 2 still has 2 findings",
		},
		{
			// The count is read against the record, so deferrals the round no
			// longer has cannot let it through: a policy is an answer about one
			// round and a round it does not add up to is one it cannot decide.
			"a deferral the round does not carry",
			[]rigor.Score{big}, []rigor.Score{big, big}, false,
			"review round 2 still has 1 finding",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			last := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: len(tc.findings)}
			pol := findingsPolicyOf(optedIn, "", rigor.Startup, 2, tc.findings, "").withDeferred(tc.deferred)
			dec := decide([]verify.Record{{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}}, "abc", last, pol, nil)
			if dec.Ready != tc.ready || dec.Reason != tc.reason {
				t.Errorf("Decide = %v %q, want %v %q", dec.Ready, dec.Reason, tc.ready, tc.reason)
			}
		})
	}
}

// TestAStopDoesNotCountADeferralTwice is the stop's split read with a judge in
// the loop (T-TR7b, D30). At the stop the policy's letting-through half is the
// stop's own (rigor.SplitAtStop): it accepts every finding but the catastrophic
// ones. A judge may only defer a finding the table blocks and the floor does not
// name, and a floor finding is never any of those, so a deferral is one the stop
// has already accepted — the half carries it, and folding the round's deferrals
// in beside it would count one finding twice.
//
// The round below is exactly that pair: one floor finding, one deferral, at
// Startup's stop, which accepts the deferral and blocks on the floor finding.
// Counted twice the round adds up to its own count, so the stop takes it whole
// and the pull request is published ready over a finding the run never settled —
// acceptance and record alike. The reason is the draft's own, which is what the
// run with no judge at all says about the same round (F32's answer for it).
func TestAStopDoesNotCountADeferralTwice(t *testing.T) {
	floor := Finding{Likelihood: 1, Impact: 1, FixCost: 1, Class: "security", Summary: "the token is logged in the clear"}
	r := raisedRun(t, raisedCase{
		block:    "rigor:\n  default: startup\n",
		findings: []Finding{riskNine, floor},
		deferred: []rigor.Score{scoreOf(riskNine)},
	})
	r.stopAt = runstore.StopRoundsSpent
	if got := r.reachedRigor(); got != rigor.Startup {
		t.Fatalf("the run resolved %q; want startup, or the case proves nothing", got)
	}
	pol := r.findingsPolicy()
	if pol.AtStop == "" {
		t.Fatal("the policy carries no stop, so nothing here reads the acceptance")
	}
	if got := pol.through(); got != 1 {
		t.Errorf("the policy lets %d of the round's findings through, want the one the stop accepts: the deferral is that one and is not a second", got)
	}
	ready, reason := decideOf(t, r)
	if ready {
		t.Fatalf("a round the stop blocks one finding of was published ready: %q", reason)
	}
	const want = "review round 2 still has 2 findings"
	if reason != want {
		t.Errorf("reason = %q, want %q", reason, want)
	}
	if ac := r.acceptedRecord(pol, r.decidingReview()); ac != nil {
		t.Errorf("the record's accepted block = %+v, want none: the stop accepted one finding of the round and the run is a draft", ac)
	}
	if tf := r.toleratedRecord(pol, r.decidingReview()); tf != nil {
		t.Errorf("the record's tolerated findings = %+v, want none: the mode's own floor blocks this round, and the stop's acceptance was withdrawn with the draft", tf)
	}
}

// TestStopAcceptanceIsWithdrawnByARaiseAtFinalize is the stop's acceptance read
// against the raise that came after every round (T3.5, D22), the other half of
// the moment above: the round the stop accepts was reviewed under the mode the
// run started at, and the mode it publishes under is the one that rose at
// finalize — which no round was held at and no stop answered. The acceptance is
// withdrawn, so the run is a draft with the raise's own reason rather than ready
// on a mode's reading of a round it never judged; and the record files no
// accepted block, which is what the report and the pull request's status line
// are built from, so neither claims the merge Decide refused.
//
// The finding is above Startup's floor, so the policy really is the stop's own
// split of the round (findingsPolicyOf builds one only for a round the mode's
// own rule blocks on) and the case reads acceptsAtStop rather than passing it
// for want of a stop.
func TestStopAcceptanceIsWithdrawnByARaiseAtFinalize(t *testing.T) {
	const block = "rigor:\n  default: poc\n  areas:\n    - { name: payments, match: \"internal/payments/**\", level: startup }\n"
	r := raisedRun(t, raisedCase{block: block, findings: []Finding{riskNine}, moments: []string{runstore.RigorAtFinalize}})
	r.stopAt = runstore.StopRoundsSpent
	if got := r.reachedRigor(); got != rigor.Startup {
		t.Fatalf("the run resolved %q; want startup, or the case proves nothing", got)
	}
	ready, reason := decideOf(t, r)
	if ready {
		t.Fatalf("the stop accepted a round under a mode that rose after every round: %q", reason)
	}
	const want = "the mode was raised to startup by area payments at finalize, after the last review round"
	if reason != want {
		t.Errorf("reason = %q, want %q", reason, want)
	}
	pol := r.findingsPolicy()
	if pol.AtStop == "" {
		t.Fatal("the policy carries no stop, so nothing here reads the acceptance")
	}
	if ac := r.acceptedRecord(pol, r.decidingReview()); ac != nil {
		t.Errorf("the record's accepted block = %+v, want none: the run is a draft, and a block here would file a merge it did not make", ac)
	}
	// The tolerated block is the same withdrawal one field along: the stop's
	// split is not what the record files once the acceptance is gone, because
	// the finding it would have taken is one the mode's own floor blocks and
	// the field says what the mode let through (T3.4, D9).
	if tf := r.toleratedRecord(pol, r.decidingReview()); tf != nil {
		t.Errorf("the record's tolerated findings = %+v, want none: the stop's acceptance was withdrawn, and the mode that rose at finalize blocks this finding", tf)
	}
}

// TestRaisedModeByLayerAfterARoundStaysReady: the moment the mode rose decides,
// not the shape of the block that records it. Areas are defaults and not floors
// (docs/repo-settings.md §2), so a declared path can start a run *below* the
// repository's own mode; a later moment whose paths match no area then resolves
// that mode, which is a raise the block records with no rule of its own and an
// `at` of round. The round that follows such a raise was held at the raised
// mode, so a round it tolerates is ready — the run is not a draft, and the
// reason does not claim the mode rose at finalize, which is the moment the
// record itself contradicts.
func TestRaisedModeByLayerAfterARoundStaysReady(t *testing.T) {
	base := raisedCase{
		block:    "rigor:\n  default: pro\n  areas:\n    - { name: docs, match: \"docs/**\", level: poc }\n",
		declared: []string{"docs/readme.md"},
		paths:    []string{"internal/foo.go"},
		moments:  []string{runstore.RigorAtRound, runstore.RigorAtFinalize},
	}

	tolerated := base
	tolerated.findings = []Finding{riskThree}
	r := raisedRun(t, tolerated)
	if got := r.reachedRigor(); got != rigor.Pro {
		t.Fatalf("the run resolved %q; want pro, or the case proves nothing", got)
	}
	if got := r.rec.Rigor.At; got != runstore.RigorAtRound {
		t.Fatalf("the block was changed at %q; want %q, or the case proves nothing", got, runstore.RigorAtRound)
	}
	ready, reason := decideOf(t, r)
	if !ready || reason != "review round 2 left 1 finding, tolerated at pro" {
		t.Errorf("a raise between rounds = %v %q, want the tolerated round the raise bought rounds for", ready, reason)
	}

	blocking := base
	blocking.findings = []Finding{riskNine}
	ready, reason = decideOf(t, raisedRun(t, blocking))
	if ready {
		t.Fatalf("a round the raised mode does not tolerate made the pull request ready: %q", reason)
	}
	const want = "review round 2 still has 1 finding, and the mode was raised to pro after a review round"
	if reason != want {
		t.Errorf("reason = %q, want %q: a raise no rule made names no rule, and its own moment", reason, want)
	}
}

// TestModeNeverRaisedDecideUnchanged is D19 for T3.5: a run whose mode never
// rose decides exactly as it did before the raise acted — the count's own
// reason when the mode blocks, and T3.1's tolerated reason when it does not.
// Both cases resolve their mode at finalize, as every run does.
func TestModeNeverRaisedDecideUnchanged(t *testing.T) {
	const block = "rigor:\n  default: startup\n"
	blocking := raisedRun(t, raisedCase{block: block, findings: []Finding{riskNine}, moments: []string{runstore.RigorAtFinalize}})
	ready, reason := decideOf(t, blocking)
	if ready || reason != "review round 2 still has 1 finding" {
		t.Errorf("a run whose mode never rose = %v %q, want false with the count's own reason", ready, reason)
	}

	tolerated := raisedRun(t, raisedCase{block: block, findings: []Finding{riskFour}, moments: []string{runstore.RigorAtFinalize}})
	ready, reason = decideOf(t, tolerated)
	if !ready || reason != "review round 2 left 1 finding, tolerated at startup" {
		t.Errorf("a tolerated round at a mode that never rose = %v %q, want T3.1's own answer", ready, reason)
	}
}

// TestUnconfiguredRepoDecideUnchanged is the owner's ruling on T3.1, held for
// T3.5: a repository that configured no rigor resolves Pro for its budget
// (D19) but files nothing, so it tolerates nothing and decides by the count —
// today's behaviour, whatever its diff matched.
func TestUnconfiguredRepoDecideUnchanged(t *testing.T) {
	r := raisedRun(t, raisedCase{findings: []Finding{riskFour}, moments: []string{runstore.RigorAtFinalize}})
	if got := r.reachedRigor(); got != rigor.Default {
		t.Fatalf("the run resolved %q; want the default, or the case proves nothing", got)
	}
	ready, reason := decideOf(t, r)
	if ready || reason != "review round 2 still has 1 finding" {
		t.Errorf("an unconfigured repository = %v %q, want false with the count's own reason", ready, reason)
	}
}

// TestDecideRefusalsCarryTheirClass: every refusal Decide returns carries the
// class of the cause it is about, chosen here because this is the site that
// knows which refusal the run carries (design §4.2, §4.4). The four are the
// design's §3 rows: no verified test on the final commit, a failing one, a
// round nobody could read and a round whose findings the run's mode did not
// tolerate. A run Decide makes ready carries none — `""` is the class of a
// success, and writeEnd states the same rule for the record.
//
// The class is not the reason: the reason is the runner's sentence for a
// person, and the class is the closed value the record keeps and the report
// counts runs by, so the two are asserted apart and both are (FC5 reads the
// reason of a record that predates the field, which is why the sentences
// themselves do not move here).
func TestDecideRefusalsCarryTheirClass(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	fail := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true}
	dirty := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", Passed: true}
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	noVerdict := &runstore.ReviewSummary{Round: 2, Verdict: "none"}
	changes := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 3}
	// A round the mode tolerates is ready, not a refusal: it is the one row
	// below that asserts a class of its own.
	tolerated := findingsPolicyOf(optedIn, "", rigor.Startup, 2, []rigor.Score{tiny}, "")
	cases := []struct {
		name    string
		records []verify.Record
		last    *runstore.ReviewSummary
		pol     FindingsPolicy
		ready   bool
		class   failure.Class
	}{
		{"no verified test on the final commit", []verify.Record{dirty}, ship, FindingsPolicy{}, false, failure.UnverifiedFinalCommit},
		{"no test record at all", nil, ship, FindingsPolicy{}, false, failure.UnverifiedFinalCommit},
		{"tests failing on the final commit", []verify.Record{fail}, ship, FindingsPolicy{}, false, failure.TestsFailed},
		{"no review verdict", []verify.Record{pass}, nil, FindingsPolicy{}, false, failure.ReviewUnread},
		{"a round that returned no verdict", []verify.Record{pass}, noVerdict, FindingsPolicy{}, false, failure.ReviewUnread},
		{"a round still asking for changes", []verify.Record{pass}, changes, FindingsPolicy{}, false, failure.ReviewNotConverged},
		{"a level held back", []verify.Record{pass}, ship,
			FindingsPolicy{HeldBack: &runstore.ReviewSummary{Round: 1, Verdict: "changes"}}, false, failure.ReviewNotConverged},
		{"ready", []verify.Record{pass}, ship, FindingsPolicy{}, true, ""},
		{"a tolerated round is ready", []verify.Record{pass},
			&runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 1}, tolerated, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := decide(tc.records, "abc", tc.last, tc.pol, nil)
			ready, reason, class := dec.Ready, dec.Reason, dec.Class
			if ready != tc.ready {
				t.Fatalf("Decide = %v %q, want %v: %s", ready, reason, tc.ready, reason)
			}
			if class != tc.class {
				t.Errorf("Decide's class is %q, want %q: the class is the cause's family and the report counts runs by it, so a refusal that reaches the record as unclassified is a cause nothing names", class, tc.class)
			}
		})
	}
}

// TestNoSeniorRoundIsUnreviewed is F6's second state: a run that reaches
// readiness with no review round to read answers exactly as one whose round
// answered nothing does. Nothing failed in it — its tests passed, which is how
// it reached this rule at all — and nothing read it either, so `last == nil`
// carries the same reason class and kind the no-verdict round does (D994,
// D995). The two are one answer written by one constructor, which is why they
// are pinned together: a run that slipped a label no round exists for and a run
// whose round said nothing are the same absence of a review.
func TestNoSeniorRoundIsUnreviewed(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	for _, tc := range []struct {
		name   string
		last   *runstore.ReviewSummary
		reason string
	}{
		// No round to read: a run whose loop never got a review verdict onto
		// the record.
		{"no senior round", nil, "no review verdict"},
		// A round that produced nothing, retry included: the sentence still
		// names which round, because a reader has to know how far the run got.
		{"a round that answered nothing", &runstore.ReviewSummary{Round: 2, Verdict: "none"}, "review round 2 returned no parseable verdict after a retry"},
	} {
		dec := decide([]verify.Record{pass}, "abc", tc.last, FindingsPolicy{}, nil)
		if dec.Ready || dec.Kind != KindUnreviewed {
			t.Errorf("%s: Decide = %+v, want the label a run no review answered carries", tc.name, dec)
		}
		if dec.Reason != tc.reason {
			t.Errorf("%s: reason = %q, want %q", tc.name, dec.Reason, tc.reason)
		}
		if dec.Class != failure.ReviewUnread {
			t.Errorf("%s: class = %q, want %q", tc.name, dec.Class, failure.ReviewUnread)
		}
	}
}

// TestDecideClassMatchesTheReadiness is the one invariant finalize's switch
// leans on (runner.go): the Kind is what the status is written from, so a run
// Decide made ready is KindReady and nothing else, a run it refused without a
// verdict is KindUnreviewed, and every other refusal is blocked. A ready answer
// carries no class either, the way a succeeded record carries none.
//
// The two are asserted apart from the class on purpose. review_unread is the
// class of two refusals that are *not* the label — a fix no round read, and
// nothing else in this table — because the class describes the cause and the
// Kind describes the ending: a run whose tolerated round was followed by work
// nobody reviewed did not go unread for want of a reviewer, it went unread
// because the mode's own rule could not reach the commit that ships. Moving the
// status on the class would label such a run as one no review ever answered.
func TestDecideClassMatchesTheReadiness(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	fail := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true}
	dirty := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", Passed: true}
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	noVerdict := &runstore.ReviewSummary{Round: 2, Verdict: "none"}
	changes := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 1}
	waiting := runstore.NewOwnerDecisions([]runstore.OwnerDecision{{Summary: "clear the licence with legal"}})
	acceptedAtStop := findingsPolicyOf(optedIn, "", rigor.Startup, 2, []rigor.Score{big}, runstore.StopRoundsSpent)
	unreadFix := findingsPolicyOf(optedIn, "", rigor.Startup, 2, []rigor.Score{tiny}, "")
	unreadFix.UnreadFix = changes
	stopBlocking := findingsPolicyOf(optedIn, "", rigor.Startup, 2, []rigor.Score{big}, runstore.StopRoundsSpent)
	stopBlocking.StopBlocking = []runstore.ReviewSummary{{Round: 1, Verdict: "changes", Findings: 3, Tier: runstore.TierSenior}}
	cases := []struct {
		name    string
		records []verify.Record
		last    *runstore.ReviewSummary
		pol     FindingsPolicy
		owner   *runstore.OwnerDecisions
		kind    Kind
	}{
		{"a shipped round is ready", []verify.Record{pass}, ship, FindingsPolicy{}, nil, KindReady},
		{"a tolerated round is ready", []verify.Record{pass}, changes,
			findingsPolicyOf(optedIn, "", rigor.Startup, 2, []rigor.Score{tiny}, ""), nil, KindReady},
		{"a round accepted at the stop is ready", []verify.Record{pass}, changes, acceptedAtStop, nil, KindReady},

		{"no test record is blocked", nil, ship, FindingsPolicy{}, nil, KindBlocked},
		{"a failing test is blocked", []verify.Record{fail}, ship, FindingsPolicy{}, nil, KindBlocked},
		{"a test that did not run clean is blocked", []verify.Record{dirty}, ship, FindingsPolicy{}, nil, KindBlocked},
		{"a question the owner has not answered is blocked", []verify.Record{pass}, ship, FindingsPolicy{}, waiting, KindBlocked},
		{"findings the mode does not tolerate are blocked", []verify.Record{pass}, changes, FindingsPolicy{}, nil, KindBlocked},
		{"a fix no round read is blocked, not unreviewed", []verify.Record{pass}, changes, unreadFix, nil, KindBlocked},
		{"a level under the stop's own is blocked", []verify.Record{pass}, changes, stopBlocking, nil, KindBlocked},
		{"a level held back is blocked", []verify.Record{pass}, ship,
			FindingsPolicy{HeldBack: &runstore.ReviewSummary{Round: 1, Verdict: "changes"}}, nil, KindBlocked},

		// The label's two states (F6), and no third one below them.
		{"no review round is unreviewed", []verify.Record{pass}, nil, FindingsPolicy{}, nil, KindUnreviewed},
		{"a round that answered nothing is unreviewed", []verify.Record{pass}, noVerdict, FindingsPolicy{}, nil, KindUnreviewed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := decide(tc.records, "abc", tc.last, tc.pol, tc.owner)
			if dec.Kind != tc.kind {
				t.Fatalf("Decide = %+v, want the %s ending", dec, tc.kind)
			}
			if dec.Ready != (dec.Kind == KindReady) {
				t.Errorf("Decide = %+v: ready and the ready kind are the same answer, and finalize's switch writes the status from the kind alone", dec)
			}
			if dec.Ready && dec.Class != "" {
				t.Errorf("Decide = %+v: a ready run carries no failure class, as a succeeded record carries none", dec)
			}
			if dec.Kind == KindUnreviewed && (dec.Class != failure.ReviewUnread || dec.Ready) {
				t.Errorf("Decide = %+v: the label is a draft whose class is %q", dec, failure.ReviewUnread)
			}
		})
	}
}

// TestFindingsBlocksStayFailed is D991's other half: the label NV1 adds is for
// the run nobody read, and a round that *did* read the diff and left findings
// the mode does not let through is the run the runner refused — `failed`, which
// is what it has always been, whatever the round's own verdict was. The Kind is
// blocked at every mode, so the switch's unreviewed case cannot take it, and
// the class stays the count's (review_not_converged). The status itself is
// pinned end to end by TestRealBlockerStillFailsTheRun.
func TestFindingsBlocksStayFailed(t *testing.T) {
	pass := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, Passed: true}
	last := &runstore.ReviewSummary{Round: 2, Verdict: "changes", Findings: 1}
	// The severity override is the one finding every mode refuses (D2): the
	// rows of TestDecideByMode above are the modes' tolerances, and this is the
	// finding none of them holds.
	for _, mode := range rigor.Rigors {
		dec := decide([]verify.Record{pass}, "abc", last, findingsPolicyOf(optedIn, "", mode, 2, []rigor.Score{catastrophic}, ""), nil)
		if dec.Kind != KindBlocked || dec.Ready {
			t.Errorf("%s: Decide = %+v, want the refusal `failed` names", mode, dec)
		}
		if dec.Class != failure.ReviewNotConverged {
			t.Errorf("%s: class = %q, want %q", mode, dec.Class, failure.ReviewNotConverged)
		}
		if dec.Reason != "review round 2 still has 1 finding" {
			t.Errorf("%s: reason = %q, want the count's own", mode, dec.Reason)
		}
	}
}

// capRound is the round the cap cases below read: one finding of each kind the
// modes' rows separate on. Its summaries are what a case names a filed entry
// by, and the file each one sits in is what makes their keys differ.
var capRound = []Finding{
	{File: "a.go", Summary: "the doc comment drifts", Likelihood: 1, Impact: 1, FixCost: 1, Class: "cosmetic"},
	{File: "b.go", Summary: "the retry loop never stops", Likelihood: 3, Impact: 3, FixCost: 2, Class: "correctness"},
	{File: "c.go", Summary: "the index is rebuilt on every call", Likelihood: 1, Impact: 4, FixCost: 4, Class: "maintainability"},
	{File: "d.go", Summary: "the token is logged in the clear", Likelihood: 2, Impact: 2, FixCost: 1, Class: "security"},
	{File: "e.go", Summary: "a write drops the row it rewrote", Likelihood: 2, Impact: 3, FixCost: 1, Class: "data_loss"},
	{File: "f.go", Summary: "the reviewer scored nothing"},
	{File: "g.go", Summary: "the licence text needs counsel's clearance", NeedsOwner: true, Likelihood: 1, Impact: 1, FixCost: 1, Class: "cosmetic"},
}

// capRun is a run of the mode block names whose rounds the cap ended, with the
// findings the case reads as its deciding round.
func capRun(t *testing.T, block string, findings []Finding) *run {
	t.Helper()
	r := raisedRun(t, raisedCase{block: block, findings: findings})
	r.stopAt = runstore.StopRoundsSpent
	return r
}

// TestCapDeferralsAreTheStopsOwn is T-TR8's rule at the table's own data (D1845,
// D1858): a cap files the round's findings the stop does not hold the run on,
// under the cap's own source. The same round is read at every mode, so the
// column each mode gets is the mode's own answer and not the case's:
//
//   - POC and Startup file everything but the catastrophic ones, which is what
//     their stop accepts — a correctness finding above Startup's floor is one
//     of them, because the stop is wider than the round there.
//   - Pro files the findings its own rule lets through — the trivial one and
//     the rare, expensive one its escape names — and not the risk 9 one its
//     floor blocks, however little the run can do about it now.
//   - Critical files nothing: every finding blocks there, so it tolerates
//     nothing to leave open (D7).
//   - Hotfix files its own column: the security class is the one thing it
//     blocks on, so a data loss finding is one it leaves open like any other
//     (F28).
//   - The security finding and the unscored one are floor in every mode and
//     appear nowhere.
//   - The finding the reviewer left to the owner appears nowhere either, though
//     it is scored like the trivial one: a cap files the tasks a later run
//     picks up, and this one is a decision only the owner makes (OD1).
func TestCapDeferralsAreTheStopsOwn(t *testing.T) {
	cases := []struct {
		mode rigor.Rigor
		want []string
	}{
		{rigor.POC, []string{"the doc comment drifts", "the retry loop never stops", "the index is rebuilt on every call"}},
		{rigor.Startup, []string{"the doc comment drifts", "the retry loop never stops", "the index is rebuilt on every call"}},
		{rigor.Pro, []string{"the doc comment drifts", "the index is rebuilt on every call"}},
		{rigor.Critical, nil},
		{rigor.Hotfix, []string{"the doc comment drifts", "the retry loop never stops", "the index is rebuilt on every call", "a write drops the row it rewrote"}},
	}
	for _, c := range cases {
		t.Run(string(c.mode), func(t *testing.T) {
			r := capRun(t, "rigor:\n  default: "+string(c.mode)+"\n", capRound)
			if got := r.reachedRigor(); got != c.mode {
				t.Fatalf("the run resolved %q, want the case's own mode", got)
			}
			var got []string
			for _, d := range r.capDeferrals() {
				got = append(got, d.Summary)
				if d.Source != runstore.TriageSourceCap || d.Reason != capDeferredReason {
					t.Errorf("the entry = %+v, want the cap's own source and one-line reason", d)
				}
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("the cap deferred %v, want %v", got, c.want)
			}
		})
	}
}

// TestCapDeferralsNeverNameAFloorFinding is D1845's floor clause read at the
// table's whole input space: no score, in any mode, is ever filed by a cap where
// the mode's floor names it (rigor.Floor), because the floor is what a stop
// never accepts — so a draft can never be made ready by a deferral this block
// writes, and a floor finding is never a follow-up task. It is the check that
// fails if the cap's rule is ever loosened into "file everything the round
// left".
func TestCapDeferralsNeverNameAFloorFinding(t *testing.T) {
	var round []Finding
	for _, class := range rigor.Classes {
		for l := 1; l <= 5; l++ {
			for i := 1; i <= 5; i++ {
				for fc := 1; fc <= 5; fc++ {
					round = append(round, Finding{
						File: "x.go", Class: string(class),
						Summary:    fmt.Sprintf("a %s finding of %d x %d at fix cost %d", class, l, i, fc),
						Likelihood: l, Impact: i, FixCost: fc,
					})
				}
			}
		}
	}
	round = append(round, Finding{File: "x.go", Summary: "the reviewer scored nothing"})
	byKey := make(map[string]Finding, len(round))
	for _, f := range round {
		byKey[findingKey(f)] = f
	}
	for _, mode := range rigor.Rigors {
		r := capRun(t, "rigor:\n  default: "+string(mode)+"\n", round)
		got := r.capDeferrals()
		if mode == rigor.Critical {
			if len(got) != 0 {
				t.Errorf("Critical deferred %d findings, want none: it tolerates nothing (D7)", len(got))
			}
			continue
		}
		if len(got) == 0 {
			t.Fatalf("%s deferred nothing out of %d findings, so the case proves nothing", mode, len(round))
		}
		for _, d := range got {
			f, known := byKey[d.Key]
			if !known {
				t.Errorf("%s: the cap filed a key no finding of the round has: %q", mode, d.Key)
				continue
			}
			if rigor.Floor(mode, scoreOf(f)) {
				t.Errorf("%s: the cap deferred a finding the mode's floor names: %+v", mode, f)
			}
		}
	}
}

// TestCapDeferralsNeedACapAndAnOptIn: each of the two conditions the plan states
// withholds the block whole. A run whose rounds ended for a reason of their own
// has no cap (BF1m), and a repository that never opted in files nothing however
// its run stops (D1858, D1852) — the record it always had.
func TestCapDeferralsNeedACapAndAnOptIn(t *testing.T) {
	noStop := raisedRun(t, raisedCase{block: "rigor:\n  default: startup\n", findings: capRound[:1]})
	if noStop.stopAt != "" {
		t.Fatalf("the case built a stopped run (%q), want one whose rounds ended on their own", noStop.stopAt)
	}
	if got := noStop.capDeferrals(); got != nil {
		t.Errorf("a run with no cap filed %+v, want none: no cap ended its rounds", got)
	}

	unconfigured := capRun(t, "", capRound[:1])
	if unconfigured.rigorCfg.Configured(unconfigured.spec.Repo) {
		t.Fatal("the case's repository counts as opted in, so it proves nothing")
	}
	if got := unconfigured.capDeferrals(); got != nil {
		t.Errorf("an unconfigured repository filed %+v, want none", got)
	}
}

// TestASinceRecordDoesNotMakeAPullRequestReady is TV2 of
// docs/in-run-targeted-verify. Readiness asks for a test that verified the
// whole run on the commit that ships, and a record of scope since measured
// only the change since the last passing verify: it is no answer to "tests
// passed on the final commit". A record written before the scopes existed
// carries none, and keeps the meaning it always had — it is read as the
// whole-run verify it was. A retry stands for the whole change too: it re-ran
// the failures the last verification left and the change since its head, so
// nothing it does not cover was left unpassed.
func TestASinceRecordDoesNotMakeAPullRequestReady(t *testing.T) {
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	cases := []struct {
		name   string
		scope  verify.Scope
		ready  bool
		reason string
	}{
		{"a since record with no base_sha does not make the pull request ready", verify.ScopeSince, false, ReasonNoVerifiedTest},
		{"the run's own final verify does", verify.ScopeRun, true, ""},
		{"a retry stands for the whole change", verify.ScopeRetry, true, ""},
		{"a record with no scope keeps today's meaning", "", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			records := []verify.Record{{
				Kind: verify.KindTest, Scope: tc.scope, HeadSHA: "abc",
				CleanTree: true, Passed: true, Tests: 3,
			}}
			dec := Decide(records, "abc", ship, FindingsPolicy{}, nil, HandBack{}, false, false)
			if dec.Ready != tc.ready || dec.Reason != tc.reason {
				t.Fatalf("Decide = ready %v, reason %q; want ready %v, reason %q",
					dec.Ready, dec.Reason, tc.ready, tc.reason)
			}
		})
	}
}

// TestVerifyFailedRecordIsNotVerified: a record of scope failed re-ran only the
// tests that failed on an earlier commit, so it is no answer to "tests passed
// on the final commit": latestVerifiedTest skips it as it skips since, and a
// run whose last test on the final commit is such a record stays a draft. A
// whole-run record beside it is still read, so the failed-only verify hides
// nothing.
func TestVerifyFailedRecordIsNotVerified(t *testing.T) {
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	failed := verify.Record{
		Kind: verify.KindTest, Scope: verify.ScopeFailed, HeadSHA: "abc",
		CleanTree: true, Passed: true, Tests: 3,
	}
	dec := Decide([]verify.Record{failed}, "abc", ship, FindingsPolicy{}, nil, HandBack{}, false, false)
	if dec.Ready || dec.Reason != ReasonNoVerifiedTest {
		t.Fatalf("Decide = ready %v, reason %q; want the draft a failed-scope record leaves", dec.Ready, dec.Reason)
	}
	if got := latestVerifiedTest([]verify.Record{failed}, "abc", chainFrozen); got != nil {
		t.Fatalf("latestVerifiedTest = %+v, want no verified test for a failed-scope record", got)
	}
	whole := verify.Record{
		Kind: verify.KindTest, Scope: verify.ScopeRun, HeadSHA: "abc",
		CleanTree: true, Passed: true, Tests: 3,
	}
	if got := latestVerifiedTest([]verify.Record{failed, whole}, "abc", chainFrozen); got == nil || got.Scope != verify.ScopeRun {
		t.Fatalf("latestVerifiedTest = %+v, want the whole-run record beside the failed one", got)
	}
}

// The two commits the chain cases read: the commit the whole change was
// verified on, and the one the run ships, measured since it.
const (
	chainA      = "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111"
	chainB      = "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222"
	chainFrozen = "ffff0000ffff0000ffff0000ffff0000ffff0000"
)

// chainBase is a record's base_sha: the commit it measured from. nil is a
// record written before the field existed.
func chainBase(base string) *string { return &base }

// chainRecord is one record of the chain cases: a test on head, measured from
// base, in the shape a chain reads (clean tree, not picked, no longer the whole
// change than its scope says).
func chainRecord(n int, scope verify.Scope, head string, base *string, passed bool) verify.Record {
	return verify.Record{
		Kind: verify.KindTest, N: n, Scope: scope, HeadSHA: head, BaseSHA: base,
		CleanTree: true, Passed: passed, Tests: 3,
	}
}

// TestAChainOfPassingRecordsVerifiesTheCommit is TV6 of
// docs/in-run-targeted-verify (D3503) with run 20261213-110422-f51b as the
// fixture: the whole change was verified on chainA (#1, and #2 the re-run that
// cleared its failures), everything since chainA was verified on chainB (#3) —
// and chainB is verified by that chain, so the run's last verify has nothing
// left to run and the pull request is ready without one. #1 was handed no base
// because nothing had passed before it, which is the whole change; #2 kept that
// base and its scope, so the pair is the chain's end.
func TestAChainOfPassingRecordsVerifiesTheCommit(t *testing.T) {
	rerun := chainRecord(2, verify.ScopeSince, chainA, chainBase(chainFrozen), true)
	rerun.Rerun, rerun.Retried, rerun.Selection = true, []string{"pkg.Suite.beta"}, "the tests that failed"
	records := []verify.Record{
		chainRecord(1, verify.ScopeSince, chainA, chainBase(chainFrozen), false),
		rerun,
		chainRecord(3, verify.ScopeSince, chainB, chainBase(chainA), true),
	}

	if got := latestVerifiedTest(records, chainB, chainFrozen); got == nil || got.N != 3 {
		t.Fatalf("latestVerifiedTest = %+v, want #3, the chain's head on %s", got, chainB)
	}
	chain := verifiedChainOn(records, chainB, chainFrozen)
	if chain == nil {
		t.Fatalf("the run's last verify would run: want the chain #3 (%s) → #2 (%s) to stand for it", chainB, chainA)
	}
	if len(chain) != 2 || chain[0].N != 3 || chain[1].N != 2 {
		t.Fatalf("the chain it trusted = %s, want #3 on %s and #2 on %s", chainText(chain), chainB, chainA)
	}
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	dec := Decide(records, chainB, ship, FindingsPolicy{FrozenBase: chainFrozen}, nil, HandBack{}, false, false)
	if !dec.Ready || dec.Reason != "" {
		t.Fatalf("Decide = ready %v, reason %q; want the ready a verified commit leaves", dec.Ready, dec.Reason)
	}
}

// TestAChainWithAFailedLinkRunsTheFinalVerify: the record the chain would run
// through on chainA failed, so no passing chain reaches chainB and the run's
// last verify still has to run — only records that passed vouch for a commit.
// The failure is the link's, not the head's: the head passed, and on another
// commit alone that would have been enough.
func TestAChainWithAFailedLinkRunsTheFinalVerify(t *testing.T) {
	records := []verify.Record{
		chainRecord(1, verify.ScopeSince, chainA, chainBase(chainFrozen), false),
		chainRecord(3, verify.ScopeSince, chainB, chainBase(chainA), true),
	}
	if got := latestVerifiedTest(records, chainB, chainFrozen); got != nil {
		t.Fatalf("latestVerifiedTest = %+v, want none: the record at %s did not pass", got, chainA)
	}
	if got := verifiedChainOn(records, chainB, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none: a failed link verifies nothing", chainText(got))
	}
}

// TestAChainAcrossScopeFiltersRunsTheFinalVerify: two verifies with different
// launch scopes did not run the same tests, so the older one cannot vouch for
// the newer one's remainder and the chain stops there — the run's last verify
// runs. The two records chain as soon as they carry the same scope filter,
// which is what makes the filter the thing that stopped them.
func TestAChainAcrossScopeFiltersRunsTheFinalVerify(t *testing.T) {
	head := chainRecord(3, verify.ScopeSince, chainB, chainBase(chainA), true)
	head.ScopeFilter = "-run 'TestCli' in ./internal/cli"
	base := chainRecord(2, verify.ScopeSince, chainA, chainBase(chainFrozen), true)
	records := []verify.Record{base, head}

	if got := verifiedChainOn(records, chainB, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none: the two verifies were scoped differently", chainText(got))
	}
	records[1].ScopeFilter = records[0].ScopeFilter
	if got := verifiedChainOn(records, chainB, chainFrozen); got == nil {
		t.Fatal("the chain = none with one scope filter throughout, want the two records to chain")
	}
}

// TestARecordWithoutBaseSHABreaksTheChain: a `since` record written before
// base_sha existed says nothing about what it measured, so no chain runs
// through it and the run's last verify runs. A present, empty base is the
// opposite answer: that record measured from the frozen base, so the chain ends
// there. Both cases are the same records with that one field changed, so what
// decides is the field and not the shape of the fixture.
func TestARecordWithoutBaseSHABreaksTheChain(t *testing.T) {
	head := chainRecord(3, verify.ScopeSince, chainB, chainBase(chainA), true)

	legacyHead := head
	legacyHead.BaseSHA = nil
	if got := verifiedChainOn([]verify.Record{legacyHead}, chainB, chainFrozen); got != nil {
		t.Fatalf("the head alone chained with no base_sha: %s, want the run's last verify to run", chainText(got))
	}

	legacyBase := chainRecord(2, verify.ScopeSince, chainA, nil, true)
	records := []verify.Record{legacyBase, head}
	if got := verifiedChainOn(records, chainB, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none: the record on %s was written before base_sha, so it is no link", chainText(got), chainA)
	}

	records[0].BaseSHA = chainBase(chainFrozen)
	if got := verifiedChainOn(records, chainB, chainFrozen); got == nil {
		t.Fatal("the chain = none with the record measuring the whole change, want the two records to chain")
	}
}

func finalPolicy() FindingsPolicy { return FindingsPolicy{FrozenBase: chainFrozen} }

// TestAChainEndingAtAnotherBaseRunsTheFinalVerify: a chain ends only at a record
// measured from the frozen base. One measured from no base, from an empty one
// or from a commit the base branch had since moved to trusts nothing (F7).
func TestAChainEndingAtAnotherBaseRunsTheFinalVerify(t *testing.T) {
	for name, base := range map[string]*string{
		"no base_sha":      nil,
		"an empty base":    chainBase(""),
		"another base":     chainBase("cccc3333cccc3333cccc3333cccc3333cccc3333"),
		"the moved branch": chainBase(chainB),
	} {
		t.Run(name, func(t *testing.T) {
			records := []verify.Record{
				chainRecord(1, verify.ScopeSince, chainA, base, true),
				chainRecord(2, verify.ScopeSince, chainB, chainBase(chainA), true),
			}
			if got := verifiedChainOn(records, chainB, chainFrozen); got != nil {
				t.Fatalf("the chain = %s, want none", chainText(got))
			}
		})
	}
}

// TestASinceRecordFromTheFrozenBaseVerifiesTheCommit is the other side: the same
// record measured from the frozen base is the chain's end, and Decide agrees.
func TestASinceRecordFromTheFrozenBaseVerifiesTheCommit(t *testing.T) {
	records := []verify.Record{chainRecord(1, verify.ScopeSince, chainB, chainBase(chainFrozen), true)}
	if got := verifiedChainOn(records, chainB, chainFrozen); len(got) != 1 {
		t.Fatalf("the chain = %v, want the one record", got)
	}
	ship := &runstore.ReviewSummary{Round: 1, Verdict: "ship"}
	if dec := Decide(records, chainB, ship, finalPolicy(), nil, HandBack{}, false, false); !dec.Ready {
		t.Fatalf("Decide = %+v, want ready", dec)
	}
}

// TestASelfBasedRecordBreaksTheChain: a record measured from its own head
// selected nothing, which is what a forged base buys (F19). The walk also
// stops on a cycle.
func TestASelfBasedRecordBreaksTheChain(t *testing.T) {
	records := []verify.Record{chainRecord(1, verify.ScopeSince, chainB, chainBase(chainB), true)}
	if got := verifiedChainOn(records, chainB, chainB); got != nil {
		t.Fatalf("the chain = %s, want none even when the base is the head", chainText(got))
	}
	cycle := []verify.Record{
		chainRecord(1, verify.ScopeSince, chainA, chainBase(chainB), true),
		chainRecord(2, verify.ScopeSince, chainB, chainBase(chainA), true),
	}
	if got := verifiedChainOn(cycle, chainB, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none for a cycle", chainText(got))
	}
}

// TestAReRunLinkKeepsTheChain: a re-run of a link's failures sits on the same
// head and keeps that link's base, so the chain runs through it.
func TestAReRunLinkKeepsTheChain(t *testing.T) {
	rerun := chainRecord(2, verify.ScopeSince, chainA, chainBase(chainFrozen), true)
	rerun.Rerun = true
	records := []verify.Record{
		chainRecord(1, verify.ScopeSince, chainA, chainBase(chainFrozen), false),
		rerun,
		chainRecord(3, verify.ScopeSince, chainB, chainBase(chainA), true),
	}
	got := verifiedChainOn(records, chainB, chainFrozen)
	if len(got) != 2 || got[1].N != 2 {
		t.Fatalf("the chain = %s, want #3 then the re-run #2", chainText(got))
	}
}

// TestAFailedScopeRecordIsNeverALink: the failures-only record a fix round
// leaves on a new head vouches for nothing but itself.
func TestAFailedScopeRecordIsNeverALink(t *testing.T) {
	records := []verify.Record{
		chainRecord(1, verify.ScopeFailed, chainA, chainBase(chainFrozen), true),
		chainRecord(2, verify.ScopeSince, chainB, chainBase(chainA), true),
	}
	if got := verifiedChainOn(records, chainB, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none through a failed-scope record", chainText(got))
	}
}

// TestAnEmptyFrozenBaseEndsNoChain: with no base frozen, a base_sha of "" is
// not the frozen base.
func TestAnEmptyFrozenBaseEndsNoChain(t *testing.T) {
	records := []verify.Record{chainRecord(1, verify.ScopeSince, chainB, chainBase(""), true)}
	if got := verifiedChainOn(records, chainB, ""); got != nil {
		t.Fatalf("the chain = %s, want none", chainText(got))
	}
}

// TestAnIncompleteRerunNeverVerifies: a rerun counts when the test it follows
// finished. Otherwise it is no link and no head, and the failure stays its
// commit's latest test.
func TestAnIncompleteRerunNeverVerifies(t *testing.T) {
	for name, excused := range map[string]bool{"passed": false, "excused": true} {
		t.Run(name, func(t *testing.T) { testAnIncompleteRerun(t, excused) })
	}
}

func testAnIncompleteRerun(t *testing.T, excused bool) {
	fail := chainRecord(1, verify.ScopeRun, chainB, chainBase(chainFrozen), false)
	rerun := chainRecord(2, verify.ScopeRetry, chainB, chainBase(chainFrozen), true)
	rerun.Rerun, rerun.Passed, rerun.Excused = true, !excused, excused
	if got := verifiedChainOn([]verify.Record{fail, rerun}, chainB, chainFrozen); got == nil {
		t.Fatal("a rerun whose record says nothing is not counted")
	}
	fail.Incomplete, rerun.Incomplete = "a list", "a list"
	records := []verify.Record{fail, rerun}
	if got := latestVerifiedTest(records, chainB, chainFrozen); got == nil || got.N != 1 {
		t.Fatalf("latest = %+v, want the failure", got)
	}
	if got := latestVerifiedTest(records[1:], chainB, chainFrozen); got != nil {
		t.Fatalf("latest = %+v, want none", got)
	}
	head := chainRecord(3, verify.ScopeSince, chainA, chainBase(chainB), true)
	if got := verifiedChainOn([]verify.Record{rerun, head}, chainA, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none through an incomplete link", chainText(got))
	}
	whole := chainRecord(4, verify.ScopeRun, chainB, chainBase(chainFrozen), true)
	if got := latestVerifiedTest(append(records, whole), chainB, chainFrozen); got == nil || got.N != 4 {
		t.Fatalf("latest = %+v, want the whole pass", got)
	}
}

// TestAPickedRecordNeverVerifies: a record the agent narrowed is no link and no
// head, whatever its base says.
func TestAPickedRecordNeverVerifies(t *testing.T) {
	picked := chainRecord(1, verify.ScopeSince, chainB, chainBase(chainFrozen), true)
	picked.Picked = true
	if got := verifiedChainOn([]verify.Record{picked}, chainB, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none", chainText(got))
	}
	head := chainRecord(2, verify.ScopeSince, chainB, chainBase(chainA), true)
	link := chainRecord(1, verify.ScopeSince, chainA, chainBase(chainFrozen), true)
	link.Picked = true
	if got := verifiedChainOn([]verify.Record{link, head}, chainB, chainFrozen); got != nil {
		t.Fatalf("the chain = %s, want none through a picked link", chainText(got))
	}
}

// TestAFailedTestIsTheLatest: a failure on a clean tree is its commit's latest
// test whatever it measured, so an older pass never hides it. A pass keeps the
// narrower rule, and only a whole one clears it.
func TestAFailedTestIsTheLatest(t *testing.T) {
	pass := chainRecord(1, verify.ScopeRun, chainB, chainBase(chainFrozen), true)
	for name, edit := range map[string]func(*verify.Record){
		"since with no chain": func(r *verify.Record) { r.Scope, r.BaseSHA = verify.ScopeSince, chainBase(chainA) },
		"failed":              func(r *verify.Record) { r.Scope = verify.ScopeFailed },
		"retry":               func(r *verify.Record) { r.Scope = verify.ScopeRetry },
		"picked":              func(r *verify.Record) { r.Picked = true },
		"a loop selection":    func(r *verify.Record) { r.TestSelection = &verify.RecordSelection{Selected: 1, Total: 9} },
	} {
		t.Run(name, func(t *testing.T) {
			fail := chainRecord(2, verify.ScopeRun, chainB, chainBase(chainFrozen), false)
			edit(&fail)
			if got := latestVerifiedTest([]verify.Record{pass, fail}, chainB, chainFrozen); got == nil || got.N != 2 {
				t.Fatalf("latest = %+v, want the failure", got)
			}
			if got := verifiedChainOn([]verify.Record{pass, fail}, chainB, chainFrozen); got != nil {
				t.Fatalf("the chain = %s, want none", chainText(got))
			}
			narrow := fail
			narrow.N, narrow.Passed, narrow.Scope = 3, true, verify.ScopeFailed
			whole := chainRecord(4, verify.ScopeRun, chainB, chainBase(chainFrozen), true)
			if got := latestVerifiedTest([]verify.Record{pass, fail, narrow}, chainB, chainFrozen); got == nil || got.N != 2 {
				t.Fatalf("latest = %+v, want the failure a narrow pass does not clear", got)
			}
			if got := latestVerifiedTest([]verify.Record{pass, fail, narrow, whole}, chainB, chainFrozen); got == nil || got.N != 4 {
				t.Fatalf("latest = %+v, want the whole pass", got)
			}
			since := chainRecord(5, verify.ScopeSince, chainA, chainBase(chainB), true)
			if got := verifiedChainOn([]verify.Record{pass, fail, since}, chainA, chainFrozen); got != nil {
				t.Fatalf("the chain = %s, want none through a commit a newer test failed on", chainText(got))
			}
			fail.CleanTree = false
			if got := latestVerifiedTest([]verify.Record{pass, fail}, chainB, chainFrozen); got == nil || got.N != 1 {
				t.Fatalf("latest = %+v, want the pass: the failure was not of the commit", got)
			}
		})
	}
}

const (
	inheritOld = "20260926-100000-aa01"
	inheritMid = "20260926-110000-aa02"
	inheritNow = "20260926-120000-aa03"
)

// inheritCase is a follow-up on chainB whose previous run, mid, follows old. As
// built, mid tested chainB since chainA and old passed chainA whole, so the
// follow-up inherits both.
type inheritCase struct {
	r                *run
	store            *runstore.Store
	old, mid         *runstore.Record
	oldTask, midTask *task.Spec
	// after damages the stored objects.
	after func(t *testing.T, c *inheritCase)
}

func newInheritCase(t *testing.T) *inheritCase {
	t.Helper()
	bucket := memblob.OpenBucket(nil)
	t.Cleanup(func() { bucket.Close() })
	store := runstore.Open(bucket, "acme-app", inheritNow)
	spec := func(id, previous string) *task.Spec {
		s := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "app", Task: "x",
			PublicationInputs: []task.PublicationInput{{Name: "lib", Version: "1.2.3", Run: inheritOld}}}
		if previous != "" {
			s.PreviousRun, s.PreviousRunNewest, s.PR, s.Branch = previous, true, 1, "fugaro/"+inheritOld
		}
		return s
	}
	record := func(id, previous string, v verify.Record) *runstore.Record {
		v.Runner, v.ScopeFilter, v.ShardEnv = true, verify.ScopeFilterText("TestX", "./..."), []string{"RUN_E2E=1"}
		return &runstore.Record{Version: 1, RunID: id, Workflow: "app", ConfigSHA256: "c0", Outcome: runstore.OutcomeDraft,
			FollowUp: &runstore.FollowUp{PreviousRun: previous}, Verify: []verify.Record{v}}
	}
	r := &run{d: Deps{Store: store, Log: slog.New(slog.DiscardHandler)}, spec: spec(inheritNow, inheritMid),
		rec: &runstore.Record{Workflow: "app", ConfigSHA256: "c0"}, follow: &followState{startSHA: chainB},
		verifySettings: &verify.Settings{BaseSHA: chainFrozen, VerifyRun: "TestX", VerifyPackages: "./...", ShardEnv: map[string]string{"RUN_E2E": "1"}}}
	mid := record(inheritMid, inheritOld, chainRecord(7, verify.ScopeSince, chainB, chainBase(chainA), true))
	mid.InheritedVerify = &runstore.InheritedVerify{RunID: inheritOld, N: 4, HeadSHA: chainA}
	return &inheritCase{r: r, store: store,
		old: record(inheritOld, "", chainRecord(4, verify.ScopeRun, chainA, chainBase(chainFrozen), true)), oldTask: spec(inheritOld, ""),
		mid: mid, midTask: spec(inheritMid, inheritOld)}
}

func (c *inheritCase) load(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for _, p := range []struct {
		rec  *runstore.Record
		spec *task.Spec
	}{{c.old, c.oldTask}, {c.mid, c.midTask}} {
		s := c.store.Sibling(p.rec.RunID)
		if err := s.WriteRecord(ctx, p.rec); err != nil {
			t.Fatal(err)
		}
		if err := s.WriteTask(ctx, p.spec); err != nil {
			t.Fatal(err)
		}
	}
	if c.after != nil {
		c.after(t, c)
	}
	c.r.inheritVerifies(ctx)
}

func (c *inheritCase) wantBoth(t *testing.T) {
	t.Helper()
	got := c.r.trustedVerifyRecords()
	if len(got) != 2 || got[0].N != 4 || got[0].FromRun != inheritOld || got[1].N != 7 || got[1].FromRun != inheritMid {
		t.Fatalf("trusted = %+v, want #4 of the old run, then #7 of the middle one", got)
	}
	if iv := c.r.rec.InheritedVerify; iv == nil || iv.RunID != inheritMid || iv.N != 7 || iv.HeadSHA != chainB {
		t.Fatalf("inherited_verify = %+v", iv)
	}
	if own := c.r.runnerVerifyRecords(); len(own) != 0 {
		t.Fatalf("this run's own records = %+v, want none", own)
	}
}

func TestAnotherImageBuildStillInherits(t *testing.T) {
	c := newInheritCase(t)
	c.old.Image, c.mid.Image = &runstore.ImageInfo{BakedCommit: chainB}, nil
	c.r.rec.Image = &runstore.ImageInfo{BakedCommit: chainA}
	c.load(t)
	c.wantBoth(t)
}

// TestNothingIsInheritedOnAnyDoubt changes one thing at a time in a chain that
// is otherwise inherited whole.
func TestNothingIsInheritedOnAnyDoubt(t *testing.T) {
	fails := func(edit func(*verify.Record)) func(*inheritCase) {
		return func(c *inheritCase) {
			v := chainRecord(8, verify.ScopeRun, chainB, chainBase(chainFrozen), false)
			v.Runner, v.ScopeFilter, v.ShardEnv = true, c.mid.Verify[0].ScopeFilter, c.mid.Verify[0].ShardEnv
			edit(&v)
			c.mid.Verify = append(c.mid.Verify, v)
		}
	}
	// between makes mid a run that tested nothing, on the commit old passed.
	between := func(outcome runstore.Outcome, iv *runstore.InheritedVerify) func(*inheritCase) {
		return func(c *inheritCase) {
			c.mid.Verify, c.mid.Outcome, c.mid.InheritedVerify = nil, outcome, iv
			c.r.follow.startSHA = chainA
		}
	}
	iv := &runstore.InheritedVerify{RunID: inheritOld, N: 4, HeadSHA: chainA, Tests: 3}
	for name, edit := range map[string]func(*inheritCase){
		"unmarked":                    func(c *inheritCase) { c.mid.Verify[0].Runner = false },
		"an unmarked link":            func(c *inheritCase) { c.old.Verify[0].Runner = false },
		"failed":                      func(c *inheritCase) { c.mid.Verify[0].Passed = false },
		"excused":                     func(c *inheritCase) { c.mid.Verify[0].Passed, c.mid.Verify[0].Excused = false, true },
		"an excused link":             func(c *inheritCase) { c.old.Verify[0].Passed, c.old.Verify[0].Excused = false, true },
		"a failed link":               func(c *inheritCase) { c.old.Verify[0].Passed = false },
		"a later whole failure":       fails(func(*verify.Record) {}),
		"a later since failure":       fails(func(v *verify.Record) { v.Scope, v.BaseSHA = verify.ScopeSince, chainBase(chainA) }),
		"a later retry failure":       fails(func(v *verify.Record) { v.Scope = verify.ScopeRetry }),
		"a later failed-only failure": fails(func(v *verify.Record) { v.Scope = verify.ScopeFailed }),
		"a later picked failure":      fails(func(v *verify.Record) { v.Picked = true }),
		// The gate runs first and its record has no mark; the pass after it does not clear it.
		"an earlier run's red gate": func(c *inheritCase) {
			gate := chainRecord(1, verify.ScopeSince, chainB, chainBase(chainFrozen), false)
			c.mid.Verify = append([]verify.Record{gate}, c.mid.Verify...)
		},
		"a later failure on a link": fails(func(v *verify.Record) { v.HeadSHA, v.Scope = chainA, verify.ScopeFailed }),
		"an earlier run's red gate on a link": func(c *inheritCase) {
			c.mid.Verify = append(c.mid.Verify, chainRecord(8, verify.ScopeRun, chainA, chainBase(chainFrozen), false))
		},
		// A runner of an earlier release may have rerun less than its record says.
		"a link passed by a rerun": func(c *inheritCase) {
			c.old.Verify[0].Rerun, c.old.Verify[0].Scope = true, verify.ScopeRetry
		},
		"an unmarked pass over a failed link": func(c *inheritCase) {
			c.old.Verify[0].Passed = false
			c.mid.Verify = append(c.mid.Verify, chainRecord(8, verify.ScopeRun, chainB, chainBase(chainFrozen), true))
		},
		"unclean":            func(c *inheritCase) { c.mid.Verify[0].CleanTree = false },
		"picked":             func(c *inheritCase) { c.mid.Verify[0].Picked = true },
		"incomplete":         func(c *inheritCase) { c.mid.Verify[0].Incomplete = "a list" },
		"an incomplete link": func(c *inheritCase) { c.old.Verify[0].Incomplete = "a list" },
		"selected": func(c *inheritCase) {
			c.mid.Verify[0].TestSelection = &verify.RecordSelection{Selected: 1, Total: 1, End: true}
		},
		"another commit":                  func(c *inheritCase) { c.r.follow.startSHA = chainFrozen },
		"another workflow":                func(c *inheritCase) { c.mid.Workflow = "web" },
		"another config":                  func(c *inheritCase) { c.mid.ConfigSHA256 = "c1" },
		"another config on a link":        func(c *inheritCase) { c.old.ConfigSHA256 = "c1" },
		"no config digest":                func(c *inheritCase) { c.r.rec.ConfigSHA256, c.mid.ConfigSHA256, c.old.ConfigSHA256 = "", "", "" },
		"another launch variable":         func(c *inheritCase) { c.r.verifySettings.ShardEnv["RUN_E2E"] = "2" },
		"another scope":                   func(c *inheritCase) { c.r.verifySettings.VerifyRun = "TestY" },
		"a redacted scope":                func(c *inheritCase) { c.r.addSecret("TestX") },
		"a redacted launch variable":      func(c *inheritCase) { c.r.addSecret("RUN_E2E=1") },
		"another publication input":       func(c *inheritCase) { c.midTask.PublicationInputs[0].Version = "1.2.4" },
		"no publication input":            func(c *inheritCase) { c.r.spec.PublicationInputs = nil },
		"another base":                    func(c *inheritCase) { c.r.verifySettings.BaseSHA = "cccc3333cccc3333cccc3333cccc3333cccc3333" },
		"an empty base":                   func(c *inheritCase) { c.r.verifySettings.BaseSHA = ""; c.old.Verify[0].BaseSHA = chainBase("") },
		"a whole pass with no base":       func(c *inheritCase) { c.old.Verify[0].BaseSHA = nil },
		"a release bump":                  func(c *inheritCase) { c.r.spec.ReleaseBump = []task.ReleaseBump{{Name: "lib"}} },
		"a release bump before":           func(c *inheritCase) { c.midTask.ReleaseBump = []task.ReleaseBump{{Name: "lib"}} },
		"a paused run between":            between(runstore.OutcomeNone, nil),
		"a draft that inherited nothing":  between(runstore.OutcomeDraft, nil),
		"a paused run that had inherited": between(runstore.OutcomeNone, iv),
		"an A/B pair":                     func(c *inheritCase) { c.r.spec.AB = &task.AB{PairID: "p", Arm: task.ABArmChampion} },
		"a first run":                     func(c *inheritCase) { c.r.follow = nil },
		"a review run":                    func(c *inheritCase) { c.r.review = true },
		"an evaluate run":                 func(c *inheritCase) { c.r.evaluate = true },
		"an unreadable record": func(c *inheritCase) {
			c.after = func(t *testing.T, c *inheritCase) { c.spoil(t, inheritMid, "result.json") }
		},
		"an unreadable record on a link": func(c *inheritCase) {
			c.after = func(t *testing.T, c *inheritCase) { c.spoil(t, inheritOld, "result.json") }
		},
		"an unreadable task": func(c *inheritCase) {
			c.after = func(t *testing.T, c *inheritCase) { c.spoil(t, inheritMid, "task.json") }
		},
		"a newer run may exist":           func(c *inheritCase) { c.r.spec.PreviousRunNewest = false },
		"a newer run may exist on a link": func(c *inheritCase) { c.midTask.PreviousRunNewest = false },
		// It stands for no run before it.
		"a run that dropped what it inherited": func(c *inheritCase) { c.mid.InheritedVerify = nil },
		"a dirty failure on a link": func(c *inheritCase) {
			fails(func(v *verify.Record) { v.HeadSHA, v.CleanTree = chainA, false })(c)
			c.mid.InheritedVerify = nil
		},
		// A test that dirties the tree may have started on the commit itself.
		"a later failure on a dirty tree": fails(func(v *verify.Record) { v.CleanTree = false }),
	} {
		t.Run(name, func(t *testing.T) {
			c := newInheritCase(t)
			edit(c)
			c.load(t)
			if got := c.r.trustedVerifyRecords(); len(got) != 0 || c.r.rec.InheritedVerify != nil {
				t.Fatalf("inherited %s (%+v), want nothing", chainText(got), c.r.rec.InheritedVerify)
			}
		})
	}
	t.Run("the chain unchanged", func(t *testing.T) {
		c := newInheritCase(t)
		c.load(t)
		c.wantBoth(t)
	})
	for depth, want := range map[int]bool{publishChainDepth: true, publishChainDepth + 1: false} {
		t.Run(fmt.Sprintf("a pass %d runs back", depth), func(t *testing.T) {
			c := newInheritCase(t)
			between(runstore.OutcomeReady, iv)(c)
			c.after = func(t *testing.T, c *inheritCase) {
				previous := inheritOld
				for i := range depth - 1 {
					rec, spec := *c.mid, *c.midTask
					rec.RunID = fmt.Sprintf("20260928-100000-%04x", i)
					spec.RunID, spec.PreviousRun = rec.RunID, previous
					s := c.store.Sibling(rec.RunID)
					if err := errors.Join(s.WriteRecord(context.Background(), &rec), s.WriteTask(context.Background(), &spec)); err != nil {
						t.Fatal(err)
					}
					previous = rec.RunID
				}
				c.r.spec.PreviousRun = previous
			}
			c.load(t)
			if got := c.r.rec.InheritedVerify != nil; got != want {
				t.Fatalf("inherited = %v, want %v", got, want)
			}
		})
	}
	t.Run("a ready run that inherited is walked past", func(t *testing.T) {
		c := newInheritCase(t)
		between(runstore.OutcomeReady, iv)(c)
		c.load(t)
		if got := c.r.rec.InheritedVerify; got == nil || got.RunID != inheritOld || got.N != 4 {
			t.Fatalf("inherited_verify = %+v, want the old run's own", got)
		}
	})
}

func (c *inheritCase) spoil(t *testing.T, id, name string) {
	t.Helper()
	if err := c.store.Sibling(id).PutFile(context.Background(), name, []byte("{"), "application/json"); err != nil {
		t.Fatal(err)
	}
}

// TestKnownFailuresPartialIsNotTheWholeRun: an excused record passes the checks
// a passed one does, so a partial verify never stands for the whole change.
func TestKnownFailuresPartialIsNotTheWholeRun(t *testing.T) {
	excused := func(n int, scope verify.Scope, head, base string) verify.Record {
		r := chainRecord(n, scope, head, chainBase(base), false)
		r.Excused = true
		return r
	}
	picked := excused(1, verify.ScopeRun, chainA, chainFrozen)
	picked.Picked = true
	loop := excused(1, verify.ScopeRun, chainA, chainFrozen)
	loop.TestSelection = &verify.RecordSelection{Selected: 1, Total: 2}
	for name, r := range map[string]verify.Record{
		"picked": picked, "loop selection": loop,
		"failed only":         excused(1, verify.ScopeFailed, chainA, chainFrozen),
		"since without chain": excused(1, verify.ScopeSince, chainA, chainB),
	} {
		if got := latestVerifiedTest([]verify.Record{r}, chainA, chainFrozen); got != nil {
			t.Errorf("%s: an excused partial verify counts as the whole run", name)
		}
	}
	// A whole one counts, and links a later pass to it.
	records := []verify.Record{excused(1, verify.ScopeRun, chainA, chainFrozen), chainRecord(2, verify.ScopeSince, chainB, chainBase(chainA), true)}
	if latestVerifiedTest(records, chainA, chainFrozen) == nil || verifiedChainOn(records, chainB, chainFrozen) == nil {
		t.Error("an excused whole verify does not count within the run")
	}
}

// TestKnownFailuresNotInherited: across runs only passed counts, so an excused
// record of an earlier run is no link of an inherited chain.
func TestKnownFailuresNotInherited(t *testing.T) {
	c := newInheritCase(t)
	c.old.Verify[0].Passed, c.old.Verify[0].Excused = false, true
	c.load(t)
	if got := c.r.trustedVerifyRecords(); len(got) != 0 {
		t.Fatalf("inherited %+v over an excused record", got)
	}
}

// selectedInheritCase is an inheritCase whose two runs selected their tests:
// old passed one file on chainB and mid, which inherited it, the other.
func selectedInheritCase(t *testing.T) *inheritCase {
	c := newInheritCase(t)
	c.r.wf.TestSelection = &config.TestSelection{}
	for rec, file := range map[*runstore.Record]string{c.old: "a_test.go", c.mid: "b_test.go"} {
		v := &rec.Verify[0]
		v.HeadSHA, v.Scope, v.BaseSHA = chainB, verify.ScopeRun, chainBase(chainFrozen)
		v.TestSelection = &verify.RecordSelection{Selected: 1, Total: 9, End: true, Covered: true, Files: []string{file}}
	}
	return c
}

// TestASelectionIsInheritedOnlyWithoutDoubt changes one thing at a time in two
// runs whose selected passes are otherwise both inherited.
func TestASelectionIsInheritedOnlyWithoutDoubt(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*inheritCase)
		want string
	}{
		"both":           {func(*inheritCase) {}, "a_test.go b_test.go"},
		"another base":   {func(c *inheritCase) { c.old.Verify[0].BaseSHA, c.mid.Verify[0].BaseSHA = nil, chainBase(chainA) }, "a_test.go b_test.go"},
		"selection off":  {func(c *inheritCase) { c.r.wf.TestSelection = nil }, ""},
		"another commit": {func(c *inheritCase) { c.r.follow.startSHA = chainA }, ""},
		"another config": {func(c *inheritCase) { c.mid.ConfigSHA256 = "c1" }, ""},
		"unmarked":       {func(c *inheritCase) { c.mid.Verify[0].Runner = false }, "a_test.go"},
		"failed":         {func(c *inheritCase) { c.mid.Verify[0].Passed = false }, ""},
		"excused":        {func(c *inheritCase) { c.mid.Verify[0].Passed, c.mid.Verify[0].Excused = false, true }, ""},
		"unclean":        {func(c *inheritCase) { c.mid.Verify[0].CleanTree = false }, "a_test.go"},
		"picked":         {func(c *inheritCase) { c.mid.Verify[0].Picked = true }, "a_test.go"},
		"failures alone": {func(c *inheritCase) { c.mid.Verify[0].Scope = verify.ScopeFailed }, "a_test.go"},
		"a rerun":        {func(c *inheritCase) { c.mid.Verify[0].Rerun = true }, "a_test.go"},
		// The newer run's pass came after what the older one leaves in doubt.
		"an older run failed":      {func(c *inheritCase) { c.old.Verify[0].Passed = false }, "b_test.go"},
		"an older run was excused": {func(c *inheritCase) { c.old.Verify[0].Passed, c.old.Verify[0].Excused = false, true }, "b_test.go"},
		"an older run unread": {func(c *inheritCase) {
			c.after = func(t *testing.T, c *inheritCase) { c.spoil(t, inheritOld, "result.json") }
		}, "b_test.go"},
		"it had dropped the older": {func(c *inheritCase) { c.mid.InheritedVerify = nil }, "b_test.go"},
	} {
		t.Run(name, func(t *testing.T) {
			c := selectedInheritCase(t)
			tc.edit(c)
			c.load(t)
			var files []string
			for _, v := range c.r.trustedVerifyRecords() {
				if v.TestSelection.End || v.TestSelection.Covered {
					t.Errorf("inherited as the run's last verify: %+v", v.TestSelection)
				}
				files = append(files, v.TestSelection.Files...)
			}
			if got := strings.Join(files, " "); got != tc.want {
				t.Fatalf("inherited %q, want %q", got, tc.want)
			}
			if latest := latestVerifiedTest(c.r.trustedVerifyRecords(), chainB, chainFrozen); latest != nil {
				t.Fatalf("an inherited selection verifies the commit: %+v", latest)
			}
			if held := c.r.heldVerifyRecords(); len(held) != 0 {
				t.Fatalf("an inherited selection is a base: %+v", held)
			}
			if iv := c.r.rec.InheritedVerify; (iv != nil) != (tc.want != "") || iv != nil && (iv.Selected != 1 || iv.Total != 9) {
				t.Fatalf("inherited_verify = %+v", iv)
			}
		})
	}
}

// TestARecordWithNoFilesIsNotInherited: one an older release wrote, or one past
// the cap, does not say which files passed.
func TestARecordWithNoFilesIsNotInherited(t *testing.T) {
	c := selectedInheritCase(t)
	c.old.Verify[0].TestSelection.Files, c.mid.Verify[0].TestSelection.Files = nil, nil
	c.load(t)
	if got := c.r.trustedVerifyRecords(); len(got) != 0 || c.r.rec.InheritedVerify != nil {
		t.Fatalf("inherited %+v (%+v)", got, c.r.rec.InheritedVerify)
	}
}

// TestAWholePassIsInheritedOverSelections: with a chain, the selections beside
// it are not needed.
func TestAWholePassIsInheritedOverSelections(t *testing.T) {
	c := selectedInheritCase(t)
	c.old.Verify[0].TestSelection = nil
	c.load(t)
	if got := c.r.trustedVerifyRecords(); len(got) != 1 || got[0].N != 4 || got[0].TestSelection != nil || c.r.rec.InheritedVerify.Total != 0 {
		t.Fatalf("inherited %+v (%+v), want the whole pass alone", got, c.r.rec.InheritedVerify)
	}
}

// TestDecideNamesAnUnfinishedSuite: the reason and class of a suite that did
// not finish are not those of failing tests.
func TestDecideNamesAnUnfinishedSuite(t *testing.T) {
	rec := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, ExitCode: 1, Unfinished: true}
	dec := decide([]verify.Record{rec}, "abc", &runstore.ReviewSummary{Round: 1, Verdict: "ship"}, FindingsPolicy{}, nil)
	if dec.Ready || dec.Reason != ReasonUnfinishedSuite || dec.Class != failure.UnverifiedFinalCommit {
		t.Fatalf("Decide = %+v", dec)
	}
	if len(ReasonUnfinishedSuite) > 140 {
		t.Fatalf("the reason is %d characters", len(ReasonUnfinishedSuite))
	}
}

// TestDecideNamesTheFirstRunsFailure: a rerun that named no failed test does not
// hide the one the first run named, and the reason stays one short line.
func TestDecideNamesTheFirstRunsFailure(t *testing.T) {
	long := "example.com/" + strings.Repeat("deep/", 40) + "pkg.TestLong"
	for _, tc := range []struct {
		named []string
		want  string
	}{
		{[]string{"p.B"}, "the first test run failed p.B; the rerun failed and named no failed test"},
		{append([]string{long}, make([]string, 1000)...), "pkg.TestLong and 1000 more; the rerun failed and named no failed test"},
		{[]string{"p.B\nC"}, "p.B"},
	} {
		rec := verify.Record{Kind: verify.KindTest, HeadSHA: "abc", CleanTree: true, ExitCode: 1, Unfinished: true, Named: tc.named}
		dec := decide([]verify.Record{rec}, "abc", &runstore.ReviewSummary{Round: 1, Verdict: "ship"}, FindingsPolicy{}, nil)
		if dec.Ready || !strings.Contains(dec.Reason, tc.want) || dec.Class != failure.UnverifiedFinalCommit || dec.Kind != KindBlocked {
			t.Fatalf("Decide = %+v, want %q", dec, tc.want)
		}
		if n := utf8.RuneCountInString(dec.Reason); n > 140 || strings.Contains(dec.Reason, "\n") {
			t.Fatalf("the reason is %d characters: %q", n, dec.Reason)
		}
	}
}
