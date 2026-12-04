package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// cascadeCLI is the fugaro.yaml a repository asking for the cascade writes:
// agent.auth: cascade and nothing else about it. What the cascade is *for* is
// the operator's answer (O2) and lives in the project policy, never here.
const cascadeCLI = `version: 1
project: aurora
git: { provider: github }
agent:
  auth: cascade
  model: claude-sonnet-5-5
  models: { background: claude-haiku-4-5 }
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
`

// cascadePolicy is the published policy that turns the cascade on for aurora's
// cascade workflows: O3's spelling, routing.claude.via, which needs no provider
// route while tier C for Claude is off (C3.6). The version is the one this
// binary's reader expects, read from the package rather than restated.
func cascadePolicy() string {
	return fmt.Sprintf(`{"version":%d,"allow_repos":["*"],"routing":{"claude":{"via":"cascade"}}}`, projectpolicy.Version)
}

// cascadePolicyWithMode is cascadePolicy with the policy's own budget node,
// whose mode is the one the runner overlays onto the installation's ceiling
// (runner.policyCeiling). A policy that carries a budget must name a mode
// (projectpolicy.validBudget), so this is the shape a mode arrives in when the
// project config's own ceiling names none.
func cascadePolicyWithMode(mode string) string {
	return fmt.Sprintf(`{"version":%d,"allow_repos":["*"],"routing":{"claude":{"via":"cascade"}},"budget":{"mode":%q}}`, projectpolicy.Version, mode)
}

// cascadePolicyAllowList is the policy a project that really serves cascade
// runs publishes: O3's switch, and the model allow-list the credentials service
// holds every call of such a run to (the owner's ruling of 2026-10-22 — the
// service refuses a project that publishes none, `fugaro validate` reports it
// to the author (cascadeProblems), the launch refuses it before a job starts
// (cascadeLaunchRefusal) and the run refuses it in bootstrap (runner's
// applyRouting)). A policy that carries a budget block must
// name a mode (projectpolicy.validBudget), so the allow-list never arrives
// alone: the mode is the caller's, because the node's mode is a layer the
// gateway rule and the run's own merge judge, and a test about either has to
// spell the one it needs. The models are the ones cascadeLaunchYAML pins, which
// is what a project serving that repository would list.
func cascadePolicyAllowList(mode string) string {
	return fmt.Sprintf(`{"version":%d,"allow_repos":["*"],"routing":{"claude":{"via":"cascade"}},`+
		`"budget":{"mode":%q,"allowed_models":["claude-sonnet-5-5"]}}`, projectpolicy.Version, mode)
}

// cascadePolicyViaDirect is a policy whose switch is written with the value
// D1b made the default: via: direct, an explicit "no route", which names the
// direct path rather than leaving the block out. It is a *written* switch that
// does not turn the cascade on, which is the shape a reader that asks only
// "is a via written here?" mistakes for the cascade's own.
func cascadePolicyViaDirect() string {
	return fmt.Sprintf(`{"version":%d,"allow_repos":["*"],"routing":{"claude":{"via":"direct"}}}`, projectpolicy.Version)
}

// cascadePolicyViaAuto is the other value O3 left exactly as it was: via: auto
// routes the Claude IDs the list names through the provider entry that claims
// them (D1a/D1b — the entry, its claim and its written allow_data_to are all
// here, so CheckRouting accepts the switch). It is a policy an installation may
// really publish, it is not the cascade, and every run of an aurora repository
// under it still has no credentials cascade.
func cascadePolicyViaAuto() string {
	return fmt.Sprintf(`{"version":%d,"allow_repos":["*"],`+
		`"providers":{"openrouter-claude":{"kind":"anthropic-compat","base_url":"https://openrouter.ai/api/v1",`+
		`"auth":"bearer","secret":"openrouter-claude-key","models":["anthropic/claude-sonnet-5.5"],"allow_data_to":["*"]}},`+
		`"routing":{"claude":{"via":"auto","models":["claude-sonnet-5-5"]}}}`, projectpolicy.Version)
}

// cascadeOtherProject points this machine at a *different* installation —
// writeProject's config for name, with its own database — and publishes policy
// in it. The selected project config is then real, readable, and publishes the
// cascade switch for its own runs, while the file being validated is aurora's:
// the state a repository's author is in when their laptop is set up for another
// project. Nothing about the other project's ceiling or switch is the file's.
func cascadeOtherProject(t *testing.T, name, policy string) {
	t.Helper()
	db := gcpfake.NewRTDB(t)
	path := writeProject(t, name, "proj-9")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("budget: { mode: observe, per_run_usd: 5, rtdb_url: " + db.URL + " }\n" +
		"endpoints: { no_auth: true }\n"); err != nil {
		t.Fatal(err)
	}
	db.Set("fugaro/project", name)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), json.RawMessage(policy))
	t.Setenv("FUGARO_CONFIG", path)
}

// TestValidateReadsTheGatewayModeFromThePolicyNode: the mode the gateway rule
// is judged over is the *run's*, and the run's ceiling is not the project
// config's alone. The runner overlays the published policy node's budget.mode
// onto the environment ceiling before the file is merged over the two
// (internal/runner/policy.go's policyCeiling, where the node replaces the
// ceiling's mode and not merely tightens it — "the mode is the key this
// matters most for"), and this command already reads that same node for O2.
//
// So a project whose owner sets the mode in the policy alone — the project
// config's ceiling names none, which is the state a policy published for its
// mode leaves behind — is an installation whose every cascade run has the
// gateway on: reading the ceiling without the node refused the file with
// "budget.mode is not set", for a run that observes.
//
// Mutation (run, restored): judge policy.Merge(ceilingLayer(lc),
// runner.FileLayer(cfg)) without the node's mode — this fails on that
// refusal, and the mode the node set is the only thing that changes.
func TestValidateReadsTheGatewayModeFromThePolicyNode(t *testing.T) {
	f := newLaunchBudget(t, "off")
	// The allow-list comes with the mode: what this test is about is the mode
	// the node overlays, and a node without the list would be refused for that
	// instead (TestValidateRefusesCascadeWithoutAllowList).
	publishPolicy(t, f, cascadePolicyAllowList("observe"))
	out, errOut, err := execute(t, "validate", pinnedFile(t, cascadeCLI))
	if err != nil {
		t.Fatalf("a cascade file whose policy sets the mode was refused: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, "needs the budget gateway") {
		t.Errorf("the gateway rule was judged without the policy node's mode:\n%s%s", out, errOut)
	}
}

// TestValidateOfflineHelpNamesThePolicyRead: --offline's help promised the runs
// bucket alone ("never read the runs bucket: resolve against the cached project
// layer, if any") while the flag now keeps the published policy out of reach as
// well — and for a cascade file that is the difference between O2's switch being
// read and the file being refused unproven. The usage string is what `fugaro
// validate --help` prints and what the generated CLI reference's row repeats
// (website/content/cli-reference.md, rendered by internal/clidoc/cliref and written
// by `go run ./ee/clidoc`), so both are read here: a
// reader who takes the old sentence for the whole flag reads --offline as a way
// to skip the bucket and still get a verdict, not as the state that refuses
// their cascade workflow.
//
// Mutation (run, restored): restore the old usage string — the flag's own arm
// and the reference's row both fail, the second naming the row it read.
func TestValidateOfflineHelpNamesThePolicyRead(t *testing.T) {
	fl := newValidateCmd().Flags().Lookup("offline")
	if fl == nil {
		t.Fatal("validate carries no --offline flag: this scan no longer reads it")
	}
	if !strings.Contains(fl.Usage, "policy") {
		t.Errorf("validate's --offline help does not name the published policy the flag also keeps out of reach: %q", fl.Usage)
	}

	ref := readDoc(t, "website/content/cli-reference.md")
	section := between(ref, "## `fugaro validate`", "\n## `")
	if section == ref || strings.TrimSpace(section) == "" {
		t.Fatal("website/content/cli-reference.md carries no `fugaro validate` section: the reference moved and this scan no longer reads it")
	}
	row := between(section, "| `--offline` |", "\n")
	if row == section {
		t.Fatal("the reference's validate section carries no `--offline` row: the row moved and this scan no longer reads it")
	}
	if !strings.Contains(row, "policy") {
		t.Errorf("the generated reference's --offline row does not name the published policy (regenerate with `go run ./ee/clidoc` after the flag's help changes): %q", row)
	}
}

// TestValidateRefusesCascadeWithBudgetOff is where a cascade workflow whose
// budget is off is answered now: at the key the word was written at, with the
// one text every door refuses it with (AB2, D3022) — not at agent.auth, which
// is where the gateway rule answered it while a mode could leave a cascade run
// with nothing to carry its calls.
//
// What C1.19 asked for is what the vocabulary carries from here: there is always
// a budget, a mode left unset is observe, and observe accounts for a cascade
// run's calls exactly as enforce does — so a file that writes no mode is a
// cascade workflow whose gateway is on, which is the second half of this test
// and the state `fugaro setup` leaves an installation in. A check that still
// read the empty mode as off refused exactly that file.
//
// Mutation (run, restored): rank the word in policy.ValidMode again — the file
// is admitted, and the first half reads a valid verdict for a repository whose
// runs have no accounting path.
func TestValidateRefusesCascadeWithBudgetOff(t *testing.T) {
	f := newLaunchBudget(t, "observe")
	publishPolicy(t, f, cascadePolicyAllowList("observe"))
	path := pinnedFile(t, strings.Replace(cascadeCLI, "workflows:", "budget: { mode: off }\nworkflows:", 1))
	out, _, err := execute(t, "validate", path)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit = %d, want %d (out %q, err %v)", ExitCode(err), ExitUserError, out, err)
	}
	for _, want := range []string{"budget.mode", policy.ModeOffRefusal} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "needs the budget gateway") {
		t.Errorf("the file was refused for the gateway, which no mode leaves off any more:\n%s", out)
	}

	// The key left out is not the word: the same file without it runs under the
	// installation's mode, and an installation that writes none observes.
	out, errOut, err := execute(t, "validate", pinnedFile(t, cascadeCLI))
	if err != nil {
		t.Fatalf("a cascade file that writes no mode was refused: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "is valid") {
		t.Fatalf("the file that writes no mode was not valid:\n%s\n%s", out, errOut)
	}
}

// The test that stood here — TestValidateCascadeSwitchReasonNeverBlamesTheGateway,
// which asked validate's line for a cascade run under a budget whose mode is off
// to name the credentials service and to assert no halt — is gone with the mode
// (AB1b, D3009): runner.GatewayOn answers true for a cascade run in every mode,
// so no mode leaves one without a gateway, the switch reaches every cascade run
// that a mode could describe, and the cascade arm of routingInertWhy's
// RoutingInertNoGateway case is a line no file reaches. The refusal such a file
// still earns is TestValidateRefusesCascadeWithBudgetOff's.

// shiftRelease returns rel with a release number moved by delta: a release
// below cascadeSince is the image the gate has to refuse, and one above it the
// image it has to pass. Written as a shift of the constant rather than as a
// literal so the boundary this test pins is the constant's own: a row written
// as "0.9.5" beside a constant of "0.9.6" is the same number typed twice, and
// it stays green when the constant moves — which is the skew the test exists
// to catch.
//
// The patch is the component that moves whenever it can, so a constant with a
// nonzero patch has both neighbours in its own patch series (0.9.6's are 0.9.5
// and 0.9.7). A constant that opens its minor — a patch of 0, as 0.10.0 does —
// has no patch below it, so the lower neighbour moves the minor and keeps the
// patch (0.9.0) while the one above it still moves the patch (0.10.1): the
// patch is tried first, and only the direction that would go below zero falls
// through to the minor. Both are releases the gate's own numeric compare puts
// on the right side of the constant, which is all this fixture has to be; a
// constant whose patch cannot move down and whose minor cannot either is not a
// release this gate can judge, and that is what the fatal says.
func shiftRelease(t *testing.T, rel string, delta int) string {
	t.Helper()
	parts := strings.Split(rel, ".")
	if len(parts) != 3 {
		t.Fatalf("cascadeSince = %q is not a X.Y.Z release, so no boundary can be read from it", rel)
	}
	major, minor, patch := 0, 0, 0
	var err error
	if major, err = strconv.Atoi(parts[0]); err != nil {
		t.Fatalf("cascadeSince = %q is not a X.Y.Z release, so no boundary can be read from it", rel)
	}
	if minor, err = strconv.Atoi(parts[1]); err != nil {
		t.Fatalf("cascadeSince = %q is not a X.Y.Z release, so no boundary can be read from it", rel)
	}
	if patch, err = strconv.Atoi(parts[2]); err != nil {
		t.Fatalf("cascadeSince = %q is not a X.Y.Z release, so no boundary can be read from it", rel)
	}
	switch {
	case patch+delta >= 0:
		return fmt.Sprintf("%d.%d.%d", major, minor, patch+delta)
	case minor+delta >= 0:
		return fmt.Sprintf("%d.%d.%d", major, minor+delta, patch)
	}
	t.Fatalf("cascadeSince = %q has no release %d below/above it", rel, delta)
	return ""
}

// TestShiftReleaseMovesThePatchFirst pins the fixture's own precedence rule,
// because the gate tests' boundary rows rest on it and it is easy to misread
// from the comment alone: the patch is tried first, so 0.10.0's neighbour above
// is 0.10.1, and only a direction with no patch left falls through to the minor
// (0.9.0 below). A constant with a nonzero patch moves no minor at all. The
// comment above shiftRelease said the opposite — 0.11.0 above — until this
// round's review, which is the drift this test exists to stop.
//
// Mutation (run, restored): swap the switch's two cases (minor first) and the
// 0.10.0/+1 row becomes 0.11.0 and this fails.
func TestShiftReleaseMovesThePatchFirst(t *testing.T) {
	for _, c := range []struct {
		rel   string
		delta int
		want  string
	}{
		{"0.10.0", 1, "0.10.1"},
		{"0.10.0", -1, "0.9.0"},
		{"0.9.6", 1, "0.9.7"},
		{"0.9.6", -1, "0.9.5"},
	} {
		if got := shiftRelease(t, c.rel, c.delta); got != c.want {
			t.Errorf("shiftRelease(%q, %d) = %q, want %q", c.rel, c.delta, got, c.want)
		}
	}
}

// TestInitRepoRefusesCascadeOnOlderBaseImage is Task C1.1's skew gate: a
// fugaro.yaml value is a version-skew break in a strictly decoded config, so
// `fugaro update --repo` refuses to deploy a cascade repository against an
// installation whose base image predates the release that reads the value —
// before any cloud effect. cascadeSince is the release that ships it: an image
// at it (or past it) passes, a ref that is not a release image is only warned
// about (nothing can tell what its runner knows), and an installation with no
// base image at all passes, since its job is built from this release's own
// image.
//
// The boundary is the constant's own (shiftRelease): the image refused is one
// release below cascadeSince and the images that pass are cascadeSince itself
// and one release above it, so a constant moved to a release no base image
// could be — or one that no longer sits where the number in docs/release.md
// and the schemas says — is what this test's rows are written to catch rather
// than to follow.
//
// Mutation (run, restored): move cascadeSince below the base image's release
// (0.9.4) and both this test's refusal and the repoEngine one fail — the gate
// passes an image whose runner has never heard of the value; refuse the empty
// base image and the "" row fails; drop the warning in the `!ok` case and the
// dev-ref row fails, with an installation whose base image cannot be judged
// passing in silence.

// TestCascadeSkewNamesTheLayerTheValueCameFrom: the subject of both messages
// names the thing that put the cascade in effect, and a resolved value is not
// proof that the repository's own file asked for it. agent.auth resolves like
// every other key — the repository's value, else the workflow's profile's,
// else the project layer's defaults (config.Resolve) — so an installation
// whose layer defaults agent.auth to cascade runs every repository it covers
// through the cascade with no fugaro.yaml saying so, and a subject that
// always said "fugaro.yaml's" would send that operator to a line their file
// does not have (the misattribution annotate() avoids on a problem, and
// doctor's oauth-token-allowed check avoids in its message).
//
// src is config.Resolution.SourceOf("agent.auth"), which is what repoEngine
// passes; a source this cannot name is named rather than guessed at, so a
// value that reaches the config some new way is still not attributed to a
// file. The pair of messages is checked through refuseCascadeSkew, not just
// cascadeSubject: the warning is the other place the subject is printed.
//
// Mutation (run, restored): make cascadeSubject ignore src and always return
// the fugaro.yaml wording — the layer rows fail, and the refusal tells the
// operator of a layered installation to edit a line their file does not
// have. Mutation (pass config.SourceRepo where repoEngine has
// rf.Res.SourceOf("agent.auth")): TestRepoEngineNamesTheProjectLayerThatAsksForTheCascade
// fails, which is the call site this test cannot see.

// TestCascadeSinceIsTheReleaseTheDocsAndSchemasName: the constant's number is
// stated to three other readers, and each of them acts on it. docs/release.md's
// "Before you tag" bullet is what a release verifies the constant against
// ("currently `\"0.10.0\"`"), and the two schemas' agent.auth descriptions tell
// an author editing a fugaro.yaml which release stops refusing the value
// ("Fugaro before 0.10.0 refuses the value"). A constant that moves alone leaves
// one of those readers a number that is not the one the gate judges with — the
// release checklist verifying a release that does not read the value, or a
// repository author told their file is fine on an image whose runner refuses it
// — and nothing else in this package reads any of the three.
//
// The boundary the gate itself judges is pinned in the test above, off the
// constant; this is the other half: the number a person reads is the number the
// gate uses, so moving the constant to a release that no base image can be, or
// to one the docs do not name, fails here rather than silently refusing every
// cascade install.
//
// Mutation (run, restored): change cascadeSince to "0.10.1" and nothing else —
// this fails naming the release checklist and both schemas, which still say
// 0.10.0.

// TestCascadeSinceIsTheReleaseTheCredentialsServiceShipsIn: the four readers
// above are held to the constant, and this one holds the constant to the
// release the credentials service ships in — 0.10.0, which is not tagged yet
// and is where the owner's ruling of 2026-10-20 places the whole service (this
// value included; the line named 0.9.6 while the next release was expected to
// be 0.9.6, and the owner renumbered it to 0.10.0).
//
// It is written out rather than read from anything because nothing else in the
// tree knows which release this is: the constant, docs/release.md's bullet and
// both schemas' descriptions can move together to a number that is not the
// ruled one and stay green in TestCascadeSinceIsTheReleaseTheDocsAndSchemasName,
// which compares them with each other. What a wrong number costs is the gate
// itself: a cascade repository on an installation whose base image is 0.9.5 or
// older would be refused by a constant naming a release that ships later than
// the one that actually reads the value, and admitted by one naming an earlier
// release, in both cases against the release the owner ruled for.
//
// Mutation (run, restored): change cascadeSince to "0.11.0" — this fails, and
// the docs/schemas test above stays green with the labels moved to match.

// TestRepoEngineRefusesCascadeOnAnOlderBaseImage is the gate at its call site:
// the checks above test gateCascadeAuth in isolation, and this one pins that
// repoEngine reaches it at all — before the plan, the apply or any other cloud
// call — from a checkout that asks for the cascade against an installation
// whose base image predates cascadeSince. A gate nothing calls is a comment.
//
// Mutation (run, restored): drop the gateCascadeAuth call from repoEngine —
// this test then fails on the refusal's own words, and what it is left
// holding is the state bucket the run never reaches (the check above would
// not have noticed: it calls the gate itself).

// TestRepoEngineNamesTheProjectLayerThatAsksForTheCascade is the subject's
// call site: the repository's fugaro.yaml here sets no agent.auth at all, and
// the project layer it resolves over defaults it to cascade, so the cascade
// is in effect without the file asking for it. repoEngine has to hand the
// gate the source of the value it read (rf.Res.SourceOf), not the fact that
// the value exists: a gate told "the file" would send this operator to edit a
// line their fugaro.yaml does not have, when the fix is in the layer or in
// an agent.auth line they would add to their own file.
//
// The layer is the one findLayer reads (the local config's own bucket_url,
// written as a file:// bucket with config.LayerKey in it), the same seam
// doctor's layer tests use, so the resolution really runs over it.
//
// Mutation (run, restored): pass config.SourceRepo instead of
// rf.Res.SourceOf("agent.auth") in repoEngine — this test fails on the
// refusal naming fugaro.yaml for a value the file does not carry, and
// cascadeSubject's own test cannot see it (it calls the function directly).

// cascadeLaunchYAML is cascadeCLI shaped for a launch fixture: the workflow is
// the one the cloud fixture's repository admits (its config lists `web`), so a
// launch resolves a spec and reaches the gate this file is about rather than
// refusing the workflow first.
const cascadeLaunchYAML = `version: 1
project: aurora
git: { provider: github }
agent:
  auth: cascade
  model: claude-sonnet-5-5
workflows:
  web: { commands: { build: sh build.sh, test: sh test.sh } }
`

// TestCascadeRefusedWithoutService (C1.19): a repository that asks for the
// cascade on an installation whose config names no database is refused at
// launch. Neither the policy switch that turns the cascade on nor the
// credentials rules marker lives anywhere this launcher can read, and the job
// of such an installation mounts no model credential at all (C1.20), so the
// run would have nothing to fall back to (D143). The mutation: reading the
// database only where a policy was found, which launches the run on an
// installation that has no service at all.
func TestCascadeRefusedWithoutService(t *testing.T) {
	f := newCloudFixture(t)
	f.noBudget(t)
	projectJobCheckoutYAML(t, cascadeLaunchYAML)
	const run = "20261022-090000-ca5c"
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", run, "Add a feature")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("a cascade launch without a service: err = %v, want a refusal", err)
	}
	for _, want := range []string{"cascade", "credentials service", "--firebase-project"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none: nothing of a refused cascade launch may start", n)
	}
}

// The four tests that stood here —
// TestCascadeLaunchRefusedWhenTheFileTurnsTheGatewayOff,
// TestCascadeLaunchRefusedWhenThePolicyTurnsTheGatewayOff,
// TestCascadeLaunchJudgesTheRefsModeNotTheWorkingTrees and
// TestCascadeLaunchMergesTheDefaultBranchesPolicy — are gone with the mode (AB2,
// D3009). Each of them built one launch state in which the run's effective mode
// left the gateway off and required cascadeLaunchRefusal's answer to it
// (config.CheckCascadeGateway, C1.19). D3009 ends every one of those states: a
// mode left unset is observe, and observe accounts for a cascade run's calls
// exactly as enforce does (runner.GatewayOn answers true in every mode, AB1b);
// the word that was a mode is refused where a document is read, so the ref's own
// file saying it is refused by the run's read and never reaches the launcher's
// merge at all (D3022); and a policy node that says it is refused by the node's
// own reader (TestValidateRefusesCascadeWhenThePolicyNodeTurnsTheGatewayOff). No
// document a launch can read expresses a mode that leaves a cascade run without
// a gateway, so there is nothing left for that gate to refuse — the rule's own
// answer is pinned where the rule lives (internal/config's
// TestCascadeRefusedWithBudgetOff) — and what a launch still refuses
// about a cascade workflow is the switch, the allow-list and the credentials
// rules marker, the tests around this note.

// TestCascadeLaunchRefusedWithoutAllowList (the owner's ruling of 2026-10-22):
// the credentials service holds every call it carries to the project's
// published budget.allowed_models and refuses a project that publishes none
// (C1.11's request check, internal/credsvc's requestNoAllowList), so a cascade
// run of such a project has every call refused and halts on the first (D143).
// The launch refuses it here, one step earlier and for the same reason the O2
// switch and the gateway rule are judged on this side: before the claim is
// taken, before a task is stored and before a budget token is minted, so the
// person at the terminal hears the fix rather than the job halting call by call.
//
// The policy is the state an installation really reaches: the switch published,
// the budget mode on, and the budget block naming a mode and no allow-list —
// projectpolicy.validBudget refuses an *empty* list, so "publishes none" is the
// key left out, which is the node that keeps the allow-list the job's
// environment was deployed with and is exactly the list the service cannot read
// (H1).
//
// What is judged is that node's list and not the run's merged one, and the
// third launch below is what says so: the same project with the allow-list in
// the *installation's* own config (the ceiling) and none in the policy is
// refused just the same, because the ceiling never reaches the service. A gate
// reading the run's merged list would admit a run whose every call the service
// refuses.
//
// Mutation (run, restored): drop the refusal and the launch below goes through
// — the gate answers nil for the same fixture, and the run is left to be refused
// call by call in the job.
func TestCascadeLaunchRefusedWithoutAllowList(t *testing.T) {
	f := newProjectJobFixtureMode(t, "enforce")
	// The node's mode is the gateway rule's (observe), so the refusal that
	// answers the cascade launch below is the allow-list's and not the mode's.
	publishPolicy(t, f.launchBudgetFixture, cascadePolicyWithMode("observe"))
	f.db.Set(rules.PathCredsRulesMarker(), rules.CredsRulesVersion)
	projectJobCheckoutYAML(t, cascadeLaunchYAML)
	const run = "20261022-090000-ca5c"
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", run, "Add a feature")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("a cascade launch whose policy publishes no allow-list: err = %v, want a refusal", err)
	}
	for _, want := range []string{
		"cascade",
		"budget.allowed_models",
		"add the allow-list to the project layer",
		"fugaro project policy publish",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none: a refused cascade launch may start nothing", n)
	}
	if storedTask(t, f.cloudFixture) {
		t.Error("a refused cascade launch stored a task")
	}
	if n := len(askedTickets(t, f.service)); n != 0 {
		t.Errorf("a refused launch asked the credentials service for a run's identity %d time(s), want none", n)
	}

	// The other auth, on the same installation and the same policy: an api-key
	// workflow is not held to the project's allow-list by this gate, so the
	// rule is the cascade's and not a launch's.
	projectJobCheckoutYAML(t, projectJobRepoYAML)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261022-090001-ca5d", "Add a feature"); err != nil {
		t.Errorf("an api-key launch of an installation whose policy publishes no allow-list: %v", err)
	}

	// The ceiling's list is not the node's, and it is the node's the service
	// reads: with the allow-list in the fixture's own config and none in the
	// policy, the launch is refused for the same reason.
	ceilingAllowList(t, f.cloudFixture)
	projectJobCheckoutYAML(t, cascadeLaunchYAML)
	_, _, err = execute(t, "run", "--repo", "acme/app", "--run-id", "20261022-090002-ca5e", "Add a feature")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "budget.allowed_models") {
		t.Errorf("a cascade launch whose ceiling publishes the allow-list and whose policy does not: exit = %d, err = %v, want the allow-list refusal (the ceiling never reaches the credentials service)", ExitCode(err), err)
	}

	// The way out, and the same cascade admitted: the project publishes the
	// allow-list the ruling requires, and nothing else about the fixture
	// changes. What is asserted is the gate's own answer, since the rest of a
	// launch needs a whole fixture (a claim, an image, a build record) that has
	// nothing to do with the rule.
	publishPolicy(t, f.launchBudgetFixture, cascadePolicyAllowList("enforce"))
	env, err := openCloud(context.Background(), cloudOptions{stderr: discard})
	if err != nil {
		t.Fatalf("opening the fixture's cloud environment: %v", err)
	}
	if err := cascadeLaunchRefusal(context.Background(), env, &task.Spec{Repo: "acme/app"}); err != nil {
		t.Errorf("a cascade launch whose policy publishes the allow-list: %v", err)
	}
}

// ceilingAllowList adds the model allow-list to the fixture's *local* config —
// the ceiling a job's environment is deployed with — and leaves the published
// policy's node as it is. The two are different layers, and the credentials
// service reads the node alone (internal/credsvc's requestModels), which is what
// tells a gate that reads the node from one that reads the run's merged list.
func ceilingAllowList(t *testing.T, f *cloudFixture) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const budget = "budget: { mode: "
	if !strings.Contains(string(data), budget) {
		t.Fatalf("the fixture's project config no longer carries %q:\n%s", budget, data)
	}
	added := strings.Replace(string(data), budget, "budget: { allowed_models: [claude-sonnet-5-5], mode: ", 1)
	if err := os.WriteFile(path, []byte(added), 0o600); err != nil {
		t.Fatal(err)
	}
}
