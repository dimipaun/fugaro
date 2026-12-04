package cli

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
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

// TestLaunchResolvesAnAliasOnEveryRung is D2091 read at the launch: every name
// a rung reads out of the local config — the flag, the stage key of rung 2 and
// the project default of rung 4 — may name an alias, and the run goes to the
// account it stands for. Each subtest asserts the *account*: the allow-list
// admits it (an alias handed to it would be a name no account answers to, F6)
// and the task carries it (F4).
//
// The two rungs a per-repository launch reads — the flag and the project default
// — resolve to a named account, which JX6 refuses on a repository's own job, so
// the launch stops before the claim; the account the alias resolves to is what
// the stored task carries all the same (createTask runs before the launch).
//
// Mutation (drop the ResolveAccount calls in claudeAccountFor): every subtest
// fails, refused as an account nothing defines.
func TestLaunchResolvesAnAliasOnEveryRung(t *testing.T) {
	t.Run("the flag", func(t *testing.T) {
		f := newCloudFixture(t)
		f.appendConfig(t, claudeAccountsConfig+aliasBlock("reviewer", "acme-overflow"))
		oauthCheckout(t, f, "")
		writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
		f.run.AddJob(gcp.JobName(otherSlug, "svc"), "2", "4Gi")
		_, _, err := execute(t, "run", "--run-id", "20261111-120000-a1a1", "--token", "reviewer", "A task")
		wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
		if got := otherSpec(t, f, "20261111-120000-a1a1").OAuthToken; got != "acme-overflow" {
			t.Fatalf("OAuthToken = %q, want acme-overflow: --token named the alias reviewer", got)
		}
	})
	t.Run("the stage key", func(t *testing.T) {
		f := newCloudFixture(t)
		f.appendConfig(t, claudeAccountsConfig+aliasBlock("reviewer", "acme-overflow")+stagesBlock("review", "reviewer"))
		oauthCheckout(t, f, "  oauth_token: acme-personal\n")
		env := gcsEnv(t, f)
		co := checkoutConfig(context.Background(), "acme/other")
		if co == nil {
			t.Fatal("checkoutConfig found no checkout")
		}
		// The account the reviews run on, which is what the runner's environment
		// and the stage's own job variant are built from.
		got, err := claudeAccountFor(context.Background(), env, "acme/other", "", "review", "", co, nameWritten)
		if err != nil {
			t.Fatal(err)
		}
		if got != "acme-overflow" {
			t.Fatalf("the review stage's account = %q, want acme-overflow: its key names the alias reviewer", got)
		}
	})
	t.Run("the project default", func(t *testing.T) {
		f := newCloudFixture(t)
		f.appendConfig(t, claudeAccountsConfig+aliasBlock("reviewer", "acme-overflow")+"default_claude_account: reviewer\n")
		oauthCheckout(t, f, "")
		writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
		f.run.AddJob(gcp.JobName(otherSlug, "svc"), "2", "4Gi")
		_, _, err := execute(t, "run", "--run-id", "20261111-120000-a1a2", "A task")
		wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
		if got := otherSpec(t, f, "20261111-120000-a1a2").OAuthToken; got != "acme-overflow" {
			t.Fatalf("OAuthToken = %q, want acme-overflow: the project default names the alias reviewer", got)
		}
	})
}

// TestLaunchRefusesAnAliasWhoseTargetIsNotAdmitted is F6 read as a refusal:
// the allow-list is asked about the account the alias stands for, so an alias
// whose target this repository may not use is refused in the account's own
// name — the sentence names acme-elsewhere and the claude_accounts entry that
// admits a token, which is the move that works — and nothing is started.
func TestLaunchRefusesAnAliasWhoseTargetIsNotAdmitted(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-elsewhere:\n    allow_data_to: [\"acme/person-1\"]\n"+
		aliasBlock("reviewer", "acme-elsewhere")+"default_claude_account: reviewer\n")
	oauthCheckout(t, f, "")
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	_, _, err := execute(t, "run", "--run-id", "20261111-120000-a2a2", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want a user refusal", err)
	}
	for _, want := range []string{"acme-elsewhere", "claude_accounts"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestLaunchTaskCarriesTheResolvedAccount is F4 at the launch: the task is the
// thing every later reader of the run holds — the runner, the console, a
// follow-up, a resume — so the alias has to stop here or it reaches all of
// them. The spec names the account, and no field of it carries the alias by
// its own name. The launch itself is refused (JX6: a named account rides no
// per-repository job), and the task is stored before that decision, which is
// what lets this test read it back.
func TestLaunchTaskCarriesTheResolvedAccount(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, claudeAccountsConfig+aliasBlock("reviewer", "acme-overflow")+"default_claude_account: reviewer\n")
	oauthCheckout(t, f, "")
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	f.run.AddJob(gcp.JobName(otherSlug, "svc"), "2", "4Gi")
	_, _, err := execute(t, "run", "--run-id", "20261111-120000-a3a3", "A task")
	wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
	spec := otherSpec(t, f, "20261111-120000-a3a3")
	if spec.OAuthToken != "acme-overflow" {
		t.Fatalf("OAuthToken = %q, want acme-overflow", spec.OAuthToken)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "reviewer") {
		t.Fatalf("the stored task carries the alias by its own name: %s", raw)
	}
}

// TestLaunchRefusalNamesTheAccountNotTheAlias is the launch line's own rule
// (spec §7, D2099) where JX6 leaves it: a launch that read an alias names the
// account the alias stands for, never the alias' own name — a name no job and
// no runner answers to (F4, F6). The launch line itself
// (`launch RUN (account ALIAS -> ACCOUNT)`) is printed only by a launch that
// starts, and a launch whose own account is named starts only on a shared
// project job, which JX6 leaves the project's policy to serve; a per-repository
// launch's own answer is the refusal, and it too names the account.
func TestLaunchRefusalNamesTheAccountNotTheAlias(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, claudeAccountsConfig+aliasBlock("reviewer", "acme-overflow")+"default_claude_account: reviewer\n")
	oauthCheckout(t, f, "")
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	f.run.AddJob(gcp.JobName(otherSlug, "svc"), "2", "4Gi")
	_, _, err := execute(t, "run", "--run-id", "20261111-120000-a4a4", "A task")
	wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
	if !strings.Contains(err.Error(), "acme-overflow") {
		t.Errorf("the refusal does not name the account the alias reviewer stands for: %v", err)
	}
	if strings.Contains(err.Error(), "reviewer") {
		t.Errorf("the refusal names the alias by its own name: %v", err)
	}

	// The same launch with no alias anywhere names no account of the
	// repository's own, and runs.
	f2 := newCloudFixture(t)
	f2.appendConfig(t, claudeAccountsConfig)
	oauthCheckout(t, f2, "")
	writeBuildRecord(t, f2, otherSlug, "svc", releaseIdentity)
	f2.run.AddJob(gcp.JobName(otherSlug, "svc"), "2", "4Gi")
	out, _, err := execute(t, "run", "--run-id", "20261111-120000-a5a5", "A task")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, " -> ") {
		t.Errorf("a launch that read no alias printed an account pair:\n%s", out)
	}
}

// TestFollowUpRefusalNamesTheAccountNotTheAlias is the same rule at the
// follow-up that reads a name itself: `--pr N --token ALIAS` takes the alias'
// current target (D2098), so the account its task carries — and the account the
// refusal names — is the account, never the alias. The follow-up itself is
// refused (JX6: a named account rides no per-repository job), and its task is
// stored before that decision.
func TestFollowUpRefusalNamesTheAccountNotTheAlias(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-team:\n    allow_data_to: [\"acme/app\"]\n"+aliasBlock("reviewer", "acme-team"))
	oauthCheckout(t, f, "")
	seedRoot(t, f, rootID, time.Now().Add(-time.Hour))
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	f.run.AddJob(gcp.JobName(appSlug, "web"), "2", "4Gi")
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--token", "reviewer", "--run-id", fuID, "A follow-up")
	wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
	if !strings.Contains(err.Error(), "acme-team") {
		t.Errorf("the refusal does not name the account the alias reviewer stands for: %v", err)
	}
	if strings.Contains(err.Error(), "reviewer") {
		t.Errorf("the refusal names the alias by its own name: %v", err)
	}
	if got := readSpec(t, f, fuID).OAuthToken; got != "acme-team" {
		t.Errorf("the follow-up's task carries %q, want acme-team: --token named the alias reviewer", got)
	}
}

// TestBatchRefusesANamedAccountOnAPerRepositoryJob is the same rule for a batch
// (--attempts): a best-of-N batch resolves its account once, from the same flag
// and keys a single launch does (resolveBatchPlan), and the account it resolves
// is the alias' target — the account, never the alias, is what the refusal
// names. JX6 refuses the account on every repository's own job, so no attempt
// starts.
func TestBatchRefusesANamedAccountOnAPerRepositoryJob(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, claudeAccountsConfig+aliasBlock("reviewer", "acme-overflow"))
	oauthCheckout(t, f, "")
	writeBuildRecord(t, f, otherSlug, "svc", releaseIdentity)
	f.run.AddJob(gcp.JobName(otherSlug, "svc"), "2", "4Gi")
	_, _, err := execute(t, "run", "--repo", "acme/other", "--attempts", "2", "--token", "reviewer", "A task")
	wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
	if !strings.Contains(err.Error(), "acme-overflow") {
		t.Errorf("the refusal does not name the account the alias reviewer stands for: %v", err)
	}
	if strings.Contains(err.Error(), "reviewer") {
		t.Errorf("the refusal names the alias by its own name: %v", err)
	}
}

// TestReviewRefusalNamesTheAccountNotTheAlias is the same rule for a
// review-mode launch (--recipe review-only --pr N): it resolves its account from
// the flag exactly as a fresh run does (reviewSpec), so the account its task
// carries — and the account the refusal names — is the alias' target, never the
// alias. A review launch rides a per-repository job here, which JX6 refuses for
// a named account, and its task is stored before that decision.
func TestReviewRefusalNamesTheAccountNotTheAlias(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-overflow: { allow_data_to: [\"acme/app\"] }\n"+aliasBlock("reviewer", "acme-overflow"))
	baseBranchCheckout(t, "acme/app", aliasChainYAML, "main")
	// releaseIdentity and not release070: the launch mints, so the seal gate judges
	// the job image (AB4, F7) and every fixture that launches needs an image at
	// or above the seal. It is also above the alias accounts' own floor, which
	// is the only other thing this line's subject turns on.
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	f.run.AddJob(gcp.JobName(appSlug, "web"), "2", "4Gi")
	const reviewRun = "20261007-100000-abcd"
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", reviewRun, "--recipe", "review-only", "--pr", "7", "--token", "reviewer")
	wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
	if !strings.Contains(err.Error(), "acme-overflow") {
		t.Errorf("the refusal does not name the account the alias reviewer stands for: %v", err)
	}
	if strings.Contains(err.Error(), "reviewer") {
		t.Errorf("the refusal names the alias by its own name: %v", err)
	}
	if got := readSpec(t, f, reviewRun).OAuthToken; got != "acme-overflow" {
		t.Errorf("the review's task carries %q, want acme-overflow: --token named the alias reviewer", got)
	}
}

// TestReusedLaunchNamesNoPairItDidNotRead is the launch line's own edge, and it
// is the one the reuse path makes: a launch whose --run-id already holds its own
// task is answered with that task (reuseStored), so what starts is the account
// the *stored* task mounts — written when it was stored — while the builders
// above resolved a name out of the file as it stands now. A repeat after a
// repoint would otherwise print the pair this call read (reviewer -> the new
// target) while the job it starts is the old target's variant, which is a line
// about a run that is not the one going. The stored task carries its account and
// no alias at all (F4), so the repeat names no pair, exactly as a launch that
// read no alias does.
func TestReusedLaunchNamesNoPairItDidNotRead(t *testing.T) {
	f := aliasChainFixture(t)
	args := []string{"run", "--repo", limitsRepo, "--continues", chainRun, "--run-id", chainFu, "A task"}

	// The one edit the aliases exist for: the same keys, the other account.
	// The fixture's chainFu already holds its own task — seeded launched, since
	// JX6 refuses a named account's fresh launch on a per-repository job — so
	// this repeat is answered with that task (reuseStored) and starts nothing.
	aliasRepoint(t, "acme-overflow", "acme-personal")

	out, _, err := execute(t, args...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "already launched") {
		t.Fatalf("the repeat is not the launch it repeats:\n%s", out)
	}
	if strings.Contains(out, " -> ") {
		t.Errorf("the repeat named a pair it did not read: the task it reused mounts %s, and the alias is not what decided it:\n%s",
			readSpec(t, f, chainFu).OAuthToken, out)
	}
	if got := readSpec(t, f, chainFu).OAuthToken; got != "acme-overflow" {
		t.Errorf("the stored task mounts %q, want the account its own launch resolved", got)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the one the seeded launch started", n)
	}
}

// TestRepeatRefusesAStoredAccountTheRepositoryMayNoLongerUse is the allow-list
// read at the one place a launch reuses a stored task as it is (F6, F4): a run
// ID's task is bucket data nobody vouches for, and the account it mounts was
// judged when it was written — a grant narrowed since, or an account taken out
// of claude_accounts, must not let a repeat start a job on that credential. The
// check is storedRepeat's, the funnel every reuse shape passes through
// (--continues, --pr, a review recipe, --retry), and it is asked about the
// account the stored task carries rather than about the one this call resolves.
func TestRepeatRefusesAStoredAccountTheRepositoryMayNoLongerUse(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-overflow: { allow_data_to: [\"acme/app\"] }\n")
	oauthCheckout(t, f, "")
	const id = "20261113-120000-c1c1"
	spec := firstRunSpec(id)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)

	// The account's own grant, narrowed to a repository that is not this one.
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(data), `acme-overflow: { allow_data_to: ["acme/app"] }`, `acme-overflow: { allow_data_to: ["acme/elsewhere"] }`, 1)
	if updated == string(data) {
		t.Fatal("the fixture's claude_accounts block names no acme-overflow for acme/app")
	}
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}

	b, err := blobx.Open(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	_, err = storedRepeat(context.Background(), envOn(t, f, b), appSlug, &runOptions{runID: id}, 0, "x", 0)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the repeat refused on the stored account's own grant", err)
	}
	for _, want := range []string{"acme-overflow", "not one acme/app may use"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}

// aliasRenameFixture is the installation the rename cases below are measured
// on: acme/app checked out with agent.auth oauth, one account that admits it,
// and — where a launch's own name was an account once — that name defined as an
// alias of it, which ValidateAccountAliases admits exactly because the two are
// not in claude_accounts together any more.
func aliasRenameFixture(t *testing.T) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-personal: { allow_data_to: [\"acme/app\"] }\n"+
		aliasBlock("acme-overflow", "acme-personal"))
	baseBranchCheckout(t, "acme/app", aliasChainYAML, "main")
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	// The repository's job exists, so a launch that resolved the recorded name
	// through the alias block would start rather than fail for a job the
	// installation does not have: the refusal below is the alias rule's and not
	// a missing job's.
	f.run.AddJob(gcp.JobName(appSlug, "web"), "2", "4Gi")
	return f
}

// The owner's rename, and the one shape that must not follow it: a name a
// *record* carries is the account itself — a task's OAuthToken and the account
// a follow-up inherits were written down after a launch resolved them (F4) — so
// it stands as written and is never read through the alias block again. The
// block may still take the name over (the account is gone from claude_accounts,
// so there is no clash to refuse): what is refused is the launch, because the
// checks it makes would then be asked about the alias' target while the job the
// task starts still mounts the recorded name's token — the allow-list judging
// one account and the credential being another. The three tests below are the
// three places a recorded name reaches the walk: the repeat funnel
// (storedRepeat), --retry's stored task, and the account a follow-up inherits.

// TestRepeatRefusesAStoredNameThatIsAnAliasNow is the repeat funnel's own case:
// a stored task naming an account the file no longer has.
func TestRepeatRefusesAStoredNameThatIsAnAliasNow(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-personal: { allow_data_to: [\"acme/app\"] }\n"+
		aliasBlock("acme-overflow", "acme-personal"))
	oauthCheckout(t, f, "")
	const id = "20261113-120000-c2c2"
	spec := firstRunSpec(id)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)

	b, err := blobx.Open(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	_, err = storedRepeat(context.Background(), envOn(t, f, b), appSlug, &runOptions{runID: id}, 0, "x", 0)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the repeat refused on the stored name the alias block answers", err)
	}
	for _, want := range []string{"acme-overflow", "acme-personal"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}

// TestRetryRefusesAStoredNameThatIsAnAliasNow is the same name at --retry,
// which launches a stored task as it stands (retrySpec): the job it starts is
// the stored name's variant, so the name is judged as written and the launch is
// refused rather than moved to the account the name means today.
func TestRetryRefusesAStoredNameThatIsAnAliasNow(t *testing.T) {
	f := aliasRenameFixture(t)
	const id = "20261113-120000-c3c3"
	spec := firstRunSpec(id)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)

	_, _, err := execute(t, "run", "--retry", id)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the retry refused on the stored name the alias block answers", err)
	}
	for _, want := range []string{"acme-overflow", "acme-personal"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want the refusal to start nothing", n)
	}
}

// TestFollowUpRefusesAnInheritedNameThatIsAnAliasNow is the third place, and
// the one the launch line would otherwise lie about: a follow-up inherits its
// previous run's account (D2098), and that name is the account the previous run
// resolved and wrote down. Reading it through the alias block now would switch
// the follow-up to whatever the name means today, silently and on a credential
// nobody judged, so it is refused — --token is where the operator says which
// account they want, and that flag may name the alias.
func TestFollowUpRefusesAnInheritedNameThatIsAnAliasNow(t *testing.T) {
	f := aliasRenameFixture(t)
	spec := firstRunSpec(rootID)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-time.Hour)
	writeRecord(t, f, rootID, rec)

	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "A follow-up")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the follow-up refused on the inherited name the alias block answers", err)
	}
	for _, want := range []string{"acme-overflow", "acme-personal"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want the refusal to start nothing", n)
	}
}

// TestRepeatNamesTheAliasAndIsStillTheSameLaunch is the repeat the plugin
// documents as idempotent, read through an alias: `--token ALIAS` names the
// account the stored task mounts, so the second launch is the one the run ID
// already holds and the answer is "already launched", not "already holds a
// different task". What a repeat is held to is the account the flag resolves to
// (D2091, D2103) — the account this launch would go out on — and not the name it
// was written with. The fixture's chainFu is seeded launched on acme-overflow,
// which is exactly the account --token reviewer stands for, so existingLaunch
// answers this repeat before JX6's per-repository refusal can see it.
func TestRepeatNamesTheAliasAndIsStillTheSameLaunch(t *testing.T) {
	f := aliasChainFixture(t)
	args := []string{"run", "--repo", limitsRepo, "--continues", chainRun, "--run-id", chainFu, "--token", "reviewer", "A task"}
	out, _, err := execute(t, args...)
	if err != nil {
		t.Fatalf("the repeat of the launch this run ID holds was refused: %v", err)
	}
	if !strings.Contains(out, "already launched") {
		t.Fatalf("the repeat is not answered as the launch it repeats:\n%s", out)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want the one the seeded launch started", n)
	}
}

// TestFollowUpSwitchNoteIsAboutTheAccountNotTheAlias: the note a --token prints
// is about the account the follow-up goes out on, not about the name the flag
// was written with (D2091, F4). A flag whose alias stands for the account the
// previous run resolved switches nothing and prints nothing, and a flag that
// really moves the follow-up names the account it lands on — a job mounts an
// account and never an alias.
func TestFollowUpSwitchNoteIsAboutTheAccountNotTheAlias(t *testing.T) {
	t.Run("the alias stands for the account in hand", func(t *testing.T) {
		errOut := followUpOnAliasedPR(t, "reviewer", fuID)
		if strings.Contains(errOut, "switches this follow-up") {
			t.Errorf("--token reviewer stands for acme-overflow, the account the previous run resolved, and the note reports a switch that did not happen:\n%s", errOut)
		}
	})
	t.Run("the alias stands for another account", func(t *testing.T) {
		errOut := followUpOnAliasedPR(t, "reviewer-other", chainFu)
		if want := "to acme-personal"; !strings.Contains(errOut, want) {
			t.Errorf("the note does not name the account the follow-up moves to (%q):\n%s", want, errOut)
		}
		if strings.Contains(errOut, "to reviewer-other") {
			t.Errorf("the note names the alias as the account the follow-up moves to:\n%s", errOut)
		}
	})
}

// followUpOnAliasedPR is a follow-up on PR #7 whose previous run went out on
// acme-overflow, launched with --token naming the account the caller writes.
// Two accounts of the repository and two aliases, so one flag stands for the
// account in hand and the other for the account beside it. The note is written
// while the follow-up's task is built, before JX6 refuses the named account on
// the repository's own job, so the refusal is asserted here too and it is the
// warning stream that the caller reads.
func followUpOnAliasedPR(t *testing.T, token, id string) string {
	t.Helper()
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-overflow: { allow_data_to: [\"acme/app\"] }\n  acme-personal: { allow_data_to: [\"acme/app\"] }\n"+
		"claude_account_aliases:\n  reviewer: acme-overflow\n  reviewer-other: acme-personal\n")
	baseBranchCheckout(t, "acme/app", aliasChainYAML, "main")
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	f.run.AddJob(gcp.JobName(appSlug, "web"), "2", "4Gi")
	spec := firstRunSpec(rootID)
	spec.OAuthToken = "acme-overflow"
	seedSpec(t, f, spec, false)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-time.Hour)
	writeRecord(t, f, rootID, rec)

	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", id, "--token", token, "A follow-up")
	wantNamedAccountOnAPerRepositoryJobRefused(t, err, f)
	return errOut
}

// aliasChainFixture is the installation a repeat after a repoint is measured
// on: acme/app checked out with agent.auth oauth and a chain to continue, two
// accounts of the repository, and the project default naming the alias. A
// repoint is one edit of that block and no other line (D2093), so the launch and
// its repeat differ in nothing else.
//
// chainFu is seeded launched on acme-overflow — the account the project
// default's alias resolves to — because JX6 refuses a named account's fresh
// launch on a per-repository job: what the tests below are about is the launch
// that came *after* one, and existingLaunch answers that from the stored
// launch.json before the launch's own job decision.
func aliasChainFixture(t *testing.T) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	f.appendConfig(t, "claude_accounts:\n  acme-overflow: { allow_data_to: [\"acme/app\"] }\n  acme-personal: { allow_data_to: [\"acme/app\"] }\n"+
		aliasBlock("reviewer", "acme-overflow")+"default_claude_account: reviewer\n")
	baseBranchCheckout(t, limitsRepo, aliasChainYAML, "main")
	writeBuildRecord(t, f, appSlug, "web", releaseIdentity)
	f.run.AddJob(gcp.JobName(appSlug, "web"), "2", "4Gi")
	seedChainRun(t, f, chainRun, 0, task.Overrides{})
	fu := firstRunSpec(chainFu)
	// The brief is the one the tests pass, so the seeded task is the task the
	// launch they make would write (storedRepeat compares it field by field).
	fu.Task = "A task"
	fu.OAuthToken = "acme-overflow"
	seedSpec(t, f, fu, true)
	return f
}

// aliasChainYAML is aliasChainFixture's checkout: the workflow the launch runs
// and the one line that makes a named account usable at all (a non-default name
// is refused under every other auth), with no chain limit the launch would have
// to inherit.
const aliasChainYAML = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\n" +
	"agent: { auth: oauth }\n" +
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
	body, _, _, err := policyNodeForPublish(t.Context(), lc, nil, nil, false, true, false, nil)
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
// and mounted into the job from this machine's file — so it is the widening the
// typed name guards (F10, D846). --yes alone is refused and the refusal names
// each member and both accounts, the node keeps the account it published, and
// the project's own name at a terminal is what confirms it.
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
	if err == nil {
		t.Fatalf("--yes alone repointed the project's runs onto another account:\n%s", out)
	}
	for _, want := range []string{
		"default_claude_account team-b -> team-c",
		"claude_account_stages.review team-b -> team-c",
		"fugaro update",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if p := publishedPolicy(t, f); p.DefaultClaudeAccount != "team-b" || p.ClaudeAccountStages["review"] != "team-b" {
		t.Errorf("the refused publish wrote the repointed accounts anyway: %q / %v", p.DefaultClaudeAccount, p.ClaudeAccountStages)
	}

	h = typedRig(t, f)
	if out, err := h.apply(t, false); err != nil {
		t.Fatalf("the project's name typed at a terminal did not confirm the repoint: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.DefaultClaudeAccount != "team-c" || p.ClaudeAccountStages["review"] != "team-c" {
		t.Errorf("the published node states default_claude_account %q and review %q, want the account the alias stands for now",
			p.DefaultClaudeAccount, p.ClaudeAccountStages["review"])
	}
}
