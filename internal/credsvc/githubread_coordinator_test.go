package credsvc

import (
	"encoding/json"
	"maps"
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov/github"
)

func coordinatorGitHubSvc(t *testing.T) (*svc, *ghFake) {
	t.Helper()
	return githubReadSvcWith(t, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.CoordinatorAccount = testCoordinatorAccount
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth = a
	}, testPersonAccount)
}

func mintedPermissions(t *testing.T, gh *ghFake) map[string]string {
	t.Helper()
	_, mint := gh.both(t)
	var sent struct {
		Permissions map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatalf("the mint's body is not an object: %v", err)
	}
	return sent.Permissions
}

func TestCoordinatorGitHubReadIsNarrow(t *testing.T) {
	s, gh := coordinatorGitHubSvc(t)
	resp, body := s.readGitHub(t, testRepoPath, testAppID, testCoordinatorAccount)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the coordinator was refused: HTTP %d %s", resp.StatusCode, body)
	}
	if got, want := mintedPermissions(t, gh), github.CoordinatorTokenPermissions(); !maps.Equal(got, want) {
		t.Errorf("the coordinator's mint asked for %v, want %v", got, want)
	}
}

func TestCoordinatorNotAPerson(t *testing.T) {
	s, gh := coordinatorGitHubSvc(t)
	resp, body := s.readGitHub(t, testRepoPath, testAppID, testPersonAccount)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the person was refused: HTTP %d %s", resp.StatusCode, body)
	}
	got := mintedPermissions(t, gh)
	if !maps.Equal(got, github.PersonReadTokenPermissions()) || maps.Equal(got, github.CoordinatorTokenPermissions()) {
		t.Errorf("the person's mint asked for %v, want the person set alone", got)
	}
	// the coordinator's own token may not carry the person's gcloud audience
	resp, _ = s.callPerson(t, githubReadPath, githubReadBody(testRepoPath, testAppID),
		s.personToken(testCoordinatorAccount, func(c map[string]any) { c["aud"] = GcloudAudience }))
	if resp.StatusCode != StatusUnverified {
		t.Errorf("the coordinator on a person's audience: HTTP %d, want %d", resp.StatusCode, StatusUnverified)
	}
}
