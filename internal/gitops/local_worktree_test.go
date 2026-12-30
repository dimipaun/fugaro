package gitops

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// localCommit commits files in the checkout, unpushed, and returns the commit.
func localCommit(t *testing.T, repo *Repo, files map[string]string) string {
	t.Helper()
	testutil.WriteFiles(t, repo.Dir, files)
	testutil.Git(t, repo.Dir, "add", "-A")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "local")
	return testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
}

// headOf is the commit HEAD names, or "" when there is none.
func headOf(repo *Repo) string {
	sha, _ := repo.HeadSHA(ctx)
	return sha
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("%s = %q, %v, want %q", path, got, err, want)
	}
}

func TestLocalWorktree(t *testing.T) {
	repo, _ := setup(t)
	defer Harden()()
	sha := localCommit(t, repo, map[string]string{
		".gitattributes": "a.bin filter=lfs -text\n",
		"a.bin":          "pointer\n",
	})
	// git-lfs's own command, so hardening lets it through.
	testutil.Git(t, repo.Dir, "config", "filter.lfs.process", "git-lfs filter-process")
	testutil.Git(t, repo.Dir, "config", "filter.lfs.required", "true")
	global := filepath.Join(t.TempDir(), "gitconfig") // `git lfs install` writes it outside the repository too
	testutil.Git(t, repo.Dir, "config", "--file", global, "filter.lfs.process", "git-lfs filter-process")
	testutil.Git(t, repo.Dir, "config", "--file", global, "filter.lfs.required", "true")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("PATH", lfsStub(t)+string(filepath.ListSeparator)+os.Getenv("PATH"))
	testutil.Git(t, repo.Dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone")) // a fetch would fail
	dir := filepath.Join(t.TempDir(), "build")

	if err := repo.LocalWorktree(ctx, nil, "abc1234", dir); err == nil {
		t.Fatal("want an error for an abbreviated hash, got none")
	}
	if err := repo.LocalWorktree(ctx, nil, sha, dir); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, dir, "rev-parse", "HEAD"); got != sha {
		t.Fatalf("worktree HEAD = %s, want %s", got, sha)
	}
	if got := testutil.Git(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "HEAD" {
		t.Fatalf("worktree is on branch %s, want a detached HEAD", got)
	}
	wantFile(t, filepath.Join(dir, "a.bin"), "pointer\n")

	for range 2 { // the second finds nothing to remove
		if err := repo.RemoveWorktree(ctx, nil, dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("%s is still there: %v", dir, err)
	}
	if left, _ := filepath.Glob(filepath.Join(repo.Dir, ".git", "worktrees", "*")); len(left) != 0 {
		t.Fatalf("administration left behind: %v", left)
	}
}

// lfsStub is a directory with a git-lfs that always fails.
func lfsStub(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git-lfs"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A git killed inside `worktree add` leaves its entry locked, which prune skips.
func TestLocalWorktreeReplacesLeftover(t *testing.T) {
	repo, _ := setup(t)
	first := localCommit(t, repo, map[string]string{"a.txt": "first\n"})
	second := localCommit(t, repo, map[string]string{"a.txt": "second\n"})
	dir := filepath.Join(t.TempDir(), "build")
	if err := repo.LocalWorktree(ctx, nil, first, dir); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, dir, map[string]string{"stale.txt": "stale\n"})
	testutil.Git(t, repo.Dir, "worktree", "lock", dir)

	if err := repo.LocalWorktree(ctx, nil, second, dir); err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(dir, "a.txt"), "second\n")
	if _, err := os.Stat(filepath.Join(dir, "stale.txt")); !os.IsNotExist(err) {
		t.Fatal("the leftover's file survived")
	}
}

func TestLocalWorktreeLeavesCheckoutAlone(t *testing.T) {
	repo, _ := setup(t)
	sha := localCommit(t, repo, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	localCommit(t, repo, map[string]string{"a.txt": "later\n"})
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "staged\n", "b.txt": "unstaged\n", "new.txt": "new\n"})
	testutil.Git(t, repo.Dir, "add", "a.txt")
	state := func() string {
		return testutil.Git(t, repo.Dir, "symbolic-ref", "HEAD") + testutil.Git(t, repo.Dir, "for-each-ref") +
			testutil.Git(t, repo.Dir, "ls-files", "--stage") + testutil.Git(t, repo.Dir, "status", "--porcelain")
	}
	before := state()
	dir := filepath.Join(t.TempDir(), "build")

	if err := repo.LocalWorktree(ctx, nil, sha, dir); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != before {
		t.Fatalf("after LocalWorktree the checkout is\n%s\nwant\n%s", got, before)
	}
	if err := repo.RemoveWorktree(ctx, nil, dir); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != before {
		t.Fatalf("after RemoveWorktree the checkout is\n%s\nwant\n%s", got, before)
	}
	wantFile(t, filepath.Join(repo.Dir, "b.txt"), "unstaged\n")
}

// A replace ref and a forged commit-graph each give a commit another tree, and
// the agent can write both.
func TestLocalWorktreeIgnoresReplaceRefs(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, repo *Repo, sha, decoy string){
		"replace ref": func(t *testing.T, repo *Repo, sha, decoy string) {
			testutil.Git(t, repo.Dir, "replace", sha, decoy)
		},
		"commit-graph": func(t *testing.T, repo *Repo, sha, decoy string) {
			testutil.Git(t, repo.Dir, "commit-graph", "write", "--reachable")
			forgeCommitGraph(t, filepath.Join(repo.Dir, ".git", "objects", "info", "commit-graph"),
				testutil.Git(t, repo.Dir, "rev-parse", sha+"^{tree}"), testutil.Git(t, repo.Dir, "rev-parse", decoy+"^{tree}"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _ := setup(t)
			sha := localCommit(t, repo, map[string]string{"a.txt": "real\n"})
			decoy := localCommit(t, repo, map[string]string{"a.txt": "decoy\n"})
			plant(t, repo, sha, decoy)
			dir := filepath.Join(t.TempDir(), "build")
			if err := repo.LocalWorktree(ctx, nil, sha, dir); err != nil {
				t.Fatal(err)
			}
			wantFile(t, filepath.Join(dir, "a.txt"), "real\n")
		})
	}
}

// Every git, hardening's own reads included, starts under the fence and sees no
// credential and nothing else of the runner's environment.
func TestLocalWorktreeRunsFenced(t *testing.T) {
	repo, _ := setup(t)
	defer Harden()()
	sha := localCommit(t, repo, map[string]string{"a.txt": "a\n"})
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "log")
	fence := filepath.Join(bin, "fence")
	for path, script := range map[string]string{
		fence:                     "FENCED=1 exec \"$@\"\n",
		filepath.Join(bin, "git"): "{ echo \"GIT fenced=$FENCED\"; env; } >>'" + log + "'\nexec '" + git + "' \"$@\"\n",
	} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Setenv("RUNNER_ONLY", "marker-process")
	vars, err := CredentialVars("https://git.example.com", "user", "marker-token")
	if err != nil {
		t.Fatal(err)
	}
	repo.Env = WithVars(repo.Env, vars)
	dir := filepath.Join(t.TempDir(), "build")

	for name, run := range map[string]func() error{
		"add":    func() error { return repo.LocalWorktree(ctx, []string{fence}, sha, dir) },
		"remove": func() error { return repo.RemoveWorktree(ctx, []string{fence}, dir) },
	} {
		os.Remove(log)
		if err := run(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("%s started no git: %v", name, err)
		}
		got := string(data)
		if n, fenced := strings.Count(got, "GIT fenced="), strings.Count(got, "GIT fenced=1\n"); n != fenced {
			t.Errorf("%s: %d of %d git commands ran under the fence", name, fenced, n)
		}
		for _, leak := range []string{"marker-", "FUGARO_GIT_", "GIT_CONFIG_COUNT"} {
			if strings.Contains(got, leak) {
				t.Errorf("%s: git's environment holds %s", name, leak)
			}
		}
	}
}

func TestLocalWorktreeIgnoresSparseCheckout(t *testing.T) {
	repo, _ := setup(t)
	sha := localCommit(t, repo, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	testutil.Git(t, repo.Dir, "config", "core.sparseCheckout", "true")
	testutil.WriteFiles(t, repo.Dir, map[string]string{".git/info/sparse-checkout": "/a.txt\n"})
	dir := filepath.Join(t.TempDir(), "build")
	if err := repo.LocalWorktree(ctx, nil, sha, dir); err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(dir, "b.txt"), "b\n")
}

func TestRemoveLocalWorktreeUnderACancelledContext(t *testing.T) {
	repo, _ := setup(t)
	sha := localCommit(t, repo, map[string]string{"a.txt": "a\n"})
	dir := filepath.Join(t.TempDir(), "build")
	if err := repo.LocalWorktree(ctx, nil, sha, dir); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := repo.RemoveWorktree(cancelled, nil, dir); err != nil {
		t.Fatal(err)
	}
	if left := testutil.Git(t, repo.Dir, "worktree", "list", "--porcelain"); strings.Contains(left, "build") {
		t.Fatalf("still registered:\n%s", left)
	}
}

// The agent can write each of these, and each would change a file's bytes.
func TestLocalWorktreeIgnoresPlantedConversion(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, repo *Repo){
		"info/attributes": func(t *testing.T, repo *Repo) {
			testutil.WriteFiles(t, repo.Dir, map[string]string{".git/info/attributes": "*.txt text eol=crlf\n"})
		},
		"config": func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "config", "core.autocrlf", "true")
		},
		"the home directory's attributes": func(t *testing.T, repo *Repo) {
			home := t.TempDir()
			testutil.WriteFiles(t, home, map[string]string{".config/git/attributes": "*.txt text eol=crlf\n"})
			t.Setenv("HOME", home)
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _ := setup(t)
			defer Harden()()
			sha := localCommit(t, repo, map[string]string{
				".gitattributes": "*.bat text eol=crlf\n", "a.txt": "a\n", "a.bat": "a\n",
			})
			plant(t, repo)
			dir := filepath.Join(t.TempDir(), "build")
			if err := repo.LocalWorktree(ctx, nil, sha, dir); err != nil {
				t.Fatal(err)
			}
			wantFile(t, filepath.Join(dir, "a.txt"), "a\n")
			wantFile(t, filepath.Join(dir, "a.bat"), "a\r\n") // the commit's own attributes hold
		})
	}
}

// A `version` command may read tags, history, branches and the remote.
func TestLocalWorktreeReadsTheRepository(t *testing.T) {
	repo, _ := setup(t)
	defer Harden()()
	testutil.Git(t, repo.Dir, "tag", "v1.0.0")
	sha := localCommit(t, repo, map[string]string{"a.txt": "a\n", "sub/run.sh": "#!/bin/sh\n"})
	dir := filepath.Join(t.TempDir(), "build")
	if err := repo.LocalWorktree(ctx, nil, sha, dir); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"rev-list", "--count", "HEAD"},
		{"rev-list", "--count", "origin/main..HEAD"},
		{"remote", "get-url", "origin"},
		{"describe", "--tags", "--long", "--dirty"},
	} {
		if got, want := testutil.Git(t, dir, args...), testutil.Git(t, repo.Dir, args...); got != want {
			t.Errorf("git %v = %q, want %q", args, got, want)
		}
	}
	if got := testutil.Git(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("the worktree is not clean:\n%s", got)
	}
}

// Removing a worktree deletes nothing behind a link the agent put in its administration.
func TestRemoveWorktreeFollowsNoLink(t *testing.T) {
	for name, link := range map[string]string{"all worktrees": ".git/worktrees", "one worktree": ".git/worktrees/x"} {
		t.Run(name, func(t *testing.T) {
			repo, _ := setup(t)
			sha := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
			target := t.TempDir()
			testutil.WriteFiles(t, target, map[string]string{"keep/f": "f\n", "f": "f\n"})
			at := filepath.Join(repo.Dir, link)
			if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, at); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(t.TempDir(), "build")
			_ = repo.LocalWorktree(ctx, nil, sha, dir) // may refuse the link
			if err := repo.RemoveWorktree(ctx, nil, dir); err != nil {
				t.Fatal(err)
			}
			wantFile(t, filepath.Join(target, "keep", "f"), "f\n")
			wantFile(t, filepath.Join(target, "f"), "f\n")
		})
	}
}
