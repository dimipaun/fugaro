package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func judgeBriefOf(t *testing.T, pr int, head, base string, offers ...runstore.MoveOffer) []byte {
	t.Helper()
	data, err := json.Marshal(runstore.NewMoveBrief(runstore.MoveBrief{Offered: offers,
		Facts: runstore.MoveFacts{Repo: "acme/app", PR: pr, Head: head, Base: base}, Task: runstore.MoveTask{Title: "t", Brief: "b"},
		Untrusted: runstore.MoveUntrusted{LastFailure: runstore.MoveText{Text: "a test failed"}}}))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// judgeLauncher is landReviewLauncher's installation asked for a next-move judge.
func judgeLauncher(t *testing.T) (*projectJobFixture, *orchestratorLauncher, orchestrator.Spec) {
	t.Helper()
	f, l, spec := landReviewLauncher(t)
	// A recipe of its own mode is read under the default bucket name only.
	f.rewriteConfig(t, "runs_bucket: unused-bucket", "runs_bucket: fugaro-runs-proj-1234")
	spec.Kind, spec.Recipe, spec.Publish = orchestrator.IntentJudge, orchestrator.RecipeMergeJudge, nil
	spec.MoveBrief = judgeBriefOf(t, kindPR, strings.Repeat("a", 40), "main", runstore.MoveOffer{Move: runstore.MoveAskPerson})
	return f, l, spec
}

// The task and its brief are stored before anything starts, and a restarted
// daemon starts those.
func TestJudgeAskedOncePerHeadByTheStoredTask(t *testing.T) {
	f, l, spec := judgeLauncher(t)
	ctx := context.Background()
	if err := l.CheckLaunch(ctx, spec); err != nil {
		t.Fatal(err)
	}
	stored, err := l.PrepareTask(ctx, spec, fuID)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions before the intent", n)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if got.Mode != recipe.ModeEvaluate || got.Title != "Next move: "+spec.Title || len(got.ReviewPRs) != 1 || got.ReviewPRs[0] != kindPR || stored.Base != "main" ||
		got.Task != moveJudgeText(kindPR, strings.Repeat("a", 40), spec.MoveBrief) {
		t.Errorf("task = %+v on %s", got, stored.Base)
	}
	brief, err := runstore.Open(l.env.bucket.Bucket, appSlug, fuID).ReadFile(ctx, runstore.MergeJudgeInputName)
	if err != nil || string(brief) != string(spec.MoveBrief) {
		t.Errorf("the brief stored is %s, %v", brief, err)
	}
	spec.Base, spec.TaskDigest, spec.MoveBrief = stored.Base, stored.Digest, nil
	// The credentials service holds the start to this.
	if what := spec.Mismatch(got, string(stored.Digest)); what != "" {
		t.Errorf("the daemon's own task is not its intent's: %s", what)
	}
	for _, just := range []bool{true, false, false} {
		spec.JustStored = just
		if _, err := l.Launch(ctx, spec, fuID); err != nil {
			t.Fatal(err)
		}
	}
	if calls := f.run.RunRequests(); len(calls) != 1 {
		t.Fatalf("calls = %+v, want one", calls)
	}
}

func TestJudgeAskedOncePerHeadNeverBesideARun(t *testing.T) {
	for _, status := range []runstore.Status{runstore.StatusRunning, runstore.StatusPaused} {
		f, l, spec := judgeLauncher(t)
		ctx := context.Background()
		stored, err := l.PrepareTask(ctx, spec, fuID)
		if err != nil {
			t.Fatal(err)
		}
		seedFollowUp(t, f.cloudFixture, daemonOtherRun, rootID, rootID, time.Now().Add(-time.Minute), status, status == runstore.StatusPaused)
		if _, err := l.PrepareTask(ctx, spec, daemonReviewRun); !errors.Is(err, orchestrator.ErrFollowUpBusy) {
			t.Errorf("%s: a new judge: %v, want busy", status, err)
		}
		spec.Base, spec.TaskDigest = stored.Base, stored.Digest
		if _, err := l.Launch(ctx, spec, fuID); !errors.Is(err, orchestrator.ErrFollowUpBusy) || len(f.run.Executions()) != 0 {
			t.Errorf("%s: a re-issued judge: %v, %d executions", status, err, len(f.run.Executions()))
		}
		other := spec
		other.Base, other.TaskDigest, other.PR = "", "", kindPR+1
		if _, err := l.PrepareTask(ctx, other, daemonReviewRun); !errors.Is(err, orchestrator.ErrFollowUpRefused) {
			t.Errorf("a brief of another pull request: %v", err)
		}
	}
}

// judgedRun is one judge run that answered, as the daemon and the run left it.
type judgedRun struct {
	*daemonVerify
	j       orchestratorJudge
	slugErr error
}

func newJudgedRun(t *testing.T) *judgedRun {
	t.Helper()
	f := &judgedRun{daemonVerify: newDaemonVerify(t)}
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	f.j = orchestratorJudge{&orchestratorLand{orchestratorTriage: &orchestratorTriage{identity: f.id, bucket: b}, lc: &localcfg.Config{},
		slugOf: func(context.Context, string) (string, error) { return f.slug, f.slugErr }}}
	return f
}

func (f *judgedRun) put(t *testing.T, name string, data []byte) {
	t.Helper()
	putBuildObject(t, f.cloudFixture, "runs/"+f.slug+"/"+f.run+"/"+name, data)
}

// answers stores the task, the brief and the signed answer move to it, and is
// what the daemon asks about that run.
func (f *judgedRun) answers(t *testing.T, brief []byte, move string) orchestrator.ReviewAsk {
	t.Helper()
	spec := firstRunSpec(f.run)
	spec.Task = moveJudgeText(f.pr, f.head, brief)
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return f.signed(t, raw, brief, move)
}

// signed is answers over the task raw.
func (f *judgedRun) signed(t *testing.T, raw, brief []byte, move string) orchestrator.ReviewAsk {
	t.Helper()
	answer := map[string]any{"version": runstore.MoveVersion, "move": move, "reason": "only a nit is left"}
	if move == "land" {
		answer["follow_ups"] = []string{"rename the helper"}
	}
	data, err := json.Marshal(map[string]any{"kind": "next_move_answer", "version": runstore.MoveVersion, "run": f.run, "repository": f.slug,
		"pr": f.pr, "head": f.head, "brief_sha256": strings.TrimPrefix(task.Digest(brief), "sha256:"), "answer": answer})
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, "task.json", raw)
	f.put(t, runstore.MergeJudgeInputName, brief)
	f.put(t, runstore.NextMoveAnswerName, data)
	f.put(t, runstore.NextMoveSignName, []byte(fixBriefSignTask(f.slug, f.run, data, task.Digest(raw))+"\n"))
	return orchestrator.ReviewAsk{Repo: "acme/app", RunID: f.run, PR: f.pr, HeadSHA: f.head, Base: f.base, TaskDigest: orchestrator.Digest(task.Digest(raw))}
}

// The landing step reads the answer again, on the task as the launcher stores it.
func TestJudgeAnswerPassesTheLandingStep(t *testing.T) {
	f := newJudgedRun(t)
	_, l, spec := judgeLauncher(t)
	ctx := context.Background()
	spec.PR = f.pr
	spec.MoveBrief = judgeBriefOf(t, f.pr, f.head, f.base, runstore.MoveOffer{Move: runstore.MoveLand}, runstore.MoveOffer{Move: runstore.MoveAskPerson})
	stored, err := l.PrepareTask(ctx, spec, f.run)
	if err != nil {
		t.Fatal(err)
	}
	left := runstore.Open(l.env.bucket.Bucket, appSlug, f.run)
	raw, err := left.ReadFile(ctx, "task.json")
	if err != nil {
		t.Fatal(err)
	}
	brief, err := left.ReadFile(ctx, runstore.MergeJudgeInputName)
	if err != nil {
		t.Fatal(err)
	}
	ask := f.signed(t, raw, brief, "land")
	ask.Base = stored.Base
	if ask.TaskDigest != stored.Digest {
		t.Fatalf("the task read has digest %s, stored %s", ask.TaskDigest, stored.Digest)
	}
	got, err := f.j.JudgeAnswer(ctx, ask)
	if err != nil || got.Move != runstore.MoveLand {
		t.Fatalf("the judge step: %+v, %v", got, err)
	}
	if land, err := f.j.LandJudged(ctx, ask); err != nil || !reflect.DeepEqual(land.FollowUps, got.FollowUps) || land.Base != f.base {
		t.Errorf("the landing step: %+v, %v", land, err)
	}
	f.put(t, runstore.NextMoveSignName, []byte("00"))
	if land, err := f.j.LandJudged(ctx, ask); err == nil {
		t.Errorf("a forged one lands: %+v", land)
	}
}

func (f *judgedRun) refuses(t *testing.T, name string, ask orchestrator.ReviewAsk, unread bool) {
	t.Helper()
	got, err := f.j.JudgeAnswer(context.Background(), ask)
	if err == nil || !reflect.DeepEqual(got, orchestrator.JudgeAnswer{}) || errors.Is(err, orchestrator.ErrAnswerUnread) != unread {
		t.Errorf("%s: %+v, %v", name, got, err)
	}
}

func TestJudgeForgedAnswerRefusedByItsSignature(t *testing.T) {
	f := newJudgedRun(t)
	brief := judgeBriefOf(t, f.pr, f.head, f.base, runstore.MoveOffer{Move: runstore.MoveLand}, runstore.MoveOffer{Move: runstore.MoveAskPerson})
	ask := f.answers(t, brief, "land")
	got, err := f.j.JudgeAnswer(context.Background(), ask)
	if err != nil || got.Move != runstore.MoveLand || !reflect.DeepEqual(got.FollowUps, []string{"rename the helper"}) || got.LastFailure != "a test failed" {
		t.Fatalf("%+v, %v", got, err)
	}
	if run, err := f.j.JudgeRun(context.Background(), ask); err != nil || run.Head != f.head {
		t.Errorf("the run is about %+v, %v", run, err)
	}
	for name, change := range map[string]func(*orchestrator.ReviewAsk){
		"another head":         func(a *orchestrator.ReviewAsk) { a.HeadSHA = strings.Repeat("b", 40) },
		"another task":         func(a *orchestrator.ReviewAsk) { a.TaskDigest = orchestrator.Digest(task.Digest([]byte("x"))) },
		"another pull request": func(a *orchestrator.ReviewAsk) { a.PR++ },
		"another run":          func(a *orchestrator.ReviewAsk) { a.RunID = daemonOtherRun },
		"no digest":            func(a *orchestrator.ReviewAsk) { a.TaskDigest = "" },
	} {
		a := ask
		change(&a)
		f.refuses(t, name, a, false)
	}
	f.slugErr = errors.New("no answer")
	f.refuses(t, "no repository known", ask, true)
	f.slugErr = nil
	f.refuses(t, "a move that was not offered", f.answers(t, brief, "rework"), false)
	ask = f.answers(t, brief, "land")
	f.put(t, runstore.NextMoveSignName, []byte("00"))
	f.refuses(t, "a forged signature", ask, false)
	ask = f.answers(t, brief, "land")
	f.j.identity.url = "http://127.0.0.1:1"
	f.refuses(t, "a service that is down", ask, true)
}

// The offered list is the daemon's: a brief that offers more, signed over by a
// run that took part, is not the one the task names.
func TestJudgeRewrittenBriefRefusedByItsTask(t *testing.T) {
	f := newJudgedRun(t)
	person := runstore.MoveOffer{Move: runstore.MoveAskPerson}
	stored := judgeBriefOf(t, f.pr, f.head, f.base, person)
	ask := f.answers(t, stored, "ask_person")
	planted := judgeBriefOf(t, f.pr, f.head, f.base, runstore.MoveOffer{Move: runstore.MoveLand}, person)
	data, err := json.Marshal(map[string]any{"kind": "next_move_answer", "version": runstore.MoveVersion, "run": f.run, "repository": f.slug,
		"pr": f.pr, "head": f.head, "brief_sha256": strings.TrimPrefix(task.Digest(planted), "sha256:"),
		"answer": map[string]any{"version": runstore.MoveVersion, "move": "land", "reason": "it is fine"}})
	if err != nil {
		t.Fatal(err)
	}
	f.put(t, runstore.MergeJudgeInputName, planted)
	f.put(t, runstore.NextMoveAnswerName, data)
	f.put(t, runstore.NextMoveSignName, []byte(fixBriefSignTask(f.slug, f.run, data, string(ask.TaskDigest))))
	f.refuses(t, "a planted brief", ask, false)
	if run, err := f.j.JudgeRun(context.Background(), ask); err != nil || run.Head != "" {
		t.Errorf("a planted brief names a head: %+v, %v", run, err)
	}
}

func TestJudgeOldImageWaitsByItsRecord(t *testing.T) {
	f := newJudgedRun(t)
	ask := f.answers(t, judgeBriefOf(t, f.pr, f.head, f.base, runstore.MoveOffer{Move: runstore.MoveAskPerson}), "ask_person")
	for reason, want := range map[string]bool{
		`the brief: json: unknown field "kind"`: true,
		`the brief: json: unknown field "pr"`:   false,
	} {
		rec := prRecord(f.run, "", 0, 0)
		rec.Status, rec.PR, rec.FailureClass, rec.Reason = runstore.StatusFailed, nil, failure.ConfigInvalid, reason
		writeRecord(t, f.cloudFixture, f.run, rec)
		if run, err := f.j.JudgeRun(context.Background(), ask); err != nil || run.OldImage != want || run.Cause != reason {
			t.Errorf("%s: %+v, %v", reason, run, err)
		}
	}
}

func TestJudgeAskedOncePerHeadWithFactsOfTheHost(t *testing.T) {
	ctx := context.Background()
	f := newLandFixture(t)
	j := orchestratorJudge{f.l}
	f.policy(t, "in-job", `,`+engineCatalog)
	f.db.Set(budget.PathProject, f.d.lc.Name)
	f.db.Set(budget.PathMode, budget.ModeObserve)
	ask := orchestrator.StalledAsk{Item: f.item, Runs: []string{triageRunID, ladderReviewRun}}
	f.run(t, triageRunID, nil, func(r *runstore.Record) {
		r.Outcome, r.FailureClass, r.PushedHead, r.Reason = runstore.OutcomeDraft, failure.InfraError, "an-older-head", "no\u200b answer\r\nafter the push"
	})
	f.run(t, ladderReviewRun, nil, func(r *runstore.Record) { r.FailureClass = failure.TestsFailed })
	got, err := j.StalledFacts(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}
	if !got.RunRead || !reflect.DeepEqual(got.Classes, []failure.Class{failure.InfraError, failure.TestsFailed}) || got.CapReached || len(got.Engines) == 0 {
		t.Errorf("the daemon's part is %+v", got)
	}
	if got.Land.ReadErr != nil || got.Land.Read.PR.HeadSHA != triageHeadSHA || got.Land.PushedHead != "an-older-head" || !got.Land.SecurityRead || len(got.Land.Authors) != 1 {
		t.Errorf("the host's part is %+v", got.Land)
	}

	f.prov.State.Changes = map[string]gitprov.PRChanges{triageHeadSHA: {PatchTruncated: true, Files: []gitprov.PRChange{{Path: "a.go", Patch: "@@ -1 +1 @@\n+\tx\u202e"}}}}
	f.db.Set(budget.PathRun(appSlug, triageRunID), budget.RunLedger{Spent: 1_250_000})
	text, err := j.JudgeText(ctx, "acme/app", triageRunID, ask.Runs, triagePRNumber, triageHeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	if u := text.Untrusted; text.SpentUSD != 1.25 || !u.Diff.Truncated || !strings.Contains(u.Diff.Text, "+\tx\n") || !strings.Contains(u.LastFailure.Text, "no answer\nafter the push") || !u.FindingsTruncated {
		t.Errorf("the text is %+v", text)
	}

	f.db.Set(budget.PathKillGlobal, map[string]any{"on": true})
	if got, err := j.StalledFacts(ctx, ask); err != nil || !got.CapReached {
		t.Errorf("a refused launch: %v, %v", got.CapReached, err)
	}
	f.db.DenyRead(budget.PathKillGlobal)
	if _, err := j.StalledFacts(ctx, ask); err == nil {
		t.Error("an unread budget is a fact")
	}
}

func TestJudgeAskedOncePerHeadWithNoRecordToRead(t *testing.T) {
	f := newLandFixture(t)
	f.db.Set(budget.PathProject, f.d.lc.Name)
	f.db.Set(budget.PathMode, budget.ModeObserve)
	got, err := orchestratorJudge{f.l}.StalledFacts(context.Background(), orchestrator.StalledAsk{Item: f.item, Runs: []string{"20261108-090000-ffff"}})
	if err != nil || got.RunRead || len(got.Classes) != 0 || got.Land.Read.PR.Number != 0 {
		t.Errorf("%+v, %v", got, err)
	}
}
