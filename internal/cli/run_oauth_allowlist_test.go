package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestRunTokenOutsideACheckoutRefusesDisallowedName is review finding #2:
// claudeAccountAllowed used to skip the allow-list check entirely when no
// local checkout was available to read agent.auth from, so
// `fugaro run --repo X --token N` run outside any checkout (the common case
// for a bot or CI launcher, which has no reason to have X checked out) was
// checked for shape only, never membership in
// config.AllowedClaudeAccounts. Fixed: the allow-list is always checked for
// a non-default name, checkout or none. Refused before any network call
// (no execution started).
func TestRunTokenOutsideACheckoutRefusesDisallowedName(t *testing.T) {
	f := newCloudFixture(t) // acme/app, no local checkout anywhere in this test
	_, _, err := execute(t, "run", "--repo", "acme/app", "--token", "evil-name", "A task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "evil-name") || !strings.Contains(err.Error(), "claude_accounts") ||
		!strings.Contains(err.Error(), "local config") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none (no network call)", n)
	}
}

// TestRunTokenRefusedWhenTheRefIsReadable: a launch that could read the
// repository's document at its ref is routed by the routing table, so naming
// an account with --token is refused outright — the name is not the thing
// that picks the run's credential any more (R1, D3762). This used to be the
// rule for an `agent.auth: oauth` file alone; the launch reads no auth now, so
// every readable ref is judged the same way, and a name the local config does
// allow for this repository is refused all the same.
func TestRunTokenRefusedWhenTheRefIsReadable(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, claudeAccountsConfig) // allows acme-personal for acme/other
	testutil.IsolateGit(t)
	f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	body := "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\n" +
		"workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	testutil.WriteFiles(t, dir, map[string]string{
		"fugaro.yaml": publishFilePins(t, f, body), "build.sh": "true\n", "test.sh": "true\n",
	})
	commitRef(t, dir, "main")
	commitCheckoutRefs(t, dir)
	t.Chdir(dir)
	_, _, err := execute(t, "run", "--ref", "main", "--run-id", "20261012-100000-b3b3", "--token", "acme-personal", "A task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "acme-personal") || !strings.Contains(err.Error(), "the routing table picks it") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestFollowUpOutsideACheckoutRefusesDisallowedInheritedAccount is review
// finding #2's follow-up half: a follow-up's inherited account name comes
// from the previous run's own task.json, bucket data a launcher can write
// directly — forged, or simply naming an account claude_accounts no longer
// (or never did) allow for this repository. With no local checkout present
// (so there is no agent.auth to read either), the allow-list must still
// refuse it, not wave it through as "unknown, so unchecked".
func TestFollowUpOutsideACheckoutRefusesDisallowedInheritedAccount(t *testing.T) {
	f := newCloudFixture(t) // acme/app, no local checkout anywhere, no claude_accounts configured
	root := firstRunSpec(rootID)
	root.OAuthToken = "acme-personal"
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-time.Hour)
	writeRecord(t, f, rootID, rec)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "more work")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "acme-personal") || !strings.Contains(err.Error(), "claude_accounts") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}
