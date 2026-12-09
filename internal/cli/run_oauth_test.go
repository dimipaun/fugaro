package cli

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// release065 is a build record's base_ref at exactly namedTokensSince: a runner
// built from it knows task.Spec.OAuthToken. The two tests that still name it are
// the ones that never reach the seal gate — an unlaunched repeat and a launch
// refused for its account — because every launch that does reach one needs an
// image built from releaseIdentity (AB4, F7: every launch of an installation with a
// database mints, and the seal's image gate judges it).
const release065 = "ghcr.io/dimipaun/fugaro-base:0.6.5"

// otherSlug is acme/other's storage slug, the repository oauthCheckout anchors.
var otherSlug = mustSlug("github", "acme/other")

// oauthCheckout makes the working directory a checkout of acme/other, whose
// fugaro.yaml sets agent.auth: oauth, with extra agent: lines (such as
// oauth_token:), one workflow "svc". It registers svc's plain job (the
// default account's); a test that launches a named variant adds that job
// itself.
func oauthCheckout(t *testing.T, f *cloudFixture, agentLines string) {
	t.Helper()
	testutil.IsolateGit(t)
	f.run.AddJob(gcp.JobName(otherSlug, "svc"), "2", "4Gi")
	// acme/other is the repository these tests launch, and a launch asks the
	// service for its run's ticket and signs nothing itself (LM18): a
	// repository the local config does not record as served cannot be launched.
	addRepoToConfigWorkflow(t, f, "acme/other", "github", "svc")
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	yaml := "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nagent:\n  auth: oauth\n" + agentLines +
		"workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": yaml})
	commitCheckoutRefs(t, dir)
	t.Chdir(dir)
}

// claudeAccountsConfig is a claude_accounts block allowing acme-personal and
// acme-overflow for acme/other, appended to the fixture's local config.
const claudeAccountsConfig = "claude_accounts:\n  acme-personal:\n    allow_data_to: [\"acme/other\"]\n  acme-overflow:\n    allow_data_to: [\"acme/other\"]\n"

func otherSpec(t *testing.T, f *cloudFixture, runID string) *task.Spec {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	spec, err := runstore.Open(b, otherSlug, runID).ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// appClaudeAccountsConfig allows acme-personal and acme-overflow for
// acme/app, the repository firstRunSpec/followUpSpec/prRecord (ls_test.go)
// hardcode.
const appClaudeAccountsConfig = "claude_accounts:\n  acme-personal:\n    allow_data_to: [acme/app]\n  acme-overflow:\n    allow_data_to: [acme/app]\n"

// seedAppFollowUpRoot seeds a first run of acme/app (PR 7) whose resolved
// account is account ("" for the repository's default), ready for a
// follow-up of fuID to continue.
func seedAppFollowUpRoot(t *testing.T, f *cloudFixture, account string) {
	t.Helper()
	root := firstRunSpec(rootID)
	root.OAuthToken = account
	seedSpec(t, f, root, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-time.Hour)
	writeRecord(t, f, rootID, rec)
}

// TestFollowUpTokenOverrideRefusedWhenNotAllowed: an override naming an
// account this repository is not configured to use is refused through the
// identical claudeAccountAllowed gate a first run's --token goes through,
// before any network call.
func TestFollowUpTokenOverrideRefusedWhenNotAllowed(t *testing.T) {
	f := newCloudFixture(t)
	// No claude_accounts configured at all: evil-name is disallowed.
	seedAppFollowUpRoot(t, f, "")
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--token", "evil-name", "more work")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "evil-name") || !strings.Contains(err.Error(), "claude_accounts") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestFollowUpTokenOverrideRefusedWhenTheRefIsReadable: the override goes
// through the same resolver a first run's --token does, and a follow-up whose
// ref this launcher could read is routed by the routing table just the same —
// so the name is refused, not mounted (R1, D3762).
func TestFollowUpTokenOverrideRefusedWhenTheRefIsReadable(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, appClaudeAccountsConfig)
	appCheckout(t)
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	commitRef(t, dir, "main")
	seedAppFollowUpRoot(t, f, "")
	_, _, err = execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--token", "acme-personal", "more work")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "acme-personal") || !strings.Contains(err.Error(), "the routing table picks it") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestFollowUpTokenOverrideRefusedWhenVariantJobMissing: the override never
// falls back to the default job when the new account's variant was never
// deployed (fugaro update --repo not yet re-run) — the same carry-forward
// rule TestRunTokenVariantJobMissingNeverFallsBackToDefault pins for a
// first run, and now the same pre-claim refusal (AS8).
func TestFollowUpTokenOverrideRefusedWhenVariantJobMissing(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, appClaudeAccountsConfig)
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	// No AddJob for "web_acme-personal": it does not exist yet.
	seedAppFollowUpRoot(t, f, "")
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--token", "acme-personal", "more work")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "fugaro update") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none (the default job must never run instead)", n)
	}
}

// TestFollowUpRepeatRunIDUnlaunchedRefusesDifferentToken is the more
// dangerous half of the same bug: a stored-but-never-launched follow-up
// (the probe the review comment gave) repeated with a different --token
// must never actually launch — under the stored (old) account or any
// other — before being refused.
func TestFollowUpRepeatRunIDUnlaunchedRefusesDifferentToken(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, appClaudeAccountsConfig)
	writeBuildRecord(t, f, appSlug, "web", release065)
	seedAppFollowUpRoot(t, f, "")
	fu := followUpSpec(fuID, rootID, rootID, 7)
	fu.Task = "more work"
	fu.OAuthToken = "acme-personal"
	seedSpec(t, f, fu, false) // stored but never launched
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--token", "acme-overflow", "more work")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "different task") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none: must never launch under the stored (old) account", n)
	}
}

// TestRunTokenImageGateSkippedForDefaultAccount: no change to the image
// gate's behavior for an installation with no claude_accounts (design §5):
// no build record is needed at all when OAuthToken stays "".
func TestRunTokenImageGateSkippedForDefaultAccount(t *testing.T) {
	newCloudFixture(t)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261012-100000-a1a5", "A task"); err != nil {
		t.Fatal(err)
	}
}

// followUpOverrideCommandRE finds reference/followup.md's documented
// account-switch relaunch: a fenced inline span naming fugaro run --pr,
// --pool and --run-id together, so a later rewording of the skill's own
// text is read fresh each time, not copied into the test.
var followUpOverrideCommandRE = regexp.MustCompile("`(fugaro run --pr N --repo <owner/name> --pool NAME --run-id <id> --json)`")

// documentedFollowUpOverrideCommand reads reference/followup.md's own
// account-switch relaunch command and substitutes real values for its
// placeholders (N, <owner/name>, NAME, <id>), returning it as exec args
// (without the leading "fugaro"). Fails the test outright if the skill no
// longer documents that exact command shape, so a doc rewording and a
// behavior regression are caught by the same test, not two that can drift
// apart.
func documentedFollowUpOverrideCommand(t *testing.T, pr, repo, name, runID string) []string {
	t.Helper()
	data, err := os.ReadFile("../../plugin/skills/working/reference/followup.md")
	if err != nil {
		t.Fatal(err)
	}
	m := followUpOverrideCommandRE.FindStringSubmatch(string(data))
	if m == nil {
		t.Fatal("reference/followup.md no longer documents the account-switch relaunch command (fugaro run --pr N --repo <owner/name> --pool NAME --run-id <id> --json)")
	}
	fields := strings.Fields(m[1])
	if fields[0] != "fugaro" {
		t.Fatalf("documented command %q does not start with fugaro", m[1])
	}
	placeholders := map[string]string{"N": pr, "<owner/name>": repo, "NAME": name, "<id>": runID}
	for i, f := range fields {
		if v, ok := placeholders[f]; ok {
			fields[i] = v
		}
	}
	return fields[1:]
}
