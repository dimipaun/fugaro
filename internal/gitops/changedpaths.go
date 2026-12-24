package gitops

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
)

// ChangedPaths lists, sorted, the paths that differ between the commit from
// and HEAD, as a two-tree diff: the two trees are compared directly, so git
// computes no merge base and nothing the checkout's object store says about a
// commit's parents can move the answer. from is a full commit SHA the caller
// froze before the agent ran (bootstrap's base), never a ref the agent's own
// git could repoint and never a revision expression.
//
// It is the change a final verify matches a shard's when.changed globs against
// (test-shards R3): the pull request's whole change against its base.
//
// The agent writes the checkout's object store, and git reads a commit's tree
// from the commit-graph when one is present — a forged
// .git/objects/info/commit-graph recording the base commit with HEAD's tree
// would empty the read, so core.commitGraph is turned off and the trees come
// from the commit objects the frozen SHA names.
//
// The flags are ChangedFiles' own — --no-replace-objects, -z, --no-renames,
// --no-ext-diff, --no-textconv, --end-of-options — plus --ignore-submodules=none,
// which the checkout's own diff.ignoreSubmodules cannot override. The agent
// writes .git/config, and with diff.ignoreSubmodules=all a submodule path drops
// out of a --name-only read, hiding a change a shard's glob names (F22).
func (r *Repo) ChangedPaths(ctx context.Context, from string) ([]string, error) {
	return r.ChangedPathsBetween(ctx, from, "HEAD")
}

// ChangedPathsBetween is ChangedPaths up to to, a full commit SHA or HEAD.
func (r *Repo) ChangedPathsBetween(ctx context.Context, from, to string) ([]string, error) {
	if !IsFullSHA(from) {
		return nil, fmt.Errorf("refusing to read the changed paths from %q: not a full commit SHA", from)
	}
	if to != "HEAD" && !IsFullSHA(to) {
		return nil, fmt.Errorf("refusing to read the changed paths to %q: not a full commit SHA", to)
	}
	out, err := r.gitRaw(ctx, "-c", "core.commitGraph=false", "--no-replace-objects", "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--end-of-options", from, to)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil // git lists paths in sorted order
}

// WorktreePaths is ChangedPaths from from to the working tree: committed,
// uncommitted and untracked alike.
func (r *Repo) WorktreePaths(ctx context.Context, from string) ([]string, error) {
	if !IsFullSHA(from) {
		return nil, fmt.Errorf("refusing to read the changed paths from %q: not a full commit SHA", from)
	}
	changed, err := r.gitRaw(ctx, "-c", "core.commitGraph=false", "--no-replace-objects", "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--end-of-options", from)
	if err != nil {
		return nil, err
	}
	untracked, err := r.gitRaw(ctx, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	paths := append(nulPaths(changed), nulPaths(untracked)...)
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// MergeBase returns the merge base of a and b as a full commit SHA — the best
// common ancestor git computes from the checkout's object store. Bootstrap
// calls it before the agent runs, to freeze the base a shard's when.changed is
// matched against (F21); resolving it to a SHA there means no later read
// depends on a ref the agent's git could move.
//
// a and b are full commit SHAs or plain ref names the caller chose, checked the
// way checkRange checks its bounds, so neither reaches git as an option or a
// revision expression. --no-replace-objects keeps a refs/replace/<sha> the
// agent plants from substituting a commit's parents and so from deciding the
// base it is meant to freeze; an empty graft file and no commit-graph do the
// same for .git/info/grafts and a commit-graph file the agent writes.
func (r *Repo) MergeBase(ctx context.Context, a, b string) (string, error) {
	for _, rev := range []string{a, b} {
		if !IsFullSHA(rev) && !plainRef(rev) {
			return "", fmt.Errorf("refusing to read the merge base of %q: not a full commit SHA or a plain ref name", rev)
		}
	}
	var out bytes.Buffer
	env := append(r.processEnv(), "GIT_GRAFT_FILE="+os.DevNull)
	if err := r.gitRun(ctx, env, noHooks, nil, &out, "-c", "core.commitGraph=false", "--no-replace-objects", "merge-base", "--end-of-options", a, b); err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out.String())
	if !IsFullSHA(sha) {
		return "", fmt.Errorf("merge base of %s and %s gave %q, not a full commit SHA", a, b, sha)
	}
	return sha, nil
}
