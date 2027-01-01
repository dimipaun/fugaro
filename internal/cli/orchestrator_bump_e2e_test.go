package cli

//fugaro:labels orchestrator

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestOrchestratorBumpEndToEnd is the daemon's own tick: the upstream's pull
// request merges, the downstream's bump is launched on its pull request with the
// upstream in context (U3), a release_pending end waits 15 minutes, and a ready
// one records bumped.
func TestOrchestratorBumpEndToEnd(t *testing.T) {
	upstream := &fake.Provider{Repo: "acme/lib", State: fake.State{PRs: []fake.PRState{labelPR(3, gitprov.PROpen)}}}
	f := newLabelFixture(t, labelPR(7, gitprov.PROpen))
	f.service.hosts[upstream.Repo] = upstream
	now := orchestratorTestNow
	f.db.SetClock(func() time.Time { return now })
	repoConfigWithPublications(t)
	ctx := context.Background()

	writeBuildRecord(t, f.cloudFixture, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+nodeRelease)
	seedRoot(t, f.cloudFixture, rootID, time.Now().Add(-time.Hour))
	libSlug, err := task.Slug("github", "acme/lib")
	if err != nil {
		t.Fatal(err)
	}
	bucket, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bucket.Close() })
	lib := runstore.Open(bucket, libSlug, upstreamRun)
	if err := lib.CreateTask(ctx, &task.Spec{RunID: upstreamRun}); err != nil {
		t.Fatal(err)
	}
	if err := lib.CreateRecord(ctx, &runstore.Record{
		Version: 1, RunID: upstreamRun, Repo: "acme/lib", Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR:           &runstore.PRRef{Number: 3, URL: "https://github.com/acme/lib/pull/3"},
		Publications: []runstore.Publication{{Name: "api", Version: "1.2.0-pre", Status: runstore.PublicationPublished}},
	}); err != nil {
		t.Fatal(err)
	}

	s, _ := publicationState(orchestrator.PhaseReview)
	s.AgentID = orchestratorTestID
	a, b := &s.WorkItems[0], &s.WorkItems[1]
	a.RunID, a.Attempts, a.Approved = upstreamRun, 1, nil
	b.Context, b.Phase, b.RunID, b.Attempts = nil, orchestrator.PhaseReview, rootID, 1
	b.Approved.SpecDigest = orchestrator.SpecDigest(*b)
	// Old enough to hold no spawn window.
	old := now.Add(-48 * time.Hour)
	s.Intents = []orchestrator.Intent{
		{ID: "a:1", RunID: upstreamRun, SpecDigest: orchestrator.SpecDigest(*a), ApprovalAt: b.Approved.At, At: old, Outcome: orchestrator.OutcomeSucceeded},
		{ID: "b:1", RunID: rootID, SpecDigest: b.Approved.SpecDigest, ApprovalAt: b.Approved.At, At: old, Outcome: orchestrator.OutcomeSucceeded,
			PublicationInputs: []orchestrator.PublicationInput{{Name: "api", Version: "1.2.0-pre", Run: upstreamRun, Repo: "acme/lib", PR: 3}}},
	}
	f.seed(t, s)

	d, out := f.daemon(t)
	d.env.lc.Repos["acme/lib"] = localcfg.Repo{Provider: "github", GitHubAppID: labelAppID}
	f.open(t, d)
	f.service.hosts[labelRepo].State.PRs[0].Spec = gitprov.PRSpec{Branch: "fugaro/" + rootID, Base: "main"}
	upstream.State.PRs[0].Spec = gitprov.PRSpec{Branch: "fugaro/" + upstreamRun, Base: "main"}
	landOnFixture(d, f)
	d.launcher.pullRequest = func(context.Context, string, int) (gitprov.PRInfo, error) {
		return gitprov.PRInfo{State: gitprov.PROpen, SourceBranch: "fugaro/" + rootID}, nil
	}
	// The clock moves past the lease, which the daemon's beat would renew.
	step := func() {
		if _, err := d.lease.Acquire(ctx); err != nil {
			t.Fatal(err)
		}
		f.step(t, d)
	}
	node := func() (orchestrator.WorkItem, []orchestrator.Intent) {
		s := planNodeRead(t, f.db, orchestratorPath(t, orchestrator.StateNode))
		w, ok := s.Item("b")
		if !ok {
			t.Fatal("no item b")
		}
		return w, s.Intents
	}
	step()
	if _, intents := node(); len(intents) != 2 {
		t.Fatalf("bumped before the upstream merged: %+v", intents)
	}

	upstream.State.PRs[0].State = gitprov.PRMerged
	// bumped waits for the next bump and returns its run.
	bumped := func(n int) string {
		now = now.Add(16 * time.Minute)
		step()
		_, intents := node()
		if len(intents) != 2+n {
			w, _ := node()
			up, _ := planNodeRead(t, f.db, orchestratorPath(t, orchestrator.StateNode)).Item("a")
			t.Fatalf("%d intents, want %d: a %s, b %+v\n%s", len(intents), 2+n, up.Phase, w, out.String())
		}
		id := intents[len(intents)-1].RunID
		ts := readSpec(t, f.cloudFixture, id)
		if ts.PR != 7 || ts.Branch != "fugaro/"+rootID || ts.PreviousRun != rootID ||
			!slices.Equal(ts.ReleaseBump, []task.ReleaseBump{{Name: "api"}}) || !slices.Equal(ts.ContextRepos, []string{"acme/lib"}) {
			t.Fatalf("the bump's task is %+v", ts)
		}
		return id
	}
	end := func(id string, outcome runstore.Outcome) {
		planRunEnded(t, f, id)
		rec := &runstore.Record{
			Version: 1, RunID: id, Repo: labelRepo, Status: runstore.StatusSucceeded, Outcome: outcome, Branch: "fugaro/" + rootID,
			PR:       &runstore.PRRef{Number: 7, URL: fmt.Sprintf("https://github.com/%s/pull/7", labelRepo)},
			FollowUp: &runstore.FollowUp{PR: 7, PreviousRun: rootID}, StartedAt: time.Now(),
		}
		if err := f.runStore(t, id).WriteRecord(ctx, rec); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
		step()
	}

	first := bumped(1)
	end(first, runstore.OutcomeReleasePending)
	if w, _ := node(); w.Phase != orchestrator.PhaseReview || w.Bump == nil || w.Bump.Tries != 1 || w.Bump.Done {
		t.Fatalf("after release_pending: %s, %+v\n%s", w.Phase, w.Bump, out.String())
	}
	second := bumped(2)
	end(second, runstore.OutcomeReady)
	w, _ := node()
	if w.Phase != orchestrator.PhaseReview || w.Bump == nil || !w.Bump.Done || !w.Bump.Bumped {
		t.Fatalf("after a ready bump: %s, %+v\n%s", w.Phase, w.Bump, out.String())
	}
	if strings.Contains(out.String(), "tick failed") {
		t.Fatal(out.String())
	}
}

func TestItemLauncherRefusesPR(t *testing.T) {
	f := newLauncherFixture(t)
	spec := residentFieldSpec()
	spec.PR = 7
	if _, err := f.launcher(t).Launch(context.Background(), spec, fuID); err == nil || !strings.Contains(err.Error(), "starts no follow-up") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions", n)
	}
}

func TestTickHasAFollowUpLauncher(t *testing.T) {
	f := newLabelFixture(t)
	d, _ := f.daemon(t)
	f.open(t, d)
	if d.tick.FollowUp == nil {
		t.Fatal("the daemon has no follow-up launcher")
	}
}

// A launch that fails is asked again, not a cycle failed for ever.
func TestOrchestratorFollowUpFailedLaunchIsBusy(t *testing.T) {
	f, l, req := followUpFixture(t)
	req.Spec.Recipe = "no-such-recipe"
	wantFollowUpBusy(t, f, l, req, "no-such-recipe")
}

// landOnFixture has the daemon read pull requests for landing from f's own hosts.
func landOnFixture(d *orchestratorDaemon, f *labelFixture) {
	reads := newOrchestratorTriage(d)
	reads.open = func(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
		return f.service.hosts[repo], nil, nil
	}
	d.tick.Land = orchestratorLandSeams(d, reads)
}
