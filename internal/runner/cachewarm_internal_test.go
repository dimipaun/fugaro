package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// warmRunFixture is a run with one due cache entry, in a real git checkout,
// whose warm is recorded rather than run.
func warmRunFixture(t *testing.T) (*run, *[]procgroup.Cmd) {
	t.Helper()
	work := t.TempDir()
	testutil.Git(t, work, "init", "-q")
	testutil.Git(t, work, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "init")
	e := config.CacheEntry{Key: []string{"README.md"}, Paths: []string{"x"}, Warm: "make deps"}
	wf := config.Workflow{}
	wf.Timeouts.Verify.Duration = 1000000000
	wf.Timeouts.Total.Duration = 600000000000
	r := &run{
		d: Deps{
			WorkDir: work, Log: NewLogger(io.Discard), Bucket: blobx.Wrap(memblob.OpenBucket(nil)),
			Env: []string{"HOME=" + work},
		},
		wf:   wf,
		repo: &gitops.Repo{Dir: work},
		env: []string{
			"PATH=/usr/bin:/bin",
			"HOME=" + work,
			"FUGARO_STATE_DIR=/state",
			"FUGARO_BUDGET_TOKEN=budget-secret",
			"FUGARO_PROVIDER_KEY_OPENROUTER=provider-secret",
			"ANTHROPIC_API_KEY=model-secret",
			"GITHUB_TOKEN=job-token",
			"GH_TOKEN=gh-token",
			"DEPLOY_KEY=the-workflows-secret",
		},
		caches: []cacheSlot{{entry: e, startKey: "k", missed: true}},
	}
	var calls []procgroup.Cmd
	warmRun = func(_ context.Context, c procgroup.Cmd) (int, error) {
		calls = append(calls, c)
		return 1, nil
	}
	t.Cleanup(func() { warmRun = procgroup.Run })
	return r, &calls
}

// TestWarmRunsWithTheJobNetwork: the warm runs in the checkout under miseFence
// (the job's network, so a first run can download) and with an environment
// that carries no FUGARO_ variable, no model key and no git token, but keeps
// the workflow's secrets.
//
// Mutation (run, restore): hand warmRun r.childFence() instead of
// r.miseFence() and the fence assertion fails; hand it r.env instead of
// provisionEnv(r.env, "") and the credential assertions fail.
func TestWarmRunsWithTheJobNetwork(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r, calls := warmRunFixture(t)
	r.warmCaches(context.Background())
	if len(*calls) != 1 {
		t.Fatalf("%d warm calls, want 1", len(*calls))
	}
	c := (*calls)[0]
	if !slices.Equal(c.Fence, r.miseFence()) || len(c.Fence) == 0 {
		t.Errorf("fence = %v, want miseFence() %v", c.Fence, r.miseFence())
	}
	if slices.Equal(c.Fence, r.childFence()) {
		t.Error("the warm runs under the fence that cuts the network")
	}
	if c.Dir != r.d.WorkDir || c.Name != "sh" || !slices.Equal(c.Args, []string{"-c", "make deps"}) {
		t.Errorf("cmd = %+v, want sh -c in the checkout", c)
	}
	env := map[string]string{}
	for _, kv := range c.Env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for k := range env {
		if strings.HasPrefix(k, "FUGARO_") {
			t.Errorf("the warm sees %s", k)
		}
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "GITHUB_TOKEN", "GH_TOKEN"} {
		if _, ok := env[k]; ok {
			t.Errorf("the warm sees %s", k)
		}
	}
	if env["DEPLOY_KEY"] != "the-workflows-secret" || env["PATH"] == "" {
		t.Errorf("the warm lost the workflow's secret or PATH: %v", env)
	}
}

// TestWarmOnlyInCodingRuns: every kind of run but a coding one skips its warm;
// the plain run proves the fixture would run it.
//
// Mutation (run, restore): drop one flag from codingRun (say !r.rebase); that
// row runs the warm and this test fails.
func TestWarmOnlyInCodingRuns(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*run)
		runs bool
	}{
		{"coding", func(*run) {}, true},
		{"review", func(r *run) { r.review = true }, false},
		{"artifact", func(r *run) { r.artifact = true }, false},
		{"evaluate", func(r *run) { r.evaluate = true }, false},
		{"diagnose", func(r *run) { r.diagnose = true }, false},
		{"rebase", func(r *run) { r.rebase = true }, false},
		{"commit-reports", func(r *run) { r.commitReports = true }, false},
		{"digest", func(r *run) { r.digest = true }, false},
		{"replay", func(r *run) { r.replay = "l1" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, calls := warmRunFixture(t)
			tc.set(r)
			r.warmCaches(context.Background())
			if got := len(*calls) == 1; got != tc.runs {
				t.Fatalf("warm calls = %d, want it to run: %v", len(*calls), tc.runs)
			}
		})
	}
}

// TestWarmSkipsAnEntryThatWasNotAMiss: an entry whose start key was not read,
// or whose exact key did not miss, runs no warm.
func TestWarmSkipsAnEntryThatWasNotAMiss(t *testing.T) {
	r, calls := warmRunFixture(t)
	r.caches[0].missed = false
	r.warmCaches(context.Background())
	r.caches[0].missed, r.caches[0].startKey = true, ""
	r.warmCaches(context.Background())
	if len(*calls) != 0 {
		t.Fatalf("%d warm calls for an entry that was not a miss", len(*calls))
	}
	if _, err := os.Stat(filepath.Join(r.d.WorkDir, ".git")); err != nil {
		t.Fatal(err)
	}
}

// TestWarmSkippedWhenAlreadyCancelled: a run cancelled before its warm starts
// runs none.
//
// Mutation (run, restore): drop the ctx.Err check at the head of warmCaches;
// the warm runs and this test fails.
func TestWarmSkippedWhenAlreadyCancelled(t *testing.T) {
	r, calls := warmRunFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.warmCaches(ctx)
	r.markCancelled()
	r.warmCaches(context.Background())
	if len(*calls) != 0 {
		t.Fatalf("%d warm calls after a cancel", len(*calls))
	}
}
