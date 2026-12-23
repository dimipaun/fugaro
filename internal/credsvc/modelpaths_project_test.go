package credsvc

import (
	"context"
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	inCore  = "bitbucket/acme/app"
	keyCore = `acme/core/*`
)

func coreRecord() creds.ProjectSecrets {
	return creds.ProjectSecrets{Secrets: map[string]creds.ProjectSecretRule{"npm": {Repos: []string{keyCore}}}}
}

// modelAnswers is every S2b decision over one server.
func modelAnswers(t *testing.T, s *Server, shared *projectpolicy.Policy) map[string]func() (bool, error) {
	t.Helper()
	ctx := context.Background()
	return map[string]func() (bool, error){
		"account": func() (bool, error) {
			a, err := s.admittedAccounts(ctx, Identity{}, inCore)
			return a["sub"], err
		},
		"chain": func() (bool, error) { return s.sourceAdmits(ctx, shared, inCore) },
		"provider": func() (bool, error) {
			_, why, err := s.providerRepoAllowed(ctx, shared, "p", projectpolicy.Provider{}, inCore)
			return why == "" && err == nil, err
		},
		"secret": func() (bool, error) { return s.projectSecretAllows(ctx, coreRecord(), "npm", inCore) },
	}
}

func projectAccountServer(t *testing.T, answer *repoAnswer) (*Server, *projectpolicy.Policy) {
	t.Helper()
	policy, newServer := projectServer(t, answer)
	policy.shared.Accounts = map[string]projectpolicy.Account{"sub": {AllowDataTo: []string{"bitbucket/acme/core/*"}}}
	return newServer(), policy.shared
}

func TestCascadeProjectPattern(t *testing.T) {
	// repoAnswer says the repository is in CORE.
	s, shared := projectAccountServer(t, &repoAnswer{status: http.StatusOK})
	for name, ask := range modelAnswers(t, s, shared) {
		if ok, err := ask(); !ok || err != nil {
			t.Errorf("%s = %v, %v", name, ok, err)
		}
	}
}

func TestProjectSecretProjectPattern(t *testing.T) {
	rec := coreRecord()
	if rec.Allows("npm", "acme/app") || !rec.NamesProject("npm", inCore) || rec.NamesProject("npm", "github/acme/app") {
		t.Error("a project entry is decided by the project, on Bitbucket only")
	}
	for key, want := range map[string]bool{"CORE": true, "ARCHIVE": false} {
		if got := rec.AllowsIn("npm", inCore, projectpolicy.RepoProject{Key: key}, nil); got != want {
			t.Errorf("project %s = %v", key, got)
		}
	}
}

func TestModelPathsResolverErrorRefuses(t *testing.T) {
	s, shared := projectAccountServer(t, &repoAnswer{status: http.StatusInternalServerError})
	for name, ask := range modelAnswers(t, s, shared) {
		if ok, err := ask(); ok || err == nil {
			t.Errorf("%s = %v, %v", name, ok, err)
		}
	}
}

func TestModelPathsResolverErrorRefusesAWorkspaceMember(t *testing.T) {
	f := newWSFixture(t)
	f.setPolicyReach(wsMemberA, []string{"bitbucket/acme/core/*"}, wsShared)
	call := f.verifyOK(wsMemberA, wsAccountA)
	call.repo, call.Identity.Repo = inCore, inCore
	got, err := f.ws.sharedIn(context.Background(), func(*projectpolicy.Policy) projectpolicy.ProjectResolver {
		return failedProjects{}
	}, call, f.offered(wsMemberA))
	if err == nil || len(got) != 0 {
		t.Errorf("sharedIn = %v, %v", got, err)
	}
}

type failedProjects struct{}

func (failedProjects) RepoProject(context.Context, string) (projectpolicy.RepoProject, error) {
	return projectpolicy.RepoProject{}, context.DeadlineExceeded
}
