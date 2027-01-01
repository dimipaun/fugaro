package cli

//fugaro:labels update

import (
	"context"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// This file is A1: the credentials copy's Claude-account half
// (update_keys_accounts.go, D4150). The account half is a source of its own
// (copyAccountSources), so these tests put accounts in front of the machinery
// the model-key tests put pairs in front of — the same rig, the same fakes, the
// same one-document write — and pin what a token that is only in its container
// does when the owner's update runs.
//
// The rule the whole half keeps is copy if absent: an entry the bundle already
// holds is a person's `fugaro creds set` or an earlier update's write, and it is
// never replaced, which is why no marker is needed to tell the two apart (F1).

// withCopyAccountSources puts accounts in front of the machinery, in place of
// the installation's own enumeration (copyAccountSources, which the
// config-driven tests drive for real), and restores it when the test ends: the
// seam is a package variable and the tests of this package share it.
func withCopyAccountSources(t *testing.T, accounts ...accountCopy) {
	t.Helper()
	real := copyAccountSources
	copyAccountSources = func(*localcfg.Config) []accountCopy { return accounts }
	t.Cleanup(func() { copyAccountSources = real })
}

// accountCopyFor is the account a test puts in front of the machinery, spelled
// the way copyAccountSources spells it: the name, config.ClaudeAccountSecret's
// entry for it, and the PROJECT-WIDE container that entry's token lives in (R1).
func accountCopyFor(t *testing.T, name string) accountCopy {
	t.Helper()
	entry := config.ClaudeAccountSecret(name)
	return accountCopy{account: name, entry: entry, container: gcp.ProjectSecretID(initProjectName, entry)}
}

// bundleScalar is the value the bundle's newest version holds under a plain
// scalar entry, and whether it holds one: the raw read the copy's own decision
// makes, told apart from a mapping so a test can say an account's entry is a
// token and not a provider key.
func bundleScalar(t *testing.T, sm *gcpfake.Secrets, bundle, key string) (string, bool) {
	t.Helper()
	raw := sm.Latest(bundle)
	if raw == nil {
		t.Fatalf("the bundle %s holds no version", bundle)
	}
	_, root, err := bundleNodes(raw)
	if err != nil {
		t.Fatalf("the document this run left does not parse: %v\n%s", err, raw)
	}
	return bundleDocEntryValue(root, key)
}

// accountEntryNode is the entry node the bundle's newest version holds under
// key, and whether it holds one. A bundle with no version at all holds no entry,
// which is the state a write that landed nothing leaves.
func accountEntryNode(t *testing.T, sm *gcpfake.Secrets, bundle, key string) (*yaml.Node, bool) {
	t.Helper()
	raw := sm.Latest(bundle)
	if raw == nil {
		return nil, false
	}
	_, root, err := bundleNodes(raw)
	if err != nil {
		t.Fatalf("the document this run left does not parse: %v\n%s", err, raw)
	}
	return bundleEntryNode(root, key)
}

// TestCopyAccountTokenAbsentIsCopied: an account whose token is only in its
// project-wide container is what the owner's update is for (the issue's own
// state), so the copy adds it to the bundle — under the account's own name, as
// the plain scalar a token is, with no marker and in the same one-version write
// as the model keys.
func TestCopyAccountTokenAbsentIsCopied(t *testing.T) {
	value := credsValue(t, "acct-copied")
	h := newCopyRig(t, nil, credsValue(t, "acct-key"))
	withCopySources(t)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(value))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the copy of an account token the bundle lacks failed: %v", err)
	}
	assertNoValue(t, out, value)
	if !oc.Changed {
		t.Errorf("the copy added an account's token and reports no change: %+v", oc)
	}
	if n := h.adds(); n != 1 {
		t.Errorf("the copy added %d version(s) of the bundle, want one: the whole document is one version (F11)", n)
	}
	if got, ok := bundleScalar(t, h.sm, h.bundle, ac.entry); !ok || got != value {
		t.Errorf("the bundle holds %q under %s (found=%v), want the container's token: the account's runs are served nothing without it", got, ac.entry, ok)
	}
	node, ok := accountEntryNode(t, h.sm, h.bundle, ac.entry)
	if !ok || node.Kind != yaml.ScalarNode {
		t.Errorf("the entry %s is not the plain scalar a token is (found=%v, kind=%v): a marker is what a copy that FOLLOWS a container needs, and this half only ever writes an absent entry (F1)", ac.entry, ok, node)
	}
	if got := h.readCount(ac.container); got != 1 {
		t.Errorf("the copy read the account's container %d time(s), want once", got)
	}
	if len(h.s.e.r.res.Warnings) != 0 {
		t.Errorf("the copy warned about an account it copied: %v", h.s.e.r.res.Warnings)
	}
}

// TestCopyAccountTokenBundleWins: an entry the bundle already holds is never
// replaced (D4150). A token only in the container is not copied over one the
// bundle holds, and the container is not even read — a copy that read it would
// be deciding with a value it may not write.
func TestCopyAccountTokenBundleWins(t *testing.T) {
	held := credsValue(t, "acct-held")
	value := credsValue(t, "acct-container")
	ac := accountCopyFor(t, "team-a")
	h := newCopyRig(t, []byte(ac.entry+": "+held+"\n"), credsValue(t, "acct-key"))
	withCopySources(t)
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(value))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the copy over a bundle that already holds the account's entry failed: %v", err)
	}
	assertNoValue(t, out, value)
	if oc.Changed {
		t.Errorf("the copy replaced an entry it did not write and reports a change: %+v", oc)
	}
	if n := h.adds(); n != 0 {
		t.Errorf("the copy added %d version(s) of the bundle over an entry the bundle already holds, want none (D4150)", n)
	}
	if got, ok := bundleScalar(t, h.sm, h.bundle, ac.entry); !ok || got != held {
		t.Errorf("the entry holds %q (found=%v), want the value the bundle already had: an entry the copy did not write is never overwritten", got, ok)
	}
	if got := h.readCount(ac.container); got != 0 {
		t.Errorf("the copy read the account's container %d time(s) for an entry the bundle already holds: the bundle's own entry decides first", got)
	}
	if !strings.Contains(oc.Detail, "account token") {
		t.Errorf("the line does not count the account the copy found already in the bundle: %q", oc.Detail)
	}
}

// TestCopyAccountTokenOneDocumentWrite: the account rows go into the same
// document write as the model keys (F11) — one version holding both — because a
// version holding the keys and not the tokens is the half-applied move the
// one-version rule exists to prevent.
func TestCopyAccountTokenOneDocumentWrite(t *testing.T) {
	keyValue := credsValue(t, "onedoc-key")
	accountValue := credsValue(t, "onedoc-account")
	h := newCopyRig(t, nil, keyValue)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(accountValue))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the copy of a key and an account token failed: %v", err)
	}
	assertNoValue(t, out, keyValue, accountValue)
	if !oc.Changed {
		t.Errorf("the copy wrote two entries and reports no change: %+v", oc)
	}
	if n := h.adds(); n != 1 {
		t.Errorf("the copy added %d version(s) of the bundle, want one: the account rows and the key rows are one document write (F11)", n)
	}
	if _, ok := accountEntryNode(t, h.sm, h.bundle, h.pair.entry); !ok {
		t.Errorf("the bundle holds no entry %s after the write: the key rows and the account rows must land together", h.pair.entry)
	}
	if got, ok := bundleScalar(t, h.sm, h.bundle, ac.entry); !ok || got != accountValue {
		t.Errorf("the bundle holds %q under %s (found=%v), want the account's token: one version holds both halves", got, ac.entry, ok)
	}
}

// TestCopyAccountTokenNoKeysStillCopies: an installation with an account and no
// repository key has something to copy, and the old early return over an empty
// pair list dropped it (F11). The stage is a write, not a skip, and the account
// token is what it writes.
func TestCopyAccountTokenNoKeysStillCopies(t *testing.T) {
	value := credsValue(t, "nokeys-account")
	h := newCopyRig(t, nil, credsValue(t, "nokeys-key"))
	withCopySources(t)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(value))

	status, err := h.check(t)
	if err != nil {
		t.Fatalf("the copy of an installation with only an account token failed: %v", err)
	}
	if status.State != initflow.Todo {
		t.Errorf("the copy answers %v for an installation whose only credential is an account token, want a write: the account half is what the pair list's empty early return dropped (F11): %s", status.State, status.Detail)
	}

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the copy of an installation with only an account token failed: %v", err)
	}
	assertNoValue(t, out, value)
	if !oc.Changed {
		t.Errorf("the copy wrote an account's token and reports no change: %+v", oc)
	}
	if n := h.adds(); n != 1 {
		t.Errorf("the copy added %d version(s) of the bundle, want one", n)
	}
	if got, ok := bundleScalar(t, h.sm, h.bundle, ac.entry); !ok || got != value {
		t.Errorf("the bundle holds %q under %s (found=%v), want the container's token", got, ac.entry, ok)
	}
}

// TestCopyAccountTokenDefaultOnlyWhenRunsOnIt: the default account is enumerated
// only where the installation's runs use it (R1). An installation whose
// default_claude_account names a real account holds the bare claude-oauth-token
// nowhere, so the copy leaves it alone even when its container holds a token —
// while the account it does run on is copied. The contrast half runs the same
// installation with no default_claude_account, where the default account IS
// enumerated.
func TestCopyAccountTokenDefaultOnlyWhenRunsOnIt(t *testing.T) {
	team := accountCopyFor(t, "team-a")
	def := accountCopyFor(t, config.DefaultClaudeAccount)
	teamValue := credsValue(t, "team-token")
	defValue := credsValue(t, "default-token")
	blocks := "claude_accounts:\n  team-a: { allow_data_to: [\"acme/app\"] }\n"

	named := newEnumRigWith(t, projectProvidersYAML, blocks+"default_claude_account: team-a\n", nil)
	named.sm.Seed(team.container, nil, []byte(teamValue))
	named.sm.Seed(def.container, nil, []byte(defValue))
	if _, _, err := named.apply(t); err != nil {
		t.Fatalf("the copy of an installation running on a named account failed: %v", err)
	}
	if got, ok := bundleScalar(t, named.sm, named.bundle, team.entry); !ok || got != teamValue {
		t.Errorf("the bundle holds %q under %s (found=%v), want the token of the account this installation runs on", got, team.entry, ok)
	}
	if _, ok := bundleScalar(t, named.sm, named.bundle, def.entry); ok {
		t.Errorf("the bundle holds an entry under %s, and no run of this installation holds the default account: a token no run is served is not copied (R1)", def.entry)
	}
	if got := named.readCount(def.container); got != 0 {
		t.Errorf("the copy read the default account's container %d time(s), want none: it is not an account this installation runs on (R1)", got)
	}

	unnamed := newEnumRigWith(t, projectProvidersYAML, blocks, nil)
	unnamed.sm.Seed(team.container, nil, []byte(teamValue))
	unnamed.sm.Seed(def.container, nil, []byte(defValue))
	if _, _, err := unnamed.apply(t); err != nil {
		t.Fatalf("the copy of an installation running on the default account failed: %v", err)
	}
	if got, ok := bundleScalar(t, unnamed.sm, unnamed.bundle, def.entry); !ok || got != defValue {
		t.Errorf("the bundle holds %q under %s (found=%v), want the default account's token: this installation's runs hold it", got, def.entry, ok)
	}
}

// TestCopyAccountTokenDisabledLatestIsAbsent: a container whose latest version
// is disabled reads as an absence (F12) — Secret Manager refuses the bytes with
// a 400, and a value somebody disabled deliberately is not one the copy may
// resurrect. Nothing is written, the account is named in one warning, and the
// log carries the whole command that fixes it (R4).
func TestCopyAccountTokenDisabledLatestIsAbsent(t *testing.T) {
	value := credsValue(t, "disabled-account")
	h := newCopyRig(t, nil, credsValue(t, "disabled-key"))
	withCopySources(t)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(value))
	h.sm.DisableVersions(ac.container)

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("a disabled account container failed the copy: %v", err)
	}
	assertNoValue(t, out, value)
	if oc.Changed {
		t.Errorf("the copy reports a change over a container whose latest version is disabled: %+v", oc)
	}
	if n := h.adds(); n != 0 {
		t.Errorf("the copy added %d version(s) of the bundle over a disabled container, want none (F12)", n)
	}
	if _, ok := accountEntryNode(t, h.sm, h.bundle, ac.entry); ok {
		t.Errorf("the bundle holds an entry under %s though the container's latest version is disabled", ac.entry)
	}
	warned := strings.Join(h.s.e.r.res.Warnings, "\n")
	for _, want := range []string{ac.account, "has no stored token", "accounts add team-a --shared"} {
		if !strings.Contains(warned, want) {
			t.Errorf("the warning does not say %q: %s", want, warned)
		}
	}
	// The read names the container the token lives in and the write names the
	// entry: gcloud reads Secret Manager, which knows the derived ID and not
	// the logical entry, so a line naming the entry fails with "secret not
	// found" (R4). It names the installation's project too: gcloud reads the
	// container out of the caller's default project otherwise, which is another
	// project's store on a machine that works in one.
	wantFix := "gcloud secrets versions access latest --secret " + ac.container +
		" --project " + h.s.e.lc.GCPProject + " | fugaro creds set " + ac.entry
	if !strings.Contains(warned, wantFix) {
		t.Errorf("the run's log carries no %q line, which is the whole of what a person does about the account:\n%s", wantFix, warned)
	}
}

// A missing default token is no step once a named account is declared: that
// account's own token is the one asked for.
func TestCopyAccountsLeaveOutAnUnneededDefault(t *testing.T) {
	for _, declared := range []bool{false, true} {
		h := newCopyRig(t, copyBundleSeed(t), credsValue(t, "checked"))
		withCopySources(t)
		if declared {
			h.s.e.lc.ClaudeAccounts = map[string]config.ClaudeAccount{"team-a": {}}
		}
		if _, _, err := h.apply(t); err != nil {
			t.Fatal(err)
		}
		warned := strings.Join(h.s.e.r.res.Warnings, "\n")
		if strings.Contains(warned, "creds set claude-oauth-token`") == declared ||
			strings.Contains(warned, "accounts add team-a --shared`") != declared {
			t.Errorf("declared %v: the apply warns:\n%s", declared, warned)
		}
	}
}

// TestCopyAccountTokenAbsentIsCheckedNotDone: an installation with nothing to
// write is idle, and Done is the loop's reason never to call Apply — which is
// where an account the run found no token for is named. The check therefore
// answers a write-to-be, and Apply prints the one warning and then reports no
// changes (D4150, R4). An account whose container holds no version at all is
// the state the owner's own installation is in before they store the token.
func TestCopyAccountTokenAbsentIsCheckedNotDone(t *testing.T) {
	h := newCopyRig(t, copyBundleSeed(t), credsValue(t, "checked"))
	withCopySources(t)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)

	status, err := h.check(t)
	if err != nil {
		t.Fatalf("the check of an installation whose only gap is an account failed: %v", err)
	}
	if status.State != initflow.Todo {
		t.Errorf("the check answers %v for an account no container holds a token for, want a write-to-be: Done is why the loop never calls Apply, and the warning is printed there (R4): %s", status.State, status.Detail)
	}

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the apply of an installation whose only gap is an account failed: %v", err)
	}
	if oc.Changed {
		t.Errorf("the apply reports a change over an account whose container holds no version: %+v", oc)
	}
	if !strings.HasPrefix(oc.Detail, "No changes: ") {
		t.Errorf("the apply does not report no changes over a container that holds none: %q", oc.Detail)
	}
	if n := h.adds(); n != 0 {
		t.Errorf("the apply added %d version(s) of the bundle, want none: nothing was copied", n)
	}
	warned := strings.Join(h.s.e.r.res.Warnings, "\n")
	for _, want := range []string{ac.account, "has no stored token", "accounts add team-a --shared"} {
		if !strings.Contains(warned, want) {
			t.Errorf("the apply does not say %q about the account it found nothing to copy for, which is the whole of what this run owes it (R4): %s", want, warned)
		}
	}
	if !strings.Contains(out, ac.account) {
		t.Errorf("the owner's own update printed nothing about the account it found no token for, and that warning is the whole of what they are told (R4): %q", out)
	}
}

// TestCopyAccountTokenHeldIsDone is the other side of that boundary: an account
// the bundle already holds an entry for leaves this run nothing to say about it,
// so the check answers Done, the run stops there, and the container is not even
// read.
func TestCopyAccountTokenHeldIsDone(t *testing.T) {
	held := credsValue(t, "held-done")
	ac := accountCopyFor(t, "team-a")
	h := newCopyRig(t, []byte(ac.entry+": "+held+"\n"), credsValue(t, "held-key"))
	withCopySources(t)
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(credsValue(t, "held-container")))

	status, err := h.check(t)
	if err != nil {
		t.Fatalf("the check of an installation whose account entry the bundle holds failed: %v", err)
	}
	if status.State != initflow.Done {
		t.Errorf("the check answers %v for an account the bundle already holds, want done: there is nothing this run could say about it: %s", status.State, status.Detail)
	}
	if !strings.Contains(status.Detail, "account token") {
		t.Errorf("the line does not count the account the check found already in the bundle: %q", status.Detail)
	}
	if got := h.readCount(ac.container); got != 0 {
		t.Errorf("the check read the account's container %d time(s), want none: the bundle's own entry decides first", got)
	}
}

// TestCopyAccountTokenAgentSessionOneLine: a coding agent's session cannot see
// the bundle (F11), so the copy says the one thing it knows about the accounts —
// one line, never a per-account list (R6) — and reads nothing.
func TestCopyAccountTokenAgentSessionOneLine(t *testing.T) {
	value := credsValue(t, "session-account")
	h := newCopyRig(t, copyBundleSeed(t), value)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(value))
	noTerminal(t)
	t.Setenv(agentMarkers[0], "1")

	status, err := h.check(t)
	if err != nil {
		t.Fatalf("a coding agent's session got a failure rather than a skip: %v", err)
	}
	if status.State != initflow.Skipped {
		t.Errorf("the copy answers %v in a coding agent's session, want a skip", status.State)
	}
	if !strings.Contains(status.Detail, copyAccountsNotChecked) {
		t.Errorf("the skip does not say %q, and that line is the whole of what a session is told about the accounts (R6): %s", copyAccountsNotChecked, status.Detail)
	}
	if strings.Contains(status.Detail, "\n") {
		t.Errorf("the account line is not one line: %q", status.Detail)
	}
	if got := h.sm.Accessed(); len(got) != 0 {
		t.Errorf("the copy read %v in a coding agent's session: no read of the bundle or of a container happens there (R2, R6)", got)
	}
}

// TestCopyAccountTokenNotOwnerOneLine: a person who may write versions of the
// bundle's container but not set its IAM policy is no project owner, and only a
// project owner copies (D3006). The skip adds the one account line (R6) — never a
// per-account list, which this run could not produce without reading the bundle
// it may not write — and reads nothing.
func TestCopyAccountTokenNotOwnerOneLine(t *testing.T) {
	h := newCopyRig(t, copyBundleSeed(t), credsValue(t, "notowner-key"))
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(credsValue(t, "notowner-token")))
	h.sm.SetHeldPermissions(h.bundle)

	status, err := h.check(t)
	if err != nil {
		t.Fatalf("a person who is no project owner got a failure rather than a skip: %v", err)
	}
	if status.State != initflow.Skipped {
		t.Errorf("the copy answers %v for a person who may not write the bundle's IAM policy, want a skip", status.State)
	}
	if !strings.Contains(status.Detail, copyAccountsNotChecked) {
		t.Errorf("the skip does not say %q, and that one line is the whole of what a non-owner's update is told about the accounts (R6): %s", copyAccountsNotChecked, status.Detail)
	}
	if strings.Contains(status.Detail, "\n") {
		t.Errorf("the account line is not one line: %q", status.Detail)
	}
	if got := h.sm.Accessed(); len(got) != 0 {
		t.Errorf("the copy read %v for a person who is no project owner: the probe stands ahead of every value read (D3006)", got)
	}
}

// TestCopyAccountTokenRepoScopedNeverCopied: a repository-scoped
// claude-oauth-token is never copied (R1). The account's entry is shared by
// design, so a copy that read a repository's own container would widen that
// repository's token to every repository the account serves. The project-wide
// container is the only home read, and it is the one whose value lands — even
// when a repository's own container holds a different one.
func TestCopyAccountTokenRepoScopedNeverCopied(t *testing.T) {
	projectValue := credsValue(t, "acct-project")
	repoValue := credsValue(t, "acct-repo")
	h := newCopyRig(t, nil, credsValue(t, "repo-scoped-key"))
	withCopySources(t)
	ac := accountCopyFor(t, "team-a")
	withCopyAccountSources(t, ac)
	h.sm.Seed(ac.container, nil, []byte(projectValue))
	repoScoped := copyRepoContainerID(mustSlug("github", "acme/app"), ac.entry)
	h.sm.Seed(repoScoped, nil, []byte(repoValue))

	oc, out, err := h.apply(t)
	if err != nil {
		t.Fatalf("the copy over a repository-scoped account container failed: %v", err)
	}
	assertNoValue(t, out, projectValue, repoValue)
	if !oc.Changed {
		t.Errorf("the copy added an account's token and reports no change: %+v", oc)
	}
	if got := h.readCount(repoScoped); got != 0 {
		t.Errorf("the copy read the repository-scoped container %s %d time(s), want none: a repository-scoped claude-oauth-token is never copied (R1)", repoScoped, got)
	}
	if got, ok := bundleScalar(t, h.sm, h.bundle, ac.entry); !ok || got != projectValue {
		t.Errorf("the bundle holds %q under %s (found=%v), want the project-wide container's token: a repository-scoped token would widen one repository's token to every repository the account serves (R1)", got, ac.entry, ok)
	}
}

// TestCopySourcesExcludesAccounts: the account list is its own source (F3).
// copySources answers provider keys and repository keys only, because
// update_delete_keys.go retires the containers it names — an account's container
// is retired by the path that already exists once the bundle holds its name, and
// putting accounts in copySources would route them through that one.
func TestCopySourcesExcludesAccounts(t *testing.T) {
	h := newEnumRigWith(t, projectProvidersYAML,
		"claude_accounts:\n  team-a: { allow_data_to: [\"acme/app\"] }\n", nil)
	lc := h.s.e.lc

	pairs, err := copySources(context.Background(), lc)
	if err != nil {
		t.Fatal(err)
	}
	accounts := map[string]bool{}
	for _, ac := range copyAccountSources(lc) {
		accounts[ac.entry] = true
	}
	if len(accounts) == 0 {
		t.Fatalf("the fixture's config answers no account at all: this test would pass over an empty list")
	}
	for _, pair := range pairs {
		if accounts[pair.entry] {
			t.Errorf("copySources answers the account entry %s, and that source is also what retires containers (F3): an account's token is copyAccountSources'", pair.entry)
		}
	}
}

// TestCopyAccountTokenSkipsKeyCredential: `accounts add --type anthropic` writes
// the account into claude_accounts too, but its value lives under
// credential-<name>-key, so there is no claude-oauth-token container to read:
// the copy neither warns about one nor, when a stale one exists, adds a second
// entry for the name that the bundle's parser refuses.
func TestCopyAccountTokenSkipsKeyCredential(t *testing.T) {
	blocks := "claude_accounts:\n  bob: { allow_data_to: [\"acme/app\"] }\ncredentials:\n  - { name: bob, type: anthropic }\ndefault_claude_account: bob\n"
	for _, stale := range []bool{false, true} {
		h := newEnumRigWith(t, projectProvidersYAML, blocks, nil)
		bob := accountCopyFor(t, "bob")
		if stale {
			h.sm.Seed(bob.container, nil, []byte(credsValue(t, "stale")))
		}
		if _, _, err := h.apply(t); err != nil {
			t.Fatalf("stale=%v: the copy over a key credential failed: %v", stale, err)
		}
		if got := h.readCount(bob.container); got != 0 {
			t.Errorf("stale=%v: the copy read %s %d time(s), want none", stale, bob.container, got)
		}
		if _, ok := accountEntryNode(t, h.sm, h.bundle, bob.entry); ok {
			t.Errorf("stale=%v: the bundle holds %s beside the credential's own key", stale, bob.entry)
		}
		if len(h.s.e.r.res.Warnings) != 0 {
			t.Errorf("stale=%v: warned about a key credential: %v", stale, h.s.e.r.res.Warnings)
		}
	}
}
