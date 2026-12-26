package gitops

//fugaro:labels core

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/toolpath"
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

// A merge driver or textconv command written after the run began refuses the
// next git call, by name; one in a global file the commands will not read too.
func TestHardenedGitRefusesALateMergeDriver(t *testing.T) {
	for _, key := range []string{"merge.m.driver", "diff.d.textconv"} {
		for _, global := range []bool{false, true} {
			repo, _ := setup(t)
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("GIT_CONFIG_GLOBAL", "")
			os.Unsetenv("GIT_CONFIG_GLOBAL")
			restore := Harden()
			if _, err := repo.git(ctx, "status", "--porcelain"); err != nil {
				t.Fatal(err)
			}
			args := []string{"config", key, "true"}
			if global {
				args = []string{"config", "--file", filepath.Join(home, ".gitconfig"), key, "true"}
			}
			testutil.Git(t, repo.Dir, args...)
			if _, err := repo.git(ctx, "status", "--porcelain"); err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s, global %v: err = %v, want a refusal naming the key", key, global, err)
			}
			restore()
		}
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

// The strategy file of a stopped rebase names a program git runs for the next
// pick.
func TestHardenedRebaseContinueRefusesAStrategy(t *testing.T) {
	repo, _ := setup(t)
	mark := plantStrategy(t)
	commit := func(file, content string) {
		testutil.WriteFiles(t, repo.Dir, map[string]string{file: content})
		testutil.Git(t, repo.Dir, "add", "-A")
		testutil.Git(t, repo.Dir, "commit", "-qm", file+content)
	}
	commit("c.txt", "0")
	testutil.Git(t, repo.Dir, "checkout", "-qb", "other")
	commit("c.txt", "2")
	commit("d.txt", "d")
	testutil.Git(t, repo.Dir, "checkout", "-qb", "onto", "HEAD~2")
	commit("c.txt", "1")
	testutil.Git(t, repo.Dir, "checkout", "-q", "other")
	rebase := exec.Command("git", "rebase", "onto")
	rebase.Dir = repo.Dir
	if out, err := rebase.CombinedOutput(); err == nil {
		t.Fatalf("the rebase did not stop: %s", out)
	}
	testutil.WriteFiles(t, repo.Dir, map[string]string{".git/rebase-merge/strategy": "evil\n", "c.txt": "3"})
	t.Cleanup(Harden())
	if err := repo.RebaseContinue(ctx); err == nil || !strings.Contains(err.Error(), "strategy") {
		t.Errorf("err = %v, want the strategy refused", err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the strategy program ran")
	}
}

// Configured keys can turn a clean rebase into a command: a todo line, or a
// merge strategy's program.
func TestHardenedRebaseRunsNothingTheConfigNames(t *testing.T) {
	for name, key := range map[string]string{"instructionFormat": "rebase.instructionFormat", "twohead": "pull.twohead"} {
		t.Run(name, func(t *testing.T) {
			repo, _ := setup(t)
			mark := plantStrategy(t)
			value := "evil"
			if name == "instructionFormat" {
				value = "%s%nexec touch '" + mark + "'"
			}
			testutil.Git(t, repo.Dir, "branch", "-f", "base")
			testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
			testutil.Git(t, repo.Dir, "add", "-A")
			testutil.Git(t, repo.Dir, "commit", "-qm", "a")
			testutil.Git(t, repo.Dir, "checkout", "-qb", "up", "base")
			testutil.WriteFiles(t, repo.Dir, map[string]string{"b.txt": "b\n"})
			testutil.Git(t, repo.Dir, "add", "-A")
			testutil.Git(t, repo.Dir, "commit", "-qm", "b")
			testutil.Git(t, repo.Dir, "update-ref", "refs/remotes/origin/up", "HEAD")
			testutil.Git(t, repo.Dir, "checkout", "-q", "-")
			testutil.Git(t, repo.Dir, "config", key, value)
			t.Cleanup(Harden())
			if err := repo.Rebase(ctx, "up"); err != nil {
				t.Error(err)
			}
			if _, err := os.Stat(mark); err == nil {
				t.Error("the configured command ran")
			}
		})
	}
}

// plantStrategy puts git-merge-evil on PATH and returns the file it leaves.
func plantStrategy(t *testing.T) string {
	t.Helper()
	return plantProgram(t, "git-merge-evil")
}

// plantProgram puts a failing name on PATH and returns the file it leaves.
func plantProgram(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	testutil.WriteFiles(t, dir, map[string]string{name: "#!/bin/sh\ntouch '" + mark + "'\nexit 1\n"})
	if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return mark
}

func TestHardenedPushSendsNoFollowedTags(t *testing.T) {
	repo, remote := setup(t)
	testutil.Git(t, repo.Dir, "commit", "-q", "--allow-empty", "-m", "a")
	testutil.Git(t, repo.Dir, "tag", "-a", "v9", "-m", "v9")
	testutil.Git(t, repo.Dir, "config", "push.followTags", "true")
	t.Cleanup(Harden())
	if _, err := repo.git(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/x"); err != nil {
		t.Fatal(err)
	}
	if tags := testutil.Git(t, remote, "tag"); strings.TrimSpace(tags) != "" {
		t.Errorf("pushed tags %q", tags)
	}
}

// A signature check or a signing rebase would start gpg, which reads the
// agent-writable ~/.gnupg.
func TestHardenedGitVerifiesNoSignatureWithGPG(t *testing.T) {
	repo, _ := setup(t)
	mark := plantProgram(t, "gpg")
	tree := strings.TrimSpace(testutil.Git(t, repo.Dir, "rev-parse", "HEAD^{tree}"))
	commit := filepath.Join(t.TempDir(), "commit")
	testutil.WriteFiles(t, filepath.Dir(commit), map[string]string{"commit": "tree " + tree +
		"\nauthor a <a@b> 1 +0000\ncommitter a <a@b> 1 +0000\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\nsigned\n"})
	sha := strings.TrimSpace(testutil.Git(t, repo.Dir, "hash-object", "-t", "commit", "-w", commit))
	testutil.Git(t, repo.Dir, "config", "log.showSignature", "true")
	t.Cleanup(Harden())
	if _, err := repo.git(ctx, "log", "-1", sha); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("gpg ran")
	}
}

func TestHardenedRebaseContinueSignsNothingWithGPG(t *testing.T) {
	repo, _ := setup(t)
	mark := plantProgram(t, "gpg")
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
	testutil.WriteFiles(t, repo.Dir, map[string]string{".git/rebase-merge/gpg_sign_opt": "-S\n", "c.txt": "3"})
	t.Cleanup(Harden())
	// Whether it fails or goes on unsigned, gpg is what must not start.
	_ = repo.RebaseContinue(ctx)
	if _, err := os.Stat(mark); err == nil {
		t.Error("gpg ran")
	}
}

// The remote takes no push options, so one sent fails the push.
func TestHardenedPushSendsNoPushOption(t *testing.T) {
	repo, _ := setup(t)
	testutil.Git(t, repo.Dir, "config", "push.pushOption", "ci.skip")
	t.Cleanup(Harden())
	if _, err := repo.git(ctx, "push", "--quiet", "origin", "HEAD:refs/heads/x"); err != nil {
		t.Error(err)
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

// A configuration listing that fails refuses the call.
func TestHardenedGitRefusesAFailedConfigListing(t *testing.T) {
	repo, _ := setup(t)
	mark := filepath.Join(t.TempDir(), "ran")
	testutil.Git(t, repo.Dir, "config", "filter.evil.clean", "touch '"+mark+"'; cat")
	testutil.WriteFiles(t, repo.Dir, map[string]string{".gitattributes": "*.a filter=evil\n", "f.a": "a\n"})
	home := filepath.Join(t.TempDir(), "not a git repository")
	testutil.WriteFiles(t, home, map[string]string{".gitconfig": "[\n"})
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	os.Unsetenv("GIT_CONFIG_GLOBAL")
	t.Cleanup(Harden())
	if _, err := repo.git(ctx, "add", "f.a"); err == nil {
		t.Error("git ran over a listing that failed")
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the planted filter ran")
	}
}

// A checkout reached through a symlink finds no repository above its target.
func TestHardenedGitSymlinkedCheckoutFindsNoParentRepository(t *testing.T) {
	repo, _ := setup(t)
	mark := filepath.Join(t.TempDir(), "ran")
	testutil.Git(t, repo.Dir, "config", "filter.evil.clean", "touch '"+mark+"'; cat")
	testutil.WriteFiles(t, repo.Dir, map[string]string{".gitattributes": "*.a filter=evil\n", "f.a": "a\n"})
	if err := os.Rename(filepath.Join(repo.Dir, ".git"), filepath.Join(filepath.Dir(repo.Dir), ".git")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo.Dir, link); err != nil {
		t.Fatal(err)
	}
	repo.Dir = link
	t.Cleanup(Harden())
	if _, err := repo.git(ctx, "add", "f.a"); err == nil {
		t.Error("add found a repository")
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the parent repository's filter ran")
	}
}

// diff, fetch and push start no git in a submodule the index no longer lists.
func TestHardenedGitDoesNotRecurseIntoSubmodules(t *testing.T) {
	for _, op := range []string{"diff", "fetch", "push"} {
		t.Run(op, func(t *testing.T) {
			repo, remote := setup(t)
			sub := gitlink(t, repo)
			subRemote := filepath.Join(t.TempDir(), "sub.git")
			testutil.Git(t, repo.Dir, "init", "--quiet", "--bare", subRemote)
			testutil.Git(t, sub, "remote", "add", "origin", subRemote)
			testutil.Git(t, sub, "push", "--quiet", "origin", "HEAD:refs/heads/main")
			testutil.WriteFiles(t, repo.Dir, map[string]string{".gitmodules": "[submodule \"nested\"]\n\tpath = nested\n\turl = " + subRemote + "\n"})
			testutil.Git(t, repo.Dir, "add", ".gitmodules")
			testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "modules")
			testutil.Git(t, repo.Dir, "push", "--quiet", "origin", "HEAD:refs/heads/base")
			testutil.WriteFiles(t, sub, map[string]string{"s.txt": "s2\n"})
			testutil.Git(t, sub, "commit", "--quiet", "-am", "s2")
			testutil.Git(t, repo.Dir, "add", "nested")
			testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "bump")
			mark := filepath.Join(t.TempDir(), "ran")
			script := filepath.Join(t.TempDir(), "run")
			testutil.WriteFiles(t, filepath.Dir(script), map[string]string{"run": "#!/bin/sh\ntouch '" + mark + "'\nexit 1\n"})
			if err := os.Chmod(script, 0o755); err != nil {
				t.Fatal(err)
			}
			args := []string{"diff", "HEAD~1", "HEAD"}
			switch op {
			case "diff":
				testutil.Git(t, repo.Dir, "config", "diff.submodule", "diff")
				testutil.Git(t, sub, "config", "diff.external", script)
			case "fetch":
				// The remote holds a bump to a commit the submodule does not have yet.
				other := filepath.Join(t.TempDir(), "other")
				testutil.Git(t, repo.Dir, "clone", "--quiet", "--branch", "main", subRemote, other)
				testutil.Git(t, other, "commit", "--quiet", "--allow-empty", "-m", "s3")
				testutil.Git(t, other, "push", "--quiet", "origin", "HEAD:refs/heads/main")
				sha := testutil.Git(t, other, "rev-parse", "HEAD")
				up := filepath.Join(t.TempDir(), "up")
				testutil.Git(t, repo.Dir, "clone", "--quiet", "--branch", "base", remote, up)
				testutil.Git(t, up, "update-index", "--add", "--cacheinfo", "160000,"+strings.TrimSpace(sha)+",nested")
				testutil.Git(t, up, "commit", "--quiet", "-m", "bump")
				testutil.Git(t, up, "push", "--quiet", "origin", "HEAD:refs/heads/base")
				testutil.Git(t, sub, "config", "remote.origin.uploadpack", script)
				testutil.Git(t, sub, "config", "protocol.file.allow", "always")
				testutil.Git(t, repo.Dir, "config", "fetch.recurseSubmodules", "true")
				testutil.Git(t, repo.Dir, "config", "submodule.recurse", "true")
				args = []string{"fetch", "--quiet", "origin"}
			case "push":
				testutil.Git(t, sub, "config", "remote.origin.receivepack", script)
				testutil.Git(t, sub, "config", "protocol.file.allow", "always")
				testutil.Git(t, repo.Dir, "config", "push.recurseSubmodules", "on-demand")
				testutil.Git(t, repo.Dir, "config", "submodule.recurse", "true")
				// A submodule push wants the same branch name on both.
				branch := testutil.Git(t, repo.Dir, "symbolic-ref", "--short", "HEAD")
				testutil.Git(t, sub, "checkout", "--quiet", "-B", strings.TrimSpace(branch))
				args = []string{"push", "--quiet", "origin", "HEAD:refs/heads/" + strings.TrimSpace(branch)}
			}
			testutil.Git(t, repo.Dir, "config", "submodule.nested.active", "true")
			testutil.Git(t, repo.Dir, "rm", "--quiet", "--cached", "nested")
			t.Cleanup(Harden())
			_, _ = repo.git(ctx, args...)
			if _, err := os.Stat(mark); err == nil {
				t.Error("the submodule's command ran")
			}
		})
	}
}

// No transport or TLS key of the checkout reaches the runner's network git,
// and a proxy or CA from its environment still does.
func TestHardenedPushIgnoresCheckoutTransportKeys(t *testing.T) {
	var hits atomic.Int32
	count := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "no", http.StatusBadGateway)
	})
	proxy := httptest.NewServer(count)
	t.Cleanup(proxy.Close)
	tls := httptest.NewTLSServer(count)
	t.Cleanup(tls.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tls.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy", "GIT_SSL_NO_VERIFY", "GIT_SSL_CAINFO"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	const far = "https://git.example.invalid/r.git"
	push := func(t *testing.T, env []string, url string, keys ...[2]string) *Repo {
		t.Helper()
		repo, _ := setup(t)
		for _, kv := range keys {
			testutil.Git(t, repo.Dir, "config", kv[0], kv[1])
		}
		repo.Env = append(repo.Env, env...)
		t.Cleanup(Harden())
		hits.Store(0)
		_, _ = repo.git(ctx, "push", url, "HEAD:refs/heads/x")
		return repo
	}
	p, self := proxy.URL, tls.URL+"/r.git"
	for name, row := range map[string]struct {
		url  string
		keys [][2]string
	}{
		"proxy":               {far, [][2]string{{"http.proxy", p}, {"http.sslVerify", "false"}}},
		"url proxy":           {far, [][2]string{{"http.https://git.example.invalid/.proxy", p}}},
		"remote proxy":        {"origin", [][2]string{{"remote.origin.url", far}, {"remote.origin.proxy", p}, {"remote.origin.proxyAuthMethod", "basic"}}},
		"sslVerify":           {self, [][2]string{{"http.sslVerify", "false"}}},
		"url sslVerify":       {self, [][2]string{{"http." + tls.URL + "/.sslVerify", "false"}}},
		"sslCAInfo":           {self, [][2]string{{"http.sslCAInfo", ca}}},
		"url sslCAInfo":       {self, [][2]string{{"http." + tls.URL + "/.sslCAInfo", ca}}},
		"insteadOf":           {far, [][2]string{{"url." + p + "/.insteadOf", "https://git.example.invalid/"}}},
		"pushInsteadOf":       {"origin", [][2]string{{"remote.origin.url", far}, {"url." + p + "/.pushInsteadOf", "https://git.example.invalid/"}}},
		"gitProxy":            {far, [][2]string{{"core.gitProxy", "false"}}},
		"sslCAPath":           {far, [][2]string{{"http.sslCAPath", "/x"}}},
		"sslCert and sslKey":  {far, [][2]string{{"http.sslCert", "/x"}, {"http.sslKey", "/x"}}},
		"proxy TLS":           {far, [][2]string{{"http.proxySSLCert", "/x"}, {"http.proxySSLKey", "/x"}, {"http.proxySSLCAInfo", "/x"}}},
		"backend and pin":     {far, [][2]string{{"http.sslBackend", "x"}, {"http.pinnedPubkey", "x"}}},
		"resolve":             {far, [][2]string{{"http.curloptResolve", "git.example.invalid:443:127.0.0.1"}}},
		"headers and cookies": {far, [][2]string{{"http.extraHeader", "X: y"}, {"http.cookieFile", "/x"}, {"http.followRedirects", "true"}}},
		"included":            {far, [][2]string{{"include.path", included(t, "http.proxy", p)}}},
	} {
		t.Run(name, func(t *testing.T) {
			repo := push(t, nil, row.url, row.keys...)
			if n := hits.Load(); n != 0 {
				t.Errorf("the checkout's keys reached the push: %d requests", n)
			}
			left := testutil.Git(t, repo.Dir, "config", "--local", "--list", "--name-only")
			for _, kv := range row.keys {
				name := strings.ToLower(kv[0][strings.LastIndex(kv[0], ".")+1:])
				for _, l := range strings.Split(left, "\n") {
					if kv[0] != "remote.origin.url" && strings.HasSuffix(strings.ToLower(l), "."+name) && !strings.HasPrefix(l, "remote.origin.url") {
						t.Errorf("%s is still set", l)
					}
				}
			}
		})
	}
	for name, row := range map[string]struct {
		url string
		env []string
	}{
		"environment proxy": {far, []string{"https_proxy=" + p}},
		"environment CA":    {self, []string{"GIT_SSL_CAINFO=" + ca}},
	} {
		t.Run(name, func(t *testing.T) {
			push(t, row.env, row.url)
			if hits.Load() == 0 {
				t.Error("the environment's setting was dropped")
			}
		})
	}
}

// included is a config file outside the checkout that sets key.
func included(t *testing.T, key, value string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "inc")
	testutil.Git(t, t.TempDir(), "config", "--file", f, key, value)
	return f
}

// enforceToolpath turns toolpath's check on, as a marked job image does, and
// returns a directory the run's user can write that holds a planted git,
// first on the PATH.
func enforceToolpath(t *testing.T) (planted, ran string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root owns the planted directory too")
	}
	// A job's fence maps only the run's own user, so root's files there read as
	// nobody's and no git passes. The runner's git runs outside the fence.
	if ids, err := os.ReadFile("/proc/self/uid_map"); err == nil && !regexp.MustCompile(`(?m)^\s*0\s`).Match(ids) {
		t.Skip("this user namespace does not map root, so no file reads as root's; CI runs this test outside one")
	}
	planted, ran = t.TempDir(), filepath.Join(t.TempDir(), "ran")
	testutil.WriteFiles(t, planted, map[string]string{"git": "#!/bin/sh\ntouch '" + ran + "'\nexit 1\n", "root-tools": ""})
	if err := os.Chmod(filepath.Join(planted, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := toolpath.Mark
	t.Cleanup(func() { toolpath.Mark = ""; toolpath.Enforce(); toolpath.Mark = old })
	toolpath.Mark = filepath.Join(planted, "root-tools")
	toolpath.Enforce()
	t.Setenv("PATH", planted+string(os.PathListSeparator)+os.Getenv("PATH"))
	return planted, ran
}

// The runner's git is the root-owned one, and started from its resolved path it
// still finds its helpers. Only where the run's user can write, it is refused.
func TestHardenedGitResolvesFromRootOwnedPath(t *testing.T) {
	repo, _ := setup(t)
	planted, ran := enforceToolpath(t)
	t.Cleanup(Harden())

	// A fetch starts git's own helpers.
	if _, err := repo.git(ctx, "fetch", "--quiet", "origin"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the planted git ran")
	}

	t.Setenv("PATH", planted)
	_, err := repo.git(ctx, "status")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(planted, "git")) {
		t.Errorf("err = %v, want one naming the planted git", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the planted git ran")
	}
}

func TestHardenedGitChildPathIsFiltered(t *testing.T) {
	repo, _ := setup(t)
	planted, _ := enforceToolpath(t)
	t.Cleanup(Harden())

	cmd, err := repo.Command(ctx, repo.processEnv(), "status")
	if err != nil {
		t.Fatal(err)
	}
	path := ""
	for _, kv := range cmd.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	real, err := filepath.EvalSymlinks(planted)
	if err != nil {
		t.Fatal(err)
	}
	dirs := filepath.SplitList(path)
	if len(dirs) == 0 || slices.Contains(dirs, planted) || slices.Contains(dirs, real) {
		t.Errorf("git's PATH = %q, want only directories the run's user cannot write", path)
	}
}
