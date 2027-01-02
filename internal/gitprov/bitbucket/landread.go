package bitbucket

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// landMaxPages bounds each listing a landing read follows.
const landMaxPages = 30

// LandRead implements gitprov.Provider. Which reviews are required is a branch
// restriction, which this host shows to a repository administrator only, so the
// answer is LandReviewsNotReported unless a reviewer asked for changes.
func (p *Provider) LandRead(ctx context.Context, number int, sha string) (gitprov.LandRead, error) {
	var out gitprov.LandRead
	refuse := func(err error) (gitprov.LandRead, error) {
		return out, fmt.Errorf("reading pull request #%d for landing: %w", number, err)
	}
	d, err := p.landHead(ctx, number, sha, &out)
	if err != nil {
		return refuse(err)
	}
	base, err := p.branchHash(ctx, out.PR.Base)
	if err != nil {
		return refuse(err)
	}
	// This host names the commit with the changes first.
	spec := url.PathEscape(sha) + ".." + url.PathEscape(base)
	paths, complete, err := p.diffPaths(ctx, spec)
	if err != nil {
		return refuse(err)
	}
	linear, err := p.linearFrom(ctx, sha, base)
	if err != nil {
		return refuse(err)
	}
	conflicts, more, err := landList[struct{}](ctx, p, p.landPath("/file-conflicts/"+spec))
	if err != nil {
		return refuse(fmt.Errorf("reading its conflicts: %w", err))
	}
	runs, err := p.statuses(ctx, sha)
	if err != nil {
		return refuse(err)
	}
	checks := gitprov.LandChecksOf(runs)
	baseHasChecks := false
	if checks == gitprov.LandChecksNone {
		if baseHasChecks, err = p.recentChecks(ctx, base); err != nil {
			return refuse(err)
		}
	}
	was := out.PR.Base
	if d, err = p.landHead(ctx, number, sha, &out); err != nil {
		return refuse(err)
	}
	if out.PR.Base != was {
		return refuse(fmt.Errorf("its base changed from %s to %s while it was read", was, out.PR.Base))
	}
	out.BaseSHA, out.Paths, out.PathsComplete, out.Checks, out.Failed = base, paths, complete && linear, checks, gitprov.FailedChecks(runs)
	out.ChecksMoving = checks == gitprov.LandChecksPending && gitprov.ChecksPending(runs)
	out.BaseWithoutChecks = checks == gitprov.LandChecksNone && !baseHasChecks
	out.Conflict = gitprov.LandConflictNone
	if len(conflicts) > 0 || more {
		out.Conflict = gitprov.LandConflictFound
	}
	out.Reviews = gitprov.LandReviewsNotReported
	for _, r := range d.Participants {
		if r.State == "changes_requested" {
			out.Reviews = gitprov.LandReviewsChangesRequested
		}
	}
	return out, nil
}

// landHead reads the pull request into out and refuses one that is not open at
// sha. The pull request names its head by 12 digits, which an author can make
// two commits share, so the source branch's full tip is what sha is held to.
func (p *Provider) landHead(ctx context.Context, number int, sha string, out *gitprov.LandRead) (pullDetail, error) {
	d, info, err := p.getPull(ctx, number)
	if err != nil {
		return d, err
	}
	out.PR, out.AuthorUUID = info, d.Author.uuid()
	out.Fork = !strings.EqualFold(info.SourceRepo, p.o.Workspace+"/"+p.o.Slug)
	moved := gitprov.CheckLandHead(info, sha)
	if moved != nil && (out.Fork || !errors.Is(moved, gitprov.ErrHeadMoved)) {
		return d, moved
	}
	if out.Fork {
		return d, errors.New("its head is in a fork, which this repository's credential cannot read")
	}
	// Until the tip is read no head is known: 12 digits read as another commit.
	out.PR.HeadSHA = ""
	tip, err := p.branchHash(ctx, info.SourceBranch)
	if err != nil {
		return d, cmp.Or(moved, err)
	}
	// Full also where it moved: making it a draft again names the head in full.
	out.PR.HeadSHA = tip
	if moved != nil {
		return d, moved
	}
	return d, gitprov.CheckExpectedHead(tip, sha)
}

func (p *Provider) landPath(suffix string) string {
	return "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug) + suffix
}

// diffPaths lists the paths that differ between spec's first commit and its
// merge base with the second, and whether the list is whole.
func (p *Provider) diffPaths(ctx context.Context, spec string) ([]string, bool, error) {
	type side struct {
		Path string `json:"path"`
	}
	files, more, err := landList[struct {
		Status string `json:"status"`
		Old    *side  `json:"old"`
		New    *side  `json:"new"`
	}](ctx, p, p.landPath("/diffstat/"+spec+"?topic=true&pagelen="+strconv.Itoa(listPageSize)))
	if err != nil {
		return nil, false, fmt.Errorf("reading its changed files: %w", err)
	}
	var paths []string
	for _, f := range files {
		var old, now string
		if f.Old != nil {
			old = f.Old.Path
		}
		if f.New != nil {
			now = f.New.Path
		}
		// Only an added file has no old path, and only a removed one no new path.
		if old == "" && f.Status != "added" || now == "" && f.Status != "removed" {
			return nil, false, fmt.Errorf("reading its changed files: a %q file has no path", f.Status)
		}
		if now != "" {
			paths = append(paths, now)
		}
		if old != "" && old != now {
			paths = append(paths, old)
		}
	}
	return paths, !more, nil
}

// statuses reads every build status reported at commit sha. Checks still
// refuses on this host: the ladder's gate is not what this read is for.
func (p *Provider) statuses(ctx context.Context, sha string) ([]gitprov.CheckRun, error) {
	list, more, err := landList[struct {
		State       string `json:"state"`
		Name        string `json:"name"`
		Key         string `json:"key"`
		Description string `json:"description"`
	}](ctx, p, p.landPath("/commit/"+url.PathEscape(sha)+"/statuses?pagelen="+strconv.Itoa(listPageSize)))
	if err == nil && more {
		err = fmt.Errorf("more than %d pages", landMaxPages)
	}
	if err != nil {
		return nil, fmt.Errorf("reading the checks at %s: %w", sha, err)
	}
	var runs []gitprov.CheckRun
	for _, s := range list {
		switch s.State {
		case "SUCCESSFUL":
			runs = append(runs, gitprov.CheckRun{Status: "completed", Conclusion: "success"})
		case "FAILED", "STOPPED":
			runs = append(runs, gitprov.CheckRun{Status: "completed", Conclusion: "failure", Name: cmp.Or(s.Name, s.Key), Output: s.Description})
		default:
			runs = append(runs, gitprov.CheckRun{Status: "in_progress"})
		}
	}
	return runs, nil
}

// recentChecks reports whether any of the latest commits up to base has a status.
func (p *Provider) recentChecks(ctx context.Context, base string) (bool, error) {
	commits, err := p.latestCommits(ctx, base, gitprov.LandBaseCommits)
	if err != nil {
		return false, err
	}
	for _, c := range commits {
		runs, err := p.statuses(ctx, c.Hash)
		if err != nil || len(runs) > 0 {
			return err == nil, err
		}
	}
	return false, nil
}

type landCommit struct {
	Hash    string `json:"hash"`
	Parents []struct {
		Hash string `json:"hash"`
	} `json:"parents"`
}

// latestCommits lists at most n commits, from rev back.
func (p *Provider) latestCommits(ctx context.Context, rev string, n int) ([]landCommit, error) {
	var page struct {
		Values []landCommit `json:"values"`
	}
	path := p.landPath("/commits/" + url.PathEscape(rev) + "?pagelen=" + strconv.Itoa(n))
	if err := p.api.Do(ctx, "GET", path, nil, &page); err != nil {
		return nil, fmt.Errorf("reading the latest commits of %s: %w", rev, err)
	}
	if len(page.Values) == 0 {
		return nil, fmt.Errorf("reading the latest commits of %s: the reply lists none", rev)
	}
	return page.Values, nil
}

// linearFrom reports whether head reaches a commit of base with no merge commit
// on the way.
//
// shortcut: it looks at the latest listPageSize commits of each, so a branch cut
// from an older base reads as not linear. Page on when that costs too many reviews.
func (p *Provider) linearFrom(ctx context.Context, head, base string) (bool, error) {
	ours, err := p.latestCommits(ctx, head, listPageSize)
	if err != nil {
		return false, err
	}
	theirs, err := p.latestCommits(ctx, base, listPageSize)
	if err != nil {
		return false, err
	}
	inBase, parents := map[string]bool{}, map[string][]string{}
	for _, c := range theirs {
		inBase[c.Hash] = true
	}
	for _, c := range ours {
		for _, parent := range c.Parents {
			parents[c.Hash] = append(parents[c.Hash], parent.Hash)
		}
	}
	at := head
	for range ours {
		if inBase[at] {
			return true, nil
		}
		if len(parents[at]) != 1 {
			return false, nil
		}
		at = parents[at][0]
	}
	return inBase[at], nil
}

// landList follows a listing to its end, or to landMaxPages, where more is true.
func landList[T any](ctx context.Context, p *Provider, path string) (all []T, more bool, err error) {
	for range landMaxPages {
		var page struct {
			Values []T    `json:"values"`
			Next   string `json:"next"`
		}
		if err := p.api.Do(ctx, "GET", path, nil, &page); err != nil {
			return nil, false, err
		}
		if page.Values == nil {
			return nil, false, errors.New("the reply carries no values")
		}
		all = append(all, page.Values...)
		if page.Next == "" {
			return all, false, nil
		}
		if path, err = p.api.PagePath(page.Next); err != nil {
			return nil, false, err
		}
	}
	return all, true, nil
}
