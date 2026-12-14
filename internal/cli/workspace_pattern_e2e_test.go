package cli

//fugaro:labels project

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The workspace-pattern enrolment, end to end (plan task I1): a project whose
// allow_repos admits a whole workspace by pattern, an account whose own
// allow_data_to names the same workspace, and a repository of that workspace
// the local config does not enroll at all. Both halves of the enrolment have to
// hold for such a repository to run: the publish has to write a node every
// reader at this release decodes, with the account (and the provider key)
// reaching the pattern, and the launch of the repository has to land on the
// base entry's job — the workflow of a repository no `fugaro update` reads is
// judged by its image alone (D3930, F9).
//
// U2 (docs/workspace-pattern-enrolment/reconciliation.md) asks which readers of
// lc.Repos fail for a repository with no entry, each to become its own task. The
// launch below reaches one — cloudEnv.repoSlug — and is served, because the
// checkout names the provider. The ones that fail were found by reading and are
// named in this task's pull request, not fixed here: repoSlug with no checkout,
// repoArg's path check, and providerKeyRepoSlug (internal/cli/creds.go:2435),
// which refuses `fugaro secrets set --repo ws/new <provider-key>` from the
// repository's own checkout.

// patternOnlyAllow is the project's allow_repos: the whole ws workspace of
// Bitbucket, admitted by a pattern and by nothing else.
const patternOnlyAllow = "bitbucket/ws/*"

// patternOnlyPolicy builds the node `fugaro project policy publish` writes for
// that world: the allow-list above, the account ops reaching the workspace by
// the pattern its own allow_data_to states (D3937), and no repos entry of the
// workspace in the config — so nothing in the node names ws/new, and the
// account's reach is a pattern rather than a repository (D3934, R3).
//
// It is the publisher's own builder, not a hand-written document: what this
// test proves about the node is what a publish really writes.
func patternOnlyPolicy(t *testing.T) (*projectpolicy.Policy, []byte) {
	t.Helper()
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ClaudeAccounts: map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}},
		Profiles: map[string]config.JobProfile{"standard": {
			Provider: "bitbucket", CPU: 2, Memory: "4Gi", TimeoutClass: "6h",
		}},
	}
	pol, warns, _, err := buildProjectPolicy(lc, []string{patternOnlyAllow}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("warnings = %v, want none: the allow-list's pattern qualifies owner ws", warns)
	}
	raw, err := json.Marshal(pol)
	if err != nil {
		t.Fatalf("marshalling the node: %v", err)
	}
	return pol, raw
}

// patternOnlyCheckout writes a checkout of ws/new — the repository the
// project's allow-list admits by pattern and its local config enrolls not at
// all — and makes it the working directory, so the launch resolves the
// repository's provider from its own fugaro.yaml (repoSlug's fallback, F3).
func patternOnlyCheckout(t *testing.T, yaml string) string {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@bitbucket.org:ws/new.git")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml})
	commitCheckoutRefs(t, dir)
	t.Chdir(dir)
	return dir
}

// TestPatternOnlyRepoPublishesAndLaunches is I1's own case.
//
// The publish half pins the node: version 14, the allow-list's pattern as the
// account's own reach and the provider key's, and both readers this release
// has — projectpolicy.Decode, which the credentials service and the runner
// read with, and checkPolicyBytes, the publisher's own read-back — decoding it.
// The launch half then puts that node on a database beside a base entry's job
// and launches ws/new from its checkout: the workflow is one the mapping cannot
// name (no `fugaro update` reads a pattern-only repository, F9) and whose image
// is the base job's, so the launch lands there.
//
// Mutation (run, restore): have buildProjectPolicy derive the accounts with no
// allow-list in hand (drop the allow argument) — the account's pattern is then
// expressed as the concrete enrolled repositories, of which there are none, and
// accounts.ops is absent from the node. Or refuse an unmapped workflow whatever
// its image (noProfileJobRefusal, main's rule before D3930) — the launch of
// ws/new is refused and no execution starts.
func TestPatternOnlyRepoPublishesAndLaunches(t *testing.T) {
	pol, raw := patternOnlyPolicy(t)
	if pol.Version != projectpolicy.Version {
		t.Errorf("the published node's version = %d, want %d", pol.Version, projectpolicy.Version)
	}
	want := []string{patternOnlyAllow}
	if !slices.Equal(pol.AllowRepos, want) {
		t.Errorf("allow_repos = %v, want %v", pol.AllowRepos, want)
	}
	acct, ok := pol.Accounts["ops"]
	if !ok {
		t.Fatalf("accounts.ops was not published: %v", pol.Accounts)
	}
	if got := acct.Reach(); !slices.Equal(got, want) {
		t.Errorf("accounts.ops reach = %v, want the allow-list's pattern %v", got, want)
	}
	key, ok := pol.Accounts[config.ProviderKeyAccount]
	if !ok {
		t.Fatalf("accounts.%s was not published: %v", config.ProviderKeyAccount, pol.Accounts)
	}
	if got := key.Reach(); !slices.Equal(got, want) {
		t.Errorf("accounts.%s reach = %v, want the allow-list's pattern %v: the provider key's universe is every repository the project admits, a pattern-only one included", config.ProviderKeyAccount, got, want)
	}
	if _, found, err := projectpolicy.Decode(raw); err != nil || !found {
		t.Errorf("projectpolicy.Decode(the published node) = found %v, err %v, want the node every reader at this release decodes", found, err)
	}
	if err := checkPolicyBytes(raw); err != nil {
		t.Errorf("the publisher's own read-back of the node: %v", err)
	}

	// The launch: the node above published, the base entry's job deployed
	// beside the fixture's mapped one, and a checkout of ws/new.
	f := newProjectJobFixture(t)
	base := gcp.ProfileJobName("standard", config.DefaultCatalogEntry)
	f.run.AddJob(base, "2", "4Gi")
	f.run.SetJobTimeout(base, projectJobTimeout+backend.TaskTimeoutSlack)
	f.run.AddJobEnv(base, map[string]string{envCredentialsServiceURL: launchCredsURL})
	f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.db.Set(projectpolicy.PathShared(), json.RawMessage(raw))

	patternOnlyCheckout(t, projectJobBitbucketRepoYAML)

	if _, _, err := execute(t, "run", "--repo", "ws/new", "--run-id", "20261213-090010-aaaa", "Add a feature"); err != nil {
		t.Fatalf("launching the pattern-only repository ws/new: %v", err)
	}
	calls := f.run.RunRequests()
	if len(calls) != 1 || calls[0].Job != base {
		t.Fatalf("the launch made %d jobs.run calls (%+v), want one on the base entry's job %s (D3930)", len(calls), calls, base)
	}
}
