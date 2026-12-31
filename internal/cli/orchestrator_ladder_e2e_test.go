package cli

//fugaro:labels orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// ladderHost is the fake host with the answers it cannot give set by a test.
type ladderHost struct {
	gitprov.Provider
	reader             gitprov.PRChangesReader
	checksErr, mergeFn func() error
}

func (h *ladderHost) Checks(ctx context.Context, n int, sha string) ([]gitprov.CheckRun, error) {
	if h.checksErr != nil {
		if err := h.checksErr(); err != nil {
			return nil, err
		}
	}
	return h.Provider.Checks(ctx, n, sha)
}

func (h *ladderHost) Merge(ctx context.Context, n int, head string) error {
	if h.mergeFn != nil {
		return h.mergeFn()
	}
	return h.Provider.Merge(ctx, n, head)
}

// MergeBy is GitHub's merge by the repository's method.
func (h *ladderHost) MergeBy(ctx context.Context, n int, head, _ string) error {
	return h.Merge(ctx, n, head)
}

func (h *ladderHost) PRChanges(ctx context.Context, n int, head string) (gitprov.PRChanges, error) {
	return h.reader.PRChanges(ctx, n, head)
}

type ladderE2E struct {
	*ladderReadFixture
	t        *testing.T
	host     *ladderHost
	file     map[string]string
	launched []orchestrator.LadderRequest

	verdict    string
	issues     []runner.ReviewIssue
	judge      runstore.MergeJudge
	reviewBy   string // signs the review, "" for its own run
	judgeBy    string
	afterJudge func()
}

// LaunchLadder is the two cloud jobs: each ends at once and leaves what a real
// one signs.
func (f *ladderE2E) LaunchLadder(ctx context.Context, req orchestrator.LadderRequest) error {
	f.launched = append(f.launched, req)
	id := req.RunID
	m := &ladderMergeFixture{ladderReadFixture: f.ladderReadFixture}
	switch req.Recipe {
	case reviewOnlyRecipe:
		f.run(f.t, id, func(s *task.Spec) { s.Mode = recipe.ModeReview }, nil)
		art := storedReviewArtifact(fixFirstArtifact(id))
		art.HeadSHA, art.Verdict, art.Issues = req.HeadSHA, f.verdict, f.issues
		data, err := json.Marshal(art)
		if err != nil {
			f.t.Fatal(err)
		}
		by := id
		if f.reviewBy != "" {
			by = f.reviewBy
		}
		m.signedPut(f.t, id, by, runstore.ArtifactPrefix+runner.ReviewArtifactName, runstore.ArtifactPrefix+runner.ReviewSignName, data)
	case orchestrator.RecipeMergeJudge:
		f.run(f.t, id, func(s *task.Spec) { s.Mode = recipe.ModeEvaluate }, nil)
		l := &orchestratorLadderLauncher{base: f.d.launcher, merge: orchestratorLadderMerge{f.r}}
		brief, err := l.brief(ctx, req.Item, "acme/app", triagePRNumber, req.HeadSHA)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(brief)
		data, err := json.Marshal(map[string]any{
			"kind": "merge_judge_verdict", "version": runner.MergeJudgeInputVersion, "run": id, "repository": appSlug,
			"pr": triagePRNumber, "head": req.HeadSHA, "brief_sha256": hex.EncodeToString(sum[:]), "verdict": f.judge,
		})
		if err != nil {
			f.t.Fatal(err)
		}
		by := id
		if f.judgeBy != "" {
			by = f.judgeBy
		}
		m.signedPut(f.t, id, by, runstore.MergeJudgeVerdictName, runstore.MergeJudgeSignName, data)
		if f.afterJudge != nil {
			f.afterJudge()
		}
	default:
		f.t.Fatalf("rung 3 launched %s", req.Recipe)
	}
	return nil
}

func (f *ladderE2E) LadderComment(context.Context, orchestrator.WorkItem, string) error { return nil }

// config is the local file as a person leaves it while the daemon runs.
func (f *ladderE2E) config(on bool, rules ...string) {
	f.t.Helper()
	writeLadderSwitch(f.t, on, rules...)
}

func writeLadderSwitch(t *testing.T, on bool, rules ...string) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text, _, _ := strings.Cut(string(data), "\nescalation:")
	block := map[string]any{"enabled": on}
	if len(rules) > 0 {
		block["merge_rules"] = rules
	}
	list, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	text = strings.TrimSuffix(text, "\n") + "\nescalation: " + string(list) + "\n"
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// stalled is the run behind the head, which left the pull request unready.
func (f *ladderE2E) stalled(change func(*runstore.Record)) {
	f.run(f.t, triageRunID, nil, func(r *runstore.Record) {
		r.Outcome, r.PushedHead, r.HeadSHA = runstore.OutcomeDraft, triageHeadSHA, triageHeadSHA
		r.ChangedFiles = runstore.NewChangedFiles([]string{"docs/a.md"})
		if change != nil {
			change(r)
		}
	})
}

// newLadderE2E is one stalled pull request that has had its rebase and its
// stronger pass, on a repository with merge rules and green CI.
func newLadderE2E(t *testing.T) *ladderE2E {
	t.Helper()
	rf := newLadderReadFixture(t)
	isolateCache(t)
	f := &ladderE2E{ladderReadFixture: rf, t: t, file: map[string]string{}, verdict: "ship",
		issues: []runner.ReviewIssue{},
		judge: runstore.MergeJudge{Verdict: runstore.MergeJudgeMergeWithFollowUps, Reason: "docs only",
			Rule: "Docs may merge.", FollowUps: []runstore.MergeJudgeFollowUp{}}}
	publishedLayer(t, f.cloudFixture, "")
	f.config(true, "Docs may merge.")
	prev := readRepoConfigAtRef
	readRepoConfigAtRef = func(_ context.Context, _ *cloudEnv, _, ref string) ([]byte, error) {
		if text, ok := f.file[ref]; ok {
			return []byte(text), nil
		}
		return nil, github.ErrFileNotFound
	}
	t.Cleanup(func() { readRepoConfigAtRef = prev })
	setFixBriefVerifier(t)
	f.prov.State.Changes = map[string]gitprov.PRChanges{triageHeadSHA: {Files: []gitprov.PRChange{{Path: "docs/a.md", Patch: "@@ -1 +1 @@"}}}}
	f.prov.State.Checks = map[string][]gitprov.CheckRun{triageHeadSHA: green()}
	f.host = &ladderHost{Provider: f.prov, reader: f.prov}
	f.triage.open = gitprov.Static(f.host)
	f.stalled(nil)
	f.findings(t)

	at := orchestratorTestNow.Add(-2 * time.Hour)
	w := orchestrator.WorkItem{ID: "wi-1", Title: "land the daemon", Repo: "acme/app", Recipe: "standard",
		RigorTier: "medium", Brief: "Do it.", Phase: orchestrator.PhaseFailed, RunID: triageRunID, Attempts: 2, SpentApprovalAt: &at,
		Escalation: &orchestrator.Escalation{Repo: "acme/app", RunID: triageRunID, Rung: escalation.R2, EnteredAt: at, OuterAttempts: 2,
			Transitions: []orchestrator.Transition{
				{To: escalation.R0, Reason: escalation.ReasonRebase, At: at.Add(-time.Hour), HeadSHA: triageHeadSHA},
				{From: escalation.R0, To: escalation.R2, Reason: escalation.ReasonAttempts, At: at},
			}}}
	s := f.state(t)
	s.WorkItems, s.Intents = []orchestrator.WorkItem{w}, spent([]orchestrator.WorkItem{w})
	f.putState(t, s)
	return f
}

// cycles wires the ladder as the daemon does, with the jobs and the comment
// standing in for the cloud, and walks it n times.
func (f *ladderE2E) cycles(n int) {
	f.t.Helper()
	if !f.d.tick.Ladder.Set() {
		l := orchestratorLadderOver(f.d, f.triage)
		l.Beyond = orchestratorLadderBeyond(f.d, f.r, f, f)
		f.d.tick.Ladder = l
	}
	for range n {
		f.step(f.t)
	}
}

func (f *ladderE2E) recipes() (out []string) {
	for _, r := range f.launched {
		out = append(out, r.Recipe)
	}
	return out
}

func (f *ladderE2E) merged() bool { return f.prov.Snapshot().PRs[0].State == gitprov.PRMerged }

// later walks the ladder again once its wait for checks to appear is over.
func (f *ladderE2E) later(t *testing.T) {
	t.Helper()
	f.db.SetClock(func() time.Time { return orchestratorTestNow.Add(noCheckWaitTest) })
	if _, err := f.d.lease.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.cycles(2)
}

func TestLadderMergesOnlyWhenEveryInputPasses(t *testing.T) {
	want := []string{reviewOnlyRecipe, orchestrator.RecipeMergeJudge}
	for name, set := range map[string]func(*ladderE2E){
		"green CI":               func(*ladderE2E) {},
		"a draft, readied first": func(f *ladderE2E) { f.prov.State.PRs[0].Draft = true },
		"a head the rebase pushed": func(f *ladderE2E) {
			f.stalled(func(r *runstore.Record) { r.PushedHead, r.HeadSHA = strings.Repeat("b", 40), "" })
			f.run(f.t, ladderNewerRun, func(s *task.Spec) {
				s.Recipe = &task.Recipe{Name: orchestrator.RecipeRebase, Source: "catalog", YAML: "x", SHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"}
			}, func(r *runstore.Record) { r.PushedHead = triageHeadSHA })
		},
		"no CI, the run's own tests": func(f *ladderE2E) {
			f.prov.State.Checks = nil
			f.file["main"] = ladderRepoYAML + "merge: { tests: run }\n"
			f.stalled(func(r *runstore.Record) {
				r.Verify = []verify.Record{{Runner: true, Kind: verify.KindTest, HeadSHA: triageHeadSHA, CleanTree: true, Passed: true}}
			})
			// No check reported counts only after a while.
			f.db.SetClock(func() time.Time { return orchestratorTestNow })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadderE2E(t)
			set(f)
			f.cycles(4)
			f.later(t)
			if !slices.Equal(f.recipes(), want) || !f.merged() {
				t.Fatalf("launched %v, merged %v, decisions %+v", f.recipes(), f.merged(), f.state(t).Decisions)
			}
			if d := f.state(t).Decisions; len(d) != 0 {
				t.Errorf("asked %+v", d)
			}
		})
	}

	for name, tc := range map[string]struct {
		code string
		set  func(*ladderE2E)
	}{
		"no CI permission": {"ci_unknown", func(f *ladderE2E) { f.host.checksErr = func() error { return gitprov.ErrChecksPermission } }},
		"a Bitbucket host": {"ci_unknown", func(f *ladderE2E) {
			f.host.checksErr = func() error { return gitprov.ErrChecksUnsupported }
		}},
		"red CI": {"ci_red", func(f *ladderE2E) {
			f.prov.State.Checks[triageHeadSHA] = []gitprov.CheckRun{{Status: "completed", Conclusion: "failure"}}
		}},
		"no changed files": {"paths_missing", func(f *ladderE2E) { f.prov.State.Changes[triageHeadSHA] = gitprov.PRChanges{} }},
		"no merge rules":   {"no_merge_rules", func(f *ladderE2E) { f.config(true) }},
		"a path that needs a person": {"path_needs_person", func(f *ladderE2E) {
			f.prov.State.Changes[triageHeadSHA] = gitprov.PRChanges{Files: []gitprov.PRChange{{Path: "fugaro.yaml", Patch: "@@"}}}
		}},
		"a cut diff": {"paths_truncated", func(f *ladderE2E) {
			c := f.prov.State.Changes[triageHeadSHA]
			c.PatchTruncated = true
			f.prov.State.Changes[triageHeadSHA] = c
		}},
		"another base branch": {"base_differs", func(f *ladderE2E) { f.prov.State.PRs[0].Spec.Base = "release" }},
		"no tests proven": {"tests_unproven", func(f *ladderE2E) {
			f.file["main"] = ladderRepoYAML + "merge: { tests: run }\n"
		}},
		"a blocker finding": {"critical_finding", func(f *ladderE2E) { f.issues = []runner.ReviewIssue{issue("blocker", "a")} }},
		"a major finding":   {"critical_finding", func(f *ladderE2E) { f.issues = []runner.ReviewIssue{issue("major", "a")} }},
		"a reject":          {"critical_finding", func(f *ladderE2E) { f.verdict = "reject" }},
		"an unverified review": {"review_spent", func(f *ladderE2E) {
			f.reviewBy = triageRunID
		}},
		"a judge that blocks": {"judge_veto", func(f *ladderE2E) { f.judge.Verdict = runstore.MergeJudgeBlocked }},
		"a judge that asks":   {"judge_veto", func(f *ladderE2E) { f.judge.Verdict = "ask_person" }},
		"a judge citing no rule": {"judge_veto", func(f *ladderE2E) {
			f.judge.Rule = ""
		}},
		"a forged verdict": {"judge_veto", func(f *ladderE2E) { f.judgeBy = triageRunID }},
		"a merge the host refuses": {"host_refused", func(f *ladderE2E) {
			f.host.mergeFn = func() error { return gitprov.ErrMergeRefused }
		}},
		"a branch of no run of the item": {"unreadable", func(f *ladderE2E) { f.prov.State.PRs[0].Spec.Branch = "fugaro/" + ladderNewerRun }},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadderE2E(t)
			tc.set(f)
			f.cycles(5)
			if f.merged() {
				t.Fatal("merged")
			}
			if d := f.state(t).Decisions; len(d) != 1 || d[0].WaitingOn != orchestrator.OnPerson {
				t.Fatalf("decisions %+v, want one question", d)
			}
			if q := f.state(t).Decisions[0].Question; !strings.Contains(q, tc.code) {
				t.Errorf("asked %q, want %s", q, tc.code)
			}
			if got := f.recipes(); len(got) > 2 || len(got) == 2 && got[0] == got[1] {
				t.Errorf("launched %v", got)
			}
			if name == "a branch of no run of the item" && len(f.launched) != 0 {
				t.Errorf("launched %v on another's pull request", f.recipes())
			}
		})
	}
}

const noCheckWaitTest = 11 * time.Minute

// Every ladder launch takes the item's claim first, on every rung.
func TestLadderLaunchesOnlyAnItemItsClaimIsFree(t *testing.T) {
	f := newLadderE2E(t)
	item := orchestrator.WorkItem{ID: "wi-1", Repo: "acme/app", RunID: triageRunID, PlanTask: "demo/A"}
	claims := func(id string) *orchestrator.Claim {
		c, err := orchestrator.NewClaim(f.d.db, id, f.d.db.ServerNow)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if ok, err := claims("another").Take(context.Background(), orchestrator.ClaimRef("another", item)); err != nil || !ok {
		t.Fatalf("the fixture's claim: %v (%v)", ok, err)
	}
	f.d.claims = claims(f.d.id)
	err := orchestratorLadderOver(f.d, f.triage).Launch.LaunchLadder(context.Background(), orchestrator.LadderRequest{Item: item, Recipe: orchestrator.RecipeRebase})
	if !errors.Is(err, orchestrator.ErrItemClaimed) {
		t.Errorf("the ladder launched an item another orchestrator holds: %v", err)
	}
}

func TestLadderRefusesAMovedHead(t *testing.T) {
	f := newLadderE2E(t)
	moved := strings.Repeat("3", 40)
	f.afterJudge = func() { f.prov.State.PRs[0].Head = moved }
	f.cycles(5)
	if f.merged() || slices.ContainsFunc(f.prov.Snapshot().Calls, mergeCall) {
		t.Fatalf("merged a moved head: %+v", f.prov.Snapshot().Calls)
	}
}

func mergeCall(c fake.Call) bool { return c.Op == "Merge" }

// A run going on the pull request is waited for, not merged over.
func TestLadderRunningRunIsNotMergedOver(t *testing.T) {
	f := newLadderE2E(t)
	f.run(t, ladderNewerRun, nil, func(r *runstore.Record) { r.Status, r.Stage = runstore.StatusRunning, "implement" })
	exec := startRunExecution(f.cloudFixture, testutil.JobNamed(appSlug, "web"), appSlug, ladderNewerRun)
	if err := runstore.Open(f.d.env.bucket.Bucket, appSlug, ladderNewerRun).WriteLaunch(context.Background(),
		&runstore.Launch{Version: 1, RunID: ladderNewerRun, Execution: exec, LaunchedAt: orchestratorTestNow}); err != nil {
		t.Fatal(err)
	}
	f.cycles(3)
	if f.merged() || len(f.launched) != 0 {
		t.Fatalf("launched %v, merged %v", f.recipes(), f.merged())
	}
}

// ready_drafts is re-read with the switch.
func TestLadderReadyDraftsTurnedOffHoldsTheDraft(t *testing.T) {
	f := newLadderE2E(t)
	f.prov.State.PRs[0].Draft = true
	f.cycles(2)
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), `{"enabled"`, `{"ready_drafts":false,"enabled"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	f.cycles(2)
	if f.merged() || !f.prov.Snapshot().PRs[0].Draft || len(f.state(t).Decisions) != 1 {
		t.Fatalf("draft %v, merged %v, decisions %+v", f.prov.Snapshot().PRs[0].Draft, f.merged(), f.state(t).Decisions)
	}
}

// Turning the switch off stops a running daemon, before the judge and before
// the merge.
func TestLadderSwitchedOffNoLongerMerges(t *testing.T) {
	for name, after := range map[string]int{"before the review": 0, "before the judge": 1, "before the merge": 2} {
		t.Run(name, func(t *testing.T) {
			f := newLadderE2E(t)
			f.cycles(after)
			f.config(false, "Docs may merge.")
			f.cycles(3)
			if f.merged() || len(f.launched) != after || len(f.state(t).Decisions) != 0 {
				t.Fatalf("launched %v, merged %v, decisions %+v", f.recipes(), f.merged(), f.state(t).Decisions)
			}
		})
	}
	// Switched off at the gate's last read, with everything green.
	for name, after := range map[string]int{"review": 0, "judge": 1, "merge": 2, "ready": 2} {
		t.Run("while the gate reads, "+name, func(t *testing.T) {
			draft := name == "ready"
			f := newLadderE2E(t)
			f.prov.State.PRs[0].Draft = draft
			f.cycles(after)
			f.host.checksErr = func() error {
				f.config(false, "Docs may merge.")
				return nil
			}
			f.cycles(1)
			if f.merged() || f.prov.Snapshot().PRs[0].Draft != draft || len(f.launched) != after {
				t.Fatalf("launched %v, merged %v, draft %v", f.recipes(), f.merged(), f.prov.Snapshot().PRs[0].Draft)
			}
			f.host.checksErr = nil
			f.config(true, "Docs may merge.")
			f.cycles(4)
			f.later(t)
			if !f.merged() {
				t.Fatal("not merged once the switch is back on: the case proves nothing")
			}
		})
	}
}

func TestLadderRungFourStopsAndAsks(t *testing.T) {
	f := newLadderE2E(t)
	f.stalled(func(r *runstore.Record) {
		round := runstore.TriageRound{Entries: []runstore.TriageEntry{{Key: "0123456789abcdef"}}}
		r.Triage = &runstore.TriageRecord{Rounds: []runstore.TriageRound{round, round}}
		r.Reviews = []runstore.ReviewSummary{{Round: 1, Verdict: "fix first"}}
	})
	f.cycles(3)
	if f.merged() || len(f.launched) != 0 || len(f.state(t).Decisions) != 1 {
		t.Fatalf("launched %v, merged %v, decisions %+v", f.recipes(), f.merged(), f.state(t).Decisions)
	}
	if e := f.items(t)["wi-1"].Escalation; e.Rung != escalation.R4 {
		t.Errorf("rung %s, want R4", e.Rung)
	}
}

// Rung 3's own launches take the claim too, over the daemon's real wiring.
func TestLadderRungThreeLaunchesOnlyAnItemItsClaimIsFree(t *testing.T) {
	f := newLadderE2E(t)
	claims := func(id string) *orchestrator.Claim {
		c, err := orchestrator.NewClaim(f.d.db, id, f.d.db.ServerNow)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if ok, err := claims("another").Take(context.Background(), orchestrator.ClaimRef(f.d.id, f.state(t).WorkItems[0])); err != nil || !ok {
		t.Fatalf("the fixture's claim: %v (%v)", ok, err)
	}
	f.d.claims = claims(f.d.id)
	f.d.tick.Ladder = orchestratorLadderOver(f.d, f.triage)
	rep := f.step(t)
	asked := false
	for _, e := range f.audit(t) {
		asked = asked || strings.HasPrefix(e.Transition, "ladder-r3-review")
	}
	if !asked || rep.Skipped != 1 {
		t.Errorf("rung 3 asked for a review: %v, and skipped %d items, want the held one", asked, rep.Skipped)
	}
}
