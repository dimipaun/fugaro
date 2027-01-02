package creds

import (
	"context"
	"strings"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// PersonCheckAccount is one person's account on a git host. Handle and Name are
// what the host shows, and on Bitbucket the person chose both.
type PersonCheckAccount struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
	Name   string `json:"name,omitempty"`
}

// GitAccounts is the accounts of a repository's host. Partial means people may
// be missing; Public that the repository is, so with Partial anyone may be listed.
type GitAccounts struct {
	List            []PersonCheckAccount
	Partial, Public bool
}

// GitAccounts lists the accounts of repository's host, for a project admin.
// repository is canonical: "<provider>/<owner>/<name>".
func (s *ServicePersonCheck) GitAccounts(ctx context.Context, repository string) (GitAccounts, error) {
	ans, err := s.call(ctx, PersonCheckRequest{Check: PersonCheckGitAccounts, Repository: repository})
	return GitAccounts{List: ans.Accounts, Partial: ans.Partial, Public: ans.Public}, err
}

func canonicalRepoShape(repo string) bool {
	provider, name, _ := strings.Cut(repo, "/")
	c, err := projectpolicy.Canonical(provider, name)
	return err == nil && c == repo
}
