package bitbucket

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
)

const (
	// peoplePageSize is the largest page Bitbucket serves of pull requests.
	peoplePageSize = 50
	// maxPeoplePages makes it the latest 200 pull requests.
	maxPeoplePages = 4
)

// Person is a person's Bitbucket account. They chose Handle and Name themselves.
type Person struct{ ID, Handle, Name string }

// account is a user as the two listings below show one.
type account struct {
	Type        string `json:"type"` // app_user is a bot
	AccountID   string `json:"account_id"`
	Nickname    string `json:"nickname"`
	DisplayName string `json:"display_name"`
}

// people collects accounts, each once, without bots and accounts with no ID.
type people struct {
	seen map[string]bool
	list []Person
}

func (p *people) add(a account) {
	if a.AccountID == "" || a.Type == "app_user" || p.seen[a.AccountID] {
		return
	}
	if p.seen == nil {
		p.seen = map[string]bool{}
	}
	p.seen[a.AccountID] = true
	p.list = append(p.list, Person{ID: a.AccountID, Handle: a.Nickname, Name: a.DisplayName})
}

// WorkspaceMembers lists the people of o's workspace. It needs a token with the
// account scope, which only a workspace token can have.
// https://developer.atlassian.com/cloud/bitbucket/rest/api-group-workspaces/#api-workspaces-workspace-members-get
func WorkspaceMembers(ctx context.Context, o ListOptions) ([]Person, error) {
	var out people
	path := "/workspaces/" + url.PathEscape(o.Workspace) + "/members?pagelen=" + strconv.Itoa(listPageSize)
	more, err := walkPages(ctx, o, path, maxListPages, func(m struct {
		User account `json:"user"`
	}) {
		out.add(m.User)
	})
	if err == nil && more {
		err = ErrListTooLong
	}
	if err != nil {
		return nil, fmt.Errorf("listing the members of %s: %w", o.Workspace, err)
	}
	return out.list, nil
}

// PullRequestPeople lists the authors, reviewers and participants of the latest
// 200 pull requests of o's repository slug, and whether the repository is public.
// https://developer.atlassian.com/cloud/bitbucket/rest/api-group-pullrequests/#api-repositories-workspace-repo-slug-pullrequests-get
func PullRequestPeople(ctx context.Context, o ListOptions, slug string) (list []Person, public bool, err error) {
	repo := "/repositories/" + url.PathEscape(o.Workspace) + "/" + url.PathEscape(slug)
	var about struct {
		// Absent reads as public, the careful answer.
		Private bool `json:"is_private"`
	}
	if err := listClient(o).Do(ctx, "GET", repo, nil, &about); err != nil {
		return nil, false, fmt.Errorf("reading whether %s/%s is public: %w", o.Workspace, slug, err)
	}
	q := url.Values{
		"state":   {"OPEN", "MERGED", "DECLINED"},
		"sort":    {"-created_on"},
		"pagelen": {strconv.Itoa(peoplePageSize)},
		"fields":  {"+values.participants,+values.reviewers"},
	}
	var out people
	_, err = walkPages(ctx, o, repo+"/pullrequests?"+q.Encode(), maxPeoplePages, func(pr struct {
		Author       account   `json:"author"`
		Reviewers    []account `json:"reviewers"`
		Participants []struct {
			User account `json:"user"`
		} `json:"participants"`
	}) {
		out.add(pr.Author)
		for _, r := range pr.Reviewers {
			out.add(r)
		}
		for _, p := range pr.Participants {
			out.add(p.User)
		}
	})
	if err != nil {
		return nil, false, fmt.Errorf("listing the pull requests of %s/%s: %w", o.Workspace, slug, err)
	}
	return out.list, !about.Private, nil
}
