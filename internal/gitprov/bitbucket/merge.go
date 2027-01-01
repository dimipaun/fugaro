package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// MergeRefusal is a merge MergeRechecked did not make: nothing was merged.
// Reason is one of the words below and Err, where there is one, the read or the
// host's answer behind it.
type MergeRefusal struct {
	Reason string
	Err    error
}

const (
	MergeBadCall      = "bad-call"      // an expected value is empty or abbreviated
	MergeUnread       = "unread"        // a fact the merge depends on could not be read
	MergeNotOpen      = "not-open"      // declined or superseded
	MergeDraft        = "draft"         // still a draft
	MergeHeadMoved    = "head-moved"    // the head is another commit
	MergeBaseChanged  = "base-changed"  // it targets another branch
	MergeOtherBranch  = "other-branch"  // it comes from another branch
	MergeFork         = "fork"          // its head is in another repository, or in none named
	MergeOtherAuthor  = "other-author"  // none of Fugaro's own accounts opened it
	MergeQueued       = "merge-queue"   // the base has a merge queue, which merges later
	MergeHostRefused  = "host-refused"  // Bitbucket answered the merge with a refusal
	MergeRateLimited  = "rate-limited"  // Bitbucket's own limit, which passes; the service's word for its own
	MergeNotPermitted = "not-permitted" // the token may not merge
	MergeUnrecorded   = "unaudited"     // MergeWant.Record failed
)

func (e *MergeRefusal) Error() string {
	if e.Err == nil {
		return "nothing was merged: " + e.Reason
	}
	return "nothing was merged: " + e.Reason + ": " + e.Err.Error()
}

func (e *MergeRefusal) Unwrap() error { return e.Err }

// MergeWant is what the pull request must still be, each value in full.
type MergeWant struct {
	Number             int
	Head, Base, Branch string
	// Record runs once every check has passed, right before the merge; its
	// error merges nothing.
	Record func() error
}

// MergeRechecked merges one pull request if it is still what w says. Bitbucket's
// merge takes no expected head, so the head is read just before it, and a push
// landing in between is merged (D4981). The slow reads come first to keep that
// gap to two calls. An error is always a *MergeRefusal.
func (p *Provider) MergeRechecked(ctx context.Context, w MergeWant) (gitprov.MergeOutcome, error) {
	refuse := func(reason string, err error) (gitprov.MergeOutcome, error) {
		return "", &MergeRefusal{Reason: reason, Err: err}
	}
	if w.Number <= 0 || w.Base == "" || w.Branch == "" || len(w.Head) != 40 || strings.Trim(w.Head, "0123456789abcdef") != "" || w.Record == nil {
		return refuse(MergeBadCall, nil)
	}
	self, _, err := p.selfUser(ctx)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	queued, err := p.mergeQueue(ctx, w.Base)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	d, info, err := p.getPull(ctx, w.Number)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	switch {
	case info.State == gitprov.PRMerged:
		return gitprov.MergeAlready, nil
	case info.State != gitprov.PROpen:
		return refuse(MergeNotOpen, nil)
	case info.Draft:
		return refuse(MergeDraft, nil)
	case !strings.EqualFold(info.SourceRepo, p.o.Workspace+"/"+p.o.Slug):
		return refuse(MergeFork, nil)
	case info.SourceBranch != w.Branch:
		return refuse(MergeOtherBranch, nil)
	case info.Base != w.Base:
		return refuse(MergeBaseChanged, nil)
	case !p.ownIdentities(self)[d.Author.uuid()]:
		return refuse(MergeOtherAuthor, nil)
	case !gitprov.SameCommit(info.HeadSHA, w.Head):
		return refuse(MergeHeadMoved, nil)
	case queued:
		return refuse(MergeQueued, nil)
	}
	// The pull request names its head by 12 digits, which two commits can share.
	tip, err := p.branchHash(ctx, w.Branch)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	if tip != w.Head {
		return refuse(MergeHeadMoved, nil)
	}
	if err := w.Record(); err != nil {
		return refuse(MergeUnrecorded, err)
	}
	var merged struct {
		ID    int    `json:"id"`
		State string `json:"state"`
	}
	status, err := p.api.DoStatus(ctx, http.MethodPost, p.prPath(fmt.Sprintf("/%d/merge", w.Number)), nil, &merged)
	var se *httpjson.StatusError
	switch {
	case status == http.StatusAccepted:
		return gitprov.MergeStarted, nil
	case err == nil && merged.ID == w.Number && merged.State == "MERGED":
		return gitprov.MergeDone, nil
	case !errors.As(err, &se) || se.Status < 400 || se.Status > 499 || se.Status == http.StatusRequestTimeout:
		return gitprov.MergeUnknown, nil
	case se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden:
		return refuse(MergeNotPermitted, err)
	case se.Status == http.StatusTooManyRequests:
		return refuse(MergeRateLimited, err)
	}
	return refuse(MergeHostRefused, err)
}

// mergeQueue reports whether base has a merge queue in use. A queue merges the
// pull request later, at whatever its head is by then.
func (p *Provider) mergeQueue(ctx context.Context, base string) (bool, error) {
	queues, more, err := landList[struct {
		State string `json:"state"`
	}](ctx, p, p.landPath("/merge-queues?"+url.Values{"target_branch": {base}}.Encode()))
	if err != nil {
		return false, fmt.Errorf("reading the merge queues of the base: %w", err)
	}
	for _, q := range queues {
		if q.State != "INACTIVE" {
			return true, nil
		}
	}
	return more, nil
}
