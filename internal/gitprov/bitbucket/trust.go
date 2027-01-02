package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/gitproxy"
)

// HostTrust implements gitprov.TrustReader: an author counts when they are a
// default reviewer of the repository, its own or one its project gives it.
// https://developer.atlassian.com/cloud/bitbucket/rest/api-group-pullrequests/#api-repositories-workspace-repo-slug-effective-default-reviewers-get
func (p *Provider) HostTrust(ctx context.Context, comments []gitprov.Comment) (gitprov.HostTrust, error) {
	// A bot, by any of its comments, and an author with no ID never count.
	skip := map[string]bool{"": true}
	for _, c := range comments {
		if c.Bot {
			skip[c.AuthorID] = true
		}
	}
	var out gitprov.HostTrust
	if !slices.ContainsFunc(comments, func(c gitprov.Comment) bool { return !skip[c.AuthorID] }) {
		return out, nil
	}
	path := "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug) + "/effective-default-reviewers?pagelen=100"
	uuids, ids := map[string]bool{}, map[string]bool{}
	err := eachPage(ctx, p.api, path, func(page []struct {
		User *user `json:"user"`
	}) error {
		if page == nil {
			return errors.New("the answer lists no reviewers")
		}
		for _, r := range page {
			if !r.User.bot() {
				uuids[r.User.uuid()], ids[r.User.accountID()] = true, true
			}
		}
		return nil
	})
	if err != nil {
		if out.Refused = reviewersRefused(err); out.Refused == "" {
			return gitprov.HostTrust{}, fmt.Errorf("reading the repository's default reviewers: %w", err)
		}
	}
	out.Reasons = map[string]string{}
	for _, c := range comments {
		if !skip[c.AuthorID] && (ids[c.AuthorID] || c.AuthorUUID != "" && uuids[c.AuthorUUID]) {
			out.Reasons[c.AuthorID] = gitprov.ReasonDefaultReviewer
		}
	}
	return out, nil
}

// reviewersRefused is the line for a definite refusal, and "" for any other failure.
func reviewersRefused(err error) string {
	// Not errors.As: a failed token mint may wrap a StatusError of its own.
	se, ok := err.(*httpjson.StatusError)
	if !ok {
		return ""
	}
	// The credentials service names its own refusals in a string; Bitbucket's
	// "error" is an object, which does not decode.
	var service struct{ Error, Message string }
	fromService := json.Unmarshal([]byte(se.Body), &service) == nil && service.Error != ""
	switch {
	case (se.Status == http.StatusForbidden || se.Status == http.StatusNotFound) && !fromService:
		return fmt.Sprintf("the read of the default reviewers was refused (HTTP %d)", se.Status)
	case se.Status == http.StatusBadRequest && fromService && strings.HasSuffix(service.Message, " "+gitproxy.ReasonCallNotAllowed):
		return "the credentials service does not serve default reviewers to this run (HTTP 400)"
	}
	return ""
}
