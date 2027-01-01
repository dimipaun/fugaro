package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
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
	if got := facts(); got.NoOpenMajor {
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
}

// On Bitbucket the credentials service changes the draft, and its reasons reach
// the landing as the errors it acts on.
func TestMoveLandDraftsOnBitbucket(t *testing.T) {
	f := newLandFixture(t)
	status, body := http.StatusOK, ""
	var sent creds.BitbucketDraftRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || r.URL.Path != creds.BitbucketDraftPath {
			t.Errorf("asked %s: %v", r.URL.Path, err)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	withLabelIdentity(t)
	f.l.identity = orchestratorIdentity{account: "orch@example.invalid", url: srv.URL}
	repo := f.d.env.lc.Repos["acme/app"]
	repo.Provider = gitprov.KindBitbucket
	f.d.env.lc.Repos["acme/app"] = repo
	m := orchestrator.LandMerge{Repo: "acme/app", Number: 7, HeadSHA: triageHeadSHA, Base: "main", Branch: "fugaro/x"}
	for state, draft := range map[string]bool{"draft": true, "ready": false} {
		body = `{"repository":"acme/app","number":7,"outcome":"` + state + `"}`
		if err := f.l.SetDraft(t.Context(), m, draft); err != nil || sent.State != state || sent.HeadSHA != m.HeadSHA || sent.Base != "main" || sent.Branch != m.Branch {
			t.Errorf("%s: %v, sent %+v", state, err, sent)
		}
	}
	status = http.StatusBadRequest
	for reason, want := range map[string]error{bitbucket.MergeHeadMoved: gitprov.ErrHeadMoved, bitbucket.MergeNotOpen: gitprov.ErrPRNotOpen,
		bitbucket.MergeDraftRefused: gitprov.ErrMergeRefused, bitbucket.MergeNotPermitted: gitprov.ErrMergeRefused, bitbucket.MergeOtherAuthor: gitprov.ErrMergeRefused} {
		body = `{"error":"request_refused","reason":"` + reason + `"}`
		if err := f.l.SetDraft(t.Context(), m, false); !errors.Is(err, want) {
			t.Errorf("%s: %v", reason, err)
		}
	}
	// A service of the release before has no such route: that is asked again.
	status, body = http.StatusNotFound, `{"error":"not_found"}`
	if err := f.l.SetDraft(t.Context(), m, false); err == nil || errors.Is(err, gitprov.ErrMergeRefused) {
		t.Errorf("a service with no such route: %v", err)
	}
}

// The record and the findings as the runner leaves them, read through LandFacts.
func TestMoveLandFactsReadOpenFindings(t *testing.T) {
	head, before := triageHeadSHA, strings.Repeat("d", 40)
	round := func(verdict, head string) runstore.ReviewSummary {
		return runstore.ReviewSummary{Verdict: verdict, Head: head, Tier: runstore.TierSenior}
	}
	read := []runstore.ReviewSummary{round("changes", head)}
	finding := func(severity string) string { return `{"severity":"` + severity + `","path":"a.go","key":"k"}` }
	for name, tc := range map[string]struct {
		reviews           []runstore.ReviewSummary
		findings          []string
		noFile            bool
		reviewed, noMajor bool
	}{
		"nothing open":                       {reviews: read, reviewed: true, noMajor: true},
		"approved":                           {reviews: []runstore.ReviewSummary{round("ship", head)}, reviewed: true, noMajor: true},
		"a nit, a low and a medium":          {reviews: read, findings: []string{finding("nit"), finding("low"), finding("medium")}, reviewed: true, noMajor: true},
		"a high":                             {reviews: read, findings: []string{finding("high")}, reviewed: true},
		"a blocker":                          {reviews: read, findings: []string{finding("blocker")}, reviewed: true},
		"an unknown word":                    {reviews: read, findings: []string{finding("odd")}, reviewed: true},
		"no findings file":                   {reviews: read, noFile: true, reviewed: true},
		"a fix, then a review nobody parsed": {reviews: []runstore.ReviewSummary{round("changes", before), round("none", head)}, noMajor: true},
		"one head, its last review unparsed": {reviews: []runstore.ReviewSummary{round("changes", head), round("none", head)}, noMajor: true},
		"the only review unreadable":         {reviews: []runstore.ReviewSummary{round("none", head)}, noMajor: true},
		"the review skipped":                 {reviews: []runstore.ReviewSummary{round("skipped", head)}, noMajor: true},
		"a fix only the coder's model read":  {reviews: []runstore.ReviewSummary{round("changes", before), {Verdict: runstore.VerdictShip, Head: head, Tier: runstore.TierFirst}}, noMajor: true},
		"no review":                          {noMajor: true},
		"a fix pushed after the last review": {reviews: []runstore.ReviewSummary{round("ship", before)}, noMajor: true},
		"a review that names no head":        {reviews: []runstore.ReviewSummary{round("ship", "")}, noMajor: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLandFixture(t)
			f.run(t, triageRunID, nil, func(r *runstore.Record) {
				r.Outcome, r.PushedHead, r.Reviews = runstore.OutcomeDraft, head, tc.reviews
			})
			if !tc.noFile {
				f.findings(t, tc.findings...)
			}
			got, err := f.l.LandFacts(context.Background(), "acme/app", triageRunID)
			if err != nil || got.HeadReviewed != tc.reviewed || got.NoOpenMajor != tc.noMajor {
				t.Errorf("reviewed %v, no major %v, %v", got.HeadReviewed, got.NoOpenMajor, err)
			}
		})
	}
}
