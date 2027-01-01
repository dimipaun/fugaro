package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestMoveLandJudgeIsVerified(t *testing.T) {
	ctx := context.Background()
	f := newDaemonVerify(t)
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var slugErr error
	l := &orchestratorLand{orchestratorTriage: &orchestratorTriage{identity: f.id, bucket: b}, lc: &localcfg.Config{},
		slugOf: func(context.Context, string) (string, error) { return f.slug, slugErr }}

	marshal := func(v any) []byte {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	briefOn := func(base string) []byte {
		return marshal(runstore.NewMoveBrief(runstore.MoveBrief{
			Offered: []runstore.MoveOffer{{Move: runstore.MoveLand}, {Move: runstore.MoveAskPerson}},
			Facts:   runstore.MoveFacts{Repo: "acme/app", PR: f.pr, Head: f.head, Base: base}, Task: runstore.MoveTask{Title: "t", Brief: "b"}}))
	}
	put := func(name string, data []byte) {
		putBuildObject(t, f.cloudFixture, "runs/"+f.slug+"/"+f.run+"/"+name, data)
	}
	// judge stores one judge run, which answered brief with move, and is the
	// digest of its task. The task names the brief named.
	judge := func(brief, named []byte, move string) orchestrator.Digest {
		spec := firstRunSpec(f.run)
		spec.Task = "Judge it.\n" + moveJudgeText(f.pr, f.head, named)
		raw := marshal(spec)
		put("task.json", raw)
		digest := task.Digest(raw)
		answer := map[string]any{"version": runstore.MoveVersion, "move": move, "reason": "only a nit is left"}
		if move == "land" {
			answer["follow_ups"] = []string{"rename the helper"}
		}
		data := marshal(map[string]any{"kind": "next_move_answer", "version": runstore.MoveVersion, "run": f.run, "repository": f.slug,
			"pr": f.pr, "head": f.head, "brief_sha256": strings.TrimPrefix(task.Digest(brief), "sha256:"), "answer": answer})
		put(runstore.MergeJudgeInputName, brief)
		put(runstore.NextMoveAnswerName, data)
		put(runstore.NextMoveSignName, []byte(fixBriefSignTask(f.slug, f.run, data, digest)+"\n"))
		return orchestrator.Digest(digest)
	}
	brief := briefOn(f.base)
	ask := orchestrator.ReviewAsk{Repo: "acme/app", RunID: f.run, PR: f.pr, HeadSHA: f.head, Base: f.base, TaskDigest: judge(brief, brief, "land")}
	got, err := l.LandJudged(ctx, ask)
	want := orchestrator.LandJudged{RunID: f.run, HeadSHA: f.head, Base: f.base, FollowUps: []string{"rename the helper"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v; want %+v", got, err, want)
	}

	refused := func(name string, a orchestrator.ReviewAsk, unread bool) {
		t.Helper()
		got, err := l.LandJudged(ctx, a)
		if err == nil || !reflect.DeepEqual(got, orchestrator.LandJudged{}) || errors.Is(err, orchestrator.ErrJudgeUnread) != unread {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	for name, change := range map[string]func(*orchestrator.ReviewAsk){
		"another head":         func(a *orchestrator.ReviewAsk) { a.HeadSHA = strings.Repeat("b", 40) },
		"another base":         func(a *orchestrator.ReviewAsk) { a.Base = "release" },
		"another task":         func(a *orchestrator.ReviewAsk) { a.TaskDigest = orchestrator.Digest(task.Digest([]byte("x"))) },
		"another pull request": func(a *orchestrator.ReviewAsk) { a.PR++ },
		"another run":          func(a *orchestrator.ReviewAsk) { a.RunID = daemonOtherRun },
		"no digest":            func(a *orchestrator.ReviewAsk) { a.TaskDigest = "" },
	} {
		a := ask
		change(&a)
		refused(name, a, false)
	}
	slugErr = errors.New("no answer")
	refused("no repository known", ask, true)
	slugErr = nil
	put(runstore.NextMoveSignName, []byte("00"))
	refused("a forged signature", ask, false)

	for name, tc := range map[string]struct {
		brief, named []byte
		move         string
	}{
		"another move":            {brief, brief, "ask_person"},
		"a brief changed since":   {brief, briefOn("release"), "land"},
		"a brief on another base": {briefOn("release"), briefOn("release"), "land"},
	} {
		a := ask
		a.TaskDigest = judge(tc.brief, tc.named, tc.move)
		refused(name, a, false)
	}
	ask.TaskDigest = judge(brief, brief, "land")
	l.identity.url = "http://127.0.0.1:1"
	refused("a service that is down", ask, true)
}

func TestMoveLandFactsAndDrafts(t *testing.T) {
	ctx := context.Background()
	f := newLandFixture(t)
	facts := func() orchestrator.LandFacts {
		t.Helper()
		got, err := f.l.LandFacts(ctx, "acme/app", triageRunID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := facts(); got.NoOpenMajor || got.DraftsByHand {
		t.Errorf("a ready pull request on GitHub: %+v", got)
	}
	m := orchestrator.LandMerge{Repo: "acme/app", Number: triagePRNumber, HeadSHA: triageHeadSHA, Base: "main"}
	for _, draft := range []bool{true, false} {
		if err := f.l.SetDraft(ctx, m, draft); err != nil || f.prov.State.PRs[0].Draft != draft {
			t.Errorf("draft %v: %v, %+v", draft, err, f.prov.State.PRs[0])
		}
	}
	m.HeadSHA = strings.Repeat("c", 40)
	if err := f.l.SetDraft(ctx, m, true); !errors.Is(err, gitprov.ErrHeadMoved) {
		t.Errorf("at another head: %v", err)
	}
	repo := f.d.env.lc.Repos["acme/app"]
	repo.Provider = gitprov.KindBitbucket
	f.d.env.lc.Repos["acme/app"] = repo
	if got := facts(); !got.DraftsByHand {
		t.Error("the daemon may not mark a Bitbucket draft ready")
	}
}

func TestMoveLandFactsReadOpenFindings(t *testing.T) {
	for severity, want := range map[orchestrator.Severity]bool{"": true, orchestrator.SeverityLow: true, orchestrator.SeverityMedium: true,
		orchestrator.SeverityHigh: false, orchestrator.SeverityCritical: false, "unheard-of": false} {
		f := orchestrator.Findings{Read: orchestrator.FindingsReadable}
		if severity != "" {
			f.List = []orchestrator.Finding{{Severity: severity}}
		}
		if f.NoMajor() != want {
			t.Errorf("%q: %v", severity, !want)
		}
	}
	if (orchestrator.Findings{}).NoMajor() {
		t.Error("findings nobody read count as none")
	}
}
