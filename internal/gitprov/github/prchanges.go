package github

import (
	"context"
	"fmt"
	"net/url"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// GitHub lists at most 3000 of a pull request's files and says nothing about
// the rest, so a listing that long is not known to be whole.
const (
	changesPage     = 100
	changesMaxPages = 30
	changesLimit    = changesPage * changesMaxPages
)

var _ gitprov.PRChangesReader = (*Provider)(nil)

// PRChanges implements gitprov.PRChangesReader. The files listing takes no
// commit and GitHub may serve a stale one, so the head is checked before the
// paging and after it, and every row must name it.
func (p *Provider) PRChanges(ctx context.Context, number int, expectedHeadSHA string) (gitprov.PRChanges, error) {
	var none gitprov.PRChanges
	refuse := func(err error) (gitprov.PRChanges, error) {
		return none, fmt.Errorf("reading the changed files of pull request #%d: %w", number, err)
	}
	changed := 0
	checkHead := func() error {
		d, _, err := p.getPull(ctx, number)
		if err != nil {
			return err
		}
		if err := gitprov.CheckExpectedHead(d.Head.SHA, expectedHeadSHA); err != nil {
			return fmt.Errorf("reading the changed files of pull request #%d: %w", number, err)
		}
		changed = d.ChangedFiles
		return nil
	}
	if err := checkHead(); err != nil {
		return none, err
	}
	var out gitprov.PRChanges
	path := p.repoPath(fmt.Sprintf("/pulls/%d/files?per_page=%d", number, changesPage))
	for page := 0; path != "" && page < changesMaxPages; page++ {
		var files []struct {
			Filename string `json:"filename"`
			Previous string `json:"previous_filename"`
			Status   string `json:"status"`
			Changes  int    `json:"changes"`
			Patch    string `json:"patch"`
			Contents string `json:"contents_url"`
		}
		next, err := p.api.DoPage(ctx, "GET", path, nil, &files)
		if err != nil {
			return refuse(err)
		}
		for _, f := range files {
			// A removed file has no contents at the head to name.
			if f.Status != "removed" {
				if err := gitprov.CheckExpectedHead(contentsRef(f.Contents), expectedHeadSHA); err != nil {
					return refuse(err)
				}
			}
			if f.Patch == "" && !(f.Status == "renamed" && f.Changes == 0) {
				out.PatchTruncated = true
			}
			out.Files = append(out.Files, gitprov.PRChange{Path: f.Filename, PreviousPath: f.Previous, Patch: f.Patch})
		}
		path = next
	}
	if err := checkHead(); err != nil {
		return none, err
	}
	out.Truncated = path != "" || len(out.Files) >= changesLimit || len(out.Files) != changed
	return out, nil
}

// contentsRef is the commit a file row's contents_url names, or "".
func contentsRef(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Query().Get("ref")
}
