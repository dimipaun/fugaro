package runner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
)

// earlyNamesRun is a first run that could take a request for "lib".
func earlyNamesRun(t *testing.T) *run {
	t.Helper()
	r := publishRun(t)
	r.cfg, r.baseSHA, r.startSHA = &config.Config{}, "base", "start"
	r.wf.Publications[0].PublishAt = config.PublishOnRequest
	r.wf.Publications[0].Secrets[0].File = false
	return r
}

func TestEarlyPublishNames(t *testing.T) {
	off := false
	for name, tc := range map[string]struct {
		change func(r *run)
		want   []string
	}{
		"on request":       {func(*run) {}, []string{"lib"}},
		"at ready":         {func(r *run) { r.wf.Publications[0].PublishAt = config.PublishReady }, nil},
		"not asked for":    {func(r *run) { r.spec.Publish = nil }, nil},
		"a file secret":    {func(r *run) { r.wf.Publications[0].Secrets[0].File = true }, nil},
		"a follow-up":      {func(r *run) { r.follow = &followState{} }, nil},
		"no checkpoints":   {func(r *run) { r.cfg.Git.PR.Checkpoints = &off }, nil},
		"no early draft":   {func(r *run) { r.cfg.Git.PR.EarlyDraft = &off }, nil},
		"every other name": {func(r *run) { r.wf.Publications[0].Names = []string{"lib", "lib-extra"} }, []string{"lib", "lib-extra"}},
	} {
		r := earlyNamesRun(t)
		tc.change(r)
		if got := r.earlyPublishNames(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: names = %v, want %v", name, got, tc.want)
		}
	}
}

func TestEarlyPublishUnfencedTakesNone(t *testing.T) {
	prev := IsolationOff
	IsolationOff = false
	defer func() { IsolationOff = prev }()
	r := earlyNamesRun(t)
	r.d.Local = false
	if got := r.earlyPublishNames(); got != nil {
		t.Errorf("an unfenced run takes requests for %v", got)
	}
	r.gwAgent = &agent.Gateway{}
	if got := r.earlyPublishNames(); !slices.Equal(got, []string{"lib"}) {
		t.Errorf("a fenced run takes requests for %v", got)
	}
	r.mixedStages = map[string]string{"review": "team-a"}
	if got := r.earlyPublishNames(); got != nil {
		t.Errorf("a run with one unfenced stage takes requests for %v", got)
	}
}

// TestPublishClearsAStaleReason: the final commit gives the version already
// recorded, so the reason about a commit between the two goes.
func TestPublishClearsAStaleReason(t *testing.T) {
	r, early := earlyRun(t, "2.0.0")
	r.rec.Publications[0].Reason = "commit abc was not published: the build command exited 1"
	r.publish(context.Background())
	if p := onlyPublication(t, r); p != early {
		t.Errorf("publication = %+v, want %+v", p, early)
	}
}

// TestEarlyPublishSecretBuildWaitsForALazyWarm: a warm holds lazyMu while it
// saves a cache, and no secret may be written under a cached path meanwhile.
func TestEarlyPublishSecretBuildWaitsForALazyWarm(t *testing.T) {
	r := earlyNamesRun(t)
	r.lazyMu.Lock()
	r.startEarlyPublish(r.wf.Publications[0], "abc")
	r.lazyMu.Unlock()
	if r.early.build != nil || r.secretBuild || len(r.early.taken) != 0 {
		t.Errorf("a build with a secret started beside a cache save: %+v", r.early)
	}

	f := newLazyFix(t, warmEntry1())
	f.bootstrap()
	f.r.secretBuild = true
	f.r.lazyRestore(context.Background(), []string{"app-a"})
	if f.warms != 0 || len(f.saved) != 0 {
		t.Errorf("a warm saved a cache after a build that held a secret: %v", f.saved)
	}
}

func TestClearStateDirRemovesPublishRequest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, publishRequestFile)
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := clearStateDir(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("an earlier run's request was kept: %v", err)
	}
}
