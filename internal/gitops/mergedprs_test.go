package gitops

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestMergedPRs(t *testing.T) {
	repo, _ := setup(t)
	commit := func(msg string) string {
		testutil.Git(t, repo.Dir, "commit", "--quiet", "--allow-empty", "-m", msg)
		return strings.TrimSpace(testutil.Git(t, repo.Dir, "rev-parse", "HEAD"))
	}
	from := commit("before (#1)")
	testutil.Git(t, repo.Dir, "checkout", "--quiet", "-b", "topic")
	commit("a branch's own commit (#99)")
	testutil.Git(t, repo.Dir, "checkout", "--quiet", "-")
	commit("squash (#12)")
	commit("Revert \"old (#3)\" (#13)")
	commit("see (#4) for why")
	testutil.Git(t, repo.Dir, "merge", "--quiet", "--no-ff", "-m", "Merge pull request #7 from o/topic", "topic")
	to := strings.TrimSpace(testutil.Git(t, repo.Dir, "rev-parse", "HEAD"))
	got, err := repo.MergedPRs(ctx, from, to)
	if err != nil || !slices.Equal(got, []int{7, 12, 13}) {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range []string{"HEAD", "--all", strings.Repeat("0", 40)} {
		if _, err := repo.MergedPRs(ctx, bad, to); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}

// TestFetchHistory: a shallow checkout gets the commits an old range needs.
func TestFetchHistory(t *testing.T) {
	testutil.IsolateGit(t)
	remote := testutil.NewRemote(t, map[string]string{"a": "a\n"})
	parent := t.TempDir()
	seed := parent + "/seed"
	testutil.Git(t, parent, "clone", "--quiet", remote, seed)
	from := strings.TrimSpace(testutil.Git(t, seed, "rev-parse", "HEAD"))
	for _, msg := range []string{"one (#1)", "two (#2)"} {
		testutil.Git(t, seed, "commit", "--quiet", "--allow-empty", "-m", msg)
	}
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	to := strings.TrimSpace(testutil.Git(t, seed, "rev-parse", "HEAD"))
	testutil.Git(t, parent, "clone", "--quiet", "--depth", "1", "file://"+remote, "shallow")
	repo, err := Open(parent+"/shallow", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.MergedPRs(ctx, from, to); err == nil {
		t.Fatal("the shallow checkout already holds the range")
	}
	for range 2 { // the second time it is complete
		if err := repo.FetchHistory(ctx, "main"); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := repo.MergedPRs(ctx, from, to); err != nil || !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("got %v, %v", got, err)
	}
}
