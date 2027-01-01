package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
)

const mergeAuthor = "{fugaro}"

// bitbucketMergeSvc is the installation with the orchestrator admitted beside
// every other class, and a Bitbucket whose pull request 3 can be merged.
func bitbucketMergeSvc(t *testing.T, mutate ...func(*svc, *Config)) (*svc, *proxyUpstream, map[string]string) {
	t.Helper()
	s, up, _ := proxySvc(t, append([]func(*svc, *Config){func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		ac.CoordinatorAccount = testCoordinatorAccount
		ac.LauncherAccounts = []string{testLauncherAccount}
		ac.VerifierAccounts = []string{testVerifierSA}
		ac.BuildAccounts = []string{testBuildSA}
		ac.OrchestratorAccounts = []string{testOrchestratorSA}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Auth, s.auth = a, a
	}}, mutate...)...)
	repo := "/2.0/repositories/" + testBitbucketRepo
	answers := map[string]string{
		"GET /2.0/user":                          `{"uuid":"` + mergeAuthor + `"}`,
		"GET " + repo + "/merge-queues":          `{"values":[]}`,
		"GET " + repo + "/refs/branches":         `{"values":[{"name":"fugaro/x","target":{"hash":"` + landHead + `"}}]}`,
		"GET " + repo + "/pullrequests/3":        bitbucketMergePR("OPEN", "main", landHead),
		"POST " + repo + "/pullrequests/3/merge": `{"id":3,"state":"MERGED"}`,
	}
	up.mu.Lock()
	up.answer = func(r *http.Request) proxyAnswer {
		body, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			return proxyAnswer{status: http.StatusTeapot}
		}
		status := http.StatusOK
		if n, rest, cut := strings.Cut(body, "|"); cut {
			_, _ = fmt.Sscan(n, &status)
			body = rest
		}
		return proxyAnswer{status: status, body: []byte(body)}
	}
	up.mu.Unlock()
	return s, up, answers
}

func bitbucketMergePR(state, base, head string) string {
	return fmt.Sprintf(`{"id":3,"state":%q,"author":{"uuid":%q},"source":{"branch":{"name":"fugaro/x"},"commit":{"hash":%q},"repository":{"full_name":%q}},"destination":{"branch":{"name":%q}}}`,
		state, mergeAuthor, head[:12], testBitbucketRepo, base)
}

func bitbucketMergeCall() creds.BitbucketMergeRequest {
	return creds.BitbucketMergeRequest{Repository: testBitbucketRepo, Number: 3, HeadSHA: landHead, Base: "main", Branch: "fugaro/x"}
}

func (s *svc) askBitbucketMerge(t *testing.T, tok string, req creds.BitbucketMergeRequest, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return s.callPerson(t, BitbucketMergePath, string(body), tok, mutate...)
}

func mergesAsked(up *proxyUpstream) (n int) {
	for _, c := range up.calls() {
		if c.method != http.MethodGet {
			n++
		}
	}
	return n
}

// The daemon's own client through the real handler.
func TestBitbucketMergeRechecksHeadAndBase(t *testing.T) {
	s, up, _ := bitbucketMergeSvc(t)
	c := &creds.ServiceBitbucketMerge{URL: s.http.URL, IDToken: func(context.Context) (string, error) { return s.orchestratorToken(), nil }}
	got, err := c.Merge(t.Context(), bitbucketMergeCall())
	if err != nil || got != gitprov.MergeDone || mergesAsked(up) != 1 {
		t.Fatalf("merge = %q, %v; Bitbucket saw %d writes", got, err, mergesAsked(up))
	}
	line := s.onlyAuditLine(t)
	for k, want := range map[string]string{"caller": testOrchestratorSA, "purpose": "bitbucket_merge", "status": StatusOK,
		"repository": s.slug, "credential": config.BitbucketSecret, "run": "", "job": ""} {
		if got := auditField(line, k); got != want {
			t.Errorf("the line's %s = %q, want %q", k, got, want)
		}
	}
}

func TestBitbucketMergeRechecksHeadAndBaseAndSaysWhich(t *testing.T) {
	repo := "/2.0/repositories/" + testBitbucketRepo
	pr, merge := "GET "+repo+"/pullrequests/3", "POST "+repo+"/pullrequests/3/merge"
	for name, tc := range map[string]struct {
		call      func(*creds.BitbucketMergeRequest)
		path, ans string
		reason    string
		merges    int
	}{
		"the head moved":             {path: pr, ans: bitbucketMergePR("OPEN", "main", landBase), reason: bitbucket.MergeHeadMoved},
		"the base moved":             {path: pr, ans: bitbucketMergePR("OPEN", "dev", landHead), reason: bitbucket.MergeBaseChanged},
		"another branch":             {call: func(r *creds.BitbucketMergeRequest) { r.Branch = "fugaro/y" }, reason: bitbucket.MergeOtherBranch},
		"a fork":                     {path: pr, ans: strings.Replace(bitbucketMergePR("OPEN", "main", landHead), testBitbucketRepo, "mallory/x", 1), reason: bitbucket.MergeFork},
		"another author":             {path: pr, ans: strings.Replace(bitbucketMergePR("OPEN", "main", landHead), mergeAuthor, "{person}", 1), reason: bitbucket.MergeOtherAuthor},
		"an unread pull request":     {path: pr, ans: "500|", reason: bitbucket.MergeUnread},
		"a conflict":                 {path: merge, ans: "400|{}", reason: bitbucket.MergeHostRefused, merges: 1},
		"Bitbucket's own limit":      {path: merge, ans: "429|{}", reason: string(reasonRateLimited), merges: 1},
		"a token that may not merge": {path: merge, ans: "403|{}", reason: bitbucket.MergeNotPermitted, merges: 1},
		"no head":                    {call: func(r *creds.BitbucketMergeRequest) { r.HeadSHA = "" }, reason: string(reasonBadRequest)},
		"an abbreviated head":        {call: func(r *creds.BitbucketMergeRequest) { r.HeadSHA = landHead[:12] }, reason: string(reasonBadRequest)},
		"no base":                    {call: func(r *creds.BitbucketMergeRequest) { r.Base = "" }, reason: string(reasonBadRequest)},
		"no branch":                  {call: func(r *creds.BitbucketMergeRequest) { r.Branch = "" }, reason: string(reasonBadRequest)},
		"no number":                  {call: func(r *creds.BitbucketMergeRequest) { r.Number = 0 }, reason: string(reasonBadRequest)},
		"a repository outside":       {call: func(r *creds.BitbucketMergeRequest) { r.Repository = personOtherRepo }, reason: string(reasonUnknownRepository)},
	} {
		t.Run(name, func(t *testing.T) {
			s, up, answers := bitbucketMergeSvc(t)
			if tc.path != "" {
				answers[tc.path] = tc.ans
			}
			req := bitbucketMergeCall()
			if tc.call != nil {
				tc.call(&req)
			}
			resp, body := s.askBitbucketMerge(t, s.orchestratorToken(), req)
			if e := refusal(t, resp.StatusCode, body); e.Reason != tc.reason {
				t.Errorf("HTTP %d, reason %q, want %q: %s", resp.StatusCode, e.Reason, tc.reason, body)
			}
			if n := mergesAsked(up); n != tc.merges {
				t.Errorf("Bitbucket saw %d writes, want %d", n, tc.merges)
			}
			// A merge that was asked for is recorded before it, so its line is ok.
			if line := s.onlyAuditLine(t); (line["status"] == StatusOK) != (tc.merges == 1) {
				t.Errorf("the audit line = %v", line)
			}
		})
	}
}

func TestBitbucketMergeAnswersWhatHappened(t *testing.T) {
	repo := "/2.0/repositories/" + testBitbucketRepo
	for name, tc := range map[string]struct {
		path, ans string
		outcome   gitprov.MergeOutcome
		merges    int
	}{
		"already merged":       {"GET " + repo + "/pullrequests/3", bitbucketMergePR("MERGED", "main", landHead), gitprov.MergeAlready, 0},
		"asynchronous":         {"POST " + repo + "/pullrequests/3/merge", "202|", gitprov.MergeStarted, 1},
		"an unreadable answer": {"POST " + repo + "/pullrequests/3/merge", "<html>", gitprov.MergeUnknown, 1},
		"a failed host":        {"POST " + repo + "/pullrequests/3/merge", "502|", gitprov.MergeUnknown, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s, up, answers := bitbucketMergeSvc(t)
			answers[tc.path] = tc.ans
			resp, body := s.askBitbucketMerge(t, s.orchestratorToken(), bitbucketMergeCall())
			var ans creds.BitbucketMergeAnswer
			if err := json.Unmarshal(body, &ans); err != nil || resp.StatusCode != http.StatusOK || ans.Outcome != tc.outcome || ans.Number != 3 {
				t.Errorf("HTTP %d %s, want %s", resp.StatusCode, body, tc.outcome)
			}
			if n := mergesAsked(up); n != tc.merges {
				t.Errorf("Bitbucket saw %d writes, want %d", n, tc.merges)
			}
			s.onlyAuditLine(t)
		})
	}
}

func TestBitbucketMergeRefusesEveryOtherCaller(t *testing.T) {
	t.Run("merge", func(t *testing.T) { refusesEveryOtherCaller(t, BitbucketMergePath, bitbucketMergeCall()) })
	t.Run("draft", func(t *testing.T) { refusesEveryOtherCaller(t, BitbucketDraftPath, bitbucketDraftCall("draft")) })
}

func refusesEveryOtherCaller(t *testing.T, path string, call any) {
	t.Helper()
	sent, err := json.Marshal(call)
	if err != nil {
		t.Fatal(err)
	}
	s, up, _ := bitbucketMergeSvc(t)
	for name, tok := range map[string]string{
		"a run's identity":                 s.runToken(),
		"a job":                            s.jobToken(),
		"a review job":                     s.reviewJobToken(),
		"a build":                          s.buildToken(),
		"a person":                         s.personToken(testPersonAccount),
		"the coordinator":                  s.personToken(testCoordinatorAccount),
		"a launcher":                       s.personToken(testLauncherAccount),
		"a verifier":                       s.personToken(testVerifierSA),
		"a stranger":                       s.personToken(testOtherPerson),
		"the orchestrator through gcloud":  s.orchestratorToken(func(c map[string]any) { c["aud"] = GcloudAudience }),
		"the orchestrator through the ADC": s.orchestratorToken(func(c map[string]any) { c["aud"] = ADCAudience }),
	} {
		if resp, body := s.callPerson(t, path, string(sent), tok); resp.StatusCode != StatusUnverified {
			t.Errorf("%s: HTTP %d %s", name, resp.StatusCode, body)
		}
	}
	if got := s.audit.String(); got != "" {
		t.Errorf("a caller nobody verified wrote a line: %s", got)
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		before := len(s.auditLines(t))
		resp, body := s.callPerson(t, path, string(sent), s.orchestratorToken(), func(r *http.Request) { r.Header.Set(h, "x") })
		if resp.StatusCode != StatusUnverified || len(s.auditLines(t)) != before+1 {
			t.Errorf("with %s: HTTP %d %s", h, resp.StatusCode, body)
		}
	}
	if n := up.count(); n != 0 {
		t.Errorf("Bitbucket saw %d calls, want none", n)
	}
}

func TestBitbucketMergeRateLimited(t *testing.T) {
	s, up, _ := bitbucketMergeSvc(t)
	for range mergeMintPerRepo {
		if resp, body := s.askBitbucketMerge(t, s.orchestratorToken(), bitbucketMergeCall()); resp.StatusCode != http.StatusOK {
			t.Fatalf("HTTP %d %s", resp.StatusCode, body)
		}
	}
	before := up.count()
	resp, body := s.askBitbucketMerge(t, s.orchestratorToken(), bitbucketMergeCall())
	if e := refusal(t, resp.StatusCode, body); e.Reason != string(reasonRateLimited) || up.count() != before {
		t.Errorf("reason %q, and Bitbucket saw %d more calls", e.Reason, up.count()-before)
	}
	// A draft change is counted with the merges.
	sent, err := json.Marshal(bitbucketDraftCall("draft"))
	if err != nil {
		t.Fatal(err)
	}
	resp, body = s.callPerson(t, BitbucketDraftPath, string(sent), s.orchestratorToken())
	if e := refusal(t, resp.StatusCode, body); e.Reason != string(reasonRateLimited) || up.count() != before {
		t.Errorf("draft: reason %q, and Bitbucket saw %d more calls", e.Reason, up.count()-before)
	}
}

func TestBitbucketMergeUnauditedMergesNothing(t *testing.T) {
	s, up, _ := bitbucketMergeSvc(t, func(_ *svc, cfg *Config) {
		cfg.AuditLog = &recordHandler{err: errors.New("the log is not recording")}
	})
	resp, body := s.askBitbucketMerge(t, s.orchestratorToken(), bitbucketMergeCall())
	if e := refusal(t, resp.StatusCode, body); e.Reason != bitbucket.MergeUnrecorded || mergesAsked(up) != 0 {
		t.Errorf("reason %q, and Bitbucket saw %d writes", e.Reason, mergesAsked(up))
	}
}

func bitbucketDraftCall(state string) creds.BitbucketDraftRequest {
	return creds.BitbucketDraftRequest{BitbucketMergeRequest: bitbucketMergeCall(), State: state}
}

// The daemon's own client through the real handler, both ways.
func TestBitbucketDraftIsChangedForTheDaemon(t *testing.T) {
	pr := "/2.0/repositories/" + testBitbucketRepo + "/pullrequests/3"
	for _, draft := range []bool{true, false} {
		s, up, answers := bitbucketMergeSvc(t)
		flag := func(draft bool) string {
			return strings.Replace(bitbucketMergePR("OPEN", "main", landHead), `{"id":3`, fmt.Sprintf(`{"id":3,"draft":%v`, draft), 1)
		}
		answers["GET "+pr], answers["PUT "+pr] = flag(!draft), flag(draft)
		c := &creds.ServiceBitbucketMerge{URL: s.http.URL, IDToken: func(context.Context) (string, error) { return s.orchestratorToken(), nil }}
		if err := c.SetDraft(t.Context(), bitbucketMergeCall(), draft); err != nil || mergesAsked(up) != 1 {
			t.Fatalf("draft %v: %v; Bitbucket saw %d writes", draft, err, mergesAsked(up))
		}
		line := s.onlyAuditLine(t)
		for k, want := range map[string]string{"caller": testOrchestratorSA, "purpose": "bitbucket_draft", "status": StatusOK,
			"repository": s.slug, "credential": config.BitbucketSecret} {
			if got := auditField(line, k); got != want {
				t.Errorf("the line's %s = %q, want %q", k, got, want)
			}
		}
		// The same call again finds it done, writes nothing and is recorded.
		answers["GET "+pr] = flag(draft)
		if err := c.SetDraft(t.Context(), bitbucketMergeCall(), draft); err != nil || mergesAsked(up) != 1 || len(s.auditLines(t)) != 2 {
			t.Errorf("again: %v; Bitbucket saw %d writes, %d lines", err, mergesAsked(up), len(s.auditLines(t)))
		}
	}
}

func TestBitbucketDraftRefusals(t *testing.T) {
	pr := "GET /2.0/repositories/" + testBitbucketRepo + "/pullrequests/3"
	draft := bitbucketDraftCall("draft")
	moved, outside := draft, draft
	moved.HeadSHA, outside.Repository = landBase, personOtherRepo
	for name, tc := range map[string]struct {
		path, pr string
		call     any
		reason   string
	}{
		"no state":               {call: bitbucketDraftCall(""), reason: string(reasonBadRequest)},
		"the merge route's body": {call: bitbucketMergeCall(), reason: string(reasonBadRequest)},
		"another state":          {call: bitbucketDraftCall("merged"), reason: string(reasonBadRequest)},
		"a state on the merge":   {path: BitbucketMergePath, call: draft, reason: string(reasonBadRequest)},
		"another head":           {call: moved, reason: bitbucket.MergeHeadMoved},
		"a repository outside":   {call: outside, reason: string(reasonUnknownRepository)},
		"a person's":             {call: draft, pr: strings.Replace(bitbucketMergePR("OPEN", "main", landHead), mergeAuthor, "{person}", 1), reason: bitbucket.MergeOtherAuthor},
		"merged":                 {call: draft, pr: bitbucketMergePR("MERGED", "main", landHead), reason: bitbucket.MergeNotOpen},
	} {
		t.Run(name, func(t *testing.T) {
			s, up, answers := bitbucketMergeSvc(t)
			if tc.pr != "" {
				answers[pr] = tc.pr
			}
			path := tc.path
			if path == "" {
				path = BitbucketDraftPath
			}
			sent, err := json.Marshal(tc.call)
			if err != nil {
				t.Fatal(err)
			}
			resp, body := s.callPerson(t, path, string(sent), s.orchestratorToken())
			if e := refusal(t, resp.StatusCode, body); e.Reason != tc.reason || mergesAsked(up) != 0 {
				t.Errorf("reason %q, want %q; Bitbucket saw %d writes", e.Reason, tc.reason, mergesAsked(up))
			}
			s.onlyAuditLine(t)
		})
	}
}
