package credsvc

// PK5's half of the one-provider-key change: the route's gate and the access
// sentence (D3670, F14). One project entry serves every repository the policy
// admits, so the project's published allow_repos and the provider's own
// allow_data_to are what say which repositories may spend it — the bound that
// replaced D3008's entry-per-repository existence.
//
// The red step is a repository the provider's allow_data_to does not name: with
// the project entry served (PK1), such a repository is forwarded today, and the
// gate refuses it before the bundle is read. Every case here asserts the bundle
// was NOT read, which is the ordering the acceptance names: no policy refusal
// may read the project entry, and the read count is what proves it.
//
// Everything is hermetic (Convention 9) and every value comes from fakeCred
// (Convention 2): no test here holds a credential- or slug-shaped literal.

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
)

// projectEntryProvider is one provider block for the fixtures below, in the
// shape testPolicyDocProvidersWith writes, with allow_data_to appended when the
// case writes one. An absent list is what every existing fixture uses, so the
// two spellings are both reachable from here.
func projectEntryProvider(name, allowDataTo string) string {
	return `"` + name + `": {"kind": "anthropic-compat", "base_url": "https://` + name + `.example.com/api/v1", ` +
		`"auth": "bearer", "secret": "` + name + `-secret", "models": ["` + name + `/*"]` + allowDataTo + `}`
}

// projectEntryPolicy is the fixture's shared node with a chosen budget document
// and providers block.
func projectEntryPolicy(budget, providers string) string {
	return `{
		"version": 9,
		"budget": ` + budget + `,
		"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"],
		"accounts": {
			"default": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]},
			"` + testAccount + `": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]}
		},
		"credentials": {"fallback": "auto"},
		"providers": {` + providers + `}
	}`
}

// projectEntryBundle is the installation's bundle with one project entry per
// provider named, each carrying its own value so a call says which entry served
// it.
func projectEntryBundle(t *testing.T, providers ...string) []byte {
	t.Helper()
	doc := append([]byte{}, testBundleDoc(t)...)
	for _, p := range providers {
		doc = append(doc, projectEntryDoc(t, projectEntryKeyFor(t, p), fakeCred(t, "project-"+p), testProviderBase, providerAuthBearer)...)
	}
	return doc
}

// projectEntrySvc is the fixture with a chosen policy and bundle installed: the
// state the cases below are about, with the verifier built for both job accounts
// so a call can be made for either repository.
func projectEntrySvc(t *testing.T, policyDoc string, bundle []byte) (*svc, *logBuf) {
	t.Helper()
	return auditSvc(t, func(s *svc, cfg *Config) {
		s.policy.shared = decodeTestPolicy(t, policyDoc)
		s.src.docs = [][]byte{bundle}
		auth, err := NewAuthenticator(AuthConfig{
			Project:         testProject,
			FirebaseProject: testFirebase,
			Audience:        testAudience,
			JobAccounts:     []string{testJobSA, testOtherSA},
			Keys:            s.keys,
			JobKeys:         s.jobKeys,
			Outcomes:        RTDBOutcomes{DB: s.db},
			Now:             func() time.Time { return s.now },
		})
		if err != nil {
			t.Fatalf("the fixture's own verifier configuration is not one NewAuthenticator accepts: %v", err)
		}
		cfg.Auth, s.auth = auth, auth
	})
}

// assertProviderRefusedBeforeTheBundle is the shared assertion: the call is
// refused with wantErr, the provider is never reached, the bundle is never read
// (the ordering the acceptance names), and exactly one audit line is written
// naming no credential.
func assertProviderRefusedBeforeTheBundle(t *testing.T, s *svc, auditLog *logBuf, resp *http.Response, body []byte, wantErr string) {
	t.Helper()
	if resp.StatusCode != StatusRequestRefused {
		t.Fatalf("the call is answered %d, want %d: %s", resp.StatusCode, StatusRequestRefused, body)
	}
	e := refusal(t, resp.StatusCode, body)
	if e.Error != wantErr {
		t.Errorf("the refusal is %q, want %q: %s", e.Error, wantErr, e.Message)
	}
	if n := s.up.Count(); n != 0 {
		t.Errorf("the provider saw %d requests, want none: the call was refused before it was forwarded", n)
	}
	if n := s.src.readCount(); n != 0 {
		t.Errorf("the bundle was read %d times before the refusal, want none: no policy refusal may read the project entry", n)
	}
	lines := forwardLines(t, auditLog)
	if len(lines) != 1 {
		t.Fatalf("the refusal wrote %d audit lines, want exactly 1: %v", len(lines), lines)
	}
	checkAuditShape(t, lines[0])
	if c := auditField(lines[0], "credential"); c != "" {
		t.Errorf("the audit line names the credential %q: no credential was read", c)
	}
}

// TestTheProjectEntryIsNotReadWithoutAnAllowList: a project that publishes no
// model allow-list refuses every provider call (requestNoAllowListRefusal), and
// it does so before the bundle — the project entry a switched-on repository
// would otherwise be served is never read.
func TestTheProjectEntryIsNotReadWithoutAnAllowList(t *testing.T) {
	s, auditLog := projectEntrySvc(t,
		projectEntryPolicy(`{"mode": "enforce", "per_run_usd": 5}`,
			projectEntryProvider(routedProvider, `, "allow_data_to": ["`+testRepoPath+`"]`)),
		projectEntryBundle(t, routedProvider))
	resp, body := s.callPath(t, ProviderRoutePath, routedCallBody(routedModel), routedName(routedProvider))
	assertProviderRefusedBeforeTheBundle(t, s, auditLog, resp, body, ErrorProviderNotAllowed)
}

// TestTheProjectEntryIsNotReadForAProviderTheBlockDoesNotName: the published
// providers block must name the provider a call asks for, and the bundle's own
// entry for a provider it does not name is never read.
func TestTheProjectEntryIsNotReadForAProviderTheBlockDoesNotName(t *testing.T) {
	s, auditLog := projectEntrySvc(t,
		projectEntryPolicy(routedBudget(testModel, routedModel),
			projectEntryProvider(routedProvider, `, "allow_data_to": ["`+testRepoPath+`"]`)),
		projectEntryBundle(t, routedProvider, routedStranger))
	resp, body := s.callPath(t, ProviderRoutePath, routedCallBody(routedModel), routedName(routedStranger))
	assertProviderRefusedBeforeTheBundle(t, s, auditLog, resp, body, ErrorProviderNotAllowed)
}

// TestTheProjectEntryIsNotReadForAModelOutsideTheList: a model the project's
// allow-list does not hold is refused by the gateway's own check over the
// policy's routes, before the bundle — so the project entry is not read to
// serve it.
func TestTheProjectEntryIsNotReadForAModelOutsideTheList(t *testing.T) {
	s, auditLog := projectEntrySvc(t,
		projectEntryPolicy(routedBudget(testModel),
			projectEntryProvider(routedProvider, `, "allow_data_to": ["`+testRepoPath+`"]`)),
		projectEntryBundle(t, routedProvider))
	resp, body := s.callPath(t, ProviderRoutePath, routedCallBody(routedModel), routedName(routedProvider))
	assertProviderRefusedBeforeTheBundle(t, s, auditLog, resp, body, ErrorProviderNotAllowed)
}

// TestTheProjectEntryIsNotReadForARepositoryOutsideAllowDataTo is the plan's red
// step: with the project entry served (PK1), a repository the provider's
// allow_data_to does not name is forwarded today; the gate refuses it
// provider_not_allowed before the bundle is read (D3670, F14).
func TestTheProjectEntryIsNotReadForARepositoryOutsideAllowDataTo(t *testing.T) {
	s, auditLog := projectEntrySvc(t,
		projectEntryPolicy(routedBudget(testModel, routedModel),
			projectEntryProvider(routedProvider, `, "allow_data_to": ["`+testRepoPath+`"]`)),
		projectEntryBundle(t, routedProvider))
	// The call is made for the repository the provider's allow_data_to does NOT
	// name; the project entry would serve it, and the gate must not.
	resp, body := s.callAs(t, testOtherRepoPath, ProviderRoutePath, routedCallBody(routedModel), routedName(routedProvider))
	assertProviderRefusedBeforeTheBundle(t, s, auditLog, resp, body, ErrorProviderNotAllowed)
}

// TestTheProjectEntryIsNotReadForASlugTheAllowListDoesNotHold: the slug must
// resolve back to a repository the project's allow_repos admits
// (canonicalOfSlug), and a project that no longer admits the run's repository
// refuses the call before the bundle — so no project entry is read for it.
func TestTheProjectEntryIsNotReadForASlugTheAllowListDoesNotHold(t *testing.T) {
	// The project admits only the other repository: the run's own slug no longer
	// resolves through allow_repos, which is the state `project repos rm` leaves.
	policyDoc := `{
		"version": 9,
		"budget": ` + routedBudget(testModel, routedModel) + `,
		"allow_repos": ["` + testOtherRepo + `"],
		"accounts": {
			"default": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]},
			"` + testAccount + `": {"allow_repos": ["` + testRepo + `", "` + testOtherRepo + `"]}
		},
		"credentials": {"fallback": "auto"},
		"providers": {` + projectEntryProvider(routedProvider, `, "allow_data_to": ["`+testRepoPath+`"]`) + `}
	}`
	s, auditLog := projectEntrySvc(t, policyDoc, projectEntryBundle(t, routedProvider))
	resp, body := s.callPath(t, ProviderRoutePath, routedCallBody(routedModel), routedName(routedProvider))
	assertProviderRefusedBeforeTheBundle(t, s, auditLog, resp, body, ErrorProviderNotAllowed)
}

// TestAnOpenProviderServesTheAdmittedRepository is the other half of D3670: a
// provider whose allow_data_to is absent is open to every repository the policy
// admits, so the project entry IS served — the gate admits what it must not
// refuse. It is the control the refusals above are read against, and it checks
// the offering's own path (ownNamedEntries) for the same repository, so the
// route and the cascade agree.
func TestAnOpenProviderServesTheAdmittedRepository(t *testing.T) {
	s, _ := projectEntrySvc(t,
		projectEntryPolicy(routedBudget(testModel, routedModel),
			projectEntryProvider(routedProvider, "")),
		projectEntryBundle(t, routedProvider))

	// The route forwards the call: the open provider admits this repository.
	resp, body := s.callPath(t, ProviderRoutePath, routedCallBody(routedModel), routedName(routedProvider))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is answered %d, want the provider's 200: %s", resp.StatusCode, body)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the provider saw %d requests, want 1: an open provider serves the repository the policy admits", n)
	}

	// And the offering holds the project entry for the same repository: the two
	// paths read one predicate, so neither refuses what the other serves.
	b, err := ParseBundle(projectEntryBundle(t, routedProvider))
	if err != nil {
		t.Fatalf("ParseBundle of the project entry: %v", err)
	}
	name := projectEntryKeyFor(t, routedProvider)
	offered := ownNamedEntries(nil, s.policy.shared, b, s.slug, testRepo)
	if !slices.ContainsFunc(offered, func(c creds.Credential) bool { return c.Name == name }) {
		t.Fatalf("the offering holds %v for a repository the open provider serves, want the project entry %s", offered, name)
	}
}

// TestTheProjectEntryIsNotOfferedToARepositoryOutsideAllowDataTo is the
// offering's own half of the route's refusal above: a repository the provider's
// allow_data_to does not name is not offered the project entry either, so the
// bound D3670 names is not a rule of the route alone (contract-project-entry.md:
// the bound reaches the offering). The route's refusal test would stay green
// with the offering's guard deleted; this case is what the guard answers to.
func TestTheProjectEntryIsNotOfferedToARepositoryOutsideAllowDataTo(t *testing.T) {
	s, _ := projectEntrySvc(t,
		projectEntryPolicy(routedBudget(testModel, routedModel),
			projectEntryProvider(routedProvider, `, "allow_data_to": ["`+testRepoPath+`"]`)),
		projectEntryBundle(t, routedProvider))
	b, err := ParseBundle(projectEntryBundle(t, routedProvider))
	if err != nil {
		t.Fatalf("ParseBundle of the project entry: %v", err)
	}
	name := projectEntryKeyFor(t, routedProvider)
	// The offering is read for the repository the provider's allow_data_to does
	// NOT name: the project entry exists in the bundle and the resolver would
	// answer it, so only the guard keeps it out of the offering.
	offered := ownNamedEntries(nil, s.policy.shared, b, testSlug(t, testOtherRepoPath), testOtherRepo)
	if slices.ContainsFunc(offered, func(c creds.Credential) bool { return c.Name == name }) {
		t.Fatalf("the offering holds the project entry %s for a repository outside its allow_data_to, want it not offered: %v", name, offered)
	}
}

// TestAWildcardAllowListServesTheProviderEntry: a project whose allow_repos is a
// pattern still serves the run's repository, which an exact-entry search of the
// slug could not resolve.
func TestAWildcardAllowListServesTheProviderEntry(t *testing.T) {
	pol := projectEntryPolicy(routedBudget(testModel, routedModel), projectEntryProvider(routedProvider, ""))
	pol = strings.Replace(pol, `"allow_repos": ["`+testRepo+`", "`+testOtherRepo+`"],
		"accounts"`, `"allow_repos": ["*"],
		"accounts"`, 1)
	s, _ := projectEntrySvc(t, pol, projectEntryBundle(t, routedProvider))
	resp, body := s.callPath(t, ProviderRoutePath, routedCallBody(routedModel), routedName(routedProvider))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call is answered %d, want 200 under allow_repos [\"*\"]: %s", resp.StatusCode, body)
	}
}
