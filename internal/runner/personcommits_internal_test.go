package runner

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestCarriedPersonCommitsNamesTheLost: a rewrite that drops one of a person's
// commits and keeps another says which is which, and is not pushed; the kept
// one's new name goes on the record beside the old. A match that cannot be made
// refuses the push too, and the list stands.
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
	kept, lost, _, err := g.r.carriedPersonCommits(t.Context(), head)
	if err != nil || !slices.Equal(kept, []string{head}) || !slices.Equal(lost, []string{dropped}) {
		t.Fatalf("kept %q, lost %q, err %v; want %s and %s", kept, lost, err, head, dropped)
	}

	g.r.rec.FollowUp = &runstore.FollowUp{PersonCommits: slices.Clone(list)}
	refused := func(says string) {
		t.Helper()
		err := g.r.push(t.Context(), head, func() error { t.Error("pushed"); return nil })
		if !errors.Is(err, errUndone) || !strings.Contains(err.Error(), says) || !slices.Equal(g.r.rec.FollowUp.PersonCommits, list) {
			t.Fatalf("err = %v, recorded %q; want %q and the list as it was", err, g.r.rec.FollowUp.PersonCommits, says)
		}
	}
	refused(shortSHA(dropped))

	read := sessionGit
	t.Cleanup(func() { sessionGit = read })
	sessionGit = func(context.Context, *gitops.Repo, ...string) (string, error) { return "", errors.New("no git") }
	undone = func(*gitops.Repo, context.Context, []string, string, string, string) ([]gitops.UndoneChange, error) {
		return nil, nil
	}
	t.Cleanup(func() { undone = (*gitops.Repo).UndoneSince })
	refused("could not be checked, so nothing was pushed: matching the commits people made: no git")

	g.r.recordCarried(kept, false)
	if fu := g.r.rec.FollowUp; !slices.Equal(fu.PersonCommits, []string{dropped, start, head}) || !slices.Equal(g.r.follow.personCommits, list) {
		t.Fatalf("recorded %q, in memory %q", fu.PersonCommits, g.r.follow.personCommits)
	}
	g.r.recordCarried(kept, true)
	if fu := g.r.rec.FollowUp; fu.PersonCommits != nil || !fu.PersonCommitsUnsure {
		t.Fatalf("after a commit dropped as asked: %q, unsure %v", fu.PersonCommits, fu.PersonCommitsUnsure)
	}
}

// TestHeadLeftIsUnsureWhenALandedHeadIsGone: a push that landed and is no longer
// on the branch leaves its commits unexplained, also when the branch is back
// where the run started; one that was only cut may never have been there.
func TestHeadLeftIsUnsureWhenALandedHeadIsGone(t *testing.T) {
	g := newRORig(t)
	gone := strings.Repeat("a", 40)
	for name, rec := range map[string]*runstore.Record{
		"landed": {PushedHead: gone},
		"cut":    {CutHead: gone},
	} {
		rec.FollowUp = &runstore.FollowUp{StartSHA: g.start}
		head, sure, err := g.r.headLeft(t.Context(), rec, g.start)
		if err != nil || head != g.start || sure != (name == "cut") {
			t.Errorf("%s: headLeft = %q, sure %v, %v", name, head, sure, err)
		}
	}
}
