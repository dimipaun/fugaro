package runner_test

import (
	"context"
	"maps"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const scopeSummary = "the task did not ask for this file"

// scopeFinding blocks in every mode the cases run at, so only the rule about a
// person's commit lets it through. extra overrides its fields.
func scopeFinding(file, scope string, extra map[string]any) map[string]any {
	f := map[string]any{
		"severity": "major", "file": file, "summary": scopeSummary, "scope": scope,
		"likelihood": 4, "impact": 4, "fix_cost": 2, "class": "maintainability",
	}
	maps.Copy(f, extra)
	return f
}

// followTriaged is followUpYAML with the triage switch on and block as the
// repository's rigor: block.
func followTriaged(t *testing.T, block string) string {
	t.Helper()
	return triageOn(t, strings.Replace(followUpYAML(t, ""), "agent:\n", block+"agent:\n", 1))
}

func (h *fuHarness) report(t *testing.T) string {
	t.Helper()
	b, err := h.bucket.ReadAll(context.Background(), h.store.Prefix()+"report.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAScopeFindingOnAPersonsCommitIsDeferred(t *testing.T) {
	const startup, pro = "rigor:\n  default: startup\n", "rigor:\n  default: pro\n"
	ship := review("ship", 0)
	beyond := reviewScored("changes", scopeFinding("a.txt", "beyond", nil))
	differs := reviewScored("changes", scopeFinding("a.txt", "differs", nil))
	for _, tc := range []struct {
		name, cfg string
		first     []step
		steps     []step
		stages    string
		reason    string
	}{
		{name: "an unconfigured repository", steps: []step{differs}, stages: "implement,review",
			reason: "review round 1 left 1 finding on a person's commits"},
		{name: "a judge is not asked about it", cfg: followTriaged(t, pro),
			first: []step{commitOnly("feature"), ship, triageStep("block")}, steps: []step{beyond}, stages: "implement,review"},
		{name: "a judge that blocks the rest", cfg: followTriaged(t, startup),
			first: []step{commitOnly("feature"), ship, triageStep("block")},
			steps: []step{reviewScored("changes", scopeFinding("a.txt", "beyond", nil), blockingFinding()), triageStep("block"),
				fixStep, ship, triageStep("block")},
			stages: "implement,review,triage,fix,review,triage"},
		{name: "every level", cfg: criticalLevelsCfg(t), first: []step{commitOnly("feature"), ship, ship, ship},
			steps: []step{beyond, differs, beyond}, stages: "implement,review_first,review,adversarial"},
		{name: "a level under the one that ships", cfg: criticalLevelsCfg(t), first: []step{commitOnly("feature"), ship, ship, ship},
			steps: []step{ship, differs, ship}, stages: "implement,review_first,review,adversarial"},
		{name: "the first line decides", cfg: followTriaged(t, "rigor:\n  default: poc\n"),
			steps: []step{differs}, stages: "implement,review_first"},
		{name: "beside a finding the stop accepts", cfg: strings.Replace(followTriaged(t, startup), "review_rounds: 2", "review_rounds: 1", 1),
			first:  []step{commitOnly("feature"), ship, triageStep("block")},
			steps:  []step{reviewScored("changes", scopeFinding("a.txt", "differs", nil), blockingFinding()), triageStep("block")},
			stages: "implement,review,triage",
			reason: "review round 1 left 2 findings, 1 on a person's commits and the rest accepted at startup (rounds spent)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := followUpHarness(t, tc.cfg, nil, tc.first...)
			h.personCommits(t, "a.txt")
			h.followUp(t, followID, runID, "Go on.")
			rec, err := h.run(t, append([]step{implement("one")}, tc.steps...)...)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(stageNames(rec), ","); got != tc.stages {
				t.Fatalf("stages = %s, want %s", got, tc.stages)
			}
			if rec.Outcome != runstore.OutcomeReady || tc.reason != "" && rec.Reason != tc.reason {
				t.Fatalf("outcome %s, reason %q, want ready and %q", rec.Outcome, rec.Reason, tc.reason)
			}
			d, ok := deferredOf(rec)[findingKeyOf("a.txt", scopeSummary)]
			if !ok || d.Source != runstore.TriageSourcePerson {
				t.Fatalf("deferred = %+v, want the finding under source person", rec.Deferred)
			}
			// The merge ladder reads the open findings here, with no person looking.
			if data, err := h.store.Sibling(followID).ReadFile(context.Background(), runner.FindingsName); err != nil ||
				strings.Count(string(data), findingKeyOf("a.txt", scopeSummary)) != 1 {
				t.Errorf("%s = %s, err = %v; want the finding in it once", runner.FindingsName, data, err)
			}
			for _, call := range h.agent.calls {
				if (strings.Contains(call.Prompt, "<<<fugaro-triage-goal-") || strings.Contains(call.Prompt, "unbounded retry")) &&
					strings.Contains(call.Prompt, scopeSummary) {
					t.Errorf("the finding reached the judge or the fixer:\n%s", call.Prompt)
				}
			}
			for where, text := range map[string]string{"pull request": h.state(t).PRs[0].Body, "report": h.report(t)} {
				_, own, found := strings.Cut(text, "On a person's commits (not filed as follow-ups)")
				if !found || !strings.Contains(own, scopeSummary) {
					t.Errorf("the %s does not list the finding apart:\n%s", where, text)
				}
				if before, _, _ := strings.Cut(text, "On a person's commits (not"); strings.Contains(before, "`: "+scopeSummary) {
					t.Errorf("the %s lists the finding among the follow-ups:\n%s", where, text)
				}
			}
		})
	}
}

// oneRound runs a follow-up whose first review returns findings and whose
// second ships, and reports whether a fix round was bought and what it filed.
func (h *fuHarness) oneRound(t *testing.T, work step, findings ...map[string]any) (fixes int, rec *runstore.Record) {
	t.Helper()
	h.followUp(t, followID, runID, "Go on.")
	rec, err := h.run(t, work, reviewScored("changes", findings...), fixStep, review("ship", 0))
	if err != nil && rec == nil {
		t.Fatal(err)
	}
	return countStage(rec, "fix"), rec
}

func wantAsToday(t *testing.T, fixes int, rec *runstore.Record) {
	t.Helper()
	if fixes != 1 || rec.Deferred != nil {
		t.Fatalf("%d fix rounds, deferred %+v; want the finding fixed and nothing deferred", fixes, rec.Deferred)
	}
}

func TestAPersonsBugIsStillFixed(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"no scope":     {"scope": ""},
		"unmet":        {"scope": "unmet"},
		"security":     {"class": "security"},
		"data loss":    {"class": "data_loss"},
		"impact 5":     {"impact": 5},
		"unscored":     {"likelihood": 0},
		"no file":      {"file": ""},
		"no such file": {"file": "a.txt:3"},
	} {
		t.Run(name, func(t *testing.T) {
			h := followUpHarness(t, "", nil)
			h.personCommits(t, "a.txt")
			fixes, rec := h.oneRound(t, implement("one"), scopeFinding("a.txt", "beyond", extra))
			wantAsToday(t, fixes, rec)
		})
	}
	t.Run("needs the owner", func(t *testing.T) {
		h := followUpHarness(t, "", nil)
		h.personCommits(t, "a.txt")
		h.followUp(t, followID, runID, "Go on.")
		rec, err := h.run(t, implement("one"), reviewScored("changes", scopeFinding("a.txt", "beyond", map[string]any{"needs_owner": true})))
		if err != nil || rec.Outcome != runstore.OutcomeDraft || rec.OwnerDecisions == nil || rec.Deferred != nil {
			t.Fatalf("rec = %+v, err = %v; want the owner asked", rec, err)
		}
	})
}

func TestAnUnsureListDefersNothing(t *testing.T) {
	h := followUpHarness(t, "", nil)
	h.personDoes(t, func(dir string) {
		testutil.Git(t, dir, "commit", "--quiet", "--amend", "-m", "Reworded")
		addFile(t, dir, "a.txt")
	})
	fixes, rec := h.oneRound(t, implement("one"), scopeFinding("a.txt", "beyond", nil))
	if !rec.FollowUp.PersonCommitsUnsure {
		t.Fatal("the list is not unsure, so the case proves nothing")
	}
	wantAsToday(t, fixes, rec)
}

func TestAMixedFileIsHandledAsToday(t *testing.T) {
	does := func(cmd string) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			shell(t, req, cmd)
			return implement("one")(t, ctx, req)
		}
	}
	for _, tc := range []struct {
		name   string
		person func(t *testing.T, dir string)
		work   step
		file   string
	}{
		{"an earlier run's file", func(t *testing.T, dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"feature.txt": "feature\nand more\n"})
			testutil.Git(t, dir, "commit", "--quiet", "-am", "Person edits feature.txt")
		}, implement("one"), "feature.txt"},
		{"this run edits it", func(t *testing.T, dir string) { addFile(t, dir, "a.txt") }, does("echo run >> a.txt"), "a.txt"},
		{"a person renames a run's file", func(t *testing.T, dir string) {
			testutil.Git(t, dir, "mv", "feature.txt", "renamed.txt")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person renames feature.txt")
		}, implement("one"), "renamed.txt"},
		{"this run amends the commit", func(t *testing.T, dir string) { addFile(t, dir, "a.txt") },
			does("echo run >> a.txt && git commit -qa --amend --no-edit"), "a.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := followUpHarness(t, "", nil)
			h.personDoes(t, func(dir string) { tc.person(t, dir) })
			// The fix step of the cases edits feature.txt, which one of them renames.
			h.followUp(t, followID, runID, "Go on.")
			rec, _ := h.run(t, tc.work, reviewScored("changes", scopeFinding(tc.file, "beyond", nil)),
				does("echo fixed > fixed.txt"), review("ship", 0))
			wantAsToday(t, countStage(rec, "fix"), rec)
		})
	}
}
