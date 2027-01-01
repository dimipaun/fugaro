package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
)

// maxCollaboratorPages bounds the listing: 2000 accounts.
const maxCollaboratorPages = 20

// ErrTooManyCollaborators is the listing refused at maxCollaboratorPages.
var ErrTooManyCollaborators = errors.New("more than 2000 collaborators")

// Collaborator is a person with access to a repository. Name is empty where
// GitHub gives the login alone.
type Collaborator struct{ ID, Handle, Name string }

// Collaborators lists the people with access to o's repository, as the App,
// with a token for that one repository that holds Metadata: read alone.
// https://docs.github.com/en/rest/collaborators/collaborators#list-repository-collaborators
func Collaborators(ctx context.Context, o Options) ([]Collaborator, error) {
	token, _, err := MintInstallationToken(ctx, o, appRepoPermissions)
	if err != nil {
		return nil, err
	}
	api, o := appClient(o)
	api.Auth = func(context.Context) (string, error) { return "Bearer " + token, nil }
	var out []Collaborator
	path := fmt.Sprintf("/repos/%s/%s/collaborators?per_page=%d", url.PathEscape(o.Owner), url.PathEscape(o.Repo), listingPageSize)
	for range maxCollaboratorPages {
		var page []struct {
			restUser
			Name string `json:"name"`
		}
		next, err := api.DoPage(ctx, "GET", path, nil, &page)
		if err != nil {
			return nil, fmt.Errorf("listing the collaborators: %w", err)
		}
		for _, u := range page {
			if u.id() != "" && u.Type != "Bot" {
				out = append(out, Collaborator{ID: u.id(), Handle: u.Login, Name: u.Name})
			}
		}
		if next == "" {
			return out, nil
		}
		path = next
	}
	return nil, ErrTooManyCollaborators
}
