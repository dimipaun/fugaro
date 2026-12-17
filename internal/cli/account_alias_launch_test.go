package cli

//fugaro:labels unplaced

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The launch is one of the readers an alias is resolved at (D2091, D2092): a
// choice key and the --token flag may name an alias, and what the run is given
// is the account the alias stands for. The tests here are that resolution at
// each rung the launch reads a name from, the allow-list asked about the
// account rather than the alias (F6), and the stored task carrying the account
// and never the alias by its own name (F4).

// aliasBlock is the local config's claude_account_aliases block: one alias
// standing for one account of the same file's claude_accounts.
func aliasBlock(alias, target string) string {
	return "claude_account_aliases:\n  " + alias + ": " + target + "\n"
}

// TestRepeatOfAStoredAccountNoLongerDeclaredRuns: a repeat reuses a stored task
// whose account was taken out of claude_accounts since, and it is not refused:
// the routing table picks a run's credential, so the recorded name chooses
// nothing and a repeat never fails on its history. storedRepeat is the funnel
// every reuse shape passes through (--continues, --pr, a review recipe, --retry).
//
// Mutation (run, restore): hold a recorded name to the allow-list again in
// claudeAccountChoice — the repeat is refused and the test fails.
func TestRepeatOfAStoredAccountNoLongerDeclaredRuns(t *testing.T) {
	f := newCloudFixture(t)
	otherCheckout(t, f)
	const id = "20261113-120000-c1c1"
	spec := firstRunSpec(id)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)

	b, err := blobx.Open(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	got, err := storedRepeat(context.Background(), envOn(t, f, b), appSlug, &runOptions{runID: id}, 0, "x", 0)
	if err != nil {
		t.Fatalf("a repeat of a task recorded on an undeclared account: %v", err)
	}
	if got == nil || got.OAuthToken != "acme-overflow" {
		t.Errorf("the repeat answers %+v, want the stored task with the account it recorded", got)
	}
}

// followUpOnAliasedPR is a follow-up on PR #7 whose previous run went out on
// acme-overflow, launched with --token naming the account the caller writes.
// Two accounts of the repository and two aliases, so one flag stands for the
// account in hand and the other for the account beside it.
func followUpOnAliasedPR(t *testing.T, token, id string) (*cloudFixture, string) {
	t.Helper()
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-overflow: { allow_data_to: [\"acme/app\"] }\n  acme-personal: { allow_data_to: [\"acme/app\"] }\n"+
		"claude_account_aliases:\n  reviewer: acme-overflow\n  reviewer-other: acme-personal\n")
	baseBranchCheckout(t, "acme/app", aliasChainYAML, "main")
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	f.run.AddJob(testutil.JobNamed(appSlug, "web"), "2", "4Gi")
	spec := firstRunSpec(rootID)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-time.Hour)
	writeRecord(t, f, rootID, rec)

	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", id, "--token", token, "A follow-up")
	if err != nil {
		t.Fatal(err)
	}
	return f, errOut
}

// aliasChainFixture is the installation a repeat after a repoint is measured
// on: acme/app checked out with a chain to continue, two
// accounts of the repository, and the project default naming the alias. A
// repoint is one edit of that block and no other line (D2093), so the launch and
// its repeat differ in nothing else.
func aliasChainFixture(t *testing.T) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-overflow: { allow_data_to: [\"acme/app\"] }\n  acme-personal: { allow_data_to: [\"acme/app\"] }\n"+
		aliasBlock("reviewer", "acme-overflow")+"default_claude_account: reviewer\n")
	baseBranchCheckout(t, limitsRepo, aliasChainYAML, "main")
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	f.run.AddJob(testutil.JobNamed(appSlug, "web"), "2", "4Gi")
	seedChainRun(t, f, chainRun, 0, task.Overrides{})
	return f
}

// aliasChainYAML is aliasChainFixture's checkout: the workflow the launch runs,
// with no chain limit the launch would have to inherit and no auth of its own —
// a launch reads none out of the file any more (R1, D3762), so what a run's
// credential is comes from the account its task carries and the local config's
// allow-list.
const aliasChainYAML = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\n" +
	"workflows:\n  web: { commands: { build: sh b.sh, test: sh t.sh } }\n"

// aliasRepoint moves the fixture's alias from one account to another, which is
// the whole of what a repoint is on this machine.
func aliasRepoint(t *testing.T, from, to string) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(data), "reviewer: "+from+"\n", "reviewer: "+to+"\n", 1)
	if updated == string(data) {
		t.Fatalf("the fixture's alias block names no %s", from)
	}
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The publish is the other reader an alias is resolved at (D2091, D2090): the
// node is what every job image and every teammate's launcher reads, and it
// holds accounts and never this machine's names for them. The tests here are
// what the publish writes for a file whose keys name aliases, and the repoint —
// the one edit the aliases exist for — as the widening the operator's own hand
// confirms (F4, F10).

// aliasPublishConfig is the machine's file for the publish tests: two accounts
// of the same project, both admitting it, and the choice keys naming an alias
// rather than the account. The alias stands for target, so a repoint is one
// edit of this block and no other line (D2093), which is what makes the account
// the keys resolve to move without the keys themselves changing.
func aliasPublishConfig(target string) string {
	return "claude_accounts:\n" +
		"  team-b: { allow_data_to: [acme/app] }\n" +
		"  team-c: { allow_data_to: [acme/app] }\n" +
		"claude_account_aliases:\n  reviewer: " + target + "\n" +
		"default_claude_account: reviewer\n" +
		"stages:\n  review: { claude_account: reviewer }\n"
}

// TestPublishWritesTheResolvedAccountNotTheAlias is the publish half of the
// launch's rule, member by member and before anything is written: the account
// members a publish carries are the accounts the file's keys resolve to, so the
// node speaks the account the alias stands for (D2090, F4) — a name a job image
// knows — and the alias' own name reaches no member.
func TestPublishWritesTheResolvedAccountNotTheAlias(t *testing.T) {
	lc := parseLocalConfig(t, "version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: unused-bucket\n"+
		aliasPublishConfig("team-c"))
	got := configAccountValues(lc)
	want := map[string]string{
		"default_claude_account":       "team-c",
		"claude_account_stages.review": "team-c",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("the publish carries %v, want the accounts the aliases resolve to: %v", got, want)
	}
	if slices.Contains(slices.Collect(maps.Values(got)), "reviewer") {
		t.Errorf("a member carries the alias by its own name: %v", got)
	}
}

// repointedAliasFixture is the installation a repoint is measured on: the node
// is the document the publisher's own builder writes for a file whose keys name
// an alias standing for team-b, and the file is then edited so the same keys
// name team-c. Nothing but the alias block differs between the two, which is
// what makes the account members the only thing the publish can see.
func repointedAliasFixture(t *testing.T) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, "")
	rewriteProjectConfig(t, f, aliasPublishConfig("team-b"))
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	body, _, _, _, err := policyNodeForPublish(t.Context(), lc, nil, nil, false, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]any
	if err := json.Unmarshal(body, &node); err != nil {
		t.Fatal(err)
	}
	f.db.Set(projectpolicy.PathShared(), node)
	rewriteProjectConfig(t, f, aliasPublishConfig("team-c"))
	return f
}

// TestRepointIsAPublishWidening: a repoint moves which account the project's
// runs go out on — the review credential, chosen for every run of the project
// and mounted into the job from this machine's file — so it is a widening (F10,
// D846). With no terminal --yes alone leaves it for the owner and the node keeps
// the account it published; at a terminal it is written with nothing typed.
func TestRepointIsAPublishWidening(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })

	f := repointedAliasFixture(t)
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a repoint with no terminal stopped the run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "a widening needs a terminal; run fugaro update") {
		t.Errorf("the repoint was not left for the owner's own update:\n%s", out)
	}
	if p := publishedPolicy(t, f); p.DefaultClaudeAccount != "team-b" || p.ClaudeAccountStages["review"] != "team-b" {
		t.Errorf("--yes alone wrote the repointed accounts: %q / %v", p.DefaultClaudeAccount, p.ClaudeAccountStages)
	}

	typed(t)
	out, err = newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("the repoint at a terminal was refused: %v\n%s", err, out)
	}
	for _, want := range []string{"default_claude_account team-b -> team-c", "claude_account_stages.review team-b -> team-c"} {
		if !strings.Contains(out, want) {
			t.Errorf("the line does not say %q:\n%s", want, out)
		}
	}
	p := publishedPolicy(t, f)
	if p.DefaultClaudeAccount != "team-c" || p.ClaudeAccountStages["review"] != "team-c" {
		t.Errorf("the published node states default_claude_account %q and review %q, want the account the alias stands for now",
			p.DefaultClaudeAccount, p.ClaudeAccountStages["review"])
	}
}
