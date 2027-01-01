package runner_test

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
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
		"severity": "high", "file": file, "summary": scopeSummary, "scope": scope,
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
		{"a person renames and rewrites a run's file", func(t *testing.T, dir string) {
			testutil.Git(t, dir, "rm", "--quiet", "feature.txt")
			testutil.WriteFiles(t, dir, map[string]string{"renamed.txt": "feature\nthe person\nadds more\n"})
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person rewrites feature.txt")
		}, implement("one"), "renamed.txt"},
		{"a person copies a run's file, then deletes it", func(t *testing.T, dir string) {
			testutil.WriteFiles(t, dir, map[string]string{"copied.txt": "feature\n"})
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person copies feature.txt")
			testutil.Git(t, dir, "rm", "--quiet", "feature.txt")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person deletes feature.txt")
		}, implement("one"), "copied.txt"},
		{"a person deletes a run's file, then adds it again", func(t *testing.T, dir string) {
			testutil.Git(t, dir, "rm", "--quiet", "feature.txt")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person deletes feature.txt")
			testutil.WriteFiles(t, dir, map[string]string{"again.txt": "feature\n"})
			testutil.Git(t, dir, "add", "-A")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person adds it again")
		}, implement("one"), "again.txt"},
		{"a person renames a run's file twice", func(t *testing.T, dir string) {
			testutil.Git(t, dir, "mv", "feature.txt", "once.txt")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person renames feature.txt")
			testutil.Git(t, dir, "mv", "once.txt", "twice.txt")
			testutil.Git(t, dir, "commit", "--quiet", "-m", "Person renames it again")
		}, implement("one"), "twice.txt"},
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

// openFindings is the last run's findings.json, as severity by path.
func (h *fuHarness) openFindings(t *testing.T) map[string]string {
	t.Helper()
	data, err := h.store.ReadFile(context.Background(), runner.FindingsName)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Findings []struct{ Severity, Path string }
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	open := map[string]string{}
	for _, f := range doc.Findings {
		if _, twice := open[f.Path]; twice {
			t.Errorf("findings.json names the finding on %s twice: %s", f.Path, data)
		}
		open[f.Path] = f.Severity
	}
	return open
}

func wantOpen(t *testing.T, h *fuHarness, rec *runstore.Record, err error, want map[string]string) {
	t.Helper()
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("rec = %+v, err = %v; want ready", rec, err)
	}
	for path := range want {
		if d := deferredOf(rec)[findingKeyOf(path, scopeSummary)]; d.Source != runstore.TriageSourcePerson {
			t.Errorf("deferred = %+v, want the finding on %s under source person", rec.Deferred, path)
		}
	}
	if got := h.openFindings(t); !maps.Equal(got, want) {
		t.Errorf("findings.json = %v, want %v", got, want)
	}
}

func TestPersonFindingsOfSeveralRounds(t *testing.T) {
	on := func(file, severity string) map[string]any {
		return scopeFinding(file, "beyond", map[string]any{"severity": severity})
	}
	for _, tc := range []struct {
		name          string
		first, second []map[string]any
		verdict       string
		want          map[string]string
	}{
		{"two findings in two rounds", []map[string]any{on("a.txt", "high")}, []map[string]any{on("b.txt", "low")}, "changes",
			map[string]string{"a.txt": "high", "b.txt": "low"}},
		{"a lower severity first", []map[string]any{on("a.txt", "low")}, []map[string]any{on("a.txt", "blocker")}, "changes",
			map[string]string{"a.txt": "blocker"}},
		{"a word outside the known ones", []map[string]any{on("a.txt", "odd")}, []map[string]any{on("a.txt", "blocker")}, "changes",
			map[string]string{"a.txt": "odd"}},
		{"a round that ships raises it again", []map[string]any{on("a.txt", "medium")}, []map[string]any{scopeFinding("a.txt", "", map[string]any{"severity": "nit"})}, "ship",
			map[string]string{"a.txt": "medium"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := followUpHarness(t, "", nil)
			h.personCommits(t, "a.txt")
			h.personCommits(t, "b.txt")
			h.followUp(t, followID, runID, "Go on.")
			rec, err := h.run(t, implement("one"), reviewScored("changes", append(tc.first, blockingFinding())...), fixStep,
				reviewScored(tc.verdict, tc.second...))
			wantOpen(t, h, rec, err, tc.want)
		})
	}
}

// A finding set aside is the run's own once the run edits its file and a later
// round repeats it: the merge ladder files work for every source but person.
func TestAPersonFindingOnAFileTheRunThenEdits(t *testing.T) {
	edits := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo run >> a.txt && git commit -qam 'Fix in a.txt'")
		verifyTest(t, ctx, req)
		return agent.Result{}, nil
	}
	set := scopeFinding("a.txt", "beyond", nil)
	for _, tc := range []struct {
		name   string
		second []map[string]any
		want   runstore.TriageSource
	}{
		{"repeated", []map[string]any{set}, runstore.TriageSourceTable},
		{"repeated with no scope", []map[string]any{scopeFinding("a.txt", "", nil)}, runstore.TriageSourceTable},
		{"not repeated", nil, runstore.TriageSourcePerson},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := followUpHarness(t, "", nil)
			h.personCommits(t, "a.txt")
			h.followUp(t, followID, runID, "Go on.")
			rec, err := h.run(t, implement("one"), reviewScored("changes", set, blockingFinding()), edits, reviewScored("ship", tc.second...))
			if err != nil || rec.Outcome != runstore.OutcomeReady {
				t.Fatalf("rec = %+v, err = %v; want ready", rec, err)
			}
			if d := deferredOf(rec)[findingKeyOf("a.txt", scopeSummary)]; d.Source != tc.want {
				t.Errorf("deferred = %+v, want the finding under source %s", rec.Deferred, tc.want)
			}
			if got := h.openFindings(t); !maps.Equal(got, map[string]string{"a.txt": "high"}) {
				t.Errorf("findings.json = %v, want the finding", got)
			}
		})
	}
}

// No work is filed for a finding on a person's commit, whatever kept it in its
// round, unless the run changed the file itself (docs/persons-commits, R7).
func TestNoWorkIsFiledForAPersonsCommit(t *testing.T) {
	startup := followTriaged(t, "rigor:\n  default: startup\n")
	runs := func(cmd string) func(*testing.T, *fuHarness, agent.Request) {
		return func(t *testing.T, _ *fuHarness, req agent.Request) { shell(t, req, cmd) }
	}
	causes := []struct {
		name string
		does func(t *testing.T, h *fuHarness, req agent.Request)
		file string
		own  bool // the run's
		// moved says the last push finds the branch moved, so the run fails and
		// leaves the pull request alone. Its record can be filed from all the same.
		moved bool
	}{
		{"a merge of a base that has the file too", runs("git fetch -q origin main && git merge -q --no-edit origin/main"), "a.txt", false, false},
		{"a rebase", runs("git fetch -q origin main && git rebase -q origin/main"), "b.txt", false, false},
		{"git out of time", func(t *testing.T, _ *fuHarness, _ agent.Request) { runner.StopPersonReads(t) }, "a.txt", false, false},
		{"a person's late commit pulled in", func(t *testing.T, h *fuHarness, req agent.Request) {
			h.personDoes(t, func(dir string) {
				testutil.WriteFiles(t, dir, map[string]string{"a.txt": "a.txt\nlate\n"})
				testutil.Git(t, dir, "commit", "--quiet", "-am", "Person edits a.txt")
			})
			shell(t, req, "git pull -q --no-rebase --no-edit origin fugaro/"+runID)
		}, "a.txt", false, true},
		{"the run's own edit", runs("echo run >> a.txt && git commit -qam 'Edit a.txt'"), "a.txt", true, false},
	}
	for _, cause := range causes {
		for _, round := range []struct {
			name, cfg string
			repeated  bool
			judge     []step // of the last round
			filed     runstore.TriageSource
			outcome   runstore.Outcome
		}{
			{"repeated, a judge defers it", startup, true, []step{triageStep("defer")}, runstore.TriageSourceAgent, runstore.OutcomeReady},
			{"a first time, a judge defers it", startup, false, []step{triageStep("defer")}, runstore.TriageSourceAgent, runstore.OutcomeReady},
			{"repeated, the stop accepts it", startup, true, []step{triageStep("block")}, runstore.TriageSourceCap, runstore.OutcomeReady},
			{"repeated, no judge and it blocks", "", true, nil, "", runstore.OutcomeDraft},
		} {
			t.Run(cause.name+"/"+round.name, func(t *testing.T) {
				first := []step{commitOnly("feature"), review("ship", 0)}
				if round.cfg != "" {
					first = append(first, triageStep("block"))
				}
				h := followUpHarness(t, round.cfg, nil, first...)
				h.personCommits(t, cause.file)
				main := filepath.Join(t.TempDir(), "main")
				testutil.Git(t, filepath.Dir(main), "clone", "--quiet", "--branch", "main", h.remote, main)
				addFile(t, main, "a.txt")
				testutil.Git(t, main, "push", "--quiet", "origin", "main")

				h.followUp(t, followID, runID, "Go on.")
				found := scopeFinding(cause.file, "beyond", nil)
				last := append([]step{reviewScored("changes", found)}, round.judge...)
				then := func(s step) step {
					return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
						cause.does(t, h, req)
						return s(t, ctx, req)
					}
				}
				steps := []step{then(implement("one"))}
				if round.repeated {
					steps = []step{implement("one"), reviewScored("changes", found, blockingFinding())}
					if round.cfg != "" {
						steps = append(steps, triageStep("block"))
					}
					steps = append(steps, then(fixStep))
				}
				rec, err := h.run(t, append(steps, last...)...)
				outcome := round.outcome
				if cause.moved {
					outcome = runstore.OutcomeNone
				}
				if rec == nil || rec.Outcome != outcome {
					t.Fatalf("rec = %+v, err = %v; want %s", rec, err, outcome)
				}
				want := runstore.TriageSourcePerson
				if cause.own {
					want = round.filed
				}
				if d := deferredOf(rec)[findingKeyOf(cause.file, scopeSummary)]; d.Source != want {
					t.Fatalf("deferred = %+v, want the finding under source %q", rec.Deferred, want)
				}
				if got := h.openFindings(t); got[cause.file] != "high" {
					t.Errorf("findings.json = %v, want the finding", got)
				}
				if cause.own {
					return
				}
				texts := map[string]string{"report": h.report(t)}
				if !cause.moved {
					texts["pull request"] = h.state(t).PRs[0].Body
				}
				for where, text := range texts {
					if _, own, _ := strings.Cut(text, "On a person's commits (not filed as follow-ups)"); !strings.Contains(own, scopeSummary) {
						t.Errorf("the %s does not list the finding apart:\n%s", where, text)
					}
				}
			})
		}
	}
}

func TestAPersonFindingInHotfix(t *testing.T) {
	h := followUpHarness(t, strings.Replace(followUpYAML(t, ""), "agent:\n", "rigor:\n  default: hotfix\nagent:\n", 1), nil)
	h.personCommits(t, "a.txt")
	h.followUp(t, followID, runID, "Go on.")
	rec, err := h.run(t, implement("one"), reviewScored("changes", scopeFinding("a.txt", "differs", nil)))
	if rec == nil || rec.Rigor.LevelOf() != "hotfix" {
		t.Fatalf("rec = %+v, err = %v; want a run at hotfix", rec, err)
	}
	wantOpen(t, h, rec, err, map[string]string{"a.txt": "high"})
}

// The mode rises to critical once this run touches pay.txt.
func TestAPersonFindingWhenTheModeRises(t *testing.T) {
	cfg := strings.Replace(followUpYAML(t, ""), "agent:\n",
		"rigor:\n  default: startup\n  areas:\n    - { name: payments, match: \"pay.txt\", level: critical }\nagent:\n", 1)
	start := func(t *testing.T) *fuHarness {
		h := followUpHarness(t, cfg, nil)
		h.personCommits(t, "a.txt")
		h.followUp(t, followID, runID, "Go on.")
		return h
	}
	beyond := reviewScored("changes", scopeFinding("a.txt", "beyond", nil))
	t.Run("in a round", func(t *testing.T) {
		h := start(t)
		rec, err := h.run(t, implement("one"), reviewScored("changes", scopeFinding("a.txt", "beyond", nil), blockingFinding()),
			func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				shell(t, req, "echo pay > pay.txt && git add pay.txt && git commit -qm 'Fix in pay.txt'")
				verifyTest(t, ctx, req)
				return agent.Result{}, nil
			}, beyond, beyond)
		if rec == nil || rec.Rigor.LevelOf() != "critical" {
			t.Fatalf("rec = %+v, err = %v; want a run raised to critical", rec, err)
		}
		wantOpen(t, h, rec, err, map[string]string{"a.txt": "high"})
	})
	t.Run("at finalize", func(t *testing.T) {
		h := start(t)
		rec, err := h.run(t, implement("pay"), beyond)
		if err != nil || rec.Outcome != runstore.OutcomeDraft || !strings.Contains(rec.Reason, "raised to critical by area payments at finalize") {
			t.Fatalf("rec = %+v, err = %v; want a draft for the raise", rec, err)
		}
		if got := h.openFindings(t); !maps.Equal(got, map[string]string{"a.txt": "high"}) {
			t.Errorf("findings.json = %v, want the finding", got)
		}
	})
}

// A round that ships repairs nothing, so a finding it scores worse than the one
// set aside has only that entry to be read from.
func TestAPersonFindingScoredWorseStaysListed(t *testing.T) {
	l3 := strings.Replace(followUpYAML(t, ""), "  review_rounds: 2\n", "  review_rounds: 2\n  adversarial_rounds: 1\n  levels: { l3: { model: "+opus+" } }\n", 1)
	for name, worse := range map[string]map[string]any{
		"security": {"class": "security"},
		"impact 5": {"impact": 5},
		"unscored": {"likelihood": 0, "impact": 0, "fix_cost": 0},
	} {
		t.Run(name, func(t *testing.T) {
			h := followUpHarness(t, l3, nil, commitOnly("feature"), review("ship", 0), review("ship", 0))
			h.personCommits(t, "b.txt")
			h.followUp(t, followID, runID, "Go on.")
			rec, err := h.run(t, implement("one"), reviewScored("changes", scopeFinding("b.txt", "beyond", nil), blockingFinding()), fixStep,
				reviewScored("ship", scopeFinding("b.txt", "beyond", worse)), review("ship", 0), review("ship", 0))
			if err != nil {
				t.Fatal(err)
			}
			if d := deferredOf(rec)[findingKeyOf("b.txt", scopeSummary)]; d.Source != runstore.TriageSourceTable {
				t.Errorf("deferred = %+v, want an entry work is filed for", rec.Deferred)
			}
			if !strings.Contains(h.state(t).PRs[0].Body, scopeSummary) || !strings.Contains(h.report(t), scopeSummary) {
				t.Error("the pull request or the report does not list it")
			}
			if len(h.openFindings(t)) == 0 {
				t.Error("findings.json does not hold it")
			}
		})
	}
}
