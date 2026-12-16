package credsvc

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitproxy"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// B2 (cross-repo-context): the Bitbucket proxy serves a run's context
// repositories read-only, from the fcr claim, and audits each request under the
// context repository.

const ctxFetchTail = ".git/info/refs?service=git-upload-pack"

// ctxClaims is a run's claim set over the fixture's own repository, as the real
// source emits it: fcr holds bare owner/name entries.
func ctxClaims(t *testing.T, mutate func(*identitywire.RunScope), entries ...string) {
	t.Helper()
	claims := repoClaimSet(bitbucketSlug(t, testBitbucketRepo))
	claims.ContextRepos = entries
	if mutate != nil {
		mutate(&claims)
	}
	withRunScope(t, claims)
}

func (s *svc) ctxCall(t *testing.T, method, rest string, body []byte) (*http.Response, []byte) {
	t.Helper()
	return s.proxySharedCall(t, method, proxyPath(rest), body, s.repo)
}

// ctxRefusedOnce asserts the refusal's class, that nothing reached the forge,
// and that exactly one line was written, naming the repository given.
func ctxRefusedOnce(t *testing.T, s *svc, up *proxyUpstream, resp *http.Response, ans []byte, class, repo string) {
	t.Helper()
	proxyRefused(t, resp, ans, StatusRequestRefused, ErrorRequestRefused, class)
	if n := up.count(); n != 0 {
		t.Errorf("the upstream saw %d calls, and a refused context read forwards nothing", n)
	}
	line := s.onlyAuditLine(t)
	if line["repository"] != bitbucketSlug(t, repo) {
		t.Errorf("the audit line names %v, want the repository %q", line["repository"], repo)
	}
}

func TestBitbucketProxyContextServesAFetchUnderTheContextRepository(t *testing.T) {
	s, up, token := proxySharedSvc(t)
	up.answerWith(http.StatusOK, "001e# service=git-upload-pack\n0000")
	ctxClaims(t, nil, proxySiblingRepo)

	resp, ans := s.ctxCall(t, http.MethodGet, proxySiblingRepo+ctxFetchTail, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the context fetch answered %d, want 200 (%s)", resp.StatusCode, ans)
	}
	if got, want := up.only(t).path, "/"+proxySiblingRepo+".git/info/refs"; got != want {
		t.Errorf("the upstream path = %q, want %q", got, want)
	}
	line := s.onlyAuditLine(t)
	if line["repository"] != bitbucketSlug(t, proxySiblingRepo) || line["status"] != StatusOK {
		t.Errorf("the audit line = %v, want the context repository's slug and ok, never the run's own", line)
	}
	if line["repository"] == bitbucketSlug(t, testBitbucketRepo) {
		t.Errorf("the line names the run's own repository")
	}
	s.noTokenAnywhere(t, token, string(ans))
}

func TestBitbucketProxyContextRunsOwnRepositoryUnchanged(t *testing.T) {
	s, up, _ := proxySharedSvc(t)
	up.answerWith(http.StatusOK, "x")
	ctxClaims(t, nil, proxySiblingRepo)
	resp, ans := s.ctxCall(t, http.MethodGet, testBitbucketRepo+ctxFetchTail, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the run's own fetch answered %d (%s)", resp.StatusCode, ans)
	}
	if line := s.onlyAuditLine(t); line["repository"] != bitbucketSlug(t, testBitbucketRepo) {
		t.Errorf("the audit line = %v, want the run's own repository", line)
	}
}

func TestBitbucketProxyContextRefusals(t *testing.T) {
	push := "git-receive-pack"
	cases := []struct {
		name   string
		claims func(*testing.T)
		method string
		rest   string
		body   []byte
		class  string
		repo   string
		mutate []func(*svc, *Config)
	}{
		{name: "a push is refused", method: http.MethodPost, rest: proxySiblingRepo + ".git/" + push,
			body: []byte(proxyUpdateRequest("refs/heads/x") + "PACK"), class: gitproxy.ReasonContextReadOnly, repo: proxySiblingRepo},
		{name: "the receive-pack advertisement is refused", method: http.MethodGet,
			rest: proxySiblingRepo + ".git/info/refs?service=" + push, class: gitproxy.ReasonContextReadOnly, repo: proxySiblingRepo},
		{name: "a REST read is refused", method: http.MethodGet,
			rest: "2.0/repositories/" + proxySiblingRepo + "/pullrequests", class: gitproxy.ReasonCallNotAllowed, repo: proxySiblingRepo},
		{name: "a name not in the claim is refused", method: http.MethodGet,
			rest: testWorkspace + "/repo-z" + ctxFetchTail, class: gitproxy.ReasonOtherRepository, repo: testBitbucketRepo},
		{name: "a read-only identity gets no context read", method: http.MethodGet, rest: proxySiblingRepo + ctxFetchTail,
			class: gitproxy.ReasonOtherRepository, repo: testBitbucketRepo,
			claims: func(t *testing.T) {
				ctxClaims(t, func(c *identitywire.RunScope) { c.Purpose = identitywire.PurposeReview }, proxySiblingRepo)
			}},
		{name: "a GitHub claim gets no context read", method: http.MethodGet, rest: proxySiblingRepo + ctxFetchTail,
			class: gitproxy.ReasonOtherRepository, repo: testBitbucketRepo,
			claims: func(t *testing.T) {
				ctxClaims(t, func(c *identitywire.RunScope) { c.Forge = identitywire.ForgeGitHub }, proxySiblingRepo)
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, up, token := proxySharedSvc(t, c.mutate...)
			if c.claims != nil {
				c.claims(t)
			} else {
				ctxClaims(t, nil, proxySiblingRepo)
			}
			resp, ans := s.ctxCall(t, c.method, c.rest, c.body)
			ctxRefusedOnce(t, s, up, resp, ans, c.class, c.repo)
			s.noTokenAnywhere(t, token, string(ans))
		})
	}
}

func TestBitbucketProxyContextPolicyReadmits(t *testing.T) {
	s, up, _ := proxySharedSvc(t, func(s *svc, cfg *Config) {
		pol := cfg.Policy.(*fakePolicy)
		pol.shared.AllowRepos = []string{testCanonical(t, testBitbucketRepo)}
	})
	ctxClaims(t, nil, proxySiblingRepo)
	resp, ans := s.ctxCall(t, http.MethodGet, proxySiblingRepo+ctxFetchTail, nil)
	ctxRefusedOnce(t, s, up, resp, ans, gitproxy.ReasonNotAdmitted, proxySiblingRepo)
}

func TestBitbucketProxyContextWorkspaceCoverage(t *testing.T) {
	for _, covered := range []bool{false, true} {
		cfg := wsConfig{repo: wsMemberRepo, accountRepos: []string{wsMemberRepo, wsMemberOtherRepo},
			covered: []string{wsMemberRepo}, admitted: []string{wsMemberRepo, wsMemberOtherRepo}}
		if covered {
			cfg.covered = append(cfg.covered, wsMemberOtherRepo)
		}
		w := newWSWorld(t, cfg)
		w.up.answerWith(http.StatusOK, wsFetchAnswer)
		claims := repoClaimSet(bitbucketSlug(t, wsMemberRepo))
		claims.ContextRepos = []string{wsMemberOtherRepo}
		withRunScope(t, claims)
		resp, ans := w.callAs(t, http.MethodGet, wsFetchPath(wsMemberOtherRepo), nil, wsMemberRepo)
		if covered {
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("a covered context repository answered %d (%s)", resp.StatusCode, ans)
			}
			if asks := w.store.asked(); len(asks) != 1 || asks[0].canonical != testCanonical(t, wsMemberOtherRepo) || asks[0].write {
				t.Errorf("the token was chosen for %+v, want the context repository as a read", asks)
			}
			continue
		}
		ctxRefusedOnce(t, w.s, w.up, resp, ans, refusalNotDeclared, wsMemberOtherRepo)
	}
}

func TestBitbucketProxyContextClaimConvertsToTheProxyForm(t *testing.T) {
	// The real source hands fcr over bare; the rules compare the qualified form.
	id := Identity{Slug: "s", Repo: testCanonical(t, testBitbucketRepo), Workflow: "w", Purpose: "code", ProfileJob: "j",
		ContextRepos: []string{proxySiblingRepo, "NOT A REPO"}}
	claims := serverRunScope{}.RunScope(id)
	want := []string{testCanonical(t, proxySiblingRepo)}
	if got := proxyIdentity(id, claims).ContextRepos; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("ContextRepos = %v, want %v", got, want)
	}
	for name, mutate := range map[string]func(*Identity, *identitywire.RunScope){
		"a build":  func(i *Identity, _ *identitywire.RunScope) { i.BuildID = "b" },
		"a review": func(_ *Identity, c *identitywire.RunScope) { c.Purpose = identitywire.PurposeReview },
		"a GitHub": func(_ *Identity, c *identitywire.RunScope) { c.Forge = identitywire.ForgeGitHub },
	} {
		i, c := id, claims
		mutate(&i, &c)
		if got := proxyIdentity(i, c).ContextRepos; len(got) != 0 {
			t.Errorf("%s caller got ContextRepos %v, want none", name, got)
		}
	}
}

func TestBitbucketProxyContextGitHubRouteRefusesABitbucketClaim(t *testing.T) {
	claims := repoClaimSet("x")
	claims.ContextRepos = []string{proxySiblingRepo}
	err := (&Server{}).admitContextRepos(context.Background(), nil, claims, []string{proxySiblingRepo})
	if err == nil || !strings.Contains(err.Error(), "Bitbucket") {
		t.Errorf("a Bitbucket claim was not refused by the GitHub context route: %v", err)
	}
}

func TestBitbucketProxyContextReactionsAreKeyedToTheContextRepository(t *testing.T) {
	widen := func(t *testing.T) func(*svc, *Config) {
		return func(_ *svc, cfg *Config) {
			cfg.Policy.(*fakePolicy).shared = decodeTestPolicy(t, wsMemberPolicyDoc(t, testBitbucketRepo, proxySiblingRepo))
		}
	}
	fetch := proxyPath(proxySiblingRepo + ctxFetchTail)

	t.Run("a 403 evicts the context repository", func(t *testing.T) {
		s, up, stub, _ := proxyReactSvc(t, widen(t))
		ctxClaims(t, nil, proxySiblingRepo)
		reactAnswerEveryWay(up, proxyAnswer{status: http.StatusForbidden})
		s.proxyCall(t, http.MethodGet, fetch, nil)
		if got, want := stub.Evicted, []string{testCanonical(t, proxySiblingRepo)}; len(got) != 1 || got[0] != want[0] {
			t.Errorf("the resolver was asked to forget %v, want the context repository %v", got, want)
		}
	})

	t.Run("a 401 is confirmed by a read of the context repository", func(t *testing.T) {
		s, up, _, _ := proxyReactSvc(t, widen(t))
		ctxClaims(t, nil, proxySiblingRepo)
		reactAnswerEveryWay(up, proxyAnswer{status: http.StatusUnauthorized})
		s.proxyCall(t, http.MethodGet, fetch, nil)
		calls := up.calls()
		if len(calls) != 2 || calls[1].path != "/2.0/repositories/"+proxySiblingRepo {
			t.Errorf("the upstream saw %+v, want the call and a confirmation read of the context repository", calls)
		}
	})
}

func TestBitbucketProxyContextWorkspaceMemberPolicyRefuses(t *testing.T) {
	w := newWSWorld(t, wsConfig{repo: wsMemberRepo, accountRepos: []string{wsMemberRepo, wsMemberOtherRepo},
		covered: []string{wsMemberRepo, wsMemberOtherRepo}, admitted: []string{wsMemberRepo, wsMemberOtherRepo}},
		func(_ *svc, _ *Config, sc *wsProxyScope) {
			// The owner covers both and the block lists both: only the member's own
			// allow_repos drops the context repository.
			sc.policy.(*fakePolicy).shared.AllowRepos = []string{testCanonical(t, wsMemberRepo)}
		})
	claims := repoClaimSet(bitbucketSlug(t, wsMemberRepo))
	claims.ContextRepos = []string{wsMemberOtherRepo}
	withRunScope(t, claims)
	resp, ans := w.callAs(t, http.MethodGet, wsFetchPath(wsMemberOtherRepo), nil, wsMemberRepo)
	ctxRefusedOnce(t, w.s, w.up, resp, ans, gitproxy.ReasonNotAdmitted, wsMemberOtherRepo)
}
