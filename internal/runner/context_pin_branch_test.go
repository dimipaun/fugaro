package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestContextPinOnFeatureBranch: an `@item:` pin is a commit of the upstream's
// pull-request branch, so it must check out though the default branch never
// held it.
func TestContextPinOnFeatureBranch(t *testing.T) {
	r, work, _ := contextTestRun(t)
	remote := testutil.NewRemote(t, map[string]string{"a.txt": "one"})
	w := filepath.Join(t.TempDir(), "w")
	testutil.Git(t, filepath.Dir(w), "clone", "--quiet", remote, "w")
	testutil.WriteFiles(t, w, map[string]string{"a.txt": "two"})
	testutil.Git(t, w, "commit", "--quiet", "-am", "feature")
	testutil.Git(t, w, "push", "--quiet", "origin", "HEAD:refs/heads/feature")
	pinned := testutil.Git(t, w, "rev-parse", "HEAD")

	if err := r.cloneContexts(context.Background(), []contextClone{{repo: contextRepoFixture, sha: pinned, url: remote}}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(ContextRepoDir(work, contextRepoFixture), "a.txt")); err != nil || string(got) != "two" {
		t.Fatalf("the checkout holds %q (%v), want the feature branch's file", got, err)
	}
}
