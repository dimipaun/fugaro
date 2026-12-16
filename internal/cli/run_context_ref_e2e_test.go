package cli

//fugaro:labels run

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestContextRefEndToEndLauncherPins: the launch resolves a branch on a remote
// to its commit and stores owner/name@<sha>; the branch moving afterwards
// leaves the stored task at that commit. The
// runner half is internal/runner's TestContextRefEndToEndCloneAtPinnedCommit.
func TestContextRefEndToEndLauncherPins(t *testing.T) {
	remote := contextRefRemoteFixture(t)
	pinned := remoteSHA(t, remote, "main")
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
	tip := remoteSHA(t, remote, "main")
	if tip == pinned {
		t.Fatal("the fixture's branch did not move")
	}
	spec := readSpec(t, f.cloudFixture, budgetRun)
	if len(spec.ContextRepos) != 1 || spec.ContextRepos[0] != "acme/lib@"+pinned {
		t.Fatalf("the stored task names %v after the branch moved, want [acme/lib@%s]", spec.ContextRepos, pinned)
	}
	if strings.Contains(spec.ContextRepos[0], tip) {
		t.Fatalf("the stored task names the moved tip %s", tip)
	}
}

// TestContextRefEndToEndDocsSecurityPin: SECURITY.md and the website page both
// say a pinned context checkout's code may be run by the repository's own
// commands, at the path the runner clones it to.
func TestContextRefEndToEndDocsSecurityPin(t *testing.T) {
	for _, path := range []string{"SECURITY.md", "website/content/security.md"} {
		doc := readDoc(t, path)
		for _, want := range []string{
			"A pinned context checkout's code may be run by the repository's own commands.",
			"`../context/<owner>/<name>` (`ContextRepoDir`)",
		} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s no longer says %q", path, want)
			}
		}
	}
}
