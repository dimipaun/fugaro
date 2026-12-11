package credsvc

// The settle mint (G10b, D3910): the coordinator's token for a change set's
// pull requests, bound to the set's repositories and heads.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

const (
	settleSetID  = "20260101-000000-abcd"
	settlePath   = "/v1/github/settle-token"
	settleOwner  = "acme"
	settleSecond = testOtherRepoPath
)

func settleSvc(t *testing.T, mutate ...func(*svc, *Config)) (*svc, *mergeFake) {
	t.Helper()
	return mergeMintSvcWith(t, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.CoordinatorAccount = testCoordinatorAccount
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatalf("NewAuthenticator: %v", err)
		}
		cfg.Auth, s.auth = a, a
		s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(testRepo, testOtherRepo))
		for _, m := range mutate {
			m(s, cfg)
		}
	})
}

func settleBody(head string, repos ...string) string {
	members := make([]SettleMintMember, len(repos))
	for i, r := range repos {
		members[i] = SettleMintMember{Repository: r, Number: i + 1, HeadSHA: head}
	}
	b, _ := json.Marshal(SettleMintRequest{ChangeSet: settleSetID, Members: members, AppID: testAppID})
	return string(b)
}

func (s *svc) settle(t *testing.T, body, tok string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	return s.callPerson(t, settlePath, body, tok, mutate...)
}

func TestSettleMintForCoordinatorOnly(t *testing.T) {
	s, gh := settleSvc(t)
	resp, body := s.settle(t, settleBody(mergeHead(1), testRepoPath), s.personToken(testCoordinatorAccount))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the coordinator was refused: HTTP %d %s", resp.StatusCode, body)
	}
	var ans SettleMintResponse
	if err := json.Unmarshal(body, &ans); err != nil || ans.Token != gh.token || len(ans.Repositories) != 1 {
		t.Fatalf("the answer = %+v, %v", ans, err)
	}
	if SettleMintPath != settlePath {
		t.Errorf("SettleMintPath = %q, want %q", SettleMintPath, settlePath)
	}
	// A person passes the read class too, and is refused by name here.
	resp, body = s.settle(t, settleBody(mergeHead(1), testRepoPath), s.personToken(testPersonAccount))
	if resp.StatusCode != StatusUnverified || !strings.Contains(string(body), "coordinator") {
		t.Errorf("a person answered %d %s", resp.StatusCode, body)
	}
}

func TestSettleMintBoundToChangeSet(t *testing.T) {
	s, gh := settleSvc(t)
	tok := s.personToken(testCoordinatorAccount)
	resp, body := s.settle(t, settleBody(mergeHead(1), testRepoPath, settleSecond), tok)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a two-member set: HTTP %d %s", resp.StatusCode, body)
	}
	mints := gh.mintBodies(t)
	if len(mints) != 2 {
		t.Fatalf("GitHub was asked for %d tokens, want the read and the settle", len(mints))
	}
	last := mints[len(mints)-1]
	if repos, _ := last["repositories"].([]any); len(repos) != 2 {
		t.Errorf("the settle mint names %v, want exactly the two members", last["repositories"])
	}
	want := map[string]any{"pull_requests": "write", "metadata": "read"}
	perms, _ := last["permissions"].(map[string]any)
	if len(perms) != len(want) || perms["pull_requests"] != "write" || perms["metadata"] != "read" {
		t.Errorf("the settle mint asked for %v, want %v", perms, want)
	}

	// A head that moved: no settle token is minted.
	gh2 := gh
	gh2.mu.Lock()
	gh2.head = mergeHead(2)
	gh2.mu.Unlock()
	before := len(gh.mintBodies(t))
	resp, body = s.settle(t, settleBody(mergeHead(1), testRepoPath), tok)
	if resp.StatusCode != StatusRequestRefused || !strings.Contains(string(body), "head") {
		t.Fatalf("a moved head answered %d %s", resp.StatusCode, body)
	}
	if got := len(gh.mintBodies(t)); got != before+1 {
		t.Errorf("a moved head minted %d tokens, want only the read token", got-before)
	}
	// Another owner, a repository twice and a repository the policy omits.
	for name, b := range map[string]string{
		"two owners": settleBody(mergeHead(2), testRepoPath, "other/borealis"),
		"twice":      settleBody(mergeHead(2), testRepoPath, testRepoPath),
		"unadmitted": settleBody(mergeHead(2), "acme/ghost"),
	} {
		if resp, body := s.settle(t, b, tok); resp.StatusCode == http.StatusOK {
			t.Errorf("%s was served: %s", name, body)
		}
	}
}

func TestSettleMintAudited(t *testing.T) {
	s, gh := settleSvc(t)
	tok := s.personToken(testCoordinatorAccount)
	if resp, body := s.settle(t, settleBody(mergeHead(1), testRepoPath, settleSecond), tok); resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP %d %s", resp.StatusCode, body)
	}
	lines := s.auditLines(t)
	if len(lines) != 2 {
		t.Fatalf("the mint wrote %d lines, want one per repository: %v", len(lines), lines)
	}
	for i, repo := range []string{testRepoPath, settleSecond} {
		for k, want := range map[string]string{
			"caller": testCoordinatorAccount, "repository": githubSlug(t, repo), "purpose": PurposeSettleMint,
			"credential": config.GitHubAppKeySecret, "status": StatusOK, "run": "", "job": "", "tier": "",
		} {
			if got := auditField(lines[i], k); got != want {
				t.Errorf("line %d: %s = %q, want %q", i, k, got, want)
			}
		}
	}
	for _, text := range []string{s.audit.String(), s.logs.String()} {
		if strings.Contains(text, gh.token) {
			t.Error("a line or log carries the token")
		}
	}

	// A settle mint that fails after the OK lines records it with a second line.
	s2, gh2 := settleSvc(t, func(_ *svc, cfg *Config) {
		cfg.Client = &http.Client{Transport: &failSecondMint{ghTransport{srv: gh.srv}, 0}}
	})
	_ = gh2
	resp, _ := s2.settle(t, settleBody(mergeHead(1), testRepoPath), s2.personToken(testCoordinatorAccount))
	if resp.StatusCode != StatusUnavailable {
		t.Fatalf("a failed mint answered %d", resp.StatusCode)
	}
	lines = s2.auditLines(t)
	if len(lines) != 2 || auditField(lines[0], "status") != StatusOK || auditField(lines[1], "status") != ErrorStateUnavailable {
		t.Errorf("a failed mint wrote %v, want the OK line and then its failure", lines)
	}
	// An unwritable log issues nothing: GitHub saw the read token alone.
	s3, gh3 := settleSvc(t, func(_ *svc, cfg *Config) {
		cfg.AuditLog = &recordHandler{err: errors.New("the log is not recording")}
	})
	resp, body := s3.settle(t, settleBody(mergeHead(1), testRepoPath), s3.personToken(testCoordinatorAccount))
	if resp.StatusCode != StatusUnavailable || strings.Contains(string(body), gh3.token) {
		t.Errorf("an unaudited settle answered %d %s", resp.StatusCode, body)
	}
	if n := len(gh3.mintBodies(t)); n != 1 {
		t.Errorf("an unaudited settle minted %d tokens, want only the read token", n)
	}
	// The rate limit is per repository.
	s4, _ := settleSvc(t)
	var last int
	for i := 0; i <= mergeMintPerRepo; i++ {
		resp, _ := s4.settle(t, settleBody(mergeHead(1), testRepoPath), s4.personToken(testCoordinatorAccount))
		last = resp.StatusCode
	}
	if last != StatusUnavailable {
		t.Errorf("the call past the limit answered %d, want %d", last, StatusUnavailable)
	}
}

func TestSettleMintCrossClass(t *testing.T) {
	s, gh := settleSvc(t)
	for name, tok := range map[string]string{
		"a run's job":     s.jobToken(),
		"a build":         s.buildToken(),
		"an orchestrator": s.orchestratorToken(),
		"a verifier":      s.personToken(testVerifierSA),
		"a stranger":      s.personToken("stranger@example.invalid"),
	} {
		if resp, body := s.settle(t, settleBody(mergeHead(1), testRepoPath), tok); resp.StatusCode != StatusUnverified {
			t.Errorf("%s answered %d, want %d: %s", name, resp.StatusCode, StatusUnverified, body)
		}
	}
	if gh.count() != 0 || strings.TrimSpace(s.audit.String()) != "" {
		t.Errorf("another class reached GitHub %d times or wrote a line", gh.count())
	}
	coord := s.personToken(testCoordinatorAccount)
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob} {
		resp, _ := s.settle(t, settleBody(mergeHead(1), testRepoPath), coord, func(r *http.Request) { r.Header.Set(h, "x") })
		if resp.StatusCode != StatusUnverified {
			t.Errorf("a coordinator naming %s answered %d", h, resp.StatusCode)
		}
	}
	// The coordinator reaches no other write route of the person or daemon classes.
	for _, path := range []string{MergeMintPath, PersonActPath} {
		if resp, _ := s.callPerson(t, path, `{}`, coord); resp.StatusCode == http.StatusOK {
			t.Errorf("the coordinator was served on %s", path)
		}
	}
}

// failSecondMint lets the first token mint through (the head check's read
// token) and fails the second (the settle token).
type failSecondMint struct {
	ghTransport
	n int
}

func (f *failSecondMint) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/access_tokens") {
		f.n++
		if f.n == 2 {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: http.NoBody, Header: http.Header{}, Request: r}, nil
		}
	}
	return f.ghTransport.RoundTrip(r)
}
