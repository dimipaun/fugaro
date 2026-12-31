package gitops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

const workflowsRejection = "git push --quiet origin HEAD:refs/heads/fugaro/x: exit status 1: " +
	"To https://github.com/o/r.git\n" +
	" ! [remote rejected] HEAD -> fugaro/x (refusing to allow a GitHub App to create or update workflow `.github/workflows/images.yml` without `workflows` permission)\n" +
	"error: failed to push some refs to 'https://github.com/o/r.git'"

func TestClassifyPush(t *testing.T) {
	cases := []struct {
		name  string
		msg   string
		kind  RejectKind
		files []string
	}{
		{"workflows", workflowsRejection, RejectWorkflows, []string{".github/workflows/images.yml"}},
		{"protected", "remote: error: GH006: Protected branch update failed for refs/heads/fugaro/x.\n ! [remote rejected] HEAD -> fugaro/x (protected branch hook declined)", RejectProtectedBranch, nil},
		{"large file", "remote: error: GH001: Large files detected. You may want to try Git Large File Storage\nremote: error: File big.bin is 150.00 MB; this exceeds GitHub's file size limit of 100.00 MB\n ! [remote rejected] HEAD -> fugaro/x (pre-receive hook declined)", RejectLargeFile, nil},
		{"secret scanning", "remote: error: GH013: Repository rule violations found for refs/heads/fugaro/x.\nremote: - GITHUB PUSH PROTECTION\nremote:   Push cannot contain secrets\n ! [remote rejected] HEAD -> fugaro/x (push declined due to repository rule violations)", RejectSecretScanning, nil},
		{"secret scanning, GH013 wording", "remote: error: GH013: Repository rule violations found for refs/heads/fugaro/x.\nremote: - Secret detected in commit abc123", RejectSecretScanning, nil},
		{"push protection wording", "remote: error: Push protection blocked this push: secrets were found", RejectSecretScanning, nil},
		{"generic repository rules", "remote: error: GH013: Repository rule violations found for refs/heads/fugaro/x.\nremote: - Commits must have verified signatures.\n ! [remote rejected] HEAD -> fugaro/x (push declined due to repository rule violations)", RejectRepoRules, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ClassifyPush(errors.New(c.msg))
			if got == nil || got.Kind != c.kind || !reflect.DeepEqual(got.Files, c.files) {
				t.Fatalf("ClassifyPush = %+v, want kind %s files %v", got, c.kind, c.files)
			}
		})
	}
	for _, msg := range []string{
		"git push --force-with-lease=refs/heads/fugaro/x: origin HEAD:refs/heads/fugaro/x: exit status 128: fatal: unable to access 'https://github.com/org/secrets-api/': Could not resolve host: github.com",
		"git push https://github.com/org/secrets-api.git: exit status 1: ! [rejected] HEAD -> fugaro/x (fetch first)",
		"git push: exit status 128: fatal: unable to access: Could not resolve host",
		"! [rejected] HEAD -> fugaro/x (stale info)",
		"",
	} {
		if got := ClassifyPush(errors.New(msg)); got != nil {
			t.Errorf("ClassifyPush(%q) = %+v, want nil", msg, got)
		}
	}
	if ClassifyPush(nil) != nil {
		t.Error("ClassifyPush(nil) != nil")
	}
}

func TestClassifyPushThroughWrapping(t *testing.T) {
	err := fmt.Errorf("pushing: %w", errors.New(workflowsRejection))
	if ClassifyPush(err) == nil {
		t.Fatal("a wrapped rejection was not recognised")
	}
}

// rejectingRemote installs a pre-receive hook that prints msg and refuses.
func rejectingRemote(t *testing.T, remote, msg string) {
	t.Helper()
	hook := filepath.Join(remote, "hooks", "pre-receive")
	script := "#!/bin/sh\ncat >/dev/null\necho '" + msg + "' >&2\nexit 1\n"
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestPushReportsAWorkflowRejection(t *testing.T) {
	repo, remote := setup(t)
	rejectingRemote(t, remote, "refusing to allow a GitHub App to create or update workflow `.github/workflows/ci.yml` without `workflows` permission")
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, repo.Dir, map[string]string{".github/workflows/ci.yml": "on: push\n"})
	if _, err := repo.CommitAll(ctx, "ci"); err != nil {
		t.Fatal(err)
	}
	err := repo.Push(ctx, "fugaro/x", headOf(repo))
	var rej *PushRejected
	if !errors.As(err, &rej) || rej.Kind != RejectWorkflows {
		t.Fatalf("Push = %v, want a workflows *PushRejected", err)
	}
	if !strings.Contains(err.Error(), "exit status") {
		t.Errorf("the original git error is lost: %v", err)
	}
}

func TestPushLeavesOtherFailuresAlone(t *testing.T) {
	repo, remote := setup(t)
	rejectingRemote(t, remote, "no thanks")
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
	if _, err := repo.CommitAll(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	err := repo.Push(ctx, "fugaro/x", headOf(repo))
	var rej *PushRejected
	if err == nil || errors.As(err, &rej) {
		t.Fatalf("Push = %v, want a plain error", err)
	}
}

func TestWorkflowFiles(t *testing.T) {
	repo, _ := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.WorkflowFiles(ctx, "origin/main"); err != nil || len(got) != 0 {
		t.Fatalf("clean branch: %v, %v", got, err)
	}
	testutil.WriteFiles(t, repo.Dir, map[string]string{
		".github/workflows/b.yml":   "b\n",
		".github/workflows/a.yaml":  "a\n",
		".github/ISSUE_TEMPLATE.md": "not a workflow\n",
		"docs/.github/workflows/x":  "nested, not the root\n",
		"src/main.go":               "package main\n",
	})
	if _, err := repo.CommitAll(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	got, err := repo.WorkflowFiles(ctx, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".github/workflows/a.yaml", ".github/workflows/b.yml"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("WorkflowFiles = %v, want %v", got, want)
	}
}

// A change is a difference in content, mode or existence against the base:
// editing, deleting and adding are all this run's, and so is a file moved
// into the directory (git reports no rename here, only the add).
func TestWorkflowFilesSeesEveryKindOfChange(t *testing.T) {
	cases := []struct {
		name  string
		apply func(t *testing.T, repo *Repo)
		want  []string
	}{
		{"edited", func(t *testing.T, repo *Repo) {
			testutil.WriteFiles(t, repo.Dir, map[string]string{".github/workflows/ci.yml": "on: pull_request\n"})
			if _, err := repo.CommitAll(ctx, "edit"); err != nil {
				t.Fatal(err)
			}
		}, []string{".github/workflows/ci.yml"}},
		{"deleted", func(t *testing.T, repo *Repo) {
			if err := os.Remove(filepath.Join(repo.Dir, ".github", "workflows", "ci.yml")); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.CommitAll(ctx, "delete"); err != nil {
				t.Fatal(err)
			}
		}, []string{".github/workflows/ci.yml"}},
		{"added", func(t *testing.T, repo *Repo) {
			testutil.WriteFiles(t, repo.Dir, map[string]string{".github/workflows/new.yml": "on: push\n"})
			if _, err := repo.CommitAll(ctx, "add"); err != nil {
				t.Fatal(err)
			}
		}, []string{".github/workflows/new.yml"}},
		{"renamed in", func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "mv", "pipeline.yml", ".github/workflows/pipeline.yml")
			if _, err := repo.CommitAll(ctx, "move it in"); err != nil {
				t.Fatal(err)
			}
		}, []string{".github/workflows/pipeline.yml"}},
		{"renamed within", func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "mv", ".github/workflows/ci.yml", ".github/workflows/ci2.yml")
			if _, err := repo.CommitAll(ctx, "rename it"); err != nil {
				t.Fatal(err)
			}
		}, []string{".github/workflows/ci.yml", ".github/workflows/ci2.yml"}},
		{"moved out", func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "mv", ".github/workflows/ci.yml", "ci.yml")
			if _, err := repo.CommitAll(ctx, "move it out"); err != nil {
				t.Fatal(err)
			}
		}, []string{".github/workflows/ci.yml"}},
		{"a file swapped for a symlink", func(t *testing.T, repo *Repo) {
			if err := os.Remove(filepath.Join(repo.Dir, ".github", "workflows", "ci.yml")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../evil.yml", filepath.Join(repo.Dir, ".github", "workflows", "ci.yml")); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.CommitAll(ctx, "swap"); err != nil {
				t.Fatal(err)
			}
		}, []string{".github/workflows/ci.yml"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := setup(t)
			if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
				t.Fatal(err)
			}
			testutil.WriteFiles(t, repo.Dir, map[string]string{"pipeline.yml": "steps:\n", ".github/workflows/ci.yml": "on: push\n"})
			if _, err := repo.CommitAll(ctx, "a person's CI"); err != nil {
				t.Fatal(err)
			}
			base, err := repo.HeadSHA(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := repo.WorkflowFiles(ctx, base); err != nil || len(got) != 0 {
				t.Fatalf("before the change: %v, %v", got, err)
			}
			c.apply(t, repo)
			got, err := repo.WorkflowFiles(ctx, base)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("WorkflowFiles = %v, want %v", got, c.want)
			}
		})
	}
}

// The directory itself, swapped for a symlink or for a submodule (a
// gitlink), is a change too: it takes .github/workflows/ and everything
// under it out of the tree the push would land. A pathspec with a trailing
// slash hides a symlink entirely, and a name-prefix filter drops the path.
func TestWorkflowFilesSeesTheDirectoryItself(t *testing.T) {
	cases := []struct {
		name    string
		replace func(t *testing.T, repo *Repo)
	}{
		{"symlink", func(t *testing.T, repo *Repo) {
			if err := os.MkdirAll(filepath.Join(repo.Dir, ".github"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../evil", filepath.Join(repo.Dir, ".github", "workflows")); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.CommitAll(ctx, "symlink it"); err != nil {
				t.Fatal(err)
			}
		}},
		{"gitlink", func(t *testing.T, repo *Repo) {
			// A submodule standing where the directory was, staged by
			// hand: git add would demand a .gitmodules entry for it.
			testutil.Git(t, repo.Dir, "update-index", "--add", "--cacheinfo",
				"160000,1111111111111111111111111111111111111111,.github/workflows")
			testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "a gitlink")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := setup(t)
			if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
				t.Fatal(err)
			}
			base, err := repo.HeadSHA(ctx)
			if err != nil {
				t.Fatal(err)
			}
			c.replace(t, repo)
			got, err := repo.WorkflowFiles(ctx, base)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(got, workflowRoot) {
				t.Fatalf("WorkflowFiles = %v, want it to name %s", got, workflowRoot)
			}
		})
	}
}

// A run that merges or rebases a newer base branch into its own branch
// carries that base's commits. Their workflow changes are the base's, not
// the run's: against the commit the run was cut from alone they are
// reported, and the push is refused for work the run never did.
func TestWorkflowFilesExceptLeavesOutTheBasesOwnChanges(t *testing.T) {
	repo, remote := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	start, err := repo.HeadSHA(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The run's own change, before it rebases.
	testutil.WriteFiles(t, repo.Dir, map[string]string{".github/workflows/ci.yml": "on: pull_request\n"})
	if _, err := repo.CommitAll(ctx, "the run's CI"); err != nil {
		t.Fatal(err)
	}
	// A person lands a workflow file on main after the run was cut: a
	// dependabot bump, say, merged while the run was working.
	seed := filepath.Join(t.TempDir(), "seed")
	testutil.Git(t, filepath.Dir(seed), "clone", "--quiet", remote, seed)
	testutil.WriteFiles(t, seed, map[string]string{".github/workflows/person.yml": "on: push\n"})
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "--quiet", "-m", "a person's CI")
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	// The agent rebases onto it, as a run told to keep up with its base does.
	testutil.Git(t, repo.Dir, "fetch", "--quiet", "origin", "main")
	testutil.Git(t, repo.Dir, "rebase", "--quiet", "origin/main")
	head, err := repo.HeadSHA(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Against the run's own base alone the person's file is blamed on the
	// run, which is the shape of the merge-only range.
	mine, err := repo.WorkflowFiles(ctx, start)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".github/workflows/ci.yml", ".github/workflows/person.yml"}; !reflect.DeepEqual(mine, want) {
		t.Fatalf("WorkflowFiles = %v, want %v", mine, want)
	}
	// Less what the base branch changed itself, only the run's is left.
	got, err := repo.WorkflowFilesExcept(ctx, start, head, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".github/workflows/ci.yml"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("WorkflowFilesExcept = %v, want %v", got, want)
	}
	// The same over the exact commit a checkpoint would push.
	in, err := repo.WorkflowFilesInExcept(ctx, start, head, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, got) {
		t.Fatalf("WorkflowFilesInExcept = %v, want %v", in, got)
	}
	// A base branch that cannot be read falls back to the run's own base
	// alone — what the guard did before it knew about the base branch's own
	// commits — so the list is longer rather than empty.
	files, err := repo.WorkflowFilesExcept(ctx, start, head, "origin/nope")
	if err != nil {
		t.Fatalf("WorkflowFilesExcept with an unknown base ref: %v", err)
	}
	if !reflect.DeepEqual(files, mine) {
		t.Fatalf("WorkflowFilesExcept = %v, want the run's own %v", files, mine)
	}
}

// Every bound is filtered on its own: one the checkout cannot read is dropped
// and takes nothing with it. Read together, the unreadable bound fails the
// whole range and every bound is lost with it, which blames the run for a
// workflow file a base branch's own commit merged in — a refusal for work it
// never did.
func TestWorkflowFilesExceptDropsOnlyTheUnreadableBound(t *testing.T) {
	repo, remote := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	start, err := repo.HeadSHA(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The run's own workflow change.
	testutil.WriteFiles(t, repo.Dir, map[string]string{".github/workflows/ci.yml": "on: pull_request\n"})
	if _, err := repo.CommitAll(ctx, "the run's CI"); err != nil {
		t.Fatal(err)
	}
	// A person lands a workflow file on main after the run was cut.
	seed := filepath.Join(t.TempDir(), "seed")
	testutil.Git(t, filepath.Dir(seed), "clone", "--quiet", remote, seed)
	testutil.WriteFiles(t, seed, map[string]string{".github/workflows/person.yml": "on: push\n"})
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "--quiet", "-m", "a person's CI")
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	mainTip := testutil.Git(t, seed, "rev-parse", "HEAD")
	// The agent rebases onto it, as a run told to keep up with its base does.
	testutil.Git(t, repo.Dir, "fetch", "--quiet", "origin", "main")
	testutil.Git(t, repo.Dir, "rebase", "--quiet", "origin/main")
	head, err := repo.HeadSHA(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// One bound, read on its own: the person's file is left out.
	got, err := repo.WorkflowFilesExcept(ctx, start, head, mainTip)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".github/workflows/ci.yml"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("WorkflowFilesExcept = %v, want %v", got, want)
	}
	// A second bound the checkout cannot read (a well-formed commit SHA that
	// was never fetched) is dropped, and the readable one still applies: the
	// run's own file alone, not the person's.
	const missing = "0000000000000000000000000000000000000000"
	for _, c := range []struct {
		name string
		call func() ([]string, error)
	}{
		{"WorkflowFilesExcept", func() ([]string, error) { return repo.WorkflowFilesExcept(ctx, start, head, mainTip, missing) }},
		{"WorkflowFilesInExcept", func() ([]string, error) { return repo.WorkflowFilesInExcept(ctx, start, head, mainTip, missing) }},
	} {
		files, err := c.call()
		if err != nil {
			t.Fatalf("%s with an unreadable bound: %v", c.name, err)
		}
		if want := []string{".github/workflows/ci.yml"}; !reflect.DeepEqual(files, want) {
			t.Fatalf("%s = %v, want %v: an unreadable bound must not take the readable ones with it, or the run is refused for the base's own file", c.name, files, want)
		}
	}
	// With no bound at all — the unreadable one is all there is — the list is
	// longer rather than empty: the strict direction, and the one the guard
	// has always failed in.
	files, err := repo.WorkflowFilesExcept(ctx, start, head, missing)
	if err != nil {
		t.Fatalf("WorkflowFilesExcept with only an unreadable bound: %v", err)
	}
	if want := []string{".github/workflows/ci.yml", ".github/workflows/person.yml"}; !reflect.DeepEqual(files, want) {
		t.Fatalf("WorkflowFilesExcept = %v, want %v", files, want)
	}
}

// CommitsAhead counts the run's own commits: the base branch's own, merged
// or rebased in after the run was cut, are not the run's work, so a run
// that adds nothing still counts none.
func TestCommitsAheadCountsOnlyTheRunsOwnCommits(t *testing.T) {
	repo, remote := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	start, err := repo.HeadSHA(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := repo.CommitsAhead(ctx, start, "origin/main"); err != nil || n != 0 {
		t.Fatalf("CommitsAhead before any commit = %d, %v; want 0", n, err)
	}
	if err := repo.CommitEmpty(ctx, "the run's own"); err != nil {
		t.Fatal(err)
	}
	if n, err := repo.CommitsAhead(ctx, start, "origin/main"); err != nil || n != 1 {
		t.Fatalf("CommitsAhead = %d, %v; want 1", n, err)
	}
	// The base branch moves on and the agent rebases onto it: its commit is
	// not the run's, so the count is unchanged.
	seed := filepath.Join(t.TempDir(), "seed")
	testutil.Git(t, filepath.Dir(seed), "clone", "--quiet", remote, seed)
	testutil.WriteFiles(t, seed, map[string]string{"person.txt": "a person's\n"})
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "--quiet", "-m", "a person's work")
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	testutil.Git(t, repo.Dir, "fetch", "--quiet", "origin", "main")
	testutil.Git(t, repo.Dir, "rebase", "--quiet", "origin/main")
	if n, err := repo.CommitsAhead(ctx, start, "origin/main"); err != nil || n != 1 {
		t.Fatalf("CommitsAhead after a rebase = %d, %v; want the run's 1", n, err)
	}
	// Without the base branch to subtract there is no way to tell the two
	// apart, which is why the run itself is measured at bootstrap.
	if n, err := repo.CommitsAhead(ctx, start, ""); err != nil || n != 2 {
		t.Fatalf("CommitsAhead without a base = %d, %v; want 2", n, err)
	}
	// A base commit the checkout does not have (origin names a tip the
	// agent never fetched) subtracts nothing rather than failing finalize.
	if n, err := repo.CommitsAhead(ctx, start, "1111111111111111111111111111111111111111"); err != nil || n != 2 {
		t.Fatalf("CommitsAhead with a base the checkout lacks = %d, %v; want 2", n, err)
	}
	// Beside the base it can read, though, it must take nothing with it: a
	// run that rebases onto its base and adds nothing is still a run that
	// made no commits, which a bound dropped all together would report as
	// the base's own commit being the run's.
	if n, err := repo.CommitsAhead(ctx, start, "1111111111111111111111111111111111111111", "origin/main"); err != nil || n != 1 {
		t.Fatalf("CommitsAhead with an unreadable base beside a readable one = %d, %v; want the run's 1", n, err)
	}
}

func TestBundleHoldsOnlyTheRunsCommits(t *testing.T) {
	repo, _ := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": "a\n"})
	if _, err := repo.CommitAll(ctx, "add a"); err != nil {
		t.Fatal(err)
	}
	head, _ := repo.HeadSHA(ctx)
	data, err := repo.Bundle(ctx, "origin/main")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "work.bundle")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// The bundle verifies against the base alone and fetches into a clone.
	testutil.Git(t, repo.Dir, "bundle", "verify", file)
	if got := testutil.Git(t, repo.Dir, "bundle", "list-heads", file); !strings.Contains(got, head) {
		t.Fatalf("list-heads = %q, want %s", got, head)
	}
	// Only the run's one commit travels: the seed commit is a prerequisite.
	clone := t.TempDir()
	testutil.Git(t, clone, "init", "--quiet")
	if _, err := repo.git(ctx, "-C", clone, "fetch", "--quiet", file, "HEAD"); err == nil {
		t.Fatal("a bundle with a prerequisite fetched into an empty repository")
	}
}

func TestBundleSizeCap(t *testing.T) {
	repo, _ := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	testutil.WriteFiles(t, repo.Dir, map[string]string{"a.txt": strings.Repeat("x", 4096)})
	if _, err := repo.CommitAll(ctx, "add a"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.BundleMax(ctx, "origin/main", 100); !errors.Is(err, ErrBundleTooLarge) {
		t.Fatalf("BundleMax = %v, want ErrBundleTooLarge", err)
	}
}

// commitRange makes a branch with the given commits, each a map of files
// (an empty value deletes) with its message, and returns the repo.
type commitSpec struct {
	msg   string
	files map[string]string
	del   []string
}

func branchWith(t *testing.T, commits ...commitSpec) *Repo {
	t.Helper()
	repo, _ := setup(t)
	if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
		t.Fatal(err)
	}
	for _, c := range commits {
		testutil.WriteFiles(t, repo.Dir, c.files)
		for _, d := range c.del {
			if err := os.Remove(filepath.Join(repo.Dir, d)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := repo.CommitAll(ctx, c.msg); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func hasSecret(text string) bool { return strings.Contains(text, "S3CRET-VALUE") }

func TestScanWorkSeesAValueCommittedThenRemoved(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "add", files: map[string]string{"k.txt": "token=S3CRET-VALUE\n"}},
		commitSpec{msg: "remove it", del: []string{"k.txt"}},
	)
	// The net diff is clean, but the bundle holds the first commit.
	if net := testutil.Git(t, repo.Dir, "diff", "origin/main...HEAD"); strings.Contains(net, "S3CRET") {
		t.Fatalf("the test's net diff is not clean: %s", net)
	}
	res, err := repo.ScanWork(ctx, "origin/main", hasSecret)
	if err != nil || !res.Hit {
		t.Fatalf("ScanWork = %+v, %v; want a hit", res, err)
	}
}

func TestScanWorkReadsCommitMessages(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "uses S3CRET-VALUE", files: map[string]string{"a.txt": "a\n"}})
	if res, err := repo.ScanWork(ctx, "origin/main", hasSecret); err != nil || !res.Hit {
		t.Fatalf("ScanWork = %+v, %v; want a hit", res, err)
	}
}

func TestScanWorkCleanRangeAndSinceBoundary(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "old", files: map[string]string{"k.txt": "S3CRET-VALUE\n"}},
		commitSpec{msg: "new", files: map[string]string{"b.txt": "b\n"}},
	)
	start := testutil.Git(t, repo.Dir, "rev-parse", "HEAD~1")
	res, err := repo.ScanWork(ctx, start, hasSecret)
	if err != nil || res.Hit || res.Unscannable {
		t.Fatalf("a range after the secret: %+v, %v", res, err)
	}
}

func TestScanWorkBinaryIsUnscannable(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "bin", files: map[string]string{"x.bin": "a\x00b\x00S3CRET"}})
	res, err := repo.ScanWork(ctx, "origin/main", hasSecret)
	if err != nil || !res.Unscannable {
		t.Fatalf("ScanWork = %+v, %v; want unscannable", res, err)
	}
}

func TestScanWorkAttributesCannotHideText(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "hidden", files: map[string]string{
		".gitattributes": "*.txt -diff\n", "k.txt": "S3CRET-VALUE\n"}})
	res, err := repo.ScanWork(ctx, "origin/main", hasSecret)
	if err != nil || !(res.Hit || res.Unscannable) {
		t.Fatalf("a -diff file passed the scan: %+v, %v", res, err)
	}
}

// The value sits across the boundary of two chunks: found only because
// the chunks overlap.
func TestScanWorkMatchesAcrossChunks(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "m", files: map[string]string{"k.txt": "token=S3CRET-VALUE\n"}})
	full := testutil.Git(t, repo.Dir, "log", "-m", "-p", "--format=", "--no-show-signature", "^origin/main", "HEAD")
	at := strings.Index(full, "S3CRET-VALUE")
	if at < 0 {
		t.Fatal("the value is not in git's output")
	}
	defer func(c, o int) { scanChunk, scanOverlap = c, o }(scanChunk, scanOverlap)
	scanChunk, scanOverlap = at+4, 32 // the first chunk ends 4 bytes into the value
	if res, err := repo.ScanWork(ctx, "origin/main", hasSecret); err != nil || !res.Hit {
		t.Fatalf("ScanWork = %+v, %v; want a hit across the chunk boundary", res, err)
	}
	scanOverlap = 0
	if res, _ := repo.ScanWork(ctx, "origin/main", hasSecret); res.Hit {
		t.Fatal("without an overlap the split value was found: the test does not prove the overlap")
	}
}

func TestScanWorkReadsAuthorHeaders(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "m", files: map[string]string{"a.txt": "a\n"}})
	t.Setenv("GIT_AUTHOR_NAME", "S3CRET-VALUE")
	testutil.Git(t, repo.Dir, "commit", "--quiet", "--amend", "--reset-author", "--no-edit")
	if res, err := repo.ScanWork(ctx, "origin/main", hasSecret); err != nil || !res.Hit {
		t.Fatalf("ScanWork = %+v, %v; want a hit in the author", res, err)
	}
}

// What git log and a patch leave out or spell another way is read as it is.
func TestScanRangeReadsTheWholeCommit(t *testing.T) {
	const secret = `S3"CRET\VALUE`
	header := func(line string) func(t *testing.T, repo *Repo) {
		return func(t *testing.T, repo *Repo) {
			raw := testutil.Git(t, repo.Dir, "cat-file", "commit", "HEAD")
			head, msg, _ := strings.Cut(raw, "\n\n")
			replaceHead(t, repo, head+"\n"+line+"\n\n"+msg+"\n")
		}
	}
	for name, plant := range map[string]func(t *testing.T, repo *Repo){
		"an unknown header": header("note " + secret),
		"a signature":       header("gpgsig -----BEGIN PGP SIGNATURE-----\n " + secret + "\n -----END PGP SIGNATURE-----"),
		"after a NUL": func(t *testing.T, repo *Repo) {
			replaceHead(t, repo, testutil.Git(t, repo.Dir, "cat-file", "commit", "HEAD")+"\n\x00"+secret+"\n")
		},
		"a file name": func(t *testing.T, repo *Repo) {
			localCommit(t, repo, map[string]string{secret: "x\n"})
		},
		"an empty file's name": func(t *testing.T, repo *Repo) {
			localCommit(t, repo, map[string]string{secret: ""})
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := branchWith(t, commitSpec{msg: "m", files: map[string]string{"a.txt": "a\n"}})
			plant(t, repo)
			has := func(s string) bool { return strings.Contains(s, secret) }
			if res, err := repo.ScanRange(ctx, "origin/main", headOf(repo), has); err != nil || !res.Hit {
				t.Errorf("ScanRange = %+v, %v; want a hit", res, err)
			}
		})
	}
}

// replaceHead moves the branch to the commit raw spells.
func replaceHead(t *testing.T, repo *Repo, raw string) {
	t.Helper()
	cmd := exec.Command("git", "-C", repo.Dir, "hash-object", "-t", "commit", "-w", "--literally", "--stdin")
	cmd.Stdin = strings.NewReader(raw)
	id, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, repo.Dir, "reset", "--quiet", "--hard", strings.TrimSpace(string(id)))
}

func TestScanWorkTooLargeIsNotBinary(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "m", files: map[string]string{"a.txt": strings.Repeat("a", 4096)}})
	defer func(c int) { scanChunk = c }(scanChunk)
	scanChunk = 512
	// Reads of 512 bytes against a cap of 1 byte: stops after the first.
	res, err := repo.scanWork(ctx, "origin/main", "HEAD", func(string) bool { return false }, 1)
	if err != nil || !res.TooLarge || res.Unscannable {
		t.Fatalf("scanWork = %+v, %v", res, err)
	}
}

// diff.external and a textconv in the checkout's config, which the agent
// controls, never run for anything the runner does.
func TestHostileDiffConfigNeverRuns(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	repo := branchWith(t, commitSpec{msg: "w", files: map[string]string{
		".gitattributes": "*.txt diff=evil\n", "a.txt": "a\n", ".github/workflows/ci.yml": "x\n"}})
	hook := "touch " + marker
	testutil.Git(t, repo.Dir, "config", "diff.external", hook)
	testutil.Git(t, repo.Dir, "config", "diff.evil.textconv", hook)
	testutil.Git(t, repo.Dir, "config", "diff.evil.command", hook)
	if _, err := repo.WorkflowFiles(ctx, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ScanWork(ctx, "origin/main", hasSecret); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Bundle(ctx, "origin/main"); err != nil {
		t.Fatal(err)
	}
	if exists(marker) {
		t.Fatal("a configured diff program ran")
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func TestScanRangeStopsAtUntil(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "clean", files: map[string]string{"a.txt": "a\n"}},
		commitSpec{msg: "leak", files: map[string]string{"k.txt": "S3CRET-VALUE\n"}},
	)
	clean := testutil.Git(t, repo.Dir, "rev-parse", "HEAD~1")
	if res, err := repo.ScanRange(ctx, "origin/main", clean, hasSecret); err != nil || res.Hit {
		t.Fatalf("up to the clean commit: %+v, %v; want no hit", res, err)
	}
	head := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	if res, err := repo.ScanRange(ctx, "origin/main", head, hasSecret); err != nil || !res.Hit {
		t.Fatalf("up to HEAD: %+v, %v; want a hit", res, err)
	}
}

// forgeries are the ways the agent can give a commit another parent.
var forgeries = map[string]func(t *testing.T, repo *Repo, commit, parent string){
	"a graft": func(t *testing.T, repo *Repo, commit, parent string) {
		testutil.WriteFiles(t, repo.Dir, map[string]string{".git/info/grafts": commit + " " + parent + "\n"})
	},
	"a replacement ref": func(t *testing.T, repo *Repo, commit, parent string) {
		testutil.Git(t, repo.Dir, "replace", "--graft", commit, parent)
	},
	"a commit-graph": func(t *testing.T, repo *Repo, commit, parent string) {
		testutil.Git(t, repo.Dir, "commit-graph", "write", "--reachable")
		forgeCommitGraphParent(t, filepath.Join(repo.Dir, ".git", "objects", "info", "commit-graph"), commit, parent)
	},
	"a shallow boundary": func(t *testing.T, repo *Repo, commit, _ string) {
		testutil.WriteFiles(t, repo.Dir, map[string]string{".git/shallow": commit + "\n"})
	},
}

// The checkout's config and attributes are the agent's: none hides a value from the scan.
func TestScanRangeIgnoresPlantedDiffSettings(t *testing.T) {
	leak := map[string]string{"k.txt": "S3CRET-VALUE\n"}
	config := func(kv ...string) func(t *testing.T, repo *Repo) {
		return func(t *testing.T, repo *Repo) {
			testutil.WriteFiles(t, repo.Dir, leak)
			testutil.Git(t, repo.Dir, "add", "-A")
			testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "leak")
			for i := 0; i < len(kv); i += 2 {
				testutil.Git(t, repo.Dir, "config", kv[i], kv[i+1])
			}
		}
	}
	for name, plant := range map[string]func(t *testing.T, repo *Repo){
		"log.showRoot": func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "checkout", "--quiet", "--orphan", "root")
			config("log.showRoot", "false")(t, repo)
		},
		"log.diffMerges": func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "config", "log.diffMerges", "dense-combined")
			testutil.Git(t, repo.Dir, "commit", "--quiet", "--allow-empty", "-m", "ours")
			// The value is only in the merge's own tree, whose second parent has it in a commit outside the range.
			testutil.Git(t, repo.Dir, "checkout", "--quiet", "-b", "side", "origin/main")
			side := localCommit(t, repo, leak)
			testutil.Git(t, repo.Dir, "checkout", "--quiet", "fugaro/x")
			testutil.Git(t, repo.Dir, "merge", "--quiet", "--no-ff", "-m", "merge", side)
			testutil.Git(t, repo.Dir, "update-ref", "refs/remotes/origin/main", side)
		},
		"i18n.logOutputEncoding": func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "commit", "--quiet", "--allow-empty", "-m", "S3CRET-VALUE")
			testutil.Git(t, repo.Dir, "config", "i18n.logOutputEncoding", "UTF-16")
		},
		"a commit's encoding": func(t *testing.T, repo *Repo) {
			testutil.Git(t, repo.Dir, "-c", "i18n.commitEncoding=UTF-16LE", "commit", "--quiet", "--allow-empty", "-m", "S3CRET-VALUE")
		},
		"color": func(t *testing.T, repo *Repo) {
			testutil.WriteFiles(t, repo.Dir, map[string]string{"k.txt": " \tS3CRET-VALUE\n"})
			testutil.Git(t, repo.Dir, "add", "-A")
			testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "leak")
			testutil.Git(t, repo.Dir, "config", "color.ui", "always")
		},
		"diff.noprefix":         config("diff.noprefix", "true", "diff.context", "0", "diff.renames", "copies", "diff.relative", "true"),
		"core.bigFileThreshold": config("core.bigFileThreshold", "1"),
		"a binary driver": func(t *testing.T, repo *Repo) {
			config("diff.planted.binary", "true", "diff.planted.textconv", "true")(t, repo)
			testutil.WriteFiles(t, repo.Dir, map[string]string{".git/info/attributes": "* diff=planted\n"})
		},
		"a binary attribute": func(t *testing.T, repo *Repo) {
			testutil.WriteFiles(t, repo.Dir, map[string]string{".gitattributes": "* binary\n"})
			config()(t, repo)
		},
		"a binary file beside it": func(t *testing.T, repo *Repo) {
			testutil.WriteFiles(t, repo.Dir, map[string]string{"a.bin": "\x00\x01"})
			config()(t, repo)
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := branchWith(t)
			base := testutil.Git(t, repo.Dir, "rev-parse", "origin/main")
			plant(t, repo)
			if name == "log.diffMerges" {
				base = "origin/main"
			}
			if res, err := repo.ScanRange(ctx, base, testutil.Git(t, repo.Dir, "rev-parse", "HEAD"), hasSecret); err != nil || !res.Hit {
				t.Errorf("ScanRange = %+v, %v; want a hit", res, err)
			}
		})
	}
}

// Each forgery hides the leak from plain git, or adds one to what git sends; what
// is scanned, pushed and bundled is the history the commits hold.
func TestScanRangeIgnoresForgedHistory(t *testing.T) {
	leakThenClean := func(t *testing.T) (repo *Repo, base, tip string) {
		repo = branchWith(t,
			commitSpec{msg: "leak", files: map[string]string{"k.txt": "S3CRET-VALUE\n"}},
			commitSpec{msg: "remove it", files: map[string]string{"a.txt": "a\n"}, del: []string{"k.txt"}},
			commitSpec{msg: "more", files: map[string]string{"b.txt": "b\n"}},
		)
		return repo, testutil.Git(t, repo.Dir, "rev-parse", "origin/main"), testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	}
	for name, forge := range forgeries {
		t.Run(name, func(t *testing.T) {
			repo, base, tip := leakThenClean(t)
			leak, clean := testutil.Git(t, repo.Dir, "rev-parse", "HEAD~2"), testutil.Git(t, repo.Dir, "rev-parse", "HEAD~1")
			forge(t, repo, clean, base)
			if got := testutil.Git(t, repo.Dir, "rev-list", base+".."+tip); strings.Contains(got, leak) {
				t.Fatal("the forgery does not fool plain git")
			}
			if res, err := repo.ScanRange(ctx, base, tip, hasSecret); err != nil || !res.Hit {
				t.Errorf("ScanRange = %+v, %v; want a hit", res, err)
			}
		})
		t.Run(name+" sends nothing unscanned", func(t *testing.T) {
			repo, base, _ := leakThenClean(t)
			leak := testutil.Git(t, repo.Dir, "rev-parse", "HEAD~2")
			testutil.Git(t, repo.Dir, "branch", "leak", leak)
			testutil.Git(t, repo.Dir, "reset", "--quiet", "--hard", base)
			var under string
			for _, f := range []string{"c.txt", "d.txt"} {
				under = testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
				localCommit(t, repo, map[string]string{f: "x\n"})
			}
			tip := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
			forge(t, repo, under, leak)
			if res, err := repo.ScanRange(ctx, base, tip, hasSecret); err != nil || res.Hit {
				t.Fatalf("ScanRange = %+v, %v; want no hit", res, err)
			}
			if err := repo.PushFastForward(ctx, "fugaro/x", tip); err != nil {
				t.Fatal(err)
			}
			origin := testutil.Git(t, repo.Dir, "remote", "get-url", "origin")
			if exec.Command("git", "-C", origin, "cat-file", "-e", leak).Run() == nil {
				t.Error("the push sent a commit the scan did not read")
			}
			bundle, err := repo.Bundle(ctx, base)
			if err != nil {
				t.Fatal(err)
			}
			clone, file := t.TempDir(), filepath.Join(t.TempDir(), "b")
			if err := os.WriteFile(file, bundle, 0o644); err != nil {
				t.Fatal(err)
			}
			testutil.Git(t, clone, "clone", "--quiet", "--branch", "main", "--single-branch", origin, ".")
			testutil.Git(t, clone, "bundle", "unbundle", file)
			if exec.Command("git", "-C", clone, "cat-file", "-e", leak).Run() == nil {
				t.Error("the bundle holds a commit the scan did not read")
			}
		})
	}
}

// The guard still sees a CI change that a forged parent takes out of the range.
func TestWorkflowFilesIgnoresForgedHistory(t *testing.T) {
	for name, forge := range forgeries {
		t.Run(name, func(t *testing.T) {
			ci := map[string]string{".github/workflows/ci.yml": "on: push\n"}
			repo := branchWith(t,
				commitSpec{msg: "ci", files: ci},
				commitSpec{msg: "take it back", files: map[string]string{"a.txt": "a\n"}, del: []string{".github/workflows/ci.yml"}},
				commitSpec{msg: "more", files: map[string]string{"b.txt": "b\n"}},
			)
			base := testutil.Git(t, repo.Dir, "rev-parse", "origin/main")
			forge(t, repo, testutil.Git(t, repo.Dir, "rev-parse", "HEAD~1"), base)
			if n := testutil.Git(t, repo.Dir, "rev-list", "--count", base+"..HEAD"); n != "2" {
				t.Fatalf("the forgery does not fool plain git: %s commits", n)
			}
			if got, err := repo.WorkflowFiles(ctx, base); err != nil || len(got) != 1 {
				t.Errorf("WorkflowFiles = %v, %v; want the CI file", got, err)
			}
		})
	}
}

// The final pushes send the history the guards read.
func TestPushIgnoresForgedHistory(t *testing.T) {
	for push, run := range map[string]func(repo *Repo, base string) error{
		"Push":         func(repo *Repo, _ string) error { return repo.Push(ctx, "fugaro/x", headOf(repo)) },
		"PushExisting": func(repo *Repo, base string) error { return repo.PushExisting(ctx, "fugaro/x", headOf(repo), base) },
	} {
		for name, forge := range forgeries {
			t.Run(push+", "+name, func(t *testing.T) {
				repo := branchWith(t, commitSpec{msg: "unread", files: map[string]string{"k.txt": "k\n"}})
				base, unread := testutil.Git(t, repo.Dir, "rev-parse", "origin/main"), testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
				testutil.Git(t, repo.Dir, "branch", "unread")
				testutil.Git(t, repo.Dir, "reset", "--quiet", "--hard", base)
				testutil.Git(t, repo.Dir, "push", "--quiet", "origin", base+":refs/heads/fugaro/x")
				under := localCommit(t, repo, map[string]string{"c.txt": "c\n"})
				tip := localCommit(t, repo, map[string]string{"d.txt": "d\n"})
				forge(t, repo, under, unread)
				if err := run(repo, base); err != nil {
					t.Fatal(err)
				}
				origin := testutil.Git(t, repo.Dir, "remote", "get-url", "origin")
				if got := testutil.Git(t, origin, "rev-parse", "refs/heads/fugaro/x"); got != tip {
					t.Errorf("origin is at %s, want %s", got, tip)
				}
				if exec.Command("git", "-C", origin, "cat-file", "-e", unread).Run() == nil {
					t.Error("the push sent a commit the guards did not read")
				}
			})
		}
	}
}

// The agent may fetch the base with --depth and work on it: what the checkout
// then lacks is fetched, and no ref moves.
func TestShallowFetchStillGuardsAndPushes(t *testing.T) {
	seed := branchWith(t)
	origin := testutil.Git(t, seed.Dir, "remote", "get-url", "origin")
	dir := filepath.Join(t.TempDir(), "clone")
	testutil.Git(t, seed.Dir, "clone", "--quiet", "file://"+origin, dir)
	for _, f := range []string{"1.txt", "2.txt", "3.txt"} {
		localCommit(t, seed, map[string]string{f: f})
	}
	testutil.Git(t, seed.Dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	for name, run := range map[string]func(repo *Repo, start, tip string) error{
		"the scan": func(repo *Repo, start, tip string) error {
			_, err := repo.ScanRange(ctx, start, tip, hasSecret)
			return err
		},
		"the workflow guard": func(repo *Repo, start, tip string) error {
			_, err := repo.WorkflowFilesIn(ctx, start, tip)
			return err
		},
		"the ancestry": func(repo *Repo, start, tip string) error {
			if on, err := repo.IsAncestor(ctx, start, tip); err != nil || !on {
				return fmt.Errorf("IsAncestor = %v, %v", on, err)
			}
			return nil
		},
		"the push": func(repo *Repo, _, _ string) error {
			// The base moves on, so origin names no commit the checkout has.
			localCommit(t, seed, map[string]string{"4.txt": "4"})
			testutil.Git(t, seed.Dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
			return repo.Push(ctx, "fugaro/shallow", headOf(repo))
		},
		"the LFS upload": func(repo *Repo, start, _ string) error {
			if _, err := exec.LookPath("git-lfs"); err != nil {
				return nil
			}
			testutil.Git(t, repo.Dir, "lfs", "install", "--local", "--skip-repo")
			testutil.WriteFiles(t, repo.Dir, map[string]string{".gitattributes": "*.bin filter=lfs -text\n"})
			oid := commitLFS(t, repo, "graph.bin", "graph\n")
			head := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
			// Nothing on origin bounds what git-lfs walks.
			testutil.Git(t, repo.Dir, "update-ref", "-d", "refs/remotes/origin/main")
			testutil.Git(t, repo.Dir, "update-ref", "-d", "refs/remotes/origin/HEAD")
			if err := repo.pushLFS(ctx, "refs/heads/fugaro/shallow", head, start); err != nil {
				return err
			}
			if !remoteHasObject(origin, oid) {
				return errors.New("the object is not on origin")
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			work := filepath.Join(t.TempDir(), "work")
			if err := os.CopyFS(work, os.DirFS(dir)); err != nil {
				t.Fatal(err)
			}
			repo := &Repo{Dir: work}
			start := testutil.Git(t, work, "rev-parse", "HEAD")
			testutil.Git(t, work, "fetch", "--quiet", "--depth", "1", "origin", "main")
			testutil.Git(t, work, "checkout", "--quiet", "-b", "fugaro/shallow", "origin/main")
			tip := localCommit(t, repo, map[string]string{"own.txt": "own"})
			refs := testutil.Git(t, work, "for-each-ref")
			if err := run(repo, start, tip); err != nil {
				t.Fatal(err)
			}
			if name != "the push" && name != "the LFS upload" && testutil.Git(t, work, "for-each-ref") != refs {
				t.Error("completing the history moved a ref")
			}
		})
	}
}

// shallowJob is a depth-1 checkout with a commit of its own on a base that moved
// after the clone and, unseen by the checkout, once more. It returns the origin.
func shallowJob(t *testing.T) (repo *Repo, origin, tip string) {
	t.Helper()
	seed := branchWith(t, commitSpec{msg: "history", files: map[string]string{"0.txt": "0"}})
	origin = testutil.Git(t, seed.Dir, "remote", "get-url", "origin")
	advance := func(f string) {
		localCommit(t, seed, map[string]string{f: f})
		testutil.Git(t, seed.Dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	}
	advance("1.txt")
	dir := filepath.Join(t.TempDir(), "work")
	testutil.Git(t, seed.Dir, "clone", "--quiet", "--depth", "1", "file://"+origin, dir)
	advance("2.txt")
	repo = &Repo{Dir: dir}
	if err := repo.FetchBase(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "checkout", "--quiet", "-b", "fugaro/x", "origin/main")
	tip = localCommit(t, repo, map[string]string{"own.txt": "own"})
	advance("3.txt")
	return repo, origin, tip
}

// The base moved twice since the image was baked: the first push still lands,
// and what the base gained is all it fetches.
func TestShallowJobFirstPush(t *testing.T) {
	for name, push := range map[string]func(repo *Repo, tip string) error{
		"PushFastForward": func(repo *Repo, tip string) error { return repo.PushFastForward(ctx, "fugaro/x", tip) },
		"Push":            func(repo *Repo, tip string) error { return repo.Push(ctx, "fugaro/x", tip) },
	} {
		t.Run(name, func(t *testing.T) {
			repo, origin, tip := shallowJob(t)
			if err := push(repo, tip); err != nil {
				t.Fatal(err)
			}
			if got := testutil.Git(t, origin, "rev-parse", "refs/heads/fugaro/x"); got != tip {
				t.Errorf("origin is at %s, want %s", got, tip)
			}
			if !exists(filepath.Join(repo.Dir, ".git", "shallow")) {
				t.Error("the push fetched the whole history")
			}
		})
	}
}

func TestShallowBundleFetchesWhatItLacks(t *testing.T) {
	repo, _, _ := shallowJob(t)
	// A base the clone's boundary cuts off from the work.
	base := testutil.Git(t, repo.Dir, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
	if _, err := repo.Bundle(ctx, base); err != nil {
		t.Fatal(err)
	}
}

// A person reads why the work was not bundled from the error's start.
func TestFailedBundleStartsWithItsCause(t *testing.T) {
	repo := branchWith(t)
	if _, err := repo.Bundle(ctx, headOf(repo)); err == nil || !strings.Contains(err.Error(), "exit status 128: fatal: ") {
		t.Fatalf("err = %v, want it to start with git's cause", err)
	}
}

// A check that cannot be made refuses the push as a foreign tip does, so the
// caller saves the work.
func TestPushWithAnUncheckedTipIsForeign(t *testing.T) {
	repo, origin, tip := shallowJob(t)
	theirs := testutil.Git(t, repo.Dir, "commit-tree", "HEAD^{tree}", "-m", "theirs")
	testutil.Git(t, repo.Dir, "push", "--quiet", "origin", theirs+":refs/heads/fugaro/x")
	once := filepath.Join(t.TempDir(), "once") // the tip is read, and the history is not
	sshOrigin(t, repo, "mkdir '"+once+"' 2>/dev/null || exit 1\nexec git upload-pack '"+origin+"'")
	err := repo.Push(ctx, "fugaro/x", tip)
	if !errors.Is(err, ErrForeignTip) || !strings.Contains(err.Error(), "fetching the history") {
		t.Fatalf("err = %v, want ErrForeignTip and why the tip was not checked", err)
	}
	if got := testutil.Git(t, origin, "rev-parse", "refs/heads/fugaro/x"); got != theirs {
		t.Fatalf("their commit was replaced by %s", got)
	}
}

// What keeps the history from being fetched is in the error, and a host that
// never answers holds the call only so long.
func TestShallowFetchFailureIsReported(t *testing.T) {
	defer func(d time.Duration) { HistoryFetchTimeout = d }(HistoryFetchTimeout)
	HistoryFetchTimeout = 2 * time.Second
	for name, c := range map[string]struct{ ssh, want string }{
		"a failure":     {"echo the cause >&2; exit 1", "the cause"},
		"a silent host": {"exec sleep 60", "fetching the history"},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _, tip := shallowJob(t)
			ssh := filepath.Join(t.TempDir(), "ssh")
			if err := os.WriteFile(ssh, []byte("#!/bin/sh\n"+c.ssh+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			repo.Env = []string{"GIT_SSH=" + ssh, "GIT_SSH_VARIANT=simple"}
			testutil.Git(t, repo.Dir, "remote", "set-url", "origin", "ssh://git.example.com/r.git")
			unrelated := testutil.Git(t, repo.Dir, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
			began := time.Now()
			_, err := repo.ScanRange(ctx, unrelated, tip, hasSecret)
			if err == nil || !strings.Contains(err.Error(), "Could not read") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want git's own and %q", err, c.want)
			}
			if d := time.Since(began); d > 20*time.Second {
				t.Errorf("the scan took %s", d)
			}
		})
	}
}

// sshOrigin makes repo's origin one that runs script, which logs its calls.
func sshOrigin(t *testing.T, repo *Repo, script string) (calls func() int) {
	t.Helper()
	dir := t.TempDir()
	log, ssh := filepath.Join(dir, "log"), filepath.Join(dir, "ssh")
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\necho x >>'"+log+"'\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo.Env = []string{"GIT_SSH=" + ssh, "GIT_SSH_VARIANT=simple"}
	testutil.Git(t, repo.Dir, "remote", "set-url", "origin", "ssh://git.example.com/r.git")
	return func() int { b, _ := os.ReadFile(log); return len(b) / 2 }
}

// A push reads the history many times: a silent host is waited for once.
func TestHistoryLimitIsSharedByAPush(t *testing.T) {
	defer func(d time.Duration) { HistoryFetchTimeout = d }(HistoryFetchTimeout)
	HistoryFetchTimeout = time.Second
	repo, _, tip := shallowJob(t)
	calls := sshOrigin(t, repo, "exec sleep 60")
	unrelated := testutil.Git(t, repo.Dir, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
	push := ShareHistoryLimit(ctx)
	for range 3 {
		if _, err := repo.ScanRange(ShareHistoryLimit(push), unrelated, tip, hasSecret); err == nil || !strings.Contains(err.Error(), "fetching the history") {
			t.Fatalf("err = %v, want the scan to fail for the history it lacks", err)
		}
	}
	if n := calls(); n != 1 {
		t.Errorf("the host was asked %d times in one push, want 1", n)
	}
	if _, err := repo.ScanRange(ctx, unrelated, tip, hasSecret); err == nil || calls() != 2 {
		t.Errorf("err = %v after %d calls; the next push has a limit of its own", err, calls())
	}
}

// A fetch stopped at its limit takes its lock with it, so a later one works.
func TestStoppedHistoryFetchLeavesNoLock(t *testing.T) {
	defer func(d time.Duration) { HistoryFetchTimeout = d }(HistoryFetchTimeout)
	HistoryFetchTimeout = 3 * time.Second
	repo, origin, tip := shallowJob(t)
	dir := t.TempDir()
	stall, stalled := filepath.Join(dir, "pack"), filepath.Join(dir, "stalled")
	lock := filepath.Join(repo.Dir, ".git", "shallow.lock")
	// The first fetch passes; the second, of the whole history, stalls once it
	// holds the lock.
	if err := os.WriteFile(stall, []byte("#!/bin/sh\nif mkdir '"+stalled+".first' 2>/dev/null; then exec \"$@\"; fi\n"+
		"for i in 1 2 3 4 5 6 7 8 9 10; do [ -e '"+lock+"' ] && : >'"+stalled+"'; sleep 0.1; done\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sshOrigin(t, repo, "GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=uploadpack.packObjectsHook GIT_CONFIG_VALUE_0='"+stall+"' exec git upload-pack '"+origin+"'")
	unrelated := testutil.Git(t, repo.Dir, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
	if _, err := repo.ScanRange(ctx, unrelated, tip, hasSecret); err == nil {
		t.Fatal("the stalled fetch did not fail the scan")
	}
	if !exists(stalled) {
		t.Fatal("the fetch never held the lock: the test proves nothing")
	}
	if exists(lock) {
		t.Fatal("the stopped fetch left .git/shallow.lock")
	}
	testutil.Git(t, repo.Dir, "remote", "set-url", "origin", "file://"+origin)
	if _, err := repo.ScanRange(ctx, unrelated, tip, hasSecret); err != nil {
		t.Fatalf("the next fetch failed: %v", err)
	}
}

// Every fetch the runner starts is stopped with SIGTERM, whatever options come
// before its name; nothing else is.
func TestEveryFetchIsStoppedGently(t *testing.T) {
	repo := &Repo{Dir: t.TempDir()}
	for args, want := range map[string]bool{
		"fetch origin":    true,
		"status fetch":    false,
		"-c a=fetch push": false,
		"--no-replace-objects -c filter.lfs.smudge= fetch origin": true,
	} {
		cctx, cancel := context.WithCancel(ctx)
		cmd, err := repo.Command(cctx, nil, strings.Fields(args)...)
		if err != nil {
			t.Fatal(err)
		}
		// Only a fetch gets a WaitDelay here, with its own Cancel.
		if got := cmd.WaitDelay != 0; got != want {
			t.Errorf("git %s: stopped gently = %v, want %v", args, got, want)
		}
		cancel()
	}
}

// A base whose history cannot be read may own the change: the files come with
// an error, and none at all without one.
func TestWorkflowFilesOfAnUnreadBase(t *testing.T) {
	repo := branchWith(t)
	start := headOf(repo)
	testutil.Git(t, repo.Dir, "checkout", "--quiet", "-b", "base")
	lost := localCommit(t, repo, map[string]string{"lost.txt": "x"})
	base := localCommit(t, repo, map[string]string{"base.txt": "x"})
	testutil.Git(t, repo.Dir, "checkout", "--quiet", "-b", "own", start)
	clean := localCommit(t, repo, map[string]string{"own.txt": "x"})
	ci := localCommit(t, repo, map[string]string{".github/workflows/ci.yml": "on: push\n"})
	object := filepath.Join(repo.Dir, ".git", "objects", lost[:2], lost[2:])
	if err := errors.Join(os.Remove(object), os.WriteFile(object, []byte("garbage"), 0o644)); err != nil {
		t.Fatal(err)
	}
	if files, err := repo.WorkflowFilesExcept(ctx, start, clean, base); err != nil || len(files) != 0 {
		t.Errorf("a clean range = %q, %v", files, err)
	}
	if files, err := repo.WorkflowFilesExcept(ctx, start, ci, base); !errors.Is(err, ErrBaseUnread) || !reflect.DeepEqual(files, []string{".github/workflows/ci.yml"}) {
		t.Errorf("a changed range = %q, %v, want the file and ErrBaseUnread", files, err)
	}
}

// A refusal has nothing to do with history: it is not pushed a second time.
func TestShallowRefusedPushIsNotRepeated(t *testing.T) {
	repo, origin, tip := shallowJob(t)
	if err := repo.FetchBase(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(filepath.Join(origin, "hooks", "pre-receive"), []byte("#!/bin/sh\necho x >>'"+log+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := repo.Push(ctx, "fugaro/x", tip); err == nil {
		t.Fatal("want a refusal")
	}
	if got, _ := os.ReadFile(log); string(got) != "x\n" {
		t.Errorf("origin saw %d pushes, want 1", len(got)/2)
	}
}

// A bitmap says which objects a commit reaches, and the agent can write one.
func TestPushIgnoresForgedBitmap(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "unread", files: map[string]string{"k.txt": "k\n"}})
	base, unread := testutil.Git(t, repo.Dir, "rev-parse", "origin/main"), testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.Git(t, repo.Dir, "branch", "unread")
	testutil.Git(t, repo.Dir, "reset", "--quiet", "--hard", base)
	tip := localCommit(t, repo, map[string]string{"c.txt": "c\n"})
	grafts := filepath.Join(repo.Dir, ".git", "info", "grafts")
	testutil.WriteFiles(t, repo.Dir, map[string]string{".git/info/grafts": tip + " " + base + " " + unread + "\n"})
	testutil.Git(t, repo.Dir, "repack", "-a", "-d", "-b", "--quiet")
	if err := os.Remove(grafts); err != nil {
		t.Fatal(err)
	}
	if maps, _ := filepath.Glob(filepath.Join(repo.Dir, ".git", "objects", "pack", "*.bitmap")); len(maps) != 1 {
		t.Fatalf("bitmaps: %v", maps)
	}
	if err := repo.PushFastForward(ctx, "fugaro/x", tip); err != nil {
		t.Fatal(err)
	}
	origin := testutil.Git(t, repo.Dir, "remote", "get-url", "origin")
	if exec.Command("git", "-C", origin, "cat-file", "-e", unread).Run() == nil {
		t.Error("the push sent a commit the scan did not read")
	}
}

// A person reads a refused push's reason from its start.
func TestRefusedPushStartsWithItsCause(t *testing.T) {
	for name, push := range map[string]func(repo *Repo, tip string) error{
		"Push":            func(repo *Repo, _ string) error { return repo.Push(ctx, "fugaro/x", headOf(repo)) },
		"PushFastForward": func(repo *Repo, tip string) error { return repo.PushFastForward(ctx, "fugaro/x", tip) },
	} {
		t.Run(name, func(t *testing.T) {
			repo := branchWith(t, commitSpec{msg: "work", files: map[string]string{"a.txt": "a\n"}})
			origin := testutil.Git(t, repo.Dir, "remote", "get-url", "origin")
			if err := os.WriteFile(filepath.Join(origin, "hooks", "pre-receive"), []byte("#!/bin/sh\necho the cause >&2\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			err := push(repo, testutil.Git(t, repo.Dir, "rev-parse", "HEAD"))
			if err == nil || !strings.Contains(err.Error(), "exit status 1: remote: the cause") {
				t.Fatalf("err = %v, want it to start with the cause", err)
			}
		})
	}
}

// HEAD can move after the caller's checks: the commit it checked is the one pushed.
func TestPushSendsTheCommitItIsGiven(t *testing.T) {
	for name, push := range map[string]func(repo *Repo, sha, base string) error{
		"Push":         func(repo *Repo, sha, _ string) error { return repo.Push(ctx, "fugaro/x", sha) },
		"PushExisting": func(repo *Repo, sha, base string) error { return repo.PushExisting(ctx, "fugaro/x", sha, base) },
	} {
		t.Run(name, func(t *testing.T) {
			repo := branchWith(t, commitSpec{msg: "checked", files: map[string]string{"a.txt": "a\n"}})
			base, tip := testutil.Git(t, repo.Dir, "rev-parse", "origin/main"), headOf(repo)
			testutil.Git(t, repo.Dir, "push", "--quiet", "origin", base+":refs/heads/fugaro/x")
			localCommit(t, repo, map[string]string{"later.txt": "later\n"})
			for _, sha := range []string{"HEAD", tip[:12], "", "+" + tip} {
				if err := push(repo, sha, base); err == nil || !strings.Contains(err.Error(), "refusing to push") {
					t.Errorf("push of %q: %v, want a refusal", sha, err)
				}
			}
			if err := push(repo, tip, base); err != nil {
				t.Fatal(err)
			}
			origin := testutil.Git(t, repo.Dir, "remote", "get-url", "origin")
			for dir, ref := range map[string]string{origin: "refs/heads/fugaro/x", repo.Dir: "refs/remotes/origin/fugaro/x"} {
				if got := testutil.Git(t, dir, "rev-parse", ref); got != tip {
					t.Errorf("%s is at %s, want %s", ref, got, tip)
				}
			}
		})
	}
}

// A shallow clone's boundary is no forgery: .git/shallow still holds.
func TestShallowCloneStillGuardsAndPushes(t *testing.T) {
	full := branchWith(t, commitSpec{msg: "history", files: map[string]string{"h.txt": "h\n"}})
	origin := testutil.Git(t, full.Dir, "remote", "get-url", "origin")
	testutil.Git(t, full.Dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	dir := filepath.Join(t.TempDir(), "clone")
	testutil.Git(t, full.Dir, "clone", "--quiet", "--depth", "1", "file://"+origin, dir)
	repo, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	base := testutil.Git(t, dir, "rev-parse", "HEAD")
	testutil.Git(t, dir, "checkout", "--quiet", "-b", "fugaro/shallow")
	first := localCommit(t, repo, map[string]string{".github/workflows/ci.yml": "on: push\n"})
	if got, err := repo.WorkflowFiles(ctx, base); err != nil || len(got) != 1 {
		t.Errorf("WorkflowFiles = %v, %v; want the CI file", got, err)
	}
	if res, err := repo.ScanRange(ctx, base, first, hasSecret); err != nil || res.Hit {
		t.Errorf("ScanRange = %+v, %v; want no hit", res, err)
	}
	if err := repo.Push(ctx, "fugaro/shallow", headOf(repo)); err != nil {
		t.Fatal(err)
	}
	second := localCommit(t, repo, map[string]string{"a.txt": "a\n"})
	if err := repo.PushExisting(ctx, "fugaro/shallow", headOf(repo), first); err != nil {
		t.Fatal(err)
	}
	third := localCommit(t, repo, map[string]string{"b.txt": "b\n"})
	if err := repo.PushFastForward(ctx, "fugaro/shallow", third); err != nil {
		t.Fatal(err)
	}
	if got := testutil.Git(t, origin, "rev-list", "fugaro/shallow"); !strings.HasPrefix(got, third+"\n"+second+"\n"+first+"\n"+base) {
		t.Errorf("origin holds\n%s", got)
	}
}

func TestWorkflowFilesInStopsAtUntil(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "code", files: map[string]string{"a.txt": "a\n"}},
		commitSpec{msg: "ci", files: map[string]string{".github/workflows/ci.yml": "on: push\n"}},
	)
	before := testutil.Git(t, repo.Dir, "rev-parse", "HEAD~1")
	if got, err := repo.WorkflowFilesIn(ctx, "origin/main", before); err != nil || len(got) != 0 {
		t.Fatalf("before the CI commit: %v, %v", got, err)
	}
	head := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	if got, err := repo.WorkflowFilesIn(ctx, "origin/main", head); err != nil || len(got) != 1 || got[0] != ".github/workflows/ci.yml" {
		t.Fatalf("at HEAD: %v, %v", got, err)
	}
}

func TestScanRangeScansEveryCommit(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "leak", files: map[string]string{"k.txt": "S3CRET-VALUE\n"}},
		commitSpec{msg: "clean", files: map[string]string{"a.txt": "a\n"}},
	)
	tip := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	if res, err := repo.ScanWork(ctx, "HEAD^", hasSecret); err != nil || res.Hit {
		t.Fatalf("the tip commit alone: %+v, %v; want it clean", res, err)
	}
	if res, err := repo.ScanRange(ctx, "origin/main", tip, hasSecret); err != nil || !res.Hit {
		t.Fatalf("a secret in an earlier commit of the range: %+v, %v; want a hit", res, err)
	}
}

func TestWorkflowFilesInSeesEveryCommit(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "ci", files: map[string]string{".github/workflows/ci.yml": "on: push\n"}},
		commitSpec{msg: "code", files: map[string]string{"a.txt": "a\n"}},
	)
	tip := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	if got, err := repo.WorkflowFilesIn(ctx, "origin/main", tip); err != nil || len(got) != 1 {
		t.Fatalf("a workflow file in an earlier commit: %v, %v", got, err)
	}
}

func TestRangeBoundsMustBeSafe(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "leak", files: map[string]string{"k.txt": "S3CRET-VALUE\n"}})
	tip := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	out := filepath.Join(t.TempDir(), "out")
	badUntil := []string{"HEAD", "fugaro/x", tip[:12], "+" + tip, "-" + tip[1:], "--output=" + out, "", strings.ToUpper(tip), tip + "\n", tip + " "}
	badSince := []string{"--output=" + out, "-x", "", "origin/main..HEAD", "a b", "HEAD~1", "main^", "x:y", "/abs", "a\nb"}
	for _, u := range badUntil {
		if _, err := repo.ScanRange(ctx, "origin/main", u, hasSecret); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("ScanRange until %q: err = %v, want a refusal", u, err)
		}
		if _, err := repo.WorkflowFilesIn(ctx, "origin/main", u); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("WorkflowFilesIn until %q: err = %v, want a refusal", u, err)
		}
	}
	for _, s := range badSince {
		if _, err := repo.ScanRange(ctx, s, tip, hasSecret); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("ScanRange since %q: err = %v, want a refusal", s, err)
		}
		if _, err := repo.WorkflowFilesIn(ctx, s, tip); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("WorkflowFilesIn since %q: err = %v, want a refusal", s, err)
		}
	}
	if exists(out) {
		t.Fatal("git wrote a file named by a range bound")
	}
	// A full SHA and a plain ref both work as since.
	base := testutil.Git(t, repo.Dir, "rev-parse", "origin/main")
	for _, s := range []string{"origin/main", base} {
		if res, err := repo.ScanRange(ctx, s, tip, hasSecret); err != nil || !res.Hit {
			t.Errorf("ScanRange since %q: %+v, %v", s, res, err)
		}
	}
}

func TestWorkflowFilesSinceAFollowUpStart(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "person", files: map[string]string{".github/workflows/p.yml": "p\n"}},
		commitSpec{msg: "run", files: map[string]string{"a.txt": "a\n"}},
	)
	start := testutil.Git(t, repo.Dir, "rev-parse", "HEAD~1")
	if got, err := repo.WorkflowFiles(ctx, start); err != nil || len(got) != 0 {
		t.Fatalf("since the start: %v, %v", got, err)
	}
	if got, _ := repo.WorkflowFiles(ctx, "origin/main"); len(got) != 1 {
		t.Fatalf("since the base: %v", got)
	}
}

// Every commit the push adds is read, whatever the agent does to hide one,
// and whatever its own git configuration says: GitHub refuses a push for a
// workflow change in any commit it adds, not only in the tip's tree. The
// checkout's config and refs are the agent's, so each case is a way it
// could make git leave a commit or a path out.
func TestWorkflowFilesSeesWhatTheAgentHides(t *testing.T) {
	const ci = ".github/workflows/ci.yml"
	sh := func(t *testing.T, repo *Repo, script string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir, cmd.Env = repo.Dir, repo.Environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", script, err, out)
		}
	}
	cases := []struct {
		name, script, want string
	}{
		{"mode only", "git update-index --chmod=-x " + ci + " && git commit -qm 'chmod'", ci},
		{"changed, then reverted", "echo evil >> " + ci + " && git commit -qam w && git revert --no-edit HEAD >/dev/null", ci},
		{"behind a merge that keeps one side", "git checkout -qb side && echo evil >> " + ci + " && git commit -qam w && " +
			"git checkout -q fugaro/x && git merge -q -s ours side -m m", ci},
		{"only in a merge's own tree", "git checkout -qb side && git commit -q --allow-empty -m s && git checkout -q fugaro/x && " +
			"git commit -q --allow-empty -m mine && git merge -q --no-ff --no-commit side && echo x > .github/workflows/evil.yml && " +
			"git add -A && git commit -qm m", ".github/workflows/evil.yml"},
		{"in a root commit, with log.showRoot off", "git config log.showRoot false && echo x > .github/workflows/evil.yml && git add -A && " +
			"git reset -q --hard $(git commit-tree $(git write-tree) -m root)", ".github/workflows/evil.yml"},
		{"under a replace ref", "echo evil >> " + ci + " && git commit -qam w && " +
			"git replace HEAD $(git commit-tree HEAD~1^{tree} -p HEAD~1 -m fake)", ci},
		{"a gitlink, with diff.ignoreSubmodules all", "git config diff.ignoreSubmodules all && git rm -rq --cached .github/workflows && " +
			"git update-index --add --cacheinfo 160000,1111111111111111111111111111111111111111,.github/workflows && git commit -qm g", workflowRoot},
		{"a case variant of the directory", "git update-index --add --cacheinfo 100644,$(git hash-object -w " + ci + "),.GitHub/Workflows/x.yml && " +
			"git commit -qm c", ".GitHub/Workflows/x.yml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, _ := setup(t)
			if err := repo.CheckoutNewBranch(ctx, "main", "fugaro/x"); err != nil {
				t.Fatal(err)
			}
			testutil.WriteFiles(t, repo.Dir, map[string]string{ci: "on: push\n"})
			if _, err := repo.CommitAll(ctx, "a person's CI"); err != nil {
				t.Fatal(err)
			}
			base, err := repo.HeadSHA(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sh(t, repo, c.script)
			head, err := repo.HeadSHA(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for name, list := range map[string]func() ([]string, error){
				"WorkflowFiles":         func() ([]string, error) { return repo.WorkflowFiles(ctx, base) },
				"WorkflowFilesIn":       func() ([]string, error) { return repo.WorkflowFilesIn(ctx, base, head) },
				"WorkflowFilesExcept":   func() ([]string, error) { return repo.WorkflowFilesExcept(ctx, base, head, base) },
				"WorkflowFilesInExcept": func() ([]string, error) { return repo.WorkflowFilesInExcept(ctx, base, head, base) },
			} {
				got, err := list()
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if !slices.Contains(got, c.want) {
					t.Errorf("%s = %v, want it to name %s", name, got, c.want)
				}
			}
		})
	}
}

func TestFormsIn(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "base", files: map[string]string{
		"a.txt":              "uses maven here\nuser\npass\n",
		"conf/onlypath.yaml": "x\n",
		"dir name/né.txt":    "x\n",
		"b.bin":              "bin\x00inbinary\n",
	}})
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	testutil.WriteFiles(t, repo.Dir, map[string]string{"later.txt": "laterword\n"})
	if _, err := repo.CommitAll(ctx, "later"); err != nil {
		t.Fatal(err)
	}
	forms := []string{"maven", "mave", "onlypath", "dir name/né", "inbinary", "user\npass", "laterword", "absent"}
	got, err := repo.FormsIn(ctx, base, forms)
	if want := []string{"maven", "mave", "onlypath", "dir name/né", "inbinary"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("held = %q, %v; want %q", got, err, want)
	}
	if got, err := repo.FormsIn(ctx, base, []string{"absent"}); err != nil || len(got) != 0 {
		t.Fatalf("an absent form: %q, %v; want none", got, err)
	}
}

func TestFormsInRefusesARef(t *testing.T) {
	repo := branchWith(t)
	if got, err := repo.FormsIn(ctx, "origin/main", []string{"maven"}); err == nil {
		t.Fatalf("a ref the agent can move was read: %q", got)
	}
}

// The checkout's settings and replacement refs are the agent's: neither may
// make a new value look like one the commit holds, or hide one it does.
func TestFormsInObeysNoPlantedSetting(t *testing.T) {
	repo := branchWith(t,
		commitSpec{msg: "base", files: map[string]string{"a.txt": "uses maven here\n"}},
		commitSpec{msg: "new", files: map[string]string{"a.txt": "uses newsecret here\n"}},
	)
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD~1")
	for _, kv := range [][2]string{
		{"grep.column", "true"}, {"grep.lineNumber", "true"}, {"grep.fullName", "true"},
		{"color.ui", "always"}, {"color.grep", "always"}, {"color.grep.match", "red bold"},
	} {
		testutil.Git(t, repo.Dir, "config", kv[0], kv[1])
	}
	testutil.Git(t, repo.Dir, "replace", base, "HEAD")
	got, err := repo.FormsIn(ctx, base, []string{"maven", "newsecret"})
	if want := []string{"maven"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("held = %q, %v; want %q", got, err, want)
	}
}

func TestFormsInErrorHoldsNoForm(t *testing.T) {
	repo := branchWith(t)
	_, err := repo.FormsIn(ctx, strings.Repeat("ab", 20), []string{"S3CRET-VALUE"})
	if err == nil || hasSecret(err.Error()) {
		t.Fatalf("err = %v; want one without the form", err)
	}
}

// A form found everywhere is no answer at all, whichever read goes over.
func TestFormsInOutputIsCapped(t *testing.T) {
	defer func(n int) { maxFormsBytes = n }(maxFormsBytes)
	repo := branchWith(t, commitSpec{msg: "base", files: map[string]string{"a.txt": strings.Repeat("S3CRET-VALUE\n", 50)}})
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	for name, c := range map[string]struct {
		max  int
		form string
	}{"the matches": {100, "S3CRET-VALUE"}, "the paths": {3, "S3CRET-ABSENT"}} {
		maxFormsBytes = c.max
		if got, err := repo.FormsIn(ctx, base, []string{c.form}); !errors.Is(err, errFormsTooLarge) || got != nil || strings.Contains(err.Error(), "S3CRET") {
			t.Errorf("%s: %q, %v; want the cap's error without the form", name, got, err)
		}
	}
}

// git quotes a fixed pattern as \Q...\E, so a value holding \E would break the
// search for every other one, and git's error would quote it.
func TestFormsInSkipsAFormGitCannotQuote(t *testing.T) {
	repo := branchWith(t, commitSpec{msg: "base", files: map[string]string{"a.txt": "uses maven here\n"}})
	base := testutil.Git(t, repo.Dir, "rev-parse", "HEAD")
	got, err := repo.FormsIn(ctx, base, []string{`q1\E(zz`, "maven"})
	if want := []string{"maven"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("held = %q, %v; want %q", got, err, want)
	}
}
