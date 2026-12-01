package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// release0111 is a job image new enough to read a task's rigor request
// (rigorRequestSince): the release this work ships in.
const release0111 = "ghcr.io/dimipaun/fugaro-base:0.11.1"

// runWithRigor launches one run of acme/app under run id id with the given
// extra flags on an image that reads a rigor request, and returns its stored
// task.
func runWithRigor(t *testing.T, f *cloudFixture, id string, extra []string, text string) *task.Spec {
	t.Helper()
	// release0160, not release0111: a case here launches at critical, and a
	// launch that resolves level 3 needs a job image whose runner acts on
	// levels (reviewLevelsSince) even when the launcher stands outside the
	// repository's checkout (TestRecipesSkewRefusesResolvedL3OutsideACheckout).
	writeBuildRecord(t, f, appSlug, "web", release0160)
	args := append([]string{"run", "--repo", "acme/app", "--run-id", id}, extra...)
	args = append(args, text)
	if _, _, err := execute(t, args...); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return readSpec(t, f, id)
}

// TestRunModeAndPathAreStoredInTheTask: the run's own rigor request is the
// one input that may raise the mode its configuration resolves and never
// lower it (D6), and it travels to the runner in the task, where the
// resolver reads it as Request.Mode and Request.Paths (docs/rigor-modes
// implementation-plan T1.6, D22).
//
// Mutation (drop Rigor/Paths from buildAttemptSpec's spec literal): the
// stored task carries neither, and this test fails on its first assertion.
func TestRunModeAndPathAreStoredInTheTask(t *testing.T) {
	f := newCloudFixture(t)
	spec := runWithRigor(t, f, "20261025-120000-abcd",
		[]string{"--mode", "critical", "--path", "internal/payments/x.go", "--path", "docs/**"},
		"Fix the payments path.")
	if spec.Rigor != "critical" {
		t.Fatalf("rigor = %q, want the flag's mode", spec.Rigor)
	}
	if want := []string{"internal/payments/x.go", "docs/**"}; !reflect.DeepEqual(spec.Paths, want) {
		t.Fatalf("paths = %v, want %v", spec.Paths, want)
	}
	// And it is on the wire under its own keys: the runner reads it from
	// there, and the recipe's own mode is a different field.
	var doc map[string]any
	if err := json.Unmarshal([]byte(taskJSON(t, f, "20261025-120000-abcd")), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["rigor"] != "critical" {
		t.Fatalf("task.json rigor = %v", doc["rigor"])
	}
	paths, _ := doc["paths"].([]any)
	if len(paths) != 2 || paths[0] != "internal/payments/x.go" {
		t.Fatalf("task.json paths = %v", doc["paths"])
	}
	if _, present := doc["mode"]; present {
		t.Errorf("the request was written as the recipe's own mode field: %v", doc["mode"])
	}
}

// TestRunWithoutAModeAsksForNone: the flag absent means no request at all —
// not a request for the built-in default. The run resolves from its layers
// alone (Pro for a repository that configures nothing, D19), which is the
// only reading under which a launcher that says nothing cannot outvote a
// repository that did.
func TestRunWithoutAModeAsksForNone(t *testing.T) {
	f := newCloudFixture(t)
	spec := runWithRigor(t, f, "20261025-120100-abcd", nil, "Fix the flaky test.")
	if spec.Rigor != "" || len(spec.Paths) != 0 {
		t.Fatalf("a launch that asked for nothing carries rigor %q and paths %v", spec.Rigor, spec.Paths)
	}
	if wire := taskJSON(t, f, "20261025-120100-abcd"); strings.Contains(wire, `"rigor"`) || strings.Contains(wire, `"paths"`) {
		t.Fatalf("a launch that asked for nothing writes the fields: %s", wire)
	}
}

// TestRunRefusesAModeOutsideTheVocabulary: the vocabulary is closed (D20), so
// a near miss is a launcher's mistake refused before anything is written —
// never a value the resolver reads as an unknown mode and quietly ignores,
// which is the fail-open direction.
func TestRunRefusesAModeOutsideTheVocabulary(t *testing.T) {
	newCloudFixture(t)
	for _, mode := range []string{"Poc", "PRO", "critical ", "sizzle", "none"} {
		_, _, err := execute(t, "run", "--repo", "acme/app", "--mode", mode, "Fix the flaky test.")
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "mode") {
			t.Errorf("--mode %q: err = %v, want exit 1 naming the mode", mode, err)
		}
	}
	_, _, err := execute(t, "run", "--repo", "acme/app", "--path", "   ", "Fix the flaky test.")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "path") {
		t.Errorf("--path with a blank path: err = %v, want exit 1 naming the path", err)
	}
}

// TestRunTakesHotfixWithNoOptIn: `fugaro run --mode hotfix` takes effect for
// that run with no opt-in. The owner ruled on 2026-11-13 that the gate D12
// named is dropped rather than built — there is no way to predict when a
// hotfix will be needed (docs/rigor-command/implementation-plan.md R7) — so
// the flag is not merely accepted: it decides, from a repository that
// configures no rigor block at all.
//
// The three halves are one fact read three ways: the stored task carries the
// request, the launcher prints no "has no effect" note (it took effect), and
// no key exists that could have opted in — the repository schema's rigor
// block carries no key at all from release B on (its `default` and `areas` are
// the project's, XB3), so there is no `rigor.hotfix` for a launcher or a
// runner to read.
//
// Mutation (put the old behaviour back — rigor.Rigor.PerRun() false for hotfix,
// so Resolve's rank comparison discards a request ranking 0): the resolution
// answers pro, the launcher prints the note, and this fails on the note.
func TestRunTakesHotfixWithNoOptIn(t *testing.T) {
	// Read before the fixture: a launch changes the working directory.
	keys := repoRigorKeys(t)
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release0111)
	checkoutWorkflows(t, "", "  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261025-120200-abcd", "--mode", "hotfix", "Fix production.")
	if err != nil {
		t.Fatal(err)
	}
	if spec := readSpec(t, f, "20261025-120200-abcd"); spec.Rigor != rigor.Hotfix {
		t.Fatalf("rigor = %q, want the flag's mode recorded as asked", spec.Rigor)
	}
	if strings.Contains(errOut, rigorNoEffect) {
		t.Errorf("the launcher says the request had no effect, and the run's mode is the request:\n%s", errOut)
	}
	if got := rigor.Resolve(rigor.Config{}, rigor.Request{Level: rigor.Hotfix}); got.Level != rigor.Hotfix || got.From != rigor.FromRequest {
		t.Fatalf("Resolve = (%q, %q); want hotfix from the request: this is the property the note above reads", got.Level, got.From)
	}
	if len(keys) != 0 {
		t.Errorf("schemas/fugaro.schema.json's rigor block carries %v; want no key at all: the ruling dropped the gate D12 named, and a key that does not exist cannot opt a run in", keys)
	}
}

// TestRunTakesHotfixInAnAgentSession: a launch from a coding agent's session
// takes `--mode hotfix` whole. The owner ruled on 2026-11-16 that the fence
// D832/SD9 and D12 name does not apply to hotfix: a first run, a --pr
// follow-up and a launch from a session each take it with no opt-in, no fence
// and no refusal. The fence that does exist is a *layer write's* — `fugaro
// rigor set` lowering a mode, and the project layer file a session may not
// write in any direction — while a run's own request decides that run and
// nothing after it, so no part of that fence reaches this path.
//
// Mutation (put a session check on the run's mode path — refuse a hotfix
// request where a coding-agent marker is set): the launch fails and this fails
// with it.
func TestRunTakesHotfixInAnAgentSession(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release0111)
	checkoutWorkflows(t, "", "  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	agentSession(t)
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261025-120201-abcd", "--mode", "hotfix", "Fix production.")
	if err != nil {
		t.Fatalf("a session's launch asking for hotfix was refused: %v", err)
	}
	if spec := readSpec(t, f, "20261025-120201-abcd"); spec.Rigor != rigor.Hotfix {
		t.Fatalf("rigor = %q, want the flag's mode recorded as asked", spec.Rigor)
	}
	if strings.Contains(errOut, rigorNoEffect) {
		t.Errorf("the launcher says the request had no effect, and the run's mode is the request:\n%s", errOut)
	}
}

// repoRigorKeys is the property names of the repository schema's rigor block,
// sorted. It is read from the schema rather than from a list here because the
// claim it serves is "no opt-in key exists anywhere": a key added to the
// document a repository's fugaro.yaml is validated against would be the gate
// the 2026-11-13 ruling dropped. The block is an `anyOf` of the level alone
// (`rigor: critical`, the owner's ruling of 2026-11-18 on item 8's shorthand
// half) and its mapping, so the keys are the mapping branch's — which carries
// none from release B on (XB3): `default` and `areas` are the project's.
func repoRigorKeys(t *testing.T) []string {
	t.Helper()
	var doc struct {
		Properties struct {
			Rigor struct {
				AnyOf []struct {
					Type       string         `json:"type"`
					Properties map[string]any `json:"properties"`
				} `json:"anyOf"`
			} `json:"rigor"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(readDoc(t, "schemas/fugaro.schema.json")), &doc); err != nil {
		t.Fatal(err)
	}
	for _, branch := range doc.Properties.Rigor.AnyOf {
		if branch.Type == "object" {
			return slices.Sorted(maps.Keys(branch.Properties))
		}
	}
	t.Fatal("schemas/fugaro.schema.json has no rigor block: its `rigor` key is neither a level nor a mapping of keys")
	return nil
}

// TestRunRefusesTooManyDeclaredPaths: the list is bounded (task.
// MaxDeclaredPaths) because every path in it is matched against every area
// rule the base branch declares, and the bound is a refusal rather than a
// truncation: the paths a truncation dropped are exactly the ones that would
// have raised the mode.
func TestRunRefusesTooManyDeclaredPaths(t *testing.T) {
	newCloudFixture(t)
	args := []string{"run", "--repo", "acme/app"}
	for range task.MaxDeclaredPaths + 1 {
		args = append(args, "--path", "internal/x.go")
	}
	args = append(args, "Fix the flaky test.")
	_, _, err := execute(t, args...)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "path") {
		t.Fatalf("err = %v, want exit 1 refusing a list over the bound", err)
	}
}

// TestRunRigorRequestIsGatedOnTheJobImage: the request is a new task field,
// and task.Parse decodes with DisallowUnknownFields, so a runner older than
// rigorRequestSince refuses the whole spec at bootstrap — bytes in the bucket
// under a run that never starts. The launcher therefore refuses the launch,
// and a first run that asks for nothing is never gated (its spec is
// byte-identical to what the previous release wrote; a follow-up that passed
// no flag is another matter, TestFollowUpKeptModeIsGatedOnTheJobImage).
func TestRunRigorRequestIsGatedOnTheJobImage(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release085)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--mode", "critical", "Fix the flaky test.")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "rigor") {
		t.Fatalf("err = %v, want the launch refused on an image that predates the field", err)
	}
	writeBuildRecord(t, f, appSlug, "web", release0111)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "Fix the flaky test."); err != nil {
		t.Fatalf("a launch with no request was gated: %v", err)
	}
}

// TestRunRigorRequestIsGatedOnACloneWorkflow: a checkout: clone workflow has
// no build record to judge, so the same gate is judged against
// base_images.base itself — the other half of the check, and the half a
// mutation can drop without the test above noticing.
//
// Mutation (drop the asksForRigor block from finishLaunch's clone branch):
// the launch goes through on an image whose runner refuses the whole task at
// bootstrap, which is the failure the gate exists to prevent.
func TestRunRigorRequestIsGatedOnACloneWorkflow(t *testing.T) {
	f := newCloudFixture(t)
	f.appendConfig(t, "base_images: {base: ghcr.io/dimipaun/fugaro-base:0.7.5}\n")
	testutil.IsolateGit(t)
	other := mustSlug("github", "acme/other")
	f.run.AddJob(gcp.JobName(other, "svc"), "2", "4Gi")
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nworkflows:\n" +
		"  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n"})
	t.Chdir(dir)
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "--mode", "critical", "A task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "the run's own rigor request (--mode, --path) needs a job image whose runner knows the rigor request (fugaro "+rigorRequestSince+" or later)") ||
		!strings.Contains(err.Error(), "ghcr.io/dimipaun/fugaro-base:0.7.5, release 0.7.5") {
		t.Fatalf("err = %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestFollowUpCarriesTheRigorRequest: a --pr follow-up builds its spec in
// newFollowUpSpec, a second builder, so the request has to be written there
// too — otherwise the flags are accepted, the launch reports success, and the
// job reads a task that asks for nothing.
//
// Mutation (drop Rigor/Paths from newFollowUpSpec's spec literal): the
// follow-up stores neither and this test fails on its first assertion.
func TestFollowUpCarriesTheRigorRequest(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	// The raise below resolves level 3, so the image has to be one whose
	// runner acts on levels (reviewLevelsSince).
	writeBuildRecord(t, f, appSlug, "web", release0160)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID,
		"--mode", "critical", "--path", "internal/payments/x.go", "also rename x"); err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, fuID)
	if spec.Rigor != "critical" || !reflect.DeepEqual(spec.Paths, []string{"internal/payments/x.go"}) {
		t.Fatalf("follow-up task carries rigor %q and paths %v, want the flags'", spec.Rigor, spec.Paths)
	}
}

// TestReviewLaunchCarriesTheRigorRequest: a mode: review recipe builds its
// spec in reviewSpec, the third builder. The request is the launcher's on
// every launch shape the flags are accepted on, so a review is no exception.
//
// Mutation (drop Rigor/Paths from reviewSpec's spec literal): the review
// stores neither and this test fails.
func TestReviewLaunchCarriesTheRigorRequest(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release0111)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261025-120300-abcd",
		"--recipe", "review-only", "--pr", "7", "--mode", "critical", "--path", "internal/payments/x.go"); err != nil {
		t.Fatal(err)
	}
	spec := readSpec(t, f, "20261025-120300-abcd")
	if spec.Rigor != "critical" || !reflect.DeepEqual(spec.Paths, []string{"internal/payments/x.go"}) {
		t.Fatalf("review task carries rigor %q and paths %v, want the flags'", spec.Rigor, spec.Paths)
	}
}

// TestRunRigorRefusedWithRetry: --retry launches the stored task as it is, so
// it takes no task flags at all — a request given there would be accepted and
// then silently dropped, which is worse than a refusal.
func TestRunRigorRefusedWithRetry(t *testing.T) {
	f := newCloudFixture(t)
	wantRefused(t, f, "it takes no --mode", "run", "--retry", "20261018-120000-abcd", "--mode", "critical")
	wantRefused(t, f, "it takes no --path", "run", "--retry", "20261018-120000-abcd", "--path", "internal/x.go")
}

// TestStoredFollowUpRefusesADifferentRigorRequest: a repeated --run-id names
// a stored task, and the rigor request is part of that task — the stored spec
// is what the job reads, so a raise this launch asked for and the comparison
// did not check would be dropped while the launch reported the run as already
// launched: a mode nobody resolved, reported as success.
//
// Mutation (drop the two rigor terms from storedFollowUp's comparison): the
// second launch reports the first as the same task and the stored request
// stays what it was.
func TestStoredFollowUpRefusesADifferentRigorRequest(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	writeBuildRecord(t, f, appSlug, "web", release0111)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID,
		"--mode", "startup", "--path", "docs/x.md", "also rename x"); err != nil {
		t.Fatal(err)
	}
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID,
		"--mode", "critical", "also rename x")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "already holds a different task") {
		t.Fatalf("err = %v, want the different task refusal", err)
	}
	// A different list of paths is a different task too, and so is the same
	// mode with another path beside it.
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID,
		"--mode", "startup", "--path", "docs/y.md", "also rename x"); ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the different task refusal for the other path", err)
	}
	// The same request is the same task: the repeated launch reports the
	// existing one instead of starting another.
	out, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID,
		"--mode", "startup", "--path", "docs/x.md", "also rename x")
	if err != nil || !strings.Contains(out, "already launched") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	// And a launch that asks for nothing makes no claim about it: the stored
	// request stands, exactly as the stored title does.
	out, _, err = execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x")
	if err != nil || !strings.Contains(out, "already launched") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	spec := readSpec(t, f, fuID)
	if spec.Rigor != "startup" || !reflect.DeepEqual(spec.Paths, []string{"docs/x.md"}) {
		t.Fatalf("stored task carries rigor %q and paths %v, want the first launch's", spec.Rigor, spec.Paths)
	}
}

// rigorNoEffect is the note the launcher prints when --mode asks for the mode
// the run's layers already resolve.
const rigorNoEffect = "has no effect"

// rigorLayer is a case's body of rigor: text as the project layer a launch
// reads it from: S1 (D3237) lifts rigor.default and rigor.areas out of a
// repository's file, so a case's rigor text is the layer's, and layerPins
// reads a repository's own file — hence the anchor line it is handed here.
func rigorLayer(body string) string {
	return layerPins("version: 1\nproject: aurora\n" + body)
}

// TestRunNotesAModeThatIsWhatTheLayersAlreadyResolve: the request is the
// narrowest rank of the order (LD3), so --mode decides whether it asks for more
// or for less, and the one request that decides nothing is the request for the
// mode the run would have been at anyway. The launcher says so once, on stderr,
// and still launches: the request is recorded as asked, and the note is no
// error.
//
// Hotfix is not one of these cases: it is the mode a request takes whole
// (rigor.Rigor.PerRun), so it takes effect from any starting point and there is
// nothing to note (TestRunTakesHotfixWithNoOptIn).
//
// Mutation (drop the note): the equal case sees nothing on stderr; mutation
// (hold the request raise-only, the rule before LD3): the lowering case starts
// printing it too, which the count catches.
func TestRunNotesAModeThatIsWhatTheLayersAlreadyResolve(t *testing.T) {
	// The area rule writes the released `mode:` spelling: this fixture's job
	// image is one the two spellings this release adds ship behind, and the
	// gate for them refuses a `level:`-writing file on it before the note is
	// ever reached (TestRunRefusesTheNewRigorSpellingsOnAnOlderBaseImage).
	cases := []struct {
		name, rigorYAML, mode string
		paths                 []string
		want                  string // "" means no note
	}{
		{"equal to the repository's", "rigor:\n  default: critical\n", "critical", nil,
			"--mode critical has no effect: this repository already resolves to critical"},
		// The paths a run declares are a rank of their own, above the
		// repository's blocks, so this request is not the mode the layers
		// resolve: it takes effect and there is nothing to note.
		{"below an area the paths match", "rigor:\n  default: poc\n  areas:\n    - { name: payments, match: \"payments/**\", mode: critical }\n", "pro", []string{"payments/x.go"}, ""},
		{"above the repository's", "rigor:\n  default: startup\n", "critical", nil, ""},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newCloudFixture(t)
			// release0160, not release0111: this case's job image has to run
			// the level 3 a critical mode's own row resolves, and the levels
			// gate refuses an image older than reviewLevelsSince.
			writeBuildRecord(t, f, appSlug, "web", release0160)
			checkoutWorkflows(t, c.rigorYAML, "  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")
			// The mode a run resolves is the layers' (S1, D3237:
			// config.Resolve drops a repository file's rigor.default and
			// rigor.areas), so this case's rigor text is published as the
			// project layer — the checkout's own copy of it decides nothing —
			// and the file is anchored to the project that layer names, which
			// is what makes it apply.
			anchorCheckoutFile(t)
			publishedLayer(t, f, rigorLayer(c.rigorYAML))
			id := fmt.Sprintf("20261025-13000%d-abcd", i)
			args := []string{"run", "--repo", "acme/app", "--run-id", id, "--mode", c.mode}
			for _, p := range c.paths {
				args = append(args, "--path", p)
			}
			_, errOut, err := execute(t, append(args, "Fix it.")...)
			if err != nil {
				t.Fatalf("%v: %v", args, err)
			}
			if got := strings.Count(errOut, rigorNoEffect); c.want == "" && got != 0 || c.want != "" && got != 1 {
				t.Fatalf("stderr has the note %d times:\n%s", got, errOut)
			}
			if c.want != "" && !strings.Contains(errOut, c.want) {
				t.Errorf("stderr never says %q:\n%s", c.want, errOut)
			}
			if spec := readSpec(t, f, id); string(spec.Rigor) != c.mode {
				t.Errorf("rigor = %q, want the request recorded as asked", spec.Rigor)
			}
		})
	}
}

// TestRunAttemptsNotesARequestThatDecidesNothingOnce: a best-of-N batch is one
// launcher's request, so the note is printed once, not once per attempt. The
// request is the mode an unconfigured repository already resolves (pro), which
// is the one request that decides nothing (LD3).
func TestRunAttemptsNotesARequestThatDecidesNothingOnce(t *testing.T) {
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", release0111)
	checkoutWorkflows(t, "", "  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	_, errOut, err := execute(t, "run", "--repo", "acme/app", "--attempts", "2", "--mode", "pro", "Fix it.")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(errOut, rigorNoEffect); got != 1 {
		t.Fatalf("stderr has the note %d times, want once:\n%s", got, errOut)
	}
}
