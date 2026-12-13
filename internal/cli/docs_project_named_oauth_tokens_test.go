package cli

//fugaro:labels unplaced

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"gopkg.in/yaml.v3"
)

// The tests below pin the wording this feature's security cost is stated in —
// SECURITY.md's residual for a project job's Claude account token (plan task 3,
// design docs/project-named-oauth-tokens/spec.md §6.1, owner ruling D8), and
// the operator guide this feature ships with (plan task 4,
// docs/project-claude-accounts.md). The wording is the feature's deliverable
// here — the carrier is a static mount, so what a reader is told about it is
// the thing a later change must keep true — and the tests hold it the way
// docs_security_test.go and docs_named_oauth_tokens_test.go hold the rest of
// the file: the sentences, tied to the code that makes them facts rather than
// to the text alone.
//
// Task 4's own red step is TestDocsProjectClaudeAccountsGcpSetupRollout below:
// delete the rollout sentence from docs/gcp-setup.md and it fails naming it.

// TestDocsProjectNamedOAuthTokensSecurityMdResidual: SECURITY.md carries all
// five things D8 names — no launcher read, every run of an account's job holds
// its token, a hostile run can use it during its own run, the account is the
// blast radius, and the carrier is a stopgap pending the credentials/security
// service — plus the case the default account adds: a profile that lists
// `default` gives that token to every run of its no-account job, whatever the
// source that serves the run's calls, documented rather than refused.
//
// Mutation (verified, run and restored): delete the "A hostile run can use the
// token during its own run" sentence — this fails naming it. The same holds
// for any of the other sentences below, which is the point: a residual quietly
// dropped from SECURITY.md is a claim the document no longer makes.
func TestDocsProjectNamedOAuthTokensSecurityMdResidual(t *testing.T) {
	data, err := os.ReadFile("../../SECURITY.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	for _, want := range []string{
		// The bullet and its subject.
		"A project job holds its Claude account's OAuth token, and every run of that job holds it too.",
		"gcp.ProjectJobName",
		"internal/infra/projectjobs.go",
		"claude-oauth-token-<name>",
		"CLAUDE_CODE_OAUTH_TOKEN",
		"it is there from the start of every run of that job and no run can decline it",
		// D8's five, one by one — with the launcher's half stated as it is
		// (a review of PR #642): no launcher's *credentials* read the value,
		// and a launcher that may start a run on the account job writes that
		// run's task text, so it reaches the token the same way the token
		// reaches a repository on the account's list.
		"no launcher's own credentials read it",
		"it writes the task text of every run it starts",
		"reaching the token that way is reaching everything the token can do",
		"which only the job accounts hold",
		"A hostile run can use the token during its own run, and after it",
		"The account is the blast radius, not the repository",
		"This carrier is a stopgap",
		// The blast-radius rule, named where a reader can check it.
		"claude_accounts.<name>.allow_data_to",
		"accounts.<name>.allow_repos",
		// R1: the credentials service decides a call with the account's own
		// list, from the published record and no per-repository one.
		"an account is a candidate only when the project's `allow_repos` admits the repository and the account's own `allow_data_to` admits it",
		"decides **which runs** are given that token",
		"neither of them scopes **what the token can do**",
		// The default account's case: documented, not refused.
		"A profile that lists `default` gives that token to every run of its no-account job, whatever source serves that run's calls",
		"documented rather than refused",
		// Where the D4 pair is actually refused, and the keyless runs that are
		// admitted here all the same: a run whose models go through the
		// gateway mounts no Anthropic key and needs none (agent.BuildEnv), so
		// "never API-key ones" is not this document's to say — and the
		// refusal is not `fugaro validate`'s:
		// since the cascade landed (plan Task C1.1) it does read the published
		// policy node, but for O2's switch and for nothing this rule covers,
		// which is the sentence the document has to carry rather than the
		// "reads no policy node" it carried while main's validate read none.
		"`projectpolicy.validProfileAccounts`",
		"`fugaro validate` is not one of the three — it reads the published node for the cascade's own switch",
		"served by a subscription, by Vertex or by an Anthropic key under the gateway",
		"`agent.BuildEnv`",
		"fugaro doctor",
		// The swap's own destination, so the stopgap names what replaces it.
		"docs/credentials-service/README.md",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("SECURITY.md no longer says %q: design project-named-oauth-tokens.md §6.1 (D8) is what this feature's cost is stated in", want)
		}
	}
	// The residual is a residual, not a claim that the token is safe: the
	// document must not say a run cannot read it, and it must not promise that
	// nothing ever holds it before the service lands (that sentence is the
	// stopgap's, about the swap, and it says "after which").
	for _, banned := range []string{
		"a run cannot read the token",
		"no job holds the token",
		"the token cannot be copied",
	} {
		if strings.Contains(doc, banned) {
			t.Errorf("SECURITY.md says %q, which is not true until the credentials service replaces the mount: the token is in the job's container from the start of every run of it", banned)
		}
	}
}

// TestDocsProjectNamedOAuthTokensAccountJobFacts ties the paragraph's claims to
// the code that decides them, so a change to the behavior — not only to the
// wording — fails this test: the mount's secret name is derived from the
// account (ClaudeAccountSecret), which job holds which account's token is
// ProjectJobTokenAccount's answer (the default account riding the no-account
// job, and no token there for a profile that does not list it), and a job's
// name is a function of the (profile, provider, account) triple and of no
// mount — which is why SECURITY.md's stopgap can say the swap renames no job.
func TestDocsProjectNamedOAuthTokensAccountJobFacts(t *testing.T) {
	if got := config.ClaudeAccountSecret(config.DefaultClaudeAccount); got != config.ClaudeOAuthToken {
		t.Fatalf("ClaudeAccountSecret(%q) = %q, want the unsuffixed %q SECURITY.md's paragraph names",
			config.DefaultClaudeAccount, got, config.ClaudeOAuthToken)
	}
	if got := config.ClaudeAccountSecret("acme-personal"); got != "claude-oauth-token-acme-personal" {
		t.Fatalf("ClaudeAccountSecret(acme-personal) = %q, want the claude-oauth-token-<name> shape SECURITY.md's paragraph names", got)
	}
	// The default account rides the profile's no-account job when the profile
	// lists it, and no job of that profile holds a token when it does not.
	listsDefault := config.JobProfile{ClaudeAccounts: []string{config.DefaultClaudeAccount, "acme-personal"}}
	for _, tc := range []struct {
		name    string
		pr      config.JobProfile
		account string
		want    string
		serves  bool
	}{
		{"the no-account job of a profile listing default", listsDefault, "", config.DefaultClaudeAccount, true},
		{"a named account's own job", listsDefault, "acme-personal", "acme-personal", true},
		{"the no-account job of a profile listing only named accounts", config.JobProfile{ClaudeAccounts: []string{"acme-personal"}}, "", "", false},
		{"an account the profile does not list", listsDefault, "acme-work", "", false},
	} {
		if got, serves := config.ProjectJobTokenAccount(tc.pr, tc.account); got != tc.want || serves != tc.serves {
			t.Errorf("%s: ProjectJobTokenAccount = (%q, %v), want (%q, %v)", tc.name, got, serves, tc.want, tc.serves)
		}
	}
	// A job's name depends on the (profile, provider, account) triple and not
	// on what it mounts: the account job and the no-account job of one profile
	// are different names, which is what makes the mount a thing a job holds
	// rather than a thing a run chooses.
	noAccount := gcp.ProjectJobName("standard", "github", "")
	named := gcp.ProjectJobName("standard", "github", "acme-personal")
	if noAccount == named {
		t.Fatalf("gcp.ProjectJobName gives one name (%q) to a profile's no-account and account jobs: SECURITY.md's paragraph and its stopgap both rest on the account being part of the job's own name", noAccount)
	}
	if !strings.Contains(noAccount, "fugaro-p-standard-github") || !strings.Contains(named, "acme") {
		t.Fatalf("gcp.ProjectJobName(standard, github, ...) = %q / %q, want the profile and the account in the readable part of the name", noAccount, named)
	}
}

// The operator guide's own path: the page plan task 4 writes, kept out of the
// site's hand-kept guide list until the hub lists it (0.9.0 shipped without
// the entry; adding it is the website's change, not this test's).
const projectClaudeAccountsDoc = "docs/project-claude-accounts.md"

// releasedFugaroVersion is the version of the tree's own release, read out of
// the plugin manifest the release process bumps
// (plugin/.claude-plugin/plugin.json; scripts/bump-plugin-version.sh, held in
// step by plugin's TestHeaderVersionEqualsPluginVersion). The guides below tell
// an operator which release does and does not read 0.9.0's work, so they name
// this version; deriving it here rather than pinning a literal is what makes a
// version bump fail these tests on the drift instead of leaving the pages
// describing a release that is no longer the latest one.
func releasedFugaroVersion(t *testing.T) string {
	t.Helper()
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(readDoc(t, "plugin/.claude-plugin/plugin.json")), &manifest); err != nil {
		t.Fatalf("plugin/.claude-plugin/plugin.json: %v", err)
	}
	if manifest.Version == "" {
		t.Fatal("plugin/.claude-plugin/plugin.json carries no version")
	}
	return manifest.Version
}

// releasedAtLeast fails the test unless version (x.y.z) is want or later: the
// pages below call 0.9.0's work released, which a tree still at 0.8.x would
// make false.
func releasedAtLeast(t *testing.T, version, want string) {
	t.Helper()
	parse := func(v string) [3]int {
		var out [3]int
		parts := strings.SplitN(v, ".", 3)
		if len(parts) != 3 {
			t.Fatalf("version %q is not x.y.z", v)
		}
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil {
				t.Fatalf("version %q is not x.y.z: %v", v, err)
			}
			out[i] = n
		}
		return out
	}
	got, min := parse(version), parse(want)
	for i := range got {
		if got[i] != min[i] {
			if got[i] < min[i] {
				t.Fatalf("the tree's release is %s, and the pages call %s's work released", version, want)
			}
			return
		}
	}
}

// TestDocsProjectNamedOAuthTokensStatusNamesTheReleasedCLI: the design doc's
// status line says which release does not read the feature, and it is the same
// claim the operator guide and gcp-setup.md make in the same words -- the
// released CLI is the version the tree carries, not the one it carried when
// the page was written. The line is derived rather than pinned, for the reason
// releasedFugaroVersion gives: a bump must fail here rather than leave the
// page describing a release that is no longer the latest one. (It had drifted:
// the line named 0.8.6 while the tree was at 0.8.7.)
func TestDocsProjectNamedOAuthTokensStatusNamesTheReleasedCLI(t *testing.T) {
	doc := readDoc(t, "docs/project-named-oauth-tokens/spec.md")
	var status string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "Status:") {
			status = line
			break
		}
	}
	if status == "" {
		t.Fatal("docs/project-named-oauth-tokens/spec.md carries no Status line")
	}
	released := releasedFugaroVersion(t)
	releasedAtLeast(t, released, "0.9.0")
	if !strings.Contains(status, "release 0.9.0 (released; the released CLI is "+released+")") {
		t.Errorf("the design doc's status line does not name the released CLI %s: %s", released, status)
	}
}

// TestDocsProjectClaudeAccountsOperatorGuide: the operator guide says what an
// operator has to be told, in the one place the rest of this repository can
// point at. Every item below is a fact of tasks 1 to 3 rather than a
// preference, and each is named where the operator meets it:
//
//   - what a named account *is* (name, project-wide secret, job, one token per
//     job, the policy list);
//   - how a token is minted (claude setup-token, in the operator's own
//     terminal) and stored project-wide, and that a repository copy does not
//     reach a shared job;
//   - the two declarations (claude_accounts, and the profile's
//     claude_accounts field) and the rules publish enforces (D3's subset rule,
//     exact allow_repos, D4's no API key beside them);
//   - what `fugaro setup` deploys, and the version-3 rollout;
//   - how a run selects an account, and how both refusals read;
//   - rotation, revocation, and per-account lists;
//   - the stopgap carrier and the security service that replaces it;
//   - the doctor lines, and where this release stops.
//
// Mutation (verified, run and restored): delete the "A repository copy does not
// reach a project job" sentence — this fails naming it; the same holds for the
// runner's "independently of the launcher that started it" clause and for the
// GitHub limit in §11, each of which is a fact an operator acts on.
func TestDocsProjectClaudeAccountsOperatorGuide(t *testing.T) {
	doc := readDoc(t, projectClaudeAccountsDoc)
	released := releasedFugaroVersion(t)
	for _, want := range []string{
		// Which release this is, and where the reader is (the two scopes the
		// owner requires on every setup command).
		"**0.9.0, released.**",
		"The released Fugaro is " + released + ",",
		"**per installation**",
		"**per repository checkout**",
		// What a named account is.
		"`claude_accounts.<name>` in the project's local config",
		"one Cloud Run job and one job service account per\n  `(profile, provider, account)`",
		"`accounts.<name>.allow_repos`",
		// The account's own list, and the rule the credentials service applies
		// at call time (no-repo-credential-tie R1): the reach is the account's
		// own allow_data_to and nothing a repository or a profile names, and the
		// service reads no per-repository record.
		"the account's own `claude_accounts.<name>.allow_data_to` is the whole of its reach",
		"**The call-time rule (R1).**",
		"one count line per account",
		// The launcher's half of the same claim, as the review of PR #642
		// states what is true: the credentials read nothing, and the launcher
		// that can start a run on the account job can have the run read it.
		"**No launcher's own credentials read a token**",
		"**but a launcher can have the run do the reading**",
		"it writes the task text of the runs",
		// Minting and storing.
		"claude setup-token",
		"fugaro secrets set claude-oauth-token-<name>",
		"fugaro secrets set claude-oauth-token --project-wide",
		"**A repository copy does not reach a project job.**",
		"stored **project-wide**",
		"fugaro secrets ls --project-wide",
		// The declarations and the rules.
		"profiles.<p>.claude_accounts",
		"allow_data_to",
		"**The subset rule (D3).**",
		// Which way the rule bites: every listed account covers every admitted
		// repository (the intersection), not one of them (the union), and the
		// refusal is the code's own.
		"**intersection, not a union**",
		"`projectpolicy`'s `validProfileAccounts`",
		"**its own exact\n  `allow_repos`**",
		"**No Anthropic API key beside the accounts (D4).**",
		// What init deploys, and the rollout.
		"**Per installation** (and for a repository, out of its checkout, under `fugaro update`)",
		"fugaro project policy publish --delete",
		// Selection.
		"oauth_token: acme-team",
		"fugaro run --token acme-team",
		"fugaro accounts ls",
		"`ACCOUNT` column",
		// Which document the selection comes from: the same one the run
		// resolves auth from, so the account axis of the launch and the
		// credential the run resolves cannot be two documents' answers
		// (claudeAccountFor reads it with agentAtRef).
		"**at the ref the run checks out**",
		"never the working tree's\ncopy",
		"cannot choose the account the launch runs as",
		// The refusals, both doors.
		"no budget token was minted and Cloud Run was not called",
		"The run stops before the agent starts, independently of the launcher",
		// Rotation and revocation.
		`version = "latest"`,
		"gcloud secrets versions disable",
		"Fugaro never deletes a secret or a\nversion",
		// The stopgap and its replacement.
		"projectAccountMount",
		"credentials-service/README.md",
		"replaces this carrier",
		// The doctor lines.
		"`project-account-stored`",
		"`claude-accounts-stored`",
		// Where this release stops: the released CLI, and what a shared job
		// does and does not carry (see
		// TestDocsProjectClaudeAccountsSharedJobLimitsAreTrue for the same
		// claims tied to the code that makes them true).
		"**0.8.x does not read any of it.**",
		"**A GitHub run on a shared job reaches its provider, and it is still not a per-repository job.**",
		"`FUGARO_GITHUB_APP_ID`",
		"`projectJobGitHubAppID`",
		"`cloneShipped`",
		"#which-runs-work-on-a-shared-job-today",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s no longer says %q: the operator guide is plan task 4's deliverable, and this is a fact of tasks 1 to 3 rather than a preference", projectClaudeAccountsDoc, want)
		}
	}
	// The page documents 0.9.0's node, so what must hold is that version 3 is
	// still the version 0.9.0 introduced: a later bump adds a row above it and
	// leaves this guide describing its own release, rather than a bump silently
	// rewriting what the page means.
	if projectpolicy.Version < 3 {
		t.Fatalf("projectpolicy.Version = %d, below the version 3 the guide describes", projectpolicy.Version)
	}
	if rel, ok := projectpolicy.VersionRelease(3); !ok || rel != "0.9.0" {
		t.Fatalf("projectpolicy.VersionRelease(3) = (%q, %v), and the guide describes version 3, which 0.9.0 introduced", rel, ok)
	}
	// "0.9.0, released" and "The released Fugaro is <tree's version>" are one
	// claim only while the tree's release is 0.9.0 or later.
	releasedAtLeast(t, released, "0.9.0")
	if !strings.Contains(doc, "policy version 3") {
		t.Errorf("%s does not name policy version 3, which is the node the release it documents writes", projectClaudeAccountsDoc)
	}
	// The secret names the guide tells an operator to store are the ones
	// config derives, and the one account it says is reserved is.
	// The secret every storing command names is ClaudeAccountSecret's own
	// shape, with the account name left as the page's placeholder: the guide
	// never writes a real name into a command, and the prefix it does write is
	// the one config derives.
	named := config.ClaudeAccountSecret("acme-team")
	if !strings.HasPrefix(named, config.ClaudeOAuthTokenPrefix) || !strings.Contains(doc, config.ClaudeOAuthTokenPrefix+"<name>") {
		t.Errorf("%s does not show %q, the shape ClaudeAccountSecret derives (%q for acme-team)",
			projectClaudeAccountsDoc, config.ClaudeOAuthTokenPrefix+"<name>", named)
	}
	if got := config.ClaudeAccountSecret(config.DefaultClaudeAccount); got != config.ClaudeOAuthToken {
		t.Errorf("ClaudeAccountSecret(default) = %q, and the guide calls the default account's token the unsuffixed %q", got, config.ClaudeOAuthToken)
	}
	if config.DefaultClaudeAccount != "default" || !strings.Contains(doc, "`default`") {
		t.Errorf("the guide's `default` account is not config.DefaultClaudeAccount (%q)", config.DefaultClaudeAccount)
	}
	// One job per (profile, provider, account) is ProjectJobAccounts' own
	// answer, the no-account job included: the guide's count is not a second
	// copy of the rule.
	if got := len(config.ProjectJobAccounts(config.JobProfile{ClaudeAccounts: []string{"default", "acme-team"}})); got != 2 {
		t.Errorf("ProjectJobAccounts(default, acme-team) has %d entries, and the guide describes one job per entry (the default account riding the no-account job)", got)
	}
	// And the three doctor check ids the guide names are the ones the checks
	// carry, read from the source that writes them rather than from the guide.
	doctor := readDoc(t, "internal/cli/doctor.go")
	for _, id := range []string{"project-account-stored", "claude-accounts-stored"} {
		if !strings.Contains(doctor, id) {
			t.Errorf("the guide names the doctor check %q, and internal/cli/doctor.go no longer carries it", id)
		}
	}
	// §9's fix line is doctor's own, and the page has to hand the operator the
	// same commands the checks print (accounts-add A6): a named account a
	// profile serves gets `accounts add`, and one no profile's claude_accounts
	// lists gets the mint-then-store pair, because `accounts add` would refuse
	// in a project with several profiles and otherwise serve the account from a
	// profile that did not. Which is what makes this page worth reading beside
	// the line it describes. Both flags are on the page's `accounts add` line
	// for a reason of their own — the command takes the checkout it happens to
	// run in for --repos (widening allow_data_to with a repository the account
	// never covered) and refuses to pick a profile for itself in a project with
	// several — so the page states them where the operator copies the command
	// from.
	if want := "`fugaro accounts add <name> --repos <owner/name> --profile <profile>`"; !strings.Contains(doc, want) {
		t.Errorf("%s does not show the fix project-account-stored prints as %s", projectClaudeAccountsDoc, want)
	}
	if want := "`claude setup-token; fugaro secrets set claude-oauth-token-<name>`"; !strings.Contains(doc, want) {
		t.Errorf("%s does not show the fix for a named account no profile serves as %s: `accounts add` would refuse or adopt a profile for it", projectClaudeAccountsDoc, want)
	}
	if want := "`claude setup-token; fugaro secrets set claude-oauth-token --project-wide`"; !strings.Contains(doc, want) {
		t.Errorf("%s does not show the default account's own fix as %s: its name is reserved, and no `accounts add` form takes it", projectClaudeAccountsDoc, want)
	}
	if bad := "claude setup-token; fugaro secrets set claude-oauth-token-<name> --project-wide"; strings.Contains(doc, bad) {
		t.Errorf("%s gives a named account the default account's own fix %q: a named account's container is stored by its own name, not the reserved one", projectClaudeAccountsDoc, bad)
	}
}

// TestDocsProjectClaudeAccountsOneCommand is A5's own red step: the page's
// happy path for one new account was two hand edits and five commands — the
// owner's seven steps ([accounts-add spec](../../docs/accounts-add/spec.md) §1,
// whose table lists this page step by step) — and it is one command now.
// `fugaro accounts add <name>` writes both declarations, runs Anthropic's own
// login when asked, stores the token project-wide and converges the
// installation on the account through the stages `fugaro update` runs, behind
// one confirmation (spec §2, D860: the deploy half is the update door's own
// stages invoked in-process, because a command that ends in "now run fugaro
// update" is the second command the HARD RULE forbids).
//
// What this pins is the claim and not the sentence: the command the page names
// is the one …CommandsExist resolves in the real tree, with the flags the page
// gives it, and the two hand edits are the file the command leaves behind
// rather than what the reader is told to type.
//
// Mutation (verified, run and restored): put the old opening back —
// "Two edits, both in the operator's local config" — and this fails naming it,
// as it does with the command line removed.
func TestDocsProjectClaudeAccountsOneCommand(t *testing.T) {
	doc := readDoc(t, projectClaudeAccountsDoc)
	for _, want := range []string{
		// The path, under the heading a reader looks for it at.
		"## 2. Add an account: one command",
		// The command, an example of it with the flag that runs the login, and
		// its inverse — the three the page has to show for the path to be one
		// command end to end.
		"fugaro accounts add <name>",
		"fugaro accounts add acme-team --claude",
		"fugaro accounts rm <name>",
		// What the one command does, in the page's own words: the two
		// declarations, the project-wide store, the converge.
		"`claude_accounts.<name>.allow_data_to`",
		"`profiles.<p>.claude_accounts`",
		"stored **project-wide**",
		"stages `fugaro update` runs",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s no longer says %q: the happy path for one new account is one command (docs/accounts-add/spec.md §2), and this is where the page states it", projectClaudeAccountsDoc, want)
		}
	}
	// The two hand edits are not the path any more. They are the file the
	// command writes, and the page must not send a reader to write them first:
	// that is the seven-step shape the design collapses.
	if strings.Contains(doc, "Two edits, both in the operator's local config") {
		t.Errorf("%s still presents the two hand edits as the work: fugaro accounts add does them, and the page's own §4 rules hold either way", projectClaudeAccountsDoc)
	}
	// A named account's token is stored project-wide only when the account
	// names at least one repository, and §3 leans on §2 for that rule ("what
	// decides whether the token's project-wide copy may exist at all"). It is
	// projectWideAccepted that enforces it, so the page's bullet and the code
	// are checked together: dropping the bullet leaves §3's cross-reference
	// pointing at nothing.
	lc := &localcfg.Config{ClaudeAccounts: map[string]config.ClaudeAccount{"acme-team": {}}}
	if projectWideAccepted(lc, config.ClaudeOAuthTokenPrefix+"acme-team") {
		t.Error("projectWideAccepted accepted a named account whose allow_data_to names no repository: §2's bullet about a hand-stored named token is stale, and §3's cross-reference with it")
	}
	lc.ClaudeAccounts["acme-team"] = config.ClaudeAccount{AllowDataTo: []string{"acme/webapp"}}
	if !projectWideAccepted(lc, config.ClaudeOAuthTokenPrefix+"acme-team") {
		t.Error("projectWideAccepted refused a named account that names a repository: §2's bullet about a hand-stored named token is stale, and §3's cross-reference with it")
	}
	// The value's input is a read, and there are two of them: the hidden prompt
	// on a terminal and stdin when there is none (spec §2.2 step 3), which is
	// the way out --claude's own refusal names for a script. The page must not
	// narrow that to the prompt alone, and readSecret is what decides it.
	if !strings.Contains(doc, "read from stdin or at one hidden prompt") {
		t.Errorf("%s no longer says the token is read from stdin or at one hidden prompt: the command's own --claude refusal sends a script to stdin", projectClaudeAccountsDoc)
	}
	if strings.Contains(doc, "that prompt is the only path to the value") {
		t.Errorf("%s still says the hidden prompt is the only path to the value, and the command reads stdin when there is no terminal", projectClaudeAccountsDoc)
	}
	if src := sourceOfFunc(t, "secrets.go", "readSecret"); !strings.Contains(src, "io.ReadAll") {
		t.Error("readSecret no longer reads stdin when there is no terminal: the page's sentence about the token's two input paths is now wrong")
	}
}

// TestDocsProjectClaudeAccountsCommandsExist keeps every command line and flag
// the guide shows real, the way TestDocsProjectLayerCommandsExist does for
// docs/project-layer.md: a command must resolve in the cobra tree and a flag
// must belong to it. The guide is what an operator copies into a terminal, so
// a word that no longer names a command stops the walk and fails here rather
// than at their prompt.
//
// It reads the fenced shell blocks too, not only the inline spans: this page is
// mostly commands, and a command in a block is the copy-pasteable one.
//
// What it resolves is the LONGEST LEADING RUN of words that is a command path,
// not necessarily all of them, and the limit is stated rather than implied: a
// word that does not resolve ends the walk (a secret NAME is spelled like a
// subcommand — `fugaro secrets set claude-oauth-token` has to stop at `set`),
// and all the loop then requires is that the run is not empty. So this catches
// a renamed FIRST word — `fugaro accounts ls` → `fugaro account ls` fails, as
// does a flag that is not the resolved command's, which is what the guide
// mostly gets wrong — but NOT a renamed leaf behind a valid prefix: a guide
// line reading `fugaro accounts lsx` would pass. Catching that would need the
// loop to require every command-shaped word to be consumed, which the secret
// names above forbid.
//
// Mutation (verified, run and restored): change the guide's `fugaro run --token
// acme-team` to `--account acme-team` — this fails naming the flag. The same
// holds for a renamed first word (`fugaro accounts ls` → `fugaro account ls`).
func TestDocsProjectClaudeAccountsCommandsExist(t *testing.T) {
	doc := readDoc(t, projectClaudeAccountsDoc)
	root := NewRootCmd()
	wordRE := regexp.MustCompile(`^[a-z][a-z-]*$`)
	flagRE := regexp.MustCompile(`--([a-z][a-z-]*)`)

	// The command lines: an inline code span that opens with `fugaro `, and a
	// line of a shell block that is one — a block line may hold several
	// (`brew … && fugaro upgrade`), and a trailing comment is not a command.
	var cmds []string
	for _, m := range regexp.MustCompile("`(fugaro [^`]*)`").FindAllStringSubmatch(doc, -1) {
		cmds = append(cmds, m[1])
	}
	for _, line := range strings.Split(doc, "\n") {
		for _, part := range strings.Split(line, "&&") {
			part = strings.TrimSpace(part)
			if !strings.HasPrefix(part, "fugaro ") {
				continue
			}
			if i := strings.Index(part, " #"); i >= 0 {
				part = part[:i]
			}
			cmds = append(cmds, strings.TrimSpace(part))
		}
	}
	if len(cmds) == 0 {
		t.Fatalf("%s shows no fugaro command line at all, and this test's whole job is to keep the ones it shows real", projectClaudeAccountsDoc)
	}
	for _, text := range cmds {
		// The longest leading run of command-shaped words that actually
		// resolves: a secret NAME is spelled like a subcommand
		// (claude-oauth-token is all lower case and hyphens), so
		// `fugaro secrets set claude-oauth-token` would otherwise be read as a
		// three-word path that resolves to nothing.
		// The page's lines are its own: W2.3 renamed this page's prose, so
		// every command it shows is one of the two doors W1.2 retired the old
		// word into and is resolved against the word the page writes. The
		// messages below quote the line as the page writes it.
		words := strings.Fields(strings.TrimPrefix(text, "fugaro "))
		var path []string
		cmd := root
		for _, f := range words {
			if !wordRE.MatchString(f) {
				break
			}
			next, _, err := root.Find(append(append([]string{}, path...), f))
			if err != nil || next.Name() != f {
				break
			}
			path, cmd = append(path, f), next
		}
		if len(path) == 0 {
			t.Errorf("%s shows `%s`, whose first word is not a command", projectClaudeAccountsDoc, text)
			continue
		}
		for _, fm := range flagRE.FindAllStringSubmatch(text, -1) {
			if !cmdHasFlag(cmd, fm[1]) {
				t.Errorf("%s's `%s` names --%s, which that command has no such flag", projectClaudeAccountsDoc, text, fm[1])
			}
		}
	}
}

// TestDocsProjectClaudeAccountsNoSecretShapes: the guide tells an operator how
// to store a token, so it is the one document where a pasted value would be
// most at home — and it must carry none. Every command on the page is a
// placeholder (`claude-oauth-token-<name>`), and no string shaped like a
// credential appears anywhere in it. Mutation (verified, run and restored):
// paste a token-shaped literal into the storing step, and this fails naming the
// prefix it matched.
func TestDocsProjectClaudeAccountsNoSecretShapes(t *testing.T) {
	doc := readDoc(t, projectClaudeAccountsDoc)
	for _, key := range []string{"sk-or-", "sk-ant-", "sk-"} {
		if strings.Contains(doc, key) {
			t.Errorf("%s looks like it carries a real value (%q): the page's commands are placeholders, and the value goes in at a prompt", projectClaudeAccountsDoc, key)
		}
	}
	// The placeholder shape itself is what makes the commands copy-pasteable
	// without a value, so it is required rather than merely allowed.
	for _, want := range []string{"claude-oauth-token-<name>", "<token>"} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s does not use the placeholder %s, and its storing step is a command an operator runs as written", projectClaudeAccountsDoc, want)
		}
	}
}

// TestDocsProjectClaudeAccountsGcpSetupRollout is plan task 4's own red step.
// The rollout of the account axis used to be a step of docs/gcp-setup.md, the
// cloud runbook an operator followed; that page is the short setup path now
// (this review's finding: it carries the fresh-setup path only), and the rollout
// lives where the rest of the account axis does, in
// docs/project-claude-accounts.md's §5, which states the order its four steps
// run in. This pins the three things task 4 lists — the version-3 rollout, the
// profile field and the project-wide storage step — against the page that
// carries them now.
//
// Mutation (verified, run and restored): delete the "Republish the policy, per
// installation" step from the section — this fails naming it. The same holds
// for the profile field's sentence and the project-wide storage step.
func TestDocsProjectClaudeAccountsGcpSetupRollout(t *testing.T) {
	doc := readDoc(t, projectClaudeAccountsDoc)
	// The section says the feature is in the released CLI: that must be true
	// of the tree's own release, or the page describes a CLI nobody has.
	releasedAtLeast(t, releasedFugaroVersion(t), "0.9.0")
	for _, want := range []string{
		"## 5. What `fugaro setup` deploys, and the version-3 rollout",
		// The profile field, and the jobs it deploys.
		"claude_accounts` in the project's local config",
		"one Cloud Run job and one job service account per `(profile, provider, Claude account)`",
		// The project-wide storage step.
		"fugaro secrets set claude-oauth-token-<name>",
		// The Version 3 rollout, in order.
		"**0.9.0's accounts need all four of these**, in this order:",
		"brew upgrade dimipaun/tap/fugaro && fugaro update",
		"fugaro project policy publish --delete",
		"fugaro image refresh",
		// The shared jobs move last, per installation: image refresh never
		// touches a project job (the review of PR #660).
		"**Move the shared jobs onto it, per installation**",
		"fugaro update --firebase-project <gcp-project-id>",
		"re-pins `base_images` and moves each repository's own jobs, but never a",
		"only a re-apply of the installation moves them",
		// A 0.8.x runner refuses the 0.9.0 node, which is why the images move.
		"0.9.0 policy read by an 0.8.x runner is refused",
		"the fix is the image, not the policy.",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("docs/project-claude-accounts.md no longer says %q: §5 is where the version-3 rollout, the profile field and the project-wide storage step live, and the order is what an operator who skipped this would otherwise find out at a failed run", want)
		}
	}
	// The bare token's scope, tied to the code that decides it (the review of
	// PR #642): the name is not in D2's sweep, and the scope answer for a
	// checkout is the repository-aware one, which is why a bare command with no
	// project_secrets entry stores the repository's own copy rather than being
	// refused (only --project-wide is refused). Change either and the runbook's
	// sentence is stale.
	if config.ProjectScopeByDefault(config.ClaudeOAuthToken) {
		t.Errorf("config.ProjectScopeByDefault(%q) is true, so the bare name is swept project-wide with no project_secrets entry: docs/project-claude-accounts.md's sentence about the repository's own copy is now wrong", config.ClaudeOAuthToken)
	}
	if scope := sourceOfFunc(t, "secrets.go", "projectScopeName"); !strings.Contains(scope, "infra.ProjectSecretCandidate(lc, name, repo)") {
		t.Error("secrets.go's projectScopeName no longer asks infra.ProjectSecretCandidate with the checkout's repository: docs/project-claude-accounts.md's sentence about the bare claude-oauth-token's repository copy is now wrong")
	}

	// The runbook must not still send an operator to the repository copy for a
	// token a shared job mounts: the default account's scope is stated with the
	// condition the CLI actually applies (projectWideAccepted).
	if strings.Contains(doc, "the only scope that name has by default") {
		t.Errorf("docs/project-claude-accounts.md still says claude-oauth-token's repository copy is \"the only scope that name has by default\", and the CLI stores that name project-wide whenever project_secrets lists it (internal/cli/secrets.go's projectWideAccepted)")
	}
}

// TestDocsProjectClaudeAccountsSharedJobLimitsAreTrue: the guide's §11 limits,
// and the two other pages that state the same thing about a shared job, say
// what the code does — checked here rather than trusted, because §11 is where
// an operator decides whether a repository can move onto a shared job at all.
//
// The claim this test was written for: the guide said a project job's
// environment "carries no GitHub App ID", so a GitHub run on a shared job
// "stops at the provider". That was true when projectJobEnv was the whole of a
// project job's environment, and it stopped being true when the owner's ruling
// of 2026-10-17 (plan task 3.5 step 4) added the App's ID to every github
// project job — projectJobGitHubAppID resolves it from the installation's local
// config and ProjectJobs sets providers.EnvGitHubAppID, which is exactly the
// variable internal/gitprov/providers' github arm refuses to build without.
// docs/project-layer.md and docs/git-providers.md carried the same stale
// sentence, and a reader sent to either for the detail would have been told the
// opposite of the guide.
//
// What is *still* true is the other half, and it is pinned too: a shared job
// carries no FUGARO_CHECKOUT, so the run clones in full and installs no mise
// tools, and it carries none of the per-repository settings
// docs/project-layer.md's table lists. And no live check has been run for a
// shared job end to end (the plan's own, task 3.7), so the guide must not claim
// one has.
//
// Mutation (verified, run and restored): put "carries no GitHub App ID" back
// into the guide's §11 — this fails naming it. Flipping cloneShipped to false
// fails it too, which is the other half: the pages say a clone workflow reaches
// a shared job in this release, and the constant is what makes that true.
func TestDocsProjectClaudeAccountsSharedJobLimitsAreTrue(t *testing.T) {
	guide := readDoc(t, projectClaudeAccountsDoc)
	layer := readDoc(t, "docs/project-layer.md")
	providers := readDoc(t, "docs/git-providers.md")
	// The stale sentence, in the three shapes it was written in, and the
	// "skipped" doctor line the check never prints.
	for _, tc := range []struct{ path, doc, banned string }{
		{projectClaudeAccountsDoc, guide, "carries no GitHub App ID"},
		{projectClaudeAccountsDoc, guide, "stops at the provider"},
		{projectClaudeAccountsDoc, guide, "reports `skipped`"},
		{"docs/project-layer.md", layer, "GitHub repositories stop at the provider"},
		{"docs/project-layer.md", layer, "None, end to end, in this release"},
		{"docs/git-providers.md", providers, "It is not in the tree yet"},
	} {
		if strings.Contains(tc.doc, tc.banned) {
			t.Errorf("%s still says %q: a job of a github profile carries the App's ID in its environment (internal/infra/projectjobs.go's projectJobGitHubAppID sets providers.EnvGitHubAppID on every one of them), and doctor prints no line at all when the installation serves no account job", tc.path, tc.banned)
		}
	}
	// Each page states the true half, and names the symbol an operator can read
	// it out of.
	for _, tc := range []struct {
		path string
		doc  string
		want []string
	}{
		{projectClaudeAccountsDoc, guide, []string{
			"**A GitHub run on a shared job reaches its provider, and it is still not a per-repository job.**",
			"`FUGARO_GITHUB_APP_ID`",
			"`projectJobGitHubAppID`",
			"was not in the released\n  0.8.x, where a clone launch is refused",
			"no live check has proved one end to end on a shared",
			"the check that would (the plan's own, `docs/project-centric/implementation-plan.md` Task 3.7)\n  has not been run",
			// The other half: what the job does not carry.
			"no `FUGARO_CHECKOUT` (which no run reads any more",
			"only the profile's project-wide ones",
		}},
		{"docs/project-layer.md", layer, []string{
			"**The provider gate is open (`projectJobGitHubAppID`).**",
			"`FUGARO_GITHUB_APP_ID`",
			"internal/infra/projectjobs.go",
		}},
		{"docs/git-providers.md", providers, []string{
			"`projectJobGitHubAppID`",
			"is refused at `fugaro setup` rather than deployed as a job whose every run would halt when it opened its provider",
		}},
	} {
		for _, want := range tc.want {
			if !strings.Contains(tc.doc, want) {
				t.Errorf("%s does not say %q: §11 is where an operator decides whether a repository can move onto a shared job", tc.path, want)
			}
		}
	}
	// The code ties. The App's ID is set by ProjectJobs, from a function that
	// resolves it out of the local config, and the pages may only say so while
	// both are there.
	jobs := readDoc(t, "internal/infra/projectjobs.go")
	for _, want := range []string{"func projectJobGitHubAppID(", "providers.EnvGitHubAppID", "env[providers.EnvGitHubAppID] = appID"} {
		if !strings.Contains(jobs, want) {
			t.Errorf("docs/project-claude-accounts.md tells an operator a shared job carries the App's ID, and internal/infra/projectjobs.go no longer has %q", want)
		}
	}
	// The provider takes the ID when a job carries it and asks the service for
	// it when none does, so its absence stops no run.
	gp := readDoc(t, "internal/gitprov/providers/providers.go")
	if !strings.Contains(gp, "EnvGitHubAppID") || !strings.Contains(gp, "The App's ID is optional") {
		t.Errorf("the pages say the github provider reads the App's ID (providers.EnvGitHubAppID) when a job carries it, and internal/gitprov/providers/providers.go no longer says it is optional")
	}
	// The other half of the same sentence: the pages say a shared job carries
	// no FUGARO_CHECKOUT, and that no run reads it (D3440) — whether a run
	// clones is the absence of a usable baked checkout, which the runner
	// settles from the tree itself (internal/runner's clones). If a project job
	// ever sets the mark, both pages have to say what still writes one.
	if strings.Contains(jobs, "runner.CheckoutEnv") {
		t.Errorf("docs/project-claude-accounts.md and docs/project-layer.md say a shared job carries no FUGARO_CHECKOUT, and internal/infra/projectjobs.go now sets runner.CheckoutEnv on one: the pages have to be rewritten with it")
	}
	// And `checkout: clone` really is shipped in this release, which is what
	// makes the pages' "reaches a shared job" a statement about this tree.
	if !cloneShipped {
		t.Errorf("docs/project-claude-accounts.md and docs/project-layer.md say a checkout: clone launch reaches a shared job in this release, and cloneShipped is false")
	}
	for _, want := range []string{"cloneShipped", "cloneSince"} {
		if !strings.Contains(readDoc(t, "internal/cli/recipes_skew.go"), want) {
			t.Errorf("the pages name %s for the clone gate, and internal/cli/recipes_skew.go no longer carries it", want)
		}
	}
}

// TestDocsProjectClaudeAccountsStayOutOfSiteNav: the page says it is not in
// the site's hub, and the hub is the public list of guides. A new
// docs/*.md file is not published by itself — website/content/*.md are the
// generated documents and GUIDES in website/src/pages/docs.astro is the only
// hand-kept list — so keeping the guide off the site is a fact of that list,
// and it is what this test holds. 0.9.0 shipped without the entry; the change
// that adds it rewrites the page's "kept out of the docs hub" sentence too.
//
// Mutation (verified, run and restored): add a `project-claude-accounts.md`
// entry to GUIDES — this fails naming it.
func TestDocsProjectClaudeAccountsStayOutOfSiteNav(t *testing.T) {
	page := readDoc(t, "website/src/pages/docs.astro")
	if strings.Contains(page, "project-claude-accounts") {
		t.Errorf("website/src/pages/docs.astro lists %s: the page says it is kept out of the hub, and the hub is the public list of guides", projectClaudeAccountsDoc)
	}
	doc := readDoc(t, projectClaudeAccountsDoc)
	for _, want := range []string{
		"kept out\nof the docs hub on the site until the hub lists it",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s does not say %q: a page that is not in the hub has to say so itself, or a reader takes it for the released CLI's", projectClaudeAccountsDoc, want)
		}
	}
}

// localConfigFragments merges a page's local-config yaml blocks into one
// config, the way a reader following the page end to end would: its blocks are
// edits to one file (each says so above itself), and a block that names none of
// these key-roots — the guide's per-repository fugaro.yaml fragment, say —
// contributes nothing.
func localConfigFragments(t *testing.T, path string) (map[string]projectpolicy.Profile, map[string]config.ClaudeAccount, map[string]config.ProjectSecret) {
	t.Helper()
	blocks := fencedYAML(t, path)
	profiles := map[string]projectpolicy.Profile{}
	accounts := map[string]config.ClaudeAccount{}
	secrets := map[string]config.ProjectSecret{}
	for _, block := range blocks {
		var frag struct {
			ClaudeAccounts map[string]config.ClaudeAccount `yaml:"claude_accounts"`
			ProjectSecrets map[string]config.ProjectSecret `yaml:"project_secrets"`
			Profiles       map[string]config.JobProfile    `yaml:"profiles"`
		}
		if err := yaml.Unmarshal([]byte(block), &frag); err != nil {
			t.Fatalf("%s: a yaml block does not parse: %v\n%s", path, err, block)
		}
		for name, a := range frag.ClaudeAccounts {
			accounts[name] = a
		}
		for name, s := range frag.ProjectSecrets {
			secrets[name] = s
		}
		for name, pr := range frag.Profiles {
			// The three keys the page does not state, supplied here: a profile
			// is held to the resources and the timeout class it deploys with,
			// and the examples' subject is their accounts. Every other value
			// validated below is the document's own text.
			pr.CPU, pr.Memory, pr.TimeoutClass = 2, "4Gi", "6h"
			profiles[name] = projectpolicy.Profile{JobProfile: pr}
		}
	}
	return profiles, accounts, secrets
}

// fencedYAML is a document's fenced ```yaml blocks, verbatim.
func fencedYAML(t *testing.T, path string) []string {
	t.Helper()
	doc := readDoc(t, path)
	var out []string
	for _, m := range regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllStringSubmatch(doc, -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("%s has no yaml block: this test's extraction is looking at the wrong document", path)
	}
	return out
}

// TestDocsProjectClaudeAccountsExamplesValidate holds the guide's canonical
// example to the rule the guide itself states. §3 presents the account block
// and the profile as the operator's two edits, and §4 says publish and
// `fugaro setup` refuse a profile that admits a repository one of the accounts
// it lists does not cover (projectpolicy's validProfileAccounts, D3's subset
// rule). An example that cannot pass that rule is a config an operator copies
// and is refused — and refused in a way that points at the wrong repair, since
// the refusal names the profile's allow_repos first and the account's list
// second.
//
// So the page's local-config blocks are merged into ONE config and put through
// the pair internal/infra's ProjectJobs runs before it deploys a job:
// projectpolicy.DeriveAccounts (the accounts block, derived from
// claude_accounts and project_secrets exactly as publish derives it) and
// projectpolicy.CheckProfiles (the profile rules, the subset rule among them).
//
// Mutation (verified, run and restored): narrow the guide's project_secrets
// entry back to ["acme/webapp"] alone — this fails with validProfileAccounts'
// own refusal, naming the profile's github/acme/tools.
func TestDocsProjectClaudeAccountsExamplesValidate(t *testing.T) {
	profiles, accounts, secrets := localConfigFragments(t, projectClaudeAccountsDoc)
	if len(profiles) == 0 || len(accounts) == 0 {
		t.Fatalf("%s's local-config blocks no longer carry both a claude_accounts and a profiles block: this test validates the pair §3 presents as the operator's two edits", projectClaudeAccountsDoc)
	}
	for name, pr := range profiles {
		if len(pr.ClaudeAccounts) > 0 && len(pr.AllowRepos) == 0 {
			// §4's own rule, checked here so the validation below is reached
			// with a list rather than with the "write your own allow_repos"
			// refusal: an example that lists accounts and no repositories is
			// not the example the page describes.
			t.Errorf("%s's profiles.%s lists claude_accounts and writes no allow_repos, which the page's own subset rule refuses", projectClaudeAccountsDoc, name)
		}
	}
	derived, err := projectpolicy.DeriveAccounts(profiles, accounts, secrets, nil)
	if err != nil {
		t.Fatalf("%s's example is refused where publish derives the accounts block: %v", projectClaudeAccountsDoc, err)
	}
	if err := projectpolicy.CheckProfiles(profiles, derived); err != nil {
		t.Fatalf("%s's example is refused by the rules publish and `fugaro setup` apply to a profile: %v", projectClaudeAccountsDoc, err)
	}
	// And the claim that makes it pass, one repository at a time: every
	// repository a profile admits is covered by EVERY account it lists — the
	// intersection §4 states, not the union an earlier revision of the page
	// described.
	for name, pr := range profiles {
		for _, acct := range pr.ClaudeAccounts {
			for _, repo := range pr.AllowRepos {
				if !projectpolicy.AdmitRepo(derived[acct].AllowRepos, repo) {
					t.Errorf("%s's profiles.%s admits %s and its account %q lists %v: every account a profile lists must cover every repository it admits",
						projectClaudeAccountsDoc, name, repo, acct, derived[acct].AllowRepos)
				}
			}
		}
	}
}

// TestDocsProjectNamedOAuthTokensPolicyExampleValidates is the same rule over
// the design's §4.1 block, which is the policy's own shape rather than the
// local config's: its accounts carry allow_repos directly, so it is validated
// as a policy — projectpolicy.CheckProfiles over the block's own accounts —
// which is the rule `fugaro project policy publish` applies to a hand-written
// node (decodeAccountBlock and validProfiles). The block is the one the prose
// below it calls the subset rule's shape, so an example that contradicts that
// prose is a design that would refuse the node it just showed.
//
// Mutation (verified, run and restored): put `ops` back to ["github/acme/infra"]
// alone — this fails with validProfileAccounts' refusal, naming
// github/acme/app.
func TestDocsProjectNamedOAuthTokensPolicyExampleValidates(t *testing.T) {
	const path = "docs/project-named-oauth-tokens/spec.md"
	var (
		profiles map[string]projectpolicy.Profile
		accounts map[string]projectpolicy.Account
		blocks   int
	)
	for _, block := range fencedYAML(t, path) {
		var frag struct {
			Accounts map[string]struct {
				AllowRepos []string `yaml:"allow_repos"`
			} `yaml:"accounts"`
			Profiles map[string]config.JobProfile `yaml:"profiles"`
		}
		if err := yaml.Unmarshal([]byte(block), &frag); err != nil {
			t.Fatalf("%s: a yaml block does not parse: %v\n%s", path, err, block)
		}
		if len(frag.Accounts) == 0 || len(frag.Profiles) == 0 {
			continue
		}
		blocks++
		accounts = map[string]projectpolicy.Account{}
		profiles = map[string]projectpolicy.Profile{}
		for name, a := range frag.Accounts {
			accounts[name] = projectpolicy.Account{AllowRepos: a.AllowRepos}
		}
		for name, pr := range frag.Profiles {
			pr.CPU, pr.Memory, pr.TimeoutClass = 2, "4Gi", "6h"
			profiles[name] = projectpolicy.Profile{JobProfile: pr}
		}
	}
	if blocks != 1 {
		t.Fatalf("%s carries %d block(s) with both an accounts and a profiles key, and this test validates the one §4.1 presents", path, blocks)
	}
	listing := 0
	for _, pr := range profiles {
		if len(pr.ClaudeAccounts) > 1 {
			listing++
		}
	}
	if listing == 0 {
		t.Fatalf("%s's §4.1 block no longer shows a profile listing several accounts: the subset rule this test exercises is not reachable from it", path)
	}
	if err := projectpolicy.CheckProfiles(profiles, accounts); err != nil {
		t.Fatalf("%s's §4.1 block is refused by the rule the design's own bullet below it states: %v", path, err)
	}
}
