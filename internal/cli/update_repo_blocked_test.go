package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// convergeLegacyYAML is acme/app with a key 0.7.0 removed (workflows.*.base):
// the file /fugaro:setup wrote before the base-image migration and the owner
// never cleaned up. It is *invalid* — the strict reader refuses the line — so
// the repository stage stops needs-you and the checkout it belongs to is not
// onboarded again by this run.
const convergeLegacyYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n" +
	"  app: { base: server, commands: { build: sh build.sh, test: sh test.sh } }\n"

// TestUpdateConvergesPastAnInvalidCheckoutFugaroYAML (#1836): a checkout whose
// default-branch fugaro.yaml still carries a key 0.7.0 removed stops the
// repository stage — the user's to fix, `fugaro validate` — and the checkout's
// own local steps (the pin in .claude/settings.json and the plugin in Claude
// Code) read that file nowhere, so the run must still reach them. The plugin
// install is the one the HARD RULE is about here: it is the step that clears
// the line every command prints ("the installed Fugaro plugin is X but
// .claude/settings.json pins Y: run fugaro update"), so a run that never
// reaches it leaves the reader of that line in a loop with no way out.
//
// The stages that publish the installation (rules, policy, layer) stay behind
// the repository stage, and this test pins that too: what they publish is what
// admits every cloud run of the project, and a run with a stage left for the
// user does not write it (accounts_add_converge_test.go's F1).
//
// Mutation (run, restore): drop Checkout's pastStops row (initflow/stage.go)
// and this test fails at the first assertion on the checkout stage — it is
// blocked, the pin and the plugin never move, and the local plugin stays on
// the previous release.
func TestUpdateConvergesPastAnInvalidCheckoutFugaroYAML(t *testing.T) {
	r := newConvergeRigYAML(t, v7Node(), convergeLegacyYAML)
	currentRelease(t)
	// The line is once per process and this test is about the process's only
	// one: an earlier test's run may have spent it.
	skillWarned.Store(false)
	t.Cleanup(func() { skillWarned.Store(false) })

	// The fixture is the issue's state: Claude Code holds the previous
	// release's plugin while the checkout pins this one's, which is the line
	// doctor and every command warn about.
	if got := claudeListVersion(t, r); got != convergePrev {
		t.Fatalf("the fixture's installed plugin is %q, want %q", got, convergePrev)
	}

	// The owner's own terminal, which is what confirms the steps the run asks
	// about now the flag that stood in for it is gone (T11).
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the run reported success while the checkout's own fugaro.yaml is invalid:\n%s", out)
	}
	account := reportLines(out + newestLog(t, "update"))

	// The checkout's file is still the user's to fix, and the run leaves them
	// the command that says how.
	if l := stepLineOf(account, initflow.Repository); !strings.HasPrefix(l, markLeft) {
		t.Errorf("the repository stage's line is %q, want a step left for the user: the invalid file is the user's to fix\n%s", l, out)
	}
	if !strings.Contains(out, "fugaro validate") {
		t.Errorf("the run does not leave the invalid fugaro.yaml for the user:\n%s", out)
	}

	// The checkout's own step ran: what reads the repository of this stage is
	// its cloud step, and the stage says in its own line that it dropped it
	// rather than waiting behind the stop (pastStops). The plugin install is
	// the plugin stage's, ahead of the repository stage, and it is what the
	// user's stuck line is about.
	if l := stepLineOf(account, initflow.Checkout); l == "" {
		t.Errorf("the checkout stage has no line of its own: it is waiting behind the repository stage, whose stop its own step runs past\n%s", out)
	}
	// The stages that publish the installation are not reached, and that is
	// the deliberate other half: a run with a stage left for the user does not
	// write what admits its runs.
	for _, name := range []string{initflow.Rules, initflow.Policy, initflow.Layer} {
		if l := stepLineOf(account, name); l != "" {
			t.Errorf("the %s stage acted behind a stage left for the user: it publishes installation state, and a run that is not converged does not publish what admits its runs\n%q\n%s", name, l, out)
		}
	}
	if got := out + newestLog(t, "update"); !waitsFor(got, initflow.Repository) {
		t.Errorf("the run does not say the stages behind the repository stage wait for it:\n%s", out)
	}

	// The plugin install ran — the step the HARD RULE is about — and Claude
	// Code's own list is this release's afterwards.
	if calls := r.claude.Changes(t); len(calls) == 0 {
		t.Errorf("the run never ran claude to install the plugin:\n%s", out)
	}
	if got := claudeListVersion(t, r); got != convergeRelease {
		t.Errorf("Claude Code lists the plugin as %q after fugaro update, want %q: the checkout stage never installed it\n%s", got, convergeRelease, out)
	}

	// And the line the user is stuck on is said after the run, never before it.
	staleLineWaitsForTheRun(t, out+errOut)
}

// TestUpdateDoesNotBuildFromACheckoutFileTheRunDidNotOnboard (#1836, review):
// a working tree whose fugaro.yaml is valid but not the default branch's (an
// edit not merged yet) is never what an update builds from. The walk reads
// every repository at its own default branch, so such a checkout no longer
// stops the repository stage or the stages behind it (0.32.1: it left a whole
// installation's job images on the previous base); the repository is onboarded
// from the default branch's file, the run succeeds, and no job image is built
// from the working tree's edit.
//
// The fixture is that drift: the default branch holds refreshYAML and the
// working tree holds the same file with one workflow's build command changed.
//
// Mutation (run, restore): make the walk read the working tree's file instead
// of the default branch's and the edit reaches Cloud Build, so the last check
// fails.
func TestUpdateDoesNotBuildFromACheckoutFileTheRunDidNotOnboard(t *testing.T) {
	r := newConvergeRigYAML(t, v7Node(), refreshYAML)
	currentRelease(t)
	skillWarned.Store(false)
	t.Cleanup(func() { skillWarned.Store(false) })
	checkoutFile(t, filepath.Join(r.root, "fugaro.yaml"), strings.Replace(refreshYAML, "build: sh build.sh", "build: sh build2.sh", 1))

	fakeTerminal(t)
	out, _, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("the run failed over a checkout whose fugaro.yaml is not the default branch's, which the walk never reads: %v\n%s", err, out)
	}
	rows := stageRows(out + newestLog(t, "update"))
	if got := rows[initflow.Repository].word; got == "left for you" {
		t.Fatalf("the repository stage is %q: a checkout on another file must not hold it back\n%s", got, out)
	}
	if got := claudeListVersion(t, r); got != convergeRelease {
		t.Errorf("Claude Code lists the plugin as %q after the run, want %q\n%s", got, convergeRelease, out)
	}
	if built := fmt.Sprintf("%+v", r.builder.specs); strings.Contains(built, "build2.sh") {
		t.Errorf("a job image was built from the working tree's unmerged edit: %s\n%s", built, out)
	}
}

// TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile (#1836,
// review; D3644, F13): a repository the repository stage holds is left exactly
// as it was by every stage behind it — the checkout stage's cloud step builds
// no job image for it — while the project's other repositories converge in the
// same run. Before D3644 one repository's refusal was the run's, and the whole
// project kept the images of the release behind it.
//
// The fixture is a project with two repositories (anywhereRig: acme/app, the
// checkout this run is in, and acme/sandbox), with the checkout's recorded
// GitHub App ID removed: nothing about the file is wrong, so the repository
// stage's own Check is Todo, and the stop is the ID, asked for at the apply
// with no answer at the terminal (T11).
//
// What this pins is both halves of F13's sentence: the held repository is
// still not built — not one of its workflows reaches Cloud Build, and the
// checkout stage's own line for it says its job images are not refreshed here
// — while the project's other repositories converge in the same run, with no
// image built for any of them (a repository runs no derived image of its own:
// D3817, which retired the rebuild this test once pinned). The held repository
// is neither a success (the owner owes the ID) nor a failure (the project's
// other repositories converged).
//
// Mutation (run, restore): make a held repository a failure again (return the
// error from initflow's turnOf instead of a held stop) and the run stops the
// whole project at it, so the sibling's stages behind it never run; drop the
// held arm from the checkout stage's placeFor and its line stops saying the
// held repository's images are left alone.
func TestUpdateDoesNotBuildPastARepositoryStopThatIsNotAboutTheFile(t *testing.T) {
	r := newAnywhereRig(t, v7Node())
	currentRelease(t)
	skillWarned.Store(false)
	t.Cleanup(func() { skillWarned.Store(false) })
	dropAppID(t, r.convergeRig)

	fakeTerminal(t)
	isolateGateCredentials(t)
	out, _, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("the run reported success while the repository stage held a repository for the owner:\n%s", out)
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Fatalf("the run is exit %d, want %d: a held repository is the owner's to clear, and never a failure of the whole update\n%s",
			got, ExitUserError, out)
	}
	account := reportLines(out + newestLog(t, "update"))

	// The stop is one repository's, in the report's own left-for-you words, and
	// the line under it says which repository and what is missing.
	if l := stepLineOf(account, initflow.Repository); !strings.HasPrefix(l, markLeft) {
		t.Fatalf("the repository stage's line is %q, want a step left for the owner: one repository is held and the run goes on\n%s", l, out)
	}
	held := "held for you (repository): " + anywhereApp + ": "
	if !strings.Contains(out, held) || !strings.Contains(out, "GitHub App ID") {
		t.Fatalf("the run does not hold %s for the missing GitHub App ID:\n  want %q\n%s", anywhereApp, held, out)
	}

	// The stages behind the repository stage ran, for the other repository: the
	// checkout stage has a line of its own in this run, and the sibling's image
	// is rebuilt below.
	if l := stepLineOf(account, initflow.Checkout); l == "" {
		t.Errorf("the checkout stage has no line of its own: one held repository stops nothing behind it (D3644)\n%s", out)
	}
	if got := out + newestLog(t, "update"); waitsFor(got, initflow.Repository) {
		t.Errorf("the run says the stages behind the repository stage wait for it: a held repository waits for nobody\n%s", out)
	}

	// The held repository is left as it was — the checkout stage's own line for
	// it says its job images are not refreshed here, and none of its workflows
	// reaches Cloud Build.
	if got := strings.Join(account, "\n"); !strings.Contains(got, anywhereApp+": needs you: held for you in this run, so its job images are not refreshed here") {
		t.Errorf("the checkout stage does not leave %s's job images alone:\n%s", anywhereApp, out)
	}
	for _, s := range r.builder.specs {
		if s.Workflow == "app" || s.Workflow == "api" {
			t.Errorf("a job image of the held repository reached Cloud Build: %+v\n%s", s, out)
		}
	}
	// ...and none reaches Cloud Build for any repository: a repository runs no
	// derived image of its own any more (D3817), so a held repository strands
	// nothing of the project's images behind it.
	if len(r.builder.specs) != 0 {
		t.Errorf("the run submitted job image build(s) with a repository held, want none: a repository runs no derived image of its own (D3817)\n%+v\n%s",
			r.builder.specs, out)
	}

	// The plugin stage is ahead of the repository stage and is this machine's
	// own, so the user's stuck plugin line is cleared whatever the repository
	// stage held.
	if got := claudeListVersion(t, r.convergeRig); got != convergeRelease {
		t.Errorf("Claude Code lists the plugin as %q after the run, want %q: the plugin stage's own install is ahead of the repository stage\n%s", got, convergeRelease, out)
	}
	// And nothing this stage did sends the user to a second command: the fix a
	// held repository carries names the one door, never a command beside it,
	// which is what the HARD RULE forbids.
	if i := strings.Index(out, "fugaro upgrade"); i >= 0 {
		t.Errorf("the run sends the user to a second command for the checkout:\n%s", out[i:])
	}
}

// dropAppID removes the checkout's repository's recorded GitHub App ID from the
// local config this run reads, both copies of it (the rig's own and the project
// file the CLI reads), so the repository stage has to ask for it at the apply
// rather than read it: a stop over no file at all. It is the checkout's line it
// rewrites, and a sibling's own recorded ID is left alone: this fixture's
// project has two repositories, and only the one this run is in is the stop's
// subject.
func dropAppID(t *testing.T, r *convergeRig) {
	t.Helper()
	const recorded = `acme/app: { provider: github, workflows: [app, api], github_app_id: "12345" }`
	const without = `acme/app: { provider: github, workflows: [app, api] }`
	for _, path := range []string{r.cfg, filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out := strings.Replace(string(data), recorded, without, 1)
		if out == string(data) {
			t.Fatalf("the fixture's local config records no GitHub App ID to remove: %s", path)
		}
		if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestUpdatePluginLineDoesNotReadCurrentWhileTheInstallIsBehind (#1836c): the
// staleness line and the plugin stage's line are about the two halves of the
// plugin — the copy Claude Code holds and the pin in .claude/settings.json —
// and on a checkout whose pin is already this release's they used to read one
// current and the other stale on the same run: the stage said "No changes: ...
// pins the plugin to vX" while every command warned that the installed copy
// was the release behind. The pin's half is not the whole truth, the line
// carries the half that is behind, and since U1 of
// docs/plugin-user-scope/implementation-plan.md the stage that says it is the
// one that installs it — the step the line used to point at was the checkout
// stage's and is this stage's own.
func TestUpdatePluginLineDoesNotReadCurrentWhileTheInstallIsBehind(t *testing.T) {
	// The machine's own fugaro: this is the line a person's update reads, and
	// the plugin stage maintains this machine's plugin for the binary a release
	// installed, not for a copy under a temporary directory (PL1 of
	// docs/release-safety-audit, O3).
	installedBinary(t)
	r := newConvergeRigYAML(t, v7Node(), convergeLegacyYAML)
	currentRelease(t)
	skillWarned.Store(false)
	t.Cleanup(func() { skillWarned.Store(false) })
	// A previous run moved the pin; the install it asked for did not happen
	// (the state pluginFirstRun warns about), which the fake's claude keeps in
	// the list the plugin stage's step reads.
	checkoutFile(t, r.settings, wiredAt("v"+convergeRelease))

	// The stage's own check is the line #1836c is about — the run's plan line
	// and `fugaro update --plan-only` print it — and it may not read as current
	// while Claude Code's own copy is the release behind: it has both versions
	// in it, the copy Claude Code holds and the one this stage installs. Read
	// before the run, which is the state the line is about (the install this
	// stage makes is what the run then does).
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	st, ok := stageNamed(initStages(e), initflow.Plugin)
	if !ok {
		t.Fatalf("fugaro update registers no %s stage: %v", initflow.Plugin, namesOf(initStages(e)))
	}
	status, cerr := st.Check(t.Context())
	if cerr != nil {
		t.Fatal(cerr)
	}
	if status.State != initflow.Todo || !strings.Contains(status.Detail, convergePrev) || !strings.Contains(status.Detail, convergeRelease) {
		t.Errorf("the plugin stage's check reads %s %q, want the copy Claude Code holds (%s) and the one this stage installs (%s) in it", status.State, status.Detail, convergePrev, convergeRelease)
	}

	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the run reported success while the checkout's own fugaro.yaml is invalid:\n%s", out)
	}
	account := reportLines(out + newestLog(t, "update"))
	if l := stepLineOf(account, initflow.Plugin); !strings.HasPrefix(l, markDone) {
		t.Fatalf("the plugin stage's step is %q, want the stage that acts: the pin is already this release's and Claude Code's own copy is the release behind\n%s", l, out)
	}
	// The line that names what it installed is the stage's own step, which the
	// run reports beside its rows: --json carried it as the stage's detail, and
	// a run that reaches the stages is the person's own now (T11), so it is
	// read off the account the run prints and logs.
	if detail := out + errOut + newestLog(t, "update"); !strings.Contains(detail, "installed "+convergeRelease) {
		t.Errorf("the run's account does not name the install of %s that #1836c's line is about:\n%s", convergeRelease, out)
	}

	// The other half of #1836c: the line and the run agree — the run is the step
	// the line names, and it did the install.
	if got := claudeListVersion(t, r); got != convergeRelease {
		t.Errorf("Claude Code lists the plugin as %q after the run, want %q\n%s", got, convergeRelease, out)
	}
	staleLineWaitsForTheRun(t, out+errOut)
}

// staleLineWaitsForTheRun is #1836b: the staleness line, when the run prints
// one at all, comes after the run's own account of the plugin and never before
// it. Printed first it is the door that clears the staleness sending the
// reader to itself over a step of its own that has not run yet, and it is the
// one line a run could not clear however often it was run. The fixture's fake
// claude leaves Claude Code's own record alone, so what is left to say at the
// end is still said: the point of the assertion is when.
//
// account is the run whole (its screen and its stderr), and not the stderr
// alone: the line prints on stderr at the end, and the account of the install
// it must come after is the run's own, which is stdout's. With the pin left in
// place (U6a) the line is printed on runs whose account of the plugin is on
// stdout, which is where the two halves are read together.
func staleLineWaitsForTheRun(t *testing.T, account string) {
	t.Helper()
	line := staleWarnings(account)
	if line == "" {
		return
	}
	install := strings.Index(account, "installed "+convergeRelease)
	if install < 0 {
		t.Fatalf("the run never said it installed the plugin:\n%s", account)
	}
	if i := strings.Index(account, line); i < install {
		t.Errorf("fugaro update printed the staleness line before the run that clears it: %q\n%s", line, account)
	}
}

// stageRow is one stage's row in the run's plan view: the word its state
// prints and the row whole, stage name and reason with it.
type stageRow struct{ word, line string }

// stageRowRE matches one plan-view row: the state's mark, the word the converge
// gives that state, the stage's name column and the reason after it. It is
// anchored on the word and reads the name column, not a plain substring: the
// name is padded by %-16s and a stage's reason names other stages ("project
// aurora" is one), so a test asking which stages a run reached must not read a
// reason as a stage. The words are initflow's stateLabel, longest first.
var stageRowRE = regexp.MustCompile(`^  \S (done|changed|will do|waiting for billing|billing pending|waiting|left for you|skipped|failed) +(\S+)(?: +(.*))?$`)

// stageRows is the run's own account of its stages, keyed by the stage's name:
// the plan-view rows, which a run that is not --plan-only keeps in its log and
// a --plan-only run shows on the screen (loop.view). It is where a test reads a
// stage's state now that no flag confirms a step: --json confirms none (T11,
// docs/no-prompt-policy), so a run that reaches the stages at all is the
// person's own, and the account to read beside it is this one.
func stageRows(all string) map[string]stageRow {
	rows := map[string]stageRow{}
	for _, l := range reportLines(all) {
		m := stageRowRE.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		rows[m[2]] = stageRow{word: m[1], line: strings.TrimSpace(l)}
	}
	return rows
}

// runJSONObject is the run's own --json object out of a command's stdout. It is
// not the whole of it: the policy stage's confirm and the line recording the
// generation it wrote go to the command's stdout rather than to the run's
// writer (budget.go's confirmTyped, init_policy_migrate.go's record), so a run
// that publishes a node prints them ahead of the object. The object is the
// last document on the stream, and it is the one this asks for.
func runJSONObject(t *testing.T, out string) string {
	t.Helper()
	i := strings.Index(out, "{\n")
	if i < 0 {
		t.Fatalf("no JSON object on the run's stdout:\n%s", out)
	}
	return out[i:]
}

// staleWarnings is every staleness line in a run's output, "" when there is
// none: the sentence a stale line carries, so a test reads the warning and not
// some other mention of the plugin.
func staleWarnings(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "warning: the installed Fugaro plugin") || strings.HasPrefix(line, "warning: the Fugaro plugin") {
			return line
		}
	}
	return ""
}

// claudeListVersion is what the fake claude answers `plugin list --json` with:
// Claude Code's own record of the installed Fugaro plugin, which is what the
// checkout stage's plugin step reads to decide whether the install is behind
// and rewrites when it installs one.
func claudeListVersion(t *testing.T, r *convergeRig) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.claude.Dir, "plugins.json"))
	if err != nil {
		t.Fatalf("%v", err)
	}
	var list []struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatalf("%v: %s", err, data)
	}
	for _, p := range list {
		if p.ID == pluginwire.PluginID {
			return p.Version
		}
	}
	return ""
}
