package credsvc

// The person project route (D4745, R12, D4749).

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
)

func (s *svc) personProjectsCall(t *testing.T, req creds.PersonProjectsRequest) creds.PersonProjectsAnswer {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	resp, body := s.callPerson(t, PersonProjectsPath, string(raw), s.personToken(testPersonAccount))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the route answered %d: %s", resp.StatusCode, body)
	}
	var ans creds.PersonProjectsAnswer
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatal(err)
	}
	return ans
}

func personProjectsSvc(t *testing.T, fake *projectsFake) *svc {
	t.Helper()
	return projectsSvc(t, fake, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Auth, s.auth = a, a
	})
}

func personRepos(repos ...string) creds.PersonProjectsRequest {
	return creds.PersonProjectsRequest{Repositories: repos}
}

func TestPersonProjectsFromCache(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	want := []creds.RepositoryProject{{Repository: "bitbucket/acme/app", Key: "CORE", UUID: "{p1}"}}
	for range 2 {
		if got := s.personProjectsCall(t, personRepos("bitbucket/acme/app")).Repositories; !reflect.DeepEqual(got, want) {
			t.Fatalf("answer = %+v", got)
		}
	}
	if got := fake.calls(); len(got) != 1 {
		t.Errorf("asked bitbucket.org %v, want one read", got)
	}
}

func TestPersonProjectsBudgetSixtyCacheFree(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	s.personProjectsCall(t, personRepos("bitbucket/acme/app"))
	var repos []string
	for i := range 61 {
		repos = append(repos, fmt.Sprintf("bitbucket/acme/r%d", i))
	}
	// 59 reads are left; the held answer is free and comes back after them.
	got := s.personProjectsCall(t, personRepos(append(repos, "bitbucket/acme/app")...)).Repositories
	if len(got) != 60 || got[59].UUID != "{p1}" || got[58].Repository != "bitbucket/acme/r58" {
		t.Errorf("answered %d repositories: the unbudgeted ones must be left out", len(got))
	}
	if n := len(fake.calls()); n != 60 {
		t.Errorf("%d reads, want 60", n)
	}
}

func TestPersonProjectsSameNoneForHiddenAndMissing(t *testing.T) {
	s := personProjectsSvc(t, newProjectsFake())
	// other exists in a project allow_repos does not name; gone does not exist.
	got := s.personProjectsCall(t, personRepos("bitbucket/acme/other", "bitbucket/acme/gone", "bitbucket/acme/broken", "bitbucket/nowhere/app")).Repositories
	want := []creds.RepositoryProject{
		{Repository: "bitbucket/acme/other"}, {Repository: "bitbucket/acme/gone"}, {Repository: "bitbucket/nowhere/app"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer = %+v, want %+v", got, want)
	}
}

func TestPersonProjectsSameNoneWhenBudgetSpent(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	ask := personRepos("bitbucket/acme/other", "bitbucket/acme/gone")
	first := s.personProjectsCall(t, ask).Repositories
	var repos []string
	for i := range 60 {
		repos = append(repos, fmt.Sprintf("bitbucket/acme/r%d", i))
	}
	s.personProjectsCall(t, personRepos(repos...))
	spent := len(fake.calls())
	if got := s.personProjectsCall(t, ask).Repositories; len(got) != 2 || !reflect.DeepEqual(got, first) {
		t.Errorf("answer = %+v, want %+v", got, first)
	}
	if n := len(fake.calls()); n != spent || n != 60 {
		t.Errorf("%d reads after %d, want 60 and no more", n, spent)
	}
}

func TestPersonProjectsNamesCapped(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	body := `{"repositories":[` + strings.Repeat(`"bitbucket/acme/app",`, maxPersonProjectNames) + `"bitbucket/acme/app"]}`
	resp, got := s.callPerson(t, PersonProjectsPath, body, s.personToken(testPersonAccount))
	if resp.StatusCode != StatusRequestRefused || len(fake.calls()) != 0 {
		t.Errorf("answered %d, asked %v: %s", resp.StatusCode, fake.calls(), got)
	}
}

func TestPersonProjectsKeyToUUID(t *testing.T) {
	s := personProjectsSvc(t, newProjectsFake())
	ans := s.personProjectsCall(t, creds.PersonProjectsRequest{Pins: []creds.PinQuestion{
		{Project: "acme/core", Repository: "bitbucket/acme/app"},
		{Project: "acme/libs", Repository: "bitbucket/acme/app"},    // not app's project
		{Project: "acme/other", Repository: "bitbucket/acme/other"}, // not admitted
		{Project: "acme/core", Repository: "bitbucket/acme/broken"},
	}})
	if want := map[string]string{"acme/core": "{p1}"}; !reflect.DeepEqual(ans.Pins, want) || ans.Repositories != nil {
		t.Errorf("answer = %+v, want pins %v", ans, want)
	}
	line := s.onlyAuditLine(t)
	if auditField(line, "purpose") != PurposePersonProjects || auditField(line, "status") != StatusOK {
		t.Errorf("audit line = %v", line)
	}
}

func TestPersonProjectsRefusesNonPerson(t *testing.T) {
	for name, tok := range map[string]func(*svc) string{
		"job":          func(s *svc) string { return s.jobToken() },
		"review job":   func(s *svc) string { return s.reviewJobToken() },
		"build":        func(s *svc) string { return s.buildToken() },
		"verifier":     func(s *svc) string { return s.personToken(testVerifierSA) },
		"orchestrator": func(s *svc) string { return s.orchestratorToken() },
		"coordinator":  func(s *svc) string { return s.personToken(testCoordinatorAccount) },
		"launcher":     func(s *svc) string { return s.launcherToken() },
	} {
		t.Run(name, func(t *testing.T) {
			fake := newProjectsFake()
			s := personProjectsSvc(t, fake)
			resp, body := s.callPerson(t, PersonProjectsPath, `{"repositories":["bitbucket/acme/app"]}`, tok(s))
			if resp.StatusCode != StatusUnverified || len(fake.calls()) != 0 {
				t.Fatalf("answered %d, asked %v: %s", resp.StatusCode, fake.calls(), body)
			}
			if line := s.onlyAuditLine(t); auditField(line, "purpose") != PurposePersonProjects || auditField(line, "caller") == "" {
				t.Errorf("audit line = %v", line)
			}
		})
	}
	// A person presenting a run's headers is refused too.
	s := personProjectsSvc(t, newProjectsFake())
	resp, body := s.callPerson(t, PersonProjectsPath, "{}", s.personToken(testPersonAccount), func(r *http.Request) { r.Header.Set(HeaderRunIdentity, "x") })
	proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity, "run or build identity")
	s.onlyAuditLine(t)
}

func TestPersonProjectsRefusedOnWorkspaceService(t *testing.T) {
	ws := wsService(t, newWS2Scope(t, nil))
	resp, body := ws.callPerson(t, PersonProjectsPath, "{}", ws.personToken(testPersonAccount))
	if resp.StatusCode != StatusUnverified {
		t.Errorf("a workspace service answered %d: %s", resp.StatusCode, body)
	}
}
