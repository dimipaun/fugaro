package cli

//fugaro:labels run

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"gocloud.dev/blob"
)

// contextRefRemoteFixture points the launcher's ref reads at one local remote
// and returns it with its seed tree for moving the branch.
func contextRefRemoteFixture(t *testing.T) (remote string) {
	t.Helper()
	testutil.IsolateGit(t)
	remote = testutil.NewRemote(t, map[string]string{"a.txt": "one"})
	old := contextRefRemote
	contextRefRemote = func(string, string) (string, error) { return remote, nil }
	t.Cleanup(func() { contextRefRemote = old })
	return remote
}

func remoteSHA(t *testing.T, remote, ref string) string {
	t.Helper()
	return testutil.Git(t, remote, "rev-parse", "--verify", ref+"^{commit}")
}

func contextRefFixture(t *testing.T) *launchBudgetFixture {
	f := contextLaunchFixture(t)
	publishAllowOnly(t, f, "github/acme/*")
	return f
}

// TestRunContextRefResolvesBranchAndTag: a branch resolves to its tip and an
// annotated tag to the commit it peels to; the task stores owner/name@<sha>
// and prints "ref -> sha", while the claim names the repository alone.
func TestRunContextRefResolvesBranchAndTag(t *testing.T) {
	remote := contextRefRemoteFixture(t)
	testutil.Git(t, remote, "tag", "-a", "-m", "v1", "v1", "main")
	want := remoteSHA(t, remote, "main")
	for _, ref := range []string{"main", "v1"} {
		f := contextRefFixture(t)
		_, errOut, err := contextRun(t, f, "Acme/Lib@"+ref)
		if err != nil {
			t.Fatalf("@%s: %v", ref, err)
		}
		spec := readSpec(t, f.cloudFixture, budgetRun)
		if len(spec.ContextRepos) != 1 || spec.ContextRepos[0] != "acme/lib@"+want {
			t.Fatalf("@%s: the stored task names %v, want [acme/lib@%s]", ref, spec.ContextRepos, want)
		}
		if !strings.Contains(errOut, `"`+ref+`" -> `+want) {
			t.Errorf("@%s: no %q line in %q", ref, ref+" -> "+want, errOut)
		}
		// The request carries no context list: the service reads it off the
		// task of the run the request names, so that run is the pin.
		if req := f.route.oneLaunch(t); req.Run != budgetRun {
			t.Fatalf("@%s: the request names run %q, want the run whose task names the pinned repository (%s)", ref, req.Run, budgetRun)
		}
	}
}

// TestRunContextRefRefusals: a name that is both a branch and a tag, a name
// that is neither, a commit, an abbreviated commit and text git would not take
// as a ref are all refused before anything is written.
func TestRunContextRefRefusals(t *testing.T) {
	remote := contextRefRemoteFixture(t)
	tip := remoteSHA(t, remote, "main")
	testutil.Git(t, remote, "branch", "both", "main")
	testutil.Git(t, remote, "tag", "both", "main")
	for ref, want := range map[string]string{
		"both":  "both a branch and a tag",
		"nope":  "no branch or tag named nope",
		tip:     "names a commit",
		tip[:8]: "no branch or tag named",
		"-main": "not a branch or tag name",
		"ma*":   "not a branch or tag name",
		"a..b":  "not a branch or tag name",
		"":      "names no branch or tag",
	} {
		f := contextRefFixture(t)
		wantRefused(t, f.cloudFixture, want,
			"run", "--repo", "acme/app", "--run-id", budgetRun, "--context", "acme/lib@"+ref, "Add a feature")
	}
	// The same repository named bare and pinned is one repository twice.
	f := contextRefFixture(t)
	wantRefused(t, f.cloudFixture, "named twice",
		"run", "--repo", "acme/app", "--run-id", budgetRun, "--context", "acme/lib", "--context", "acme/lib@main", "Add a feature")
}

// TestRunContextRefMovedBranchIsADifferentTask: a repeated --run-id after the
// branch moved resolves a new commit and is refused, not silently relaunched
// on the stored one.
func TestRunContextRefMovedBranchIsADifferentTask(t *testing.T) {
	remote := contextRefRemoteFixture(t)
	f := contextRefFixture(t)
	if _, _, err := contextRun(t, f, "acme/lib@main"); err != nil {
		t.Fatal(err)
	}
	seed := t.TempDir()
	testutil.Git(t, seed, "clone", "--quiet", remote, "w")
	w := seed + "/w"
	testutil.WriteFiles(t, w, map[string]string{"a.txt": "two"})
	testutil.Git(t, w, "commit", "--quiet", "-am", "move")
	testutil.Git(t, w, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	_, _, err := contextRun(t, f, "acme/lib@main")
	if err == nil || !strings.Contains(err.Error(), "different task") {
		t.Fatalf("a repeated run id after the branch moved = %v, want a different-task refusal", err)
	}
}

// TestRunContextRefRetryReplaysTheStoredCommit: --retry of a stored pinned task
// accepts the @ entry, launches it as stored, and the claim carries the name.
func TestRunContextRefRetryReplaysTheStoredCommit(t *testing.T) {
	f := contextRefFixture(t)
	const id = "20260927-100000-abcd"
	sha := strings.Repeat("ab", 20)
	b, _ := blob.OpenBucket(context.Background(), f.bucket)
	err := runstore.Open(b, appSlug, id).CreateTask(context.Background(), &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main",
		Workflow: "web", Task: "x", ContextRepos: []string{"acme/lib@" + sha}})
	b.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "run", "--retry", id); err != nil {
		t.Fatal(err)
	}
	if spec := readSpec(t, f.cloudFixture, id); spec.ContextRepos[0] != "acme/lib@"+sha {
		t.Fatalf("the stored task names %v", spec.ContextRepos)
	}
	if req := f.route.oneLaunch(t); req.Run != id {
		t.Fatalf("the request names run %q, want the retried run (%s)", req.Run, id)
	}
}

// TestRunContextRefAttemptsShareOnePin: every attempt of one launch stores the
// commit the first resolution pinned, even when the branch moves between them,
// and the ref is resolved and printed once.
func TestRunContextRefAttemptsShareOnePin(t *testing.T) {
	remote := contextRefRemoteFixture(t)
	first := remoteSHA(t, remote, "main")
	calls := 0
	real := contextRefResolve
	contextRefResolve = func(ctx context.Context, kind, repo, ref string, rd contextRead) (string, error) {
		calls++
		if calls > 1 {
			return strings.Repeat("c", 40), nil // the branch moved
		}
		return real(ctx, kind, repo, ref, rd)
	}
	t.Cleanup(func() { contextRefResolve = real })
	f := contextRefFixture(t)
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--attempts", "2", "--context", "acme/lib@main", "Add a feature")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || strings.Count(errOut, "-> "+first) != 1 {
		t.Fatalf("the ref was resolved %d times and printed %d times, want once each", calls, strings.Count(errOut, "-> "+first))
	}
	n := 0
	for _, ask := range f.route.launches() {
		n++
		if spec := readSpec(t, f.cloudFixture, ask.Run); len(spec.ContextRepos) != 1 || spec.ContextRepos[0] != "acme/lib@"+first {
			t.Errorf("%s stores %v, want acme/lib@%s", ask.Run, spec.ContextRepos, first)
		}
	}
	if n != 2 {
		t.Fatalf("%d attempts stored a task, want 2", n)
	}
}

// TestRunContextRefRefusesAResolvedNonCommit: whatever the resolver answers, a
// value that is not a 40-hex commit (a 64-hex object id, a short one) is never
// stored.
func TestRunContextRefRefusesAResolvedNonCommit(t *testing.T) {
	real := contextRefResolve
	t.Cleanup(func() { contextRefResolve = real })
	for _, sha := range []string{strings.Repeat("a", 64), "abc1234"} {
		contextRefResolve = func(context.Context, string, string, string, contextRead) (string, error) { return sha, nil }
		if _, err := pinContextRefs(context.Background(), "github", []string{"acme/lib@main"}, contextRead{}, func(string) {}); err == nil {
			t.Errorf("a resolved %q was pinned", sha)
		}
	}
}
