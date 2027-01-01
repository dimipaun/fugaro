package credsvc

// The follow-up trust route (docs/followup-trust, R3, R4, R14).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

const (
	trustGitHubRepo    = "github/acme/app"
	trustBitbucketRepo = "bitbucket/acme/app"
	trustAna           = "user:ana@example.com"
	trustBen           = "user:ben@example.com"
	trustGitHubID      = "1001"
	trustBitbucketID   = "557058:00000000-0000-0000-0000-000000000001"
)

// trustRecords is a roster and a map of accounts, each replaceable by a failure.
type trustRecords struct {
	scopeRecords
	accounts    []accesslib.Account
	accountsErr error
}

func (r *trustRecords) Accounts(context.Context) (accesslib.Accounts, error) {
	return accesslib.Accounts{List: r.accounts}, r.accountsErr
}

// trustWorld is Ana linked on both hosts, with the grants a test gives.
func trustWorld(grants ...accesslib.Grant) *trustRecords {
	return &trustRecords{
		scopeRecords: scopeRecords{found: true, grants: grants},
		accounts:     []accesslib.Account{{User: trustAna, GitHub: trustGitHubID, Bitbucket: trustBitbucketID}},
	}
}

// trustSvc is a service whose policy admits both hosts' acme workspaces, and
// whose legacy Bitbucket token covers acme.
func trustSvc(t *testing.T, records FollowUpTrustRecords, mutate ...func(*svc, *Config)) *svc {
	t.Helper()
	return projectsSvc(t, newProjectsFake(), append([]func(*svc, *Config){func(s *svc, cfg *Config) {
		s.policy.shared = trustPolicy(t, `"github/acme/*", "bitbucket/acme/*"`)
		cfg.FollowUpTrust = records
	}}, mutate...)...)
}

func trustPolicy(t *testing.T, allow string) *projectpolicy.Policy {
	t.Helper()
	return decodeTestPolicy(t, `{"version": 16, "budget": `+testBudgetDoc+`, "allow_repos": [`+allow+`],
		"bitbucket_token": {"allow_repos": ["bitbucket/acme/*"]}}`)
}

// trustRun is a run of repo with a branch of its own.
func (s *svc) trustRun(t *testing.T, repo string, mutate ...func(map[string]any)) string {
	t.Helper()
	provider, path, _ := strings.Cut(repo, "/")
	slug := testSlug(t, path)
	if provider == "bitbucket" {
		slug = bitbucketSlug(t, path)
	}
	return s.runToken(append([]func(map[string]any){func(c map[string]any) {
		c["fs"], c["frp"], c["fb"] = slug, repo, "fugaro/"+s.run
		c["sub"] = "r~" + slug + "~" + s.run
		c["user_id"] = c["sub"]
	}}, mutate...)...)
}

func (s *svc) trustPost(t *testing.T, run, body string) (int, []byte) {
	t.Helper()
	resp := s.postTokens(t, FollowUpTrustPath, body, run, s.jobToken(), s.job)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func trustBody(t *testing.T, ids ...string) string {
	t.Helper()
	raw, err := json.Marshal(creds.FollowUpTrustRequest{IDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (s *svc) trustAsk(t *testing.T, repo string, ids ...string) creds.FollowUpTrustAnswer {
	t.Helper()
	status, raw := s.trustPost(t, s.trustRun(t, repo), trustBody(t, ids...))
	if status != http.StatusOK {
		t.Fatalf("the route answered %d: %s", status, raw)
	}
	var ans creds.FollowUpTrustAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		t.Fatal(err)
	}
	return ans
}

func TestFollowUpTrust(t *testing.T) {
	const op, admin, viewer = accesslib.RoleOperator, accesslib.RoleAdmin, accesslib.RoleViewer
	grant := func(member string, role accesslib.Role, scope string) []accesslib.Grant {
		return []accesslib.Grant{scopeGrant(t, member, role, scope)}
	}
	for name, c := range map[string]struct {
		repo            string
		grants          []accesslib.Grant
		change          func(*svc, *Config, *trustRecords)
		ids             []string
		trusted, linked bool
	}{
		"operator":                    {grants: grant(trustAna, op, "project"), trusted: true, linked: true},
		"admin of the repository":     {grants: grant(trustAna, admin, trustGitHubRepo), trusted: true, linked: true},
		"operator on Bitbucket":       {repo: trustBitbucketRepo, grants: grant(trustAna, op, "all-repos"), trusted: true, linked: true},
		"viewer":                      {grants: grant(trustAna, viewer, "project"), linked: true},
		"another repository's grant":  {grants: grant(trustAna, admin, "github/acme/other"), linked: true},
		"another person's grant":      {grants: grant(trustBen, admin, "project"), linked: true},
		"an address in another case":  {grants: grant("user:Ana@example.com", op, "project"), trusted: true, linked: true},
		"a project scope":             {repo: trustBitbucketRepo, grants: grant(trustAna, op, "bitbucket/acme/core/*"), trusted: true, linked: true},
		"another project's scope":     {repo: trustBitbucketRepo, grants: grant(trustAna, op, "bitbucket/acme/libs/*"), linked: true},
		"unlinked":                    {grants: grant(trustAna, op, "project"), ids: []string{"1002"}},
		"an unknown ID form":          {grants: grant(trustAna, op, "project"), ids: []string{"ana", " 1001", trustBitbucketID}},
		"the other host's ID":         {repo: trustBitbucketRepo, grants: grant(trustAna, op, "project"), ids: []string{trustGitHubID}},
		"an address spelled two ways": {grants: append(grant(trustAna, op, "project"), grant("user:Ana@example.com", op, "project")...), linked: true},
		"two holders": {grants: grant(trustAna, op, "project"), change: func(_ *svc, _ *Config, r *trustRecords) {
			r.accounts = append(r.accounts, accesslib.Account{User: trustBen, GitHub: trustGitHubID})
		}},
		"an unadmitted repository": {grants: grant(trustAna, op, "project"), change: func(s *svc, _ *Config, _ *trustRecords) {
			s.policy.shared = trustPolicy(t, `"github/acme/other"`)
		}},
		"no policy": {grants: grant(trustAna, op, "project"), change: func(s *svc, _ *Config, _ *trustRecords) {
			s.policy.shared, s.policy.sharedFound = nil, false
		}},
		"no roster": {change: func(_ *svc, _ *Config, r *trustRecords) { r.found = false }},
		"a roster whose last grant was revoked": {linked: true, change: func(_ *svc, _ *Config, r *trustRecords) {
			r.found, r.migrated = false, true
		}},
		"no map":      {grants: grant(trustAna, op, "project"), change: func(_ *svc, _ *Config, r *trustRecords) { r.accounts = nil }},
		"no database": {change: func(_ *svc, cfg *Config, _ *trustRecords) { cfg.FollowUpTrust = RTDBAccess{} }},
		"a project no token covers, and another grant": {repo: trustBitbucketRepo, trusted: true, linked: true,
			grants: append(grant(trustAna, admin, "bitbucket/acme/core/*"), grant(trustAna, op, trustBitbucketRepo)...),
			change: func(_ *svc, cfg *Config, _ *trustRecords) { cfg.Selector = trustSelector(bbtokens.ClassNotCovered) }},
		"a project scope no token covers": {repo: trustBitbucketRepo, linked: true,
			grants: grant(trustAna, admin, "bitbucket/acme/core/*"),
			change: func(_ *svc, cfg *Config, _ *trustRecords) { cfg.Selector = trustSelector(bbtokens.ClassNotCovered) }},
		"no token at all, and another grant": {repo: trustBitbucketRepo, trusted: true, linked: true,
			grants: append(grant(trustAna, admin, "bitbucket/acme/core/*"), grant(trustAna, op, trustBitbucketRepo)...),
			change: func(s *svc, _ *Config, _ *trustRecords) { s.src.docs = [][]byte{mintBundleDoc(t)} }},
		"a project scope and no token at all": {repo: trustBitbucketRepo, linked: true,
			grants: grant(trustAna, admin, "bitbucket/acme/core/*"),
			change: func(s *svc, _ *Config, _ *trustRecords) { s.src.docs = [][]byte{mintBundleDoc(t)} }},
	} {
		t.Run(name, func(t *testing.T) {
			records := trustWorld(c.grants...)
			s := trustSvc(t, records, func(s *svc, cfg *Config) {
				if c.change != nil {
					c.change(s, cfg, records)
				}
			})
			repo, ids := c.repo, c.ids
			if repo == "" {
				repo = trustGitHubRepo
			}
			if ids == nil {
				ids = []string{trustGitHubID, "1002"}
				if repo == trustBitbucketRepo {
					ids[0] = trustBitbucketID
				}
			}
			want := func(on bool) []string {
				if on {
					return ids[:1]
				}
				return []string{}
			}
			ans := s.trustAsk(t, repo, ids...)
			if !slices.Equal(ans.Trusted, want(c.trusted)) || !slices.Equal(ans.Linked, want(c.linked)) {
				t.Errorf("answer = %+v, want trusted %v, linked %v", ans, want(c.trusted), want(c.linked))
			}
			line := s.onlyAuditLine(t)
			for field, want := range map[string]string{"purpose": PurposeFollowUpTrust, "status": StatusOK, "run": s.run, "job": s.job, "credential": "", "caller": testJobSA} {
				if got := auditField(line, field); got != want {
					t.Errorf("the line's %s = %q, want %q", field, got, want)
				}
			}
			if auditField(line, "repository") == "" {
				t.Errorf("the line names no repository: %v", line)
			}
		})
	}
}

// trustSelector refuses every selection with its class.
type trustSelector bbtokens.RefusalClass

func (c trustSelector) Select(context.Context, bbtokens.Snapshot, string, bool) (bbtokens.Choice, error) {
	return bbtokens.Choice{}, &bbtokens.Refusal{Class: bbtokens.RefusalClass(c)}
}

func TestABudgetAdminNeedsAGrant(t *testing.T) {
	records := trustWorld()
	s := trustSvc(t, records, func(_ *svc, cfg *Config) { cfg.Identity.ImplicitAdmins = []string{"ana@example.com"} })
	if ans := s.trustAsk(t, trustGitHubRepo, trustGitHubID); len(ans.Trusted) != 0 || len(ans.Linked) != 1 {
		t.Errorf("a budget admin with no grant = %+v, want linked and not trusted", ans)
	}
	records.grants = []accesslib.Grant{scopeGrant(t, trustAna, accesslib.RoleOperator, "project")}
	if ans := s.trustAsk(t, trustGitHubRepo, trustGitHubID); len(ans.Trusted) != 1 {
		t.Errorf("a budget admin with a grant = %+v, want trusted", ans)
	}
}

// TestARevokedRoleStopsAtOnce runs over the real reader: nothing is kept
// between two asks.
func TestARevokedRoleStopsAtOnce(t *testing.T) {
	fake := gcpfake.NewRTDB(t)
	db, err := rtdb.New(fake.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	roster := func(grants ...accesslib.Grant) {
		t.Helper()
		raw, err := accesslib.Encode(grants)
		if err != nil {
			t.Fatal(err)
		}
		var node any
		if err := json.Unmarshal(raw, &node); err != nil {
			t.Fatal(err)
		}
		fake.Set(accesslib.PathNode, node)
	}
	ben := scopeGrant(t, trustBen, accesslib.RoleAdmin, "project")
	roster(ben, scopeGrant(t, trustAna, accesslib.RoleOperator, "project"))
	fake.Set(accesslib.PathAccounts, map[string]any{"accounts": []any{map[string]any{"user": trustAna, "github": trustGitHubID}}})
	s := trustSvc(t, RTDBAccess{DB: db})
	if ans := s.trustAsk(t, trustGitHubRepo, trustGitHubID); !slices.Equal(ans.Trusted, []string{trustGitHubID}) {
		t.Fatalf("before the revoke: %+v", ans)
	}
	roster(ben)
	if ans := s.trustAsk(t, trustGitHubRepo, trustGitHubID); len(ans.Trusted) != 0 || len(ans.Linked) != 1 {
		t.Errorf("after the revoke: %+v, want linked and not trusted", ans)
	}
	fake.Set(accesslib.PathAccounts, nil)
	if ans := s.trustAsk(t, trustGitHubRepo, trustGitHubID); len(ans.Linked) != 0 {
		t.Errorf("after the unlink: %+v, want nobody", ans)
	}
}

func TestLinkedIsNotTrusted(t *testing.T) {
	records := trustWorld(scopeGrant(t, trustAna, accesslib.RoleViewer, "project"))
	records.accounts = append(records.accounts,
		accesslib.Account{User: trustBen, GitHub: "1002"}, // no role
		accesslib.Account{User: trustBen, GitHub: "1003"},
		accesslib.Account{User: "user:cy@example.com", GitHub: "1003"})
	s := trustSvc(t, records)
	ans := s.trustAsk(t, trustGitHubRepo, "1003", "1002", trustGitHubID)
	slices.Sort(ans.Linked)
	if len(ans.Trusted) != 0 || !slices.Equal(ans.Linked, []string{trustGitHubID, "1002"}) {
		t.Errorf("answer = %+v, want the viewer and the person with no role linked, and nobody trusted", ans)
	}
}

func TestFollowUpTrustRefusesOtherClasses(t *testing.T) {
	for name, tok := range map[string]func(*svc) string{
		"job":          func(s *svc) string { return s.jobToken() },
		"review job":   func(s *svc) string { return s.reviewJobToken() },
		"build":        func(s *svc) string { return s.buildToken() },
		"verifier":     func(s *svc) string { return s.personToken(testVerifierSA) },
		"orchestrator": func(s *svc) string { return s.orchestratorToken() },
		"coordinator":  func(s *svc) string { return s.personToken(testCoordinatorAccount) },
		"launcher":     func(s *svc) string { return s.launcherToken() },
		"person":       func(s *svc) string { return s.personToken(testPersonAccount) },
	} {
		t.Run(name, func(t *testing.T) {
			records := trustWorld()
			s := trustSvc(t, records)
			resp, body := s.callPerson(t, FollowUpTrustPath, trustBody(t, trustGitHubID), tok(s))
			if resp.StatusCode != StatusUnverified || records.reads != 0 {
				t.Fatalf("answered %d after %d roster reads: %s", resp.StatusCode, records.reads, body)
			}
			line := s.onlyAuditLine(t)
			if auditField(line, "purpose") != PurposeFollowUpTrust || auditField(line, "caller") == "" {
				t.Errorf("audit line = %v", line)
			}
		})
	}
	for name, mutate := range map[string]func(map[string]any){
		"review run":                         func(c map[string]any) { delete(c, "fb"); c["fpr"] = []any{7} },
		"review run that carries a branch":   func(c map[string]any) { c["fpu"] = token.PurposeReview },
		"a run with no branch and no review": func(c map[string]any) { delete(c, "fb") },
	} {
		t.Run(name, func(t *testing.T) {
			records := trustWorld()
			s := trustSvc(t, records)
			status, body := s.trustPost(t, s.trustRun(t, trustGitHubRepo, mutate), trustBody(t, trustGitHubID))
			if status != StatusUnverified || records.reads != 0 {
				t.Fatalf("answered %d after %d roster reads: %s", status, records.reads, body)
			}
			if e := refusal(t, status, body); e.Message != followUpTrustReview {
				t.Errorf("the refusal says %q", e.Message)
			}
			s.trustRefusalLine(t, ErrorUnverifiedRunIdentity)
		})
	}
}

// trustRefusalLine is the one line a refused run leaves, with no account ID.
func (s *svc) trustRefusalLine(t *testing.T, status string) {
	t.Helper()
	line := s.onlyAuditLine(t)
	if auditField(line, "purpose") != PurposeFollowUpTrust || auditField(line, "status") != status || auditField(line, "run") != s.run {
		t.Errorf("audit line = %v, want status %s", line, status)
	}
	if strings.Contains(s.audit.String(), trustGitHubID) {
		t.Errorf("the audit line names an account ID: %s", s.audit.String())
	}
}

func TestTheAnswerNamesNoPerson(t *testing.T) {
	s := trustSvc(t, trustWorld(scopeGrant(t, trustAna, accesslib.RoleAdmin, "project")))
	status, body := s.trustPost(t, s.trustRun(t, trustGitHubRepo), trustBody(t, trustGitHubID, "1002"))
	if want := `{"trusted":["1001"],"linked":["1001"]}`; status != http.StatusOK || string(body) != want {
		t.Errorf("answered %d %s, want %s", status, body, want)
	}
	for name, text := range map[string]string{"audit": s.audit.String(), "log": s.logs.String()} {
		for _, leak := range []string{trustGitHubID, "1002", "ana@", "admin"} {
			if strings.Contains(text, leak) {
				t.Errorf("the %s holds %q: %s", name, leak, text)
			}
		}
	}
}

func TestARunIsAnsweredForItsOwnRepository(t *testing.T) {
	s := trustSvc(t, trustWorld(scopeGrant(t, trustAna, accesslib.RoleAdmin, "github/acme/other")))
	status, body := s.trustPost(t, s.trustRun(t, trustGitHubRepo),
		`{"ids":["1001"],"repository":"github/acme/other","repo":"acme/other","provider":"github"}`)
	if status != http.StatusOK || string(body) != `{"trusted":[],"linked":["1001"]}` {
		t.Errorf("a request naming another repository answered %d %s", status, body)
	}
	if ans := s.trustAsk(t, "github/acme/other", trustGitHubID); len(ans.Trusted) != 1 {
		t.Errorf("that repository's own run = %+v, want trusted", ans)
	}
}

func TestFollowUpTrustUnreadable(t *testing.T) {
	boom := errors.New("user:ana@example.com holds 1001")
	projectGrant := scopeGrant(t, trustAna, accesslib.RoleAdmin, "bitbucket/acme/core/*")
	for name, change := range map[string]func(*svc, *Config, *trustRecords){
		"the roster":        func(_ *svc, _ *Config, r *trustRecords) { r.readErr = boom },
		"the roster's mark": func(_ *svc, _ *Config, r *trustRecords) { r.found, r.migratedErr = false, boom },
		"the map":           func(_ *svc, _ *Config, r *trustRecords) { r.accountsErr = boom },
		"the policy":        func(s *svc, _ *Config, _ *trustRecords) { s.policy.sharedErr = boom },
		"no reader":         func(_ *svc, cfg *Config, _ *trustRecords) { cfg.FollowUpTrust = nil },
		"a throttled token": func(_ *svc, cfg *Config, _ *trustRecords) { cfg.Selector = trustSelector(bbtokens.ClassThrottled) },
		"a broken token":    func(_ *svc, cfg *Config, _ *trustRecords) { cfg.Selector = trustSelector(bbtokens.ClassBroken) },
		"a failed bundle":   func(s *svc, _ *Config, _ *trustRecords) { s.src.errs = []error{boom} },
		"an unconfirmed token": func(s *svc, cfg *Config, _ *trustRecords) {
			// A project token whose own project could not be read.
			fake := newProjectsFake()
			fake.answer["app"] = projectDoc{status: http.StatusInternalServerError}
			s.policy.shared = decodeTestPolicy(t, `{"version": 16, "budget": `+testBudgetDoc+`, "allow_repos": ["bitbucket/acme/*"],
				"bitbucket_tokens": {"entries": [{"name": "`+config.BitbucketTokenKey("core")+`", "type": "project", "coverage": ["bitbucket/acme/*"],
					"project_uuid": "{00000000-0000-0000-0000-000000000001}"}]}}`)
			s.src.docs = [][]byte{append(testBundleDoc(t), []byte(config.BitbucketTokenKey("core")+": "+fakeCred(t, "core")+"\n")...)}
			cfg.Selector = NewBitbucketTokenStore(s.pairs, &http.Client{Transport: fake})
		},
		"a failed project read behind a second grant": func(s *svc, cfg *Config, r *trustRecords) {
			r.grants = append(r.grants, scopeGrant(t, trustAna, accesslib.RoleViewer, "project"))
			cfg.Selector = trustSelector(bbtokens.ClassThrottled)
		},
	} {
		t.Run(name, func(t *testing.T) {
			records := trustWorld(projectGrant)
			s := trustSvc(t, records, func(s *svc, cfg *Config) { change(s, cfg, records) })
			status, body := s.trustPost(t, s.trustRun(t, trustBitbucketRepo), trustBody(t, trustBitbucketID))
			if status != StatusUnavailable {
				t.Fatalf("answered %d, want 503 and never nobody: %s", status, body)
			}
			if e := refusal(t, status, body); e.Error != ErrorStateUnavailable || strings.Contains(e.Message, "ana@") {
				t.Errorf("the refusal is %+v", e)
			}
			s.trustRefusalLine(t, ErrorStateUnavailable)
			if strings.Contains(s.logs.String(), "ana@") {
				t.Errorf("the log names a person: %s", s.logs.String())
			}
		})
	}
}

func TestFollowUpTrustBounds(t *testing.T) {
	many := slices.Repeat([]string{trustGitHubID}, creds.MaxFollowUpTrustIDs)
	for name, body := range map[string]string{
		"no ids":          `{}`,
		"null":            `{"ids":null}`,
		"an empty list":   `{"ids":[]}`,
		"an empty ID":     trustBody(t, trustGitHubID, ""),
		"one too many":    trustBody(t, append(slices.Clone(many), trustGitHubID)...),
		"a number":        `{"ids":[1001]}`,
		"no JSON":         `ids=1001`,
		"no body":         ``,
		"a body too long": `{"ids":["1001"],"x":"` + strings.Repeat("x", maxFollowUpTrustBytes) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := trustSvc(t, trustWorld())
			status, raw := s.trustPost(t, s.trustRun(t, trustGitHubRepo), body)
			if status != StatusRequestRefused {
				t.Fatalf("answered %d, want 400: %s", status, raw)
			}
			if strings.Contains(string(raw), trustGitHubID) {
				t.Errorf("the refusal repeats an ID: %s", raw)
			}
			s.trustRefusalLine(t, ErrorRequestRefused)
		})
	}
	s := trustSvc(t, trustWorld())
	if ans := s.trustAsk(t, trustGitHubRepo, many...); len(ans.Linked) == 0 {
		t.Error("the most IDs a request may hold were not answered")
	}
	status, body := s.trustPost(t, s.trustRun(t, trustGitHubRepo), `{"ids":["1001"],"newer":{"a":1}}`)
	if status != http.StatusOK {
		t.Errorf("a field this service does not know answered %d: %s", status, body)
	}
}
