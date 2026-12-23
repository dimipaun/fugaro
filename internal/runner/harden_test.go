package runner

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The runner's commit hooks sit where the agent can write them: what it adds
// or changes there is gone before the runner commits.
func TestRunnersCommitHooksAreRewrittenAtEachCommit(t *testing.T) {
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "--quiet")
	repo, err := gitops.Open(dir, gitops.IdentityEnv())
	if err != nil {
		t.Fatal(err)
	}
	r := &run{d: Deps{Log: slog.New(slog.DiscardHandler)}, repo: repo, cfg: &config.Config{}, rec: &runstore.Record{}}
	if err := r.writeStampHooks(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.removeStampHooks)
	mark := filepath.Join(t.TempDir(), "ran")
	for _, name := range []string{"pre-commit", "prepare-commit-msg"} {
		if err := os.WriteFile(filepath.Join(r.runnerHooks, name), []byte("#!/bin/sh\ntouch '"+mark+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.CommitEmpty(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("a planted hook ran under the runner's commit")
	}
}

// The replay's git runs no hook of the checkout.
func TestHardenedReplayGitRunsNoIndexHook(t *testing.T) {
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "--quiet")
	repo, err := gitops.Open(dir, gitops.IdentityEnv())
	if err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(t.TempDir(), "ran")
	testutil.WriteFiles(t, dir, map[string]string{".git/hooks/post-index-change": "#!/bin/sh\ntouch '" + mark + "'\n", "f": "f\n"})
	if err := os.Chmod(filepath.Join(dir, ".git", "hooks", "post-index-change"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gitops.Harden())
	if _, err := replayGit(context.Background(), repo, nil, "add", "-A"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the planted hook ran")
	}
}
