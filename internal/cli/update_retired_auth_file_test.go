package cli

// update_retired_auth_file_test.go is issue #5124's own test: `fugaro update`
// does what its sentence about the retired `agent.auth` says it does — it takes
// the key out of the checkout this machine holds and reports what its value
// became in one line, or names the file to delete where it holds no checkout.
// The removal is the lift step's (update_retired_auth_file.go); the two tests
// that drive the door are the acceptance, the others pin the step's own halves
// — the read that decides and the execution pass that writes, and the value the
// sentence carries.
//
// The write is the execution pass's and never the read's (liftPlan.applyAuthEdits,
// liftStage.say), so a test of the step drives those two by hand: the read
// records the edit, and nothing of a checkout moves until it is applied.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// retiredAuthCheckoutFile is a repository's fugaro.yaml as the release behind
// left it: the retired `agent.auth: oauth` a person has not migrated yet, beside
// keys this release still reads.
const retiredAuthCheckoutFile = "version: 1\nproject: aurora\ngit: { provider: github }\n" +
	"agent: { auth: oauth, oauth_token: ada, model: claude-haiku-4-5 }\n" +
	"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// TestUpdateTakesTheRetiredAuthFromTheCheckout is the acceptance over the step
// this machine holds the repository's checkout on: the read names the removal
// in one line saying what its value became (the account ada, the credential and
// never a repository auth mode) and writes nothing, and the execution pass
// takes `agent.auth` out of the checkout's fugaro.yaml. A second read of the
// file the first one left finds no key and makes no edit, and names the key the
// way every door names it — the note, because the repository's default branch
// still writes it: the removal is the person's to commit, and until they do,
// the update says what the branch still says.
func TestUpdateTakesTheRetiredAuthFromTheCheckout(t *testing.T) {
	lc := parseLocalConfig(t, routingMigrateLocalYAML)
	const origin = "https://github.com/acme/api.git"
	dir := checkoutsAt(t, filepath.Join(t.TempDir(), "api"), retiredAuthCheckoutFile, origin)
	remembered := map[string]string{
		localcfg.CheckoutIdentity{Provider: "github", Repo: "acme/api"}.Key(): dir,
	}
	path := filepath.Join(dir, repoNoticeYAMLFile)
	repo := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(retiredAuthCheckoutFile)}

	p := &liftPlan{authRemoval: true, lc: lc, remembered: remembered}
	p.nameRepo(repo, nil)
	line := authLine(p.lines)
	if !strings.HasPrefix(line, "acme/api: removed agent.auth from fugaro.yaml: its runs go out on the account ") {
		t.Fatalf("the removal line = %q, want a line saying what the value became", line)
	}
	if len(p.authEdits) != 1 {
		t.Fatalf("the read recorded %d edits, want the one checkout to rewrite", len(p.authEdits))
	}
	// The read is a read: the checkout's file moves only when the execution
	// pass makes the edit (the loop's preview pass checks every stage
	// read-only).
	if got := config.RetiredAuthOf([]byte(convergeRead(t, path))); got != "oauth" {
		t.Fatalf("the read already wrote the checkout (%q): the preview pass would edit a working tree:\n%s", got, convergeRead(t, path))
	}

	p.applyAuthEdits()
	if got := config.RetiredAuthOf([]byte(convergeRead(t, path))); got != "" {
		t.Errorf("the execution pass left the retired agent.auth in the checkout (%q):\n%s", got, convergeRead(t, path))
	}

	// The second read, over the file the first one left: the checkout writes no
	// key, so no edit and no removal line — but the branch still writes one
	// until the person commits, so the key is named by the note every other
	// door prints, never passed over in silence.
	second := &liftPlan{authRemoval: true, lc: lc, remembered: remembered}
	second.nameRepo(repo, nil)
	got := authLine(second.lines)
	if !strings.HasPrefix(got, "acme/api: agent.auth ") {
		t.Errorf("the second read did not name the key the branch still writes: %q", got)
	}
	if strings.Contains(got, "removed agent.auth") {
		t.Errorf("the second read claimed a removal it did not make: %q", got)
	}
	if len(second.authEdits) != 0 {
		t.Errorf("the second read recorded an edit for a file that writes no key: %+v", second.authEdits)
	}
}

// TestUpdateTakesTheRetiredAuthFromTheCheckoutThroughTheDoor is the acceptance
// over the whole `fugaro update`: a project that lists a repository this machine
// holds a checkout of, whose file still writes the retired `agent.auth`, gets
// the key taken out of the checkout and the line saying what its value became —
// and the update after it takes nothing more out and claims no removal, so the
// removal is one run's and never a loop.
func TestUpdateTakesTheRetiredAuthFromTheCheckoutThroughTheDoor(t *testing.T) {
	// A repository of its own, so the rig's own checkout of acme/app is not the
	// entry the removal reads (checkoutKeyFor keys on the identity).
	r, _ := liftStillWrittenRig(t, "acme/other")
	const origin = "https://github.com/acme/other.git"
	dir := checkoutsAt(t, filepath.Join(t.TempDir(), "other"), retiredAuthCheckoutFile, origin)
	checkoutsRemember(t, initProjectName, dir, origin)

	out := convergeOn(t, r, liftStale)

	if !strings.Contains(out, "acme/other: removed agent.auth from fugaro.yaml: its runs go out on the account ") {
		t.Fatalf("the update did not report the removal in one line:\n%s", out)
	}
	if strings.Contains(out, "acme/other: delete agent.auth") {
		t.Errorf("the update named a file to delete though it holds the checkout:\n%s", out)
	}
	after := convergeRead(t, filepath.Join(dir, repoNoticeYAMLFile))
	if got := config.RetiredAuthOf([]byte(after)); got != "" {
		t.Errorf("the checkout still writes the retired agent.auth (%q):\n%s", got, after)
	}

	// The update after it: the checkout writes no key, so this run makes no edit
	// and claims no removal — the removal is one run's and never a loop. The key
	// is still the branch's, though, because committing the removal is the
	// person's, so the second update names it the way every other door does
	// (the note), never as a removal it did not make. The note goes when the
	// commit lands and the branch stops writing the key: a branch that writes
	// none earns no line at all (TestUpdateNamesTheFileToDeleteWithNoCheckout).
	out2, errOut2, err := repeatUpdate(t, r)
	if err != nil {
		t.Fatalf("the second fugaro update stopped (exit %d):\n%s\n%s", ExitCode(err), out2, errOut2)
	}
	if strings.Contains(out2, "removed agent.auth") {
		t.Errorf("the second update claimed the removal again, so the removal loops:\n%s", out2)
	}
	if !strings.Contains(out2, "acme/other: agent.auth ") {
		t.Errorf("the second update named nothing about the key the branch still writes:\n%s", out2)
	}
}

// TestUpdateNamesTheKeyItCannotReach: a checkout this machine remembers can be
// gone by the time the run would edit it (moved, deleted, a symlink, a file it
// cannot read), and the removal line is then one it cannot make. The default
// branch's own bytes decide, exactly as they do for a repository with no
// checkout at all: the key is named to delete where the branch still writes it,
// and nothing is owed where it does not. An applying update is never quieter
// about the key than `--plan-only` is (#5124).
func TestUpdateNamesTheKeyItCannotReach(t *testing.T) {
	lc := parseLocalConfig(t, routingMigrateLocalYAML)
	const origin = "https://github.com/acme/api.git"
	dir := checkoutsAt(t, filepath.Join(t.TempDir(), "api"), retiredAuthCheckoutFile, origin)
	remembered := map[string]string{
		localcfg.CheckoutIdentity{Provider: "github", Repo: "acme/api"}.Key(): dir,
	}
	repo := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(retiredAuthCheckoutFile)}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("removing the checkout: %v", err)
	}
	p := &liftPlan{authRemoval: true, lc: lc, remembered: remembered}
	p.nameRepo(repo, nil)
	want := "acme/api: delete agent.auth from fugaro.yaml: a repository has no auth mode any more"
	if got := authLine(p.lines); got != want {
		t.Fatalf("the line for a checkout this run cannot read = %q, want %q", got, want)
	}
	if len(p.authEdits) != 0 {
		t.Errorf("the read recorded an edit for a checkout it cannot read: %+v", p.authEdits)
	}

	// An unreadable checkout whose branch writes no key either: nothing is owed,
	// so the key is not named twice over for one stale memory.
	clean := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(routingMigrateLocalYAML)}
	none := &liftPlan{authRemoval: true, lc: lc, remembered: remembered}
	none.nameRepo(clean, nil)
	if got := authLine(none.lines); got != "" {
		t.Errorf("an unreadable checkout on a branch that writes no key still earns a line: %q", got)
	}
}

// TestUpdateNamesTheFileToDeleteThroughTheDoor is the other half of the
// acceptance: a repository this machine holds no checkout of is one the update
// cannot reach, and the line it prints names the file and the key to delete.
func TestUpdateNamesTheFileToDeleteThroughTheDoor(t *testing.T) {
	r, _ := liftStillWrittenRig(t, "acme/unheld")

	out := convergeOn(t, r, liftStale)

	want := "acme/unheld: delete agent.auth from fugaro.yaml: a repository has no auth mode any more"
	if !strings.Contains(out, want) {
		t.Fatalf("the update did not name the file to delete:\n%s", out)
	}
}

// TestUpdateNamesTheFileToDeleteWithNoCheckout: a repository this machine holds
// no checkout of is one whose file cannot be reached, so the line names the
// file and the key to delete instead. The repository's default-branch bytes
// decide it — a branch that no longer writes the key earns no line.
func TestUpdateNamesTheFileToDeleteWithNoCheckout(t *testing.T) {
	lc := parseLocalConfig(t, routingMigrateLocalYAML)
	repo := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(retiredAuthCheckoutFile)}

	p := &liftPlan{authRemoval: true, lc: lc, remembered: map[string]string{}}
	p.nameRepo(repo, nil)
	want := "acme/api: delete agent.auth from fugaro.yaml: a repository has no auth mode any more"
	if got := authLine(p.lines); got != want {
		t.Fatalf("the no-checkout line = %q, want %q", got, want)
	}
	if len(p.authEdits) != 0 {
		t.Errorf("the read recorded an edit for a repository it cannot reach: %+v", p.authEdits)
	}

	// A branch that writes no key: nothing is owed.
	clean := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(routingMigrateLocalYAML)}
	none := &liftPlan{authRemoval: true, lc: lc, remembered: map[string]string{}}
	none.nameRepo(clean, nil)
	if got := authLine(none.lines); got != "" {
		t.Errorf("a branch that writes no agent.auth still earns a line: %q", got)
	}
}

// TestTheRetiredAuthRemovalCarriesTheValueItCould: the sentence names what the
// value became in the credential's own terms, never a repository auth mode —
// `api-key` becomes the project's Anthropic key — and an auth no source answers
// keeps the key and gets the delete line, so no value is carried away.
func TestTheRetiredAuthRemovalCarriesTheValueItCould(t *testing.T) {
	lc := parseLocalConfig(t, routingMigrateLocalYAML)
	const origin = "https://github.com/acme/api.git"
	const apiKeyFile = "version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"agent: { auth: api-key }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir := checkoutsAt(t, filepath.Join(t.TempDir(), "api"), apiKeyFile, origin)
	remembered := map[string]string{
		localcfg.CheckoutIdentity{Provider: "github", Repo: "acme/api"}.Key(): dir,
	}

	p := &liftPlan{authRemoval: true, lc: lc, remembered: remembered}
	p.nameRepo(lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(apiKeyFile)}, nil)
	want := "acme/api: removed agent.auth from fugaro.yaml: its runs go out on the project's Anthropic key"
	if got := authLine(p.lines); got != want {
		t.Fatalf("the api-key removal line = %q, want %q", got, want)
	}
	for _, banned := range []string{"oauth", "api-key", "auth mode"} {
		if strings.Contains(authLine(p.lines), banned) {
			t.Errorf("the line names a repository auth mode (%q): %q", banned, authLine(p.lines))
		}
	}

	// An auth no source answers: the key stays and the line names it to delete,
	// so nothing is carried away on a value this release cannot place.
	const unknownFile = "version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"agent: { auth: saml }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	dir2 := checkoutsAt(t, filepath.Join(t.TempDir(), "api2"), unknownFile, origin)
	remembered2 := map[string]string{
		localcfg.CheckoutIdentity{Provider: "github", Repo: "acme/api"}.Key(): dir2,
	}
	p2 := &liftPlan{authRemoval: true, lc: lc, remembered: remembered2}
	p2.nameRepo(lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(unknownFile)}, nil)
	if !strings.Contains(authLine(p2.lines), "delete agent.auth from fugaro.yaml") {
		t.Fatalf("an auth no source answers did not get the delete line: %q", p2.lines)
	}
	if len(p2.authEdits) != 0 {
		t.Errorf("the read recorded an edit for a value no source answers: %+v", p2.authEdits)
	}
	p2.applyAuthEdits()
	if got := config.RetiredAuthOf([]byte(convergeRead(t, filepath.Join(dir2, repoNoticeYAMLFile)))); got != "saml" {
		t.Errorf("the key a source cannot answer was carried away (%q): the file no longer writes agent.auth", got)
	}
}

// TestUpdatePlanOnlyOnlyNames: a planning run writes nothing anywhere, so it
// takes no key out of a checkout and claims no removal — it names the retired
// key the way every other door does. A run that said "removed" without editing
// the file is the bug this task is about, one door over.
func TestUpdatePlanOnlyOnlyNames(t *testing.T) {
	_, _ = liftStillWrittenRig(t, "acme/other")
	const origin = "https://github.com/acme/other.git"
	dir := checkoutsAt(t, filepath.Join(t.TempDir(), "other"), retiredAuthCheckoutFile, origin)
	checkoutsRemember(t, initProjectName, dir, origin)

	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "aurora\n", "update", "--plan-only")
	if err != nil {
		t.Fatalf("fugaro update --plan-only stopped (exit %d):\n%s\n%s", ExitCode(err), out, errOut)
	}
	path := filepath.Join(dir, repoNoticeYAMLFile)
	if strings.Contains(out, "removed agent.auth from fugaro.yaml") {
		t.Errorf("a planning run claimed a removal it did not make:\n%s", out)
	}
	if !strings.Contains(out, "acme/other: agent.auth ") {
		t.Errorf("a planning run did not name the retired key at all:\n%s", out)
	}
	if got := config.RetiredAuthOf([]byte(convergeRead(t, path))); got != "oauth" {
		t.Errorf("a planning run wrote the checkout (%q):\n%s", got, convergeRead(t, path))
	}
}

// TestTheRemovalThatCouldNotBeWrittenStillNamesTheCredential: the write of the
// removal can fail — the checkout is gone between the read that decided the
// line and the execution pass that writes it — and the line then says the key is
// still there and what to do by hand, naming what its value became all the
// same: the migration is done whether or not the file was rewritten, so the
// person is told the one thing the removal's own line tells.
func TestTheRemovalThatCouldNotBeWrittenStillNamesTheCredential(t *testing.T) {
	lc := parseLocalConfig(t, routingMigrateLocalYAML)
	const origin = "https://github.com/acme/api.git"
	dir := checkoutsAt(t, filepath.Join(t.TempDir(), "api"), retiredAuthCheckoutFile, origin)
	remembered := map[string]string{
		localcfg.CheckoutIdentity{Provider: "github", Repo: "acme/api"}.Key(): dir,
	}
	repo := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(retiredAuthCheckoutFile)}

	p := &liftPlan{authRemoval: true, lc: lc, remembered: remembered}
	p.nameRepo(repo, nil)
	if len(p.authEdits) != 1 {
		t.Fatalf("the read recorded %d edits, want the one checkout to rewrite", len(p.authEdits))
	}
	// The credential the removal line names, which the failed write has to name
	// too: the migration is done whatever the file says.
	const names = "its runs go out on "
	removal := authLine(p.lines)
	i := strings.Index(removal, names)
	if i < 0 {
		t.Fatalf("the removal line does not name the credential: %q", removal)
	}
	became := removal[i+len(names):]

	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("removing the checkout: %v", err)
	}
	p.applyAuthEdits()

	line := authLine(p.lines)
	want := "acme/api: agent.auth is still in fugaro.yaml"
	if !strings.HasPrefix(line, want) {
		t.Fatalf("the failed-write line = %q, want it to start %q", line, want)
	}
	if !strings.Contains(line, names+became) {
		t.Errorf("the failed-write line does not name the credential the removal line names (%q): %q", became, line)
	}
	if !strings.Contains(line, "delete the key by hand") {
		t.Errorf("the failed-write line does not say what to do: %q", line)
	}
}

// authLine is the one line of lines that is about the retired agent.auth, "" if
// there is none: the removal and the delete are both about it and nothing else
// a repository's file earns is.
func authLine(lines []string) string {
	for _, l := range lines {
		if strings.Contains(l, "agent.auth") {
			return l
		}
	}
	return ""
}
