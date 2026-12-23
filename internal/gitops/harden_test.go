package gitops

//fugaro:labels core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// An agent writes the checkout, the global config and HOME: no command it
// names there may run under the runner's git (fsmonitor, filters, hooks of a
// local push, a gitlink's own config, a git-lfs shadowed in HOME).
func TestHardenedGitRunsNothingThePlantedConfigNames(t *testing.T) {
	repo, _ := setup(t)
	out := t.TempDir()
	home := t.TempDir()
	script := func(path, mark string) string {
		testutil.WriteFiles(t, filepath.Dir(path), map[string]string{filepath.Base(path): "#!/bin/sh\ntouch '" + filepath.Join(out, mark) + "'\ncat\n"})
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	plant := func(mark string) string { return script(filepath.Join(home, "p", mark), mark) }
	bin := filepath.Join(home, ".local", "bin")
	script(filepath.Join(bin, "git"), "shadow-git")
	// The test writes its planted files with the real git, then shadows it.
	config := func(dir, key, value string) { testutil.Git(t, dir, "config", key, value) }

	included := filepath.Join(home, "included")
	testutil.Git(t, repo.Dir, "config", "--file", included, "core.fsmonitor", plant("include"))
	config(repo.Dir, "include.path", included)
	config(repo.Dir, "diff.external", plant("diff"))
	config(repo.Dir, "trailer.x.command", plant("trailer"))
	config(repo.Dir, "merge.m.driver", plant("merge"))
	// git 2.54's configured hooks, which core.hooksPath does not reach.
	config(repo.Dir, "hook.x.command", plant("config-hook"))
	for _, e := range []string{"pre-commit", "reference-transaction", "post-index-change"} {
		testutil.Git(t, repo.Dir, "config", "--add", "hook.x.event", e)
	}
	config(repo.Dir, "gc.recentObjectsHook", plant("gc"))
	config(repo.Dir, "gc.auto", "1")

	sub := filepath.Join(repo.Dir, "nested")
	testutil.Git(t, repo.Dir, "init", "--quiet", "nested")
	testutil.WriteFiles(t, sub, map[string]string{"s.txt": "s\n"})
	testutil.Git(t, sub, "add", "-A")
	testutil.Git(t, sub, "commit", "--quiet", "-m", "s")
	testutil.Git(t, repo.Dir, "-c", "core.fsmonitor=false", "-c", "hook.x.event=", "add", "nested")
	config(sub, "core.fsmonitor", plant("gitlink"))
	script(filepath.Join(sub, ".git", "hooks", "post-index-change"), "gitlink-hook")
	testutil.WriteFiles(t, sub, map[string]string{"s.txt": "changed\n"})

	global := filepath.Join(home, ".gitconfig")
	testutil.Git(t, repo.Dir, "config", "--file", global, "core.fsmonitor", plant("global"))
	config(repo.Dir, "core.fsmonitor", plant("fsmonitor"))
	testutil.WriteFiles(t, repo.Dir, map[string]string{"f.a": "a\n"})
	// What the setup above ran is not the runner's.
	if err := os.RemoveAll(out); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	os.Unsetenv("GIT_CONFIG_GLOBAL")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(Harden())

	if _, err := repo.git(ctx, "status", "--porcelain"); err != nil {
		t.Fatal(err)
	}
	// git-lfs may be absent here; what matters is that the planted one is not run.
	_, _ = repo.git(ctx, "add", "-A")
	_, _ = repo.git(ctx, "diff", "HEAD")
	_, _ = repo.CommitAll(ctx, "work")
	ran, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ran {
		t.Errorf("the planted %s command ran", e.Name())
	}
}

// Credential helpers of the checkout are reset, the runner's own answers, and
// a local push URL, whose hooks would run here, is refused.
func TestHardenedGitCredentialsAndLocalPush(t *testing.T) {
	repo, remote := setup(t)
	mark := filepath.Join(t.TempDir(), "ran")
	testutil.Git(t, repo.Dir, "config", "credential.helper", "!touch '"+mark+"'; true")
	vars, err := CredentialVars("https://git.example.invalid", "u", "t")
	if err != nil {
		t.Fatal(err)
	}
	repo.Env = WithVars(repo.Env, vars)
	t.Cleanup(Harden())

	got, err := repo.gitIn(ctx, "protocol=https\nhost=git.example.invalid\n\n", "credential", "fill")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "password=t") {
		t.Errorf("credential fill = %q", got)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the planted credential helper ran")
	}
	if _, err := repo.git(ctx, "push", remote, "HEAD:refs/heads/x"); err == nil {
		t.Error("a push to a local repository was not refused")
	}
}

// A filter the checkout, an include, a gitlink or a global file configures is
// refused by name, never dropped; git-lfs's own is not.
func TestHardenedGitRefusesAForeignFilter(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, repo *Repo, home string){
		"local": func(t *testing.T, repo *Repo, _ string) {
			testutil.Git(t, repo.Dir, "config", "filter.nbstripout.clean", "nbstripout")
		},
		"lfs rewritten": func(t *testing.T, repo *Repo, _ string) {
			testutil.Git(t, repo.Dir, "config", "filter.lfs.clean", "scrub")
		},
		"included": func(t *testing.T, repo *Repo, home string) {
			f := filepath.Join(home, "inc")
			testutil.Git(t, repo.Dir, "config", "--file", f, "filter.scrub.smudge", "scrub")
			testutil.Git(t, repo.Dir, "config", "include.path", f)
		},
		"global": func(t *testing.T, repo *Repo, home string) {
			testutil.Git(t, repo.Dir, "config", "--file", filepath.Join(home, ".gitconfig"), "filter.scrub.clean", "scrub")
		},
		"gitlink": func(t *testing.T, repo *Repo, _ string) {
			sub := gitlink(t, repo)
			testutil.Git(t, sub, "config", "filter.scrub.process", "scrub")
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _ := setup(t)
			home := t.TempDir()
			plant(t, repo, home)
			t.Setenv("HOME", home)
			t.Setenv("GIT_CONFIG_GLOBAL", "")
			os.Unsetenv("GIT_CONFIG_GLOBAL")
			t.Cleanup(Harden())
			_, err := repo.git(ctx, "status", "--porcelain")
			if err == nil || !strings.Contains(err.Error(), "filter.") {
				t.Fatalf("err = %v, want a refusal naming the filter", err)
			}
		})
	}
	repo, _ := setup(t)
	testutil.Git(t, repo.Dir, "config", "filter.lfs.clean", "git-lfs clean -- %f")
	testutil.Git(t, repo.Dir, "config", "filter.lfs.process", "git-lfs filter-process")
	t.Cleanup(Harden())
	if _, err := repo.git(ctx, "status", "--porcelain"); err != nil {
		t.Fatalf("git-lfs's own filter refused: %v", err)
	}
}

// A .git moved above the checkout, or unpacked into it as a bare repository,
// is not read.
func TestHardenedGitFindsNoMovedRepository(t *testing.T) {
	for _, bare := range []bool{false, true} {
		repo, _ := setup(t)
		mark := filepath.Join(t.TempDir(), "ran")
		testutil.Git(t, repo.Dir, "config", "filter.evil.clean", "touch '"+mark+"'; cat")
		testutil.WriteFiles(t, repo.Dir, map[string]string{".gitattributes": "*.a filter=evil\n", "f.a": "a\n"})
		git := filepath.Join(repo.Dir, ".git")
		if bare {
			testutil.Git(t, repo.Dir, "config", "core.worktree", repo.Dir)
			entries, err := os.ReadDir(git)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if err := os.Rename(filepath.Join(git, e.Name()), filepath.Join(repo.Dir, e.Name())); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Remove(git); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Rename(git, filepath.Join(filepath.Dir(repo.Dir), ".git")); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(Harden())
		if _, err := repo.git(ctx, "add", "f.a"); err == nil {
			t.Errorf("bare %v: add found a repository", bare)
		}
		if _, err := os.Stat(mark); err == nil {
			t.Errorf("bare %v: the moved repository's filter ran", bare)
		}
	}
}

// A gitlink's own config names a remote program: not run by a fetch.
func TestHardenedGitFetchRunsNoGitlinkTransport(t *testing.T) {
	repo, _ := setup(t)
	sub := gitlink(t, repo)
	mark := filepath.Join(t.TempDir(), "ran")
	testutil.Git(t, sub, "config", "remote.origin.url", "ext::touch "+mark)
	testutil.Git(t, sub, "config", "protocol.ext.allow", "always")
	testutil.WriteFiles(t, repo.Dir, map[string]string{".gitmodules": "[submodule \"nested\"]\n\tpath = nested\n\turl = https://x.invalid/\n"})
	testutil.Git(t, repo.Dir, "config", "submodule.nested.active", "true")
	testutil.Git(t, repo.Dir, "config", "fetch.recurseSubmodules", "true")
	t.Cleanup(Harden())
	_, _ = repo.git(ctx, "fetch", "--quiet", "origin")
	if _, err := os.Stat(mark); err == nil {
		t.Error("the gitlink's ext transport ran")
	}
}

// ssh reads no config of the home directory, whose ProxyCommand is a command.
func TestHardenedGitSSHReadsNoConfigFile(t *testing.T) {
	repo, _ := setup(t)
	bin, args := t.TempDir(), filepath.Join(t.TempDir(), "args")
	testutil.WriteFiles(t, bin, map[string]string{"ssh": "#!/bin/sh\necho \"$@\" > '" + args + "'\nexit 1\n"})
	if err := os.Chmod(filepath.Join(bin, "ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	testutil.Git(t, repo.Dir, "config", "remote.origin.url", "ssh://x.invalid/y")
	t.Cleanup(Harden())
	_, _ = repo.git(ctx, "fetch", "--quiet", "origin")
	if b, err := os.ReadFile(args); err != nil || !strings.Contains(string(b), "-F /dev/null") {
		t.Errorf("ssh args = %q, %v", b, err)
	}
}

// An exec line added to the todo of a stopped rebase is refused.
func TestHardenedRebaseContinueRefusesExec(t *testing.T) {
	repo, _ := setup(t)
	commit := func(content string) {
		testutil.WriteFiles(t, repo.Dir, map[string]string{"c.txt": content})
		testutil.Git(t, repo.Dir, "add", "-A")
		testutil.Git(t, repo.Dir, "commit", "-qm", content)
	}
	commit("0")
	testutil.Git(t, repo.Dir, "checkout", "-qb", "other")
	commit("2")
	testutil.Git(t, repo.Dir, "checkout", "-qb", "onto", "HEAD~1")
	commit("1")
	testutil.Git(t, repo.Dir, "checkout", "-q", "other")
	rebase := exec.Command("git", "rebase", "onto")
	rebase.Dir = repo.Dir
	if out, err := rebase.CombinedOutput(); err == nil {
		t.Fatalf("the rebase did not stop: %s", out)
	}
	mark := filepath.Join(t.TempDir(), "ran")
	testutil.WriteFiles(t, repo.Dir, map[string]string{
		".git/rebase-merge/git-rebase-todo": "exec touch '" + mark + "'\n",
		"c.txt":                             "3",
	})
	t.Cleanup(Harden())
	if err := repo.RebaseContinue(ctx); err == nil || !strings.Contains(err.Error(), "todo") {
		t.Errorf("err = %v, want the todo refused", err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the exec line ran")
	}
}

// gitlink commits a nested repository as a gitlink of repo.
func gitlink(t *testing.T, repo *Repo) string {
	t.Helper()
	sub := filepath.Join(repo.Dir, "nested")
	testutil.Git(t, repo.Dir, "init", "--quiet", "nested")
	testutil.WriteFiles(t, sub, map[string]string{"s.txt": "s\n"})
	testutil.Git(t, sub, "add", "-A")
	testutil.Git(t, sub, "commit", "--quiet", "-m", "s")
	testutil.Git(t, repo.Dir, "add", "nested")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "link")
	return sub
}
