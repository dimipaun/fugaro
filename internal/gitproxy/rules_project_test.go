package gitproxy

import (
	"context"
	"errors"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type projectsBy map[string]string

func (p projectsBy) RepoProject(_ context.Context, canonical string) (projectpolicy.RepoProject, error) {
	key, ok := p[canonical]
	if !ok {
		return projectpolicy.RepoProject{}, errors.New("lookup failed")
	}
	return projectpolicy.RepoProject{Key: key}, nil
}

func TestGitProxyDecideProjectPattern(t *testing.T) {
	const own, sibling, old = "bitbucket/acme/app", "bitbucket/acme/lib", "bitbucket/acme/old"
	block := &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/core/*"}, Proxy: true}
	r := projectsBy{own: "CORE", sibling: "CORE", old: "ARCHIVE"}
	id := Identity{ContextRepos: []string{sibling, old}}
	decide := func(repo string) (Verdict, error) {
		return DecideIn(context.Background(), r, nil, Request{Kind: KindFetch, Repo: repo}, id, own, block)
	}
	for _, repo := range []string{own, sibling} {
		if v, err := decide(repo); !v.Allow || err != nil {
			t.Errorf("%s = %+v, %v", repo, v, err)
		}
	}
	if v, err := decide(old); v.Allow || err != nil || v.Reason != ReasonNotAdmitted {
		t.Errorf("another project = %+v, %v", v, err)
	}
	if v := Decide(Request{Kind: KindFetch, Repo: own}, id, own, block); v.Allow {
		t.Error("Decide, with no resolver, admitted by a project pattern")
	}
	delete(r, own)
	if v, err := decide(own); v.Allow || err == nil {
		t.Errorf("failed lookup = %+v, %v", v, err)
	}
}
