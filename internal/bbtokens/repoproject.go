package bbtokens

// The project of a repository, for admission by project pattern (R3): the key
// and UUID, read with one named token of any type.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// repoProjectReader is what coverage by project needs of the selector's
// resolver, beyond ProjectResolver.
type repoProjectReader interface {
	RepoProjectOf(ctx context.Context, canonical string, tok Name) (projectpolicy.RepoProject, error)
}

var _ repoProjectReader = (*ProjectLookup)(nil)

// RepoProjectOf answers canonical's project as tok sees it. A 403 or 404 is
// "in no project"; anything that keeps the question from being answered is an
// error. An answer is held per token, so one token never reads another's.
func (l *ProjectLookup) RepoProjectOf(ctx context.Context, canonical string, tok Name) (projectpolicy.RepoProject, error) {
	var none projectpolicy.RepoProject
	workspace, repo, err := splitCanonicalRepo(canonical)
	if err != nil {
		return none, err
	}
	var value string
	ok := false
	if l.tokens != nil {
		value, ok = l.tokens.Value(tok)
	}
	if !ok {
		return none, fmt.Errorf("bbtokens: the bundle holds no %s to read %s's project with", tok, canonical)
	}
	key := string(tok) + " " + canonical
	if e, ok := l.heldEntry(key); ok {
		return projectpolicy.RepoProject{Key: e.key, UUID: e.uuid}, nil
	}
	ans, status, err := l.ask(ctx, workspace, repo, value)
	if err != nil {
		return none, err
	}
	switch status {
	case http.StatusOK:
		if ans.Key == "" || ans.UUID == "" {
			return none, fmt.Errorf("bitbucket.org named no project for %s", canonical)
		}
		l.hold(key, ans.UUID, ans.Key)
		return ans, nil
	case http.StatusForbidden, http.StatusNotFound:
		l.Evict(canonical)
		return none, nil
	}
	return none, fmt.Errorf("bbtokens: bitbucket.org answered %d for %s's project lookup of %s", status, tok, canonical)
}

// tokenProjects is projectpolicy's resolver bound to one token.
type tokenProjects struct {
	resolver ProjectResolver
	tok      Name
}

func (t tokenProjects) RepoProject(ctx context.Context, canonical string) (projectpolicy.RepoProject, error) {
	r, ok := t.resolver.(repoProjectReader)
	if !ok {
		return projectpolicy.RepoProject{}, errors.New("bbtokens: this project lookup reads no project keys")
	}
	return r.RepoProjectOf(ctx, canonical, t.tok)
}

// Admission is the resolver every list but token coverage asks: canonical's
// project, read with the token sel would serve it with. No token covering it is
// "in no project"; a token that is held, broken or unconfirmed is an error.
func (l *ProjectLookup) Admission(sel Selector, snap Snapshot) projectpolicy.ProjectResolver {
	return admission{l, sel, snap}
}

type admission struct {
	lookup *ProjectLookup
	sel    Selector
	snap   Snapshot
}

func (a admission) RepoProject(ctx context.Context, canonical string) (projectpolicy.RepoProject, error) {
	choice, err := a.sel.Select(ctx, a.snap, canonical, false)
	if err != nil {
		var u *unconfirmed
		var r *Refusal
		if !errors.As(err, &u) && errors.As(err, &r) && r.Class == ClassNotCovered {
			return projectpolicy.RepoProject{}, nil
		}
		return projectpolicy.RepoProject{}, err
	}
	return a.lookup.RepoProjectOf(ctx, canonical, choice.Name)
}
