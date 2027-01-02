package credsvc

// The orchestrator's git reads: the GitHub read mint and the Bitbucket proxy's
// person half. What landing adds is landread_route_test.go's.

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitproxy"
)

func orchestratorAdmitted(t *testing.T) func(*svc, *Config) {
	return func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.OrchestratorAccounts = []string{testOrchestratorSA}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth = a
	}
}

func TestOrchestratorGitHubReadIsNarrowAndAudited(t *testing.T) {
	s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	resp, body := s.readGitHub(t, testRepoPath, testAppID, testOrchestratorSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the orchestrator was refused: HTTP %d %s", resp.StatusCode, body)
	}
	_, mint := gh.both(t)
	var sent struct {
		Permissions map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(mint.body), &sent); err != nil {
		t.Fatal(err)
	}
	if want := github.OrchestratorReadTokenPermissions(); !maps.Equal(sent.Permissions, want) {
		t.Errorf("the orchestrator's mint asked for %v, want %v", sent.Permissions, want)
	}
	// It tells Fugaro's own pull requests by the App's name; a person's read needs none.
	var ans GitHubReadResponse
	if err := json.Unmarshal(body, &ans); err != nil || ans.AppSlug != ghAppSlug {
		t.Errorf("the answer names the App %q, %v", ans.AppSlug, err)
	}
	other, _ := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	if _, body := other.readGitHub(t, testRepoPath, testAppID, testPersonAccount); strings.Contains(string(body), "app_slug") {
		t.Errorf("a person's answer is %s", body)
	}
	lines := auditLines(t, s.audit)
	if len(lines) != 1 || lines[0]["caller"] != testOrchestratorSA || lines[0]["purpose"] != PurposeGitHubRead || lines[0]["status"] != StatusOK {
		t.Fatalf("the audit lines = %v, want one ok github_read line for the orchestrator", lines)
	}
}

func TestOrchestratorGitHubReadRefusals(t *testing.T) {
	s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	resp, body := s.readGitHub(t, "acme/elsewhere", testAppID, testOrchestratorSA)
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("a repository outside allow_repos: HTTP %d %s", resp.StatusCode, body)
	}
	if lines := auditLines(t, s.audit); len(lines) != 1 || lines[0]["caller"] != testOrchestratorSA {
		t.Errorf("the refusal wrote %v, want exactly one line naming the orchestrator", lines)
	}
	if n := gh.count(); n != 0 {
		t.Errorf("GitHub was reached %d times, want none", n)
	}
	// Its own class's audience only: a person's gcloud audience is refused, with no line.
	s2, _ := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	resp, _ = s2.callPerson(t, githubReadPath, githubReadBody(testRepoPath, testAppID),
		s2.personToken(testOrchestratorSA, func(c map[string]any) { c["aud"] = GcloudAudience }))
	if resp.StatusCode != StatusUnverified {
		t.Errorf("the orchestrator on gcloud's audience: HTTP %d, want %d", resp.StatusCode, StatusUnverified)
	}
	if raw := s2.audit.String(); raw != "" {
		t.Errorf("an unverified caller wrote %q, want no line", raw)
	}
}

func orchestratorProxySvc(t *testing.T) (*svc, *proxyUpstream) {
	t.Helper()
	s, up, _ := proxySvc(t, orchestratorAdmitted(t))
	return s, up
}

func TestOrchestratorProxyReadsOnePullRequest(t *testing.T) {
	s, up := orchestratorProxySvc(t)
	up.answerWith(http.StatusOK, "{}")
	resp, body := s.personProxyCall(t, http.MethodGet, proxyRESTPath("/pullrequests/3"), s.personToken(testOrchestratorSA))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the orchestrator was refused: HTTP %d %s", resp.StatusCode, body)
	}
	if got := up.only(t).path; got != "/2.0/repositories/"+testBitbucketRepo+"/pullrequests/3" {
		t.Errorf("the upstream saw %s", got)
	}
	line := s.onlyAuditLine(t)
	if auditField(line, "caller") != testOrchestratorSA || auditField(line, "status") != StatusOK {
		t.Errorf("the audit line = %v", line)
	}
}

func TestOrchestratorProxyRefusesEverythingElse(t *testing.T) {
	for _, tc := range []struct {
		name, method, rest, class string
	}{
		{"a file", http.MethodGet, proxyRESTPath("/src/main/fugaro.yaml"), gitproxy.ReasonCallNotAllowed},
		{"the branch list", http.MethodGet, proxyRESTPath("/refs/branches"), gitproxy.ReasonCallNotAllowed},
		{"a comment list", http.MethodGet, proxyRESTPath("/pullrequests/3/comments"), gitproxy.ReasonCallNotAllowed},
		{"the default reviewers", http.MethodGet, proxyRESTPath("/effective-default-reviewers"), gitproxy.ReasonCallNotAllowed},
		{"a write", http.MethodPut, proxyRESTPath("/pullrequests/3"), gitproxy.ReasonCallNotAllowed},
		{"a fetch", http.MethodGet, proxyGitPath("info/refs") + "?service=git-upload-pack", gitproxy.ReasonCallNotAllowed},
		{"another repository", http.MethodGet, "2.0/repositories/" + personOtherRepo + "/pullrequests/3", gitproxy.ReasonNotAdmitted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, up := orchestratorProxySvc(t)
			resp, body := s.personProxyCall(t, tc.method, tc.rest, s.personToken(testOrchestratorSA))
			proxyRefused(t, resp, body, http.StatusBadRequest, ErrorRequestRefused, tc.class)
			if n := up.count(); n != 0 {
				t.Errorf("the upstream saw %d calls, want none", n)
			}
			if got := auditField(s.onlyAuditLine(t), "caller"); got != testOrchestratorSA {
				t.Errorf("the line's caller = %q, want the orchestrator", got)
			}
		})
	}
}

// allMintedPermissions is the permission set of each mint GitHub was asked for.
func allMintedPermissions(t *testing.T, gh *ghFake) []map[string]string {
	t.Helper()
	var out []map[string]string
	for _, r := range gh.requests() {
		if r.method != http.MethodPost {
			continue
		}
		var sent struct {
			Permissions map[string]string `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(r.body), &sent); err != nil {
			t.Fatal(err)
		}
		out = append(out, sent.Permissions)
	}
	return out
}

var (
	wideRead   = map[string]string{"pull_requests": "read", "metadata": "read", "checks": "read", "statuses": "read", "contents": "read"}
	narrowRead = map[string]string{"pull_requests": "read", "metadata": "read"}
)

func TestOrchestratorReadAsksForChecks(t *testing.T) {
	s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
	resp, body := s.readGitHub(t, testRepoPath, testAppID, testOrchestratorSA)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the orchestrator was refused: HTTP %d %s", resp.StatusCode, body)
	}
	if got := allMintedPermissions(t, gh); len(got) != 1 || !maps.Equal(got[0], wideRead) {
		t.Errorf("the mints asked for %v, want one of %v", got, wideRead)
	}
}

func TestOrchestratorReadFallsBackOnARefusal(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refuses int // mints refused before one is granted
		status  int
	}{
		{"422", 1, http.StatusUnprocessableEntity},
		{"403", 1, http.StatusForbidden},
		{"both refused", 2, http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
			gh.status, gh.failBody, gh.refuses = tc.status, `{"message":"not granted"}`, tc.refuses
			resp, body := s.readGitHub(t, testRepoPath, testAppID, testOrchestratorSA)
			status, audit := http.StatusOK, StatusOK
			if tc.refuses > 1 {
				status, audit = StatusUnavailable, ErrorStateUnavailable
			}
			if resp.StatusCode != status {
				t.Fatalf("HTTP %d %s, want %d", resp.StatusCode, body, status)
			}
			if got := allMintedPermissions(t, gh); len(got) != 2 || !maps.Equal(got[0], wideRead) || !maps.Equal(got[1], narrowRead) {
				t.Errorf("the mints asked for %v, want the wide set then the narrow one", got)
			}
			if lines := auditLines(t, s.audit); len(lines) != 1 || lines[0]["status"] != audit {
				t.Errorf("the audit lines = %v, want one %s", lines, audit)
			}
		})
	}
}

func TestOrchestratorReadDoesNotFallBackOnAnOutage(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"500":          {http.StatusInternalServerError, `{}`},
		"401":          {http.StatusUnauthorized, `{}`},
		"429":          {http.StatusTooManyRequests, `{}`},
		"rate limited": {http.StatusForbidden, `{"message":"You have exceeded a secondary rate limit"}`},
	} {
		t.Run(name, func(t *testing.T) {
			s, gh := githubReadSvcWith(t, orchestratorAdmitted(t), testPersonAccount)
			gh.status, gh.failBody, gh.refuses = tc.status, tc.body, 1
			resp, body := s.readGitHub(t, testRepoPath, testAppID, testOrchestratorSA)
			if resp.StatusCode != StatusUnavailable {
				t.Fatalf("HTTP %d %s, want %d", resp.StatusCode, body, StatusUnavailable)
			}
			if got := allMintedPermissions(t, gh); len(got) != 1 {
				t.Errorf("GitHub was asked for %d mints, want 1", len(got))
			}
		})
	}
}
