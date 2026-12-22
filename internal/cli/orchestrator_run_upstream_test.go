package cli

//fugaro:labels orchestrator

import (
	"context"
	"io"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestUpstreamRecordNewestOnPR(t *testing.T) {
	ctx := context.Background()
	b := memblob.OpenBucket(nil)
	t.Cleanup(func() { b.Close() })
	slug, err := task.Slug("github", "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	put := func(id string, pr int, status runstore.Status, outcome runstore.Outcome) {
		t.Helper()
		s := runstore.Open(b, slug, id)
		if err := s.CreateTask(ctx, &task.Spec{RunID: id}); err != nil {
			t.Fatal(err)
		}
		if err := s.CreateRecord(ctx, &runstore.Record{RunID: id, Repo: "owner/repo", Status: status, Outcome: outcome, PR: &runstore.PRRef{Number: pr}}); err != nil {
			t.Fatal(err)
		}
		if err := runstore.PutPRIndex(ctx, b, runstore.PRIndexEntry{RunID: id, Slug: slug, PR: pr, Kind: runstore.PRIndexFollowed, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	const own, follow, draft, running, other = "20261107-090000-aaaa", "20261107-100000-bbbb", "20261107-110000-cccc", "20261107-120000-dddd", "20261107-130000-eeee"
	put(own, 7, runstore.StatusSucceeded, runstore.OutcomeReady)
	put(follow, 7, runstore.StatusSucceeded, runstore.OutcomeReady)
	put(draft, 7, runstore.StatusSucceeded, runstore.OutcomeDraft)
	put(running, 7, runstore.StatusRunning, runstore.OutcomeReady)
	put(other, 8, runstore.StatusSucceeded, runstore.OutcomeReady)
	env := func(provider string) *cloudEnv {
		return &cloudEnv{lc: &localcfg.Config{Repos: map[string]localcfg.Repo{"owner/repo": {Provider: provider}, "owner/else": {Provider: provider}}}}
	}
	v := &orchestratorRunView{bucket: b, env: env("github"), warn: io.Discard}

	rec, err := v.upstreamRecord(ctx, "Owner/Repo", []string{own, "20261107-140000-ffff"})
	if err != nil || rec == nil || rec.RunID != follow {
		t.Fatalf("upstreamRecord answered %+v, %v, want the run %s", rec, err, follow)
	}
	for name, ids := range map[string][]string{"no run": nil, "another repository": {own}} {
		repo := "owner/repo"
		if name == "another repository" {
			repo = "owner/else"
		}
		if rec, err := v.upstreamRecord(ctx, repo, ids); rec != nil || err != nil {
			t.Errorf("%s: %+v, %v, want nothing", name, rec, err)
		}
	}
	// The same owner/name on another provider is another repository.
	v.env = env("bitbucket")
	if rec, err := v.upstreamRecord(ctx, "owner/repo", []string{own}); rec != nil || err != nil {
		t.Errorf("another provider: %+v, %v, want nothing", rec, err)
	}
}
