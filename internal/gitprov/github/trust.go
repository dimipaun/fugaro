package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// maxTrustReads is how many authors one HostTrust asks about, a request each.
const maxTrustReads = 50

// HostTrust implements gitprov.TrustReader: an author counts when GitHub says
// their account can write to the repository.
// https://docs.github.com/en/rest/collaborators/collaborators#get-repository-permissions-for-a-user
func (p *Provider) HostTrust(ctx context.Context, comments []gitprov.Comment) (gitprov.HostTrust, error) {
	authors := trustAuthors(comments)
	var out gitprov.HostTrust
	if len(authors) > maxTrustReads {
		out.NotAsked = len(authors) - maxTrustReads
		authors = authors[:maxTrustReads]
	}
	out.Reasons = map[string]string{}
	for _, a := range authors {
		var answer struct {
			Permission string    `json:"permission"` // maintain reads as write, triage as read
			User       *restUser `json:"user"`
		}
		err := p.api.Do(ctx, "GET", p.repoPath("/collaborators/"+url.PathEscape(a.Author)+"/permission"), nil, &answer)
		// Not errors.As: a failed token mint wraps a StatusError of its own,
		// which says nothing about this author.
		if se, ok := err.(*httpjson.StatusError); ok {
			if se.Status == http.StatusNotFound {
				continue
			}
			if se.Status == http.StatusForbidden && !rateLimited(se) {
				out.Refused = "GitHub refused to say who can write (HTTP 403); the App needs Metadata: read"
				return out, nil
			}
		}
		if err == nil && answer.Permission == "" {
			err = errors.New("the answer names no permission")
		}
		if err != nil {
			return gitprov.HostTrust{}, fmt.Errorf("reading whether %s can write to the repository: %w", a.Author, err)
		}
		// The ID too: a login given up by one account can be taken by another.
		if (answer.Permission == "write" || answer.Permission == "admin") && answer.User.id() == a.AuthorID {
			out.Reasons[a.AuthorID] = gitprov.ReasonWriteAccess
		}
	}
	return out, nil
}

// trustAuthors is each author to ask about once, as their newest comment names
// them: collaborators first, so strangers cannot push one past the cap, then
// the newest.
func trustAuthors(comments []gitprov.Comment) []gitprov.Comment {
	byID := map[string]int{}
	var authors []gitprov.Comment
	for _, c := range comments {
		if c.AuthorID == "" {
			continue
		}
		i, seen := byID[c.AuthorID]
		if !seen {
			byID[c.AuthorID] = len(authors)
			authors = append(authors, c)
			continue
		}
		collaborator, bot := authors[i].Collaborator || c.Collaborator, authors[i].Bot || c.Bot
		if c.CreatedAt.After(authors[i].CreatedAt) {
			authors[i] = c
		}
		authors[i].Collaborator, authors[i].Bot = collaborator, bot
	}
	authors = slices.DeleteFunc(authors, func(c gitprov.Comment) bool { return c.Bot })
	slices.SortStableFunc(authors, func(a, b gitprov.Comment) int {
		if a.Collaborator != b.Collaborator {
			if a.Collaborator {
				return -1
			}
			return 1
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return authors
}
