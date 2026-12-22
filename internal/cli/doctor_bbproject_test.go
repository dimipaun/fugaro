package cli

//fugaro:labels doctor,access

import (
	"context"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func bbPinChecks(t *testing.T, pins projectpolicy.ProjectPins) map[string]string {
	t.Helper()
	// The service applies pins to a repository lookup, so a reused key is
	// "none" there and only the pin question shows the new UUID.
	useFakeProjects(t, &fakeProjects{keys: map[string]string{"bitbucket/ws/a": ""}, uuids: map[string]string{"ws/core": "uuid-new"}})
	lc := &localcfg.Config{Repos: map[string]localcfg.Repo{"ws/a": {Provider: "bitbucket"}}}
	got := map[string]string{}
	for _, c := range doctorProjectPins(context.Background(), newBBProjects(lc), lc, &projectpolicy.Policy{
		AllowRepos: []string{"bitbucket/ws/core/*"}, BitbucketProjectPins: pins}) {
		got[c.ID] = c.Problem
	}
	return got
}

func TestDoctorNamesUnpinnedProject(t *testing.T) {
	got := bbPinChecks(t, nil)
	if len(got) != 1 || !strings.Contains(got["bitbucket-project-unpinned"], "ws/core") {
		t.Fatalf("checks = %v, want the unpinned entry named", got)
	}
}

func TestDoctorNamesRepointedPin(t *testing.T) {
	got := bbPinChecks(t, projectpolicy.ProjectPins{"ws/core": "uuid-old"})
	if len(got) != 1 || !strings.Contains(got["bitbucket-project-repointed"], "ws/core") {
		t.Fatalf("checks = %v, want the repointed pin named", got)
	}
}

func TestUserLsProjectPattern(t *testing.T) {
	const in, out = "bitbucket/ws/a", "bitbucket/ws/b"
	useFakeProjects(t, &fakeProjects{keys: map[string]string{in: "core", out: "archive"}})
	const user = "user:dev@example.com"
	allow := []string{"bitbucket/ws/core/*"}
	grants := []accesslib.Grant{{User: user, Role: accesslib.RoleOperator,
		Scope: accesslib.Scope{Kind: accesslib.ScopeRepos, Repos: allow}}}
	lc, ctx := &localcfg.Config{}, context.Background()
	projects := newBBProjects(lc)
	if got := userLsGrants(ctx, projects, nil, grants, []string{in, out})[0].Known; !slices.Equal(got, []string{in}) {
		t.Errorf("known matches = %v, want only %s", got, in)
	}
	for repo, want := range map[string]bool{in: true, out: false} {
		var doc userLsDoc
		admitted, err := doc.effectiveIn(ctx, projects, lc, grants, allow, nil, repo)
		if err != nil || admitted != want || (len(doc.Effective) == 1) != want {
			t.Errorf("%s: admitted %v, %v, effective %v; want %v", repo, admitted, err, doc.Effective, want)
		}
	}
}
