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
	MergeDraftRefused = "draft-refused" // Bitbucket answered a draft change with a refusal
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
	// Record runs once every check has passed, right before the write; its
	// error writes nothing.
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
	if !w.full() {
		return refuse(MergeBadCall, nil)
	}
	queued, err := p.mergeQueue(ctx, w.Base)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	merged := false
	if _, err := p.recheck(ctx, w, func(info gitprov.PRInfo) string {
		switch {
		case info.State == gitprov.PRMerged:
			merged = true
			return MergeNotOpen
		case info.State == gitprov.PROpen && info.Draft:
			return MergeDraft
		case info.State == gitprov.PROpen && queued:
			return MergeQueued
		}
		return ""
	}); merged {
		return gitprov.MergeAlready, nil
	} else if err != nil {
		return "", err
	}
	if err := w.Record(); err != nil {
		return refuse(MergeUnrecorded, err)
	}
	var answer struct {
		ID    int    `json:"id"`
		State string `json:"state"`
	}
	status, err := p.api.DoStatus(ctx, http.MethodPost, p.prPath(fmt.Sprintf("/%d/merge", w.Number)), nil, &answer)
	var se *httpjson.StatusError
	switch {
	case status == http.StatusAccepted:
		return gitprov.MergeStarted, nil
	case err == nil && answer.ID == w.Number && answer.State == "MERGED":
		return gitprov.MergeDone, nil
	case !errors.As(err, &se) || se.Status < 400 || se.Status > 499 || se.Status == http.StatusRequestTimeout:
		return gitprov.MergeUnknown, nil
	}
	return refuse(writeRefusal(se, MergeHostRefused), err)
}

// DraftRechecked marks one pull request ready, or makes it a draft again, if it
// is still what w says. Like the merge it reads the head just before, and a push
// landing in between is not caught. It writes nothing, and records nothing, when
// the pull request is that already. An error is always a *MergeRefusal.
func (p *Provider) DraftRechecked(ctx context.Context, w MergeWant, draft bool) error {
	refuse := func(reason string, err error) error { return &MergeRefusal{Reason: reason, Err: err} }
	if !w.full() {
		return refuse(MergeBadCall, nil)
	}
	d, err := p.recheck(ctx, w, func(gitprov.PRInfo) string { return "" })
	if err != nil {
		return err
	}
	if d.isDraft() == draft {
		return nil
	}
	if err := w.Record(); err != nil {
		return refuse(MergeUnrecorded, err)
	}
	_, err = p.update(ctx, d.pullRequest, draft)
	var se *httpjson.StatusError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &se) || se.Status < 400 || se.Status > 499 || se.Status == http.StatusRequestTimeout:
		// It may be done: the caller reads the pull request again.
		return refuse(MergeUnread, err)
	}
	return refuse(writeRefusal(se, MergeDraftRefused), err)
}

func (w MergeWant) full() bool {
	return w.Number > 0 && w.Base != "" && w.Branch != "" && len(w.Head) == 40 && strings.Trim(w.Head, "0123456789abcdef") == "" && w.Record != nil
}

// writeRefusal is the word for a 4xx answer to a write; other is any but a
// permission or a limit.
func writeRefusal(se *httpjson.StatusError, other string) string {
	switch se.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return MergeNotPermitted
	case http.StatusTooManyRequests:
		return MergeRateLimited
	}
	return other
}

// recheck reads the pull request and the tip of its branch, and refuses one that
// is not what w says or that also names a reason against.
func (p *Provider) recheck(ctx context.Context, w MergeWant, also func(gitprov.PRInfo) string) (pullDetail, error) {
	refuse := func(reason string, err error) (pullDetail, error) {
		return pullDetail{}, &MergeRefusal{Reason: reason, Err: err}
	}
	self, _, err := p.selfUser(ctx)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	d, info, err := p.getPull(ctx, w.Number)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	why := also(info)
	switch {
	case info.State != gitprov.PROpen:
		return refuse(MergeNotOpen, nil)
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
	case why != "":
		return refuse(why, nil)
	}
	// The pull request names its head by 12 digits, which two commits can share.
	tip, err := p.branchHash(ctx, w.Branch)
	if err != nil {
		return refuse(MergeUnread, err)
	}
	if tip != w.Head {
		return refuse(MergeHeadMoved, nil)
	}
	return d, nil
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
