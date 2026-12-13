package cli

//fugaro:labels accounts,project

import (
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
