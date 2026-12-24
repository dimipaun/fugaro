package gitops

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// mergedPR reads a pull request's number off a commit subject: GitHub's squash
// merge ends in it, its merge commit starts with it.
// shortcut: a rebase merge names no pull request; ask the host for the
// commit's pull requests when a repository needs that.
var mergedPR = regexp.MustCompile(`^Merge pull request #([0-9]{1,9}) |\(#([0-9]{1,9})\)$`)

// MergedPRs lists, in ascending order, the pull requests merged after the
// commit from, up to and including to, read from the first-parent history of
// this checkout. Both are full commit SHAs; one the checkout lacks is an error.
func (r *Repo) MergedPRs(ctx context.Context, from, to string) ([]int, error) {
	if !IsFullSHA(from) || !IsFullSHA(to) {
		return nil, fmt.Errorf("refusing to read the pull requests merged from %q to %q: not full commit SHAs", from, to)
	}
	out, err := r.gitRaw(ctx, "-c", "core.commitGraph=false", "--no-replace-objects", "log", "--first-parent", "--format=%s", "-z", "--end-of-options", from+".."+to)
	if err != nil {
		return nil, err
	}
	var prs []int
	for _, s := range nulPaths(out) {
		if m := mergedPR.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
			n, err := strconv.Atoi(m[1] + m[2]) // only one of them matched
			if err == nil {
				prs = append(prs, n)
			}
		}
	}
	slices.Sort(prs)
	return slices.Compact(prs), nil
}

// FetchHistory is FetchBase that also completes a shallow checkout's history,
// so a range of older commits can be read.
func (r *Repo) FetchHistory(ctx context.Context, base string) error {
	shallow, err := r.git(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if shallow != "true" {
		return r.FetchBase(ctx, base)
	}
	_, err = r.git(ctx, "fetch", "--quiet", "--unshallow", "origin", "+refs/heads/"+base+":refs/remotes/origin/"+base)
	return err
}
