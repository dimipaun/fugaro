package runner

import (
	"context"
	"io"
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

// Nor do the session and shadow gits, one of which fetches.
func TestHardenedSessionAndShadowGitRunNoHook(t *testing.T) {
	testutil.IsolateGit(t)
	origin, dir := t.TempDir(), t.TempDir()
	testutil.Git(t, origin, "init", "--quiet", "--bare")
	testutil.Git(t, dir, "init", "--quiet")
	testutil.Git(t, dir, "commit", "--quiet", "--allow-empty", "-m", "a")
	testutil.Git(t, dir, "remote", "add", "origin", origin)
	testutil.Git(t, dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	repo, err := gitops.Open(dir, gitops.IdentityEnv())
	if err != nil {
		t.Fatal(err)
	}
	mark := filepath.Join(t.TempDir(), "ran")
	testutil.WriteFiles(t, dir, map[string]string{".git/hooks/reference-transaction": "#!/bin/sh\ncat >/dev/null\ntouch '" + mark + "'\n"})
	if err := os.Chmod(filepath.Join(dir, ".git", "hooks", "reference-transaction"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gitops.Harden())
	ctx := context.Background()
	for name, run := range map[string]func() error{
		"session": func() error {
			_, err := sessionGit(ctx, repo, "fetch", "--quiet", "origin", "main:refs/heads/s")
			return err
		},
		"shadow": func() error {
			return gitStream(ctx, repo, io.Discard, "fetch", "--quiet", "origin", "main:refs/heads/w")
		},
	} {
		if err := run(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Fatalf("%s: the planted hook ran", name)
		}
	}
}
