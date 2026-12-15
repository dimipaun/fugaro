package cli

//fugaro:labels accounts,project

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestPublishCarriesPatternReach: the publish passes the project's allow_repos
// to the derivation, so an account whose own allow_data_to is a workspace
// pattern (ws/*, D3937) is published as the provider-qualified pattern the
// allow-list qualifies its owner with (D3934, R3). The mutation is the caller
// passing no allow-list: the pattern is then expressed as the concrete enrolled
// repositories its own matcher admits, and the workspace pattern never reaches
// the node.
func TestPublishCarriesPatternReach(t *testing.T) {
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ClaudeAccounts: map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}},
		Repos:          map[string]localcfg.Repo{"ws/app": {Provider: "bitbucket"}},
	}
	pol, warns, _, err := buildProjectPolicy(lc, []string{"bitbucket/ws/*"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v, want none", warns)
	}
	acct, ok := pol.Accounts["ops"]
	if !ok {
		t.Fatalf("accounts.ops was not published: %v", pol.Accounts)
	}
	if want := []string{"bitbucket/ws/*", "bitbucket/ws/app"}; !slices.Equal(acct.Reach(), want) {
		t.Errorf("accounts.ops reach = %v, want %v", acct.Reach(), want)
	}
	// With no allow-list in hand there is no pattern to publish: the enrolled
	// repository alone.
	plain, _, _, err := buildProjectPolicy(lc, nil, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Accounts["ops"].Reach(); slices.Equal(got, []string{"bitbucket/ws/*"}) {
		t.Errorf("accounts.ops reach = %v, want the pattern qualified only with the allow-list in hand", got)
	}
}

// TestPublishWarnsOnUnqualifiedOwner: an allow_repos entry with a wildcard
// owner qualifies no reach and is named in one warning line, never an error: a
// refusal would stall `fugaro update` (F20). The account list is not read.
func TestPublishWarnsOnUnqualifiedOwner(t *testing.T) {
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ClaudeAccounts: map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}},
		Repos:          map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
	}
	pol, warns, _, err := buildProjectPolicy(lc, []string{"bitbucket/*/*"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if got, want := pol.Accounts["ops"].Reach(), []string{"github/acme/app"}; !slices.Equal(got, want) {
		t.Errorf("accounts.ops reach = %v, want %v", got, want)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "bitbucket/*/*") {
		t.Errorf("warnings = %v, want one naming the entry", warns)
	}
}

// TestPublishQualifiesFromNoConcreteAllowRepos: a concrete allow_repos name is
// no qualifier: it reaches its own repository alone, and publishes no pattern.
// The pattern beside it is the positive control.
func TestPublishQualifiesFromNoConcreteAllowRepos(t *testing.T) {
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ClaudeAccounts: map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/app"}}},
	}
	pol, _, _, err := buildProjectPolicy(lc, []string{"bitbucket/ws/other"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if _, ok := pol.Accounts["ops"]; ok {
		t.Errorf("accounts.ops reach = %v, want it left off: no enrolled repository, no pattern", pol.Accounts["ops"].Reach())
	}
	pattern, _, _, err := buildProjectPolicy(lc, []string{"bitbucket/ws/*"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bitbucket/ws/*"}; !slices.Equal(pattern.Accounts["ops"].Reach(), want) {
		t.Errorf("accounts.ops reach = %v, want %v", pattern.Accounts["ops"].Reach(), want)
	}
}

// TestRepoAdmissionsSkipsPattern: a published reach entry may be a workspace
// pattern (D3937), and the per-repository children are keyed by one
// repository's slug — there is none for a pattern. The pattern reaches a
// repository through the shared node's own allow-list, so repoAdmissions skips
// it rather than refusing the publish (F16), and the concrete entry beside it
// still gets its child.
func TestRepoAdmissionsSkipsPattern(t *testing.T) {
	pol := &projectpolicy.Policy{Accounts: map[string]projectpolicy.Account{
		"ops": projectpolicy.NewAccount([]string{"bitbucket/ws/*", "github/acme/app"}),
	}}
	got, err := repoAdmissions(pol)
	if err != nil {
		t.Fatalf("repoAdmissions: %v", err)
	}
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ops"}; !slices.Equal(got[slug], want) {
		t.Errorf("admissions[%s] = %v, want %v", slug, got[slug], want)
	}
	if len(got) != 1 {
		t.Errorf("admissions = %v, want the one concrete repository's child and no child for the pattern", got)
	}
}

// TestPublishProfileAccountWithWorkspacePattern is #5217's case, and the red
// step: a profile that lists an account and writes a workspace pattern as its
// own allow_repos publishes, and so does the same profile with no allow_repos
// at all. The write-side subset rule refused both — the pattern because the
// rule demanded exact repositories, the absent list because it could not be
// decided against the accounts the profile serves — and T3 drops the rule
// (D4191): the account's own record is the whole of its reach (D3800/D3805),
// and a profile is a job and not a grant.
//
// The mutation is restoring the rule: the publish fails on the profile's own
// list ("holds ... a pattern", or "must write its own allow_repos") and nothing
// is written.
func TestPublishProfileAccountWithWorkspacePattern(t *testing.T) {
	for name, list := range map[string]string{
		"a workspace pattern": `, allow_repos: ["bitbucket/acme/*"]`,
		"no allow_repos":      "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t, "claude_accounts:\n"+
				"  ops: { allow_data_to: [acme/other] }\n"+
				"profiles:\n"+
				"  standard: { provider: bitbucket, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops]"+list+" }\n")
			if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
				t.Fatalf("publishing a profile that lists an account with %s: %v", name, err)
			}
			p := publishedPolicy(t, f)
			if got := p.Profiles["standard"].ClaudeAccounts; !slices.Equal(got, []string{"ops"}) {
				t.Errorf("profiles.standard.claude_accounts = %v, want the account the operator listed", got)
			}
			if _, ok := p.Accounts["ops"]; !ok {
				t.Errorf("accounts.ops was not published: %v", p.Accounts)
			}
		})
	}
}

// TestUpdateDoesNotStallOnAnAccountWithNoReach: an account's own allow_data_to
// is not read (D4206), so one naming a removed repository or an unqualified
// pattern is served like any other and the update neither stalls nor drops it.
func TestUpdateDoesNotStallOnAnAccountWithNoReach(t *testing.T) {
	for name, allow := range map[string]string{
		"every repository removed":    "[acme/gone]",
		"a pattern nothing qualifies": "[ws/*]",
	} {
		t.Run(name, func(t *testing.T) {
			r := newConvergeRig(t, currentNode())
			r.appendConfig(t, "claude_accounts:\n"+
				"  ops: { allow_data_to: "+allow+" }\n"+
				"profiles:\n"+
				"  standard:\n"+
				"    provider: github\n"+
				"    cpu: 2\n"+
				"    memory: 4Gi\n"+
				"    timeout_class: 6h\n"+
				"    claude_accounts:\n"+
				"      - ops\n")
			registerInstallation(t, r.initRig)
			out := convergeOn(t, r, []string{"policy-vs-jobs"})
			if strings.Contains(out, "serves no repository") {
				t.Errorf("the update drops an account every repository reaches:\n%s", out)
			}
			raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
			if err != nil {
				t.Fatal(err)
			}
			p, found, err := projectpolicy.Decode(raw)
			if err != nil || !found {
				t.Fatalf("the published node does not decode: %v", err)
			}
			if len(p.Accounts["ops"].Reach()) == 0 {
				t.Errorf("accounts.ops is not published")
			}
		})
	}
}

// TestReleaseBehindDecodesTheNodeWithAnUnservedAccount: the node the writer
// lands for an account whose own list names a removed repository decodes, the
// release behind included: the account is served by every enrolled repository.
func TestReleaseBehindDecodesTheNodeWithAnUnservedAccount(t *testing.T) {
	f := newProjectFixture(t, "claude_accounts:\n"+
		"  ops: { allow_data_to: [acme/gone] }\n"+
		"profiles:\n"+
		"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops], allow_repos: [\"github/acme/app\"] }\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the publish stalled: %v", err)
	}
	p := publishedPolicy(t, f)
	if got := p.Profiles["standard"].ClaudeAccounts; !slices.Equal(got, []string{"ops"}) {
		t.Errorf("profiles.standard.claude_accounts = %v, want [ops]", got)
	}
	if len(p.Accounts["ops"].Reach()) == 0 {
		t.Errorf("accounts.ops is not published")
	}
}

// TestPublishDropsTheProfileAccountNoJobServes: the two doors read one block.
// The publish writes the accounts block with the project's allow_repos in hand,
// so an account whose own allow_data_to is a workspace pattern the allow-list
// qualifies (D3934) reaches the node as `bitbucket/ws/*` even where the config
// enrolls no repository under ws; the deploy gate has no allow-list to qualify
// with (lc.GateAccounts), reads the pattern as the concrete enrolled
// repositories it admits — none — and leaves the account off its block. The
// publish must drop the name from the profile's claude_accounts against THAT
// block and not against the one it writes: a profile naming an account no job
// serves is a job no installation has, and a run selecting it computes a name
// the launcher answers with a 404.
//
// The mutation is dropping against the block the publish writes: the name stays
// on the profile, and this test fails on a profile that serves no job.
func TestPublishDropsTheProfileAccountNoJobServes(t *testing.T) {
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ClaudeAccounts: map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}},
		Profiles: map[string]config.JobProfile{
			"standard": {Provider: "bitbucket", CPU: 2, Memory: "4Gi", TimeoutClass: "6h", ClaudeAccounts: []string{"ops"}},
		},
	}
	pol, warns, _, err := buildProjectPolicy(lc, []string{"bitbucket/ws/*"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	acct, ok := pol.Accounts["ops"]
	if !ok {
		t.Fatalf("accounts.ops was not published: %v", pol.Accounts)
	}
	if want := []string{"bitbucket/ws/*"}; !slices.Equal(acct.Reach(), want) {
		t.Errorf("accounts.ops reach = %v, want %v: the allow-list qualifies the owner, enrolled or not", acct.Reach(), want)
	}
	if got := pol.Profiles["standard"].ClaudeAccounts; len(got) != 0 {
		t.Errorf("profiles.standard.claude_accounts = %v, want the account left off: the gate's block carries none, so the deploy builds no job for it", got)
	}
	want := "account ops serves no repository: run fugaro project repos add <repo>"
	if !slices.Contains(warns, want) {
		t.Errorf("warnings = %v, want %q", warns, want)
	}
}

// TestPublishDropsAListedKeyTheBlockOmits: the gate serves a listed project
// Anthropic key by its own list, while the published block, derived with the
// allow-list, leaves it out when nothing qualifies its pattern. A profile naming
// it must lose it, or the node names an account its block does not define.
func TestPublishDropsAListedKeyTheBlockOmits(t *testing.T) {
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ProjectSecrets: map[string]config.ProjectSecret{config.AnthropicSecret: {AllowDataTo: []string{"acme/*"}}},
		Repos:          map[string]localcfg.Repo{"acme/app": {Provider: "github"}},
		Profiles: map[string]config.JobProfile{
			"standard": {Provider: "github", CPU: 2, Memory: "4Gi", TimeoutClass: "6h", ClaudeAccounts: []string{config.AnthropicKeyAccount}},
		},
	}
	pol, _, _, err := buildProjectPolicy(lc, []string{"github/acme/app"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if _, ok := pol.Accounts[config.AnthropicKeyAccount]; ok {
		t.Fatalf("the block carries the key: the fixture no longer exercises the gap")
	}
	if got := pol.Profiles["standard"].ClaudeAccounts; len(got) != 0 {
		t.Errorf("profiles.standard.claude_accounts = %v, want the key left off", got)
	}
}
