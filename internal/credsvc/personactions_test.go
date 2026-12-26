package credsvc

import (
	"maps"
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov/github"
)

func personActionsSvc(t *testing.T) (*svc, *ghFake) {
	t.Helper()
	return githubReadSvcWith(t, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.CoordinatorAccount = testCoordinatorAccount
		ac.OrchestratorAccounts = []string{testOrchestratorSA}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth = a
	}, testPersonAccount)
}

func TestPersonActionsToken(t *testing.T) {
	if github.ServicePersonActionsTokenPath != PersonActionsTokenPath {
		t.Errorf("the client's path %q and the service's %q differ", github.ServicePersonActionsTokenPath, PersonActionsTokenPath)
	}
	call := func(t *testing.T, s *svc, repo, caller string, mutate ...func(*http.Request)) (*http.Response, []byte) {
		t.Helper()
		return s.callPerson(t, PersonActionsTokenPath, githubReadBody(repo, testAppID), s.personToken(caller), mutate...)
	}
	for _, caller := range []string{testPersonAccount, testOrchestratorSA} {
		s, gh := personActionsSvc(t)
		resp, body := call(t, s, testRepoPath, caller)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s was refused: HTTP %d %s", caller, resp.StatusCode, body)
		}
		if got := mintedPermissions(t, gh); !maps.Equal(got, map[string]string{"actions": "read"}) {
			t.Errorf("%s: the mint asked for %v, want actions: read only", caller, got)
		}
		lines := auditLines(t, s.audit)
		if len(lines) != 1 || lines[0]["caller"] != caller || lines[0]["purpose"] != PurposePersonActions || lines[0]["status"] != StatusOK ||
			lines[0]["repository"] != githubSlug(t, testRepoPath) {
			t.Errorf("%s: audit lines = %v", caller, lines)
		}
	}
	for name, tc := range map[string]struct {
		caller, repo string
		mutate       func(*http.Request)
	}{
		"coordinator": {testCoordinatorAccount, testRepoPath, func(*http.Request) {}},
		"run headers": {testPersonAccount, testRepoPath, func(r *http.Request) { r.Header.Set(HeaderRunJob, "a-job") }},
		"other repo":  {testPersonAccount, "acme/elsewhere", func(*http.Request) {}},
	} {
		t.Run(name, func(t *testing.T) {
			s, gh := personActionsSvc(t)
			resp, body := call(t, s, tc.repo, tc.caller, tc.mutate)
			if resp.StatusCode == http.StatusOK {
				t.Fatalf("admitted: %s", body)
			}
			lines := auditLines(t, s.audit)
			if len(lines) != 1 || lines[0]["caller"] != tc.caller || lines[0]["purpose"] != PurposePersonActions || lines[0]["status"] == StatusOK {
				t.Errorf("audit lines = %v, want one refusal", lines)
			}
			if n := gh.count(); n != 0 {
				t.Errorf("GitHub was reached %d times", n)
			}
		})
	}
	// A run's own job token is no class of this route.
	s, gh := personActionsSvc(t)
	resp, body := s.callPerson(t, PersonActionsTokenPath, githubReadBody(testRepoPath, testAppID), s.jobToken())
	if resp.StatusCode != StatusUnverified || gh.count() != 0 {
		t.Errorf("a run's job token: HTTP %d %s, GitHub reached %d times", resp.StatusCode, body, gh.count())
	}
}
