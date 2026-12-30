package credsvc

import (
	"context"
	"errors"
	"net/http"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func TestTicketProjectPattern(t *testing.T) {
	answer := &repoAnswer{status: http.StatusOK} // CORE
	policy, newServer := projectServer(t, answer)
	check := scopeCheck(LaunchScopeConfig{Policy: policy, Records: &scopeRecords{found: true, grants: []accesslib.Grant{
		scopeGrant(t, "user:op@example.com", accesslib.RoleOperator, "bitbucket/acme/core/*"),
	}}})
	ask := scopeAsk("20261222-120000-abcd")
	ask.Repo, ask.Slug = inCore, mustSlug(inCore)
	run := func() error {
		return check.Check(withProjects(context.Background(), newServer()), scopeCaller("op@example.com"), ask)
	}
	if err := run(); err != nil {
		t.Errorf("a repository of the project: %v", err)
	}
	answer.status = http.StatusForbidden
	if err := run(); !errors.Is(err, ErrNoLaunchScope) {
		t.Errorf("a repository in no project: %v", err)
	}
	answer.status = http.StatusInternalServerError
	var fault *ScopeFault
	if err := run(); !errors.As(err, &fault) {
		t.Errorf("a failed lookup: %v", err)
	}
}

func TestIdentityScopeProfileAdmitsByProject(t *testing.T) {
	answer := &repoAnswer{status: http.StatusOK}
	policy, newServer := projectServer(t, answer)
	p := policy.shared
	entries := repoEntriesFor(p, inCore, "")
	if len(entries) == 0 {
		t.Fatal("the policy gives the repository no entry")
	}
	job := gcp.ProfileJobName(projectpolicy.DefaultJobShapeName, entries[0])
	ask := func() (string, error) {
		return profileJobRefusal(context.Background(), serviceProjects{newServer(), p}, p, inCore, "", job)
	}
	if why, err := ask(); why != "" || err != nil {
		t.Errorf("admitted = %q, %v", why, err)
	}
	answer.status = http.StatusForbidden
	if why, err := ask(); why != refusalJobShape || err != nil {
		t.Errorf("no project = %q, %v", why, err)
	}
	answer.status = http.StatusInternalServerError
	if _, err := ask(); err == nil {
		t.Error("a failed lookup is not an error")
	}
}

func TestGitHubNeverResolvesProject(t *testing.T) {
	// A lookup would fail the answer.
	policy, newServer := projectServer(t, &repoAnswer{status: http.StatusInternalServerError})
	s := newServer()
	sc := scopeOfCall(context.Background(), s)
	if fault, ok := s.runRepoAdmission(context.Background(), sc, "github/acme/app"); fault != nil || ok {
		t.Errorf("runRepoAdmission = %v, %v", fault, ok)
	}
	br, ok, err := admittedBodyRepo(context.Background(), policy, "github", "acme/app")
	if ok || err != nil {
		t.Errorf("admittedBodyRepo(%s) = %v, %v", br.canonical, ok, err)
	}
	if fault, ok := s.runRepoAdmission(context.Background(), sc, inCore); fault == nil || ok {
		t.Errorf("a Bitbucket repository on a failed lookup = %v, %v", fault, ok)
	}
}
