package cli

//fugaro:labels run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// areaPromoteYAML is the two areas a promote launch raises — `payments` at
// critical, `ledger` at pro, over a default of poc — so a promote run can raise
// (ledger to critical), stand equal (payments at critical) or be refused for
// going below (payments at pro). It is the block a repository's file writes
// before the lift, and since S1 (D3237) the launch reads it where it resolves
// now: as the project layer the fixture's file is anchored to (publishFilePins).
const areaPromoteYAML = "rigor:\n  default: poc\n  areas:\n" +
	"    - { name: payments, match: \"internal/payments/**\", mode: critical }\n" +
	"    - { name: ledger, match: \"internal/ledger/**\", mode: pro }\n"

// areaPromoteWorkflows is the workflow a launch of the fixture's checkout
// resolves: one of the two the installation's config admits.
const areaPromoteWorkflows = "workflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n"

// areaPromoteFixture is a launch of acme/app from a checkout whose fugaro.yaml
// writes those areas, on a job image whose runner reads the promote block — the
// release this work ships in, since an older one refuses the stored task at
// bootstrap (TestRunPromoteRefusesAJobImageThatPredatesTheBlock).
func areaPromoteFixture(t *testing.T) *cloudFixture {
	t.Helper()
	return areaPromoteFixtureOn(t, releasePolicy)
}

// areaPromoteFixtureOn is areaPromoteFixture on a job image of the caller's
// own: the test that judges the promote block's image gate needs a record of a
// base older than promoteSince, which is the same world otherwise.
func areaPromoteFixtureOn(t *testing.T, image string) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	writeBuildRecord(t, f, appSlug, "web", image)
	promoteLayerCheckout(t, publishFilePins(t, f, "version: 1\nproject: aurora\n"+
		"git: { provider: github, base_branch: main }\nagent: {}\n"+
		areaPromoteYAML+areaPromoteWorkflows))
	return f
}

// launchPromoteArea launches one promote run of acme/app under run id id with the
// given flags (the area is one of them, as it is on the command line) and
// returns its stored task.
func launchPromoteArea(t *testing.T, f *cloudFixture, id string, extra ...string) *task.Spec {
	t.Helper()
	args := append([]string{"run", "--repo", "acme/app", "--run-id", id}, extra...)
	if _, _, err := execute(t, args...); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return readSpec(t, f, id)
}

// TestRunPromoteRaisesAnAreaAndRecordsIt: `fugaro run --promote <area> --mode
// <level>` is a run of the area rather than of a task (LV7.1, LD6): the stored
// task carries the promote block and the area's own paths, the level asked for
// reaches the runner, and the task says in the launcher's words what the run
// is for. A target EQUAL to the level the area already resolves to is allowed
// — the pass pays the area's debt down at the level it is at.
func TestRunPromoteRaisesAnAreaAndRecordsIt(t *testing.T) {
	for _, c := range []struct{ name, area, mode string }{
		{"raising the area", "ledger", "critical"},
		{"equal to the area's level", "payments", "critical"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := areaPromoteFixture(t)
			spec := launchPromoteArea(t, f, "20261122-130000-abcd", "--promote", c.area, "--mode", c.mode)
			if spec.Promote == nil {
				t.Fatalf("the stored task carries no promote block: %+v", spec)
			}
			if spec.Promote.Area != c.area {
				t.Errorf("promote area = %q, want %q", spec.Promote.Area, c.area)
			}
			want := []string{"internal/" + c.area + "/**"}
			if len(spec.Promote.Paths) != 1 || spec.Promote.Paths[0] != want[0] {
				t.Errorf("promote paths = %v, want the area's own %v", spec.Promote.Paths, want)
			}
			if len(spec.Paths) != 1 || spec.Paths[0] != want[0] {
				t.Errorf("declared paths = %v, want the area's own %v: the runner resolves the level from them", spec.Paths, want)
			}
			if string(spec.Rigor) != c.mode {
				t.Errorf("rigor = %q, want the level asked for", spec.Rigor)
			}
			if spec.Mode != "" {
				t.Errorf("mode = %q: a promote run is an implement run, not a recipe mode", spec.Mode)
			}
			if !strings.Contains(spec.Task, "Raise the "+c.area+" area to "+c.mode) {
				t.Errorf("task = %q, want the launcher's line about the area", spec.Task)
			}
		})
	}
}

// TestRunPromoteRefusesATargetBelowTheArea: a promote run raises, so a target
// below the level the area already resolves to is refused before anything is
// launched, and the refusal names the level the area is at (LV7.1's own word:
// below is refused, equal is allowed).
//
// The second case is the rule's own level over a brace pattern. The level is
// read from what the rule declares as well as from what the resolver answers
// over the area's paths, because the paths handed to the resolver are the rule's
// own glob — a glob is not a path, and a brace pattern matched against its own
// text (`internal/{payments,ledger}/**` against itself) does not match, so the
// resolver alone reads a brace area as the repository's default and lets a
// target below the rule through. Mutation (drop the declared.Rank() comparison):
// the brace row below is launched instead of refused.

// promoteLayerCheckout makes the working directory a checkout of acme/app whose
// fugaro.yaml is yaml, the file a launch resolves the layer over: checkoutWorkflows
// writes a file with the project and no gcp_project, which is anchored for
// nothing and read beside no layer.
func promoteLayerCheckout(t *testing.T, yaml string) {
	t.Helper()
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	commitCheckoutRefs(t, dir)
	t.Chdir(dir)
}

// TestRunPromoteRaisesAProjectAreaOfThisRepository: an area of the project
// layer is promoted one member at a time — the run is in one member repository
// and raises that repository's part of the rule (§3b item 12a, the launch's
// package doc). The member's own paths are the run's scope, and they are what
// the launcher stores, so the areas a nested organizational rule declares are
// launchable from the repositories they name rather than only from a rule the
// repository's own fugaro.yaml happens to carry.
//
// The area's level stays the operator's where the rule is the layer's (item
// 12b raises a repo-owned area's level in the pull request): this launch reads
// the layer's rule and refuses a target below it, and asks for no edit to it.

// TestRunPromoteRefusesAnAreaTheRepositoryDoesNotDeclare: the area is the
// repository's own rule, so a name it does not declare is refused with the
// names it does — a run of somebody else's area would close items of an area
// it never resolved.
func TestRunPromoteRefusesAnAreaTheRepositoryDoesNotDeclare(t *testing.T) {
	areaPromoteFixture(t)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261122-130200-abcd", "--promote", "shipping", "--mode", "critical")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "declares no area by that name") {
		t.Fatalf("err = %v, want the name refused", err)
	}
	for _, name := range []string{"payments", "ledger"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the refusal does not list %q:\n%v", name, err)
		}
	}
}

// TestRunPromoteRefusesHotfixAndAModeOfItsOwn: hotfix is off the rigor axis —
// a level a run is asked for and never one an area holds — so it is never a
// promote target, and a promote run takes the flags of a launch of its own and
// no others: the area's paths are the declared paths, and the brief is the
// runner's.
func TestRunPromoteRefusesHotfixAndAModeOfItsOwn(t *testing.T) {
	areaPromoteFixture(t)
	for _, c := range []struct {
		name, want string
		args       []string
	}{
		{"hotfix", "off the rigor axis", []string{"--promote", "payments", "--mode", "hotfix"}},
		{"no mode", "takes --mode", []string{"--promote", "payments"}},
		{"no area", "as its one argument", []string{"--promote", "--mode", "critical"}},
		{"two areas", "at most 1 arg", []string{"--promote", "payments", "ledger", "--mode", "critical"}},
		{"a path of its own", "takes no --path", []string{"--promote", "payments", "--mode", "critical", "--path", "internal/x/y.go"}},
		{"a task of its own", "takes no --task-file", []string{"--promote", "payments", "--mode", "critical", "--task-file", "t.md"}},
		{"a best-of-N batch", "takes no --attempts", []string{"--promote", "payments", "--mode", "critical", "--attempts", "2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := execute(t, append([]string{"run", "--repo", "acme/app"}, c.args...)...)
			if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("%v: err = %v, want a refusal carrying %q", c.args, err, c.want)
			}
		})
	}
	// The mode's own vocabulary is checked first and by the flag's own rule:
	// --promote does not open a second spelling of the levels.
	_, _, err := execute(t, "run", "--repo", "acme/app", "--promote", "payments", "--mode", "sizzle")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--mode") {
		t.Fatalf("err = %v, want the mode refused by --mode's own rule", err)
	}
}

// TestRunPromoteRefusesAJobImageThatPredatesTheBlock is LV7.1's skew gate at
// its call site: the promote block is a field of the task format, and a runner
// older than promoteSince refuses the whole spec at bootstrap — after the
// launch was paid for — so the launch judges the job image before anything is
// written.
//
// The image refused is one release below promoteSince and it is deliberately
// an image that passes the rigor-request gate (promoteSince is newer than
// rigorRequestSince): the refusal has to be the promote block's, or a person
// reads a message about the mode they passed beside the flag instead of the
// flag itself. Mutation (drop the Promote gate from the launch's built-image
// branch, or gate it on rigorRequestSince): this test's row stops being
// refused. The clone branch's half of the same gate is
// TestRunPromoteIsGatedOnACloneWorkflow's, and neither test covers the other's
// branch: this one judges a build record, and that one has no record to judge.

// TestRunPromoteRefusesAReviewRecipe: a review-mode recipe builds its spec in
// reviewSpec, which has no promote field at all — so `--promote` beside one
// would validate, launch, and raise nothing. Refused where the recipe's mode is
// known, the way --review-run and --owner-ruled are.
func TestRunPromoteRefusesAReviewRecipe(t *testing.T) {
	f := newCloudFixture(t)
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	writeBuildRecord(t, f, appSlug, "web", release0160)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261122-130700-abcd",
		"--promote", "payments", "--mode", "critical", "--recipe", "review-only", "--pr", "7")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "--promote") || !strings.Contains(err.Error(), "review-only") {
		t.Fatalf("err = %v, want the review recipe to refuse the flag", err)
	}
}

// TestPromoteSinceHasAReleaseBullet: promoteSince names the release that ships
// task.Spec.Promote, and that release is not tagged yet, so docs/release.md's
// Before-you-tag list is where a release verifies it against the tag actually
// cut.

// TestRunPromoteIsRefusedByRetry: a retry launches the stored task as it is,
// and the promote block is part of that task — so the flag is refused with it
// rather than applied to a run that already says what it is.
func TestRunPromoteIsRefusedByRetry(t *testing.T) {
	areaPromoteFixture(t)
	_, _, err := execute(t, "run", "--retry", "20261122-130400-abcd", "--promote", "payments")
	if err == nil || !strings.Contains(err.Error(), "takes no --promote") {
		t.Fatalf("err = %v, want --retry to refuse the flag", err)
	}
}
