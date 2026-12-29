package runner

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestCarriedPersonCommitsNamesTheLost: a rewrite that drops one of a person's
// commits and keeps another says which is which, and the push goes out with
// the kept one's new name on the record. A match that cannot be made leaves no
// list there, so the next run counts what it cannot explain as a person's.
func TestCarriedPersonCommitsNamesTheLost(t *testing.T) {
	g := newRORig(t)
	g.commit(t, map[string]string{"dropped.txt": "x\n"})
	testutil.Git(t, g.dir, "commit", "--quiet", "--amend", "-m", "dropped")
	dropped := testutil.Git(t, g.dir, "rev-parse", "HEAD")
	g.commit(t, map[string]string{"kept.txt": "x\n"})
	testutil.Git(t, g.dir, "commit", "--quiet", "--amend", "-m", "kept")
	start := testutil.Git(t, g.dir, "rev-parse", "HEAD")
	testutil.Git(t, g.dir, "rebase", "--quiet", "--onto", g.start, dropped)
	head := testutil.Git(t, g.dir, "rev-parse", "HEAD")

	list := []string{dropped, start}
	g.r.follow = &followState{startSHA: start, baseSHA: g.start, personCommits: list}
	kept, lost, err := g.r.carriedPersonCommits(t.Context(), head)
	if err != nil || !slices.Equal(kept, []string{head}) || !slices.Equal(lost, []string{dropped}) {
		t.Fatalf("kept %q, lost %q, err %v; want %s and %s", kept, lost, err, head, dropped)
	}

	g.r.rec.FollowUp = &runstore.FollowUp{PersonCommits: slices.Clone(list)}
	if err := g.r.push(t.Context(), head, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if fu := g.r.rec.FollowUp; !slices.Equal(fu.PersonCommits, []string{dropped, start, head}) || !slices.Equal(g.r.follow.personCommits, list) {
		t.Fatalf("recorded %q, in memory %q", fu.PersonCommits, g.r.follow.personCommits)
	}

	read := sessionGit
	t.Cleanup(func() { sessionGit = read })
	sessionGit = func(context.Context, *gitops.Repo, ...string) (string, error) { return "", errors.New("no git") }
	if err := g.r.push(t.Context(), head, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if fu := g.r.rec.FollowUp; fu.PersonCommits != nil || !fu.PersonCommitsUnsure {
		t.Fatalf("after a match that failed: %q, unsure %v", fu.PersonCommits, fu.PersonCommitsUnsure)
	}
}
