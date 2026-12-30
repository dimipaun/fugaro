package cli

//fugaro:labels accounts

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// accountsAddLocal is the project config `fugaro accounts add` is asked to
// edit: comments the owner keeps, a key order that is not sorted, and a
// claude_accounts entry written by hand. yaml.Marshal drops the first, sorts
// the second away and rewrites the third, so this fixture is what tells an
// edit that went through internal/yamledit from one that round-tripped the
// decoded config (spec §2.3).
const accountsAddLocal = `# aurora's own config, kept in the owner's own order.
version: 1
name: aurora
# the bucket every run of this project lands in
runs_bucket: fugaro-runs-proj-1234
region: us-east5
gcp_project: proj-1234

claude_accounts:
  # the account the 2026 migration left behind
  legacy:
    allow_data_to:
      - acme/app

job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/acme/app

repos:
  acme/app: { provider: github, github_app_id: "12345", workflows: [web] }
`

// accountsAddLocalTwoRepos is the same file with the profile admitting a
// second repository, so an account added for the first alone covers less than
// the profile does — the state the removed subset rule refused.
const accountsAddLocalTwoRepos = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234

job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/acme/app
      - github/acme/lib

repos:
  acme/app: { provider: github, github_app_id: "12345", workflows: [web] }
`

// accountsAddLocalExistingAccount already declares the account the command is
// asked for, so re-declaring it is a rotation (spec §2.2 step 1) and its
// allow_data_to a release behind wrote is left as it is.
const accountsAddLocalExistingAccount = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234

claude_accounts:
  legacy:
    allow_data_to:
      - acme/app

job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/acme/app
    claude_accounts:
      - legacy

repos:
  acme/app: { provider: github, github_app_id: "12345", workflows: [web] }
`

// accountsAddFixture writes this machine's project config with local and
// selects it, returning the file's path.
//
// The command converges on the file it wrote, so the fixture is the world that
// converge needs (newAddRigWith): the local config the test is about, plus the
// endpoints, the budget backend and the runs bucket of the rig's fakes. A
// fixture that stopped at the file would have these tests asking a real Cloud
// Run about a project that does not exist, which is why the converge half's own
// fixture is what they are built on.
func accountsAddFixture(t *testing.T, local string) string {
	t.Helper()
	return newAddRigWith(t, local).cfg
}

// accountsAddCheckout is a real checkout of repo with the working directory
// moved into it, so the command's --repos default and the widening its
// confirmation names are decided by this checkout's origin.
func accountsAddCheckout(t *testing.T, repo string) {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/"+repo+".git")
	t.Chdir(dir)
}

// TestAccountsAddKeepsCommentsAndOrder is A1's red step (spec §2.3): the two
// keys are edited in place, and nothing else in the file — the comments, the
// order the owner wrote the keys in, the claude_accounts entry added by hand —
// is touched. An implementation that marshals localcfg.Config fails here and
// nowhere else.
//
// The evidence is the diff the command prints for its own write, and not the
// file when the command returns. The command's second half converges the
// installation (A2), and the stages it invokes write the local config the way
// `fugaro update` does — the engine's own marshal of the resolved config, on
// top of the file this edit wrote. That write is the stage's and not this
// edit's, so the edit is read where it is still the file's last writer: the
// diff of the write this command makes, which is printed before the stages run.
//
// A re-marshal in *this* write shows up as removals: yaml.Marshal drops the
// comments, sorts the keys the owner ordered and rewrites the entry added by
// hand, so every one of those lines comes back as a "  - " line. An edit that
// goes through internal/yamledit adds the keys it was asked for and removes
// nothing at all.
func TestAccountsAddKeepsCommentsAndOrder(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocal)
	ownerAtTheTerminal(t)

	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-a")
	if err != nil {
		t.Fatalf("accounts add: %v\n%s", err, out)
	}

	// The edit's diff is the run of lines after the path — every one of them
	// carries the two-space marker — and the sentence that names what this run
	// writes follows it, where the confirmation block used to be (D1540).
	// Everything the stages print is on stderr, under the run's own writer.
	//
	// The diff is found where the path stands rather than assumed to be the
	// output's first line: at the owner's own terminal the run states which
	// repositories the token may reach before it reads it, and that statement
	// is printed ahead of everything else.
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	start := slices.Index(lines, path)
	if start < 0 {
		t.Fatalf("the command did not print the diff of its own write to %s:\n%s", path, out)
	}
	rest := lines[start+1:]
	var added, removed []string
	end := len(rest)
diff:
	for i, line := range rest {
		switch {
		case strings.HasPrefix(line, "  + "):
			added = append(added, strings.TrimPrefix(line, "  + "))
		case strings.HasPrefix(line, "  - "):
			removed = append(removed, strings.TrimPrefix(line, "  - "))
		default:
			end = i
			break diff
		}
	}
	// A non-diff line ends the diff, so a line of the run's own inside it would
	// cut the rest of the diff off this reading rather than fail it: the
	// sentence that names the write is asserted to be the very next line, and
	// anything between the two is a line this command may not print there.
	if end == len(rest) || !strings.HasPrefix(rest[end], "declare credentials.team-a.type = claude-oauth; declare claude_accounts.team-a;") {
		t.Errorf("the line after the diff is not the sentence naming the write:\n%s", out)
	}
	if len(removed) != 0 {
		t.Errorf("the edit removed %d line(s) from the file, and it edits two keys in place: a removal is a line the edit was not asked for — a comment, the key order the owner wrote, the account added by hand — which is what a re-marshal of localcfg.Config prints:\n%s\nremoved: %q",
			len(removed), out, removed)
	}
	// The keys the edit was asked for, in the file's own spelling: the
	// claude_accounts block keeps the two-space indent it was written with, and
	// an untyped add is a claude-oauth add (D4468): the credential and its pool.
	if want := []string{
		"  team-a: {}",
		"credentials:", "  - name: team-a", "    type: claude-oauth",
		"pools:", "  - name: team-a", "    members:", "      - team-a",
		"    principal:", "      id: aurora", "      kind: project",
	}; !slices.Equal(added, want) {
		t.Errorf("the edit added %q, want exactly the two keys it was asked for: %q\n%s", added, want, out)
	}

	// The file the command leaves reads back strictly, and carries the account:
	// whatever the stages wrote over it, this edit's key is in the config every
	// command of the owner's reads.
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	}
	if _, ok := lc.ClaudeAccounts["team-a"]; !ok {
		t.Error("claude_accounts.team-a was not declared")
	}
	if got := lc.ClaudeAccounts["legacy"].AllowDataTo; !slices.Equal(got, []string{"acme/app"}) {
		t.Errorf("the account added by hand was lost: claude_accounts.legacy.allow_data_to = %v", got)
	}
}

// TestAccountsAddWritesTheDeclaration: the key the command owns is written,
// and nothing else is. The account's entry is declared with no list, every
// other account is left alone, and no profile gains the name (job-model P5).
func TestAccountsAddWritesTheDeclaration(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocal)
	ownerAtTheTerminal(t)

	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-a")
	if err != nil {
		t.Fatalf("accounts add: %v", err)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	}
	if got, ok := lc.ClaudeAccounts["team-a"]; !ok || len(got.AllowDataTo) != 0 {
		t.Errorf("claude_accounts.team-a = %+v (declared %v), want declared with no list", got, ok)
	}
	if got := lc.ClaudeAccounts["legacy"].AllowDataTo; !slices.Equal(got, []string{"acme/app"}) {
		t.Errorf("the other account was rewritten: allow_data_to = %v", got)
	}
	if !strings.Contains(out, "declare claude_accounts.team-a") {
		t.Errorf("the output does not name the key it wrote:\n%s", out)
	}
	if strings.Contains(out, "job_shapes.standard") {
		t.Errorf("the output names a profile, which takes no account any more:\n%s", out)
	}
}

// TestAccountsAddConfirmsTheWideningItMakes is D868 read off the text: the one
// confirmation says which entry is declared and which profile gains the name.
// An account serves every admitted repository, so it names no list and no
// widening (spec §2.6).
func TestAccountsAddConfirmsTheWideningItMakes(t *testing.T) {
	accountsAddCheckout(t, "acme/other")
	accountsAddFixture(t, accountsAddLocal)
	ownerAtTheTerminal(t)
	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-a")
	if err != nil {
		t.Fatalf("accounts add: %v", err)
	}
	for _, want := range []string{"declare claude_accounts.team-a;"} {
		if !strings.Contains(out, want) {
			t.Errorf("the confirmation does not print %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"allow_data_to", "a launcher that may start a run on"} {
		if strings.Contains(out, bad) {
			t.Errorf("the confirmation names %q:\n%s", bad, out)
		}
	}
}

// TestAccountsAddConfirmsTheRotationItMakes: re-declaring an account the file
// already has is a rotation (spec §2.2 step 1), so the confirmation says so, and
// a list the file still carries from an earlier release is left as it is.
func TestAccountsAddConfirmsTheRotationItMakes(t *testing.T) {
	accountsAddCheckout(t, "acme/app")
	path := accountsAddFixture(t, accountsAddLocalExistingAccount)
	ownerAtTheTerminal(t)

	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "legacy")
	if err != nil {
		t.Fatalf("accounts add: %v", err)
	}
	if !strings.Contains(out, "declare claude_accounts.legacy;") || !strings.Contains(out, "(a rotation") {
		t.Errorf("the confirmation does not say the account already exists:\n%s", out)
	}
	if after := readFileString(t, path); strings.Contains(after, "acme/other") {
		t.Errorf("the rotation wrote a repository:\n%s", after)
	}
}

// TestSettingsWritesTheAccountChoiceKeys is D873's three keys on the generic
// write path (spec §11.1): each resolves, each is the local config's alone, a
// layer or a value a key refuses leaves the file byte-identical, and turning
// `claude_account_auto` on is the account pick D3425 hands a coding agent's
// session (AG3) — it names an account this config already declares and no
// budget moves, so a session writes it and no terminal is asked anything
// (D846, D875, D1552, D1555).
func TestSettingsWritesTheAccountChoiceKeys(t *testing.T) {
	_, localPath := settingsWriteHomeWith(t, "\nclaude_accounts:\n  team-b:\n    allow_data_to: [acme/app]\n")
	before := readFileString(t, localPath)

	// The two scalars and the per-stage key all resolve: a write at
	// --layer local lands, and the read prints each row.
	for _, kv := range [][2]string{
		{"default_claude_account", "team-b"},
		{"stages.review.claude_account", "team-b"},
	} {
		if _, _, err := execute(t, "settings", "set", kv[0], kv[1], "--layer", "local"); err != nil {
			t.Fatalf("settings set %s: %v", kv[0], err)
		}
	}
	for _, key := range []string{"default_claude_account", "stages.*.claude_account", "claude_account_auto"} {
		out, _, err := execute(t, "settings", "get", key)
		if err != nil {
			t.Errorf("settings get %s: %v", key, err)
			continue
		}
		if !strings.Contains(out, key) {
			t.Errorf("settings get %s does not print its own row:\n%s", key, out)
		}
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, localPath)))
	if err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	}
	if lc.DefaultClaudeAccount != "team-b" {
		t.Errorf("default_claude_account = %q, want team-b", lc.DefaultClaudeAccount)
	}
	if got := lc.ClaudeAccountStages["review"].ClaudeAccount; got != "team-b" {
		t.Errorf("stages.review.claude_account = %q, want team-b", got)
	}

	// The local config is the only document that may name an account, so a
	// write at any other layer is refused before the file is read.
	written := readFileString(t, localPath)
	for _, tc := range []struct{ key, value, layer string }{
		{"default_claude_account", "team-b", "repo"},
		{"stages.review.claude_account", "team-b", "project"},
		{"claude_account_auto", "true", "repo"},
	} {
		_, _, err := execute(t, "settings", "set", tc.key, tc.value, "--layer", tc.layer)
		if err == nil {
			t.Fatalf("settings set %s --layer %s: local config is not the only document that may name an account", tc.key, tc.layer)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("%s at --layer %s: exit %d, want a user error: %v", tc.key, tc.layer, ExitCode(err), err)
		}
		if !strings.Contains(err.Error(), "local") {
			t.Errorf("%s at --layer %s: the refusal does not name the layer it may be set in: %v", tc.key, tc.layer, err)
		}
	}
	if readFileString(t, localPath) != written {
		t.Error("a write at the wrong layer changed the local config")
	}

	// A value the key cannot hold is refused by the local config's own loader,
	// before the write: a name a profile may reference is what these keys take.
	for _, tc := range []struct{ key, value string }{
		{"default_claude_account", "Team-B"},
		{"stages.review.claude_account", "bitbucket-token"},
	} {
		_, _, err := execute(t, "settings", "set", tc.key, tc.value, "--layer", "local")
		if err == nil {
			t.Fatalf("settings set %s %q was accepted", tc.key, tc.value)
		}
		if !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: the refusal does not name the key it refused: %v", tc.key, err)
		}
	}
	if readFileString(t, localPath) != written {
		t.Error("a refused value changed the local config")
	}

	// Off is the default and the ordinary write; on decides which account the
	// project spends without a person choosing each time, which is the pick
	// D3425 hands a coding agent's session (AG3): the write lands there, and
	// no terminal is asked anything for it (D1552, D1555).
	agentSession(t)
	if _, _, err := execute(t, "settings", "set", "claude_account_auto", "true", "--layer", "local"); err != nil {
		t.Fatalf("a coding agent's session was refused turning claude_account_auto on: %v", err)
	}
	if lc, err := localcfg.Parse([]byte(readFileString(t, localPath))); err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	} else if !lc.ClaudeAccountAuto {
		t.Error("claude_account_auto was not written true in an agent session")
	}
	noAgentSession(t)
	noTerminal(t)
	if _, _, err := execute(t, "settings", "set", "claude_account_auto", "false", "--layer", "local"); err != nil {
		t.Fatalf("settings set claude_account_auto false: %v", err)
	}
	if lc, err := localcfg.Parse([]byte(readFileString(t, localPath))); err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	} else if lc.ClaudeAccountAuto {
		t.Error("claude_account_auto was written true by a write that asked for false")
	}
	if readFileString(t, localPath) == before {
		t.Error("no write reached the local config at all")
	}
}

// TestSettingsRefusesAPerStageAccountTheProjectDoesNotAllow is D873's
// per-stage override held to the floor every rung of the chain stands on: an
// account a run may use is one this file's claude_accounts defines, so a
// per-stage key naming anything else is refused — before any write, with the
// file byte-identical and no backup taken. A key accepted here would name an
// account no run can use, and the stage would silently keep the account the
// key was meant to replace.
func TestSettingsRefusesAPerStageAccountTheProjectDoesNotAllow(t *testing.T) {
	_, localPath := settingsWriteHomeWith(t, "\nclaude_accounts:\n  team-b:\n    allow_data_to: [acme/app]\n")
	before := readFileString(t, localPath)

	for _, tc := range []struct{ key, value string }{
		{"stages.review.claude_account", "team-z"},
		{"default_claude_account", "team-z"},
	} {
		_, _, err := execute(t, "settings", "set", tc.key, tc.value, "--layer", "local")
		if err == nil {
			t.Fatalf("settings set %s %s was accepted, and no run can use that account", tc.key, tc.value)
		}
		if ExitCode(err) != ExitUserError {
			t.Errorf("%s: exit %d, want a user error: %v", tc.key, ExitCode(err), err)
		}
		for _, want := range []string{tc.key, "is not defined here"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal does not say %q: %v", tc.key, want, err)
			}
		}
	}
	if after := readFileString(t, localPath); after != before {
		t.Errorf("a refused account choice wrote the file:\n%s", after)
	}
	backups, err := filepath.Glob(localPath + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 0 {
		t.Errorf("a refused account choice backed the file up: %v", backups)
	}

	// The same key with an account the file does define is written, so the
	// refusal above is the account's and not the key's.
	if _, _, err := execute(t, "settings", "set", "stages.review.claude_account", "team-b", "--layer", "local"); err != nil {
		t.Fatalf("settings set stages.review.claude_account team-b: %v", err)
	}
	if readFileString(t, localPath) == before {
		t.Error("a per-stage override naming a defined account was not written")
	}
}

// TestAccountsAddPrintsNoValueShape: the command carries no flag that could
// hold a token — in any spelling — and no --json, and the value it reads at the
// hidden prompt and stores project-wide reaches neither stream. The machine-
// readable surface stays fugaro accounts ls --json (spec §2.1, §2.6).
//
// The secret the command stores is named and the value is not, which is the
// half the confirmation of the converge owes the person reading it: A1's own
// command stored nothing, so it forbade the secret's name outright, and the
// secret is this command's own since A2 (spec §2.6: the block says which secret
// gets a new version). What may never be printed is the value, in any spelling.
func TestAccountsAddPrintsNoValueShape(t *testing.T) {
	accountsAddFixture(t, accountsAddLocal)
	ownerAtTheTerminal(t)
	root := NewRootCmd()
	cmd, _, err := root.Find([]string{"accounts", "add", "--shared"})
	if err != nil {
		t.Fatalf("accounts add: %v", err)
	}
	for _, banned := range []string{"json", "token", "secret", "value", "token-value", "token-stdin"} {
		if cmd.Flags().Lookup(banned) != nil {
			t.Errorf("--%s is registered: this command takes no value and has no --json (spec §2.1)", banned)
		}
	}

	out, errOut, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-a")
	if err != nil {
		t.Fatalf("accounts add: %v", err)
	}
	printed := out + errOut
	for _, forbidden := range []string{addToken(), "sk-ant"} {
		if strings.Contains(printed, forbidden) {
			t.Errorf("the output carries %q, and the value this command stores is never printed:\n%s", forbidden, printed)
		}
	}
	if secret := config.ClaudeAccountSecret("team-a"); !strings.Contains(out, secret) {
		t.Errorf("the command stores a secret project-wide and never names it, so the person who confirmed it cannot see where it went (want %s):\n%s", secret, out)
	}
}

// TestSettingsAcceptsAStageAccountAliasTheConfigDeclares: a stage key may hold
// an alias (docs/account-aliases), and the allow-list is asked about the
// account the alias resolves to, never about the alias.
func TestSettingsAcceptsAStageAccountAliasTheConfigDeclares(t *testing.T) {
	_, localPath := settingsWriteHomeWith(t, "\nclaude_accounts:\n  team-b:\n    allow_data_to: [acme/app]\nclaude_account_aliases:\n  chk: team-b\n  dflt: default\n")
	if _, _, err := execute(t, "settings", "set", "stages.review.claude_account", "chk", "--layer", "local"); err != nil {
		t.Fatalf("an alias the file declares was refused: %v", err)
	}
	if !strings.Contains(readFileString(t, localPath), "claude_account: chk") {
		t.Errorf("the alias was not written as given:\n%s", readFileString(t, localPath))
	}
	if _, _, err := execute(t, "settings", "set", "stages.review.claude_account", "dflt", "--layer", "local"); err != nil {
		t.Fatalf("an alias of default was refused: %v", err)
	}
	if _, _, err := execute(t, "settings", "set", "stages.review.claude_account", "nope", "--layer", "local"); err == nil {
		t.Error("an undeclared name was accepted")
	}
}

// accountsAddUntypedWritesClaudeOAuth asserts the file at path holds what
// `--type claude-oauth` writes for name: the credential and the pool of one.
func accountsAddUntypedWritesClaudeOAuth(t *testing.T, path, name string) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	}
	if c, ok := config.CredentialNamed(lc.Credentials, name); !ok || c.Type != config.CredentialTypeClaudeOAuth {
		t.Errorf("credentials.%s is not claude-oauth: %+v", name, lc.Credentials)
	}
	if pool, ok := accountsPoolOf(lc, name); !ok || !slices.Equal(pool.Members, []string{name}) {
		t.Errorf("pools.%s is not the pool of one: %+v", name, lc.Pools)
	}
	return lc
}

// TestAccountsAddUntypedIsClaudeOAuth: no --type and no credential of the name
// is a claude-oauth add (D4468).
func TestAccountsAddUntypedIsClaudeOAuth(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocal)
	ownerAtTheTerminal(t)
	if out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-a"); err != nil {
		t.Fatalf("accounts add: %v\n%s", err, out)
	}
	accountsAddUntypedWritesClaudeOAuth(t, path, "team-a")
}

// TestAccountsAddUntypedRerunWritesThePool: an account a release behind
// declared with no credential gets the credential and its pool on an untyped
// re-run, though it is a rotation.
func TestAccountsAddUntypedRerunWritesThePool(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocal)
	ownerAtTheTerminal(t)
	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "legacy")
	if err != nil {
		t.Fatalf("accounts add: %v\n%s", err, out)
	}
	if !strings.Contains(out, "(a rotation") {
		t.Errorf("the re-run is not named a rotation:\n%s", out)
	}
	accountsAddUntypedWritesClaudeOAuth(t, path, "legacy")
}

// TestAccountsAddUntypedKeepsAnExistingType: a name the config already holds
// as a credential keeps its type, and a rotation writes no pool.
func TestAccountsAddUntypedKeepsAnExistingType(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocal+"\ncredentials:\n  - name: legacy\n    type: claude-oauth\n")
	ownerAtTheTerminal(t)
	if out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "legacy"); err != nil {
		t.Fatalf("accounts add: %v\n%s", err, out)
	}
	lc, err := localcfg.Parse([]byte(readFileString(t, path)))
	if err != nil {
		t.Fatalf("the edited file does not read back: %v", err)
	}
	if _, ok := accountsPoolOf(lc, "legacy"); ok {
		t.Errorf("a rotation of a typed account wrote a pool: %+v", lc.Pools)
	}
}

// TestAccountsAddUntypedOnARoutingProjectIsServed: on a project with a routing
// table, the untyped add leaves a token the table's checks serve: no lone
// subscription token.
func TestAccountsAddUntypedOnARoutingProjectIsServed(t *testing.T) {
	path := accountsAddFixture(t, accountsAddLocalTwoRepos+"\nmodel_routing:\n  - match: vendor/model-x\n    chain:\n      - {kind: vertex}\n")
	ownerAtTheTerminal(t)
	if out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-a"); err != nil {
		t.Fatalf("accounts add: %v\n%s", err, out)
	}
	lc := accountsAddUntypedWritesClaudeOAuth(t, path, "team-a")
	problems, _ := routing.Problems(routingCheckInput(lc, lc.ModelRouting))
	for _, p := range problems {
		if p.Code == routing.CodeLoneSubscription {
			t.Errorf("the table refuses the token: %s", p.Message)
		}
	}
}

// Before update has retired the block, adding an old alias name would move
// every key that means its target (#7194).
func TestAccountsAddRefusesARetiredAlias(t *testing.T) {
	_, localPath := settingsWriteHomeWith(t, "\nclaude_accounts:\n  team-b: {}\nclaude_account_aliases:\n  chk: team-b\n")
	before := readFileString(t, localPath)
	_, _, err := execute(t, "accounts", "add", "--shared", "chk")
	if err == nil || !strings.Contains(err.Error(), "fugaro update") {
		t.Fatalf("err = %v, want the refusal naming fugaro update", err)
	}
	if readFileString(t, localPath) != before {
		t.Error("the refusal wrote the config")
	}
}
