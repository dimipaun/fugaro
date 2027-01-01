package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// compareFilesLimit is the most files a comparison lists. It says nothing about
// the rest and its later pages hold commits only.
const compareFilesLimit = 300

// compareCommits is how many commits a comparison is asked for. A longer branch
// counts as one with a merge commit.
const compareCommits = 100

// landQuery reads the review decision and the base's latest checks: REST has no
// call for the first without administration read, and needs two per commit for
// the second.
const landQuery = `query($owner: String!, $name: String!, $number: Int!, $base: GitObjectID!, $commits: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) { headRefOid reviewDecision }
    object(oid: $base) { ... on Commit { history(first: $commits) { nodes { statusCheckRollup { state } } } } }
  }
}`

// LandRead implements gitprov.Provider. The pull request is read before and
// after the rest, because GitHub works out the conflict state only once asked.
func (p *Provider) LandRead(ctx context.Context, number int, sha string) (gitprov.LandRead, error) {
	var out gitprov.LandRead
	refuse := func(err error) (gitprov.LandRead, error) {
		return out, fmt.Errorf("reading pull request #%d for landing: %w", number, err)
	}
	d, info, err := p.getPull(ctx, number)
	if err != nil {
		return refuse(err)
	}
	out.PR, out.Fork = info, p.isFork(info)
	if err := gitprov.CheckLandHead(info, sha); err != nil {
		return refuse(err)
	}
	// The branch's tip and not the pull request's own base commit, which GitHub
	// leaves behind as the base moves: a path that undoes a newer base commit
	// would be missing. "heads/" keeps a tag of the same name out.
	base, err := p.Commit(ctx, "heads/"+info.Base)
	if err != nil {
		return refuse(err)
	}
	paths, complete, err := p.comparePaths(ctx, base, sha, d.ChangedFiles)
	if err != nil {
		return refuse(err)
	}
	runs, err := p.Checks(ctx, number, sha)
	if err != nil {
		return refuse(err)
	}
	checks := gitprov.LandChecksOf(runs)
	reviews, baseHasChecks, err := p.landReviews(ctx, number, sha, base)
	if err != nil {
		return refuse(err)
	}
	last, info, err := p.getPull(ctx, number)
	if err != nil {
		return refuse(err)
	}
	was := out.PR.Base
	out.PR, out.Fork = info, p.isFork(info)
	if err := gitprov.CheckLandHead(info, sha); err != nil {
		return refuse(err)
	}
	if info.Base != was {
		return refuse(fmt.Errorf("its base changed from %s to %s while it was read", was, info.Base))
	}
	out.BaseSHA, out.Paths, out.PathsComplete = base, paths, complete
	out.Reviews, out.Checks, out.Failed = reviews, checks, gitprov.FailedChecks(runs)
	out.ChecksMoving = checks == gitprov.LandChecksPending && gitprov.ChecksPending(runs)
	out.BaseWithoutChecks = checks == gitprov.LandChecksNone && !baseHasChecks
	switch {
	case last.Mergeable == nil:
		out.Conflict = gitprov.LandConflictComputing
	case *last.Mergeable:
		out.Conflict = gitprov.LandConflictNone
	default:
		out.Conflict = gitprov.LandConflictFound
	}
	return out, nil
}

// comparePaths lists the paths that differ between head and its merge base with
// base. changed is the pull request's own count of them.
func (p *Provider) comparePaths(ctx context.Context, base, head string, changed int) ([]string, bool, error) {
	var out struct {
		BaseCommit struct {
			SHA string `json:"sha"`
		} `json:"base_commit"`
		TotalCommits int `json:"total_commits"`
		Commits      []struct {
			Parents []struct{} `json:"parents"`
		} `json:"commits"`
		Files []struct {
			Filename string `json:"filename"`
			Previous string `json:"previous_filename"`
			Status   string `json:"status"`
		} `json:"files"`
	}
	// The files come whole with the first page.
	path := p.repoPath("/compare/" + url.PathEscape(base) + "..." + url.PathEscape(head) + "?per_page=" + strconv.Itoa(compareCommits))
	if err := p.api.Do(ctx, "GET", path, nil, &out); err != nil {
		return nil, false, fmt.Errorf("comparing %s with %s: %w", head, base, err)
	}
	if out.BaseCommit.SHA != base || out.Files == nil {
		return nil, false, fmt.Errorf("comparing %s with %s: the reply is for base %q, or lists no files", head, base, out.BaseCommit.SHA)
	}
	var paths []string
	for _, f := range out.Files {
		if f.Filename == "" || f.Previous == "" && (f.Status == "renamed" || f.Status == "copied") {
			return nil, false, fmt.Errorf("comparing %s with %s: a %q file has no path", head, base, f.Status)
		}
		paths = append(paths, f.Filename)
		if f.Previous != "" {
			paths = append(paths, f.Previous)
		}
	}
	linear := len(out.Commits) > 0 && len(out.Commits) == out.TotalCommits
	for _, c := range out.Commits {
		linear = linear && len(c.Parents) == 1
	}
	return paths, linear && len(out.Files) < compareFilesLimit && len(out.Files) >= changed, nil
}

// landReviews reads the host's review decision at head, and whether any of the
// latest commits of base has a check or a status.
func (p *Provider) landReviews(ctx context.Context, number int, head, base string) (gitprov.LandReviews, bool, error) {
	var out struct {
		Repository struct {
			PullRequest struct {
				HeadRefOid     string `json:"headRefOid"`
				ReviewDecision string `json:"reviewDecision"` // null where no review is required
			} `json:"pullRequest"`
			Object struct {
				History struct {
					Nodes []struct {
						StatusCheckRollup *struct{} `json:"statusCheckRollup"` // null without checks and statuses
					} `json:"nodes"`
				} `json:"history"`
			} `json:"object"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": p.owner, "name": p.repo, "number": number, "base": base, "commits": gitprov.LandBaseCommits}
	if err := p.graphqlDo(ctx, p.api, landQuery, vars, &out); err != nil {
		return "", false, fmt.Errorf("reading its reviews: %w", err)
	}
	pr := out.Repository.PullRequest
	if err := gitprov.CheckExpectedHead(pr.HeadRefOid, head); err != nil {
		return "", false, fmt.Errorf("reading its reviews: %w", err)
	}
	commits := out.Repository.Object.History.Nodes
	if len(commits) == 0 {
		return "", false, errors.New("reading the base's checks: the reply lists no commits")
	}
	baseHasChecks := false
	for _, c := range commits {
		baseHasChecks = baseHasChecks || c.StatusCheckRollup != nil
	}
	switch pr.ReviewDecision {
	case "", "APPROVED":
		return gitprov.LandReviewsNoneMissing, baseHasChecks, nil
	case "REVIEW_REQUIRED":
		return gitprov.LandReviewsMissing, baseHasChecks, nil
	case "CHANGES_REQUESTED":
		return gitprov.LandReviewsChangesRequested, baseHasChecks, nil
	}
	return "", false, fmt.Errorf("reading its reviews: unknown decision %q", pr.ReviewDecision)
}
