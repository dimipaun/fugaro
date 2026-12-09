package cli

// update_retired_auth_file_test.go is issue #5124's own test: `fugaro update`
// does what its sentence about the retired `agent.auth` says it does — it takes
// the key out of the checkout this machine holds and reports what its value
// became in one line, or names the file to delete where it holds no checkout.
// The removal is the lift step's (update_retired_auth_file.go); the two tests at
// the end drive it through the door, the one at the top through the step.

import (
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

// TestUpdateTakesTheRetiredAuthFromTheCheckout is the acceptance over the door
// this machine holds the repository's checkout on: one `fugaro update` takes
// `agent.auth` out of the checkout's fugaro.yaml, says in one line what its
// value became (the account ada, the credential and never a repository auth
// mode), and a second update finds no key and says nothing about it.
func TestUpdateTakesTheRetiredAuthFromTheCheckout(t *testing.T) {
	lc := parseLocalConfig(t, routingMigrateLocalYAML)
	const origin = "https://github.com/acme/api.git"
	dir := checkoutsAt(t, filepath.Join(t.TempDir(), "api"), retiredAuthCheckoutFile, origin)
	remembered := map[string]string{
		localcfg.CheckoutIdentity{Provider: "github", Repo: "acme/api"}.Key(): dir,
	}
	path := filepath.Join(dir, repoNoticeYAMLFile)
	repo := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(retiredAuthCheckoutFile)}

	p := &liftPlan{authRemoval: true, write: true, lc: lc, remembered: remembered}
	p.nameRepo(repo, nil)
	line := authLine(p.lines)
	if !strings.HasPrefix(line, "acme/api: removed agent.auth from fugaro.yaml: its runs go out on the account ") {
		t.Fatalf("the removal line = %q, want a line saying what the value became", line)
	}
	if got := config.RetiredAuthOf([]byte(convergeRead(t, path))); got != "" {
		t.Errorf("the checkout still writes the retired agent.auth (%q):\n%s", got, convergeRead(t, path))
	}

	// The second update, over the file the first one left: no key, no line.
	second := &liftPlan{authRemoval: true, write: true, lc: lc, remembered: remembered}
	second.nameRepo(repo, nil)
	if got := authLine(second.lines); got != "" {
		t.Errorf("the second update still names the key: %q", got)
	}
}

// TestUpdateTakesTheRetiredAuthFromTheCheckoutThroughTheDoor runs the whole
// `fugaro update` over a project that lists a repository this machine holds a
// checkout of, whose file still writes the retired `agent.auth`: the door takes
// it out of the checkout and reports what its value became, the same removal the
// step makes when it is driven directly.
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

// TestUpdateNamesTheFileToDeleteWithNoCheckout: a repository this machine holds
// no checkout of is one whose file cannot be reached, so the line names the
// file and the key to delete instead. The repository's default-branch bytes
// decide it — a branch that no longer writes the key earns no line.
func TestUpdateNamesTheFileToDeleteWithNoCheckout(t *testing.T) {
	lc := parseLocalConfig(t, routingMigrateLocalYAML)
	repo := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(retiredAuthCheckoutFile)}

	p := &liftPlan{authRemoval: true, write: true, lc: lc, remembered: map[string]string{}}
	p.nameRepo(repo, nil)
	want := "acme/api: delete agent.auth from fugaro.yaml: a repository has no auth mode any more"
	if got := authLine(p.lines); got != want {
		t.Fatalf("the no-checkout line = %q, want %q", got, want)
	}

	// A branch that writes no key: nothing is owed.
	clean := lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(routingMigrateLocalYAML)}
	none := &liftPlan{authRemoval: true, write: true, lc: lc, remembered: map[string]string{}}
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

	p := &liftPlan{authRemoval: true, write: true, lc: lc, remembered: remembered}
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
	p2 := &liftPlan{authRemoval: true, write: true, lc: lc, remembered: remembered2}
	p2.nameRepo(lift.Repo{Repo: "acme/api", Provider: "github", Config: []byte(unknownFile)}, nil)
	if !strings.Contains(authLine(p2.lines), "delete agent.auth from fugaro.yaml") {
		t.Fatalf("an auth no source answers did not get the delete line: %q", p2.lines)
	}
	if got := config.RetiredAuthOf([]byte(convergeRead(t, filepath.Join(dir2, repoNoticeYAMLFile)))); got != "saml" {
		t.Errorf("the key a source cannot answer was carried away (%q): the file no longer writes agent.auth", got)
	}
}
