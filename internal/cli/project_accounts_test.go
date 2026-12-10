package cli

//fugaro:labels project

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// accountOpsYAML is an operator's config with one Claude account and a profile
// that serves it over one repository. The account's allow_data_to holds the
// slug, and the profile's allow_repos holds the canonical repository it
// covers: the two lists the subset rule compares (D3), one at each end.
const accountOpsYAML = "claude_accounts:\n" +
	"  ops: { allow_data_to: [acme/app] }\n" +
	"profiles:\n" +
	"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops], allow_repos: [\"github/acme/app\"] }\n"

// TestPublishDerivesAccounts: the accounts block is not something an operator
// writes — it is derived at publish time from the account's own allow_data_to
// in the local config, one anchor one edit (D3, D3800), and the profile carries
// the list of accounts it serves. What the node must hold is the CANONICAL
// repository: the provider is read off the repository's own repos entry, which
// is what makes the account's list comparable to the profile's own (both are
// provider-qualified, and AdmitRepo matches segment against segment).
//
// The account's own record is the WHOLE of the derivation (D3805): an account
// no profile names is published too, because the profile is not what admits an
// account's token to a repository any more. The two non-account values of the
// axis are entries of the block in their own right (D3804).
//
// The mutation is publishing the slug unqualified: the account's list then
// holds "acme/app", which no run's repository matches, so the account covers
// nothing — and the node appears to state a gate it does not.
func TestPublishDerivesAccounts(t *testing.T) {
	f := newProjectFixture(t, accountOpsYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if got := p.Accounts["ops"].AllowRepos; len(got) != 1 || got[0] != "github/acme/app" {
		t.Fatalf("accounts.ops.allow_repos = %v, want the account's own repository qualified with its repos entry's provider", got)
	}
	if got := p.Profiles["standard"].ClaudeAccounts; len(got) != 1 || got[0] != "ops" {
		t.Fatalf("profiles.standard.claude_accounts = %v, want the account the operator listed", got)
	}
	// The account no profile names is published: its own allow_data_to is what
	// admits its token, and a profile that names it is a job, not a grant.
	unused := "claude_accounts:\n" +
		"  ops: { allow_data_to: [acme/app] }\n" +
		"  spare: { allow_data_to: [acme/app] }\n" +
		"profiles:\n" +
		"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops], allow_repos: [\"github/acme/app\"] }\n"
	f2 := newProjectFixture(t, unused)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if got := publishedPolicy(t, f2).Accounts["spare"].AllowRepos; len(got) != 1 || got[0] != "github/acme/app" {
		t.Errorf("accounts.spare.allow_repos = %v, want the account's own repository: the block is the account's record, not the profiles that name it", got)
	}
}

// TestPublishDerivesDefaultFromProjectSecrets: the default account is not a
// claude_accounts entry ("default" is reserved there, D5) — a profile lists it
// as "default", and its repositories are project_secrets' own allow_data_to,
// the entry that already decides whether its container exists. The mutation is
// reading claude_accounts for it (which defines nothing, so the publish is
// refused and the operator is sent to a block that cannot hold it), or
// publishing it with an empty list.
func TestPublishDerivesDefaultFromProjectSecrets(t *testing.T) {
	f := newProjectFixture(t, "project_secrets:\n"+
		"  claude-oauth-token: { allow_data_to: [acme/app] }\n"+
		"profiles:\n"+
		"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [default], allow_repos: [\"github/acme/app\"] }\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if got := p.Accounts["default"].AllowRepos; len(got) != 1 || got[0] != "github/acme/app" {
		t.Fatalf("accounts.default.allow_repos = %v, want the project_secrets entry's repository", got)
	}
}

// TestPublishRefusesAProfileItsAccountsDoNotCover: the subset rule at the
// publisher, end to end — through the command an operator runs. The profile
// admits github/acme/app while its account may be used by acme/other only, and
// publish must refuse rather than write a node under which a run of acme/app
// holds a token its owner said may not be used there.
//
// The rule is kept on the publish path for this release even though the read
// path has dropped it (D3805): the release behind still refuses the whole node
// over one such pair (F6), so a run in flight would lose the whole policy
// (D3801). It is release N+1 work, beside the allow_data_to write.
//
// The refusal names both lists and the repository (design §4.4 row 2), and no
// node is written.
func TestPublishRefusesAProfileItsAccountsDoNotCover(t *testing.T) {
	f := newProjectFixture(t, "claude_accounts:\n"+
		"  ops: { allow_data_to: [acme/other] }\n"+
		"profiles:\n"+
		"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops], allow_repos: [\"github/acme/app\"] }\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("publishing a profile admitting a repository its account does not cover succeeded:\n%s", out)
	}
	for _, want := range []string{"profiles.standard.claude_accounts", "github/acme/app", "accounts.ops.allow_repos", "profiles.standard.allow_repos"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if f.db.Value(projectpolicy.PathShared()) != nil {
		t.Error("a refused publish wrote the node")
	}
}

// TestPolicyShowPrintsAccounts: D10's ruling — the operator reads which
// repositories each account's token may be used by, and which accounts a
// profile serves, off `policy show`. The account is a line of its own (it is
// not a profile's field: it is the block a run of the account's job is
// bounded by), and the profile's line names the accounts it serves, because a
// profile that serves one and a profile that serves none map to different
// jobs.
func TestPolicyShowPrintsAccounts(t *testing.T) {
	newProjectFixture(t, accountOpsYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatal(err)
	}
	// The block's summary row is every account name, the axis's two non-account
	// values among them (D3804: the project's own Anthropic key and the provider
	// key both reach every enrolled repository, so both are entries of the block
	// in their own right).
	for _, want := range []string{
		"  accounts: anthropic-api-key--project, ops, provider-key--project",
		"  account ops: allow_repos github/acme/app",
		"claude_accounts ops",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("policy show does not print %q:\n%s", want, out)
		}
	}

	// And a policy with no accounts reads as one: the line says so, rather
	// than being absent (which a reader could take for a command that does not
	// print the block at all). No fixture reaches that state through the
	// command — a project that enrolls no repository publishes an empty
	// allow-list, which is confirmed in the operator's own terminal — so the
	// line is asserted where it is written.
	if got, want := accountsText(&projectpolicy.Policy{}), "none (no account reaches an enrolled repository)"; got != want {
		t.Errorf("the accounts line of an empty policy is %q, want %q", got, want)
	}
}

// TestPublishDiffShowsTheAccounts: the diff is what an operator reads before
// the write, and an account's reach is which repositories may hold that token —
// a reach that grew is one more repository whose runs hold it. What the diff
// prints is the COUNT (D3803): the repositories themselves are
// `fugaro accounts ls NAME`'s, because publish output pairs no repository with
// an account. The mutation is leaving the block out of the diff: the node
// changes under a publish that printed no line about it, which is the shape of
// a silent widening.
func TestPublishDiffShowsTheAccounts(t *testing.T) {
	f := newProjectFixture(t, projectProfilesYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	// The same machine, now with an account: the operator adds the
	// claude_accounts entry and the profile that serves it, and publishes
	// again. The node keeps its project_secrets-free standard profile and its
	// wide one, so the only new lines are the account's.
	cfg, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	const servedRow = "  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, secrets: [deploy-key] }"
	if !strings.Contains(string(cfg), servedRow) {
		t.Fatalf("the fixture's profile row moved:\n%s", cfg)
	}
	cfg = []byte("claude_accounts:\n  ops: { allow_data_to: [acme/app] }\n" +
		strings.Replace(string(cfg), servedRow,
			"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops], allow_repos: [\"github/acme/app\"] }", 1))
	if err := os.WriteFile(f.path, cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		// The summary row names the accounts the block held — the axis's two
		// non-account values, which every project with an enrolled repository
		// publishes (D3804) — and gains ops; ops's own line is new because the
		// block had no entry for it before, and it is a count (D3803).
		"~ accounts: anthropic-api-key--project, provider-key--project → anthropic-api-key--project, ops, provider-key--project",
		"+ account ops: 1 repositories",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the publish diff does not print %q:\n%s", want, out)
		}
	}
	// And no line pairs a repository with an account: the count is the whole of
	// what the diff says about a reach (D3803, F14).
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "account ") && strings.Contains(line, "acme/app") {
			t.Errorf("the publish diff prints a repository beside an account: %q", line)
		}
	}
}

// repoAccountYAML is an operator's config whose account no profile names: the
// block it publishes comes from the account's own allow_data_to alone. It is
// the shape a per-repository job needs (a Bitbucket repository, or any
// repository no workflow sends to a shared job).
const repoAccountYAML = "claude_accounts:\n" +
	"  ops: { allow_data_to: [acme/other] }\n"

// withRepoAccounts puts a claude_accounts list on one of the fixture's own
// repos entries: the config's per-repository block, written where the operator
// writes it, beside the provider that qualifies the repository.
func withRepoAccounts(t *testing.T, f *projectFixture, entry, accounts string) {
	t.Helper()
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	before := "  " + entry + " { provider: bitbucket, workflows: [web] }"
	if !strings.Contains(string(raw), before) {
		t.Fatalf("the fixture's repos entry moved:\n%s", raw)
	}
	after := "  " + entry + " { provider: bitbucket, workflows: [web], claude_accounts: [" + accounts + "] }"
	if err := os.WriteFile(f.path, []byte(strings.Replace(string(raw), before, after, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestPublishAdmitsAnAccountNoProfileServes is the whole point of the account's
// own record, end to end through the command an operator runs: an account no
// profile names and no repository entry names still reaches the repository its
// own allow_data_to holds, and publish writes BOTH halves — the account's
// allow_repos in the shared node (with the repository's canonical name,
// qualified by the provider of the repository's own repos entry) and the
// repository's own child admission under config/policy/repos/$slug, which is
// what the credentials service intersects the account list with.
//
// Without either half the service offers no candidate for that repository's
// runs and every model call is answered 503 state_unavailable: the node half
// alone leaves the child's admission empty, and the child half alone names an
// account the node does not cover.
//
// The mutation is publishing the account's reach without the provider of its
// repos entry: the repos entry's provider qualifies the slug, and an unqualified
// list is one no run's repository matches.
func TestPublishAdmitsAnAccountNoProfileServes(t *testing.T) {
	f := newProjectFixture(t, repoAccountYAML)
	withRepoAccounts(t, f, "acme/other:", "ops")
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if got := p.Accounts["ops"].AllowRepos; len(got) != 1 || got[0] != "bitbucket/acme/other" {
		t.Fatalf("accounts.ops.allow_repos = %v, want the account's own repository (qualified by its repos entry's provider)", got)
	}
	// The child: the account names the repository's slug may be served by, and
	// nothing else (O4).
	slug, err := task.Slug("bitbucket", "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	raw := f.db.Value(projectpolicy.PathRepos() + "/" + slug)
	if raw == nil {
		t.Fatalf("publishing a repository-level account wrote no child at %s/%s:\n%s", projectpolicy.PathRepos(), slug, out)
	}
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	child, found, err := projectpolicy.DecodeRepo(body)
	if err != nil || !found {
		t.Fatalf("the child does not decode (found=%v): %v", found, err)
	}
	if got := child.AdmittedAccounts(); !slices.Contains(got, "ops") {
		t.Errorf("the child admits %v, want ops among them (the axis's two non-account values reach every repository, D3804)", got)
	}
	// `policy show` names the account, with the repository its own record
	// admits (D10): a block that filled the node and printed "none" would tell
	// the operator their account did nothing.
	shown, _, err := execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"ops", "  account ops: allow_repos bitbucket/acme/other"} {
		if !strings.Contains(shown, want) {
			t.Errorf("policy show does not print %q:\n%s", want, shown)
		}
	}
}

// TestPublishIgnoresARepositoryEntrysAccounts: a repos entry naming an account
// is not a source of the block and no longer a condition on it either (D3806).
// The entry names an account whose own allow_data_to holds a different
// repository, and publish neither refuses nor widens: the account's reach is
// the repository its own list holds, and the repository the entry names is
// admitted by no account.
//
// The mutation is deriving the reach from the repository's own entry — the
// union DeriveAccounts made — under which the account serves a repository its
// own allow_data_to excludes: a widening no publish may make, and the tie this
// plan removes.
func TestPublishIgnoresARepositoryEntrysAccounts(t *testing.T) {
	f := newProjectFixture(t, "claude_accounts:\n  ops: { allow_data_to: [acme/app] }\n")
	withRepoAccounts(t, f, "acme/other:", "ops")
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish refused a repository entry naming an account that does not cover it, and the entry is not a source any more: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if got := p.Accounts["ops"].AllowRepos; len(got) != 1 || got[0] != "github/acme/app" {
		t.Fatalf("accounts.ops.allow_repos = %v, want the account's own repository alone: the entry that names it cannot widen its reach", got)
	}
	slug, err := task.Slug("bitbucket", "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	raw := f.db.Value(projectpolicy.PathRepos() + "/" + slug)
	if raw == nil {
		t.Fatalf("the publish wrote no child at %s/%s:\n%s", projectpolicy.PathRepos(), slug, out)
	}
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	child, found, err := projectpolicy.DecodeRepo(body)
	if err != nil || !found {
		t.Fatalf("the child does not decode (found=%v): %v", found, err)
	}
	if got := child.AdmittedAccounts(); slices.Contains(got, "ops") {
		t.Errorf("the child admits %v: the entry naming ops admits it to a repository its own allow_data_to excludes", got)
	}
}

// TestUpdateDoesNotDriftOnAConfigNamingNoRepoAccounts: `fugaro update` writes
// the node the config derives and nothing else, so a config the publish has
// just written must drift on no member at all. The file here is the ordinary
// one — an account a profile names, no repos entry naming one — and the
// assertion is on the drift list the update stage's write is decided by
// (m.drift: policyConfigDrift is what sets m.pub, and an empty list writes no
// node), plus the account's own admission still being on the node afterwards.
//
// The mutation is deriving the block from the repositories that name an account
// rather than from the account's own record: this config names none, and the
// publish then refuses the profile's own account ("the policy defines no
// account \"ops\""), so the test fails at its first command.
func TestUpdateDoesNotDriftOnAConfigNamingNoRepoAccounts(t *testing.T) {
	f := newProjectFixture(t, accountOpsYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	before := publishedPolicy(t, f)
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if drift := policyConfigDrift(lc, before, nil); len(drift) != 0 {
		t.Errorf("a config that names no accounts per repository drifts on %v, want nothing: the update would rewrite a node it already agrees with", membersOf(drift))
	}
	after := publishedPolicy(t, f)
	if got := after.Accounts["ops"].AllowRepos; len(got) != 1 || got[0] != "github/acme/app" {
		t.Errorf("accounts.ops.allow_repos = %v after the update, want the admission the node already carried", got)
	}
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if f.db.Value(projectpolicy.PathRepos()+"/"+slug) == nil {
		t.Errorf("the child at %s/%s is gone: an update may never take an admission away", projectpolicy.PathRepos(), slug)
	}
}

// membersOf is a drift list's member names, for a failure message that says
// which member moved.
func membersOf(drift []policyDrift) []string {
	out := make([]string, 0, len(drift))
	for _, d := range drift {
		out = append(out, d.Member)
	}
	return out
}
