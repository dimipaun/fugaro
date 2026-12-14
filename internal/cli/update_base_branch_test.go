package cli

//fugaro:labels update

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// masterOnlyCheckout is a clone of an origin that has a master branch and no
// main, holding a fugaro.yaml for project aurora.
func masterOnlyCheckout(t *testing.T) string {
	t.Helper()
	testutil.IsolateGit(t)
	root := t.TempDir()
	bare := filepath.Join(root, "origin.git")
	testutil.Git(t, root, "init", "-q", "--bare", "-b", "master", bare)
	dir := filepath.Join(root, "app")
	testutil.Git(t, root, "clone", "-q", bare, dir)
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: aurora\n"})
	testutil.Git(t, dir, "add", "-A")
	testutil.Git(t, dir, "commit", "-q", "-m", "seed")
	testutil.Git(t, dir, "push", "-q", "origin", "HEAD:refs/heads/master")
	return dir
}

func originCheckWarning(t *testing.T, lc *localcfg.Config) string {
	t.Helper()
	ctx := context.Background()
	dir := masterOnlyCheckout(t)
	rf := resolvedFile{Cfg: &config.Config{}, Res: &config.Resolution{}}
	rf.Cfg.Git.BaseBranch = config.DefaultBaseBranch
	return baseProjectWarning(ctx, dir, originCheckBase(ctx, lc, "acme/app", rf), "aurora")
}

func TestUpdateOriginCheckUsesTheProjectBaseBranch(t *testing.T) {
	lc := &localcfg.Config{BaseBranch: "master"}
	if got := originCheckWarning(t, lc); got != "" {
		t.Fatalf("warning = %q, want none", got)
	}
}

func TestUpdateOriginCheckUsesTheRepoBaseBranch(t *testing.T) {
	lc := &localcfg.Config{Repos: map[string]localcfg.Repo{"acme/app": {BaseBranch: "master"}}}
	if got := originCheckWarning(t, lc); got != "" {
		t.Fatalf("warning = %q, want none", got)
	}
}
