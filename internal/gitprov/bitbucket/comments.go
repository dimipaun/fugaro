package bitbucket

// The follow-up reads of a pull request's comments. The shapes follow
// Bitbucket Cloud's documentation:
//
//   - comments: https://developer.atlassian.com/cloud/bitbucket/rest/api-group-pullrequests/#api-repositories-workspace-repo-slug-pullrequests-pull-request-id-comments-get
//   - paging (the body's "next"): https://developer.atlassian.com/cloud/bitbucket/rest/intro/#pagination
//   - the token's user: https://developer.atlassian.com/cloud/bitbucket/rest/api-group-users/#api-user-get
//
// and were checked against the live API (testdata/recorded/follow_up_reads.json,
// replayed by TestRecordedFollowUpReads): user.uuid, user.account_id
// (<digits>:<uuid>) and user.display_name; deleted and pending, always
// present; a reply's parent and its own inline field; "resolution": {} on
// a resolved thread's first comment and absent elsewhere; inline's from,
// to and path. GET /user answers a repository access token with HTTP 403,
// so that token names no account and a comment it wrote comes back
// SelfKnown false; the node's identity set (T13) can still mark a comment
// as Fugaro's own (Self), but a repository token contributes no member to
// it (R14), so a run holding one can still be unable to tell its own
// comments apart. Not seen live: an outdated comment (a current one's inline has
// no outdated field), a deleted or pending one, a reply without an inline
// field, and a second page ("next").

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// maxPages bounds a listing (eachPage): one with more pages than this is
// refused rather than read without end.
const maxPages = 20

// user is an account in a Bitbucket response; null for a deleted one.
type user struct {
	Type        string `json:"type"` // app_user is a bot
	UUID        string `json:"uuid"`
	AccountID   string `json:"account_id"`
	DisplayName string `json:"display_name"`
}

func (u *user) accountID() string {
	if u == nil {
		return ""
	}
	return u.AccountID
}

func (u *user) uuid() string {
	if u == nil {
		return ""
	}
	return u.UUID
}

func (u *user) bot() bool { return u != nil && u.Type == "app_user" }

func (u *user) displayName() string {
	if u == nil {
		return ""
	}
	return u.DisplayName
}

// inline is where an inline comment sits: To is the line in the new
// file, From the line in the old one (for a removed line); either may be
// null.
type inline struct {
	Path     string `json:"path"`
	From     *int   `json:"from"`
	To       *int   `json:"to"`
	Outdated bool   `json:"outdated"` // absent on a current comment; an outdated one is not seen live
}

func (in *inline) line() int {
	switch {
	case in.To != nil:
		return *in.To
	case in.From != nil:
		return *in.From
	}
	return 0
}

type comment struct {
	ID        int       `json:"id"`
	CreatedOn time.Time `json:"created_on"`
	Content   struct {
		Raw string `json:"raw"`
	} `json:"content"`
	User    *user   `json:"user"`
	Inline  *inline `json:"inline"`
	Deleted bool    `json:"deleted"`
	Pending bool    `json:"pending"` // an unpublished draft comment
	Parent  *struct {
		ID int `json:"id"`
	} `json:"parent"`
	// Resolution is set on a resolved thread's first comment (live, as
	// an empty object: {}), and absent (or null) otherwise.
	Resolution json.RawMessage `json:"resolution"`
	Links      struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

func (c *comment) resolved() bool {
	return len(c.Resolution) > 0 && string(c.Resolution) != "null"
}

// selfUser returns the uuid of the token's user, reading it with GET /user
// the first time. known is false when the API refused to say (a 4xx, such
// as a 403 for a token that may not read its user): that answer is kept
// for the Provider's lifetime and warned about once. Any other failure (a
// 5xx, a network error, a cancelled context) is returned and not kept, so
// the next listing tries again: a blip must not make every comment look
// like someone else's.
func (p *Provider) selfUser(ctx context.Context) (uuid string, known bool, err error) {
	p.identityMu.Lock()
	defer p.identityMu.Unlock()
	if p.identityDone {
		return p.selfUUID, p.selfUUID != "", nil
	}
	var u user
	err = p.api.Do(ctx, "GET", "/user", nil, &u)
	var se *httpjson.StatusError
	switch {
	case err == nil && u.UUID != "":
		p.identityDone, p.selfUUID = true, u.UUID
	case err == nil:
		p.identityDone = true
		p.o.Warn("bitbucket: the token's user (GET /user) has no uuid; Fugaro's own comments can't be told apart from others")
	case errors.As(err, &se) && se.Status >= 400 && se.Status < 500 &&
		se.Status != http.StatusRequestTimeout && se.Status != http.StatusTooManyRequests:
		p.identityDone = true
		p.o.Warn(fmt.Sprintf("bitbucket: could not read the token's user (GET /user): %v; Fugaro's own comments can't be told apart from others", err))
	default:
		return "", false, fmt.Errorf("reading the token's user: %w", err)
	}
	return p.selfUUID, p.selfUUID != "", nil
}

// ownIdentities is Fugaro's own account UUIDs on this provider: the node's
// identity set (T13, F20), plus the token's own user when GET /user named
// one. A comment is the run's own when its author is any member, never on a
// display name or an account_id, which two accounts may share (a second
// token of the same workspace has its own uuid and its own app account).
// The set can be partial and can be empty: a repository access token has no
// identity at that endpoint (R14), so nothing here is an error.
func (p *Provider) ownIdentities(selfUUID string) map[string]bool {
	own := make(map[string]bool, len(p.o.OwnIdentities)+1)
	for _, id := range p.o.OwnIdentities {
		if id != "" {
			own[id] = true
		}
	}
	if selfUUID != "" {
		own[selfUUID] = true
	}
	return own
}

// Comments implements gitprov.Provider: every published comment on the
// pull request, oldest first. Bitbucket has no review summaries, so no
// comment is a gitprov.CommentReview. Collaborator is always true:
// Bitbucket has no author association, and followup.trusted is its only
// author rule.
func (p *Provider) Comments(ctx context.Context, number int) ([]gitprov.Comment, error) {
	if number <= 0 {
		return nil, fmt.Errorf("listing the comments of pull request #%d: not a pull request number", number)
	}
	var selfUUID string
	var known bool
	if !p.person {
		var err error
		if selfUUID, known, err = p.selfUser(ctx); err != nil {
			return nil, fmt.Errorf("listing the comments of pull request #%d: %w", number, err)
		}
	}
	// The set names the project's identities (T13, F20), so a comment by any
	// member is the run's own even where the one token's GET /user cannot say
	// so. SelfKnown answers a different question -- can this run tell its own
	// comments apart? -- and is claimed only where that holds: GET /user must
	// have named an account, and the set must not be known to be missing one
	// (OwnIdentitiesPartial). A node holding a repository access token's
	// record has no identity to name for it (R14), and the proxy picks the
	// token per request (D2355): the read GET /user answers and the write that
	// posts a comment can be served by different tokens, with a wider one
	// standing in when a narrower is throttled or broken (R12). A comment
	// outside the set may then be the run's own all the same, and marking it
	// SelfKnown would shut the markers-from-anyone fallback that FugaroRuns,
	// checkStale and reportPosted rest on.
	own := p.ownIdentities(selfUUID)
	selfKnown := known && !p.o.OwnIdentitiesPartial
	list, err := p.listComments(ctx, number)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*comment, len(list))
	for i := range list {
		byID[list[i].ID] = &list[i]
	}
	out := make([]gitprov.Comment, 0, len(list))
	for i := range list {
		c := &list[i]
		if c.Pending {
			continue // an unpublished draft, visible to its author only
		}
		root := threadRoot(c, byID)
		cm := gitprov.Comment{
			ID: strconv.Itoa(c.ID), Kind: gitprov.CommentGeneral,
			Author: c.User.displayName(), AuthorID: c.User.accountID(), Collaborator: true,
			AuthorUUID: c.User.uuid(), Bot: c.User.bot(),
			Self:      own[c.User.uuid()],
			SelfKnown: selfKnown,
			Deleted:   c.Deleted,
			Body:      c.Content.Raw, CreatedAt: c.CreatedOn.UTC(), URL: c.Links.HTML.Href,
		}
		// A reply belongs to its thread: one without an inline field of
		// its own takes its thread's.
		in := c.Inline
		if in == nil {
			in = root.Inline
		}
		if in != nil {
			cm.Kind, cm.Path, cm.Line, cm.Outdated = gitprov.CommentInline, in.Path, in.line(), in.Outdated
			cm.Resolved = c.resolved() || root.resolved()
		}
		out = append(out, cm)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// threadRoot follows c's parent chain to the first comment of its thread.
// A parent missing from the listing ends the chain where it is; a loop
// (which the API should never return) ends it too.
func threadRoot(c *comment, byID map[int]*comment) *comment {
	seen := map[int]bool{c.ID: true}
	for c.Parent != nil {
		parent, ok := byID[c.Parent.ID]
		if !ok || seen[parent.ID] {
			break
		}
		seen[parent.ID] = true
		c = parent
	}
	return c
}

// listComments reads every page of the pull request's comments.
func (p *Provider) listComments(ctx context.Context, number int) ([]comment, error) {
	var all []comment
	err := eachPage(ctx, p.api, p.prPath(fmt.Sprintf("/%d/comments?pagelen=100", number)), func(page []comment) error {
		all = append(all, page...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing the comments of pull request #%d: %w", number, err)
	}
	return all, nil
}

// eachPage hands each page's values to each (nil when the answer has none),
// following the body's "next" only on the API's own scheme and host, and at
// most maxPages pages. A failed request's error is returned as it is.
func eachPage[T any](ctx context.Context, api *httpjson.Client, path string, each func([]T) error) error {
	for range maxPages {
		var page struct {
			Values []T    `json:"values"`
			Next   string `json:"next"`
		}
		if err := api.Do(ctx, "GET", path, nil, &page); err != nil {
			return err
		}
		if err := each(page.Values); err != nil {
			return err
		}
		if page.Next == "" {
			return nil
		}
		var err error
		if path, err = api.PagePath(page.Next); err != nil {
			return err
		}
	}
	return fmt.Errorf("more than %d pages", maxPages)
}
