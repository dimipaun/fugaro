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
	if want := []string{"bitbucket/ws/*"}; !slices.Equal(acct.Reach(), want) {
		t.Errorf("accounts.ops reach = %v, want %v", acct.Reach(), want)
	}
	// With no allow-list in hand the pattern is the enrolled repository its own
	// matcher admits — the release-behind answer, and not the pattern.
	plain, _, _, err := buildProjectPolicy(lc, nil, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Accounts["ops"].Reach(); slices.Equal(got, []string{"bitbucket/ws/*"}) {
		t.Errorf("accounts.ops reach = %v, want the pattern qualified only with the allow-list in hand", got)
	}
}

// TestPublishWarnsOnUnqualifiedOwner: an account whose workspace pattern no
// allow_repos entry qualifies is left out of the block and named in one warning
// line, never an error — a refusal would stall `fugaro update` (O4). The line
// names the owner and the fix.
func TestPublishWarnsOnUnqualifiedOwner(t *testing.T) {
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ClaudeAccounts: map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/*"}}},
	}
	pol, warns, _, err := buildProjectPolicy(lc, []string{"github/acme/*"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if _, ok := pol.Accounts["ops"]; ok {
		t.Errorf("accounts.ops reach = %v, want it left out: no allow_repos pattern names owner ws", pol.Accounts["ops"].Reach())
	}
	if len(warns) == 0 || !strings.Contains(warns[0], "ws") || !strings.Contains(warns[0], "allow_repos") {
		t.Errorf("warnings = %v, want one naming the unqualified owner and the fix", warns)
	}
}

// TestPublishQualifiesFromNoConcreteAllowRepos: allow_repos carries concrete
// repository names beside its patterns (R2), and one of those reaches its own
// repository alone — it is no qualifier for every name its owner has. The
// account's list names a repository the config does not enroll, so nothing
// qualifies it and it is left off; reading the concrete entry as a qualifier
// would publish `bitbucket/ws/app` for a repository the project does not
// admit, and would put back a repository `project repos rm` had just removed.
// The pattern beside it is the positive control: `bitbucket/ws/*` does qualify.
func TestPublishQualifiesFromNoConcreteAllowRepos(t *testing.T) {
	lc := &localcfg.Config{
		Name:           "acme",
		Budget:         &localcfg.Budget{Mode: "observe"},
		ClaudeAccounts: map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"ws/app"}}},
	}
	pol, warns, _, err := buildProjectPolicy(lc, []string{"bitbucket/ws/other"}, nil, false, nil)
	if err != nil {
		t.Fatalf("building the project's policy: %v", err)
	}
	if _, ok := pol.Accounts["ops"]; ok {
		t.Errorf("accounts.ops reach = %v, want it left off: the allow-list names no pattern for owner ws", pol.Accounts["ops"].Reach())
	}
	if len(warns) != 0 {
		t.Errorf("warnings = %v, want none: a concrete entry nothing qualifies is left off silently", warns)
	}
	pattern, _, _, err := buildProjectPolicy(lc, []string{"bitbucket/ws/*"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bitbucket/ws/app"}; !slices.Equal(pattern.Accounts["ops"].Reach(), want) {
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

// TestUpdateDoesNotStallOnAnAccountWithNoReach: an account whose own
// allow_data_to reaches no enrolled repository — every repository it names
// removed, or a workspace pattern nothing qualifies — stalls neither door
// (F21). The writer leaves it off the published profile's claude_accounts and
// off the block, so the node's membership rule finds nothing to refuse, and it
// says one line naming the fix.
//
// The mutation is keeping the name on the published profile: the node names an
// account no block describes and every reader of it — the release behind
// included — refuses the node whole.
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
			want := "account ops serves no repository: run fugaro accounts allow ops <repo>"
			if !strings.Contains(out, want) {
				t.Errorf("the update does not print %q:\n%s", want, out)
			}
			raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
			if err != nil {
				t.Fatal(err)
			}
			p, found, err := projectpolicy.Decode(raw)
			if err != nil || !found {
				t.Fatalf("the published node does not decode: %v", err)
			}
			if got := p.Profiles["standard"].ClaudeAccounts; len(got) != 0 {
				t.Errorf("profiles.standard.claude_accounts = %v, want the account with no reach left off", got)
			}
			if _, ok := p.Accounts["ops"]; ok {
				t.Errorf("accounts.ops = %v, want it left off: its own record reaches no enrolled repository", p.Accounts["ops"].Reach())
			}
		})
	}
}

// TestReleaseBehindDecodesTheNodeWithAnUnservedAccount: the node the writer
// lands for a config whose profile names an account with no reach is one every
// reader decodes, the release behind included — the name is off the profile's
// claude_accounts and off the block, so the membership rule (which runs on
// every Decode, the release behind's own included) has nothing to refuse. The
// mutation is leaving the name on the published profile: the node names an
// account no block describes, and a run in flight holding the release behind
// refuses the whole policy.
func TestReleaseBehindDecodesTheNodeWithAnUnservedAccount(t *testing.T) {
	f := newProjectFixture(t, "claude_accounts:\n"+
		"  ops: { allow_data_to: [acme/gone] }\n"+
		"profiles:\n"+
		"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops], allow_repos: [\"github/acme/app\"] }\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the publish stalled on an account whose own reach came out empty: %v", err)
	}
	p := publishedPolicy(t, f)
	if got := p.Profiles["standard"].ClaudeAccounts; len(got) != 0 {
		t.Errorf("profiles.standard.claude_accounts = %v, want the unserved account left off", got)
	}
	if _, ok := p.Accounts["ops"]; ok {
		t.Errorf("accounts.ops = %v, want it left off: its allow_data_to reaches no enrolled repository", p.Accounts["ops"].Reach())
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
	want := "account ops serves no repository: run fugaro accounts allow ops <repo>"
	if !slices.Contains(warns, want) {
		t.Errorf("warnings = %v, want %q", warns, want)
	}
}
