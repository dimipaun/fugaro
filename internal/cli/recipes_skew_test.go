package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// imageGateRemedy is the move every image-gate refusal names: fugaro update's
// images stage is the one way a job image moves onto a newer base, now that
// the repository-level image commands are disabled (IS2).
const imageGateRemedy = "Run fugaro update in its checkout"

// TestImageGateRefusalCarriesTheCauseMarker: the refusal an image gate writes is
// what a person's log holds when a launch is turned away over a job image older
// than the Fugaro its job would run, and `fugaro troubleshoot` answers that class
// from the log alone by matching a marker inside that sentence
// (causeMarkerJobImage, troubleshootCauses). A refusal that stopped carrying it
// would leave that failure — the owner's own, reported 2026-11-15 — unanswered
// again, and the launch here is the smallest one that really is refused.

// TestCheckRecipeImageDigestSince: a recipe holding the digest step needs a
// job image whose runner executes it, which is a release of its own
// (digestSince) and not the 0.7.0 one the recipe's use_when would otherwise
// choose. A release image older than it is refused with the ordinary
// "upgrade your base image" refusal; a base image that is not a release
// cannot be dated, so it only warns, and the runner refuses the recipe
// itself there (right after resolveRecipe, before any stage).

// TestCheckRecipeImageLevelRolesSince: a recipe that branches on the level
// needs a job image whose runner reads the by_level: key, which is 0.27.0's
// (levelRolesSince) and newer than every other construct's gate. An image
// older than it is refused at the terminal — where the person can still
// act — rather than starting a job whose runner refuses the whole recipe at
// bootstrap ("by_level is not a recipe key"), with the launch already paid
// for; an image at levelRolesSince or later passes. The guard is the key's
// presence, so a recipe whose entries happen to hold nothing the parser
// would have defaulted to anyway is judged the same way: by_level: {} is a
// file an older runner refuses whole.

// TestLevelRolesSinceHasAReleaseBullet: levelRolesSince names 0.27.0, the
// release this work is slotted for, which is not tagged yet (docs/release.md
// has the same note on rigorSpellingSince's and reviewSpecSince's bullets).
// It is docs/release.md's Before-you-tag list that verifies the constant
// against the tag actually cut, so the bullet is what makes the number a
// promise a release keeps, and this test is what keeps the bullet there.

// TestCheckCloneRecipeImageDigestSince is TestCheckRecipeImageDigestSince for
// a checkout: clone workflow, where there is no derived image and so no build
// record: the same digest step raises checkCloneImageSince's threshold on
// base_images.base itself, so a release image older than digestSince is
// refused, while a base image that is not a release only warns (a runner
// old enough to lack the step refuses the recipe there).

// TestRecipesSkewRefusesAdversarialOnOldImage: a recipe holding the
// adversarial step (review level 3) needs a job image whose runner acts on
// it, which is a release of its own (adversarialSince) and newer than every
// other recipe construct — 0.13.0 knows the digest step and still has no
// adversarial kind in its version 1 step list, so it refuses the whole recipe
// at parse. The gate turns that bootstrap refusal into one at the launcher's
// terminal, for a derived image (checkRecipeImage) and for a checkout: clone
// workflow's base image (checkCloneRecipeImage) alike, since both judge the
// recipe's own text. A base image that is not a release cannot be dated, so
// it only warns, and the runner refuses the recipe there.

// TestRecipesSkewRefusesRepositoryAdversarialOnOldImage: a repository recipe
// carries its name alone in the task — the runner reads the file at the ref —
// so what the launcher judges is its own read of that file, and the
// adversarial step it carries is judged like an embedded one
// (repoRecipeForGate, recipeSinceFor). Judged by the name alone the launch
// would pass at 0.13.0 and the run would die at bootstrap, which is what this
// closes; a repository recipe without the step keeps the release its own
// constructs need.

// TestRecipesSkewRefusesReviewLevelsOnOldImage: a launch that asks for review
// levels needs a job image whose runner acts on them (L1.2, reviewLevelsSince,
// 0.16.0). 0.15.0 decodes the task's review_levels and agent.levels and acts
// on neither, so a launch it accepted would run with the block dropped in
// silence — no `none`, no level's own model or effort — and the run would be
// the very one the launcher asked not to have. A base image that is not a
// release cannot be dated, so it only warns, and an image at the release or
// later is not gated at all.

// TestLaunchReviewLevelsAskHoldsTheFloorOfTheModeTheRunIsAt: the launcher
// resolves the levels a run will run before any run exists, and it reads the
// owner's floor the way the run does (policy.FloorFor over
// rigor.LayersRigor). A run whose own request took it off the axis to hotfix
// reads hotfix's row alone (the owner's ruling of 2026-11-20), so a floor on
// `pro` does not reach a `--mode hotfix` launch and the launch asks the image
// for nothing of it — the same launch with no request keeps the mode its layers
// resolve, which is the row the floor was written for. Reading both rows here
// would resolve the launch at a floor and a level 3 the run never runs, and
// every gate written on this ask would refuse an image the run does not need.
func TestLaunchReviewLevelsAskHoldsTheFloorOfTheModeTheRunIsAt(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	env.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
		ReviewFloor: map[rigor.Rigor][]policy.Level{rigor.Pro: {policy.LevelL2, policy.LevelL3}},
	}}
	cfg := &config.Config{RepoRigor: &config.Rigor{Default: rigor.Pro}}
	spec := &task.Spec{Version: 1, Rigor: rigor.Hotfix}

	ask, err := launchReviewLevelsAsk(context.Background(), env, spec, cfg, nil, false, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("resolving the levels of a --mode hotfix launch under a floor on pro: %v", err)
	}
	if ask != "" {
		t.Errorf("ask = %q, want none: a hotfix run reads hotfix's row alone, and this project floors pro", ask)
	}
	// The same launch without the request keeps its own mode, which is the row
	// the floor was written for.
	spec.Rigor = ""
	if ask, err := launchReviewLevelsAsk(context.Background(), env, spec, cfg, nil, false, &bytes.Buffer{}); err != nil || ask != "the owner's review-level floor and review level 3 (its adversarial step)" {
		t.Errorf("a pro launch under a floor on pro: ask = %q, err = %v", ask, err)
	}
}

// TestRecipesSkewRefusesSlotOnOldImage: a launch whose pair names a slot needs
// a job image whose runner acts on it (B1.1, slotSince, D728). A runner that
// only decodes the field is not enough: handed a challenger at a review slot
// it runs the whole coding loop on the challenger's coder model — publish:
// none keeps that harmless, and it is still a paid run of the entire loop
// where the pair means one review over the champion's own patch (B1.2). The
// gate is written on the key's presence, so a pair spelling the coder slot out
// is judged too, and a task with no block or a block naming no slot — the coder
// pair A1.1 and A3.3 write — is never gated at all. A base image that is not a
// release cannot be dated, so it only warns, and an image at the release or
// later is not gated.

// TestSlotSinceHasAReleaseBullet: slotSince names 0.26.0, the untagged release
// this work ships in — not the tagged release the field itself ships in — so
// docs/release.md's Before-you-tag list is what holds the constant to the
// release actually cut, the job every other *Since constant's bullet does.
// Nothing else ties the number the gate accepts to the release whose runner
// replays a reviewer pair's champion patch, and a release that landed the
// replay elsewhere would otherwise keep refusing images that have it.

// evaluateFixtureKind is the step kind this package's test binary registers as
// mode: evaluate's own, so that a recipe the launcher resolves can hold a step
// the parser accepts: the production registration is ee/register's, and an
// untagged test binary carries none (recipe.RegisterStepKind says a test that
// owns such a step registers it the same way).
const evaluateFixtureKind recipe.StepKind = "evaluate_fixture"

func init() {
	if err := recipe.RegisterStepKind(evaluateFixtureKind, recipe.ModeEvaluate); err != nil {
		panic("cli_test: " + err.Error())
	}
}

// evaluateFixtureRecipe is a project recipe of the judge run's mode: one
// registered step, which is the whole of what the mode's shape is.
const evaluateFixtureRecipe = "version: 1\nname: judge-pairs\nmode: evaluate\nsteps:\n  - evaluate_fixture: {}\n"

// TestAnEvaluateLaunchGatesOnTheImageThatKnowsMode: a task carrying mode is
// refused outright by a runner older than evaluateSince — "evaluate" is not a
// value its task validation knows, and the decode is strict — so a judge launch
// must not reach such a job at all, with the launch already paid for and
// nothing judged. The gate reads the task's own field rather than the recipe's
// constructs, which is the only thing that can judge this launch: an evaluate
// recipe's text trips none of the parse-time gates (recipeSinceFor would take
// it at recipesSince), and the mode is what the launcher writes.
//
// Mutation (drop the spec.Mode == ModeEvaluate block from freshLaunchGates):
// the launch against the 0.7.0 image is admitted and a job starts on a runner
// that refuses its task.

// TestEvaluateSinceHasAReleaseBullet: evaluateSince names 0.24.0, which is not
// tagged, so docs/release.md's Before-you-tag list is what holds the constant
// to the release actually cut — the job every other *Since constant's bullet
// does. Nothing else ties the number the gate accepts to the release whose
// runner reads a task's mode: evaluate, and a release that landed the mode
// elsewhere would otherwise keep refusing images that run it.

// TestRecipesSkewRefusesReviewJobOnAnOldImage is E6: a review launch is gated
// on reviewJobSince, the release whose runner can serve one — the variant
// deployed beside the coding job, the marker the launch sets, and (CSR13) the
// model path a tokenless container needs to reach a model at all. The two
// failures are not the same image: below the variant's release there is no job
// beside the coding one, so a review it accepted would run the coder's own
// job, with the App key the review container exists to be without; on a 0.19.0
// image the variant is there and the model path is not, so the launch starts
// and dies in the job. Both are why 0.19.0 is a refused base here and not an
// admitted one — it was the admitted row until CSR11's flip made this gate the
// only thing standing between a launch and a runner that cannot serve it.

// writeInstallationServiceImage writes the installation root's tfvars as
// `fugaro update` leaves them: the block whose credentials_service.image names
// the release that pinned it. rel is the release the reference carries, and ""
// writes the reference an operator hand-wrote instead — a digest with no
// release in it, which the gate reads as "not known".
func writeInstallationServiceImage(t *testing.T, state, project, rel string) {
	t.Helper()
	dir, err := infra.InstallationWorkdir(func(string) string { return state }, project)
	if err != nil {
		t.Fatalf("the installation workdir of %s: %v", project, err)
	}
	path := infra.WorkdirVarsPath(dir, "installation")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	image := "us-east5-docker.pkg.dev/" + project + "/" + infra.GhcrRegistry + "/dimipaun/fugaro-credentials"
	if rel != "" {
		image += ":" + rel
	}
	image += "@sha256:" + strings.Repeat("ab", 32)
	b, err := json.Marshal(map[string]any{"credentials_service": map[string]any{"image": image}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRecipesSkewRefusesAReviewServiceOlderThanTheClass is the installation's
// half of a review launch, and the half no job image shows: the image says the
// review-only variant is deployed and can serve a launch, while the account the
// job fetches comes from the installation's credentials service — a second
// release, judged from the installation's own record of the image that service
// was deployed from (the tfvars `fugaro update` pins on every installation). A
// launch that reached a service older than the admission release starts, bills
// and dies on its answer, which is the failure the flip of reviewJobAdmitted
// made reachable: the gate that admits the job image names 0.20.0, and 0.20.0's
// service does not know the class.
func TestRecipesSkewRefusesAReviewServiceOlderThanTheClass(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	lc := *env.lc
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	check := func(rel string) (string, error) {
		var warn bytes.Buffer
		writeInstallationServiceImage(t, state, lc.GCPProject, rel)
		err := checkReviewAdmission(&lc, &warn)
		return warn.String(), err
	}
	for _, rel := range []string{"0.15.0", "0.20.0", "0.20.3"} {
		warn, err := check(rel)
		if err == nil || ExitCode(err) != ExitUserError ||
			!strings.Contains(err.Error(), "only from fugaro "+reviewAdmissionSince+" on") {
			t.Fatalf("service at %s: warn = %q, err = %v", rel, warn, err)
		}
		if !strings.Contains(err.Error(), "installation's service is "+rel) {
			t.Errorf("service at %s: the refusal does not name the release the installation's own service records: %v", rel, err)
		}
		if !strings.Contains(err.Error(), "fugaro update") || !strings.Contains(err.Error(), "refused rather than started") {
			t.Errorf("service at %s: the refusal names neither the update that is the whole upgrade nor the fact that it refuses: %v", rel, err)
		}
		// The way out the refusal NAMES has to work, and this one does: the
		// table-driven `fugaro run --pr N --recipe <review-only>` spelling
		// goes through run.go's --pr path, which sets no mode on the task
		// (only fugaro review does, review.go's spec.Mode), so it launches
		// the repository's ordinary coding job — a container with an account
		// of its own — rather than the review-only variant this gate is
		// about. Withholding it would leave the reader with no move but the
		// update, and the review is reviewable today.
		if !strings.Contains(err.Error(), "review the pull request in the run's own job with fugaro run --pr N --recipe "+reviewOnlyRecipe) {
			t.Errorf("service at %s: the refusal names no way to review before the update: %v", rel, err)
		}
		if warn != "" {
			t.Errorf("service at %s: warning %q, want none", rel, warn)
		}
	}
	for _, rel := range []string{reviewAdmissionSince, "0.21.1"} {
		if warn, err := check(rel); err != nil {
			t.Fatalf("service at %s: warn = %q, err = %v", rel, warn, err)
		}
	}
	// An installation whose service image cannot be read as a release — an
	// operator's own digest, or no tfvars at all — is warned about and
	// admitted: its release cannot then be shown, and the alternative is
	// refusing a launch over a file this machine may simply not hold.
	warn, err := check("")
	if err != nil {
		t.Fatalf("a service image with no release: %v", err)
	}
	if !strings.Contains(warn, "whether that service admits the review job's own caller is not checked") {
		t.Errorf("a service image with no release: warning %q, want the not-checked note", warn)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // a machine that holds no workdir for this project
	warn, err = checkReviewAdmissionWarn(&lc)
	if err != nil {
		t.Fatalf("no installation workdir: %v", err)
	}
	if !strings.Contains(warn, "whether that service admits the review job's own caller is not checked") {
		t.Errorf("no installation workdir: warning %q, want the not-checked note", warn)
	}
	if err := checkReviewAdmission(nil, &bytes.Buffer{}); err != nil {
		t.Fatalf("no local config: %v", err)
	}
}

// checkReviewAdmissionWarn is checkReviewAdmission with only its warning
// collected, for the arms a test does not want to write a tfvars for.
func checkReviewAdmissionWarn(lc *localcfg.Config) (string, error) {
	var warn bytes.Buffer
	err := checkReviewAdmission(lc, &warn)
	return warn.String(), err
}

// TestRecipesSkewAdmitsACurrentServiceBesideAnOlderBasePin is the judge's own
// regression (the round after this gate landed): `base_images.base` moves only
// in an update that handles that kind at all — imagesStage.kinds names `base`
// for --base, for a checkout's workflows, or for a catalog build, and nothing
// else — while the credentials service is pinned on every installation. So an
// update run outside a checkout (the common case: `fugaro update` from a
// directory that is not a repository) moves the service and leaves the base pin
// where the last in-checkout update put it, and a gate judging that pin would
// refuse every review on an installation the update had already converged, with
// a remedy that changes nothing. The judge is the service's own record, so the
// older pin beside a current service is admitted.
func TestRecipesSkewAdmitsACurrentServiceBesideAnOlderBasePin(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	lc := *env.lc
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.20.3@sha256:" + strings.Repeat("ab", 32)}
	writeInstallationServiceImage(t, state, lc.GCPProject, reviewAdmissionSince)
	warn, err := checkReviewAdmissionWarn(&lc)
	if err != nil {
		t.Fatalf("a current service beside an older base pin: %v", err)
	}
	if warn != "" {
		t.Errorf("warning %q, want none: the base pin is not this gate's subject", warn)
	}
	// And the same installation one release behind IS refused, so the arm above
	// is the judge reading the service and not the gate having gone quiet.
	writeInstallationServiceImage(t, state, lc.GCPProject, "0.20.3")
	if _, err := checkReviewAdmissionWarn(&lc); err == nil {
		t.Fatal("a 0.20.3 service beside the same older base pin was admitted")
	}
}

// TestDiagnoseSinceNamesARelease: the constant is the release whose runner
// executes the diagnose step, and the guide's own bullet for the step is what
// names it, the way the digest bullet names digestSince (docs/recipes.md).
// Both halves matter to a release cutting the tag: a value that is not a
// release is one no build record can carry, and a guide that names another
// number sends the person reading the refusal to a release the gate does not
// judge with.

// TestDiagnoseRefusalNamesUpdate: the refusal a cloud diagnosis meets is the
// whole of what a person standing in front of a broken machine acts on, so it
// carries the family's three facts (docs/recipes.md): the release whose runner
// first executes the step, the job image it judged and the release that image
// was built from, and the one command that moves it — run at a terminal,
// never in a coding agent's session.

// launch resolves, not only the task field. At critical the mode's own row
// turns level 3 on with nothing in the task and nothing in fugaro.yaml
// (L2.2), and the run inserts a first-line step in a recipe that carries none
// (O7) — neither reaches the task as a field, and a 0.15.0 runner would run
// the loop without them, refusing no recipe over a step it never reaches.

// TestRecipesSkewRefusesTheDefaultAtCriticalOnOldImage: the catalog's own
// `default` is the recipe a run gets when nothing names one, and since 0.16.0
// it writes the adversarial step itself — but what makes a launch of it need a
// runner at reviewLevelsSince is the level the mode's row turns on, which the
// task carries as no field at all. A 0.15.0 job image is refused before it
// accepts the launch, and the refusal names the three things the user acts on:
// the release the image was built from, the release the runner needs, and the
// one command that brings both the installation and this repository's images
// to it (fugaro update).

// TestRecipesSkewRefusesResolvedL3OutsideACheckout: the levels a launch
// resolves are not the task field, and a launch from outside the repository's
// checkout — `fugaro run --repo acme/app` from anywhere else — reads no
// configuration file at all (launchFileConfig), which is a different thing
// from a repository that configures nothing. --mode critical is the
// launcher's own request and is in the task either way, so the level 3 it
// resolves is known here too; a 0.15.0 image runs the launch without the
// adversarial step the mode asks for, in silence.
//
// Mutation (return early from launchReviewLevelsAsk when the file's
// configuration is nil, as an unreadable file's stand-in): the 0.15.0 launch
// below succeeds.
func TestRecipesSkewRefusesResolvedL3OutsideACheckout(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.15.0")
	args := []string{"run", "--repo", "acme/app", "--mode", "critical", "--run-id", "20261007-100000-abcd", "Fix it."}
	_, _, err := execute(t, args...)
	if err == nil || !strings.Contains(err.Error(), "review level 3 (its adversarial step)") || ExitCode(err) != ExitUserError {
		t.Fatalf("0.15.0: err = %v, want the level 3 refusal", err)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.16.0")
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--mode", "critical", "--run-id", "20261007-100000-abce", "Fix it."); err != nil {
		t.Fatalf("0.16.0: %v", err)
	}
}

// TestRecipesSkewRefusesLevelsCarriedByTheTaskLayerOutsideACheckout: a
// launch from outside the repository's checkout reads no fugaro.yaml
// (TestRecipesSkewRefusesResolvedL3OutsideACheckout), but it is not without
// configuration: the task carries the project layer itself (spec.ProjectLayer,
// embedProjectLayer), and the layer's defaults are what any file of that
// repository would have been resolved over. A layer that turns critical on
// by default resolves level 3 with no flag at all, and a layer that writes
// defaults.agent.levels writes a level block; a 0.15.0 image runs either
// launch in silence, so both are the gate's to refuse.
//
// Mutation (resolve the empty configuration as before the fix, dropping the
// layer, in launchReviewLevelsAsk's nil-config branch): the 0.15.0 launches
// below succeed.
func TestRecipesSkewRefusesLevelsCarriedByTheTaskLayerOutsideACheckout(t *testing.T) {
	for _, tc := range []struct{ name, layer, ask string }{
		// The layer's own mode: no --mode, no task field, level 3 from
		// defaults.rigor.
		{"the layer's rigor default", layerWithDefaults("  rigor: { default: critical }\n"),
			"review level 3 (its adversarial step)"},
		// The layer's own levels block (L1.3): the resolution turns no level
		// on, and the block alone is what the 0.15.0 runner cannot read.
		{"the layer's agent.levels", layerWithRoles("levels: { l3: { model: deepseek/deepseek-v4-pro } }"),
			"fugaro.yaml's agent.levels (l3.model)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			publishedLayer(t, f, tc.layer)
			isolateCache(t)
			testutil.IsolateGit(t)
			t.Chdir(t.TempDir())
			writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.15.0")
			_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abcd", "Fix it.")
			if err == nil || !strings.Contains(err.Error(), tc.ask) || ExitCode(err) != ExitUserError {
				t.Fatalf("0.15.0: err = %v, want the refusal naming %q", err, tc.ask)
			}
			writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.16.0")
			if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abce", "Fix it."); err != nil {
				t.Fatalf("0.16.0: %v", err)
			}
		})
	}
}

// TestRecipesSkewRefusesAResolutionThatRefused: config.ResolveLevels returns
// zero levels beside its refusal, and zero reads as "no level is on" — the
// fail-open direction. Since L3.2 the launch refuses on that refusal itself,
// before the task is written, and on every image: a run this launcher may not
// make is not a launch whose image is worth judging, and a runner older than
// reviewLevelsSince is never handed it at all. The configuration here is the
// L1 = L2 guard's (D721): first_line_review on with agent.models naming the
// coder and the reviewer the same model, so level 1 and level 2 resolve to it,
// and the run's own bootstrap refuses the same task (L4.2).
//
// Mutation (read the refusal's zero levels as its answer, as `levels, _, _ :=
// config.ResolveLevels(...)` does): the launches below succeed.
func TestRecipesSkewRefusesAResolutionThatRefused(t *testing.T) {
	f := newCloudFixture(t)
	// The two models are the layer's (S1, D3237): a repository's file decides
	// no model, and what ResolveLevels refuses on is the configuration the run
	// resolves, layer included.
	publishedLayer(t, f, layerWithAgent("auth: api-key, model: deepseek/deepseek-v4-pro, "+
		"models: { coder: deepseek/deepseek-v4-pro, reviewer: deepseek/deepseek-v4-pro, background: claude-haiku-4-5 }"))
	checkoutWorkflows(t, "  first_line_review: \"on\"\n",
		"  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	anchorCheckoutFile(t)
	for _, image := range []string{"ghcr.io/dimipaun/fugaro-base:0.15.0", "ghcr.io/dimipaun/fugaro-base:0.16.0"} {
		writeBuildRecord(t, f, appSlug, "web", image)
		_, _, err := execute(t, "run", "--repo", "acme/app", "--mode", "critical", "--run-id", "20261007-100000-abcd", "Fix it.")
		if err == nil || !strings.Contains(err.Error(), "l2.model and l1.model are both deepseek/deepseek-v4-pro") || ExitCode(err) != ExitUserError {
			t.Fatalf("%s: err = %v, want the same-model refusal", image, err)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("the refused launches started %d executions, want none", n)
	}
}

// TestRecipesSkewJudgesAProjectOrCatalogRecipe: the L1 insertion ask is not
// blind to a recipe the launcher did not read out of a checkout, because a
// project or catalog recipe never needs one: the launcher embeds its text in
// the task when it resolves the name (taskRecipeEmbedding), so the task's own
// bytes are the recipe the run gets and its steps are judged from them, the
// same as a repository recipe's.
//
// Mutation (drop the embedded text from the gate's read, so a project or
// catalog recipe reaches config.ResolveLevels as nil): the 0.15.0 launch below
// succeeds, silently dropping the first-line step the run would insert.
func TestRecipesSkewJudgesAProjectOrCatalogRecipe(t *testing.T) {
	for _, tc := range []struct{ name, recipe, text string }{
		{"a project recipe", "mine", "version: 1\nname: mine\nsteps:\n  - review: {}\n"},
		{"a catalog recipe", "solo", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			if tc.text != "" {
				projectRecipesFixture(t, f, map[string]string{tc.recipe: tc.text})
			}
			checkoutWorkflows(t, "  first_line_review: \"on\"\n", "  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")
			writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.15.0")
			_, _, err := execute(t, "run", "--repo", "acme/app", "--recipe", tc.recipe, "--mode", "pro", "--run-id", "20261007-100000-abcd", "Fix it.")
			if err == nil || !strings.Contains(err.Error(), "review level 1 (a first-line step the run inserts) needs a job image") || ExitCode(err) != ExitUserError {
				t.Fatalf("0.15.0: err = %v, want the level 1 refusal", err)
			}
			writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.16.0")
			if _, _, err := execute(t, "run", "--repo", "acme/app", "--recipe", tc.recipe, "--mode", "pro", "--run-id", "20261007-100000-abce", "Fix it."); err != nil {
				t.Fatalf("0.16.0: %v", err)
			}
		})
	}
}

// TestRecipesSkewJudgesARecipeItCannotRead: a repository recipe carries its
// name alone in the task (the runner reads the file at the ref), so a launch
// whose checkout has not got that file leaves the recipe's steps unknown
// rather than absent — config.ResolveLevels then reports Inserted false
// because it was handed no recipe, and reading that as "no first-line step to
// insert" would be the one direction this gate must not fail in: a 0.15.0
// runner would drop the insertion in silence. Unknown asks, the conservative
// way every other gate here treats a file it cannot read.
func TestRecipesSkewJudgesARecipeItCannotRead(t *testing.T) {
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	ctx := context.Background()
	// Not a checkout of acme/app at all, which is the shape of every way this
	// read fails: repoRecipeForGate returns nil for each of them.
	unread := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "mine", Source: "repo"}}
	rcp, unknown := launchRecipeForLevels(ctx, unread)
	if rcp != nil || !unknown {
		t.Fatalf("recipe = %+v, unknown = %v, want an unreadable repository recipe", rcp, unknown)
	}
	// The ask then says what it could not settle, rather than nothing.
	cfg := &config.Config{}
	cfg.Agent.FirstLineReview = "on"
	levels, _, err := config.ResolveLevels(config.LevelInputs{Config: cfg, Mode: rigor.Pro})
	if err != nil {
		t.Fatalf("resolving a pro run's levels: %v", err)
	}
	if !levels.L1.On || levels.L1.Inserted {
		t.Fatalf("levels = %+v, want level 1 on with no insertion known", levels)
	}
	if ask := reviewLevelsAsk(levels, nil, cfg, nil, unknown); ask !=
		"review level 1 (a first-line step the run inserts unless its recipe carries one, and this checkout has not got that file)" {
		t.Errorf("an unreadable recipe asked %q", ask)
	}
	// Two controls, so the ask is not simply always on: the runner's own
	// choice carries no name to read (the catalog default, whose file writes
	// a first_line step), and a recipe in the task's own text was read.
	if rcp, unknown := launchRecipeForLevels(ctx, &task.Spec{Version: 1, Repo: "acme/app", Recipe: nil}); rcp != nil || unknown {
		t.Errorf("the runner's own choice: recipe = %+v, unknown = %v", rcp, unknown)
	}
	embedded := &task.Spec{Version: 1, Repo: "acme/app", Recipe: &task.Recipe{Name: "mine", Source: "project",
		YAML: "version: 1\nname: mine\nsteps:\n  - review: {}\n"}}
	if rcp, unknown := launchRecipeForLevels(ctx, embedded); rcp == nil || unknown {
		t.Errorf("a recipe the task carries: recipe = %+v, unknown = %v", rcp, unknown)
	}
	if ask := reviewLevelsAsk(levels, nil, cfg, nil, false); ask != "" {
		t.Errorf("a recipe that was read asked %q, want nothing", ask)
	}
}

// TestRecipesSkewRefusesReviewLevelsWithoutABuildRecord: the gate's judge is
// the build record, which is what says which binary the image runs: a launch
// that asks for levels and has no record to read is refused rather than waved
// through — a record that is missing, unreadable or silent about its base is
// not evidence of an image that acts on levels, and a 0.15.0 runner accepts the
// keys and acts on none of them.
//
// Mutation (make checkReviewLevelsImage return nil for a record it cannot
// read): both refusals below disappear and the launches stand.
func TestRecipesSkewRefusesReviewLevelsWithoutABuildRecord(t *testing.T) {
	f := newCloudFixture(t)
	checkoutWorkflows(t, "", "  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	// No record at all is the case this test opens with, and the fixture's own
	// build record is one (AB4, F7: a launch that mints needs the seal's image
	// gate to find a record it can read).
	if err := removeBuildRecord(f); err != nil {
		t.Fatal(err)
	}
	levels := filepath.Join(t.TempDir(), "levels.yaml")
	if err := os.WriteFile(levels, []byte("l2:\n  none: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	launch := func(id string) error {
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", id, "--review-levels", levels, "Fix it.")
		return err
	}
	if err := launch("20261007-100000-abcd"); err == nil ||
		!strings.Contains(err.Error(), "the task's review_levels (l2.none) needs a job image") ||
		!strings.Contains(err.Error(), "has no build record") || ExitCode(err) != ExitUserError {
		t.Fatalf("no record: err = %v, want the levels gate's refusal", err)
	}
	data, err := json.Marshal(imagecheck.Record{Version: 1, Repo: "acme/app", Workflow: "web", FugaroVersion: "0.5.0"})
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, imagecheck.RecordKey(appSlug, "web"), string(data))
	if err := launch("20261007-100000-abce"); err == nil ||
		!strings.Contains(err.Error(), "the task's review_levels (l2.none) needs a job image") ||
		!strings.Contains(err.Error(), "does not say which base image it was built from") {
		t.Fatalf("a record with no base_ref: err = %v, want the levels gate's refusal", err)
	}
	// And a dated record is what the launch is judged on: at the release the
	// gate names, the same launch stands.
	writeBuildRecord(t, f, appSlug, "web", release0160)
	if err := launch("20261007-100000-abcf"); err != nil {
		t.Fatalf("0.16.0: %v", err)
	}
}

// TestRecipesSkewRefusesTheOwnerFloorOnOldImage: the owner's floor (D722, G1)
// is the one thing about levels a repository's own configuration cannot
// express — it lives in the policy node, which only the owner writes — and a
// run it raises has to be refused on an image whose runner reads no levels at
// all: a 0.15.0 run drops the floor in silence, which is the state D722 exists
// to prevent. Driving the whole launch pins the gate's own policy read, the
// mode the floor is looked up under, and the ask it produces together.
//
// Mutation (drop the floor read from launchReviewLevelsAsk, so floor stays
// nil): the 0.15.0 launch below succeeds.
func TestRecipesSkewRefusesTheOwnerFloorOnOldImage(t *testing.T) {
	f := newLaunchBudget(t, "enforce")
	// The node is the current version's, so policyImageGate judges the image
	// first: a job image older than the release that introduced the node's
	// version is refused there, before the floor's own gate is reached. That
	// is what the 0.15.0 image meets below, and it is the refusal that matters
	// to the owner (the run never starts on an image that cannot read the node,
	// floor or no floor).
	publishPolicy(t, f, `{"version":`+strconv.Itoa(projectpolicy.Version)+`,"allow_repos":["github/acme/*"],"review_floor":{"pro":["l3"]}}`)
	isolateCache(t)
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.15.0")
	_, _, err := execute(t, "run", "--repo", "acme/app", "--mode", "pro", "--run-id", "20261007-100000-abcd", "Fix it.")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("0.15.0: err = %v, want a user-error refusal of the old image", err)
	}
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+projectpolicy.VersionSince[projectpolicy.Version])
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--mode", "pro", "--run-id", "20261007-100000-abce", "Fix it."); err != nil {
		t.Fatalf("0.16.0: %v", err)
	}
}

// TestAdversarialSinceHasAReleaseBullet: adversarialSince names 0.16.0, which
// is not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestSharedSinceHasAReleaseBullet). Nothing else ties the number
// the gate accepts to the release L4.2 ships in, and a release that landed
// level 3 elsewhere would otherwise keep refusing images that can run it.

// TestReviewLevelsSinceHasAReleaseBullet: reviewLevelsSince names 0.16.0, which
// is not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestAdversarialSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose runner acts on levels, and a
// release that landed them elsewhere would otherwise keep refusing images that
// can run them.

// TestReviewJobSinceHasAReleaseBullet: reviewJobSince names 0.20.0, the release
// whose runner can serve a review launch, and docs/release.md's Before-you-tag
// list is the only reader that holds the constant to a release — every other
// *Since constant has the same bullet doing the same job for it
// (TestReviewLevelsSinceHasAReleaseBullet). Nothing else ties the number the
// gate accepts to a runner that can serve the launch, which is what CSR11's
// flip made decide something: while reviewJobAdmitted was false the gate was
// never reached, which is how 0.19.0 — a release that deploys the variant and
// has no model path to serve a launch on it — stayed the value for two
// releases, and how the drift was invisible.
//
// Mutation (run, restored): leave the constant at "0.19.0" and change nothing
// else — this fails naming the bullet, which carries 0.20.0.

// TestReviewAdmissionSinceHasAReleaseBullet holds the review launch's second
// half to the same reader its sibling has: the checklist is where a release
// verifies the constant, and this one is the release whose credentials service
// admits the class — not the release whose runner can serve the launch, which
// is reviewJobSince's and a different thing.

// TestReviewJobSinceCitationsPointAtItsOwnLine: the plan cites this constant by
// line, three times, in the section that moves it — and the citation checks
// (TestDocsCloudSeniorReviewCitationsResolve) hold a cited line only to being a
// line of the named file, so a number that drifted with an edit above it keeps
// passing while sending a reader to a paragraph about something else. That is
// how this constant's own citations went stale in the change that moved it: the
// numbers were checked, and they were wrong. A paragraph that names the
// constant and cites one of its two homes has to cite the line that holds it.

// TestCheckCloneImageSince (review finding 1, HIGH): checkCloneImageSince
// judges base_images.base's own release directly, since a checkout: clone
// workflow's job has no derived image and so no build record to judge. One
// row per threshold it backs (recipesSince, layeredSince, each refusing an
// image that predates it), plus a dev/custom ref under one of those other
// thresholds (warned about, not refused: its release is unknown). cloneSince
// itself is pinned separately, in TestCheckCloneImageSinceAtCloneSince, with
// the message shape the cloneShipped flip gave it (the ordinary "upgrade
// your base image" refusal); folding it into this generic loop would mean
// asserting two different shapes here.

// TestCheckCloneImageSinceAtCloneSince: cloneSince's own threshold, with
// cloneShipped true (0.9.0 shipped the flip) — the case the flip changed.
// Before it, no release ran FUGARO_CHECKOUT at all, so this gate refused a
// checkout: clone launch on every image, dev refs included, with wording
// saying the runner side was not released yet. Now it judges cloneSince the
// way every other *Since gate judges its release: an image older than
// 0.7.5 (the release whose runner reads FUGARO_CHECKOUT and makes the
// blobless clone) is refused with the ordinary "upgrade your base image"
// line, a ref with no release tag is warned about and let through, and an
// image at cloneSince or later passes.
//
// Mutation (run, restore): set cloneShipped back to false in
// recipes_skew.go, and the 0.7.0 row and the dev-ref row both fail — the
// refusal comes back with the not-released-yet wording, and the dev ref is
// refused where this test wants a warning. That is what makes this the
// enabled-state pin for the launch gate.

// TestCheckCloneRecipeImage mirrors TestCheckRecipeImage for a checkout:
// clone workflow: the same subject/alt wording (recipe name, or
// fugaro.yaml's agent.recipe, with --recipe default named unless the
// carried recipe already is one), judged against base_images.base instead
// of a build record.

// TestRecipeV07NeedsA07Image: a recipe using a 0.7.0 construct (here the
// catalog's standard, with bounce) is refused on a build record whose
// base_ref predates 0.7.0 even though it is at or after recipesSince
// (0.5.0): the same shape as TestCheckRecipeImage's 0.5.0 gate, one version
// higher. The catalog default carries no 0.7.0 construct and is not held to
// 0.7.0 for one -- it is held to 0.16.0 instead, for the adversarial step it
// carries since that release, which is the gate below.

// TestCloneRecipeV07NeedsA07Image is TestRecipeV07NeedsA07Image for a
// checkout: clone workflow: an embedded recipe using a 0.7.0 construct is
// judged against recipesV07Since on base_images.base itself, and the catalog
// default, which carries none, against the 0.16.0 its adversarial step needs.

// TestRefuseCatalogSwitches pins plan P4 and Task 4 step 2 for the route
// switches, both halves of the gate, because FUGARO_MODEL_PROVIDERS is decoded
// with DisallowUnknownFields (internal/runner/providers.go) and a decode
// failure is a hard bootstrap error, so which half applies decides whether a
// route that sets require_zdr or price_policy may be deployed at all. While no
// release reads the keys, every route that sets one is refused before any
// cloud effect, naming the release that will read it and both ways out (leave
// it unset, or price the model under model_prices); that half is inert now
// that catalogShipped is true, and is asked here through the flag the gate
// takes. The shipped half, which is the one fugaro update --repo really runs,
// judges the installation's base image the way the clone gate does: a release
// that predates catalogSince is refused, naming the release and the command
// that moves the image, a non-release ref is only warned about, and no base
// image at all passes because infra.Repo then builds the job from this
// release's own image, which reads the keys.
//
// "Set" is ProvidersEnv's own meaning in every case below: the omitempty tags
// write the key whenever the owner set it, its default value included, so this
// gate and the job's own value are read against each other.

// TestGateCatalogSwitches is repoEngine's guard around the refusal above:
// --forget and --plan-only pass it through (nothing is deployed; the plan can
// still be shown), and --print-vars is judged with its warning on stderr, so
// stdout stays the Terraform variables alone.

// TestPolicyVersionSinceRowOneIsTheModel: version 1 is the policy model
// itself, so projectpolicy.VersionSince's first row is the release policySince
// names. The two are separate on purpose (that one is the model's release, the
// table is per version, and its own guard is in internal/projectpolicy), and
// this is the one place they must agree.
func TestPolicyVersionSinceRowOneIsTheModel(t *testing.T) {
	if got := projectpolicy.VersionSince[1]; got != policySince {
		t.Errorf("projectpolicy.VersionSince[1] = %q, want policySince (%q)", got, policySince)
	}
}

// TestPolicyTooNewFixNamesTheRelease is doctor's fix line for a node ahead of
// this binary: the upgrade, naming the release that introduced the version on
// the node when the table knows it. It is pinned directly because the branch
// is not reachable through a launch on this release — this binary understands
// version 2, so every too-new node it meets is version 3 or above, and the
// table's rows end at 2 — while a release that reads an older line (an 0.8.1
// patch carrying this fix) meets version 2 exactly, which is the case below.
func TestPolicyTooNewFixNamesTheRelease(t *testing.T) {
	fix := policyTooNewFix(2)
	for _, want := range []string{"upgrade Fugaro", "fugaro 0.8.5", "version 2"} {
		if !strings.Contains(fix, want) {
			t.Errorf("policyTooNewFix(2) = %q, want %q", fix, want)
		}
	}
	if strings.Contains(fix, policySince) {
		t.Errorf("policyTooNewFix(2) = %q: it names policySince, the release the model ships in, which the operator of a version-1 binary already runs", fix)
	}
	// A version no row names: the upgrade alone, and no release borrowed from
	// the table's other rows.
	fix = policyTooNewFix(99)
	if !strings.Contains(fix, "upgrade Fugaro") || !strings.Contains(fix, "version 99") {
		t.Errorf("policyTooNewFix(99) = %q, want the plain upgrade naming the version", fix)
	}
	for _, rel := range projectpolicy.VersionSince {
		if strings.Contains(fix, rel) {
			t.Errorf("policyTooNewFix(99) = %q: it names %s, a release the table knows for another version", fix, rel)
		}
	}
}

// configSkewLevelsHead is configSkewHead with review level 2 written as level
// (a key of its own block): the file the noneModelSince launches below check
// out.
func configSkewLevelsHead(level string) string {
	return strings.Replace(configSkewHead, "agent: { auth: api-key }", "agent: { auth: api-key, levels: { l2: { "+level+" } } }", 1)
}

// TestRunRefusesTheNoneModelOnAnOlderBaseImage is noneModelSince's launch gate.
// The layer writes the literal, and not the repository's file: a level's model
// is a lifted key (S1, D3237), so the file's copy is dropped before the merge
// and the layer is the only text a run resolves — the gate is judged on where
// the resolution read it (R2). A level written `model: none` is the level's own
// switch written the other way, and the releases that act on levels without knowing the spelling —
// reviewLevelsSince through the release before this one — decode the block and
// resolve the level on the model ID `none`: the level the file switched off is
// run where no allowed_models ceiling refuses it, and dies at bootstrap where
// one does, and neither is the skip the file asks for. The levels gate beside
// this one cannot catch it: it asks whether the runner acts on levels at all,
// and these releases do. The judge is the workflow's build record, as every
// checkImageSince gate's is, and the boundary is the constant's own.

// TestRunRefusesTheLayersNoneModelOnAnOlderBaseImage: the other text that can
// write the literal is the project layer's defaults.agent.levels, and the
// subject says so — that block is the operator's to rewrite and publish again,
// it reaches every repository of the project, and a repository's own file says
// nothing about it.

// TestRunDoesNotGateTheOtherSpelling: the gate is the literal's, so the switch
// written the way every release since reviewLevelsSince reads it is never held
// to noneModelSince — the shape the title gate has for a launch with no
// --title, and the levels gate for a launch that asks for nothing.

// TestNoneModelSinceHasAReleaseBullet: noneModelSince names 0.21.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestReviewLevelsSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose runner folds the literal into
// the level's switch, and a release that landed it elsewhere would otherwise
// keep refusing images that can skip the level.

// TestRecipesSkewRefusesTheNoneModelInTheTaskLayerOutsideACheckout: a launch
// from outside the repository's checkout reads no fugaro.yaml
// (TestRecipesSkewRefusesResolvedL3OutsideACheckout), and the task then carries
// the project layer itself (spec.ProjectLayer, embedProjectLayer) — the same
// configuration launchReviewLevelsAsk resolves over, which is why this gate
// reads it too (launchLevelsConfig). A layer whose defaults.agent.levels names
// a level's model none is text no file of the repository has to carry, and a
// job image between reviewLevelsSince and noneModelSince resolves that level on
// the model ID none: the level the layer switched off is run, or the run dies
// at bootstrap under an allowed_models ceiling. Gating on the file alone skips
// the launch in silence.
//
// Mutation (gate on launchFileConfig alone, as the gate was first wired): the
// 0.20.0 launch below succeeds with the layer's level running.

// TestRecipesSkewRefusesTheNoneModelInALayerWithNoDefaultProfile: the
// configuration a launch outside a checkout resolves is the task's own layer
// over a synthetic anchor (launchLayerConfig), and that anchor carries no
// workflow of its own: a layer that names no default_profile therefore does not
// resolve over it, and the resolution's failure is not a reason to read nothing.
// The layer is text the run reads — the file at the ref resolves it once the run
// has one — so the gate that reads the text has to see it: without that, a level
// the layer switched off with `model: none` runs on a pre-0.21.0 image in
// silence, which is the failure this gate exists for.

// configSkewStopFraction is configSkewHead with the stop rule's time half
// written: the file the stopFractionSince launches below check out.
func configSkewStopFraction(value string) string {
	return strings.Replace(configSkewHead, "agent: { auth: api-key }", "agent: { auth: api-key, review_stop_fraction: "+value+" }", 1)
}

// TestRunRefusesTheStopFractionOnAnOlderBaseImage is stopFractionSince's launch
// gate. agent.review_stop_fraction is read by the config decoder, not by the
// runner's logic: a release before this one decodes fugaro.yaml with
// KnownFields, so the key alone — whatever it says, 0 included — fails the run
// at bootstrap, after the launch was paid for, on a key nobody can do anything
// about any more (TestRunRefusesRigorOnAnOlderBaseImage's own reason). The
// judge is the workflow's build record, as every checkImageSince gate's is, and
// the boundary is the constant's own.

// TestRunGatesTheStopFractionWrittenAsZero: the key is refused by an older
// runner whatever it says, so the gate reads the text and not the resolved
// value: 0 resolves to the default (the old behaviour, nothing to do with the
// run's outcome) and still has to be gated. Reading Agent.ReviewStopFraction
// would let this launch through to a bootstrap failure.

// TestRunRefusesTheLayersStopFractionOnAnOlderBaseImage: the other text that
// can write the key is the project layer's defaults.agent.review_stop_fraction,
// and the subject says so — that block is the operator's to rewrite and publish
// again, it reaches every repository of the project, and a repository's own
// file says nothing about it.
//
// It is the key being written that is judged and not the value it holds, so a
// layer writing it null is gated exactly as one writing a share: an older
// runner's decoder refuses the key whatever it says, and the layer's own
// answer (ProjectLayer.SetsStopFraction) counts the null, which SetsDefault
// does not.

// TestStopFractionSinceHasAReleaseBullet: stopFractionSince names 0.22.0, which
// is not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestNoneModelSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose config reader knows the key, and
// a release that landed it elsewhere would otherwise keep refusing images that
// read it.

// TestStopFractionSinceIsTheReleaseTheDocsName: the key's own documentation
// names the release the gate holds the job image to — the schema's sentence,
// which a reader of fugaro.yaml and of the layer sees, and internal/config's
// for the layer's field — the way TestJobsSinceIsTheReleaseTheDocsName holds
// the layer's jobs: block. A reader told to upgrade for a release that does not
// read the key moves an image for nothing, and one told nothing meets the
// bootstrap failure the gate exists to prevent.

// stopFractionSkewLayer is a project layer that writes
// defaults.agent.review_stop_fraction, the layer's half of the key, as the
// text says it: what an older runner's decoder refuses is the key, whatever it
// holds, so `null` is a layer this test asks about exactly as `0.5` is.
func stopFractionSkewLayer(t *testing.T, written string) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  agent: { review_stop_fraction: "+written+" }\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	// The premise: the gate reads the key being written and not the value it
	// holds, so the layer reports it set whatever it is written as — a share,
	// the default, and the null a resolved-value test would read as no key.
	if !l.SetsStopFraction() {
		t.Fatalf("the layer writing review_stop_fraction: %s does not report the key as set", written)
	}
	return l
}

// TestUpdateRepoRefusesStopFractionOnAnOlderBaseImage is stopFractionSince's
// fugaro update --repo gate, the same shape as gitAuthorSince's
// (TestUpdateRepoRefusesGitAuthorOnOlderBaseImage): both files are decoded
// strictly by every release, so a runner older than the release that reads the
// key dies at bootstrap, and the converge refuses to deploy a job that would.
// The boundary is the constant's own: one release below is refused, the
// constant and one above pass, a base that is not a release only warns, and no
// base at all passes.
//
// The judged half is the key being written and not the value it holds: the
// repository half is judged through RepoStopFractionSet, so a file writing 0 —
// the default, which asks for nothing the release below does not already do —
// is refused exactly as one writing 0.5, and a repository that writes no key
// asks nothing of the image.

// TestValidateWarnsThatStopFractionNeedsEveryJobImage: the file is valid — the
// skew is the installation's, not the file's — so fugaro validate warns rather
// than refusing, the shape rigorImageWarnings and gitAuthorImageWarnings have,
// and names both ways to move an image (the installation's base, and a
// workflow's own). The key written 0 counts: it is the line an older runner
// refuses, whatever it says.

// validateStopFraction runs fugaro validate --json on a repository file whose
// agent block carries the key, in a directory that is no checkout and has no
// project config: the file's own key is all this judges.
func validateStopFraction(t *testing.T, lines string) validateOutput {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github, base_branch: main }\nagent:\n  auth: api-key\n" + lines +
		"workflows:\n  app: { commands: { build: go build ./..., test: go test ./... } }\n"})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	if err != nil {
		t.Fatalf("err = %v, want a valid file: %+v", err, doc.Problems)
	}
	return doc
}

// configSkewTriage is configSkewHead with the triage stage's switch written:
// the file the triageSince launches below check out.
func configSkewTriage(value string) string {
	return strings.Replace(configSkewHead, "agent: { auth: api-key }", "agent: { auth: api-key, triage: "+value+" }", 1)
}

// triageSwitched is the configuration refuseTriageSkew judges: the repository
// file's key written at value, which is the pair config.Resolve carries into a
// run — RepoTriageSet beside the switch's own field. A nil *config.Config is a
// file that writes no key at all, which is the state the gate passes.
func triageSwitched(value bool) *config.Config {
	return &config.Config{RepoTriageSet: true, Agent: config.Agent{Triage: &value}}
}

// TestLauncherRefusesTriageOnAnOlderImage is triageSince's gate, both halves of
// it. agent.triage is read by the config decoder and not by the runner's logic:
// a release before this one decodes fugaro.yaml with KnownFields, so the key
// alone — whatever it says, `true` included — fails the run at bootstrap, after
// the launch was paid for, on a key nobody can do anything about any more. The
// stage it switches is new in this release as well, so the image's runner has
// nothing to run either way: the way out with no image to move is to remove the
// key, and the refusal says so.
//
// The judge is the workflow's build record, as every checkImageSince gate's is,
// and the boundary is the constant's own: one release below is refused, the
// constant and one above pass, a base that is not a release only warns, and no
// base at all passes.

// TestTriageSinceHasAReleaseBullet: triageSince names 0.23.0, which is not
// tagged, so docs/release.md's Before-you-tag list is what holds the constant to
// the release actually cut — the job every other *Since constant's bullet does.
// Nothing else ties the number the gate accepts to the release whose config
// reader knows the key, and a release that landed it elsewhere would otherwise
// keep refusing images that read it.

// TestTriageSinceIsTheReleaseTheDocsName: the key's own documentation names the
// release the gate holds the job image to — the schema's sentence, which a
// reader of fugaro.yaml sees. A reader told to upgrade for a release that does
// not read the key moves an image for nothing, and one told nothing meets the
// bootstrap failure the gate exists to prevent.

// configSkewReviewAgainstTask is configSkewHead with the review-against-task
// switch written: the file the reviewSpecSince launches below check out.
func configSkewReviewAgainstTask(value string) string {
	return strings.Replace(configSkewHead, "agent: { auth: api-key }", "agent: { auth: api-key, review_against_task: "+value+" }", 1)
}

// reviewAgainstTaskSwitched is the configuration
// refuseReviewAgainstTaskSkew judges: the repository file's key written at
// value, which is the pair config.Resolve carries into a run —
// RepoReviewAgainstTaskSet beside the switch's own field. A nil *config.Config
// is a file that writes no key at all, which is the state the gate passes.
func reviewAgainstTaskSwitched(value bool) *config.Config {
	return &config.Config{RepoReviewAgainstTaskSet: true, Agent: config.Agent{ReviewAgainstTask: &value}}
}

// TestReviewAgainstTaskKeyGatedOnImage is reviewSpecSince's launch gate for the
// repository's own key: agent.review_against_task is read by the config decoder
// and not by the runner's logic, so a release before this one decodes
// fugaro.yaml with KnownFields and the key alone — whatever it says, `true`
// included — fails the run at bootstrap, after the launch was paid for, on a key
// nobody can do anything about any more. The check the key switches is new in
// this release as well, so the image's runner runs no review against a task
// either way: the way out with no image to move is to remove the key, and the
// refusal says so.
//
// The judge is the workflow's build record, as every checkImageSince gate's is:
// one release below the constant is refused. The admitted side is the identity
// floor now (identitySince, the later of the two): every launch asks the
// installation's service for its ticket (LM18), so the release the constant
// itself draws can no longer be launched at all.

// TestReviewAgainstTaskValidateWarns: the file is valid — the skew is the
// installation's, not the file's — so fugaro validate warns rather than
// refusing, the shape triageImageWarnings has, and names both ways to move an
// image (the installation's base, and a workflow's own). The key written at
// either value counts: it is the line an older runner refuses, whatever it says.

// validateReviewAgainstTask runs fugaro validate --json on a repository file
// whose agent block carries the key, in a directory that is no checkout and has
// no project config: the file's own key is all this judges.
func validateReviewAgainstTask(t *testing.T, lines string) validateOutput {
	t.Helper()
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": "version: 1\nproject: example\ngit: { provider: github, base_branch: main }\nagent:\n  auth: api-key\n" + lines +
		"workflows:\n  app: { commands: { build: go build ./..., test: go test ./... } }\n"})
	out, _, err := execute(t, "validate", "--json", filepath.Join(dir, "fugaro.yaml"))
	var doc validateOutput
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("output %q: %v", out, jerr)
	}
	if err != nil {
		t.Fatalf("err = %v, want a valid file: %+v", err, doc.Problems)
	}
	return doc
}

// TestUpdateGatesReviewAgainstTask is fugaro update --repo's half of the gate,
// which a launch from outside the repository's checkout has nothing else to
// stand on: it reads no fugaro.yaml, so the key the run will find once it has
// one is judged by the operator's own converge (gateReviewAgainstTask). The
// judged half is the key being written and not the value it holds — an older
// runner's decoder refuses the key whatever it says — and the way out the
// refusal offers is worded for the answer the file wrote.

// TestReviewSpecSinceHasAReleaseBullet: reviewSpecSince names 0.27.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does. The constant has two halves, and the bullet has to name both:
// the fields a launcher drops (review_spec, from_findings, own_text) and the
// repository's key a launch refuses (agent.review_against_task), with the four
// call sites of the key's gate.

// TestRecipesSkewRefusesEscalationOnOldImage: a recipe holding the escalation
// constructs — a review step's hand_over, or the rebase step — needs a job
// image whose runner holds them, which is one release for both
// (escalationSince, E5), and the catalog's two escalation recipes are held to
// that release by name as well (escalationRecipeNamed). 0.22.0 knows every
// other recipe construct and refuses both outright, so the whole recipe would
// die at bootstrap with the launch already paid for: the gate turns that into a
// refusal at the launcher's terminal, for a derived image (checkRecipeImage), a
// checkout: clone workflow's base image (checkCloneRecipeImage), a repository
// recipe (repoRecipeForGate) and a project recipe (the embedded text,
// embeddedRecipeOf) alike.

// TestEscalationSinceHasAReleaseBullet: escalationSince names 0.23.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestAdversarialSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release that ships hand_over and the rebase
// step, and a release that landed them elsewhere would otherwise keep refusing
// images that can run them.

// TestRecipesSkewRefusesMergeJudgeOnAnImageWithoutTheStep: the judge's recipe
// needs a job image whose runner holds the merge_judge step, which is a
// release later than the mode the recipe runs in (mergeJudgeSince, E6). 0.24.0
// reads mode: evaluate — the mode the judge's task carries, so the evaluate
// gate admits the launch — and refuses the step outright ("is not a step
// type"), so the run dies at bootstrap with the launch already paid for and
// nothing judged. What judges it is therefore the recipe's own constructs,
// from the text a catalog launch carries, and the catalog's name for a task
// that carries none.

// TestMergeJudgeSinceHasAReleaseBullet: mergeJudgeSince names 0.25.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestEvaluateSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose runner holds the merge_judge
// step, and a release that landed the step elsewhere would otherwise keep
// refusing images that have it.

// mergeJudgeCraftSkewHead is configSkewHead with the judge's craft written, the
// repository half of the key this gate judges. The block is written empty —
// which sets neither half of the craft and so inherits both — because it is the
// key an older runner's KnownFields decoder refuses and not the values it
// holds: the same reason visionSkewHead's slot is judged whatever it names.
const mergeJudgeCraftSkewHead = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nagent: { auth: api-key, crafts: { merge-judge: {} } }\n"

// mergeJudgeCraftSkewLayer is the project layer
// TestRunRefusesTheLayersMergeJudgeCraftOnAnOlderBaseImage publishes:
// testProjectLayer's own text with the key written under defaults.agent.crafts,
// its other home (config.Scopes: InProject | InRepo). The block is written
// empty — which sets neither half of the craft — for visionSkewLayer's reason:
// the layer's text writes the key, an older runner refuses it whatever it
// holds, and a gate that read the resolved craft would see the coder's and
// launch. A null leaf is not an option here, as it is for the vision slot: a
// craft is a block of keys, so the layer's own validator refuses `merge-judge:`
// before any runner meets it.
const mergeJudgeCraftSkewLayer = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  git: { provider: github }\n  agent: { auth: api-key, crafts: { merge-judge: {} } }\nprofiles:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\ndefault_profile: svc\n"

// TestMergeJudgeCraftSinceRefusesAnOlderImage is mergeJudgeSince's gate on the
// judge's craft, the half the finding that added it named: a repository whose
// fugaro.yaml writes agent.crafts.merge-judge launched against a job image
// older than the release was deployed and then died at bootstrap, on a key
// nobody could do anything about any more — "field merge-judge not found in
// type config.Crafts", refused by the runner's own strict decoder. The judge is
// the workflow's build record, as it is for every other per-workflow image gate
// (checkImageSince), and the key is what is judged and not the craft it names.

// TestMergeJudgeCraftSinceAllowsTheReleaseItself: the boundary is the
// constant's own — one release below is refused, the constant's release and one
// above launch — and a configuration that writes no judge craft is never held
// to it, which is the shape every other key's gate has. The control is also the
// gate's scope: the four other crafts are 0.24.0's keys, so a file that writes
// them is admitted on the image below.

// TestRunRefusesTheLayersMergeJudgeCraftOnAnOlderBaseImage: the key's other home
// is the project layer, and the subject says so — that key is the operator's to
// remove and it breaks every repository of the project whose job image is
// older, while the repository's own file says nothing about it. The layer
// writes the key with nothing under it, so a gate that read the resolved craft
// would launch a run that dies at bootstrap on a line the operator did write.

// TestPairImageWhy: a pair is dropped when either judge of the job image — the
// installation's base image or the base its build record was built FROM —
// predates abSince, and sampled on when neither can show a release at all.

// visionSkewHead is configSkewHead with the vision slot written: the key
// visionSince's launch gate judges, which V1 gave the two homes every
// project-layer key has (config.Scopes: InProject | InRepo) and which no
// release before V3 refused a launch over.
const visionSkewHead = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nagent: { auth: api-key, models: { vision: deepseek/deepseek-v4.1-flash } }\n"

// visionSkewLayer is the project layer TestRunRefusesTheLayersVisionOnAnOlderBaseImage
// publishes: testProjectLayer's own text with the vision slot written under
// defaults.agent.models, the second home the key has. It is written with
// nothing under it — a null leaf — because that is the shape that tells the
// gate's reader from the resolved value: the layer's text writes the key, an
// older runner's KnownFields decoder refuses it whatever it holds, and
// ProjectLayer.SetsDefault answers false for a null while the gate has to fire.
const visionSkewLayer = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  git: { provider: github }\n  agent: { auth: api-key, models: { vision: } }\nprofiles:\n  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\ndefault_profile: svc\n"

// TestVisionSinceRefusesAnOlderImage is visionSince's launch gate and V3's red
// step: before it, a task whose job image predates the release launched against
// a configuration carrying agent.models.vision and died inside the runner, at
// bootstrap, on a key nobody could do anything about any more. The judge is the
// workflow's build record, as it is for every other per-workflow image gate
// (checkImageSince), and the key is what is judged and not the model it names:
// an older runner's decoder refuses the line whatever it holds.

// TestVisionSinceAllowsTheReleaseItself: the boundary is the constant's own —
// one release below is refused, the constant's release and one above launch —
// and a configuration that writes no vision slot is never held to it, which is
// the shape every other key's gate has (a file that writes nothing asks the
// older runner for nothing).

// TestRunRefusesTheLayersVisionOnAnOlderBaseImage: the key's other home is the
// project layer, and the subject says so — that key is the operator's to remove
// and it breaks every repository of the project whose job image is older, while
// the repository's own file says nothing about it. The layer writes the key
// with nothing under it, so a gate that read the resolved slot or the layer's
// SetsDefault would launch a run that dies at bootstrap on a line the operator
// did write.

// TestVisionSinceIsTheReleaseTheDocsName holds visionSince to the readers that
// state its number: docs/release.md's Before-you-tag bullet and the
// descriptions of the schemas both new members live in — the vision slot in
// project-layer.schema.json (the repository's own file carries none from
// release B on: the key is the project's, D3237), and the two members' rows in
// settings.schema.json, V1's key and V2's price member. It is the
// planningSince test's shape, and it is what makes a release verify the number
// against the tag it cuts: every other reader moves with the constant and stays
// green at any number.

// TestValidateWarnsThatWorkspaceBeatNeedsEveryJobImage: the file is valid —
// the skew is the installation's, not the file's — so fugaro validate warns
// rather than refusing, the shape stopFractionImageWarnings has, and names
// both ways to move an image (the installation's base, and a workflow's own).
// The key written true counts: it is the line an older runner refuses,
// whatever it says.

// TestWorkspaceBeatKeyGatedOnImage is workspaceBeatSince's launch gate for the
// keep-warm beat's switch: agent.workspace_beat is read by the config decoder
// and not by the runner's logic, so a release before this one decodes
// fugaro.yaml with KnownFields and the key alone — whatever it says, `true`
// included — fails the run at bootstrap, after the launch was paid for. The
// beat is an optimisation and not a behaviour the run depends on: the image's
// runner sends no keep-warm request either way, so the way out with no image
// to move is to remove the key, and the refusal says so.
//
// The judge is the workflow's build record, as every checkImageSince gate's
// is, and the boundary is the constant's own: one release below is refused,
// the constant and one above pass.

// configSkewWorkspaceBeat is configSkewHead with the keep-warm beat's switch
// written: the file the workspaceBeatSince launches above check out.
func configSkewWorkspaceBeat(value string) string {
	return strings.Replace(configSkewHead, "agent: { auth: api-key }", "agent: { auth: api-key, workspace_beat: "+value+" }", 1)
}

// TestWorkspaceBeatSinceHasAReleaseBullet: workspaceBeatSince names 0.27.0,
// which is not tagged, so docs/release.md's Before-you-tag list is what holds
// the constant to the release actually cut — the job every other *Since
// constant's bullet does. Nothing else ties the number the gate accepts to the
// release whose config reader knows the key, and a release that landed it
// elsewhere would otherwise keep refusing images that read it.

// TestWorkspaceBeatSinceIsTheReleaseTheDocsName: the key's own documentation
// names the release the gate holds the job image to — the schema's sentence,
// which a reader of fugaro.yaml and of the layer sees, and internal/config's
// for the layer's field. A reader told to upgrade for a release that does not
// read the key moves an image for nothing, and one told nothing meets the
// bootstrap failure the gate exists to prevent.

// TestIdentitySinceRefusesAnOlderImage is identitySince's launch gate and LM8's
// red step: a launch that holds a ticket for its run's identity is not put on a
// job image whose runner cannot claim it. From the release that claims on, the
// launcher signs nothing and writes no sealed object (R7, LM6), so such an
// execution carries the ticket and nothing else; a runner older than that
// release looks for the sealed token under tokens/ where its launcher no longer
// writes one, finds nothing, and stops at bootstrap with no identity at all —
// with the launch already paid for.
//
// The judge is the one every *Since gate uses (checkImageSince, and its
// checkout: clone twin checkCloneImageSince for a workflow with no build record
// of its own), and the rows are the boundary itself: the release below the
// constant is refused, the constant's own release and the one above it are
// admitted. The refusal names the move that fixes it — the image refresh
// `fugaro update` performs — and it carries no alt, because the ticket is the
// whole of what a run's identity travels on and an older image cannot be given
// one another way.

// TestIdentitySinceHasAReleaseBullet: identitySince names 0.29.0, and no test
// can derive that number from the tree — the plan it belongs to names no
// release, and the release it is for is two minors past the one this tree
// makes — so docs/release.md's Before-you-tag list is the only thing holding
// the value to the tag actually cut. Its own refusal test is not that check:
// TestIdentitySinceRefusesAnOlderImage shifts every row off the constant itself
// (shiftRelease), so a value that named the wrong release stays green there.
//
// The pinned phrases are the bullet's account of the number: the ticket's
// variable, the call site that keeps a bridge launch out of the gate, the
// release the plan cannot ship before, the two values it is not, and the
// "refuses too late" failure a value below the claiming release buys.

// TestLaunchRefusesImageBelowNameFetch is IS2's own gate, read from the
// launch: a repository whose workflow secrets the flip has taken the mounts of
// is not launched onto a job image whose runner knows the fetch but asks the
// version-1 way — by variable, for the container a per-repository record maps
// it to — because that container is the project copy IS6 stops deriving and
// IS13 retires and deletes (D3324, D3325), so such a runner reaches bootstrap
// with nothing to read for a declared secret and the launch is already paid
// for (D143).
//
// The judge is the family's own (checkImageSince, through vaultNameGate) and
// the rows are its conditions one at a time, with the image boundary at the
// centre: an image AT the fetch's own release — vaultSince, which vaultGate
// admits, and which is the oldest runner that fetches at all — is refused
// here, and the by-name release vaultNameSince is admitted, as is one after
// it (the comparison is a floor, not an equality).
//
// There is no row on the current release, and that is the fact this test
// exists to hold: this tree's node version answers 0.26.0, which is exactly
// the fetch's release, so the image a repository has built today is refused
// until fugaro update rebuilds it at the release that carries the by-name
// fetch — the sibling test's admitted bottom row is a refused one here.
//
// The admitted rows end where they do for that same reason: an image at
// vaultNameSince is newer than every node this reader reads, so the launch
// reaches the backend.

// TestVaultNameGateLeavesAReviewLaunchAlone: a review launch is not judged by
// IS2's gate either, for vaultGate's reason — a review run does not run on the
// repository's own job at all but on the review-only variant, whose container
// mounts nothing and is told the service's address by its own deployment (O1).
// The pair is the same call twice with the mode moved, so the two gates'
// conditions cannot come apart.

// TestVaultNameSinceHasAReleaseBullet: vaultNameSince names the release whose
// runner asks the credentials service for a workflow secret BY NAME — version
// 2 of the route, answered from the project record out of the fugaro_p_<name>
// grammar (IS2, C1) — and it is one release after vaultSince because a runner
// at that first release fetches the version-1 way. The number is pinned to
// S2 and S3 shipping in one release, which is a fact no code in this tree
// holds, so docs/release.md's Before-you-tag list is what keeps it on the
// release actually cut: a value below it admits a launch whose runner asks for
// a container nobody holds, and one above it refuses an image that works.
//
// The pinned phrases are that account: the version of the route by name, the
// container the version-1 way names, the one-release pair the plan ships, and
// the "refuses too late" failure a value below the release buys.

// TestLaunchNeedsNoImageAgeGate is CV3's red step: with the runner upgrading
// itself to the task's stamp before it reads anything (VS5, D3446), no launch
// refuses a task because the job image's release is older than a key it
// carries. The launch below writes the oldest release an image can name and a
// task carrying several keys a runner of that release would refuse at
// bootstrap (a title, and a fugaro.yaml with a rigor: block), and it must
// launch.
func TestLaunchNeedsNoImageAgeGate(t *testing.T) {
	f := newCloudFixture(t)
	configSkewCheckout(t, f, configSkewHead+"rigor: { default: hotfix }\n"+configSkewWorkflow)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:0.4.0")
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "--title", "a titled task", "A task"); err != nil {
		t.Fatalf("a job image older than a key its task carries must no longer gate the launch: %v", err)
	}
}
