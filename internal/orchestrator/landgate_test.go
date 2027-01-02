package orchestrator_test

//fugaro:labels orchestrator

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	gateRun    = "20270101-120000-ab12"
	gateReview = "20270101-130000-cd34"
)

var (
	gateHead  = strings.Repeat("a", 40)
	gateOther = strings.Repeat("b", 40)
	gateNow   = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
)

// landFacts is a pull request that lands with no review under signed-sensitive,
// on the run's own tests. Its item depends on another node's.
func landFacts() orchestrator.LandFacts {
	return orchestrator.LandFacts{
		Now: gateNow, Running: true,
		State: orchestrator.State{
			WorkItems: []orchestrator.WorkItem{{ID: "wi-1", Phase: orchestrator.PhaseReview, RunID: gateRun, DependsOn: []string{"other/wi-9"}}},
			Intents: []orchestrator.Intent{
				{ID: "wi-1:1", RunID: gateRun, Outcome: orchestrator.OutcomeSucceeded, Kind: orchestrator.IntentRun, Base: "main"},
				{ID: "wi-1:2", RunID: gateReview, Outcome: orchestrator.OutcomeSucceeded, Kind: orchestrator.IntentReview, Base: "main", PR: 7},
			},
		},
		ItemID: "wi-1",
		Cross:  map[string]orchestrator.Phase{"other/wi-9": orchestrator.PhaseDone},
		Policy: projectpolicy.LandingSignedSensitive,
		RunID:  gateRun, Outcome: runstore.OutcomeReady, PushedHead: gateHead, PushedAt: gateNow.Add(-time.Hour), TestsPassed: true,
		Read: gitprov.LandRead{
			PR: gitprov.PRInfo{Number: 7, State: gitprov.PROpen, Base: "main", AuthorID: "99", HeadSHA: gateHead,
				SourceBranch: "fugaro/" + gateRun + "--a-title", SourceRepo: "acme/web"},
			BaseSHA: gateOther, Paths: []string{"src/a.go"}, PathsComplete: true,
			Conflict: gitprov.LandConflictNone, Reviews: gitprov.LandReviewsNoneMissing,
			Checks: gitprov.LandChecksNone, BaseWithoutChecks: true,
		},
		Authors:      []string{"99", "{f}"},
		SecurityRead: true, Rigor: rigor.Pro,
	}
}

// reviewedFacts lands on a signed review, which its security path needs: a row
// the repository wrote, for no person is asked about one.
func reviewedFacts() orchestrator.LandFacts {
	f := landFacts()
	f.RepoSecurity = &config.Security{Patterns: []sensitivity.Pattern{{Name: "auth", Match: "src/**", Category: sensitivity.Guards}}}
	f.Review = &orchestrator.LandReview{RunID: gateReview, HeadSHA: gateHead, Base: "main", Verdict: runstore.VerdictShip, Clean: true}
	return f
}

// wantGate holds one answer to the verdict, and to a reason of one short line.
func wantGate(t *testing.T, name string, f orchestrator.LandFacts, want orchestrator.LandVerdict, says string) {
	t.Helper()
	got, why := orchestrator.LandGate(f)
	if got != want || !strings.Contains(why, says) {
		t.Errorf("%s: %q, %q; want %q and %q", name, got, why, want, says)
	}
	if n := utf8.RuneCountInString(why); n == 0 || n >= 140 || strings.Contains(why, "\n") {
		t.Errorf("%s: the reason is %d characters: %q", name, n, why)
	}
}

const (
	land   = orchestrator.LandNow
	wait   = orchestrator.LandWait
	review = orchestrator.LandNeedsReview
	person = orchestrator.LandNeedsPerson
)

func hold(f *orchestrator.LandFacts, id string) {
	f.State.Facts = map[string]orchestrator.Fact{orchestrator.HoldFactKey(id): {}}
}

// upstream makes the item build on wi-2 through @item:, with wi-2 in phase.
func upstream(f *orchestrator.LandFacts, phase orchestrator.Phase) {
	f.State.WorkItems[0].Context = []string{"acme/lib@item:wi-2"}
	f.State.WorkItems = append(f.State.WorkItems, orchestrator.WorkItem{ID: "wi-2", Repo: "acme/lib", Phase: phase})
}

// later adds a finished intent newer than the run whose work would land.
func later(kind orchestrator.IntentKind, outcome orchestrator.Outcome) func(*orchestrator.LandFacts) {
	return func(f *orchestrator.LandFacts) {
		f.State.Intents = append(f.State.Intents, orchestrator.Intent{ID: "wi-1:10", RunID: "r10", Outcome: outcome, Kind: kind, Base: "main", PR: 7})
	}
}

type landCase struct {
	name string
	set  func(*orchestrator.LandFacts)
	want orchestrator.LandVerdict
	says string
}

func runGate(t *testing.T, base func() orchestrator.LandFacts, cases []landCase) {
	t.Helper()
	for _, tc := range cases {
		f := base()
		tc.set(&f)
		wantGate(t, tc.name, f, tc.want, tc.says)
	}
}

func TestLandGateLands(t *testing.T) {
	wantGate(t, "an ordinary change", landFacts(), land, "")
	wantGate(t, "a reviewed security path", reviewedFacts(), land, "")
}

func TestLandGateInputs(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, landFacts, []landCase{
		{"passing checks", func(f *F) { f.Read.Checks, f.TestsPassed, f.PushedAt = gitprov.LandChecksPass, false, time.Time{} }, land, ""},
		{"passing checks, just pushed", func(f *F) { f.Read.Checks, f.PushedAt = gitprov.LandChecksPass, gateNow.Add(-9*time.Minute) }, wait, "another check"},
		{"passing checks, settled", func(f *F) { f.Read.Checks, f.PushedAt = gitprov.LandChecksPass, gateNow.Add(-10*time.Minute) }, land, ""},
		{"a failing check", func(f *F) { f.Read.Checks = gitprov.LandChecksFail }, person, "fails"},
		{"running checks", func(f *F) { f.Read.Checks, f.Read.ChecksMoving = gitprov.LandChecksPending, true }, wait, "running"},
		{"checks all skipped", func(f *F) { f.Read.Checks = gitprov.LandChecksPending }, person, "skipped"},
		{"checks all skipped, just pushed", func(f *F) { f.Read.Checks, f.PushedAt = gitprov.LandChecksPending, gateNow.Add(-time.Minute) }, wait, "just pushed"},
		{"checks nobody knows", func(f *F) { f.Read.Checks = "new" }, wait, "could not be read"},
		{"no checks, just pushed", func(f *F) { f.PushedAt = gateNow.Add(-9 * time.Minute) }, wait, "just pushed"},
		{"no checks, settled", func(f *F) { f.PushedAt = gateNow.Add(-10 * time.Minute) }, land, ""},
		{"no checks, pushed in the future", func(f *F) { f.PushedAt = gateNow.Add(time.Hour) }, wait, "just pushed"},
		{"no checks, no test pass", func(f *F) { f.TestsPassed = false }, person, "no passing tests"},

		{"a conflict", func(f *F) { f.Read.Conflict = gitprov.LandConflictFound }, orchestrator.LandConflicted, "rebase"},
		{"a conflict not computed", func(f *F) { f.Read.Conflict = gitprov.LandConflictComputing }, wait, "conflicts"},
		{"a conflict answer nobody knows", func(f *F) { f.Read.Conflict = "new" }, wait, "conflicts"},
		{"a review missing", func(f *F) { f.Read.Reviews = gitprov.LandReviewsMissing }, person, "approve"},
		{"changes requested", func(f *F) { f.Read.Reviews = gitprov.LandReviewsChangesRequested }, person, "changes"},
		{"reviews not reported", func(f *F) { f.Read.Reviews = gitprov.LandReviewsNotReported }, land, "did not report"},
		{"a reviews answer nobody knows", func(f *F) { f.Read.Reviews = "new" }, wait, "not known"},

		{"an item not in review", func(f *F) { f.State.WorkItems[0].Phase = orchestrator.PhaseCancelled }, wait, "not in review"},
		{"a merged pull request", func(f *F) { f.Read.PR.State, f.ReadErr = gitprov.PRMerged, gitprov.ErrPRNotOpen }, wait, "not open"},
		{"a run still going", func(f *F) {
			f.State.Intents = append(f.State.Intents, orchestrator.Intent{ID: "wi-1:3", RunID: "r3", Kind: orchestrator.IntentRebase, PR: 7})
		}, wait, "still going"},
		{"another item's run going", func(f *F) {
			f.State.Intents = append(f.State.Intents, orchestrator.Intent{ID: "wi-2:1", RunID: "r3", Kind: orchestrator.IntentRun})
		}, land, ""},
		{"its own landing intent open", func(f *F) {
			f.State.Intents = append(f.State.Intents, orchestrator.Intent{ID: "wi-1:3", RunID: "r3", Kind: orchestrator.IntentLand, PR: 7})
		}, land, ""},
		{"a paused item", func(f *F) { hold(f, "wi-1") }, wait, "release it"},
		{"a paused item beside a person's word", func(f *F) {
			hold(f, "wi-1")
			f.Policy = projectpolicy.LandingManual
			f.State.WorkItems[0].Land = &orchestrator.LandWord{By: "dimi", At: gateNow, HeadSHA: gateHead}
		}, wait, "release it"},
		{"another item paused", func(f *F) { hold(f, "wi-2") }, land, ""},
		{"an orchestrator that is switched off or paused", func(f *F) { f.Running = false }, wait, "orchestrator"},
		{"an @item upstream in review", func(f *F) { upstream(f, orchestrator.PhaseReview) }, wait, "wi-2"},
		{"an @item upstream cancelled", func(f *F) { upstream(f, orchestrator.PhaseCancelled) }, wait, "wi-2"},
		{"an @item upstream nobody knows", func(f *F) { upstream(f, "") }, wait, "wi-2"},
		{"an @item upstream missing", func(f *F) {
			upstream(f, orchestrator.PhaseDone)
			f.State.WorkItems = f.State.WorkItems[:1]
		}, wait, "wi-2"},
		{"an @item upstream landed", func(f *F) { upstream(f, orchestrator.PhaseDone) }, land, ""},
		{"a later follow-up that left a finding", later(orchestrator.IntentFollowUp, orchestrator.OutcomeSucceeded), person, "later run"},
		{"a later rebase", later(orchestrator.IntentRebase, orchestrator.OutcomeFailed), person, "later run"},
		{"a later follow-up from before kinds", later("", orchestrator.OutcomeFailed), person, "later run"},
		{"a later follow-up that never started", later(orchestrator.IntentFollowUp, orchestrator.OutcomeAbandoned), land, ""},
		{"a later judge", later(orchestrator.IntentJudge, orchestrator.OutcomeSucceeded), land, ""},
		{"an outage before the head was read", func(f *F) { f.Read.PR.HeadSHA, f.ReadErr = "", errors.New("502") }, wait, "asked again"},
		{"a dependency not done", func(f *F) { f.Cross["other/wi-9"] = orchestrator.PhaseReview }, wait, "waits for"},
		{"an upstream not merged", func(f *F) {
			f.State.WorkItems[0].PublicationsFrom = []string{"wi-2:lib"}
			f.State.WorkItems = append(f.State.WorkItems, orchestrator.WorkItem{ID: "wi-2", Repo: "acme/lib", Phase: orchestrator.PhaseReview})
		}, wait, "acme/lib"},
		{"an upstream merged, its version not taken", func(f *F) {
			f.State.WorkItems[0].PublicationsFrom = []string{"wi-2:lib"}
			f.State.WorkItems = append(f.State.WorkItems, orchestrator.WorkItem{ID: "wi-2", Repo: "acme/lib", Phase: orchestrator.PhaseDone})
		}, wait, "acme/lib"},
		{"an upstream released and taken", func(f *F) {
			f.State.WorkItems[0].PublicationsFrom = []string{"wi-2:lib"}
			f.State.WorkItems[0].Bump = &orchestrator.BumpState{Bumped: true}
			f.State.WorkItems = append(f.State.WorkItems, orchestrator.WorkItem{ID: "wi-2", Repo: "acme/lib", Phase: orchestrator.PhaseDone})
		}, land, ""},
		{"a run waiting for a release", func(f *F) { f.Outcome = runstore.OutcomeReleasePending }, wait, "release"},
	})
}

func TestLandGateUnreadableChecksNeverLand(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, landFacts, []landCase{
		{"no permission", func(f *F) { f.ReadErr = fmt.Errorf("x: %w", gitprov.ErrChecksPermission) }, person, "doctor"},
		{"an outage", func(f *F) { f.ReadErr = errors.New("502") }, wait, "asked again"},
		{"no answer", func(f *F) { f.Read.Checks = "" }, wait, "could not be read"},
	})
}

func TestLandGateRetargetedBaseGoesToAPerson(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, landFacts, []landCase{
		{"another base", func(f *F) { f.Read.PR.Base = "release" }, person, "not main"},
		{"long names", func(f *F) {
			f.Read.PR.Base = strings.Repeat("x\n", 300)
			f.State.Intents[0].Base = strings.Repeat("é", 300)
		}, person, "move it back"},
	})
}

func TestLandGateMigratedIntentGoesToAPerson(t *testing.T) {
	f := landFacts()
	f.State.Intents[0].Base, f.State.Intents[0].Kind = "", ""
	wantGate(t, "no stored base", f, person, "no record of the base")
}

// A follow-up's own base is from a record that the run before it can write, so
// the base is the one of the run that opened the pull request.
func TestLandGateFollowUpsDoNotNameTheBase(t *testing.T) {
	facts := func(opener, first string) orchestrator.LandFacts {
		f := landFacts()
		f.State.Intents = []orchestrator.Intent{
			{ID: "wi-1:1", RunID: "20260101-120000-ffff", Outcome: orchestrator.OutcomeSucceeded, Kind: orchestrator.IntentRun, Base: opener},
			{ID: "wi-1:2", RunID: "20260101-130000-eeee", Outcome: orchestrator.OutcomeSucceeded, Kind: orchestrator.IntentRun, Base: first, PR: 7},
			{ID: "wi-1:3", RunID: gateRun, Outcome: orchestrator.OutcomeSucceeded, Kind: orchestrator.IntentRun, Base: "main", PR: 7},
		}
		return f
	}
	wantGate(t, "the opener's base", facts("main", "release"), land, "")
	wantGate(t, "a forged follow-up, retargeted to match", facts("release", "main"), person, "not release")
	wantGate(t, "an opener with no base, and a forged follow-up", facts("", "main"), person, "no record of the base")
	f := facts("main", "main")
	f.State.Intents = f.State.Intents[1:]
	wantGate(t, "no opener on record", f, person, "no record of the base")
}

func TestLandGateStrangersPRGoesToAPerson(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, landFacts, []landCase{
		{"a fork", func(f *F) { f.Read.Fork = true }, person, "fork"},
		{"a fork, which the host cannot read", func(f *F) { f.Read, f.ReadErr = gitprov.LandRead{PR: f.Read.PR, Fork: true}, errors.New("x") }, person, "fork"},
		{"another author", func(f *F) { f.Read.PR.AuthorID = "1" }, person, "did not open"},
		{"no author, beside an empty account", func(f *F) { f.Read.PR.AuthorID, f.Authors = "", []string{""} }, person, "did not open"},
		{"an author known by its second name", func(f *F) { f.Read.PR.AuthorID, f.Read.AuthorUUID = "x", "{f}" }, land, ""},
		{"a branch of no run", func(f *F) { f.Read.PR.SourceBranch = "feature" }, person, "branch"},
		{"another run's branch", func(f *F) { f.Read.PR.SourceBranch = "fugaro/20270101-120000-ffff" }, person, "branch"},
		{"another pull request than the intent's", func(f *F) { f.State.Intents[0].PR = 8 }, person, "branch"},
		// The branch is right, but the base is only the follow-up's own word.
		{"an earlier run's branch, which the intent follows", func(f *F) {
			f.State.Intents[0].PR, f.Read.PR.SourceBranch = 7, "fugaro/20260101-120000-ffff"
		}, person, "no record of the base"},
		{"a run nobody launched", func(f *F) { f.RunID = "20270101-120000-ffff" }, person, "did not start"},
		{"another item's run", func(f *F) { f.State.Intents[0].ID = "wi-2:1" }, person, "did not start"},
		{"a review run", func(f *F) { f.RunID = gateReview }, person, "did not start"},
	})
}

func TestLandGateHeadPushedAfterTheRunGoesToAPerson(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, landFacts, []landCase{
		{"a later commit", func(f *F) { f.Read.PR.HeadSHA = gateOther }, person, "new commits"},
		{"a later commit the read refused", func(f *F) { f.Read.PR.HeadSHA, f.ReadErr = gateOther, gitprov.ErrHeadMoved }, person, "new commits"},
		{"an abbreviated commit", func(f *F) { f.PushedHead = gateHead[:12] }, person, "new commits"},
		{"no commit at all", func(f *F) { f.PushedHead, f.Read.PR.HeadSHA = "", "" }, person, "new commits"},
	})
}

func TestLandGateWordAtAnotherHead(t *testing.T) {
	type F = orchestrator.LandFacts
	word := func(f *F, by, head string) {
		f.Policy = projectpolicy.LandingManual
		f.State.WorkItems[0].Land = &orchestrator.LandWord{By: by, At: gateNow, HeadSHA: head}
	}
	runGate(t, landFacts, []landCase{
		{"at this head", func(f *F) { word(f, "dimi", gateHead) }, land, ""},
		{"at another head", func(f *F) { word(f, "dimi", gateOther) }, person, "older commit"},
		{"from nobody", func(f *F) { word(f, "", gateHead) }, person, "manual"},
		{"beside a failing check", func(f *F) { word(f, "dimi", gateHead); f.Read.Checks = gitprov.LandChecksFail }, person, "fails"},
		{"in place of a signed review", func(f *F) { word(f, "dimi", gateHead); f.Policy = projectpolicy.LandingSignedAll }, review, "signed review"},
	})
}

func TestLandGateNoneWhereBaseHasChecks(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, landFacts, []landCase{
		{"just pushed", func(f *F) { f.Read.BaseWithoutChecks, f.PushedAt = false, gateNow.Add(-time.Minute) }, wait, "may still start"},
		{"settled", func(f *F) { f.Read.BaseWithoutChecks = false }, person, "base branch has checks"},
	})
}

func TestLandGateDraftInReviewGoesToAPerson(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, landFacts, []landCase{
		{"the run left a draft", func(f *F) { f.Outcome = runstore.OutcomeDraft }, person, "draft"},
		{"a person made it a draft", func(f *F) { f.Read.PR.Draft = true }, person, "draft"},
		{"a review's outcome", func(f *F) { f.Outcome = runstore.OutcomeReviewed }, person, "not left ready"},
		{"no outcome yet", func(f *F) { f.Outcome = "" }, wait, "how it ended"},
	})
}

func TestLandGatePolicy(t *testing.T) {
	policies := []projectpolicy.LandingPolicy{"", "later", projectpolicy.LandingManual, projectpolicy.LandingSignedAll, projectpolicy.LandingSignedSensitive, projectpolicy.LandingInJob}
	for name, tc := range map[string]struct {
		base func() orchestrator.LandFacts
		want []orchestrator.LandVerdict
	}{
		"an ordinary path": {landFacts, []orchestrator.LandVerdict{person, person, person, review, land, land}},
		"a security path": {func() orchestrator.LandFacts { f := reviewedFacts(); f.Review = nil; return f },
			[]orchestrator.LandVerdict{person, person, person, review, review, land}},
		"a security path, reviewed": {reviewedFacts, []orchestrator.LandVerdict{person, person, person, land, land, land}},
		"a review that asks for changes": {func() orchestrator.LandFacts { f := reviewedFacts(); f.Review.Verdict = "changes"; return f },
			[]orchestrator.LandVerdict{person, person, person, person, person, person}},
	} {
		for i, p := range policies {
			f := tc.base()
			f.Policy = p
			wantGate(t, fmt.Sprintf("%s under %q", name, p), f, tc.want[i], "")
		}
	}
}

// Under manual a person's word lands it over a review that does not pass, as over
// none at all. It is a word for this commit, and under manual alone (D4980).
func TestLandGateWordOverReview(t *testing.T) {
	for name, edit := range map[string]func(*orchestrator.LandReview){
		"a ship with a major issue": func(r *orchestrator.LandReview) { r.Clean = false },
		"fix first":                 func(r *orchestrator.LandReview) { r.Verdict, r.Clean = "fix first", false },
	} {
		f := reviewedFacts()
		edit(f.Review)
		f.Policy = projectpolicy.LandingManual
		wantGate(t, name+", no word", f, person, "The separate review")
		f.State.WorkItems[0].Land = &orchestrator.LandWord{By: "dimi", HeadSHA: gateOther}
		wantGate(t, name+", a word for another commit", f, person, "The separate review")
		f.State.WorkItems[0].Land.HeadSHA = gateHead
		wantGate(t, name+", a person's word", f, land, "")
		f.Read.Checks = gitprov.LandChecksFail
		if got, _ := orchestrator.LandGate(f); got == land {
			t.Errorf("%s: the word skipped the checks", name)
		}
		f.Read.Checks, f.Policy = gitprov.LandChecksPass, projectpolicy.LandingSignedAll
		wantGate(t, name+", signed-all", f, person, "The separate review")
	}
}

// What an agent is told to obey, and the files that decide what runs, wait for a
// person under every policy, a signed review that ships included (D5461). A
// person's word for the commit lands it, and skips no other gate.
func TestLandGatePersonPaths(t *testing.T) {
	type F = orchestrator.LandFacts
	policies := []projectpolicy.LandingPolicy{"", "later", projectpolicy.LandingManual, projectpolicy.LandingSignedAll, projectpolicy.LandingSignedSensitive, projectpolicy.LandingInJob}
	paths := func(p ...string) func(*F) { return func(f *F) { f.Read.Paths = p } }
	for _, tc := range []struct {
		name string
		set  func(*F)
		says string
	}{
		{"agent instructions", paths("src/a.go", "CLAUDE.md"), "changes CLAUDE.md"},
		{"another folder's", paths("a/b/AGENTS.md"), "a/b/AGENTS.md"},
		{"a skill", paths("tools/skills/deploy/SKILL.md"), "SKILL.md"},
		{"what a skill reads", paths("tools/skills/deploy/reference/steps.md"), "steps.md"},
		{"the configuration", paths("web/fugaro.yaml"), "web/fugaro.yaml"},
		{"Fugaro's own folder", paths(".fugaro/recipes/a.yaml"), ".fugaro/recipes/a.yaml"},
		{"a workflow", paths(".github/workflows/ci.yml"), ".github/workflows/ci.yml"},
		{"another host's CI", paths("bitbucket-pipelines.yml"), "bitbucket-pipelines.yml"},
		{"the security policy", paths("SECURITY.md"), "SECURITY.md"},
		{"a file renamed away from a guarded name", paths("docs/old.md", "a/CLAUDE.md"), "a/CLAUDE.md"},
		{"a path no row can be held against", paths("src/é.go"), "src/"},
		{"a long path", paths(strings.Repeat("deep/", 60) + "CLAUDE.md"), "deep/CLAUDE.md"},
		{"no path at all", paths(), "every changed file"},
		{"a critical task", func(f *F) { f.Rigor = rigor.Critical }, "rigor is critical"},
		{"a critical task's release bump", func(f *F) {
			f.Rigor, f.State.Intents[0].ReleaseBump = rigor.Critical, []orchestrator.ReleaseBump{{Name: "lib"}}
		}, "rigor is critical"},
		{"a rigor that could not be read", func(f *F) { f.Rigor = "" }, "rigor could not be read"},
		{"a list cut short, or a merge commit on the branch", func(f *F) { f.Read.PathsComplete = false }, "every changed file"},
	} {
		for _, p := range policies {
			for reviewed, base := range map[bool]func() orchestrator.LandFacts{false: landFacts, true: reviewedFacts} {
				name := fmt.Sprintf("%s under %q, reviewed %v", tc.name, p, reviewed)
				f := base()
				tc.set(&f)
				f.Policy = p
				wantGate(t, name, f, person, tc.says)
				f.State.WorkItems[0].Land = &orchestrator.LandWord{By: "dimi", At: gateNow, HeadSHA: gateOther}
				wantGate(t, name+", a word for another commit", f, person, tc.says)
				f.State.WorkItems[0].Land.HeadSHA = gateHead
				wantGate(t, name+", a person's word", f, land, "")
				f.Read.Checks = gitprov.LandChecksFail
				wantGate(t, name+", a person's word and a failing check", f, person, "fails")
			}
		}
	}
	f := landFacts()
	f.Read.Paths = []string{"SECURITY.md"}
	wantGate(t, "the line to run", f, person, "`fugaro orchestrator land wi-1`")
	long := strings.Repeat("i", 60)
	f.State.WorkItems[0].ID, f.ItemID = long, long
	f.State.Intents[0].ID = long + ":1"
	wantGate(t, "a name too long for one line", f, person, "`fugaro orchestrator land`")
}

func TestLandGateReviewCountsOnlyForThisPullRequest(t *testing.T) {
	type F = orchestrator.LandFacts
	runGate(t, reviewedFacts, []landCase{
		{"another head", func(f *F) { f.Review.HeadSHA = gateOther }, review, ""},
		{"another base", func(f *F) { f.Review.Base = "release" }, review, ""},
		{"a run the daemon did not launch", func(f *F) { f.Review.RunID = "20270101-130000-ffff" }, review, ""},
		{"the coding run's own word", func(f *F) { f.Review.RunID = gateRun }, review, ""},
		{"no verdict", func(f *F) { f.Review.Verdict = "" }, person, "asks for changes"},
	})
}

func TestLandGateSecurityPaths(t *testing.T) {
	type F = orchestrator.LandFacts
	paths := func(p ...string) func(*F) { return func(f *F) { f.Read.Paths = p } }
	rows := func(name, match string) []sensitivity.Pattern {
		return []sensitivity.Pattern{{Name: name, Match: match, Category: sensitivity.Guards}}
	}
	cases := []landCase{
		{"a repository's row", func(f *F) { f.RepoSecurity = &config.Security{Patterns: rows("auth", "src/**")} }, review, ""},
		{"a repository's other row", func(f *F) { f.RepoSecurity = &config.Security{Patterns: rows("auth", "auth/**")} }, land, ""},
		{"a row with a name of Fugaro's own", func(f *F) { f.RepoSecurity = &config.Security{Patterns: rows("credentials", "src/**")} }, review, ""},
		{"a row no matcher takes", func(f *F) { f.RepoSecurity = &config.Security{Patterns: rows("auth", "{auth,src}/**")} }, review, ""},
		{"the project's row", func(f *F) {
			f.Layer = &config.ProjectRepos{Security: &config.LayerSecurity{Patterns: rows("auth", "src/**")}}
		}, review, ""},
		{"a project that guards every path", func(f *F) {
			f.Layer = &config.ProjectRepos{Security: &config.LayerSecurity{AlwaysLevel3: true}}
		}, review, ""},
	}
	for _, p := range []string{
		"internal/gitprov/landread.go", "internal/projectpolicy/landing.go", "internal/identitywire/launch.go",
		"internal/cli/orchestrator_run.go", "internal/cli/orchestrator.go", "internal/runner/reviewartifact.go", "internal/runner/mergejudge.go",
		"internal/runner/merge_reading.go", "internal/orchestrator/landgate.go", "internal/orchestrator/move_land.go",
	} {
		cases = append(cases, landCase{p, paths("src/a.go", p), review, ""})
	}
	runGate(t, landFacts, cases)
}

func TestLandGateUnreadableSecurityRowsNeedAReview(t *testing.T) {
	f := landFacts()
	f.SecurityRead = false
	wantGate(t, "rows not read", f, review, "signed review")
}

// TestLandGateZeroInputNeverLands sets each input, at any depth, to its zero
// value, one at a time. Those named here may land without it, and why.
func TestLandGateZeroInputNeverLands(t *testing.T) {
	harmless := map[string]string{
		"ReadErr": "no error", "RepoSecurity": "SecurityRead says it was read", "RepoSecurity.Patterns": "no row", "RepoSecurity.AlwaysLevel3": "false already", "Layer": "SecurityRead says it was read",
		"Read.Fork": "false already", "Read.ChecksMoving": "only beside pending",
		"Read.AuthorUUID": "the other name matched", "Read.BaseSHA": "the caller reads it again before it merges",
		"Read.PR.URL": "not a fact", "Read.PR.Title": "not a fact", "Read.PR.Body": "not a fact", "Read.PR.Draft": "false already",
		"Read.PR.SourceRepo": "Read.Fork answers it",
		"Review":             "no security path", "SecurityRead": "reviewed",
		"NoOpenMajor": "the run left it ready", "HeadReviewed": "the run left it ready", "Judged": "the run left it ready", "JudgeErr": "no error",
		"Judged.FollowUps": "nothing left to do",
		"Read.Failed":      "Read.Checks answers it", "Review.Issues": "the verdict answers it",
	}
	seen := map[string]bool{}
	for _, base := range []func() orchestrator.LandFacts{landFacts, reviewedFacts, judgedFacts} {
		var walk func(path string, at func(*orchestrator.LandFacts) reflect.Value)
		walk = func(path string, at func(*orchestrator.LandFacts) reflect.Value) {
			probe := base()
			v := at(&probe)
			if path != "" {
				v.SetZero()
				if got, why := orchestrator.LandGate(probe); got == land || got == "" {
					if harmless[path] == "" {
						t.Errorf("%s at its zero value: %q, %q", path, got, why)
					}
				} else {
					seen[path] = true
				}
				probe = base()
				v = at(&probe)
			}
			if v.Kind() == reflect.Pointer && !v.IsNil() {
				inner := at
				at = func(f *orchestrator.LandFacts) reflect.Value { return inner(f).Elem() }
				v = v.Elem()
			}
			if v.Kind() != reflect.Struct || v.Type() == reflect.TypeFor[time.Time]() || v.Type() == reflect.TypeFor[orchestrator.State]() {
				return
			}
			for i := range v.NumField() {
				walk(strings.TrimPrefix(path+"."+v.Type().Field(i).Name, "."), func(f *orchestrator.LandFacts) reflect.Value { return at(f).Field(i) })
			}
		}
		walk("", func(f *orchestrator.LandFacts) reflect.Value { return reflect.ValueOf(f).Elem() })
	}
	for _, path := range []string{"Now", "Running", "State", "ItemID", "Cross", "Policy", "RunID", "Outcome", "PushedHead", "PushedAt", "TestsPassed",
		"Read", "Authors", "SecurityRead", "Rigor", "Review", "Review.RunID", "Read.Paths", "Read.PathsComplete", "Read.BaseWithoutChecks",
		"NoOpenMajor", "HeadReviewed", "Judged", "Judged.RunID", "Judged.HeadSHA", "Judged.Base"} {
		if !seen[path] {
			t.Errorf("%s at its zero value was never refused", path)
		}
	}
	if got, _ := orchestrator.LandGate(orchestrator.LandFacts{}); got != person {
		t.Errorf("no facts at all: %q", got)
	}
	for _, set := range []func(*orchestrator.State){
		func(s *orchestrator.State) { s.WorkItems[0].Phase = "" },
		func(s *orchestrator.State) { s.WorkItems[0].ID = "" },
		func(s *orchestrator.State) { s.Intents[0].ID = "" },
		func(s *orchestrator.State) { s.Intents[0].RunID = "" },
		func(s *orchestrator.State) { s.Intents[0].Base = "" },
		func(s *orchestrator.State) { s.Intents[0].Outcome = "" },
		func(s *orchestrator.State) { s.Intents = slices.Delete(s.Intents, 0, 1) },
	} {
		f := landFacts()
		set(&f.State)
		if got, why := orchestrator.LandGate(f); got != wait && got != person {
			t.Errorf("state %+v: %q, %q", f.State, got, why)
		}
	}
}

// A later run's task names no level that the run that opened the pull request had,
// so both are read, each by the digest the daemon recorded.
func TestTaskPinsNameTheOpenerAndTheNewestRun(t *testing.T) {
	run := func(n int, kind orchestrator.IntentKind, pr int) orchestrator.Intent {
		return orchestrator.Intent{ID: fmt.Sprintf("wi-1:%d", n), RunID: fmt.Sprintf("r%d", n), Kind: kind, PR: pr, Base: "main", TaskDigest: orchestrator.Digest(fmt.Sprintf("d%d", n))}
	}
	s := orchestrator.State{Intents: []orchestrator.Intent{run(1, orchestrator.IntentRun, 0)}}
	if got := orchestrator.TaskPins(s, "wi-1"); !slices.Equal(got, []orchestrator.TaskPin{{RunID: "r1", Digest: "d1"}}) {
		t.Errorf("one run: %v", got)
	}
	s.Intents = append(s.Intents, run(2, orchestrator.IntentFollowUp, 7), run(3, orchestrator.IntentRebase, 7), run(4, orchestrator.IntentJudge, 7))
	if got := orchestrator.TaskPins(s, "wi-1"); !slices.Equal(got, []orchestrator.TaskPin{{RunID: "r3", Digest: "d3"}, {RunID: "r1", Digest: "d1"}}) {
		t.Errorf("after a follow-up, a rebase and a judge: %v", got)
	}
	// Without the run that opened it, nothing says what it was asked for.
	s.Intents = s.Intents[1:]
	if got := orchestrator.TaskPins(s, "wi-1"); !slices.Contains(got, orchestrator.TaskPin{}) {
		t.Errorf("with no opener: %v", got)
	}
}
