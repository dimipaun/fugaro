package credsvc

// The Actions token (D5001): a run reads its own repository's CI with a token
// that can write nothing, and everyone else is refused, on one audit line.

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
)

func (s *svc) actionsCall(t *testing.T, runTok, jobTok string) (*http.Response, []byte) {
	t.Helper()
	resp := s.postTokens(t, ActionsTokenPath, mintBody(testAppID), runTok, jobTok, s.job)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	return resp, b
}

func TestActionsTokenIsReadOnlyForTheRunsRepository(t *testing.T) {
	if github.ServiceActionsTokenPath != ActionsTokenPath {
		t.Fatalf("the run asks at %q, the service serves %q", github.ServiceActionsTokenPath, ActionsTokenPath)
	}
	s, gh := mintSvc(t, nil)
	resp, body := s.actionsCall(t, s.runToken(), s.jobToken())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("answered %d: %s", resp.StatusCode, body)
	}
	if ans := mintAnswer(t, body); ans.Token != gh.token || ans.Repository != testRepo {
		t.Errorf("repository %q, want the run's own %q", ans.Repository, testRepo)
	}
	_, mint := gh.both(t)
	var sent struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"actions": "read"}; !maps.Equal(sent.Permissions, want) || len(sent.Repositories) != 1 {
		t.Errorf("GitHub was asked for %v over %v, want %v over one repository", sent.Permissions, sent.Repositories, want)
	}
	lines := s.auditLines(t)
	if len(lines) != 1 || lines[0]["purpose"] != PurposeActionsToken || lines[0]["status"] != StatusOK {
		t.Errorf("audit lines %v, want one issued actions_token line", lines)
	}
}

func TestActionsTokenRefusals(t *testing.T) {
	refused := func(t *testing.T, s *svc, resp *http.Response, body []byte) {
		t.Helper()
		if resp.StatusCode == http.StatusOK || strings.Contains(string(body), "installation-token") {
			t.Fatalf("answered %d: %s", resp.StatusCode, body)
		}
		if lines := s.auditLines(t); len(lines) != 1 || lines[0]["purpose"] != PurposeActionsToken {
			t.Errorf("audit lines %v, want one actions_token line", lines)
		}
	}
	t.Run("a review run", func(t *testing.T) {
		s, gh := reviewMintSvc(t)
		resp, body := s.actionsCall(t, s.reviewRunToken(), s.reviewJobToken())
		refused(t, s, resp, body)
		if gh.count() != 0 {
			t.Errorf("GitHub saw %d requests, want none", gh.count())
		}
	})
	// An identity that says `review` and carries no run-scope claim set.
	t.Run("a review identity on a coding job", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		resp, body := s.actionsCall(t, s.runToken(func(c map[string]any) { c[token.ClaimPurpose] = "review" }), s.jobToken())
		refused(t, s, resp, body)
		if gh.count() != 0 {
			t.Errorf("GitHub saw %d requests, want none", gh.count())
		}
	})
	t.Run("the kill switch", func(t *testing.T) {
		s, gh := mintSvc(t, func(s *svc, _ *Config) { s.kills.global = true })
		resp, body := s.actionsCall(t, s.runToken(), s.jobToken())
		refused(t, s, resp, body)
		if gh.count() != 0 {
			t.Errorf("GitHub saw %d requests, want none", gh.count())
		}
	})
	t.Run("outside allow_repos", func(t *testing.T) {
		s, gh := mintSvc(t, func(s *svc, _ *Config) {
			s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(testOtherRepo))
		})
		resp, body := s.actionsCall(t, s.runToken(), s.jobToken())
		refused(t, s, resp, body)
		if gh.count() != 0 {
			t.Errorf("GitHub saw %d requests, want none", gh.count())
		}
	})
	t.Run("the permission is not granted", func(t *testing.T) {
		s, gh := mintSvc(t, nil)
		gh.status, gh.failBody = http.StatusUnprocessableEntity, `{"message":"upstream text"}`
		resp, body := s.actionsCall(t, s.runToken(), s.jobToken())
		refused(t, s, resp, body)
		if !strings.Contains(string(body), "Actions: Read") || strings.Contains(string(body), "upstream text") {
			t.Errorf("answered %s, want our own line naming the permission", body)
		}
	})
}
