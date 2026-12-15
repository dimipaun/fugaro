package cli

//fugaro:labels accounts

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// accounts_add_converge_test.go is the converge half of `fugaro accounts add`
// (accounts_add_converge.go): what the command does after the local config is
// written — the secret, the mark, the three stages it invokes in-process, and
// the read-back that is the command's own last line.

// TestAccountsAddLeavesNothingToRun is A2's red step (spec §2.2 steps 5–8): a
// command that only declares the account leaves the owner three commands — a
// secret to store, a job set to deploy, a node to publish — and the whole
// point of the converge is that it leaves none of them. It fails against an
// implementation that writes the local config and stops: the node carries no
// account, no job mounts the token, and the last line names a run that is not
// ready.
func TestAccountsAddLeavesNothingToRun(t *testing.T) {
	r := newAddRig(t)
	out, _ := r.add(t, "team-a", "--repos", "owner/repo-a")

	// The node every run of the project is admitted by: the account and the
	// repositories its token may be used by, derived from the local config the
	// command just wrote and published by the Policy stage and no other writer.
	p := r.policy(t)

	acc, ok := p.Accounts["team-a"]
	if !ok {
		t.Errorf("the published node names no account team-a: accounts = %v\nthe command printed:\n%s", slices.Sorted(maps.Keys(p.Accounts)), out)
	} else if want := []string{"github/owner/repo-a"}; !slices.Equal(acc.Reach(), want) {
		t.Errorf("the published accounts.team-a.allow_data_to = %v, want %v", acc.Reach(), want)
	}
	// The profile the command added the name to serves it, which is what makes
	// a job exist for it at all.
	if pr := p.Profiles["standard"]; !slices.Contains(pr.ClaudeAccounts, "team-a") {
		t.Errorf("the published profiles.standard.claude_accounts = %v, want team-a", pr.ClaudeAccounts)
	}

	// The job set: one job per (profile, provider, account), and this account's
	// token mounted on that job and no other — the secretAccessor grant is the
	// job's own secret_env, and the negative half is the one that matters.
	jobs := r.projectJobs(t)
	job, ok := jobs[gcp.ProjectJobName("standard", "github", "team-a")]
	if !ok {
		t.Fatalf("the job set has no standard/github/team-a: jobs = %v", slices.Sorted(maps.Keys(jobs)))
	}
	secret := config.ClaudeAccountSecret("team-a")
	if got := job.SecretEnv[config.ReservedSecrets[config.ClaudeOAuthToken]]; got != secret {
		t.Errorf("standard/github/team-a mounts %q as the Claude token, want %q", got, secret)
	}
	for name, j := range jobs {
		if name == job.Job {
			continue
		}
		for _, mounted := range j.SecretEnv {
			if mounted == secret {
				t.Errorf("job %s mounts %s too: one account's token rides on that account's job and no other", name, secret)
			}
		}
	}

	// The last line is the whole point of the command: it names the one thing
	// the owner does next, and it is a run.
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, "fugaro run") {
		t.Errorf("the command's last line is %q, and it has to name the fugaro run that is now ready", last)
	}
	if strings.Contains(last, "fugaro update") {
		t.Errorf("the command's last line is %q: it names an update, and there is nothing left to update", last)
	}
}

// accountsAddRow is one line of the command's block, by the label it opens
// with: an assertion about a step is an assertion about that step's own line
// and not about a word appearing anywhere in the output.
func accountsAddRow(t *testing.T, out, label string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, label+" ") {
			return line
		}
	}
	t.Fatalf("the command's block has no %s line:\n%s", label, out)
	return ""
}

// TestAccountsAddPublishHoldsTheAdoptionGate is the plan's A2 pin on the
// publish's gate: the node is written by policyMigrationFor and by nothing
// else, so this command inherits that writer's gate instead of opening a second
// road into the database with a weaker one (the sibling of the settings
// design's TestUpdatePolicyPublishSkipsTheDatabaseTheRulesStageSkips).
//
// The fixture hands the project's database another installation's mark, which
// is the state budgetDBUnadopted refuses for every writer into it. The gate is
// asserted the only way a gate can be: the node is the bytes it was, the mark
// is the mark it held, and not one write reached the database.
func TestAccountsAddPublishHoldsTheAdoptionGate(t *testing.T) {
	r := newAddRig(t)
	r.db.Set(budget.PathMark, birchMark())
	node, mark := r.db.Value(projectpolicy.PathShared()), r.db.Value(budget.PathMark)

	out, _ := r.add(t, "team-a", "--repos", "owner/repo-a")

	line := accountsAddRow(t, out, "publish")
	for _, want := range []string{"skipped:", `the database carries the Fugaro mark of project "birch"`} {
		if !strings.Contains(line, want) {
			t.Errorf("the publish line is %q, and it has to carry %q: the skip's own reason, and never a claim that the node was written", line, want)
		}
	}
	if got := r.db.Value(projectpolicy.PathShared()); !reflect.DeepEqual(got, node) {
		t.Errorf("the node is %v, and it was %v before the command: a database that is not this installation's is not a database this command writes", got, node)
	}
	if got := r.db.Value(budget.PathMark); !reflect.DeepEqual(got, mark) {
		t.Errorf("another installation's mark moved: %v, want %v", got, mark)
	}
	for _, req := range r.db.Requests() {
		if req.Method != http.MethodGet {
			t.Errorf("%s %s was sent to a database that is not this installation's: the publish is skipped, and no other step of this command writes there", req.Method, req.Path)
		}
	}
	// The gate holds the publish and nothing else. The declaration and the token
	// are this command's own work in this project, and the skip is a sentence
	// about the node rather than a command that did nothing.
	if !strings.Contains(out, "project-wide, version 1") {
		t.Errorf("the account's own store did not run:\n%s", out)
	}
	if got := r.addLocal(t).ClaudeAccounts["team-a"].AllowDataTo; !slices.Equal(got, []string{"owner/repo-a"}) {
		t.Errorf("the account the command declared is %v, want owner/repo-a", got)
	}
}

// TestAccountsAddStoresProjectWideAndNothingElse is spec §2.2 step 5: the
// value lands as a new version of the account's own project-wide secret, and
// the repository-scoped road to the same value is shut — which is why the
// command stores it itself. The bundle container is the value's second home
// since A2 (D4151): a profile job is served the token from there, and the
// command enters it too, so the assertion is that the two writes are the
// account's own container and the bundle — never a repository's copy.
//
// The refused spellings are asserted with an EMPTY stdin: a store that reached
// the read first would refuse the empty value instead, so the refusal naming
// claude_accounts is the proof that the value was never read at all.
func TestAccountsAddStoresProjectWideAndNothingElse(t *testing.T) {
	r := newAddRig(t)
	writes := r.secretWrites(t)

	r.add(t, "team-a", "--repos", "owner/repo-a")

	id := gcp.ProjectSecretID(initProjectName, config.ClaudeAccountSecret("team-a"))
	if got := string(r.sm.Latest(id)); got != addToken() {
		t.Errorf("%s holds %q, want the token the command read: the value the person typed is the value the account's own secret holds", id, got)
	}
	bundleID := credsvc.BundleSecretID(initProjectName)
	if want := []string{id}; !slices.Equal(writes.created, want) {
		t.Errorf("the command created %v, want only %v: the account's value is stored project-wide and nowhere else — the bundle container is the installation's", writes.created, want)
	}
	if want := []string{id, bundleID}; !slices.Equal(writes.added, want) {
		t.Errorf("the command added versions to %v, want %v: the account's own secret and the credentials bundle a profile job is served the token from (A2, D4151)", writes.added, want)
	}
	// The value is the store's and never the file's: the local config records
	// where a token may be sent, and nothing about the token.
	if strings.Contains(readFileString(t, r.cfg), addToken()) {
		t.Errorf("the local config carries the token's value:\n%s", readFileString(t, r.cfg))
	}

	// The account's own secret at repository scope, for a repository this
	// account's allow_data_to does not name: refused before the value is read,
	// so a repository copy of it cannot be written by hand either. The checkout
	// is another repository's, which is what makes the repository resolvable —
	// the refusal has to be the account rule's and not "no provider here".
	dir := filepath.Join(t.TempDir(), "checkout-b")
	gitCheckout(t, dir, checkoutYAML("github", "api-key", initProjectName, ""))
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/owner/repo-b.git")
	testutil.Git(t, dir, "add", "fugaro.yaml")
	testutil.Git(t, dir, "commit", "-q", "-m", "fugaro.yaml")
	t.Chdir(dir)
	_, _, err := executeStdin(t, "", "secrets", "set", config.ClaudeAccountSecret("team-a"), "--repo", "owner/repo-b")
	if err == nil || !strings.Contains(err.Error(), "claude_accounts") {
		t.Fatalf("secrets set %s --repo owner/repo-b: err = %v, want the refusal that names claude_accounts (an empty stdin proves the value was never read)", config.ClaudeAccountSecret("team-a"), err)
	}
	if len(writes.created) != 1 || len(writes.added) != 2 {
		t.Errorf("the refused store wrote anyway: %v (created), %v (versions)", writes.created, writes.added)
	}
}

// TestAccountsAddReplacesTheTokenOnRerun is spec §2.2 step 1: re-running for a
// name this project already defines is a rotation. The new value is a second
// version of the ONE secret that name owns, the job that mounts it is the same
// one job, and the lists the first run wrote are not written twice — a second
// entry in claude_accounts.<name>.allow_data_to or in a profile's
// claude_accounts is a config the next publish refuses.
func TestAccountsAddReplacesTheTokenOnRerun(t *testing.T) {
	r := newAddRig(t)
	writes := r.secretWrites(t)
	r.add(t, "team-a", "--repos", "owner/repo-a")

	rotated := strings.Repeat("m", 48)
	out, _, err := executeStdin(t, rotated+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a")
	if err != nil {
		t.Fatalf("the second run: %v\n%s", err, out)
	}

	id := gcp.ProjectSecretID(initProjectName, config.ClaudeAccountSecret("team-a"))
	if got := string(r.sm.Latest(id)); got != rotated {
		t.Errorf("%s holds %q after the rotation, want the token the second run read", id, got)
	}
	// Each run writes two versions of two containers: the account's own secret
	// and the credentials bundle (A2, D4151). The bundle is the value's second
	// home, and a rotation is a new version of each.
	bundleID := credsvc.BundleSecretID(initProjectName)
	if want := []string{id, bundleID, id, bundleID}; !slices.Equal(writes.added, want) {
		t.Errorf("the versions were added to %v, want %v: a rotation is a new version of the account's own secret and of the bundle entry a profile job is served the token from", writes.added, want)
	}
	if want := []string{id}; !slices.Equal(writes.created, want) {
		t.Errorf("the runs created %v, want %v: the second run is a version of the secret that is there, never a second secret", writes.created, want)
	}
	if !strings.Contains(accountsAddRow(t, out, "account"), "project-wide, version 2") {
		t.Errorf("the account line reads %q, and the rotation is version 2 of that secret", accountsAddRow(t, out, "account"))
	}

	// One job, and it mounts the account's secret and no other's.
	jobs := r.projectJobs(t)
	job, ok := jobs[gcp.ProjectJobName("standard", "github", "team-a")]
	if !ok {
		t.Fatalf("the job set has no standard/github/team-a after the rotation: jobs = %v", slices.Sorted(maps.Keys(jobs)))
	}
	secret := config.ClaudeAccountSecret("team-a")
	if got := job.SecretEnv[config.ReservedSecrets[config.ClaudeOAuthToken]]; got != secret {
		t.Errorf("standard/github/team-a mounts %q as the Claude token, want %q", got, secret)
	}
	mounting := 0
	for _, j := range jobs {
		for _, mounted := range j.SecretEnv {
			if mounted == secret {
				mounting++
			}
		}
	}
	if mounting != 1 {
		t.Errorf("%d jobs mount %s, want exactly one: one account, one job", mounting, secret)
	}

	lc := r.addLocal(t)
	if got := lc.ClaudeAccounts["team-a"].AllowDataTo; !slices.Equal(got, []string{"owner/repo-a"}) {
		t.Errorf("claude_accounts.team-a.allow_data_to = %v after the rotation, want one entry: re-declaring an account adds to the list it has", got)
	}
	if got := lc.Profiles["standard"].ClaudeAccounts; !slices.Equal(got, []string{"team-a"}) {
		t.Errorf("profiles.standard.claude_accounts = %v after the rotation, want one entry", got)
	}
	// A rotation writes no pool (the owner's ruling of 2026-11-25): the pool of
	// one belongs to a NEW account, so a replace of a name that is already an
	// account leaves pools alone and the run reports no change.
	if _, ok := accountsPoolOf(lc, "team-a"); ok {
		t.Errorf("the rotation wrote a pool of one for %s: %+v", "team-a", lc.Pools)
	}
	if !strings.Contains(out, ": no change") {
		t.Errorf("the second run reported a change although a rotation writes no key:\n%s", out)
	}
	// And a third run changes no key at all either: it reads the
	// config, stores the value and converges. (The confirmation's own rotation
	// sentence, which a widening re-run prints, is A1's — accounts_add_test.go.)
	third, _, err := executeStdin(t, rotated+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a")
	if err != nil {
		t.Fatalf("the third run: %v\n%s", err, third)
	}
	if !strings.Contains(third, ": no change") {
		t.Errorf("the third run rewrote the config although every key in it is the one that is there:\n%s", third)
	}
}

// TestAccountsAddClaudeOAuthWritesBundle is A2's own red step (spec §2.2 step 5,
// D4151): a profile job is served the account's token from the credentials
// service's bundle, so the token this command read goes into the bundle as well
// as the account's own container. On main the bundle holds no entry after the
// add, and the run this command leaves ready is one no profile job can be served
// the token for.
//
// The entry is read through the loader's own accessor (credsvc.Lookup), the way
// a run of the project reads it, and never by this file parsing the document: a
// bundle this file could read but the service could not would pass an assertion
// the service fails.
func TestAccountsAddClaudeOAuthWritesBundle(t *testing.T) {
	r := newAddRig(t)
	out, _ := r.add(t, "team-a", "--repos", "owner/repo-a")

	// The account's own container, the value's first home.
	id := gcp.ProjectSecretID(initProjectName, config.ClaudeAccountSecret("team-a"))
	if got := string(r.sm.Latest(id)); got != addToken() {
		t.Errorf("%s holds %q, want the token the command read", id, got)
	}
	// And the bundle, its second: the entry a profile job is served the token
	// from. A container with no version means the write stored nothing.
	bundleID := credsvc.BundleSecretID(initProjectName)
	raw := r.sm.Latest(bundleID)
	if raw == nil {
		t.Fatalf("%s holds no version after the add: the bundle write stored nothing", bundleID)
	}
	b, err := credsvc.ParseBundle(raw)
	if err != nil {
		t.Fatalf("the bundle the write left is one the service's own loader refuses: %v", err)
	}
	entry, ok := b.Lookup("team-a")
	if !ok {
		t.Fatalf("the bundle holds no entry for the account team-a (%s), so no profile job is served this account's token; the document holds %v", config.ClaudeAccountSecret("team-a"), b.Names())
	}
	if got := entry.Value(); got != addToken() {
		t.Errorf("the bundle's %s entry holds %q, want the token the command read", config.ClaudeAccountSecret("team-a"), got)
	}
	// The command closes on its ready line: the bundle write is part of the same
	// command, so there is nothing left for the person to run.
	if !strings.Contains(out, "Nothing else to run") {
		t.Errorf("the command does not close on its ready line although the bundle was written:\n%s", out)
	}
	assertNoValue(t, out, addToken())
}

// TestAccountsAddClaudeOAuthRunProcessNamesCredsSet is A2's run-process half
// (spec §2.2 step 5, R5): inside a Fugaro run's own process `fugaro creds set`
// refuses — the platform sets the marker, and an agent cannot unset it — so the
// bundle write this command makes is refused too. What is left then is the
// person's own step, and the command's last line names the one command in place
// of "Nothing else to run". The container write stands: it happened before the
// refusal, and the account is declared.
func TestAccountsAddClaudeOAuthRunProcessNamesCredsSet(t *testing.T) {
	r := newAddRig(t)
	ownerAtTheTerminal(t)
	t.Setenv("FUGARO_RUN", "aurora/run-1")

	out, errOut, err := executeOwnerStdin(t, addToken()+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a")
	if err != nil {
		t.Fatalf("accounts add in a run's own process: %v\n%s", err, out)
	}
	// The container write stands: it is not the credential store's gate's to
	// refuse, and it happened first.
	id := gcp.ProjectSecretID(initProjectName, config.ClaudeAccountSecret("team-a"))
	if got := string(r.sm.Latest(id)); got != addToken() {
		t.Errorf("%s holds %q, want the token the command read: the container write stands", id, got)
	}
	// The bundle holds no entry: the refused write never opened the document.
	bundleID := credsvc.BundleSecretID(initProjectName)
	b, err := credsvc.ParseBundle(r.sm.Latest(bundleID))
	if err != nil {
		t.Fatalf("the bundle does not parse: %v", err)
	}
	if _, ok := b.Lookup("team-a"); ok {
		t.Errorf("the bundle holds an entry for team-a (%s) although the write was refused in a run's own process", config.ClaudeAccountSecret("team-a"))
	}
	// The last line is the person's own step and never the ready line.
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, "fugaro creds set "+config.ClaudeAccountSecret("team-a")) {
		t.Errorf("the command's last line is %q, and in a run's own process it has to name the creds set the person runs at their own terminal", last)
	}
	if strings.Contains(out, "Nothing else to run") {
		t.Errorf("the command closes on its ready line although the bundle write was refused:\n%s", out)
	}
	// The refusal's own reason is on screen: the person is at their own terminal
	// and the cause is the marker, and the last line alone would not say so.
	if !strings.Contains(errOut, "warning: ") || !strings.Contains(errOut, "FUGARO_RUN is set") {
		t.Errorf("stderr does not carry the refusal's own cause:\n%s", errOut)
	}
	assertNoValue(t, out+errOut, addToken())
}

// TestAccountsAddClaudeOAuthBundleWriteFails is A2's last pin (spec §2.2 step 5,
// D4151): a bundle write that fails after the container write leaves the
// container standing and the account declared, and the command says so in one
// line naming the command the person runs — never "Nothing else to run". The
// failure is made real by taking the container away, which is the state an
// installation that has not applied the credentials-service opt-in is in, and
// it is `creds set`'s own missing-container refusal.
func TestAccountsAddClaudeOAuthBundleWriteFails(t *testing.T) {
	r := newAddRig(t)
	// The container the bundle write would edit is gone; the account's own
	// container is another one, and the write to it is unaffected.
	r.sm.Remove(credsvc.BundleSecretID(initProjectName))

	out, errOut := r.add(t, "team-a", "--repos", "owner/repo-a")

	// The container write stands: it happened first, and the failure below is
	// after it.
	id := gcp.ProjectSecretID(initProjectName, config.ClaudeAccountSecret("team-a"))
	if got := string(r.sm.Latest(id)); got != addToken() {
		t.Errorf("%s holds %q, want the token the command read: the container write stands although the bundle write failed", id, got)
	}
	// The last line is the person's own step and never the ready line.
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.Contains(last, "fugaro creds set "+config.ClaudeAccountSecret("team-a")) {
		t.Errorf("the command's last line is %q, and a failed bundle write has to name the creds set that repairs it", last)
	}
	if strings.Contains(out, "Nothing else to run") {
		t.Errorf("the command closes on its ready line although the bundle write failed:\n%s", out)
	}
	// The cause is on screen: this write fails before its step opens, so the
	// last line alone would name the repair and not why it is needed (a skip
	// says its real cause). It is a warning on stderr and never a value.
	if want := "warning: "; !strings.Contains(errOut, want) || !strings.Contains(errOut, credsvc.BundleSecretID(initProjectName)) {
		t.Errorf("stderr does not carry the failed write's own cause (%q, naming %s):\n%s", want, credsvc.BundleSecretID(initProjectName), errOut)
	}
	if strings.Contains(out, "warning: ") {
		t.Errorf("the warning is on stdout, where the block is:\n%s", out)
	}
	assertNoValue(t, out+errOut, addToken())
}

// TestAccountsAddClearsTheBrokenMark is spec §2.2 step 6: a 401 or a usage
// limit left a hold on the account, and the token has just been replaced, so
// the command clears it — the same remedy `fugaro accounts clear` is, and the
// one `fugaro doctor` prescribes for exactly this mark.
//
// The negative half is the other states' rule (C1.12): a backed-off mark is a
// probe's to clear, so it is left alone with the sentence that says so and the
// command that does mean it. A clear that rounded that direction would route
// real work to a credential that has not answered since it was held.
func TestAccountsAddClearsTheBrokenMark(t *testing.T) {
	broken := newAddRig(t)
	broken.db.Set(credsMarkPath("team-a"), map[string]any{"state": "broken", "since": "2026-10-01T00:00:00Z"})
	out, _ := broken.add(t, "team-a", "--repos", "owner/repo-a")
	if got := broken.markState(t, "team-a"); got != string(creds.StateAvailable) {
		t.Errorf("the mark is %q after the command, want %q: the account's token was just replaced, and this is the remedy for the hold it was under", got, creds.StateAvailable)
	}
	if row := accountsAddRow(t, out, "mark"); !strings.Contains(row, "cleared (was broken)") {
		t.Errorf("the mark line reads %q, and the state it cleared is the database's own fact (internal/creds read the mark back)", row)
	}

	backed := newAddRig(t)
	backed.db.Set(credsMarkPath("team-a"), map[string]any{"state": "backed_off"})
	out, _ = backed.add(t, "team-a", "--repos", "owner/repo-a")
	if got := backed.markState(t, "team-a"); got != string(creds.StateBackedOff) {
		t.Errorf("the bare-backed-off mark is %q after the command, want it left alone: a backed-off credential waits for a probe", got)
	}
	if row := accountsAddRow(t, out, "mark"); !strings.Contains(row, "left as it was: backed off") {
		t.Errorf("the mark line reads %q, want the sentence that says the hold stands", row)
	}
	if !strings.Contains(out, "fugaro accounts clear team-a") {
		t.Errorf("the note never names the command that does mean it:\n%s", out)
	}
}

// TestAccountsAddNamesTheRepositoriesItCouldNotConverge is D865's corner: the
// command runs in ONE checkout, so a --repos repository whose own checkout is
// elsewhere has its installation half done (the job exists and serves it) and
// its repository root not converged. The owner is told, by name, rather than
// left to discover it — and the checkout the command runs in is not named,
// because the Repository stage converged it.
func TestAccountsAddNamesTheRepositoriesItCouldNotConverge(t *testing.T) {
	r := newAddRig(t)
	dir := filepath.Join(t.TempDir(), "checkout")
	gitCheckout(t, dir, checkoutYAML("github", "api-key", initProjectName, ""))
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/owner/repo-a.git")
	t.Chdir(dir)

	out, _ := r.add(t, "team-a", "--repos", "owner/repo-a,owner/repo-b")

	if !strings.Contains(out, "owner/repo-b has no checkout here, so its own repository root was not converged") {
		t.Errorf("the command does not name the repository it could not converge:\n%s", out)
	}
	if !strings.Contains(out, "fugaro update") {
		t.Errorf("the note does not say what converges that repository:\n%s", out)
	}
	if strings.Contains(out, "owner/repo-a has no checkout here") {
		t.Errorf("the command names owner/repo-a, which is the checkout it runs in and whose repository root the Repository stage converged:\n%s", out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, "fugaro run") {
		t.Errorf("the command's last line is %q, and a repository that needs an update in another checkout does not stop the run that is ready here", last)
	}
}

// TestAccountsAddReportNamesTheListTheAccountEndsUpWith: a rotation re-declares
// an account that already exists, and its allow_data_to is the list it had plus
// the repositories this run adds — the declare never replaces the list. The
// block's repos line is that list, read back from the config the command just
// wrote and not from the --repos it was given: printing the flag would print a
// shorter list than the file now holds, which is the one thing a line that
// names claude_accounts.<name>.allow_data_to may not do.
func TestAccountsAddReportNamesTheListTheAccountEndsUpWith(t *testing.T) {
	// The account is already there, reaching one repository, and the profile
	// serves it: the shape every rotation starts from. The project enrolls both
	// repositories, because an account's published reach is the enrolled
	// repositories its own list names (canonicalReach): a repository the config
	// does not enroll reaches nothing, however the account names it.
	r := newAddRigWith(t, strings.Replace(addRigLocal,
		"  owner/repo-a: { provider: github, github_app_id: \"12345\", workflows: [web] }\n",
		"  owner/repo-a: { provider: github, github_app_id: \"12345\", workflows: [web] }\n"+
			"  owner/repo-b: { provider: github, github_app_id: \"12345\" }\n", 1)+
		"claude_accounts:\n  team-a:\n    allow_data_to:\n      - owner/repo-a\n")
	out, _ := r.add(t, "team-a", "--repos", "owner/repo-b")

	lc := r.addLocal(t)
	want := []string{"owner/repo-a", "owner/repo-b"}
	if got := lc.ClaudeAccounts["team-a"].AllowDataTo; !slices.Equal(got, want) {
		t.Fatalf("claude_accounts.team-a.allow_data_to = %v, want %v: a rotation merges the list", got, want)
	}
	line := accountsAddRow(t, out, "repos")
	if !strings.Contains(line, strings.Join(want, ", ")) {
		t.Errorf("the repos line is %q, want the list the account ends up with (%s)", line, strings.Join(want, ", "))
	}
	// And the account the node carries reaches both: the line the command reads
	// back is the same list the publish derived.
	if acc, ok := r.policy(t).Accounts["team-a"]; !ok {
		t.Errorf("the published node names no account team-a")
	} else if want := []string{"github/owner/repo-a", "github/owner/repo-b"}; !slices.Equal(acc.Reach(), want) {
		t.Errorf("the published accounts.team-a.allow_data_to = %v, want %v", acc.Reach(), want)
	}
}

// twoProfilesLocal is the fixture of the profile the flag resolved: two
// profiles (standard, which the project requires, and zeta), each writing its
// own allow_repos and each able to serve team-a. The alphabetically first of
// them already lists the account, which is the state a project is
// in when a second profile takes the account on — and the only state in which
// reading the profile back off the file can name a profile this run was not
// about.
const twoProfilesLocal = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
base_images: { base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-abc }
profiles:
  standard:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/owner/repo-a
    claude_accounts:
      - team-a
  zeta:
    provider: github
    cpu: 2
    memory: 8Gi
    timeout_class: 6h
    allow_repos:
      - github/owner/repo-a
claude_accounts:
  team-a:
    allow_data_to:
      - owner/repo-a
repos:
  owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }
`

// TestAccountsAddReportNamesTheProfileTheRunResolved is F5: --profile is what
// decides whose claude_accounts gains the name, and every line of the block has
// to be about that profile. Reading the served profile back off the file instead
// answers a different question — "which profile lists this account" — and it has
// no single answer once two profiles list it: the block then names the
// alphabetically first of them, a profile this run's confirmation never
// mentioned.
func TestAccountsAddReportNamesTheProfileTheRunResolved(t *testing.T) {
	r := newAddRigWith(t, twoProfilesLocal)
	out, _ := r.add(t, "team-a", "--repos", "owner/repo-a", "--profile", "zeta")

	// Both profiles carry the account after the edit, which is what makes the
	// answer undecidable from the file alone.
	lc := r.addLocal(t)
	for _, p := range []string{"standard", "zeta"} {
		if !slices.Contains(lc.Profiles[p].ClaudeAccounts, "team-a") {
			t.Fatalf("profiles.%s.claude_accounts = %v, want team-a listed", p, lc.Profiles[p].ClaudeAccounts)
		}
	}

	if line := accountsAddRow(t, out, "profile"); !strings.Contains(line, "zeta") || strings.Contains(line, "standard") {
		t.Errorf("the profile line is %q, want the --profile this run was about (zeta)", line)
	}
	// The block names no per-account job at all: an account deploys none of its
	// own (spec item 4), so neither profile's derived job may appear.
	for _, p := range []string{"standard", "zeta"} {
		if job := gcp.ProjectJobName(p, "github", "team-a"); strings.Contains(out, job) {
			t.Errorf("the block names the per-account job %s, and the job model retired it:\n%s", job, out)
		}
	}
}

// TestAccountsAddFailsWhenAStageIsLeftForTheOwner is F1: a stage that ends
// NeedsYou — here the Repository stage of a checkout this project does not list,
// so onboarding it is a person's job — is not a converged installation. The loop
// records it in Left and blocks the Policy stage behind it, so the node never
// carries the account, and a command that read only res.Failed reported the run
// as ready: exit 0, "Nothing else to run", and a run admitted by a node that
// names no account. The one-line user error is the same one `fugaro update` ends
// on (init_inputs.go), because the last line of this command is only true when
// the run it names is ready.
//
// The Repository stage is the one that stops: the checkout's working tree holds
// a fugaro.yaml that is not the one on its default branch, which the engine
// reads and this stage will not settle for the owner. The Policy stage is then
// blocked behind it, and both the NeedsYou reason and the Blocked stages are in
// the Left and the stage list the run reports.
//
// The rule is the stage's own stop and never a repository the stage HELD (D3644
// as amended): a stop over held repositories alone blocks nothing, and the
// publishing stages run past it and leave each held repository's entry as the
// node carries it (O4, update_held_publish_test.go). This test is the other half
// — a stage left for the user for a reason that is not a held repository still
// stops the publish.
func TestAccountsAddFailsWhenAStageIsLeftForTheOwner(t *testing.T) {
	r := newAddRigWith(t, addRigLocal)
	ownerAtTheTerminal(t)
	dir := repoCheckout(t, githubOrigin, checkoutYAML("github", "oauth", "aurora", ""))
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(checkoutYAML("github", "oauth", "aurora", "")+"# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := executeStdin(t, addToken()+"\n", "accounts", "add", "team-a", "--repos", "owner/repo-a")
	if err == nil {
		t.Fatalf("the command exited 0 with a stage left for the owner:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want a user error: %v", ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "git switch -- main") {
		t.Errorf("the refusal does not carry the stage's own reason: %v", err)
	}
	if strings.Contains(out, "Nothing else to run") {
		t.Errorf("the failed command still ended on its ready line:\n%s", out)
	}
	// The publish never ran, and that is the fact the ready line would have
	// contradicted: the node every run of the project is admitted by carries no
	// account.
	if names := r.policy(t).AccountNames(); len(names) != 0 {
		t.Errorf("the published node names %v, and the Policy stage never ran", names)
	}
}

// TestAccountsAddKeepsTheStagesOffItsStdout is F4: the stages print through the
// command's own writer, and this command's stdout is its answer alone — a person
// who pipes `fugaro accounts add` out gets the block, and nothing a stage said on
// the way there. The run's own writer is stderr under asJSON, which newInitRun
// arranges (init.go), and that is not the whole of it: the policy stage's publish
// diff and its confirmation are written to cmd.OutOrStdout() directly, so they
// reached stdout while the run was in flight. The stage's diff is the marker
// here, and the two streams are asserted separately: it is on stderr, where the
// run's account of itself belongs, and it is off stdout.
func TestAccountsAddKeepsTheStagesOffItsStdout(t *testing.T) {
	r := newAddRig(t)
	out, errOut := r.add(t, "team-a", "--repos", "owner/repo-a")

	stage := projectpolicy.PathShared() + ": the local config states what the node does not carry"
	if strings.Contains(out, stage) {
		t.Errorf("the policy stage's diff is on the command's stdout:\n%s", out)
	}
	if !strings.Contains(errOut, stage) {
		t.Errorf("the policy stage's diff reached neither stream, and the run's own account of what it published is one a person reads; stderr:\n%s", errOut)
	}
	if !strings.Contains(out, "Nothing else to run") {
		t.Errorf("the command's stdout carries no answer:\n%s", out)
	}
}

// secondAppRepoInConfig adds a repository on a second GitHub App to the local
// config a rig selected: the profile's job is composed from the one App ID a
// project's github repositories record, and two of them are a job that cannot be
// composed at all, so this is the act that leaves a default profile with no job.
func secondAppRepoInConfig(t *testing.T, path string) {
	t.Helper()
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	lc.Repos["owner/repo-b"] = localcfg.Repo{Provider: "github", BaseBranch: "main", Workflows: []string{"web"}, GitHubAppID: "987654321"}
	data, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAccountsAddDoesNotWriteAJobForAHeldDefaultProfile: the hold `fugaro
// update` applies to a default profile it can no longer compose applies to this
// door too (the owner's ruling of 2026-11-16 on S5), so no door refuses an
// installation another door converges, and no door writes a default profile
// another holds back.
//
// The installation is the one the first half of the test converges, whose record
// holds the standard profile's job; the act is a repository added on a second
// GitHub App, after which the spec composes no job for that profile at all. What
// this door writes for the held profile is nothing: the jobs the record holds
// are kept whole (infra.CarriedProjectJobs), the profile stays stated by the
// config and named by the node, and the account this command adds is declared
// and stored as it always was. Its own job on that profile is the one thing the
// hold defers — a job is composed from the profile, and this config composes
// none — so it arrives with the first run after the config can compose the
// profile again, which is what the carry's own line says.
//
// Mutation (run, restore): compose with installOptions instead of installSpec
// (accounts_add_converge.go's door), and this door and the removal's own below
// both fail on the refusal installOptions raises for a config that records two
// GitHub App IDs.
func TestAccountsAddDoesNotWriteAJobForAHeldDefaultProfile(t *testing.T) {
	r := newAddRig(t)
	r.add(t, "team-a", "--repos", "owner/repo-a")
	deployed := r.projectJobs(t)
	if len(deployed) == 0 {
		t.Fatalf("the first run deployed no job at all, so this test has no record to hold")
	}

	secondAppRepoInConfig(t, r.cfg)
	out, _ := r.add(t, "team-b", "--repos", "owner/repo-a")

	kept, want := maps.Clone(r.projectJobs(t)), maps.Clone(deployed)
	if !reflect.DeepEqual(kept, want) {
		t.Errorf("the door wrote a job set of its own for a profile it cannot compose:\n--- written\n%v\n--- the record the installation holds\n%v\n%s",
			slices.Sorted(maps.Keys(kept)), slices.Sorted(maps.Keys(want)), out)
	}
	// The hold is not the profile's removal: the config still states it and the
	// node this run published still names it, so a run of the project still
	// resolves the profile it names.
	if _, ok := r.addLocal(t).Profiles[projectpolicy.DefaultProfileName]; !ok {
		t.Errorf("the door dropped profiles.%s from the local config: %v",
			projectpolicy.DefaultProfileName, slices.Sorted(maps.Keys(r.addLocal(t).Profiles)))
	}
	if pr, ok := r.policy(t).Profiles[projectpolicy.DefaultProfileName]; !ok || !slices.Contains(pr.ClaudeAccounts, "team-b") {
		t.Errorf("the published profiles.%s is %+v, want the profile this run serves team-b on", projectpolicy.DefaultProfileName, pr)
	}
	// The command's own work, which the hold does not touch.
	if _, ok := r.addLocal(t).ClaudeAccounts["team-b"]; !ok {
		t.Errorf("the door added no team-b declaration to the local config: %v", slices.Sorted(maps.Keys(r.addLocal(t).ClaudeAccounts)))
	}
}

// TestAccountsAddKeepsTheNewSharedJobsRow is the non-retiring door's half of
// T2: `accounts add` declares a new job and converges the installation through
// the prepare-time refresh, which only ever unions the job tables (D3472, F7).
// The filter that drops a retired job's row runs in forgetRetiredJobAccounts,
// which this door never reaches (retiresProjectJobs names the update and the
// account switch alone), so the row of the job the command just declared must
// be in the table when it is done: a row dropped here would leave a live job
// the credentials service refuses until the next update.
func TestAccountsAddKeepsTheNewSharedJobsRow(t *testing.T) {
	// The fake terraform is built with go, which the hermetic rig's environment
	// no longer reaches (mise, whose config the rig's own HOME makes untrusted),
	// so it is built here, before withVersion and newAddRig install that
	// environment.
	fakeTerraform(t)
	withVersion(t, convergeRelease)
	r := newAddRig(t)
	seedAddSharedRows(t, r)

	out, errOut := r.add(t, "team-a", "--repos", "owner/repo-a")

	shared := credentialsTable(t, r, "shared_job_accounts")
	if !credentialRow(shared, "team-a") {
		t.Errorf("the shared job table has no row for team-a, the account this command just declared: %v\n%s%s", shared, out, errOut)
	}
	if strings.Contains(out+errOut, "of retired jobs:") {
		t.Errorf("the add reported a forgotten row: nothing on this door retires a job\n%s%s", out, errOut)
	}
}

// seedAddSharedRows plants the credentials service's block, and the secrets
// intake's beside it, on an `accounts add` rig whose job model switch is OFF:
// the record a release before this one leaves behind, and the state the door's
// prepare-time refresh unions into. The block is written on a pinned image so
// the run carries it as it is found rather than redeploying it from the config
// (a block with no image is rebuilt, and the table would then be the config's
// own). Both audiences are written to the values the installation root's
// outputs report, so the audience fill finds nothing to write
// (fillCredentialsAudience) and the door converges the installation with one
// apply, not two.
func seedAddSharedRows(t *testing.T, r *addRig) {
	t.Helper()
	image := oldCredentialsRef(convergeRelease)
	doc := map[string]any{"credentials_service": map[string]any{
		"account_id":       infra.CredentialsAccountID,
		"service":          infra.CredentialsServiceName,
		"image":            image,
		"bundle_secret":    "fugaro-project-aurora-creds-bundle-6b0e9a4c7d21f358",
		"firebase_project": fpID,
		"rtdb_url":         r.db.URL,
		"job_accounts": []any{map[string]any{
			"provider": "bitbucket", "repo": "acme/sandbox", "workflow": "web"}},
		"url": credentialsServiceURL,
	}}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	vars, err := infra.SetIntake(b, infra.Intake(image))
	if err != nil {
		t.Fatal(err)
	}
	if vars, err = infra.SetIntakeURL(vars, intakeServiceURL); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.root(), infra.VarsFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, vars, 0o600); err != nil {
		t.Fatal(err)
	}
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(),
		"intake":              intakeServiceOutput(),
	})}
	r.save(t)
}

// TestAccountsAddDeploysTheDefaultEntryOfTheNodesCatalog: this door builds the
// installation's spec too, so on a machine whose config states no catalog it
// has to read the one the node publishes (F13). A spec built without it
// declares the `base` job, and the apply retires the marked default's job.
//
// Mutation (run, restore): drop settlePublishedCatalog from accountsAddConverge
// — the `base` job is declared and `team` is not.
func TestAccountsAddDeploysTheDefaultEntryOfTheNodesCatalog(t *testing.T) {
	r := newAddRig(t)
	node := addPolicyNode()
	node["image_catalog"] = map[string]any{"entries": []any{
		map[string]any{"name": "base", "source": map[string]any{"kind": "image", "image": "ghcr.io/acme/base:1"}},
		map[string]any{"name": "team", "default": true, "source": map[string]any{"kind": "image", "image": "ghcr.io/acme/team:2"}},
	}}
	r.db.Set(projectpolicy.PathShared(), node)
	r.add(t, "team-a", "--repos", "owner/repo-a")

	dir, err := infra.InstallationWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	data, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		ProfileJobs map[string]infra.ProfileJob `json:"profile_jobs"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.ProfileJobs[gcp.ProfileJobName("standard", config.DefaultCatalogEntry)]; ok {
		t.Errorf("the spec declares a base job beside the node's marked default: the apply would retire team's job: %v", slices.Sorted(maps.Keys(doc.ProfileJobs)))
	}
	if _, ok := doc.ProfileJobs[gcp.ProfileJobName("standard", "team")]; !ok {
		t.Errorf("the spec declares no team job: %v", slices.Sorted(maps.Keys(doc.ProfileJobs)))
	}
}
