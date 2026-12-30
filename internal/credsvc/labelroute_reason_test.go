package credsvc

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

func slugOf(t *testing.T, repo string) string {
	slug, err := task.Slug(gitprov.KindGitHub, repo)
	if err != nil {
		t.Fatal(err)
	}
	return slug
}

func TestLabelRefusalCarriesItsReason(t *testing.T) {
	for _, tc := range []struct{ name, body, reason, repository string }{
		{"unknown repository", labelBody("acme/elsewhere", creds.LabelActionList, "", 0, ""), "unknown-repository", slugOf(t, "acme/elsewhere")},
		{"unreadable call", `{`, "bad-request", ""},
		{"foreign label", labelBody(testRepoPath, creds.LabelActionEnsure, "bug", 0, ""), "bad-request", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := labelRouteSvc(t)
			_, body := s.labelCall(t, tc.body)
			var e WireError
			if err := json.Unmarshal(body, &e); err != nil || e.Reason != tc.reason {
				t.Errorf("answer %s, want reason %q", body, tc.reason)
			}
			line := s.onlyAuditLine(t)
			if got := auditField(line, "reason"); got != tc.reason {
				t.Errorf("audit reason %q, want %q", got, tc.reason)
			}
			if got := auditField(line, "repository"); got != tc.repository {
				t.Errorf("audit repository %q, want %q", got, tc.repository)
			}
		})
	}
}

func TestLabelRefusalCarriesItsReasonPerCause(t *testing.T) {
	github := func(mutate func(*svc, *Config)) func(*testing.T) *svc {
		return func(t *testing.T) *svc {
			s, _ := labelRouteSvcWith(t, mutate)
			return s
		}
	}
	bitbucket := func(mutate func(*svc, *Config)) func(*testing.T) *svc {
		return func(t *testing.T) *svc {
			s, _ := bitbucketLabelSvcWith(t, mutate)
			return s
		}
	}
	list := labelBody(testRepoPath, creds.LabelActionList, "", 0, "")
	get := bitbucketLabelBody(testBitbucketRepo, creds.LabelActionGet, 7, "", "")
	for _, tc := range []struct {
		reason string
		svc    func(*testing.T) *svc
		body   string
		mutate func(*http.Request)
	}{
		{reason: "run-identity", svc: github(nil), body: list, mutate: func(r *http.Request) { r.Header.Set(HeaderRunJob, "job") }},
		{reason: "stopped", svc: github(func(s *svc, _ *Config) { s.kills.global = true }), body: list},
		{reason: "state-unreadable", svc: github(func(s *svc, _ *Config) { s.kills.err = errors.New("down") }), body: list},
		{reason: "policy-unreadable", svc: github(func(s *svc, _ *Config) { s.policy.sharedErr = errors.New("down") }), body: list},
		{reason: "project-unreadable", svc: github(func(s *svc, cfg *Config) {
			s.policy.shared = &projectpolicy.Policy{
				AllowRepos:     []string{"bitbucket/acme/core/*"},
				JobShapes:      map[string]projectpolicy.JobShape{projectpolicy.DefaultJobShapeName: {}},
				BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/*"}},
			}
			s.src.docs = [][]byte{[]byte(config.BitbucketSecret + ": " + fakeCred(t, "bb") + "\n")}
			cfg.Client = &http.Client{Transport: &repoAnswer{status: http.StatusInternalServerError}}
		}), body: bitbucketLabelBody("acme/app", creds.LabelActionGet, 7, "", "")},
		{reason: "app-id", svc: bitbucket(nil), body: labelBody(testBitbucketRepo, creds.LabelActionGet, "", 7, "")},
		{reason: "unsupported", svc: bitbucket(nil), body: bitbucketLabelBody(testBitbucketRepo, creds.LabelActionList, 0, "", "")},
		{reason: "bundle-unreadable", svc: github(func(s *svc, _ *Config) { s.src.docs = nil }), body: list},
		{reason: "no-app-key", svc: github(func(s *svc, _ *Config) { s.src.docs = [][]byte{testBundleDoc(t)} }), body: list},
		{reason: "bad-app-key", svc: github(func(s *svc, _ *Config) {
			s.src.docs = [][]byte{append(testBundleDoc(t), []byte(config.GitHubAppKeySecret+": "+fakeCred(t, "appkey")+"\n")...)}
		}), body: list},
		{reason: "no-token", svc: bitbucket(func(s *svc, _ *Config) { s.src.docs = [][]byte{mintBundleDoc(t)} }), body: get},
		{reason: "state-unreadable", svc: bitbucket(func(_ *svc, cfg *Config) { cfg.Selector = &proxyAsks{err: errors.New("down")} }), body: get},
		{reason: "upstream", svc: github(func(_ *svc, cfg *Config) {
			cfg.Client = &http.Client{Transport: &repoAnswer{status: http.StatusInternalServerError}}
		}), body: list},
		{reason: "upstream", svc: bitbucket(func(_ *svc, cfg *Config) {
			cfg.Client = &http.Client{Transport: &repoAnswer{status: http.StatusInternalServerError}}
		}), body: get},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			var mutate []func(*http.Request)
			if tc.mutate != nil {
				mutate = append(mutate, tc.mutate)
			}
			s := tc.svc(t)
			_, body := s.labelCall(t, tc.body, mutate...)
			assertLabelReason(t, s, body, tc.reason)
		})
	}

	t.Run("not-corroborated", func(t *testing.T) {
		s, gh := labelRouteSvc(t)
		gh.pull.author = "someone-else"
		_, body := s.labelWrite(t, creds.LabelActionAdd, labelRunningName)
		assertLabelReason(t, s, body, "not-corroborated")
	})

	t.Run("rate-limited", func(t *testing.T) {
		s, _ := labelRouteSvc(t)
		var body []byte
		for range labelWritesPerRepo + 1 {
			_, body = s.labelEnsure(t, labelRunningName)
		}
		lines := s.auditLines(t)
		var e WireError
		if err := json.Unmarshal(body, &e); err != nil || e.Reason != "rate-limited" || auditField(lines[len(lines)-1], "reason") != "rate-limited" {
			t.Errorf("answer %s, line %v, want rate-limited", body, lines[len(lines)-1])
		}
	})
}

func assertLabelReason(t *testing.T, s *svc, body []byte, reason string) {
	t.Helper()
	var e WireError
	if err := json.Unmarshal(body, &e); err != nil || e.Reason != reason {
		t.Errorf("answer %s, want reason %q", body, reason)
	}
	// Only the code host's failure is classed, and never with its words.
	blamed := e.Class == ClassUpstream && e.UpstreamStatus == http.StatusInternalServerError
	if blamed != (reason == "upstream") || reason != "upstream" && e.Class != "" {
		t.Errorf("answer %s: class %q %d for reason %q", body, e.Class, e.UpstreamStatus, reason)
	}
	if strings.Contains(string(body), "CORE") {
		t.Errorf("answer %s carries the host's text", body)
	}
	if got := auditField(s.onlyAuditLine(t), "reason"); got != reason {
		t.Errorf("audit reason %q, want %q", got, reason)
	}
}

func TestIssueRouteBlamesTheCodeHost(t *testing.T) {
	s, _ := issueRouteSvcWith(t, func(_ *testing.T, _ *svc, _ *Config, gh *issueFake) { gh.listStatus = http.StatusInternalServerError })
	_, body := s.issueRead(t, creds.IssueActionList, 0)
	var e WireError
	if err := json.Unmarshal(body, &e); err != nil || e.Class != ClassUpstream || e.UpstreamStatus != http.StatusInternalServerError {
		t.Errorf("answer %s, want the host's 500 classed upstream", body)
	}
}

func TestUpstreamRefusalRelaysOnlySeconds(t *testing.T) {
	for in, want := range map[string]string{"7": "7", "": "", "-1": "", "soon, says the host": ""} {
		w := httptest.NewRecorder()
		relayRetryAfter(w, fmt.Errorf("reading: %w", &httpjson.StatusError{Status: 429, RetryAfter: in}))
		if got := w.Header().Get("Retry-After"); got != want {
			t.Errorf("Retry-After %q relayed as %q, want %q", in, got, want)
		}
	}
}
