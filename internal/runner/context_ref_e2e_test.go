package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestContextRefEndToEndCloneAtPinnedCommit drives cloneContextRepos, the
// product path, with a credentials service of the GitHub kind answering the
// context mint and github.com rewritten to a local remote. The entry pins the
// commit the branch had; the branch has moved on since, and the checkout must
// be at the pin with the pull request body naming it.
func TestContextRefEndToEndCloneAtPinnedCommit(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	r, work, _ := contextTestRun(t)
	remote := testutil.NewRemote(t, map[string]string{"a.txt": "one"})
	pinned := testutil.Git(t, remote, "rev-parse", "--verify", "main^{commit}")
	seed := t.TempDir()
	testutil.Git(t, seed, "clone", "--quiet", remote, "w")
	w := filepath.Join(seed, "w")
	testutil.WriteFiles(t, w, map[string]string{"a.txt": "two"})
	testutil.Git(t, w, "commit", "--quiet", "-am", "move")
	testutil.Git(t, w, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	tip := testutil.Git(t, remote, "rev-parse", "--verify", "main^{commit}")
	if tip == pinned {
		t.Fatal("the fixture's branch did not move")
	}

	svc := newGitServiceFake(t, now)
	answer, err := json.Marshal(map[string]any{"tokens": []github.ContextToken{{
		Token: "context-read-token", ExpiresAt: now.Add(time.Hour), Repositories: []string{"acme/lib"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	svc.body = string(answer)
	cfg := filepath.Join(t.TempDir(), "gitconfig")
	rewrite := "[url \"" + remote + "\"]\n\tinsteadOf = https://github.com/acme/lib.git\n"
	if err := os.WriteFile(cfg, []byte(rewrite), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", cfg)
	r2 := gitServiceRun(t, svc, gitMetadataFake(t, gitServiceIDToken), gitRunIdentity(t), func(g *run) {
		g.d.WorkDir, g.d.Log, g.d.Now = work, r.d.Log, func() time.Time { return now }
		g.providerKind = gitprov.KindGitHub
		g.spec = &task.Spec{Version: 1, Repo: "acme/app", Ref: "main", ContextRepos: []string{"acme/lib@" + pinned}}
	})
	if err := r2.cloneContextRepos(context.Background()); err != nil {
		t.Fatalf("cloning the pinned context repository: %v", err)
	}
	dir := ContextRepoDir(work, "acme/lib")
	if head := testutil.Git(t, dir, "rev-parse", "HEAD"); head != pinned {
		t.Errorf("the checkout is at %s, want the pinned %s (the branch tip is %s)", head, pinned, tip)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(got) != "one" {
		t.Errorf("the checkout holds %q (%v), want the pinned commit's file", got, err)
	}
	if footer := r2.contextFooter(); !strings.Contains(footer, "Context: acme/lib@"+pinned) {
		t.Errorf("the pull request body names %q, want the pinned commit", footer)
	}
}
