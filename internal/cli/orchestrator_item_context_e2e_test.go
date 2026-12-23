package cli

//fugaro:labels orchestrator

import (
	"context"
	"slices"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestItemContextEndToEnd: the daemon's own tick, reading the upstream's record
// from the runs bucket, unlocks B while A's pull request is still in review and
// launches it with A's commit and publication, both stored on the intent.
func TestItemContextEndToEnd(t *testing.T) {
	f := newLabelFixture(t)
	repoConfigWithPublications(t)
	ctx := context.Background()

	head := strings.Repeat("a", 40)
	slug, err := task.Slug("github", "acme/lib")
	if err != nil {
		t.Fatal(err)
	}
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	up := runstore.Open(b, slug, upstreamRun)
	if err := up.CreateTask(ctx, &task.Spec{RunID: upstreamRun}); err != nil {
		t.Fatal(err)
	}
	if err := up.CreateRecord(ctx, &runstore.Record{
		Version: 1, RunID: upstreamRun, Repo: "acme/lib", Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR: &runstore.PRRef{Number: 3, URL: "https://github.com/acme/lib/pull/3"}, PushedHead: head,
		Publications: []runstore.Publication{{Name: "api", Version: "1.2.0", Status: runstore.PublicationPublished}},
	}); err != nil {
		t.Fatal(err)
	}

	s, _ := publicationState(orchestrator.PhaseReview)
	s.AgentID = orchestratorTestID
	f.seed(t, s)

	d, out := f.daemon(t)
	d.env.lc.Repos["acme/lib"] = localcfg.Repo{Provider: "github"}
	f.open(t, d)
	f.step(t, d)

	next := planNodeRead(t, f.db, orchestratorPath(t, orchestrator.StateNode))
	w, ok := next.Item("b")
	if !ok || w.RunID == "" || len(next.Intents) != 1 {
		t.Fatalf("b was not launched at a's review: %+v\n%s", w, out.String())
	}
	pin := []string{"acme/lib@" + head}
	input := task.PublicationInput{Name: "api", Version: "1.2.0", Run: upstreamRun}
	it := next.Intents[0]
	if !slices.Equal(it.Context, pin) || len(it.PublicationInputs) != 1 || it.PublicationInputs[0] != (orchestrator.PublicationInput{Name: input.Name, Version: input.Version, Run: input.Run}) {
		t.Fatalf("the intent stores %v and %+v", it.Context, it.PublicationInputs)
	}
	ts := readSpec(t, f.cloudFixture, w.RunID)
	if !slices.Equal(ts.ContextRepos, pin) || !slices.Equal(ts.PublicationInputs, []task.PublicationInput{input}) {
		t.Fatalf("the task carries %v and %+v", ts.ContextRepos, ts.PublicationInputs)
	}
}
