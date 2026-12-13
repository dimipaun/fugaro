package credsvc

// The workspace-pattern enrolment at the credentials service (plan task I1,
// docs/workspace-pattern-enrolment): a project whose allow_repos admits a whole
// Bitbucket workspace by pattern, and an account whose own allow_data_to names
// the same workspace. A repository of that workspace has no per-repository
// document anywhere — no repos entry, no child node, no row in a table — and
// the account's own record plus the project's allow-list are the whole of the
// admission it is served by.
//
// The service is the second half of the publish-and-launch proof in
// internal/cli/workspace_pattern_e2e_test.go: that one pins what the publisher
// writes, and this one that a service at this release admits by it.

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// The names this file stands on. They are names and not credentials.
const (
	patternWorkspace = "ws"
	patternRepo      = patternWorkspace + "/new"
	// patternOutside is a repository of another workspace: the pattern admits
	// ws and nothing else, so this one is admitted to nothing.
	patternOutside = "other/repo"
	// patternAllow is the project's allow_repos: the whole ws workspace, admitted
	// by a pattern and by nothing else (D3934).
	patternAllow = "bitbucket/" + patternWorkspace + "/*"
	// patternCanonical is the run's repository as its identity claims it
	// (bitbucket/ws/new), which is the spelling the admission is asked by.
	patternCanonical = "bitbucket/" + patternRepo
)

// patternNodeDoc is the shared node the publisher writes for that world: the
// allow-list above, and the account and the provider key each reaching the
// workspace by the pattern the allow-list qualifies its owner with (D3934,
// R3). No member names ws/new, and no per-repository child exists beside it.
func patternNodeDoc(fallback string) string {
	return `{
		"version": ` + strconv.Itoa(projectpolicy.Version) + `,
		"budget": ` + testBudgetDoc + `,
		"allow_repos": ["` + patternAllow + `"],
		"accounts": {
			` + reachAccount(testAccount, "allow_data_to", patternAllow) + `,
			` + reachAccount(config.ProviderKeyAccount, "allow_data_to", patternAllow) + `
		},
		"credentials": {"fallback": "` + fallback + `"}
	}`
}

// TestServiceAdmitsPatternOnlyRepo is I1's credentials-service half.
//
// The call is a real one: a run of bitbucket/ws/new, on the job the
// installation deployed for it, asking for a model call the project's allow-list
// admits and the account's own record covers — and it is served the account's
// credential, which is the admission made end to end rather than read off a
// helper. The two `admittedAccounts` reads beside it pin the other half the
// acceptance names: the provider key is admitted by the same pattern (it is the
// project's own key, held once for the project, and a pattern-only repository
// is one of the repositories it reaches), and a repository of another workspace
// is admitted to nothing.
//
// Mutation (run, restore): have admittedAccounts ask the node's accounts block
// with AdmitRepo over the pattern alone rather than each account's own Reach, or
// drop the project's allow-list leg — the account's reach would be read as the
// mirror or as nothing, and the call is refused no_candidate_credentials.
func TestServiceAdmitsPatternOnlyRepo(t *testing.T) {
	slug := bitbucketSlug(t, patternRepo)
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		s.slug, s.repo = slug, patternCanonical
		s.src.docs = [][]byte{reachBundle(t)}
		cfg.JobAccounts = []JobAccount{{Email: testJobSA, Slug: slug, Repo: patternCanonical}}
		s.policy.shared = decodeTestPolicy(t, patternNodeDoc("auto"))
		// No child is written at all: the account's own record and the
		// project's allow-list are the whole of this repository's admission
		// (T2, R1), which is what makes a pattern-only repository servable.
		s.policy.admissions = map[string]*projectpolicy.RepoPolicy{}
	})

	resp, body := s.call(t, callBody("pattern-only"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the call for %s answered %d, want 200: %s", patternRepo, resp.StatusCode, body)
	}
	if got := resp.Header.Get(HeaderCredential); got != testAccount {
		t.Fatalf("%s = %q, want %q: the account's own allow_data_to names the workspace pattern the project's allow_repos admits, and no other account is published",
			HeaderCredential, got, testAccount)
	}

	admitted, err := s.server.admittedAccounts(context.Background(), Identity{Repo: patternCanonical}, patternCanonical)
	if err != nil {
		t.Fatalf("admittedAccounts(%s): %v", patternCanonical, err)
	}
	for _, name := range []string{testAccount, config.ProviderKeyAccount} {
		if !admitted[name] {
			t.Errorf("admitted[%q] = false, want true: %v", name, admitted)
		}
	}
	if len(admitted) != 2 {
		t.Errorf("admitted = %v, want the account and the provider key alone", admitted)
	}

	outside := "bitbucket/" + patternOutside
	other, err := s.server.admittedAccounts(context.Background(), Identity{Repo: outside}, outside)
	if err != nil {
		t.Fatalf("admittedAccounts for a repository outside the workspace: %v", err)
	}
	if len(other) != 0 {
		t.Errorf("admitted = %v, want none: the pattern admits the %s workspace, and %s is not in it", other, patternWorkspace, outside)
	}
}
