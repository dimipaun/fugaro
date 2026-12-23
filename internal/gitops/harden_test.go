package gitops

//fugaro:labels core

import (
	"os"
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
	testutil.Git(t, repo.Dir, "config", "--file", included, "filter.inc.clean", plant("include"))
	config(repo.Dir, "include.path", included)
	config(repo.Dir, "core.fsmonitor", plant("fsmonitor"))
	config(repo.Dir, "filter.evil.clean", plant("filter"))
	config(repo.Dir, "filter.lfs.clean", plant("lfs-filter"))
	config(repo.Dir, "diff.external", plant("diff"))
	config(repo.Dir, "trailer.x.command", plant("trailer"))

	sub := filepath.Join(repo.Dir, "nested")
	testutil.Git(t, repo.Dir, "init", "--quiet", "nested")
	testutil.WriteFiles(t, sub, map[string]string{"s.txt": "s\n", ".gitattributes": "* filter=deep\n"})
	testutil.Git(t, sub, "add", "-A")
	testutil.Git(t, sub, "commit", "--quiet", "-m", "s")
	testutil.Git(t, repo.Dir, "-c", "core.fsmonitor=false", "add", "nested")
	config(sub, "filter.deep.clean", plant("gitlink"))
	testutil.WriteFiles(t, sub, map[string]string{"s.txt": "changed\n"})

	global := filepath.Join(home, ".gitconfig")
	testutil.Git(t, repo.Dir, "config", "--file", global, "filter.glob.clean", plant("global"))
	testutil.WriteFiles(t, repo.Dir, map[string]string{
		".gitattributes": "*.a filter=evil\n*.b filter=inc\n*.c filter=glob\n*.d filter=lfs\n",
		"f.a":            "a\n", "f.b": "b\n", "f.c": "c\n", "f.d": "d\n",
	})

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
