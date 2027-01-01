package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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
	// Its brief names a head by the daemon's task alone.
	other := ask
	other.TaskDigest = orchestrator.Digest(task.Digest([]byte("x")))
	if run, err := f.j.JudgeRun(context.Background(), other); err != nil || run.Head != "" {
		t.Errorf("a task that was changed names a head: %+v, %v", run, err)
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

const otherPRRun = "20261108-110000-aaaa"

// stalledAsk asks about the fixture's item and its runs, whose intent names no pull request.
func (f *landFixture) stalledAsk(t *testing.T, runs ...string) orchestrator.StalledAsk {
	t.Helper()
	_, digest, err := runstore.Open(f.d.env.bucket.Bucket, appSlug, runs[0]).ReadTaskDigest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return orchestrator.StalledAsk{Item: f.item, Runs: runs, TaskDigest: orchestrator.Digest(digest)}
}

// A record names a pull request, or none, as its run likes: the host is asked
// by the branch the daemon's own task gave the run.
func TestJudgeForgedAnswerRefusedFromTheRecordsPullRequest(t *testing.T) {
	ctx := context.Background()
	f := newLandFixture(t)
	j := orchestratorJudge{f.l}
	f.db.Set(budget.PathProject, f.d.lc.Name)
	f.db.Set(budget.PathMode, budget.ModeObserve)
	other := f.prov.State.PRs[0]
	other.PR.Number, other.Spec.Branch = 8, "fugaro/"+otherPRRun+"--other"
	f.prov.State.PRs = append(f.prov.State.PRs, other)
	for name, pr := range map[string]*runstore.PRRef{"another's": {Number: 8}, "none": nil} {
		f.run(t, triageRunID, nil, func(r *runstore.Record) { r.Outcome, r.PR = runstore.OutcomeDraft, pr })
		if got, err := j.StalledFacts(ctx, f.stalledAsk(t, triageRunID)); err != nil || got.Land.Read.PR.Number != triagePRNumber || got.PRUnknown != "" {
			t.Errorf("a record that names %s: pull request %d (%s), %v", name, got.Land.Read.PR.Number, got.PRUnknown, err)
		}
	}
	ask := f.stalledAsk(t, triageRunID)
	for _, digest := range []orchestrator.Digest{"", orchestrator.Digest(task.Digest([]byte("x")))} {
		ask.TaskDigest = digest
		if got, err := j.StalledFacts(ctx, ask); err != nil || got.PRUnknown == "" || got.Land.Read.PR.Number != 0 {
			t.Errorf("a task that is not the daemon's: %+v, %v", got.Land.Read.PR, err)
		}
	}
	f.prov.FailPullRequestByBranch = 1
	if _, err := j.StalledFacts(ctx, f.stalledAsk(t, triageRunID)); err == nil {
		t.Error("a host that did not answer says there is none")
	}
	f.prov.State.PRs = f.prov.State.PRs[1:]
	if got, err := j.StalledFacts(ctx, f.stalledAsk(t, triageRunID)); err != nil || got.Land.Read.PR.Number != 0 || got.PRUnknown != "" {
		t.Errorf("the host has none: %+v, %v", got, err)
	}
}

// shortHead names a pull request's head by 12 digits, as Bitbucket does.
type shortHead struct{ landBot }

func (h shortHead) PullRequest(ctx context.Context, n int) (gitprov.PRInfo, error) {
	info, err := h.landBot.PullRequest(ctx, n)
	info.HeadSHA = info.HeadSHA[:min(len(info.HeadSHA), 12)]
	return info, err
}

func TestStalledItemMovesReadAShortHeadInFull(t *testing.T) {
	f := newLandFixture(t)
	f.db.Set(budget.PathProject, f.d.lc.Name)
	f.db.Set(budget.PathMode, budget.ModeObserve)
	f.run(t, triageRunID, nil, nil)
	f.triage.open, f.triage.opened = gitprov.Static(shortHead{landBot{f.prov}}), map[string]gitprov.Provider{}
	ask := f.stalledAsk(t, triageRunID)
	ask.PR = triagePRNumber
	got, err := orchestratorJudge{f.l}.StalledFacts(context.Background(), ask)
	if err != nil || got.Land.ReadErr != nil || got.Land.Read.PR.HeadSHA != triageHeadSHA {
		t.Errorf("%+v, %v, %v", got.Land.Read.PR, got.Land.ReadErr, err)
	}
}

// Who opened a pull request is read of one that is merged or closed too.
func TestStalledItemMovesReadWhoOpenedAMergedOne(t *testing.T) {
	for _, state := range []gitprov.PRState{gitprov.PRMerged, gitprov.PRClosed} {
		f := newLandFixture(t)
		f.db.Set(budget.PathProject, f.d.lc.Name)
		f.db.Set(budget.PathMode, budget.ModeObserve)
		f.run(t, triageRunID, nil, nil)
		f.prov.State.PRs[0].State = state
		ask := f.stalledAsk(t, triageRunID)
		ask.PR = triagePRNumber
		got, err := orchestratorJudge{f.l}.StalledFacts(context.Background(), ask)
		if err != nil || got.Land.ReadErr != nil || got.Land.Read.PR.State != state || len(got.Land.Authors) != 1 || got.Land.Read.PR.AuthorID == "" {
			t.Errorf("%s: %+v by %v, %v, %v", state, got.Land.Read.PR, got.Land.Authors, got.Land.ReadErr, err)
		}
	}
}

// What the run says of a draft's findings is read as the landing step reads it.
func TestJudgeAskedOncePerHeadWithTheFindingsALandingReads(t *testing.T) {
	ctx := context.Background()
	for severity, clean := range map[string]bool{"nit": true, "high": false} {
		f := newLandFixture(t)
		f.db.Set(budget.PathProject, f.d.lc.Name)
		f.db.Set(budget.PathMode, budget.ModeObserve)
		f.run(t, triageRunID, nil, func(r *runstore.Record) {
			r.Outcome, r.PushedHead = runstore.OutcomeDraft, triageHeadSHA
			r.Reviews = []runstore.ReviewSummary{{Verdict: "changes", Head: triageHeadSHA, Tier: runstore.TierSenior}}
		})
		f.findings(t, `{"severity":"`+severity+`","path":"a.go","key":"k"}`)
		land, err := f.l.LandFacts(ctx, "acme/app", triageRunID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := orchestratorJudge{f.l}.StalledFacts(ctx, f.stalledAsk(t, triageRunID))
		if err != nil || !got.Land.HeadReviewed || got.Land.NoOpenMajor != clean || land.NoOpenMajor != clean || !land.HeadReviewed {
			t.Errorf("%s: reviewed %v, no major %v (landing %v), %v", severity, got.Land.HeadReviewed, got.Land.NoOpenMajor, land.NoOpenMajor, err)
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
	ask := f.stalledAsk(t, triageRunID, otherPRRun)
	f.run(t, triageRunID, nil, func(r *runstore.Record) {
		r.Outcome, r.FailureClass, r.PushedHead, r.Reason = runstore.OutcomeDraft, failure.InfraError, "an-older-head", "no\u200b answer\r\nafter the push"
	})
	f.run(t, otherPRRun, nil, func(r *runstore.Record) { r.FailureClass = failure.TestsFailed })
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
	if err != nil || got.RunRead || len(got.Classes) != 0 || got.Land.Read.PR.Number != 0 || got.PRUnknown == "" {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestJudgeEnginesReadThePolicy(t *testing.T) {
	f := newLandFixture(t)
	publishPolicy(t, f.launchBudgetFixture, fmt.Sprintf(`{"version":%d,`, projectpolicy.Version)+
		`"engines":{"small":{"strength":1},"big":{"strength":3},"plain":{"description":"no strength"}},"engine":{"default":"small"}}`)
	strengths, current, err := orchestratorJudge{f.l}.engines(context.Background(), f.item)
	if err != nil {
		t.Fatal(err)
	}
	if len(strengths) != 2 || strengths["small"] != 1 || strengths["big"] != 3 || current != "small" {
		t.Errorf("strengths %v, current %q", strengths, current)
	}
}

// A rename names both paths, and a change with no text diff says so.
func TestChangesTextSaysWhatHasNoDiff(t *testing.T) {
	got := changesText(gitprov.PRChanges{Files: []gitprov.PRChange{{Path: "docs/b.go", PreviousPath: "internal/a.go"}, {Path: "c.go", Patch: "@@ c"}}})
	if !strings.Contains(got, "diff --git a/internal/a.go b/docs/b.go\n(no text diff") || !strings.Contains(got, "diff --git a/c.go b/c.go\n@@ c\n") {
		t.Errorf("the diff is %q", got)
	}
}

// The judge gets the log of a failed Actions check, and only what there is where
// the log or the permission is missing.
func TestJudgeReadsTheLogOfAFailedCheck(t *testing.T) {
	f := newLandFixture(t)
	mint := startReadMintStandIn(t)
	var asked []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		switch r.URL.Path {
		case "/repos/acme/app/actions/jobs/5/logs":
			http.Redirect(w, r, "/log", http.StatusFound)
		case "/log":
			io.WriteString(w, "--- FAIL: TestFetch\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(api.Close)
	prev := serviceReadGitHubAPIURL
	serviceReadGitHubAPIURL = api.URL
	t.Cleanup(func() { serviceReadGitHubAPIURL = prev })
	var warn strings.Builder
	f.l.warn = &warn
	f.l.env = reviewHeadEnv(t, mint.url)
	f.l.env.ciIdentity = func(context.Context, string) (string, error) { return "the-daemon", nil }
	failed := []gitprov.CheckRun{{Name: "other", Output: "said"}, {Name: "gone", Job: 4}, {Name: "unit", Output: "title", Job: 5}}

	got := orchestratorJudge{f.l}.FailedLogs(t.Context(), "acme/app", failed)
	if got[0].Output != "said" || got[1].Output != "" || got[2].Output != "title\n--- FAIL: TestFetch" || failed[2].Output != "title" || warn.Len() != 0 {
		t.Errorf("the checks are %+v, warned %q", got, warn.String())
	}
	if mint.calls() != 1 || mint.paths[0] != github.ServicePersonActionsTokenPath || mint.auth[0] != "Bearer the-daemon" {
		t.Errorf("the token was asked at %v as %v", mint.paths, mint.auth)
	}

	asked = nil
	many := slices.Repeat([]gitprov.CheckRun{{Job: 4}}, maxFailedLogs+2)
	if (orchestratorJudge{f.l}).FailedLogs(t.Context(), "acme/app", many); len(asked) != maxFailedLogs {
		t.Errorf("%d logs were asked for", len(asked))
	}

	mint.status, asked = http.StatusForbidden, nil
	got = orchestratorJudge{f.l}.FailedLogs(t.Context(), "acme/app", failed)
	if !reflect.DeepEqual(got, failed) || len(asked) != 0 || strings.Count(warn.String(), "\n") != 1 {
		t.Errorf("with no permission: %+v, asked %v, warned %q", got, asked, warn.String())
	}
}
