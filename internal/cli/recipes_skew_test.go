package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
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
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// imageGateRemedy is the move every image-gate refusal names: fugaro update's
// images stage is the one way a job image moves onto a newer base, now that
// the repository-level image commands are disabled (IS2).
const imageGateRemedy = "Run fugaro update in its checkout"

func TestCheckRecipeImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "mine", Source: "repo"}}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		if baseRef == "-" {
			// The harness's fixture gives the job image a build record (AB4,
			// F7: every launch of an installation with a database mints and is
			// judged for it by the seal's image gate), and this case is the one
			// with none.
			if err := removeBuildRecord(f); err != nil {
				t.Fatal(err)
			}
		} else {
			writeBuildRecord(t, f, appSlug, "web", baseRef)
		}
		err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &warn)
		return warn.String(), err
	}
	for _, tc := range []struct{ baseRef, wantErr, wantWarn string }{
		{"-", "has no build record", ""},
		{"", "does not say which base image", ""},
		{"ghcr.io/dimipaun/fugaro-base:0.4.1", "built from base image ghcr.io/dimipaun/fugaro-base:0.4.1, release 0.4.1", ""},
		{"ghcr.io/dimipaun/fugaro-base:0.5.0", "", ""},
		{"ghcr.io/dimipaun/fugaro-base:0.10.0", "", ""},
		{"ghcr.io/dimipaun/fugaro-base:0.4.10", "release 0.4.10", ""},
		{"us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:0.6.2@sha256:" + strings.Repeat("a", 64), "", ""},
		{"us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c", "", "not a release base image"},
	} {
		warn, err := check(tc.baseRef)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%q: %v", tc.baseRef, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || ExitCode(err) != ExitUserError):
			t.Errorf("%q: err = %v, want %q", tc.baseRef, err, tc.wantErr)
		case !strings.Contains(warn, tc.wantWarn):
			t.Errorf("%q: warning %q, want %q", tc.baseRef, warn, tc.wantWarn)
		}
		if tc.wantErr != "" && err != nil {
			for _, want := range []string{"recipe mine needs a job image whose runner knows recipes (fugaro 0.5.0 or later)",
				imageGateRemedy + ", in your own terminal window (never in a coding agent's session", "this release's base base image", "--recipe default"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%q: %v lacks %q", tc.baseRef, err, want)
				}
			}
		}
	}
	// No recipe in the task, but the checkout sets agent.recipe.
	spec.Recipe = nil
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.4.1")
	err := checkRecipeImage(context.Background(), env, appSlug, spec, "", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "fugaro.yaml's agent.recipe needs a job image") || strings.Contains(err.Error(), "--recipe default") ||
		!strings.Contains(err.Error(), "its images stage verifies this release's base image, pins it by digest through the installation's remote repository and rebuilds") {
		t.Fatalf("agent.recipe: %v", err)
	}
}

// TestImageGateRefusalCarriesTheCauseMarker: the refusal an image gate writes is
// what a person's log holds when a launch is turned away over a job image older
// than the Fugaro its job would run, and `fugaro troubleshoot` answers that class
// from the log alone by matching a marker inside that sentence
// (causeMarkerJobImage, troubleshootCauses). A refusal that stopped carrying it
// would leave that failure — the owner's own, reported 2026-11-15 — unanswered
// again, and the launch here is the smallest one that really is refused.
func TestImageGateRefusalCarriesTheCauseMarker(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "mine", Source: "repo"}}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.4.1")
	err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &bytes.Buffer{})
	if err == nil {
		t.Fatal("an image older than the recipe gate needs was accepted")
	}
	if !strings.Contains(err.Error(), causeMarkerJobImage) {
		t.Errorf("the refusal does not carry the marker troubleshoot reads for this class (%q): %v", causeMarkerJobImage, err)
	}
	if !strings.Contains(err.Error(), imageGateRemedy) {
		t.Errorf("the refusal no longer names the move the cause answers with: %v", err)
	}
}

// TestCheckRecipeImageDigestSince: a recipe holding the digest step needs a
// job image whose runner executes it, which is a release of its own
// (digestSince) and not the 0.7.0 one the recipe's use_when would otherwise
// choose. A release image older than it is refused with the ordinary
// "upgrade your base image" refusal; a base image that is not a release
// cannot be dated, so it only warns, and the runner refuses the recipe
// itself there (right after resolveRecipe, before any stage).
func TestCheckRecipeImageDigestSince(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	text, ok := recipe.CatalogText("run-digest")
	if !ok {
		t.Fatal("no catalog recipe run-digest")
	}
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "run-digest", Source: string(recipe.SourceCatalog), YAML: string(text)}}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &warn)
		return warn.String(), err
	}
	// The newest release tagged when the step was added: it knows every
	// 0.7.0 construct the recipe uses and still has no runner that executes
	// the digest step.
	warn, err := check("ghcr.io/dimipaun/fugaro-base:0.12.0")
	if err == nil || !strings.Contains(err.Error(), "recipe run-digest needs a job image whose runner knows recipes (fugaro 0.13.0 or later)") || ExitCode(err) != ExitUserError {
		t.Fatalf("0.12.0: warn = %q, err = %v", warn, err)
	}
	if warn != "" {
		t.Errorf("0.12.0: warning %q, want none", warn)
	}
	warn, err = check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// A repository-sourced recipe carries its name alone, so its text is not
	// in the task to judge: what says the run executes the digest step is the
	// manifest the task carries, and it is judged at the same constant. The
	// gate is the field's, so the same recipe with no manifest is judged by
	// recipesSince instead (a repository with no runs to read writes none),
	// and the older runner refuses the recipe at bootstrap there: it knows the
	// step kind and does not execute it.
	spec.Recipe = &task.Recipe{Name: "report", Source: string(recipe.SourceRepo)}
	spec.DigestRuns = []string{"20261026-090000-1234"}
	warn, err = check("ghcr.io/dimipaun/fugaro-base:0.12.0")
	if err == nil || !strings.Contains(err.Error(), "recipe report needs a job image whose runner knows recipes (fugaro 0.13.0 or later)") || ExitCode(err) != ExitUserError {
		t.Fatalf("repo recipe with a manifest: warn = %q, err = %v", warn, err)
	}
	spec.DigestRuns = nil
	if _, err := check("ghcr.io/dimipaun/fugaro-base:0.12.0"); err != nil {
		t.Fatalf("repo recipe with no manifest: %v", err)
	}
}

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
func TestCheckRecipeImageLevelRolesSince(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	older := shiftRelease(t, levelRolesSince, -1)
	const branched = "version: 1\nname: tiered\nby_level:\n  pro:\n    roles: { reviewer: coder }\nsteps:\n  - review: {}\n"
	for _, tc := range []struct {
		name, yaml, baseRef, wantErr string
	}{
		{"an older image", branched, older, "recipe tiered needs a job image whose runner knows recipes (fugaro " + levelRolesSince + " or later)"},
		{"an empty block", "version: 1\nname: tiered\nby_level: {}\nsteps:\n  - review: {}\n", older, "fugaro " + levelRolesSince + " or later"},
		{"the release itself", branched, levelRolesSince, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
				Recipe: &task.Recipe{Name: "tiered", Source: string(recipe.SourceCatalog), YAML: tc.yaml}}
			var warn bytes.Buffer
			writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+tc.baseRef)
			err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &warn)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("warn = %q, err = %v", warn.String(), err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || ExitCode(err) != ExitUserError):
				t.Fatalf("warn = %q, err = %v, want %q", warn.String(), err, tc.wantErr)
			}
		})
	}
	// A recipe with no by_level: key keeps the gate its constructs always
	// had: an image that predates the key must not be refused for a recipe
	// that does not write it.
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "plain", Source: string(recipe.SourceCatalog),
			YAML: "version: 1\nname: plain\nroles: { reviewer: coder }\nsteps:\n  - review: {}\n"}}
	tagged := shiftRelease(t, levelRolesSince, -1)
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+tagged)
	if err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("a recipe with no by_level: key was judged by its gate: %v", err)
	}
}

// TestLevelRolesSinceHasAReleaseBullet: levelRolesSince names 0.27.0, the
// release this work is slotted for, which is not tagged yet (docs/release.md
// has the same note on rigorSpellingSince's and reviewSpecSince's bullets).
// It is docs/release.md's Before-you-tag list that verifies the constant
// against the tag actually cut, so the bullet is what makes the number a
// promise a release keeps, and this test is what keeps the bullet there.
func TestLevelRolesSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `levelRolesSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no levelRolesSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+levelRolesSince+"\"`") {
		t.Errorf("docs/release.md's levelRolesSince bullet does not carry the constant's release (%q)", levelRolesSince)
	}
	for _, want := range []string{"by_level", "not tagged yet", "checkRecipeImage", "checkCloneRecipeImage", "recipeSinceFor", "recipe.UsesLevelRoles"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's levelRolesSince bullet does not say %q", want)
		}
	}
}

// TestCheckCloneRecipeImageDigestSince is TestCheckRecipeImageDigestSince for
// a checkout: clone workflow, where there is no derived image and so no build
// record: the same digest step raises checkCloneImageSince's threshold on
// base_images.base itself, so a release image older than digestSince is
// refused, while a base image that is not a release only warns (a runner
// old enough to lack the step refuses the recipe there).
func TestCheckCloneRecipeImageDigestSince(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	text, ok := recipe.CatalogText("run-digest")
	if !ok {
		t.Fatal("no catalog recipe run-digest")
	}
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "run-digest", Source: string(recipe.SourceCatalog), YAML: string(text)}}
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.12.0"}
	var warn bytes.Buffer
	err := checkCloneRecipeImage(context.Background(), &lc, spec, &warn)
	if err == nil || !strings.Contains(err.Error(), "recipe run-digest needs a job image whose runner knows recipes (fugaro 0.13.0 or later)") ||
		!strings.Contains(err.Error(), "release 0.12.0") || ExitCode(err) != ExitUserError {
		t.Fatalf("0.12.0: warn = %q, err = %v", warn.String(), err)
	}
	if warn.Len() != 0 {
		t.Errorf("0.12.0: warning %q, want none", warn.String())
	}
	lc.BaseImages["base"] = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c"
	warn.Reset()
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &warn); err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn.String(), "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn.String())
	}
	// The same arm as TestCheckRecipeImageDigestSince's: a repository recipe
	// whose task carries the manifest is judged at digestSince by the
	// manifest, and by recipesSince when it carries none.
	spec.Recipe = &task.Recipe{Name: "report", Source: string(recipe.SourceRepo)}
	spec.DigestRuns = []string{"20261026-090000-1234"}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.12.0"
	warn.Reset()
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &warn); err == nil || !strings.Contains(err.Error(), "fugaro 0.13.0 or later") {
		t.Fatalf("repo recipe with a manifest: warn = %q, err = %v", warn.String(), err)
	}
	spec.DigestRuns = nil
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &warn); err != nil {
		t.Fatalf("repo recipe with no manifest: %v", err)
	}
}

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
func TestRecipesSkewRefusesAdversarialOnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	const text = "version: 1\nname: mine\nsteps:\n  - first_line: {}\n  - review: { bounce: first_line }\n  - adversarial: { max_rounds: 2, bounce: first_line }\n"
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "mine", Source: string(recipe.SourceProject), YAML: text}}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &warn)
		return warn.String(), err
	}
	// The newest release that knows the digest step, and still has no
	// adversarial one: the gate is 0.16.0, not 0.13.0.
	for _, baseRef := range []string{"ghcr.io/dimipaun/fugaro-base:0.13.0", "ghcr.io/dimipaun/fugaro-base:0.14.0", "ghcr.io/dimipaun/fugaro-base:0.15.0"} {
		warn, err := check(baseRef)
		if err == nil || !strings.Contains(err.Error(), "recipe mine needs a job image whose runner knows recipes (fugaro 0.16.0 or later)") || ExitCode(err) != ExitUserError {
			t.Fatalf("%s: warn = %q, err = %v", baseRef, warn, err)
		}
		if warn != "" {
			t.Errorf("%s: warning %q, want none", baseRef, warn)
		}
	}
	warn, err := check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// The same recipe on a checkout: clone workflow, whose job has no derived
	// image and so no build record: the gate raises checkCloneImageSince's
	// threshold on base_images.base itself.
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.14.0"}
	var cloneWarn bytes.Buffer
	err = checkCloneRecipeImage(context.Background(), &lc, spec, &cloneWarn)
	if err == nil || !strings.Contains(err.Error(), "recipe mine needs a job image whose runner knows recipes (fugaro 0.16.0 or later)") ||
		!strings.Contains(err.Error(), "release 0.14.0") || ExitCode(err) != ExitUserError {
		t.Fatalf("clone 0.14.0: warn = %q, err = %v", cloneWarn.String(), err)
	}
	lc.BaseImages["base"] = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c"
	cloneWarn.Reset()
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &cloneWarn); err != nil {
		t.Fatalf("clone dev base: %v", err)
	}
	if !strings.Contains(cloneWarn.String(), "not a release base image") {
		t.Errorf("clone dev base: warning %q, want the not-a-release note", cloneWarn.String())
	}
	// A recipe without the step is not raised to adversarialSince: the
	// constructs it does carry decide, as before.
	spec.Recipe.YAML = "version: 1\nname: mine\nsteps:\n  - first_line: {}\n  - review: { bounce: first_line }\n"
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.13.0")
	if err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("no adversarial step: %v", err)
	}
}

// TestRecipesSkewRefusesRepositoryAdversarialOnOldImage: a repository recipe
// carries its name alone in the task — the runner reads the file at the ref —
// so what the launcher judges is its own read of that file, and the
// adversarial step it carries is judged like an embedded one
// (repoRecipeForGate, recipeSinceFor). Judged by the name alone the launch
// would pass at 0.13.0 and the run would die at bootstrap, which is what this
// closes; a repository recipe without the step keeps the release its own
// constructs need.
func TestRecipesSkewRefusesRepositoryAdversarialOnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	recipeCheckout(t, f, "", map[string]string{
		".fugaro/recipes/mine.yaml":  "version: 1\nname: mine\nsteps:\n  - first_line: {}\n  - review: {}\n  - adversarial: {}\n",
		".fugaro/recipes/plain.yaml": "version: 1\nname: plain\nsteps:\n  - first_line: {}\n  - review: { bounce: first_line }\n",
	})
	other := mustSlug("github", "acme/other")
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/other", Ref: "main", Workflow: "svc", Task: "x",
		Recipe: &task.Recipe{Name: "mine", Source: string(recipe.SourceRepo)}}
	writeBuildRecord(t, f, other, "svc", "ghcr.io/dimipaun/fugaro-base:0.14.0")
	var warn bytes.Buffer
	err := checkRecipeImage(context.Background(), env, other, spec, "base", &warn)
	if err == nil || !strings.Contains(err.Error(), "recipe mine needs a job image whose runner knows recipes (fugaro 0.16.0 or later)") || ExitCode(err) != ExitUserError {
		t.Fatalf("warn = %q, err = %v", warn.String(), err)
	}
	if warn.Len() > 0 {
		t.Errorf("warning %q, want none on a release base image", warn.String())
	}
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.14.0"}
	var cloneWarn bytes.Buffer
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &cloneWarn); err == nil || !strings.Contains(err.Error(), "fugaro 0.16.0 or later") {
		t.Fatalf("clone: warn = %q, err = %v", cloneWarn.String(), err)
	}
	// The control: a repository recipe that carries no adversarial step is
	// judged by the constructs it does carry, and 0.13.0 knows those.
	spec.Recipe.Name = "plain"
	writeBuildRecord(t, f, other, "svc", "ghcr.io/dimipaun/fugaro-base:0.13.0")
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("a repository recipe with no adversarial step: %v", err)
	}
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &bytes.Buffer{}); err != nil {
		t.Fatalf("a repository recipe with no adversarial step, clone: %v", err)
	}
}

// TestRecipesSkewRefusesReviewLevelsOnOldImage: a launch that asks for review
// levels needs a job image whose runner acts on them (L1.2, reviewLevelsSince,
// 0.16.0). 0.15.0 decodes the task's review_levels and agent.levels and acts
// on neither, so a launch it accepted would run with the block dropped in
// silence — no `none`, no level's own model or effort — and the run would be
// the very one the launcher asked not to have. A base image that is not a
// release cannot be dated, so it only warns, and an image at the release or
// later is not gated at all.
func TestRecipesSkewRefusesReviewLevelsOnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		ReviewLevels: &config.ReviewLevels{L2: &config.LevelSetting{Off: true}}}
	ask := reviewLevelsAsk(config.Levels{}, spec.ReviewLevels, nil, nil, false)
	if want := "the task's review_levels (l2.none)"; ask != want {
		t.Fatalf("ask = %q, want %q", ask, want)
	}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkReviewLevelsImage(context.Background(), env, appSlug, spec, "base", ask, &warn)
		return warn.String(), err
	}
	// 0.15.0 is the release the field and the keys shipped in, and still
	// drops every one of them: the gate is 0.16.0, the release L4.2 acts on
	// levels in.
	for _, baseRef := range []string{"ghcr.io/dimipaun/fugaro-base:0.14.0", "ghcr.io/dimipaun/fugaro-base:0.15.0"} {
		warn, err := check(baseRef)
		if err == nil || !strings.Contains(err.Error(), "needs a job image whose runner knows the review levels (review_levels, agent.levels) (fugaro 0.16.0 or later)") || ExitCode(err) != ExitUserError {
			t.Fatalf("%s: warn = %q, err = %v", baseRef, warn, err)
		}
		if warn != "" {
			t.Errorf("%s: warning %q, want none", baseRef, warn)
		}
	}
	if warn, err := check("ghcr.io/dimipaun/fugaro-base:0.16.0"); err != nil {
		t.Fatalf("0.16.0: warn = %q, err = %v", warn, err)
	}
	warn, err := check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// The same launch on a checkout: clone workflow, whose job has no derived
	// image and so no build record: the gate raises checkCloneImageSince's
	// threshold on base_images.base itself.
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.15.0"}
	var cloneWarn bytes.Buffer
	err = checkCloneReviewLevelsImage(&lc, spec, ask, &cloneWarn)
	if err == nil || !strings.Contains(err.Error(), "fugaro 0.16.0 or later") || !strings.Contains(err.Error(), "release 0.15.0") || ExitCode(err) != ExitUserError {
		t.Fatalf("clone 0.15.0: warn = %q, err = %v", cloneWarn.String(), err)
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.16.0"
	if err := checkCloneReviewLevelsImage(&lc, spec, ask, &bytes.Buffer{}); err != nil {
		t.Fatalf("clone 0.16.0: %v", err)
	}
	// A launch that asks for no levels at all is never gated, whatever its
	// image is: an empty block says nothing about any level
	// (config.writesLevel), and neither does a task with no block.
	if ask := reviewLevelsAsk(config.Levels{}, &config.ReviewLevels{L2: &config.LevelSetting{}}, nil, nil, false); ask != "" {
		t.Errorf("an empty block asked %q, want nothing", ask)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.15.0")
	if err := checkReviewLevelsImage(context.Background(), env, appSlug, spec, "base", "", &bytes.Buffer{}); err != nil {
		t.Fatalf("a launch that asks nothing: %v", err)
	}
	// The configuration's own block asks too: agent.levels is a key only a
	// runner that acts on levels reads, and 0.15.0 accepts the file and
	// ignores what it says.
	cfg := &config.Config{}
	cfg.Agent.Levels.L1 = &config.LevelSetting{Model: "deepseek/deepseek-v4-pro"}
	if ask := reviewLevelsAsk(config.Levels{}, nil, cfg, nil, false); ask != "fugaro.yaml's agent.levels (l1.model)" {
		t.Errorf("agent.levels.l1.model asked %q", ask)
	}
	// The owner's floor is the third: it is read from the owner-only policy
	// node (D722, G1) by a runner at reviewLevelsSince or later alone.
	if ask := reviewLevelsAsk(config.Levels{}, nil, nil, []policy.Level{policy.LevelL2}, false); ask != "the owner's review-level floor" {
		t.Errorf("the owner's floor asked %q", ask)
	}
}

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
func TestRecipesSkewRefusesSlotOnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	const championRun = "20261028-090000-1a2b"
	challenger := func(slot task.ABSlot) *task.AB {
		return &task.AB{PairID: "20261029-120000-abcd", Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
			Challenger: "invented-challenger-1", ChallengerSource: task.ABChallengerOwner,
			Slot: slot, ChampionRun: championRun}
	}
	coder := challenger(task.ABSlotCoder)
	coder.ChampionRun = ""
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "x", AB: challenger(task.ABSlotL2)}
	if ask := slotAsk(spec); ask != "the task's ab.slot (l2)" {
		t.Fatalf("ask = %q, want the slot the launcher wrote", ask)
	}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkSlotImage(context.Background(), env, appSlug, spec, "base", slotAsk(spec), &warn)
		return warn.String(), err
	}
	old := shiftRelease(t, slotSince, -1)
	warn, err := check("ghcr.io/dimipaun/fugaro-base:" + old)
	if err == nil || !strings.Contains(err.Error(), "needs a job image whose runner knows the A/B pair's slot (ab.slot, ab.champion_run) (fugaro "+slotSince+" or later)") || ExitCode(err) != ExitUserError {
		t.Fatalf("%s: warn = %q, err = %v", old, warn, err)
	}
	if warn != "" {
		t.Errorf("%s: warning %q, want none", old, warn)
	}
	if warn, err := check("ghcr.io/dimipaun/fugaro-base:" + slotSince); err != nil {
		t.Fatalf("%s: warn = %q, err = %v", slotSince, warn, err)
	}
	warn, err = check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// The same launch on a checkout: clone workflow, whose job has no derived
	// image and so no build record, and the gate raises checkCloneImageSince's
	// threshold on base_images.base itself.
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:" + old}
	var cloneWarn bytes.Buffer
	err = checkCloneSlotImage(&lc, spec, slotAsk(spec), &cloneWarn)
	if err == nil || !strings.Contains(err.Error(), "fugaro "+slotSince+" or later") || !strings.Contains(err.Error(), "release "+old) || ExitCode(err) != ExitUserError {
		t.Fatalf("clone %s: warn = %q, err = %v", old, cloneWarn.String(), err)
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:" + slotSince
	if err := checkCloneSlotImage(&lc, spec, slotAsk(spec), &bytes.Buffer{}); err != nil {
		t.Fatalf("clone %s: %v", slotSince, err)
	}
	// The pairs that ask nothing: a task with no block at all, one whose block
	// names no slot (the coder pair A3.3 samples, whose challenger is the
	// second full run A2.1 already honours), and one spelling coder out — the
	// last is gated, because the gate judges the key's presence and not which
	// slot it names.
	quiet := *spec
	quiet.AB = nil
	if ask := slotAsk(&quiet); ask != "" {
		t.Errorf("a task with no pair block asked %q, want nothing", ask)
	}
	quiet.AB = &task.AB{PairID: "20261029-120000-abcd", Arm: task.ABArmChampion}
	if ask := slotAsk(&quiet); ask != "" {
		t.Errorf("a pair naming no slot asked %q, want nothing", ask)
	}
	quiet.AB = coder
	if ask := slotAsk(&quiet); ask != "the task's ab.slot (coder)" {
		t.Errorf("a coder pair spelled out asked %q, want the slot", ask)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+old)
	if err := checkSlotImage(context.Background(), env, appSlug, &quiet, "base", "", &bytes.Buffer{}); err != nil {
		t.Fatalf("a launch that asks nothing: %v", err)
	}
	// The gate answers for the task alone: the workflow's own ask for a
	// reviewer arm is a key of the file the job decodes rather than a field of
	// the task, and it has its own constant and its own test
	// (workflowABSince, TestRecipesSkewRefusesWorkflowABOnOldImage).
}

// TestSlotSinceHasAReleaseBullet: slotSince names 0.26.0, the untagged release
// this work ships in — not the tagged release the field itself ships in — so
// docs/release.md's Before-you-tag list is what holds the constant to the
// release actually cut, the job every other *Since constant's bullet does.
// Nothing else ties the number the gate accepts to the release whose runner
// replays a reviewer pair's champion patch, and a release that landed the
// replay elsewhere would otherwise keep refusing images that have it.
func TestSlotSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `slotSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no slotSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+slotSince+"\"`") {
		t.Errorf("docs/release.md's slotSince bullet does not carry the constant's release (%q)", slotSince)
	}
	for _, want := range []string{"ab.slot", "not tagged yet", "checkSlotImage", "checkCloneSlotImage", "slotAsk", "0.25.0"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's slotSince bullet does not say %q", want)
		}
	}
	// The constant names the replay's release, not the field's: a bullet that
	// promised the field alone would have a release verify against an image
	// that decodes the slot and then runs the whole loop on the challenger.
	if !strings.Contains(bullet, "B1.2") || !strings.Contains(bullet, "replay") {
		t.Errorf("docs/release.md's slotSince bullet does not name the replay half the release must carry")
	}
}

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
func TestAnEvaluateLaunchGatesOnTheImageThatKnowsMode(t *testing.T) {
	t.Run("a job image older than the mode", func(t *testing.T) {
		f := newCloudFixture(t)
		projectRecipesFixture(t, f, map[string]string{"judge-pairs": evaluateFixtureRecipe})
		writeBuildRecord(t, f, appSlug, "web", release070)
		wantRefused(t, f, "needs a job image whose runner knows mode: evaluate (fugaro "+evaluateSince+" or later)",
			"run", "--repo", "acme/app", "--recipe", "judge-pairs", "Judge the pairs the manifest names")
	})
	t.Run("a job image at the release", func(t *testing.T) {
		f := newCloudFixture(t)
		projectRecipesFixture(t, f, map[string]string{"judge-pairs": evaluateFixtureRecipe})
		writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+evaluateSince)
		if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261111-100000-abcd", "--recipe", "judge-pairs", "Judge the pairs the manifest names"); err != nil {
			t.Fatal(err)
		}
		if got := readSpec(t, f, "20261111-100000-abcd").Mode; got != recipe.ModeEvaluate {
			t.Fatalf("task mode = %q, want %q", got, recipe.ModeEvaluate)
		}
	})
}

// TestEvaluateSinceHasAReleaseBullet: evaluateSince names 0.24.0, which is not
// tagged, so docs/release.md's Before-you-tag list is what holds the constant
// to the release actually cut — the job every other *Since constant's bullet
// does. Nothing else ties the number the gate accepts to the release whose
// runner reads a task's mode: evaluate, and a release that landed the mode
// elsewhere would otherwise keep refusing images that run it.
func TestEvaluateSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `evaluateSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no evaluateSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+evaluateSince+"\"`") {
		t.Errorf("docs/release.md's evaluateSince bullet does not carry the constant's release (%q)", evaluateSince)
	}
	for _, want := range []string{"not tagged yet", "mode: evaluate", "task validation", "recipesSince"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's evaluateSince bullet does not say %q", want)
		}
	}
	// The constant names the release whose runner reads the mode, and the bullet
	// has to say so: a bullet that promised the recipe alone would have a
	// release verify against an image that parses the mode and refuses the task
	// carrying it.
	if !strings.Contains(bullet, "task") || !strings.Contains(bullet, "A5.2") {
		t.Errorf("docs/release.md's evaluateSince bullet does not name the runner half the release must carry")
	}
}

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
func TestRecipesSkewRefusesReviewJobOnAnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "x", Mode: recipe.ModeReview}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkReviewJobImage(context.Background(), env, appSlug, spec, "base", &warn)
		return warn.String(), err
	}
	for _, baseRef := range []string{"ghcr.io/dimipaun/fugaro-base:0.15.0", "ghcr.io/dimipaun/fugaro-base:0.18.9", "ghcr.io/dimipaun/fugaro-base:0.19.0"} {
		warn, err := check(baseRef)
		if err == nil || ExitCode(err) != ExitUserError ||
			!strings.Contains(err.Error(), "a review launch needs a job image whose runner knows "+reviewJobKnows+" (fugaro 0.20.0 or later)") {
			t.Fatalf("%s: warn = %q, err = %v", baseRef, warn, err)
		}
		if !strings.Contains(err.Error(), "fugaro update") {
			t.Errorf("%s: the refusal does not name the update that fixes it: %v", baseRef, err)
		}
		if warn != "" {
			t.Errorf("%s: warning %q, want none", baseRef, warn)
		}
	}
	if warn, err := check("ghcr.io/dimipaun/fugaro-base:0.20.0"); err != nil {
		t.Fatalf("0.20.0: warn = %q, err = %v", warn, err)
	}
	warn, err := check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// The same launch on a checkout: clone workflow, whose job has no derived
	// image and so no build record: the gate raises checkCloneImageSince's
	// threshold on base_images.base itself.
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.18.0"}
	var cloneWarn bytes.Buffer
	err = checkCloneReviewJobImage(&lc, spec, &cloneWarn)
	if err == nil || ExitCode(err) != ExitUserError ||
		!strings.Contains(err.Error(), "a review launch needs a job image whose runner knows "+reviewJobKnows+" (fugaro 0.20.0 or later)") ||
		!strings.Contains(err.Error(), "release 0.18.0") {
		t.Fatalf("clone 0.18.0: warn = %q, err = %v", cloneWarn.String(), err)
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.19.0"
	if err := checkCloneReviewJobImage(&lc, spec, &bytes.Buffer{}); err == nil {
		t.Fatalf("clone 0.19.0: the checkout's own base image was admitted, and 0.19.0's runner has no model path for a review container")
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.20.0"
	if err := checkCloneReviewJobImage(&lc, spec, &bytes.Buffer{}); err != nil {
		t.Fatalf("clone 0.20.0: %v", err)
	}
}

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
func TestDiagnoseSinceNamesARelease(t *testing.T) {
	if rel, ok := releaseOf("ghcr.io/dimipaun/fugaro-base:" + diagnoseSince); !ok || rel != diagnoseSince {
		t.Fatalf("diagnoseSince = %q is not the X.Y.Z release a build record's base_ref carries", diagnoseSince)
	}
	want := "first release whose runner executes the step is " + diagnoseSince
	if doc := readDoc(t, "docs/recipes.md"); !strings.Contains(doc, want) {
		t.Errorf("docs/recipes.md's diagnose bullet does not say %q: the guide is where a person reads which release the step needs", want)
	}
}

// TestDiagnoseRefusalNamesUpdate: the refusal a cloud diagnosis meets is the
// whole of what a person standing in front of a broken machine acts on, so it
// carries the family's three facts (docs/recipes.md): the release whose runner
// first executes the step, the job image it judged and the release that image
// was built from, and the one command that moves it — run at a terminal,
// never in a coding agent's session.
func TestDiagnoseRefusalNamesUpdate(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261117-100000-dg01", Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "diagnose a failed run", Mode: recipe.ModeArtifact, ReviewClass: true}
	below := shiftRelease(t, diagnoseSince, -1)
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkDiagnoseImage(context.Background(), env, appSlug, spec, "base", &warn)
		return warn.String(), err
	}
	for _, rel := range []string{"0.5.0", below} {
		warn, err := check("ghcr.io/dimipaun/fugaro-base:" + rel)
		if err == nil || ExitCode(err) != ExitUserError ||
			!strings.Contains(err.Error(), diagnoseSubject+" needs a job image whose runner knows "+diagnoseKnows+" (fugaro "+diagnoseSince+" or later)") {
			t.Fatalf("%s: warn = %q, err = %v", rel, warn, err)
		}
		for _, want := range []string{"fugaro update", "in your own terminal window", "release " + rel} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal does not name %q: %v", rel, want, err)
			}
		}
		if warn != "" {
			t.Errorf("%s: warning %q, want none", rel, warn)
		}
	}
	if warn, err := check("ghcr.io/dimipaun/fugaro-base:" + diagnoseSince); err != nil {
		t.Fatalf("%s: warn = %q, err = %v", diagnoseSince, warn, err)
	}
	warn, err := check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// The same diagnosis on a checkout: clone workflow, whose job has no
	// derived image and so no build record: the gate raises
	// checkCloneImageSince's threshold on base_images.base itself.
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:" + below}
	var cloneWarn bytes.Buffer
	err = checkCloneDiagnoseImage(&lc, spec, &cloneWarn)
	if err == nil || ExitCode(err) != ExitUserError ||
		!strings.Contains(err.Error(), diagnoseSubject+" needs a job image whose runner knows "+diagnoseKnows+" (fugaro "+diagnoseSince+" or later)") ||
		!strings.Contains(err.Error(), "release "+below) {
		t.Fatalf("clone %s: warn = %q, err = %v", below, cloneWarn.String(), err)
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:" + diagnoseSince
	if err := checkCloneDiagnoseImage(&lc, spec, &bytes.Buffer{}); err != nil {
		t.Fatalf("clone %s: %v", diagnoseSince, err)
	}
}

// launch resolves, not only the task field. At critical the mode's own row
// turns level 3 on with nothing in the task and nothing in fugaro.yaml
// (L2.2), and the run inserts a first-line step in a recipe that carries none
// (O7) — neither reaches the task as a field, and a 0.15.0 runner would run
// the loop without them, refusing no recipe over a step it never reaches.
func TestRecipesSkewRefusesResolvedL3OnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	cfg := &config.Config{}
	levels, _, err := config.ResolveLevels(config.LevelInputs{Config: cfg, Mode: rigor.Critical})
	if err != nil {
		t.Fatalf("resolving a critical run's levels: %v", err)
	}
	if !levels.L3.On {
		t.Fatal("critical resolved without level 3")
	}
	ask := reviewLevelsAsk(levels, spec.ReviewLevels, cfg, nil, false)
	if want := "review level 3 (its adversarial step)"; ask != want {
		t.Fatalf("ask = %q, want %q", ask, want)
	}
	// The task field alone would have missed it: this launch carries no
	// block, and the run's own mode is what asks for the level.
	if only := reviewLevelsAsk(config.Levels{}, spec.ReviewLevels, nil, nil, false); only != "" {
		t.Fatalf("the task field alone asked %q, want nothing", only)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.15.0")
	var warn bytes.Buffer
	err = checkReviewLevelsImage(context.Background(), env, appSlug, spec, "base", ask, &warn)
	if err == nil || !strings.Contains(err.Error(), "review level 3 (its adversarial step) needs a job image whose runner knows the review levels (review_levels, agent.levels) (fugaro 0.16.0 or later)") || ExitCode(err) != ExitUserError {
		t.Fatalf("0.15.0: warn = %q, err = %v", warn.String(), err)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.16.0")
	if err := checkReviewLevelsImage(context.Background(), env, appSlug, spec, "base", ask, &bytes.Buffer{}); err != nil {
		t.Fatalf("0.16.0: %v", err)
	}
	// A level the run inserts is the other thing no flag carries: a loop
	// recipe with no first-line step of its own, with the first-line review
	// on (O7, D723).
	rcp, ps := recipe.Parse([]byte("version: 1\nname: mine\nsteps:\n  - review: {}\n"))
	if len(ps) > 0 {
		t.Fatalf("parsing the recipe: %v", ps)
	}
	loop := &config.Config{}
	loop.Agent.FirstLineReview = "on"
	levels, _, err = config.ResolveLevels(config.LevelInputs{Config: loop, Mode: rigor.Startup, Recipe: rcp})
	if err != nil {
		t.Fatalf("resolving a startup run's levels: %v", err)
	}
	if !levels.L1.Inserted {
		t.Fatal("a recipe with no first-line step resolved without an inserted level 1")
	}
	if ask := reviewLevelsAsk(levels, nil, loop, nil, false); ask != "review level 1 (a first-line step the run inserts)" {
		t.Errorf("an inserted level 1 asked %q", ask)
	}
}

// TestRecipesSkewRefusesTheDefaultAtCriticalOnOldImage: the catalog's own
// `default` is the recipe a run gets when nothing names one, and since 0.16.0
// it writes the adversarial step itself — but what makes a launch of it need a
// runner at reviewLevelsSince is the level the mode's row turns on, which the
// task carries as no field at all. A 0.15.0 job image is refused before it
// accepts the launch, and the refusal names the three things the user acts on:
// the release the image was built from, the release the runner needs, and the
// one command that brings both the installation and this repository's images
// to it (fugaro update).
func TestRecipesSkewRefusesTheDefaultAtCriticalOnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	text, ok := recipe.CatalogText(recipe.DefaultName)
	if !ok {
		t.Fatalf("no catalog recipe %s", recipe.DefaultName)
	}
	def, ps := recipe.Parse(text)
	if len(ps) > 0 {
		t.Fatalf("parsing the catalog default: %v", ps)
	}
	cfg := &config.Config{}
	levels, _, err := config.ResolveLevels(config.LevelInputs{Config: cfg, Mode: rigor.Critical, Recipe: def, CatalogDefault: true})
	if err != nil {
		t.Fatalf("resolving a critical run of the default: %v", err)
	}
	if !levels.L3.On {
		t.Fatal("a critical run of the default resolved without level 3")
	}
	ask := reviewLevelsAsk(levels, spec.ReviewLevels, cfg, nil, false)
	if want := "review level 3 (its adversarial step)"; ask != want {
		t.Fatalf("ask = %q, want %q", ask, want)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.15.0")
	var warn bytes.Buffer
	err = checkReviewLevelsImage(context.Background(), env, appSlug, spec, "base", ask, &warn)
	if err == nil {
		t.Fatalf("a critical launch of the default on a 0.15.0 image was accepted: warn = %q", warn.String())
	}
	for _, want := range []string{"fugaro 0.16.0 or later", "release 0.15.0", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit code = %d, want a user error", ExitCode(err))
	}
	if warn.Len() > 0 {
		t.Errorf("warning %q, want none on a release base image", warn.String())
	}
	// The same launch on the image that has the runner: accepted, and the
	// clone workflow's gate — the same constant, judged on base_images.base —
	// carries the same remedy.
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.16.0")
	if err := checkReviewLevelsImage(context.Background(), env, appSlug, spec, "base", ask, &bytes.Buffer{}); err != nil {
		t.Fatalf("0.16.0: %v", err)
	}
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.15.0"}
	if err := checkCloneReviewLevelsImage(&lc, spec, ask, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "fugaro update") {
		t.Fatalf("clone 0.15.0: err = %v, want the same remedy", err)
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.16.0"
	if err := checkCloneReviewLevelsImage(&lc, spec, ask, &bytes.Buffer{}); err != nil {
		t.Fatalf("clone 0.16.0: %v", err)
	}
}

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

// TestRecipesSkewRefusesReviewLevelsOnACloneWorkflow: a checkout: clone
// workflow's job runs the installation's base image directly and has no build
// record of its own, so the gate's second call site — the clone branch of
// finishLaunch — judges base_images.base instead (checkCloneReviewLevelsImage,
// the clone half of checkImageSince). A launch that asks for levels is refused
// there too, naming the base image's release.
//
// Mutation (pass "" as the ask on the clone branch's call,
// `checkCloneReviewLevelsImage(env.lc, spec, "", warn)`): the 0.15.0 launch
// below succeeds, and the run drops the level it asked for.
func TestRecipesSkewRefusesReviewLevelsOnACloneWorkflow(t *testing.T) {
	launch := func(t *testing.T, base string) error {
		t.Helper()
		f := newCloudFixture(t)
		f.appendConfig(t, "base_images: {base: "+base+"}\n")
		checkoutWorkflows(t, "", "  web: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n")
		levels := filepath.Join(t.TempDir(), "levels.yaml")
		if err := os.WriteFile(levels, []byte("l3:\n  none: true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abcd", "--review-levels", levels, "Fix it.")
		return err
	}
	err := launch(t, "ghcr.io/dimipaun/fugaro-base:0.15.0")
	if err == nil || !strings.Contains(err.Error(), "the task's review_levels (l3.none)") ||
		!strings.Contains(err.Error(), "release 0.15.0") || ExitCode(err) != ExitUserError {
		t.Fatalf("0.15.0: err = %v, want the clone refusal naming the base image's release", err)
	}
	if err := launch(t, "ghcr.io/dimipaun/fugaro-base:0.16.0"); err != nil {
		t.Fatalf("0.16.0: %v", err)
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
func TestAdversarialSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `adversarialSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no adversarialSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+adversarialSince+"\"`") {
		t.Errorf("docs/release.md's adversarialSince bullet does not carry the constant's release (%q)", adversarialSince)
	}
	for _, want := range []string{"adversarial", "not tagged yet"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's adversarialSince bullet does not say %q", want)
		}
	}
}

// TestReviewLevelsSinceHasAReleaseBullet: reviewLevelsSince names 0.16.0, which
// is not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestAdversarialSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose runner acts on levels, and a
// release that landed them elsewhere would otherwise keep refusing images that
// can run them.
func TestReviewLevelsSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `reviewLevelsSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no reviewLevelsSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+reviewLevelsSince+"\"`") {
		t.Errorf("docs/release.md's reviewLevelsSince bullet does not carry the constant's release (%q)", reviewLevelsSince)
	}
	for _, want := range []string{"review_levels", "not tagged yet"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's reviewLevelsSince bullet does not say %q", want)
		}
	}
}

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
func TestReviewJobSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `reviewJobSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no reviewJobSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+reviewJobSince+"\"`") {
		t.Errorf("docs/release.md's reviewJobSince bullet does not carry the constant's release (%q): the checklist would verify a release the gate does not judge with", reviewJobSince)
	}
	for _, want := range []string{"0.19.0", "0.20.0", "model path"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's reviewJobSince bullet does not say %q: the bullet is what tells a release why this value and not the release that first deployed the variant", want)
		}
	}
}

// TestReviewAdmissionSinceHasAReleaseBullet holds the review launch's second
// half to the same reader its sibling has: the checklist is where a release
// verifies the constant, and this one is the release whose credentials service
// admits the class — not the release whose runner can serve the launch, which
// is reviewJobSince's and a different thing.
func TestReviewAdmissionSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `reviewAdmissionSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no reviewAdmissionSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+reviewAdmissionSince+"\"`") {
		t.Errorf("docs/release.md's reviewAdmissionSince bullet does not carry the constant's release (%q): the checklist would verify a release the gate does not judge with", reviewAdmissionSince)
	}
	for _, want := range []string{"credentials service", "FUGARO_REVIEW_JOB_ACCOUNTS", "fugaro update", "reviewJobSince"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's reviewAdmissionSince bullet does not say %q: the bullet is what tells a release why this value is the service's release and not the job image's", want)
		}
	}
}

// TestReviewJobSinceCitationsPointAtItsOwnLine: the plan cites this constant by
// line, three times, in the section that moves it — and the citation checks
// (TestDocsCloudSeniorReviewCitationsResolve) hold a cited line only to being a
// line of the named file, so a number that drifted with an edit above it keeps
// passing while sending a reader to a paragraph about something else. That is
// how this constant's own citations went stale in the change that moved it: the
// numbers were checked, and they were wrong. A paragraph that names the
// constant and cites one of its two homes has to cite the line that holds it.
func TestReviewJobSinceCitationsPointAtItsOwnLine(t *testing.T) {
	declLine := 0
	for i, line := range strings.Split(readDoc(t, "internal/cli/recipes_skew.go"), "\n") {
		if strings.HasPrefix(line, "const reviewJobSince ") {
			declLine = i + 1
			break
		}
	}
	if declLine == 0 {
		t.Fatal("internal/cli/recipes_skew.go declares no reviewJobSince: this test holds the plan's citations to the line that does")
	}
	bulletLine := 0
	for i, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `reviewJobSince`") {
			bulletLine = i + 1
			break
		}
	}
	if bulletLine == 0 {
		t.Fatal("docs/release.md's Before-you-tag list has no reviewJobSince bullet for the plan's citations to name")
	}
	want := map[string]int{"internal/cli/recipes_skew.go": declLine, "docs/release.md": bulletLine}
	cited := 0
	for _, block := range strings.Split(readDoc(t, "docs/cloud-senior-review/implementation-plan.md"), "\n\n") {
		if !strings.Contains(block, "reviewJobSince") {
			continue
		}
		for _, m := range csrCitationRE.FindAllStringSubmatch(block, -1) {
			line, ok := want[m[1]]
			if !ok {
				continue
			}
			cited++
			if got := strings.TrimPrefix(m[2], ":"); got != strconv.Itoa(line) {
				t.Errorf("the plan cites %s%s in a paragraph about reviewJobSince: %s holds the constant at line %d, so the citation sends a reader to another paragraph", m[1], m[2], m[1], line)
			}
		}
	}
	if cited < 3 {
		t.Fatalf("only %d citations into the constant's two homes were checked: the plan cited it three times when this test was written, and a paragraph that stopped citing it is a paragraph whose number this test no longer holds", cited)
	}
}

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
func TestCheckCloneImageSince(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	check := func(since, baseImage string) (string, error) {
		var warn bytes.Buffer
		lc := *env.lc
		lc.BaseImages = map[string]string{}
		if baseImage != "-" {
			lc.BaseImages["base"] = baseImage
		}
		err := checkCloneImageSince(&lc, spec, since, "the project layer", "the project layer", "", &warn)
		return warn.String(), err
	}
	for _, tc := range []struct{ name, since, baseImage, wantErr, wantWarn string }{
		{"no base image at all", layeredSince, "-", "is not set (the local config has no base_images.base)", ""},
		{"below recipesSince", recipesSince, "ghcr.io/dimipaun/fugaro-base:0.4.0", "is ghcr.io/dimipaun/fugaro-base:0.4.0, release 0.4.0", ""},
		{"below layeredSince", layeredSince, "ghcr.io/dimipaun/fugaro-base:0.5.0", "is ghcr.io/dimipaun/fugaro-base:0.5.0, release 0.5.0", ""},
		{"a dev ref warns, not refused (not cloneSince)", layeredSince, "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c", "", "not a release base image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			warn, err := check(tc.since, tc.baseImage)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("%v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || ExitCode(err) != ExitUserError):
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			case !strings.Contains(warn, tc.wantWarn):
				t.Errorf("warning %q, want %q", warn, tc.wantWarn)
			}
			if tc.wantErr != "" && err != nil {
				for _, want := range []string{
					"the project layer needs a job image whose runner knows the project layer (fugaro " + tc.since + " or later)",
					"checkout: clone job image of acme/app workflow web", "fugaro update --base base",
				} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("%v lacks %q", err, want)
					}
				}
			}
		})
	}
}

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
func TestCheckCloneImageSinceAtCloneSince(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.7.0"}
	var warn bytes.Buffer
	err := checkCloneImageSince(&lc, spec, cloneSince, "this checkout: clone workflow", "how to provision a blobless clone (FUGARO_CHECKOUT)", "", &warn)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("0.7.0 (below cloneSince): err = %v, want refused", err)
	}
	for _, want := range []string{
		"this checkout: clone workflow needs a job image whose runner knows how to provision a blobless clone (FUGARO_CHECKOUT) (fugaro 0.7.5 or later)",
		"acme/app workflow web",
		"is ghcr.io/dimipaun/fugaro-base:0.7.0, release 0.7.0",
		"fugaro update --base base",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	// The disabled state's wording is gone with the flip: an older image is
	// told to move its base image, not that the runner side is unreleased.
	for _, not := range []string{"is not released yet", "generic-tool plan Task 17", "checkout: baked", "today"} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("a shipped gate still says %q: %v", not, err)
		}
	}
	if warn.Len() != 0 {
		t.Errorf("a release below cloneSince warns as well as refusing: %q", warn.String())
	}
	// A dev ref: judged the way every other *Since gate judges one — warned
	// about, not refused. Nothing can tell what its runner knows.
	lc.BaseImages["base"] = "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c"
	warn.Reset()
	if err := checkCloneImageSince(&lc, spec, cloneSince, "this checkout: clone workflow", "how to provision a blobless clone (FUGARO_CHECKOUT)", "", &warn); err != nil {
		t.Fatalf("dev ref: err = %v, want none (warned about, not refused)", err)
	}
	for _, want := range []string{
		"us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c",
		"not a release base image",
	} {
		if !strings.Contains(warn.String(), want) {
			t.Errorf("dev ref: warning %q lacks %q", warn.String(), want)
		}
	}
	// cloneSince itself, and a release past it, both pass.
	for _, ref := range []string{"ghcr.io/dimipaun/fugaro-base:0.7.5", "ghcr.io/dimipaun/fugaro-base:0.9.0"} {
		lc.BaseImages["base"] = ref
		warn.Reset()
		if err := checkCloneImageSince(&lc, spec, cloneSince, "this checkout: clone workflow", "how to provision a blobless clone (FUGARO_CHECKOUT)", "", &warn); err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		if warn.Len() != 0 {
			t.Errorf("%s: warn = %q, want none", ref, warn.String())
		}
	}
}

// TestCheckCloneRecipeImage mirrors TestCheckRecipeImage for a checkout:
// clone workflow: the same subject/alt wording (recipe name, or
// fugaro.yaml's agent.recipe, with --recipe default named unless the
// carried recipe already is one), judged against base_images.base instead
// of a build record.
func TestCheckCloneRecipeImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "mine", Source: "repo"}}
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.4.1"}
	var warn bytes.Buffer
	err := checkCloneRecipeImage(context.Background(), &lc, spec, &warn)
	if err == nil {
		t.Fatal("old base image: no error")
	}
	for _, want := range []string{
		"recipe mine needs a job image whose runner knows recipes (fugaro 0.5.0 or later)",
		"is ghcr.io/dimipaun/fugaro-base:0.4.1, release 0.4.1", "--recipe default", "fugaro update --base base",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	// No recipe in the task, but the checkout sets agent.recipe: no "or
	// launch with --recipe default" (a carried default is not a way out).
	spec.Recipe = nil
	err = checkCloneRecipeImage(context.Background(), &lc, spec, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "fugaro.yaml's agent.recipe needs a job image") || strings.Contains(err.Error(), "--recipe default") {
		t.Fatalf("agent.recipe: %v", err)
	}
	// A current release passes.
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.5.0"
	spec.Recipe = &task.Recipe{Name: "mine", Source: "repo"}
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &bytes.Buffer{}); err != nil {
		t.Fatalf("current release: %v", err)
	}
}

// TestRecipeV07NeedsA07Image: a recipe using a 0.7.0 construct (here the
// catalog's standard, with bounce) is refused on a build record whose
// base_ref predates 0.7.0 even though it is at or after recipesSince
// (0.5.0): the same shape as TestCheckRecipeImage's 0.5.0 gate, one version
// higher. The catalog default carries no 0.7.0 construct and is not held to
// 0.7.0 for one -- it is held to 0.16.0 instead, for the adversarial step it
// carries since that release, which is the gate below.
func TestRecipeV07NeedsA07Image(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	text, ok := recipe.CatalogText("standard")
	if !ok {
		t.Fatal("no catalog recipe standard")
	}
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "standard", Source: "catalog", SHA256: recipe.Sum(text), YAML: string(text)}}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.6.2")
	err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "recipe standard needs a job image whose runner knows recipes (fugaro 0.7.0 or later)") ||
		!strings.Contains(err.Error(), "release 0.6.2") || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v", err)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.7.0")
	if err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("0.7.0 base: %v", err)
	}
	// default carries no 0.7.0 construct, so 0.7.0 is not what holds it: its
	// adversarial step holds it to 0.16.0, the release whose runner acts on
	// that step (adversarialSince).
	defText, _ := recipe.CatalogText("default")
	defSpec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "default", Source: "catalog", SHA256: recipe.Sum(defText), YAML: string(defText)}}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.5.0")
	err = checkRecipeImage(context.Background(), env, appSlug, defSpec, "base", &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "recipe default needs a job image whose runner knows recipes (fugaro 0.16.0 or later)") ||
		!strings.Contains(err.Error(), "release 0.5.0") || ExitCode(err) != ExitUserError {
		t.Fatalf("default on 0.5.0 base: %v", err)
	}
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:0.16.0")
	if err := checkRecipeImage(context.Background(), env, appSlug, defSpec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("default on 0.16.0 base: %v", err)
	}
}

func TestNeedsRecipeImage(t *testing.T) {
	s := &task.Spec{}
	if needsRecipeImage(s, "") || !needsRecipeImage(s, "claude-solo") || !needsRecipeImage(&task.Spec{Recipe: &task.Recipe{Name: "x", Source: "repo"}}, "") {
		t.Fatal("needsRecipeImage")
	}
}

// TestCloneRecipeV07NeedsA07Image is TestRecipeV07NeedsA07Image for a
// checkout: clone workflow: an embedded recipe using a 0.7.0 construct is
// judged against recipesV07Since on base_images.base itself, and the catalog
// default, which carries none, against the 0.16.0 its adversarial step needs.
func TestCloneRecipeV07NeedsA07Image(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	text, ok := recipe.CatalogText("standard")
	if !ok {
		t.Fatal("no catalog recipe standard")
	}
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "standard", Source: "catalog", SHA256: recipe.Sum(text), YAML: string(text)}}
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.6.2"}
	err := checkCloneRecipeImage(context.Background(), &lc, spec, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "recipe standard needs a job image whose runner knows recipes (fugaro 0.7.0 or later)") ||
		!strings.Contains(err.Error(), "release 0.6.2") || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v", err)
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.7.0"
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &bytes.Buffer{}); err != nil {
		t.Fatalf("0.7.0 base: %v", err)
	}
	defText, _ := recipe.CatalogText("default")
	defSpec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "default", Source: "catalog", SHA256: recipe.Sum(defText), YAML: string(defText)}}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.5.0"
	err = checkCloneRecipeImage(context.Background(), &lc, defSpec, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "recipe default needs a job image whose runner knows recipes (fugaro 0.16.0 or later)") ||
		!strings.Contains(err.Error(), "release 0.5.0") || ExitCode(err) != ExitUserError {
		t.Fatalf("default on 0.5.0 base: %v", err)
	}
	lc.BaseImages["base"] = "ghcr.io/dimipaun/fugaro-base:0.16.0"
	if err := checkCloneRecipeImage(context.Background(), &lc, defSpec, &bytes.Buffer{}); err != nil {
		t.Fatalf("default on 0.16.0 base: %v", err)
	}
}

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
func TestRefuseCatalogSwitches(t *testing.T) {
	yes, no := true, false
	allows := []string{"acme/app"}
	cases := []struct {
		name string
		p    config.ModelProvider
		set  bool
	}{
		{"neither key", config.ModelProvider{AllowDataTo: allows}, false},
		{"require_zdr: false", config.ModelProvider{AllowDataTo: allows, RequireZDR: &no}, true},
		{"require_zdr: true (the default, but still written)", config.ModelProvider{AllowDataTo: allows, RequireZDR: &yes}, true},
		{"price_policy: highest", config.ModelProvider{AllowDataTo: allows, PricePolicy: config.PricePolicyHighest}, true},
		{"price_policy: cheapest (not the default, but still written)", config.ModelProvider{AllowDataTo: allows, PricePolicy: config.PricePolicyCheapest}, true},
		{"both", config.ModelProvider{AllowDataTo: allows, RequireZDR: &no, PricePolicy: config.PricePolicyHighest}, true},
		{"a switch on a route that may not receive this repository", config.ModelProvider{AllowDataTo: []string{"acme/other"}, RequireZDR: &no}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lc := &localcfg.Config{Providers: map[string]config.ModelProvider{"openrouter": c.p}}
			var warn bytes.Buffer
			err := refuseCatalogSwitches("acme/app", lc, &warn)
			if !c.set {
				if err != nil || warn.Len() != 0 {
					t.Fatalf("err = %v, warn = %q, want neither", err, warn.String())
				}
				// The job's own value must not carry the key either: this
				// gate and ProvidersEnv agree on what "set" means.
				v, err := runner.ProvidersEnv(lc.Providers, "acme/app")
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(v, "require_zdr") || strings.Contains(v, "price_policy") {
					t.Fatalf("the gate let through a value the env writes a key for: %s", v)
				}
				return
			}
			// A set key is deployable: 0.7.5, the release whose runner reads
			// both, is tagged, and this installation names no base image, so
			// its job is built from this release's own image.
			if err != nil || warn.Len() != 0 {
				t.Fatalf("err = %v, warn = %q, want neither: no fugaro release refuses the key any more", err, warn.String())
			}
			// The key really is in the value that would be deployed: this
			// half is only worth asking because the value carries it.
			v, err := runner.ProvidersEnv(lc.Providers, "acme/app")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(v, "require_zdr") && !strings.Contains(v, "price_policy") {
				t.Fatalf("the gate let through a value that carries no key: %s", v)
			}
		})
	}

	// An installation whose base image predates the release that reads the
	// keys: refused with the age check, which names the release and the one
	// command that moves the image. Every route that set a key is named,
	// sorted, and a route that set none is not.
	lc := &localcfg.Config{
		Providers: map[string]config.ModelProvider{
			"zroute": {AllowDataTo: allows, PricePolicy: config.PricePolicyHighest},
			"aroute": {AllowDataTo: allows, RequireZDR: &no},
			"plain":  {AllowDataTo: allows},
		},
		BaseImages: map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.7.0"},
	}
	err := refuseCatalogSwitches("acme/app", lc, &bytes.Buffer{})
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("old base image: err = %v, want refused", err)
	}
	for _, want := range []string{
		"providers aroute, zroute",
		"sets require_zdr or price_policy",
		"fugaro " + catalogSince + " or later",
		"ghcr.io/dimipaun/fugaro-base:0.7.0, release 0.7.0",
		"fugaro update --base base",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "plain") {
		t.Errorf("the refusal names a provider that set no key: %v", err)
	}

	// The half before the release that reads them exists (asked through the
	// flag, so the test pins it whatever catalogShipped is): refused whatever
	// the base image, because no image of any age could read the keys, so
	// "upgrade your base image" would fix nothing.
	names := []string{"openrouter"}
	judge := func(shipped bool, ref string) (string, error) {
		var warn bytes.Buffer
		err := catalogSwitchSkew("acme/app", names, ref, shipped, &warn)
		return warn.String(), err
	}
	warn, err := judge(false, "")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("unshipped: err = %v, want refused", err)
	}
	for _, want := range []string{
		"fugaro update --repo refuses to deploy acme/app's provider openrouter",
		"require_zdr or price_policy",
		"fugaro " + catalogSince,
		"model_prices",
		"require_zdr: true, price_policy: cheapest",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if warn != "" {
		t.Errorf("warn = %q, want none (refused, not warned)", warn)
	}

	// The shipped half, judged with the constant the gate is handed: the base
	// image decides. Before catalogSince is refused, at it (and past it)
	// passes -- the current release's base image included, which is the one
	// an owner deploying price_policy: highest has -- a ref that is not a
	// release only warns, and no base image at all passes (the job is built
	// from this release, which reads the keys).
	warn, err = judge(catalogShipped, "ghcr.io/dimipaun/fugaro-base:0.7.0")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("0.7.0: err = %v, want refused", err)
	}
	if warn != "" {
		t.Errorf("warn = %q, want none", warn)
	}
	for _, ref := range []string{"ghcr.io/dimipaun/fugaro-base:" + catalogSince, "ghcr.io/dimipaun/fugaro-base:0.9.0", "ghcr.io/dimipaun/fugaro-base:0.25.0", ""} {
		if warn, err := judge(catalogShipped, ref); err != nil || warn != "" {
			t.Errorf("%q: err = %v, warn = %q, want neither (a route with price_policy: highest deploys on it)", ref, err, warn)
		}
	}
	warn, err = judge(catalogShipped, "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil || !strings.Contains(warn, "not a release base image") || !strings.Contains(warn, "is not checked") {
		t.Errorf("dev ref: err = %v, warn = %q", err, warn)
	}
}

// TestGateCatalogSwitches is repoEngine's guard around the refusal above:
// --forget and --plan-only pass it through (nothing is deployed; the plan can
// still be shown), and --print-vars is judged with its warning on stderr, so
// stdout stays the Terraform variables alone.
func TestGateCatalogSwitches(t *testing.T) {
	no := false
	lc := &localcfg.Config{
		Providers:  map[string]config.ModelProvider{"openrouter": {AllowDataTo: []string{"acme/app"}, RequireZDR: &no}},
		BaseImages: map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.7.0"},
	}
	var out, errOut bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	r := &initRun{o: &initOptions{}, cmd: cmd, w: &out}
	if err := r.gateCatalogSwitches(r.o, "acme/app", lc); err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want refused", err)
	}
	for _, o := range []*initOptions{{planOnly: true}, {forget: true}} {
		if err := (&initRun{o: o, cmd: cmd, w: &out}).gateCatalogSwitches(o, "acme/app", lc); err != nil {
			t.Errorf("%+v: err = %v, want none", o, err)
		}
	}
	// --print-vars: refused the same way, and nothing of it lands on stdout.
	pv := &initOptions{printVars: true}
	r = &initRun{o: pv, cmd: cmd, w: io.Discard}
	if err := r.gateCatalogSwitches(pv, "acme/app", lc); err == nil {
		t.Fatal("--print-vars: want refused")
	}
	if out.Len() != 0 {
		t.Errorf("--print-vars: stdout = %q, want empty", out.String())
	}
}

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
func TestRunRefusesTheNoneModelOnAnOlderBaseImage(t *testing.T) {
	below, above := shiftRelease(t, noneModelSince, -1), shiftRelease(t, noneModelSince, 1)
	// The row below is at or above reviewLevelsSince on purpose: the releases
	// in the gap are the ones that act on levels and read the literal as a
	// model, so this gate is the only one that refuses them.
	if imagePredates(below, reviewLevelsSince) {
		t.Fatalf("this test's premise: %s must be at or above reviewLevelsSince (%s)", below, reviewLevelsSince)
	}
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{below, true},
		{noneModelSince, false},
		{above, false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			configSkewCheckout(t, f, configSkewHead+configSkewWorkflow)
			publishedLayer(t, f, noneModelLayer("l2"))
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+c.rel)
			_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"the project layer's defaults.agent.levels (read for acme/other)",
				"needs a job image whose runner knows " + noneModelKnows,
				"fugaro " + noneModelSince + " or later",
				"ghcr.io/dimipaun/fugaro-base:" + c.rel + ", release " + c.rel,
				imageGateRemedy,
				"write it as none: true in the project layer's defaults.agent.levels and publish it again",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none", n)
			}
		})
	}
}

// TestRunRefusesTheNoneModelOnACloneWorkflowsOlderBaseImage: a checkout: clone
// workflow's job has no derived image and so no build record to judge, so the
// gate judges base_images.base's own release (checkCloneImageSince) and names
// the fix that image has — fugaro update --base base — rather than an image
// refresh of a workflow that is never built. The literal is the layer's, as
// above: the file may decide no level's model (S1, D3237).
func TestRunRefusesTheNoneModelOnACloneWorkflowsOlderBaseImage(t *testing.T) {
	f := newCloudFixture(t)
	older := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, noneModelSince, -1)
	f.appendConfig(t, "base_images: {base: "+older+"}\n")
	configSkewCheckout(t, f, configSkewHead+
		"workflows:\n  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n")
	publishedLayer(t, f, noneModelLayer("l2"))
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"the project layer's defaults.agent.levels (read for acme/other)",
		"needs a job image whose runner knows " + noneModelKnows,
		"Run fugaro update --base base",
		"write it as none: true in the project layer's defaults.agent.levels and publish it again",
		older,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestRunRefusesTheLayersNoneModelOnAnOlderBaseImage: the other text that can
// write the literal is the project layer's defaults.agent.levels, and the
// subject says so — that block is the operator's to rewrite and publish again,
// it reaches every repository of the project, and a repository's own file says
// nothing about it.
func TestRunRefusesTheLayersNoneModelOnAnOlderBaseImage(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, layerWithRoles("levels: { l2: { model: none } }"))
	dir := layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	// Committed at the ref the launch resolves (the local config's base_branch
	// for acme/other, main): the gate reads the ref's own file.
	commitRef(t, dir, "main")
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow,
		"ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, noneModelSince, -1))
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"the project layer's defaults.agent.levels (read for acme/other)",
		"needs a job image whose runner knows " + noneModelKnows,
		imageGateRemedy,
		"write it as none: true in the project layer's defaults.agent.levels and publish it again",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "fugaro.yaml's agent.levels") {
		t.Errorf("the refusal blames the repository's file, which names no level: %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
	// And the layer's own work is done: at the release the gate names, the
	// same launch stands.
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, "ghcr.io/dimipaun/fugaro-base:"+noneModelSince)
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abce", "A task"); err != nil {
		t.Fatalf("at %s the launch must stand: %v", noneModelSince, err)
	}
}

// TestRunDoesNotGateTheOtherSpelling: the gate is the literal's, so the switch
// written the way every release since reviewLevelsSince reads it is never held
// to noneModelSince — the shape the title gate has for a launch with no
// --title, and the levels gate for a launch that asks for nothing.
func TestRunDoesNotGateTheOtherSpelling(t *testing.T) {
	f := newCloudFixture(t)
	configSkewCheckout(t, f, configSkewLevelsHead("none: true")+configSkewWorkflow)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, noneModelSince, -1))
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
		t.Fatalf("a file that writes none: true must not be gated on noneModelSince: %v", err)
	}
}

// TestNoneModelSinceHasAReleaseBullet: noneModelSince names 0.21.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestReviewLevelsSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose runner folds the literal into
// the level's switch, and a release that landed it elsewhere would otherwise
// keep refusing images that can skip the level.
func TestNoneModelSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `noneModelSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no noneModelSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+noneModelSince+"\"`") {
		t.Errorf("docs/release.md's noneModelSince bullet does not carry the constant's release (%q)", noneModelSince)
	}
	for _, want := range []string{"model: none", "not tagged yet"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's noneModelSince bullet does not say %q", want)
		}
	}
}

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
func TestRecipesSkewRefusesTheNoneModelInTheTaskLayerOutsideACheckout(t *testing.T) {
	f := newCloudFixture(t)
	publishedLayer(t, f, layerWithRoles("levels: { l2: { model: none } }"))
	isolateCache(t)
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	below := shiftRelease(t, noneModelSince, -1)
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+below)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abcd", "Fix it.")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"the project layer's defaults.agent.levels (read for acme/app)",
		"needs a job image whose runner knows " + noneModelKnows,
		"fugaro " + noneModelSince + " or later",
		"; or write it as none: true in the project layer's defaults.agent.levels and publish it again",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	// The levels gate above it is not what refused this launch: at 0.20.0 the
	// block's keys are read by the runner, which is the whole of that gate's
	// question, so what is left is the spelling.
	if strings.Contains(err.Error(), "the review levels (review_levels, agent.levels)") {
		t.Errorf("the levels gate refused a launch whose image acts on levels: %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
	// And at the release the gate names the same launch stands, layer and all.
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+noneModelSince)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abce", "Fix it."); err != nil {
		t.Fatalf("%s: %v", noneModelSince, err)
	}
}

// TestRecipesSkewRefusesTheNoneModelInALayerWithNoDefaultProfile: the
// configuration a launch outside a checkout resolves is the task's own layer
// over a synthetic anchor (launchLayerConfig), and that anchor carries no
// workflow of its own: a layer that names no default_profile therefore does not
// resolve over it, and the resolution's failure is not a reason to read nothing.
// The layer is text the run reads — the file at the ref resolves it once the run
// has one — so the gate that reads the text has to see it: without that, a level
// the layer switched off with `model: none` runs on a pre-0.21.0 image in
// silence, which is the failure this gate exists for.
func TestRecipesSkewRefusesTheNoneModelInALayerWithNoDefaultProfile(t *testing.T) {
	f := newCloudFixture(t)
	layer := layerWithRoles("levels: { l2: { model: none } }")
	layer = strings.Replace(layer, "default_profile: svc\n", "", 1)
	if strings.Contains(layer, "default_profile") {
		t.Fatal("the layer still names a default_profile: the state this test needs is gone")
	}
	publishedLayer(t, f, layer)
	isolateCache(t)
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
	below := shiftRelease(t, noneModelSince, -1)
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+below)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abcd", "Fix it.")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"the project layer's defaults.agent.levels (read for acme/app)",
		"needs a job image whose runner knows " + noneModelKnows,
		"; or write it as none: true in the project layer's defaults.agent.levels and publish it again",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
	// And at the release the gate names the same launch stands.
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+noneModelSince)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261007-100000-abce", "Fix it."); err != nil {
		t.Fatalf("%s: %v", noneModelSince, err)
	}
}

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
func TestRunRefusesTheStopFractionOnAnOlderBaseImage(t *testing.T) {
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{shiftRelease(t, stopFractionSince, -1), true},
		{stopFractionSince, false},
		{shiftRelease(t, stopFractionSince, 1), false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			configSkewCheckout(t, f, configSkewStopFraction("0.5")+configSkewWorkflow)
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+c.rel)
			_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"fugaro.yaml's agent.review_stop_fraction of acme/other",
				"needs a job image whose runner knows " + stopFractionKnows(true, false),
				"fugaro " + stopFractionSince + " or later",
				"ghcr.io/dimipaun/fugaro-base:" + c.rel + ", release " + c.rel,
				imageGateRemedy,
				"; or remove agent.review_stop_fraction from fugaro.yaml",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none", n)
			}
		})
	}
}

// TestRunGatesTheStopFractionWrittenAsZero: the key is refused by an older
// runner whatever it says, so the gate reads the text and not the resolved
// value: 0 resolves to the default (the old behaviour, nothing to do with the
// run's outcome) and still has to be gated. Reading Agent.ReviewStopFraction
// would let this launch through to a bootstrap failure.
func TestRunGatesTheStopFractionWrittenAsZero(t *testing.T) {
	f := newCloudFixture(t)
	dir := configSkewCheckout(t, f, configSkewStopFraction("0")+configSkewWorkflow)
	below := shiftRelease(t, stopFractionSince, -1)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+below)
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	if !strings.Contains(err.Error(), "fugaro.yaml's agent.review_stop_fraction of acme/other") {
		t.Errorf("%v lacks the key's own subject", err)
	}
	// And a file that writes no key is not gated at all, on the same image.
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": configSkewHead + configSkewWorkflow})
	commitRef(t, dir, "develop")
	if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abce", "A task"); err != nil {
		t.Fatalf("a file that writes no review_stop_fraction must not be gated on stopFractionSince: %v", err)
	}
}

// TestRunRefusesTheStopFractionOnACloneWorkflowsOlderBaseImage: a checkout:
// clone workflow's job has no derived image and so no build record to judge, so
// the gate judges base_images.base's own release (checkCloneImageSince) and
// names the fix that image has — fugaro update --base base — rather than an
// image refresh of a workflow that is never built.
func TestRunRefusesTheStopFractionOnACloneWorkflowsOlderBaseImage(t *testing.T) {
	f := newCloudFixture(t)
	older := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, stopFractionSince, -1)
	f.appendConfig(t, "base_images: {base: "+older+"}\n")
	configSkewCheckout(t, f, configSkewStopFraction("0.5")+
		"workflows:\n  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n")
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"fugaro.yaml's agent.review_stop_fraction of acme/other",
		"needs a job image whose runner knows " + stopFractionKnows(true, false),
		"Run fugaro update --base base",
		"; or remove agent.review_stop_fraction from fugaro.yaml",
		older,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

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
func TestRunRefusesTheLayersStopFractionOnAnOlderBaseImage(t *testing.T) {
	for _, written := range []string{"0.5", "null"} {
		t.Run(written, func(t *testing.T) {
			f := newCloudFixture(t)
			isolateCache(t)
			publishedLayer(t, f, layerWithRoles("review_stop_fraction: "+written))
			dir := layerCheckout(t, f, minimalAnchored)
			registerOtherLocally(t, f)
			commitRef(t, dir, "main")
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow,
				"ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, stopFractionSince, -1))
			_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"the project layer's defaults.agent.review_stop_fraction (read for acme/other)",
				"needs a job image whose runner knows " + stopFractionKnows(false, true),
				imageGateRemedy,
				"remove defaults.agent.review_stop_fraction from the project layer and publish it again",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "fugaro.yaml's agent.review_stop_fraction") {
				t.Errorf("the refusal blames the repository's file, which writes no key: %v", err)
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Fatalf("%d executions, want none", n)
			}
			// And at the release the gate names the same launch stands, layer
			// and all.
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, "ghcr.io/dimipaun/fugaro-base:"+stopFractionSince)
			if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abce", "A task"); err != nil {
				t.Fatalf("at %s the launch must stand: %v", stopFractionSince, err)
			}
		})
	}
}

// TestStopFractionSinceHasAReleaseBullet: stopFractionSince names 0.22.0, which
// is not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestNoneModelSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose config reader knows the key, and
// a release that landed it elsewhere would otherwise keep refusing images that
// read it.
func TestStopFractionSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `stopFractionSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no stopFractionSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+stopFractionSince+"\"`") {
		t.Errorf("docs/release.md's stopFractionSince bullet does not carry the constant's release (%q)", stopFractionSince)
	}
	for _, want := range []string{"review_stop_fraction", "not tagged yet", "config.RepoStopFractionSet", "ProjectLayer.SetsStopFraction"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's stopFractionSince bullet does not say %q", want)
		}
	}
	// The layer's half is the predicate both call sites ask, and the bullet has
	// to name that one: stopFractionSources and gateStopFraction read
	// SetsStopFraction, which counts a key written as null where SetsDefault
	// answers false for it, so a release told to verify the wrong predicate
	// would judge a layer the gate never reads that way.
	if strings.Contains(bullet, "SetsDefault") {
		t.Errorf("docs/release.md's stopFractionSince bullet names SetsDefault, which is not the predicate the gate asks: a layer that writes the key as null sets it and SetsDefault answers false for it")
	}
}

// TestStopFractionSinceIsTheReleaseTheDocsName: the key's own documentation
// names the release the gate holds the job image to — the schema's sentence,
// which a reader of fugaro.yaml and of the layer sees, and internal/config's
// for the layer's field — the way TestJobsSinceIsTheReleaseTheDocsName holds
// the layer's jobs: block. A reader told to upgrade for a release that does not
// read the key moves an image for nothing, and one told nothing meets the
// bootstrap failure the gate exists to prevent.
func TestStopFractionSinceIsTheReleaseTheDocsName(t *testing.T) {
	repoSchema, layerSchema := readDoc(t, "schemas/fugaro.schema.json"), readDoc(t, "schemas/project-layer.schema.json")
	layer := readDoc(t, "internal/config/layer.go")
	for _, c := range []struct {
		what string
		doc  string
		want string
	}{
		{"fugaro.yaml's schema, agent.review_stop_fraction", repoSchema, "Needs fugaro " + stopFractionSince},
		{"the layer schema's agent.review_stop_fraction", layerSchema, "Needs fugaro " + stopFractionSince},
		{"internal/config's LayerAgent.ReviewStopFraction", layer, "Fugaro before " + stopFractionSince + " refuses the key"},
	} {
		if !strings.Contains(c.doc, c.want) {
			t.Errorf("%s does not name the release the key ships in: want %q", c.what, c.want)
		}
	}
	if strings.Contains(repoSchema, "Needs fugaro 0.21.0: the key is refused") || strings.Contains(layer, "Fugaro before 0.21.0 refuses the key") {
		t.Error("0.21.0 is named for review_stop_fraction, and v0.21.0 shipped without it")
	}
}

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
func TestUpdateRepoRefusesStopFractionOnAnOlderBaseImage(t *testing.T) {
	below, above := shiftRelease(t, stopFractionSince, -1), shiftRelease(t, stopFractionSince, 1)
	older := "ghcr.io/dimipaun/fugaro-base:" + below
	lc := func(ref string) *localcfg.Config {
		if ref == "" {
			return &localcfg.Config{}
		}
		return &localcfg.Config{BaseImages: map[string]string{"base": ref}}
	}
	var out, errOut bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	r := &initRun{o: &initOptions{}, cmd: cmd, w: &out}

	for _, c := range []struct {
		name    string
		cfg     *config.Config
		subject string
		alt     string
		absent  string
	}{
		{"the repository's own file", &config.Config{RepoStopFractionSet: true},
			"fugaro.yaml's agent.review_stop_fraction of acme/app",
			"remove agent.review_stop_fraction from fugaro.yaml",
			"the project layer's defaults.agent.review_stop_fraction"},
		{"the layer alone", &config.Config{Layer: stopFractionSkewLayer(t, "0.5")},
			"the project layer's defaults.agent.review_stop_fraction (read for acme/app)",
			"remove defaults.agent.review_stop_fraction from the project layer and publish it again",
			"fugaro.yaml's agent.review_stop_fraction"},
		// The key is what an older runner's decoder refuses, so the layer that
		// writes it as null — the one asking for the default and nothing else —
		// is converged onto an image that reads it exactly as the layer writing
		// 0.5 is. SetsDefault answers false for a null, which is why the gate
		// reads the layer's own key-presence answer.
		{"the layer's key written null", &config.Config{Layer: stopFractionSkewLayer(t, "null")},
			"the project layer's defaults.agent.review_stop_fraction (read for acme/app)",
			"remove defaults.agent.review_stop_fraction from the project layer and publish it again",
			"fugaro.yaml's agent.review_stop_fraction"},
		{"both files", &config.Config{RepoStopFractionSet: true, Layer: stopFractionSkewLayer(t, "0.5")},
			"fugaro.yaml's agent.review_stop_fraction and the project layer's defaults.agent.review_stop_fraction of acme/app",
			"remove the key from fugaro.yaml and remove defaults.agent.review_stop_fraction from the project layer and publish it again",
			""},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := r.gateStopFraction(r.o, "acme/app", lc(older), c.cfg)
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want refused", err)
			}
			for _, want := range []string{
				c.subject,
				"fugaro " + stopFractionSince + " or later",
				older + ", release " + below,
				"fugaro update --base base",
				c.alt,
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if c.absent != "" && strings.Contains(err.Error(), c.absent) {
				t.Errorf("the refusal names %q, a file that writes nothing here: %v", c.absent, err)
			}
			if errOut.Len() != 0 {
				t.Errorf("stderr = %q, want none (refused, not warned)", errOut.String())
			}
		})
	}

	// The boundary, and the two states that ask nothing of the image.
	for _, ref := range []string{"ghcr.io/dimipaun/fugaro-base:" + stopFractionSince, "ghcr.io/dimipaun/fugaro-base:" + above} {
		var warn bytes.Buffer
		if err := refuseStopFractionSkew("acme/app", true, false, ref, &warn); err != nil || warn.Len() != 0 {
			t.Errorf("%q: err = %v, warn = %q, want neither", ref, err, warn.String())
		}
	}
	for _, c := range []struct {
		name                string
		fromRepo, fromLayer bool
		ref                 string
	}{
		{"no file writes the key", false, false, older},
		{"no base image at all", true, false, ""},
	} {
		var warn bytes.Buffer
		if err := refuseStopFractionSkew("acme/app", c.fromRepo, c.fromLayer, c.ref, &warn); err != nil || warn.Len() != 0 {
			t.Errorf("%s: err = %v, warn = %q, want neither", c.name, err, warn.String())
		}
	}
	var warn bytes.Buffer
	if err := refuseStopFractionSkew("acme/app", true, false, "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c", &warn); err != nil {
		t.Errorf("dev base: err = %v, want a warning only", err)
	}
	if !strings.Contains(warn.String(), "not a release base image") || !strings.Contains(warn.String(), "is not checked") {
		t.Errorf("dev base: warn = %q", warn.String())
	}

	// A configuration that writes no key at all asks nothing of the image —
	// nil, an empty config, a layer with nothing in it, and a layer that
	// writes the sibling round knobs instead.
	other := jobsSkewLayerWith(t, "defaults: { agent: { review_rounds: 3 } }\n")
	for _, cfg := range []*config.Config{nil, {}, {Layer: &config.ProjectLayer{}}, {Layer: other}} {
		if cfg != nil && cfg.Layer != nil && cfg.Layer.SetsStopFraction() {
			t.Fatalf("%+v: the premise is a configuration that writes no key", cfg)
		}
		if err := r.gateStopFraction(r.o, "acme/app", lc(older), cfg); err != nil {
			t.Errorf("%+v: err = %v, want none", cfg, err)
		}
	}

	// --forget and --plan-only deploy nothing, so neither is refused;
	// --print-vars is judged like a deploy and writes nothing to stdout.
	gated := &config.Config{RepoStopFractionSet: true}
	for _, o := range []*initOptions{{planOnly: true}, {forget: true}} {
		if err := (&initRun{o: o, cmd: cmd, w: &out}).gateStopFraction(o, "acme/app", lc(older), gated); err != nil {
			t.Errorf("%+v: err = %v, want none", o, err)
		}
	}
	out.Reset()
	pv := &initOptions{printVars: true}
	if err := (&initRun{o: pv, cmd: cmd, w: io.Discard}).gateStopFraction(pv, "acme/app", lc(older), gated); err == nil {
		t.Fatal("--print-vars: want refused")
	}
	if out.Len() != 0 {
		t.Errorf("--print-vars wrote to stdout: %q", out.String())
	}
}

// TestValidateWarnsThatStopFractionNeedsEveryJobImage: the file is valid — the
// skew is the installation's, not the file's — so fugaro validate warns rather
// than refusing, the shape rigorImageWarnings and gitAuthorImageWarnings have,
// and names both ways to move an image (the installation's base, and a
// workflow's own). The key written 0 counts: it is the line an older runner
// refuses, whatever it says.
func TestValidateWarnsThatStopFractionNeedsEveryJobImage(t *testing.T) {
	for _, lines := range []string{"  review_stop_fraction: 0.5\n", "  review_stop_fraction: 0\n"} {
		doc := validateStopFraction(t, lines)
		if !has(doc.Warnings, "agent.review_stop_fraction", "needs fugaro "+stopFractionSince) {
			t.Errorf("%q: warnings = %+v, want the stop fraction warning", lines, doc.Warnings)
		}
		for _, want := range []string{"fugaro update --base base", "fugaro image refresh"} {
			if !has(doc.Warnings, "agent.review_stop_fraction", want) {
				t.Errorf("%q: the warning does not name %q: %+v", lines, want, doc.Warnings)
			}
		}
		if has(doc.Problems, "agent.review_stop_fraction", "") {
			t.Errorf("%q: the key was refused, and the file is valid: %+v", lines, doc.Problems)
		}
	}
	if doc := validateStopFraction(t, ""); has(doc.Warnings, "agent.review_stop_fraction", "") {
		t.Errorf("a file that writes no key was warned about: %+v", doc.Warnings)
	}
}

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
func TestLauncherRefusesTriageOnAnOlderImage(t *testing.T) {
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{shiftRelease(t, triageSince, -1), true},
		{triageSince, false},
		{shiftRelease(t, triageSince, 1), false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			configSkewCheckout(t, f, configSkewTriage("false")+configSkewWorkflow)
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+c.rel)
			_, _, err := execute(t, "run", "--run-id", "20261110-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if err != nil && strings.Contains(err.Error(), "model credential is brokered") {
				t.Skip("an image this old is refused first by the model credential's gate, which every launch meets now; refuseTriageSkew's own test below holds this gate")
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"fugaro.yaml's agent.triage of acme/other",
				"needs a job image whose runner knows " + triageKnows,
				"fugaro " + triageSince + " or later",
				"ghcr.io/dimipaun/fugaro-base:" + c.rel + ", release " + c.rel,
				imageGateRemedy,
				"; or remove agent.triage from fugaro.yaml",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			// This file wrote the off-switch, so the way out names its cost:
			// the absent key means the stage on, and removing the key hands
			// the switch back on the first image that reads it (TriageOn).
			if !strings.Contains(err.Error(), "only if the off-switch may go with it") {
				t.Errorf("a file writing agent.triage: false is not told what removing the key costs: %v", err)
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none", n)
			}
		})
	}
	// The key is judged as text and not as a value: `triage: true` is the
	// default — the stage running, which is what an older image does by running
	// no stage at all — and it is refused exactly as false is. Reading the
	// resolved switch would let this launch through to a bootstrap failure.
	t.Run("the switch written on", func(t *testing.T) {
		f := newCloudFixture(t)
		dir := configSkewCheckout(t, f, configSkewTriage("true")+configSkewWorkflow)
		writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, triageSince, -1))
		_, _, err := execute(t, "run", "--run-id", "20261110-100000-abcd", "A task")
		if err != nil && strings.Contains(err.Error(), "model credential is brokered") {
			t.Skip("an image this old is refused first by the model credential's gate, which every launch meets now; refuseTriageSkew's own test holds this gate")
		}
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the launch refused", err)
		}
		if !strings.Contains(err.Error(), "fugaro.yaml's agent.triage of acme/other") {
			t.Errorf("%v lacks the key's own subject", err)
		}
		// The way out is worded for the answer this file wrote. `triage: true`
		// asks for the stage's own default and the absent key means the same
		// (TriageOn), so nothing this file asked for is turned off by removing
		// the key: a sentence offering removal as "what the key turned off asks
		// for" would offer its author the opposite of what it wrote.
		if !strings.Contains(err.Error(), "the absent key means the stage on") {
			t.Errorf("%v does not say what removing the key means for a file that wrote true", err)
		}
		if strings.Contains(err.Error(), "the key turned off asks for") {
			t.Errorf("%v offers a file writing agent.triage: true the off-switch's own way out", err)
		}
		// The same image, the same repository, a file that writes no key:
		// nothing to gate, which is the way out the refusal names.
		testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": configSkewHead + configSkewWorkflow})
		commitRef(t, dir, "develop")
		if _, _, err := execute(t, "run", "--run-id", "20261110-100000-abce", "A task"); err != nil {
			t.Fatalf("a file that writes no agent.triage must not be gated on triageSince: %v", err)
		}
	})
	// fugaro update --repo's half: a launch from outside the repository's
	// checkout reads no fugaro.yaml at all, so the key the run will find once
	// it has one is judged by the operator's own converge.
	t.Run("fugaro update --repo", func(t *testing.T) {
		below := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, triageSince, -1)
		var warn bytes.Buffer
		err := refuseTriageSkew("acme/app", triageSwitched(false), below, &warn)
		if err == nil {
			t.Fatal("refuseTriageSkew accepted a base image older than the release that reads the key")
		}
		for _, want := range []string{"fugaro.yaml's agent.triage of acme/app", triageKnows, "release " + shiftRelease(t, triageSince, -1), "fugaro update --base base"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v lacks %q", err, want)
			}
		}
		// The way out is the one this file's own answer has, which is what
		// taking the configuration rather than the presence bit is for: this
		// one wrote the off-switch, so removing it has a cost and the message
		// names it.
		if !strings.Contains(err.Error(), "only if the off-switch may go with it") {
			t.Errorf("a file writing agent.triage: false is not told what removing the key costs: %v", err)
		}
		// The boundary, and the three states that ask nothing of the image.
		for _, ref := range []string{"ghcr.io/dimipaun/fugaro-base:" + triageSince, "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, triageSince, 1)} {
			var w bytes.Buffer
			if err := refuseTriageSkew("acme/app", triageSwitched(false), ref, &w); err != nil || w.Len() != 0 {
				t.Errorf("%q: err = %v, warn = %q, want neither", ref, err, w.String())
			}
		}
		for _, c := range []struct {
			name string
			cfg  *config.Config
			ref  string
		}{
			{"no file writes the key", nil, below},
			{"no base image at all", triageSwitched(true), ""},
		} {
			var w bytes.Buffer
			if err := refuseTriageSkew("acme/app", c.cfg, c.ref, &w); err != nil || w.Len() != 0 {
				t.Errorf("%s: err = %v, warn = %q, want neither", c.name, err, w.String())
			}
		}
		var w bytes.Buffer
		if err := refuseTriageSkew("acme/app", triageSwitched(false), "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c", &w); err != nil {
			t.Errorf("dev base: err = %v, want a warning only", err)
		}
		if !strings.Contains(w.String(), "not a release base image") || !strings.Contains(w.String(), "is not checked") {
			t.Errorf("dev base: warn = %q", w.String())
		}
	})
}

// TestTriageSinceHasAReleaseBullet: triageSince names 0.23.0, which is not
// tagged, so docs/release.md's Before-you-tag list is what holds the constant to
// the release actually cut — the job every other *Since constant's bullet does.
// Nothing else ties the number the gate accepts to the release whose config
// reader knows the key, and a release that landed it elsewhere would otherwise
// keep refusing images that read it.
func TestTriageSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `triageSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no triageSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+triageSince+"\"`") {
		t.Errorf("docs/release.md's triageSince bullet does not carry the constant's release (%q)", triageSince)
	}
	for _, want := range []string{"agent.triage", "not tagged yet", "config.RepoTriageSet", "gateTriage"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's triageSince bullet does not say %q", want)
		}
	}
	// The key has one file and not two: a bullet that sent a release looking
	// for a layer half would have it verify a predicate no gate asks — the
	// layer's own loader refuses the key long before an image is judged.
	if strings.Contains(bullet, "SetsTriage") || strings.Contains(bullet, "defaults.agent.triage") {
		t.Errorf("docs/release.md's triageSince bullet names a layer half the key does not have: agent.triage is repo-scope alone (config.Scopes)")
	}
}

// TestTriageSinceIsTheReleaseTheDocsName: the key's own documentation names the
// release the gate holds the job image to — the schema's sentence, which a
// reader of fugaro.yaml sees. A reader told to upgrade for a release that does
// not read the key moves an image for nothing, and one told nothing meets the
// bootstrap failure the gate exists to prevent.
func TestTriageSinceIsTheReleaseTheDocsName(t *testing.T) {
	repoSchema := readDoc(t, "schemas/fugaro.schema.json")
	if want := "Needs fugaro " + triageSince; !strings.Contains(repoSchema, want) {
		t.Errorf("fugaro.yaml's schema does not name the release agent.triage ships in: want %q", want)
	}
}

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
func TestReviewAgainstTaskKeyGatedOnImage(t *testing.T) {
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{shiftRelease(t, reviewSpecSince, -1), true},
		{identitySince, false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			configSkewCheckout(t, f, configSkewReviewAgainstTask("false")+configSkewWorkflow)
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+c.rel)
			_, _, err := execute(t, "run", "--run-id", "20261120-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"fugaro.yaml's agent.review_against_task of acme/other",
				"needs a job image whose runner knows " + reviewAgainstTaskKnows,
				"fugaro " + reviewSpecSince + " or later",
				"ghcr.io/dimipaun/fugaro-base:" + c.rel + ", release " + c.rel,
				imageGateRemedy,
				"; or remove agent.review_against_task from fugaro.yaml",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			// This file wrote the off-switch, so the way out names its cost:
			// the absent key means the check on, and removing the key hands the
			// check back on the first image that reads it
			// (ReviewAgainstTaskOn).
			if !strings.Contains(err.Error(), "only if the off-switch may go with it") {
				t.Errorf("a file writing agent.review_against_task: false is not told what removing the key costs: %v", err)
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none", n)
			}
		})
	}
	// The key is judged as text and not as a value: `review_against_task: true`
	// is the default — the check on, which is what an older image does by
	// running no such check at all — and it is refused exactly as false is.
	t.Run("the switch written on", func(t *testing.T) {
		f := newCloudFixture(t)
		dir := configSkewCheckout(t, f, configSkewReviewAgainstTask("true")+configSkewWorkflow)
		writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, reviewSpecSince, -1))
		_, _, err := execute(t, "run", "--run-id", "20261120-100000-abcd", "A task")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the launch refused", err)
		}
		if !strings.Contains(err.Error(), "fugaro.yaml's agent.review_against_task of acme/other") {
			t.Errorf("%v lacks the key's own subject", err)
		}
		// The way out is worded for the answer this file wrote: `true` asks for
		// the check's own default and the absent key means the same, so nothing
		// this file asked for is turned off by removing the key.
		if !strings.Contains(err.Error(), "the absent key means the check on") {
			t.Errorf("%v does not say what removing the key means for a file that wrote true", err)
		}
		if strings.Contains(err.Error(), "the off-switch may go with it") {
			t.Errorf("%v offers a file writing review_against_task: true the off-switch's own way out", err)
		}
		// The same image, the same repository, a file that writes no key:
		// nothing to gate, which is the way out the refusal names.
		testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": configSkewHead + configSkewWorkflow})
		commitRef(t, dir, "develop")
		if _, _, err := execute(t, "run", "--run-id", "20261120-100000-abce", "A task"); err != nil {
			t.Fatalf("a file that writes no agent.review_against_task must not be gated on reviewSpecSince: %v", err)
		}
	})
	// A checkout: clone workflow has no build record: its gate is the
	// installation's own base image (checkCloneReviewAgainstTaskImage), and the
	// key is the same break there.
	t.Run("a checkout: clone workflow", func(t *testing.T) {
		f := newCloudFixture(t)
		strictIdentityGate(t)
		older := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, reviewSpecSince, -1)
		f.appendConfig(t, "base_images: {base: "+older+"}\n")
		configSkewCheckout(t, f, configSkewReviewAgainstTask("false")+
			"workflows:\n  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n")
		_, _, err := execute(t, "run", "--run-id", "20261120-100000-abcf", "A task")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the launch refused", err)
		}
		for _, want := range []string{
			"fugaro.yaml's agent.review_against_task of acme/other",
			"needs a job image whose runner knows " + reviewAgainstTaskKnows,
			older,
			"fugaro update --base base",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v lacks %q", err, want)
			}
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none", n)
		}
	})
	// fugaro review launches through the same block of gates (finishLaunch →
	// freshLaunchGates), and its reviews are the check's own subject: a
	// repository that writes the key is refused before the review job is
	// started, like every other launch of it.
	t.Run("fugaro review", func(t *testing.T) {
		f := newReviewFixture(t)
		setBaseImage(t, shiftRelease(t, reviewSpecSince, -1))
		projectJobCheckoutYAML(t, strings.Replace(projectJobOAuthRepoYAML,
			"  auth: oauth\n", "  auth: oauth\n  review_against_task: false\n", 1))
		_, _, err := reviewCLI(t, "--pr", "7")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the review launch refused", err)
		}
		for _, want := range []string{
			"fugaro.yaml's agent.review_against_task of acme/app",
			"needs a job image whose runner knows " + reviewAgainstTaskKnows,
			"fugaro update --base base",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v lacks %q", err, want)
			}
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none", n)
		}
	})
}

// TestReviewAgainstTaskValidateWarns: the file is valid — the skew is the
// installation's, not the file's — so fugaro validate warns rather than
// refusing, the shape triageImageWarnings has, and names both ways to move an
// image (the installation's base, and a workflow's own). The key written at
// either value counts: it is the line an older runner refuses, whatever it says.
func TestReviewAgainstTaskValidateWarns(t *testing.T) {
	for _, value := range []string{"false", "true"} {
		doc := validateReviewAgainstTask(t, "  review_against_task: "+value+"\n")
		if !has(doc.Warnings, "agent.review_against_task", "needs fugaro "+reviewSpecSince) {
			t.Errorf("%s: warnings = %+v, want the review-against-task warning", value, doc.Warnings)
		}
		for _, want := range []string{"fugaro update --base base", "fugaro image refresh"} {
			if !has(doc.Warnings, "agent.review_against_task", want) {
				t.Errorf("%s: the warning does not name %q: %+v", value, want, doc.Warnings)
			}
		}
		if has(doc.Problems, "agent.review_against_task", "") {
			t.Errorf("%s: the key was refused, and the file is valid: %+v", value, doc.Problems)
		}
	}
	if doc := validateReviewAgainstTask(t, ""); has(doc.Warnings, "agent.review_against_task", "") {
		t.Errorf("a file that writes no key was warned about: %+v", doc.Warnings)
	}
}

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
func TestUpdateGatesReviewAgainstTask(t *testing.T) {
	below, above := shiftRelease(t, reviewSpecSince, -1), shiftRelease(t, reviewSpecSince, 1)
	lc := func(ref string) *localcfg.Config {
		if ref == "" {
			return &localcfg.Config{}
		}
		return &localcfg.Config{BaseImages: map[string]string{"base": ref}}
	}
	var out, errOut bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	r := &initRun{o: &initOptions{}, cmd: cmd, w: &out}
	older := "ghcr.io/dimipaun/fugaro-base:" + below

	err := r.gateReviewAgainstTask(r.o, "acme/app", lc(older), reviewAgainstTaskSwitched(false))
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want refused", err)
	}
	for _, want := range []string{
		"fugaro.yaml's agent.review_against_task of acme/app",
		reviewAgainstTaskKnows,
		"fugaro " + reviewSpecSince + " or later",
		older + ", release " + below,
		"fugaro update --base base",
		"only if the off-switch may go with it",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want none (refused, not warned)", errOut.String())
	}
	// The key written on is the same break: the absent key means the check on,
	// so this file asked for the default and is told so.
	if err := r.gateReviewAgainstTask(r.o, "acme/app", lc(older), reviewAgainstTaskSwitched(true)); err == nil ||
		!strings.Contains(err.Error(), "the absent key means the check on") {
		t.Errorf("a file writing review_against_task: true: err = %v, want the default's own way out", err)
	}

	// The boundary, and the three states that ask nothing of the image.
	for _, ref := range []string{"ghcr.io/dimipaun/fugaro-base:" + reviewSpecSince, "ghcr.io/dimipaun/fugaro-base:" + above, ""} {
		var warn bytes.Buffer
		if err := refuseReviewAgainstTaskSkew("acme/app", reviewAgainstTaskSwitched(false), ref, &warn); err != nil || warn.Len() != 0 {
			t.Errorf("%q: err = %v, warn = %q, want neither", ref, err, warn.String())
		}
	}
	var warn bytes.Buffer
	if err := refuseReviewAgainstTaskSkew("acme/app", reviewAgainstTaskSwitched(false), "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c", &warn); err != nil {
		t.Errorf("dev base: err = %v, want a warning only", err)
	}
	if !strings.Contains(warn.String(), "not a release base image") || !strings.Contains(warn.String(), "is not checked") {
		t.Errorf("dev base: warn = %q", warn.String())
	}
	// A file that writes no key asks nothing of the image.
	for _, cfg := range []*config.Config{nil, {}} {
		var w bytes.Buffer
		if err := refuseReviewAgainstTaskSkew("acme/app", cfg, older, &w); err != nil || w.Len() != 0 {
			t.Errorf("%+v: err = %v, warn = %q, want neither", cfg, err, w.String())
		}
		if err := r.gateReviewAgainstTask(r.o, "acme/app", lc(older), cfg); err != nil {
			t.Errorf("%+v: err = %v, want none", cfg, err)
		}
	}

	// --forget and --plan-only deploy nothing, so neither is refused;
	// --print-vars is judged like a deploy and writes nothing to stdout.
	for _, o := range []*initOptions{{planOnly: true}, {forget: true}} {
		if err := (&initRun{o: o, cmd: cmd, w: &out}).gateReviewAgainstTask(o, "acme/app", lc(older), reviewAgainstTaskSwitched(false)); err != nil {
			t.Errorf("%+v: err = %v, want none", o, err)
		}
	}
	out.Reset()
	pv := &initOptions{printVars: true}
	if err := (&initRun{o: pv, cmd: cmd, w: io.Discard}).gateReviewAgainstTask(pv, "acme/app", lc(older), reviewAgainstTaskSwitched(false)); err == nil {
		t.Fatal("--print-vars: want refused")
	}
	if out.Len() != 0 {
		t.Errorf("--print-vars wrote to stdout: %q", out.String())
	}
}

// TestReviewSpecSinceHasAReleaseBullet: reviewSpecSince names 0.27.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does. The constant has two halves, and the bullet has to name both:
// the fields a launcher drops (review_spec, from_findings, own_text) and the
// repository's key a launch refuses (agent.review_against_task), with the four
// call sites of the key's gate.
func TestReviewSpecSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `reviewSpecSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no reviewSpecSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+reviewSpecSince+"\"`") {
		t.Errorf("docs/release.md's reviewSpecSince bullet does not carry the constant's release (%q)", reviewSpecSince)
	}
	for _, want := range []string{
		"agent.review_against_task", "config.RepoReviewAgainstTaskSet", "not tagged yet", "review_spec",
		"reviewSpecSkew", "checkReviewAgainstTaskImage", "checkCloneReviewAgainstTaskImage",
		"refuseReviewAgainstTaskSkew", "gateReviewAgainstTask", "reviewAgainstTaskImageWarnings",
	} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's reviewSpecSince bullet does not say %q", want)
		}
	}
	// The key has one file and not two: a bullet that sent a release looking
	// for a layer half would have it verify a predicate no gate asks — the
	// layer's own loader refuses the key long before an image is judged.
	if strings.Contains(bullet, "SetsReviewAgainstTask") || strings.Contains(bullet, "defaults.agent.review_against_task") {
		t.Errorf("docs/release.md's reviewSpecSince bullet names a layer half the key does not have: agent.review_against_task is repo-scope alone (config.Scopes)")
	}
}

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
func TestRecipesSkewRefusesEscalationOnOldImage(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	escalate, ok := recipe.CatalogText("escalate")
	if !ok {
		t.Fatal("no catalog recipe escalate")
	}
	rebase, ok := recipe.CatalogText("rebase")
	if !ok {
		t.Fatal("no catalog recipe rebase")
	}
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "escalate", Source: string(recipe.SourceCatalog), YAML: string(escalate)}}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &warn)
		return warn.String(), err
	}
	// The newest release tagged when the constructs were added: it knows every
	// other construct a recipe can carry and still refuses both.
	warn, err := check("ghcr.io/dimipaun/fugaro-base:0.22.0")
	if err == nil || !strings.Contains(err.Error(), "recipe escalate needs a job image whose runner knows recipes (fugaro 0.23.0 or later)") || ExitCode(err) != ExitUserError {
		t.Fatalf("0.22.0: warn = %q, err = %v", warn, err)
	}
	if warn != "" {
		t.Errorf("0.22.0: warning %q, want none", warn)
	}
	if warn, err := check("ghcr.io/dimipaun/fugaro-base:0.23.0"); err != nil {
		t.Fatalf("0.23.0: warn = %q, err = %v", warn, err)
	}
	warn, err = check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// The rebase step is the other construct of the same release.
	spec.Recipe = &task.Recipe{Name: "rebase", Source: string(recipe.SourceCatalog), YAML: string(rebase)}
	if _, err := check("ghcr.io/dimipaun/fugaro-base:0.22.0"); err == nil ||
		!strings.Contains(err.Error(), "recipe rebase needs a job image whose runner knows recipes (fugaro 0.23.0 or later)") {
		t.Fatalf("rebase on 0.22.0: err = %v", err)
	}
	// The name floor, and its own release: merge-judge is the third of the
	// ladder's recipes (E6), whose runner half ships a release after the two
	// constructs above, so a task naming it is held to mergeJudgeSince rather
	// than to this one — 0.22.0 is refused for the same reason, one release
	// later in the message. TestRecipesSkewRefusesMergeJudgeOnAnImageWithoutTheStep
	// is where that release and its boundary are pinned.
	spec.Recipe = &task.Recipe{Name: "merge-judge", Source: string(recipe.SourceCatalog)}
	if _, err := check("ghcr.io/dimipaun/fugaro-base:0.22.0"); err == nil ||
		!strings.Contains(err.Error(), "recipe merge-judge needs a job image whose runner knows recipes (fugaro "+mergeJudgeSince+" or later)") {
		t.Fatalf("merge-judge on 0.22.0: err = %v", err)
	}
	// A launch on a checkout: clone workflow, whose job has no derived image
	// and so no build record: the gate raises checkCloneImageSince's threshold
	// on base_images.base itself.
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:0.22.0"}
	var cloneWarn bytes.Buffer
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &cloneWarn); err == nil ||
		!strings.Contains(err.Error(), "recipe merge-judge needs a job image whose runner knows recipes (fugaro "+mergeJudgeSince+" or later)") ||
		!strings.Contains(err.Error(), "release 0.22.0") {
		t.Fatalf("clone: warn = %q, err = %v", cloneWarn.String(), err)
	}
	// A repository recipe is that repository's own file, whatever it is
	// called: it is judged by the constructs it carries, which is what the
	// rp arm of recipeSinceFor reads. Its name is deliberately not one of the
	// catalog's — one that were would still be the repository's file.
	recipeCheckout(t, f, "", map[string]string{
		".fugaro/recipes/hand-over.yaml": "version: 1\nname: hand-over\nsteps:\n  - review: { max_rounds: 1, hand_over: true }\n",
		".fugaro/recipes/plain.yaml":     "version: 1\nname: plain\nsteps:\n  - first_line: {}\n  - review: { bounce: first_line }\n",
		".fugaro/recipes/rebase.yaml":    "version: 1\nname: rebase\nsteps:\n  - first_line: {}\n  - review: { bounce: first_line }\n",
	})
	other := mustSlug("github", "acme/other")
	writeBuildRecord(t, f, other, "svc", "ghcr.io/dimipaun/fugaro-base:0.22.0")
	spec.Repo, spec.Workflow = "acme/other", "svc"
	spec.Recipe = &task.Recipe{Name: "hand-over", Source: string(recipe.SourceRepo)}
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err == nil ||
		!strings.Contains(err.Error(), "recipe hand-over needs a job image whose runner knows recipes (fugaro 0.23.0 or later)") {
		t.Fatalf("a repository recipe with hand_over: %v", err)
	}
	// The control, and the reason the gate is the constructs and not the
	// name: a repository recipe called `rebase` (or any other name) that
	// carries neither construct is judged by the constructs it does carry,
	// and 0.22.0 knows those.
	spec.Recipe.Name = "rebase"
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("a repository recipe named rebase with no rebase step: %v", err)
	}
	spec.Recipe.Name = "plain"
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("a repository recipe with no escalation construct: %v", err)
	}
	// A project recipe is neither the catalog's name nor a file in the
	// checkout: it reaches the task as embedded text, and that text is the
	// only place its constructs can be read — escalationRecipeNamed requires
	// the catalog source, and repoRecipeForGate reads a file this task never
	// named — so the embedded-text arm is what holds such a recipe to
	// escalationSince. Both constructs, since either one of them is what the
	// job image must know.
	for _, tc := range []struct{ name, yaml string }{
		{"project-hand-over", "version: 1\nname: project-hand-over\nsteps:\n  - review: { max_rounds: 1, hand_over: true }\n"},
		{"project-rebase", "version: 1\nname: project-rebase\nsteps:\n  - rebase: {}\n"},
	} {
		spec.Recipe = &task.Recipe{Name: tc.name, Source: string(recipe.SourceProject), YAML: tc.yaml}
		err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "recipe "+tc.name+" needs a job image whose runner knows recipes (fugaro 0.23.0 or later)") {
			t.Fatalf("a project recipe with %s on 0.22.0: %v", tc.name, err)
		}
	}
	// The control, as for the repository recipes above: the same source with
	// no escalation construct is judged at recipesSince, which 0.22.0 knows.
	spec.Recipe = &task.Recipe{Name: "project-plain", Source: string(recipe.SourceProject),
		YAML: "version: 1\nname: project-plain\nsteps:\n  - first_line: {}\n  - review: { bounce: first_line }\n"}
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("a project recipe with no escalation construct: %v", err)
	}
}

// TestEscalationSinceHasAReleaseBullet: escalationSince names 0.23.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestAdversarialSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release that ships hand_over and the rebase
// step, and a release that landed them elsewhere would otherwise keep refusing
// images that can run them.
func TestEscalationSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `escalationSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no escalationSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+escalationSince+"\"`") {
		t.Errorf("docs/release.md's escalationSince bullet does not carry the constant's release (%q)", escalationSince)
	}
	for _, want := range []string{"hand_over", "rebase", "not tagged yet"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's escalationSince bullet does not say %q", want)
		}
	}
}

// TestRecipesSkewRefusesMergeJudgeOnAnImageWithoutTheStep: the judge's recipe
// needs a job image whose runner holds the merge_judge step, which is a
// release later than the mode the recipe runs in (mergeJudgeSince, E6). 0.24.0
// reads mode: evaluate — the mode the judge's task carries, so the evaluate
// gate admits the launch — and refuses the step outright ("is not a step
// type"), so the run dies at bootstrap with the launch already paid for and
// nothing judged. What judges it is therefore the recipe's own constructs,
// from the text a catalog launch carries, and the catalog's name for a task
// that carries none.
func TestRecipesSkewRefusesMergeJudgeOnAnImageWithoutTheStep(t *testing.T) {
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	judge, ok := recipe.CatalogText("merge-judge")
	if !ok {
		t.Fatal("no catalog recipe merge-judge")
	}
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x",
		Recipe: &task.Recipe{Name: "merge-judge", Source: string(recipe.SourceCatalog), YAML: string(judge)}}
	check := func(baseRef string) (string, error) {
		var warn bytes.Buffer
		writeBuildRecord(t, f, appSlug, "web", baseRef)
		err := checkRecipeImage(context.Background(), env, appSlug, spec, "base", &warn)
		return warn.String(), err
	}
	// 0.24.0 is the release whose runner reads the mode this recipe runs in and
	// does not know the step it holds: the image a launch would otherwise be
	// admitted against, and the one this gate exists to refuse.
	warn, err := check("ghcr.io/dimipaun/fugaro-base:" + evaluateSince)
	if err == nil || !strings.Contains(err.Error(), "recipe merge-judge needs a job image whose runner knows recipes (fugaro "+mergeJudgeSince+" or later)") || ExitCode(err) != ExitUserError {
		t.Fatalf("%s: warn = %q, err = %v", evaluateSince, warn, err)
	}
	if warn != "" {
		t.Errorf("%s: warning %q, want none", evaluateSince, warn)
	}
	// And the release it names, where the runner holds the step.
	if warn, err := check("ghcr.io/dimipaun/fugaro-base:" + mergeJudgeSince); err != nil {
		t.Fatalf("%s: warn = %q, err = %v", mergeJudgeSince, warn, err)
	}
	// A dev base is not judged, the shape every other *Since gate has.
	warn, err = check("us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c")
	if err != nil {
		t.Fatalf("dev base: %v", err)
	}
	if !strings.Contains(warn, "not a release base image") {
		t.Errorf("dev base: warning %q, want the not-a-release note", warn)
	}
	// The name arm: the catalog's own entry named with no text, which is what
	// a hand-written task carries, has no construct for the gate to read.
	spec.Recipe = &task.Recipe{Name: "merge-judge", Source: string(recipe.SourceCatalog)}
	if _, err := check("ghcr.io/dimipaun/fugaro-base:" + evaluateSince); err == nil ||
		!strings.Contains(err.Error(), "fugaro "+mergeJudgeSince+" or later") {
		t.Fatalf("a catalog merge-judge task with no text on %s: err = %v", evaluateSince, err)
	}
	// A checkout: clone workflow has no derived image and so no build record:
	// the gate raises checkCloneImageSince's threshold on base_images.base.
	lc := *env.lc
	lc.BaseImages = map[string]string{"base": "ghcr.io/dimipaun/fugaro-base:" + evaluateSince}
	var cloneWarn bytes.Buffer
	if err := checkCloneRecipeImage(context.Background(), &lc, spec, &cloneWarn); err == nil ||
		!strings.Contains(err.Error(), "fugaro "+mergeJudgeSince+" or later") ||
		!strings.Contains(err.Error(), "release "+evaluateSince) {
		t.Fatalf("clone: warn = %q, err = %v", cloneWarn.String(), err)
	}
	// A project recipe reaches the task as embedded text and is judged by the
	// construct in it, whatever its name.
	other := mustSlug("github", "acme/other")
	writeBuildRecord(t, f, other, "svc", "ghcr.io/dimipaun/fugaro-base:"+evaluateSince)
	spec.Repo, spec.Workflow = "acme/other", "svc"
	spec.Recipe = &task.Recipe{Name: "project-judge", Source: string(recipe.SourceProject),
		YAML: "version: 1\nname: project-judge\nmode: evaluate\nsteps:\n  - merge_judge: {}\n"}
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err == nil ||
		!strings.Contains(err.Error(), "recipe project-judge needs a job image whose runner knows recipes (fugaro "+mergeJudgeSince+" or later)") {
		t.Fatalf("a project recipe holding the judge step: %v", err)
	}
	// A repository recipe is that repository's own file: its construct is read
	// from the checkout, the rp arm of recipeSinceFor.
	recipeCheckout(t, f, "", map[string]string{
		".fugaro/recipes/judge.yaml": "version: 1\nname: judge\nmode: evaluate\nsteps:\n  - merge_judge: {}\n",
	})
	spec.Recipe = &task.Recipe{Name: "judge", Source: string(recipe.SourceRepo)}
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err == nil ||
		!strings.Contains(err.Error(), "recipe judge needs a job image whose runner knows recipes (fugaro "+mergeJudgeSince+" or later)") {
		t.Fatalf("a repository recipe holding the judge step: %v", err)
	}
	// The control, and the reason the gate is the step and not the mode: an
	// evaluate recipe that holds no judge step is judged at recipesSince, which
	// 0.24.0 knows — the mode is its own gate (evaluateSince) and this one is
	// the step's.
	spec.Recipe = &task.Recipe{Name: "project-plain-judge", Source: string(recipe.SourceProject),
		YAML: "version: 1\nname: project-plain-judge\nmode: evaluate\nsteps:\n  - " + string(evaluateFixtureKind) + ": {}\n"}
	if err := checkRecipeImage(context.Background(), env, other, spec, "base", &bytes.Buffer{}); err != nil {
		t.Fatalf("an evaluate recipe with no judge step: %v", err)
	}
}

// TestMergeJudgeSinceHasAReleaseBullet: mergeJudgeSince names 0.25.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does (TestEvaluateSinceHasAReleaseBullet). Nothing else ties the
// number the gate accepts to the release whose runner holds the merge_judge
// step, and a release that landed the step elsewhere would otherwise keep
// refusing images that have it.
func TestMergeJudgeSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `mergeJudgeSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no mergeJudgeSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+mergeJudgeSince+"\"`") {
		t.Errorf("docs/release.md's mergeJudgeSince bullet does not carry the constant's release (%q)", mergeJudgeSince)
	}
	for _, want := range []string{"not tagged yet", "merge_judge", "mode: evaluate", "evaluateSince", "recipeSinceFor"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's mergeJudgeSince bullet does not say %q", want)
		}
	}
	// The constant names the release whose runner holds the step, and the
	// bullet has to say so: a bullet that promised the mode alone would have a
	// release verify against an image that reads mode: evaluate and refuses
	// the recipe carrying it.
	if !strings.Contains(bullet, "E6") {
		t.Errorf("docs/release.md's mergeJudgeSince bullet does not name the runner half the release must carry")
	}
	// The bullet carries both halves of the release's gate, and a release that
	// verified the step alone would ship the craft key ungated: the second gate
	// is the half the v0.25.0 note invites an operator to write.
	for _, want := range []string{"agent.crafts.merge-judge", "defaults.agent.crafts.merge-judge", "checkMergeJudgeCraftImage", "checkCloneMergeJudgeCraftImage", "freshLaunchGates"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's mergeJudgeSince bullet does not say %q", want)
		}
	}
}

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
func TestMergeJudgeCraftSinceRefusesAnOlderImage(t *testing.T) {
	f := newCloudFixture(t)
	older := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, mergeJudgeSince, -1)
	configSkewCheckout(t, f, mergeJudgeCraftSkewHead+configSkewWorkflow)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", older)
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"fugaro.yaml's agent.crafts.merge-judge of acme/other",
		"knows the merge judge's craft (agent.crafts.merge-judge)",
		"fugaro " + mergeJudgeSince + " or later",
		older + ", release " + shiftRelease(t, mergeJudgeSince, -1),
		imageGateRemedy,
		"; or remove agent.crafts.merge-judge from fugaro.yaml",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none", n)
	}
}

// TestMergeJudgeCraftSinceAllowsTheReleaseItself: the boundary is the
// constant's own — one release below is refused, the constant's release and one
// above launch — and a configuration that writes no judge craft is never held
// to it, which is the shape every other key's gate has. The control is also the
// gate's scope: the four other crafts are 0.24.0's keys, so a file that writes
// them is admitted on the image below.
func TestMergeJudgeCraftSinceAllowsTheReleaseItself(t *testing.T) {
	below, above := shiftRelease(t, mergeJudgeSince, -1), shiftRelease(t, mergeJudgeSince, 1)
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{below, true},
		{mergeJudgeSince, false},
		{above, false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			configSkewCheckout(t, f, mergeJudgeCraftSkewHead+configSkewWorkflow)
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+c.rel)
			_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
		})
	}
	t.Run("a file that writes no judge craft", func(t *testing.T) {
		f := newCloudFixture(t)
		configSkewCheckout(t, f, configSkewHead+configSkewWorkflow)
		writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+below)
		if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
			t.Fatalf("err = %v, want launched: the gate is the key's", err)
		}
	})
	t.Run("a file that writes the other four crafts", func(t *testing.T) {
		f := newCloudFixture(t)
		configSkewCheckout(t, f, "version: 1\nproject: aurora\ngit: { provider: github, base_branch: develop }\nagent: { auth: api-key, crafts: { coder: {}, review: {}, senior-review: {}, security-review: {} } }\n"+configSkewWorkflow)
		writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+below)
		if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
			t.Fatalf("err = %v, want launched: 0.24.0's runner decodes the four crafts it shipped", err)
		}
	})
}

// TestRunRefusesTheLayersMergeJudgeCraftOnAnOlderBaseImage: the key's other home
// is the project layer, and the subject says so — that key is the operator's to
// remove and it breaks every repository of the project whose job image is
// older, while the repository's own file says nothing about it. The layer
// writes the key with nothing under it, so a gate that read the resolved craft
// would launch a run that dies at bootstrap on a line the operator did write.
func TestRunRefusesTheLayersMergeJudgeCraftOnAnOlderBaseImage(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, mergeJudgeCraftSkewLayer)
	dir := layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	commitRef(t, dir, "main")
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, "ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, mergeJudgeSince, -1))
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"the project layer's defaults.agent.crafts.merge-judge (read for acme/other)",
		"knows the merge judge's craft (the project layer's defaults.agent.crafts.merge-judge)",
		imageGateRemedy,
		"remove defaults.agent.crafts.merge-judge from the project layer",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "fugaro.yaml's agent.crafts.merge-judge") {
		t.Errorf("the refusal blames the repository's file, which writes no judge craft: %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestRunRefusesMergeJudgeCraftOnACloneWorkflowsOlderBaseImage: a checkout:
// clone workflow's job has no derived image and so no build record to judge, so
// the gate judges base_images.base's own release (checkCloneImageSince) and
// names the fix that image has — fugaro update --base base — rather than an
// image refresh of a workflow that is never built. The boundary is the
// constant's own, as it is on the built-image route.
func TestRunRefusesMergeJudgeCraftOnACloneWorkflowsOlderBaseImage(t *testing.T) {
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{shiftRelease(t, mergeJudgeSince, -1), true},
		{mergeJudgeSince, false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			base := "ghcr.io/dimipaun/fugaro-base:" + c.rel
			f.appendConfig(t, "base_images: {base: "+base+"}\n")
			configSkewCheckout(t, f, mergeJudgeCraftSkewHead+
				"workflows:\n  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n")
			_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"fugaro.yaml's agent.crafts.merge-judge of acme/other",
				"knows the merge judge's craft (agent.crafts.merge-judge)",
				"Run fugaro update --base base",
				base,
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Fatalf("%d executions, want none", n)
			}
		})
	}
}

// TestPairImageWhy: a pair is dropped when either judge of the job image — the
// installation's base image or the base its build record was built FROM —
// predates abSince, and sampled on when neither can show a release at all.
func TestPairImageWhy(t *testing.T) {
	const base = "ghcr.io/dimipaun/fugaro-base:"
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	for _, tc := range []struct{ name, baseImage, recordRef, want string }{
		{"no judge can date the image", "", "-", ""},
		{"old base image", base + "0.13.9", "-", pairOldImage},
		{"base image at abSince", base + abSince, "-", ""},
		{"old record base", "", base + "0.13.9", pairOldImage},
		{"record base at abSince", "", base + abSince, ""},
		{"record base is a dev build", "", "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c", ""},
		{"record names no base", "", "", ""},
		{"current base, old record", base + abSince, base + "0.13.9", pairOldImage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			env := fileEnv(t, f)
			if tc.baseImage != "" {
				env.lc.BaseImages = map[string]string{config.BaseKind: tc.baseImage}
			}
			if tc.recordRef != "-" {
				writeBuildRecord(t, f, appSlug, "web", tc.recordRef)
			}
			if got := pairImageWhy(context.Background(), env, appSlug, spec); got != tc.want {
				t.Fatalf("pairImageWhy = %q, want %q", got, tc.want)
			}
		})
	}
}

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
func TestVisionSinceRefusesAnOlderImage(t *testing.T) {
	f := newCloudFixture(t)
	older := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, visionSince, -1)
	configSkewCheckout(t, f, visionSkewHead+configSkewWorkflow)
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", older)
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"fugaro.yaml's agent.models.vision of acme/other",
		"knows the vision slot (agent.models.vision)",
		"fugaro " + visionSince + " or later",
		older + ", release " + shiftRelease(t, visionSince, -1),
		imageGateRemedy,
		"; or remove agent.models.vision from fugaro.yaml",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions, want none", n)
	}
}

// TestVisionSinceAllowsTheReleaseItself: the boundary is the constant's own —
// one release below is refused, the constant's release and one above launch —
// and a configuration that writes no vision slot is never held to it, which is
// the shape every other key's gate has (a file that writes nothing asks the
// older runner for nothing).
func TestVisionSinceAllowsTheReleaseItself(t *testing.T) {
	below, above := shiftRelease(t, visionSince, -1), shiftRelease(t, visionSince, 1)
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{below, true},
		{visionSince, false},
		{above, false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			configSkewCheckout(t, f, visionSkewHead+configSkewWorkflow)
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+c.rel)
			_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
		})
	}
	t.Run("a file that writes no vision slot", func(t *testing.T) {
		f := newCloudFixture(t)
		configSkewCheckout(t, f, configSkewHead+configSkewWorkflow)
		writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+below)
		if _, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task"); err != nil {
			t.Fatalf("err = %v, want launched: the gate is the key's", err)
		}
	})
}

// TestRunRefusesTheLayersVisionOnAnOlderBaseImage: the key's other home is the
// project layer, and the subject says so — that key is the operator's to remove
// and it breaks every repository of the project whose job image is older, while
// the repository's own file says nothing about it. The layer writes the key
// with nothing under it, so a gate that read the resolved slot or the layer's
// SetsDefault would launch a run that dies at bootstrap on a line the operator
// did write.
func TestRunRefusesTheLayersVisionOnAnOlderBaseImage(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, visionSkewLayer)
	dir := layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	commitRef(t, dir, "main")
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, "ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, visionSince, -1))
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused", err)
	}
	for _, want := range []string{
		"the project layer's defaults.agent.models.vision (read for acme/other)",
		"knows the vision slot (the project layer's defaults.agent.models.vision)",
		imageGateRemedy,
		"remove defaults.agent.models.vision from the project layer",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v lacks %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "fugaro.yaml's agent.models.vision") {
		t.Errorf("the refusal blames the repository's file, which writes no vision slot: %v", err)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Fatalf("%d executions, want none", n)
	}
}

// TestRunRefusesVisionOnACloneWorkflowsOlderBaseImage: a checkout: clone
// workflow's job has no derived image and so no build record to judge, so the
// gate judges base_images.base's own release (checkCloneImageSince) and names
// the fix that image has — fugaro update --base base — rather than an image
// refresh of a workflow that is never built. The boundary is the constant's
// own, as it is on the built-image route: one release below is refused, the
// constant's release launches.
func TestRunRefusesVisionOnACloneWorkflowsOlderBaseImage(t *testing.T) {
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{shiftRelease(t, visionSince, -1), true},
		{visionSince, false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			base := "ghcr.io/dimipaun/fugaro-base:" + c.rel
			f.appendConfig(t, "base_images: {base: "+base+"}\n")
			configSkewCheckout(t, f, visionSkewHead+
				"workflows:\n  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n")
			_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"fugaro.yaml's agent.models.vision of acme/other",
				"knows the vision slot (agent.models.vision)",
				"Run fugaro update --base base",
				base,
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Fatalf("%d executions, want none", n)
			}
		})
	}
}

// TestVisionSinceIsTheReleaseTheDocsName holds visionSince to the readers that
// state its number: docs/release.md's Before-you-tag bullet and the
// descriptions of the schemas both new members live in — the vision slot in
// project-layer.schema.json (the repository's own file carries none from
// release B on: the key is the project's, D3237), and the two members' rows in
// settings.schema.json, V1's key and V2's price member. It is the
// planningSince test's shape, and it is what makes a release verify the number
// against the tag it cuts: every other reader moves with the constant and stays
// green at any number.
func TestVisionSinceIsTheReleaseTheDocsName(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `visionSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no visionSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+visionSince+"\"`") {
		t.Errorf("docs/release.md's visionSince bullet does not carry the constant's release (%q)", visionSince)
	}
	// The two members shipped in tag v0.23.0, so the bullet names that tag and
	// not a number still to be cut: a later number refuses a 0.23.0 or 0.24.0
	// image whose readers do know the key.
	for _, want := range []string{"agent.models.vision", "defaults.agent.models.vision", "image_tokens", "checkVisionImage", "checkCloneVisionImage", "policyImageTokensRefusal", "v0.23.0"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's visionSince bullet does not say %q", want)
		}
	}
	if strings.Contains(bullet, "not tagged yet") {
		t.Errorf("docs/release.md's visionSince bullet calls the release uncut, and %s is the tag that carries both members: the number is a cut one", visionSince)
	}
	// The repository's own schema carries no vision slot from release B on:
	// agent.models is the project's whole (D3237), so the file that writes one
	// is refused by the member's absence, and there is no row left in it to
	// state the release the key ships in.
	if strings.Contains(readDoc(t, "schemas/fugaro.schema.json"), "vision") {
		t.Error("schemas/fugaro.schema.json names a vision slot: the key is the project's from release B on (D3237), and a repository's file writes no agent.models at all")
	}
	// The schemas' own rows: the slot's line in the layer an operator writes it
	// in from release B on, and the two registry rows settings.schema.json
	// carries — a row block rather than a line, since a row's key, default and
	// description are three lines of the unrolled document.
	for _, tc := range []struct{ file, anchor, want string }{
		{"schemas/project-layer.schema.json", `"vision": { "type": "string", "maxLength": 100`, "refuses the key"},
		{"schemas/settings.schema.json", `"agent.models.vision": {`, "refuses the key"},
		{"schemas/settings.schema.json", `"layer.defaults.agent.models.vision": {`, "refuses the key"},
		{"schemas/settings.schema.json", `"model_prices.*.image_tokens": {`, "refuses the member"},
	} {
		lines := strings.Split(readDoc(t, tc.file), "\n")
		at := -1
		for i, l := range lines {
			if strings.Contains(l, tc.anchor) {
				at = i
				break
			}
		}
		if at < 0 {
			t.Errorf("%s: no row carries %q", tc.file, tc.anchor)
			continue
		}
		end := min(at+4, len(lines))
		row := strings.Join(lines[at:end], "\n")
		if want := "Fugaro before " + visionSince + " " + tc.want; !strings.Contains(row, want) {
			t.Errorf("%s's %q row does not say %q:\n%s", tc.file, tc.anchor, want, row)
		}
	}
}

// workspaceBeatSkewLayer is a project layer that writes
// defaults.agent.workspace_beat, the layer's half of the keep-warm beat's
// switch, as the text says it: what an older runner's decoder refuses is the
// key, whatever it holds, so `null` is a layer this test asks about exactly as
// `false` is.
func workspaceBeatSkewLayer(t *testing.T, written string) *config.ProjectLayer {
	t.Helper()
	l, ps := config.ParseProjectLayer([]byte("version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  agent: { workspace_beat: "+written+" }\n"),
		config.LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	// The premise: the gate reads the key being written and not the value it
	// holds, so the layer reports it set whatever it is written as — the
	// switch on, the switch off, and the null a resolved-value test would read
	// as no key.
	if !l.SetsWorkspaceBeat() {
		t.Fatalf("the layer writing workspace_beat: %s does not report the key as set", written)
	}
	return l
}

// TestUpdateRepoRefusesWorkspaceBeatOnAnOlderBaseImage is workspaceBeatSince's
// fugaro update --repo gate, the same shape as stopFractionSince's: both files
// a run decodes are strict, so a runner older than the release that reads the
// key dies at bootstrap after the launch was paid for, and the converge
// refuses to deploy a job that would. The boundary is the constant's own: one
// release below is refused, the constant and one above pass, a base that is
// not a release only warns, and no file writing the key asks nothing of the
// image.
//
// The repository half is judged through RepoWorkspaceBeatSet, so a file
// writing true — the default, which asks for nothing the release below does
// not already do — is refused exactly as one writing false, and a repository
// that writes no key asks nothing of the image.
func TestUpdateRepoRefusesWorkspaceBeatOnAnOlderBaseImage(t *testing.T) {
	below, above := shiftRelease(t, workspaceBeatSince, -1), shiftRelease(t, workspaceBeatSince, 1)
	older := "ghcr.io/dimipaun/fugaro-base:" + below
	lc := func(ref string) *localcfg.Config {
		if ref == "" {
			return &localcfg.Config{}
		}
		return &localcfg.Config{BaseImages: map[string]string{"base": ref}}
	}
	var out, errOut bytes.Buffer
	cmd := NewRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	r := &initRun{o: &initOptions{}, cmd: cmd, w: &out}

	for _, c := range []struct {
		name    string
		cfg     *config.Config
		subject string
		alt     string
		absent  string
	}{
		{"the repository's own file", &config.Config{RepoWorkspaceBeatSet: true},
			"fugaro.yaml's agent.workspace_beat of acme/app",
			"remove agent.workspace_beat from fugaro.yaml",
			"the project layer's defaults.agent.workspace_beat"},
		{"the layer alone", &config.Config{Layer: workspaceBeatSkewLayer(t, "false")},
			"the project layer's defaults.agent.workspace_beat (read for acme/app)",
			"remove defaults.agent.workspace_beat from the project layer and publish it again",
			"fugaro.yaml's agent.workspace_beat"},
		// The key is what an older runner's decoder refuses, so the layer that
		// writes it as null — the one asking for the default and nothing else —
		// is converged onto an image that reads it exactly as the layer writing
		// false is. SetsDefault answers false for a null, which is why the gate
		// reads the layer's own key-presence answer.
		{"the layer's key written null", &config.Config{Layer: workspaceBeatSkewLayer(t, "null")},
			"the project layer's defaults.agent.workspace_beat (read for acme/app)",
			"remove defaults.agent.workspace_beat from the project layer and publish it again",
			"fugaro.yaml's agent.workspace_beat"},
		{"both files", &config.Config{RepoWorkspaceBeatSet: true, Layer: workspaceBeatSkewLayer(t, "false")},
			"fugaro.yaml's agent.workspace_beat and the project layer's defaults.agent.workspace_beat of acme/app",
			"remove the key from fugaro.yaml and remove defaults.agent.workspace_beat from the project layer and publish it again",
			""},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := r.gateWorkspaceBeat(r.o, "acme/app", lc(older), c.cfg)
			if err == nil || ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want refused", err)
			}
			for _, want := range []string{
				c.subject,
				"fugaro " + workspaceBeatSince + " or later",
				older + ", release " + below,
				"fugaro update --base base",
				c.alt,
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if c.absent != "" && strings.Contains(err.Error(), c.absent) {
				t.Errorf("the refusal names %q, a file that writes nothing here: %v", c.absent, err)
			}
			if errOut.Len() != 0 {
				t.Errorf("stderr = %q, want none (refused, not warned)", errOut.String())
			}
		})
	}

	// The boundary, and the two states that ask nothing of the image.
	for _, ref := range []string{"ghcr.io/dimipaun/fugaro-base:" + workspaceBeatSince, "ghcr.io/dimipaun/fugaro-base:" + above} {
		var warn bytes.Buffer
		if err := refuseWorkspaceBeatSkew("acme/app", true, false, ref, &warn); err != nil || warn.Len() != 0 {
			t.Errorf("%q: err = %v, warn = %q, want neither", ref, err, warn.String())
		}
	}
	for _, c := range []struct {
		name                string
		fromRepo, fromLayer bool
		ref                 string
	}{
		{"no file writes the key", false, false, older},
		{"no base image at all", true, false, ""},
	} {
		var warn bytes.Buffer
		if err := refuseWorkspaceBeatSkew("acme/app", c.fromRepo, c.fromLayer, c.ref, &warn); err != nil || warn.Len() != 0 {
			t.Errorf("%s: err = %v, warn = %q, want neither", c.name, err, warn.String())
		}
	}
	var warn bytes.Buffer
	if err := refuseWorkspaceBeatSkew("acme/app", true, false, "us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-1a2b3c", &warn); err != nil {
		t.Errorf("dev base: err = %v, want a warning only", err)
	}
	if !strings.Contains(warn.String(), "not a release base image") || !strings.Contains(warn.String(), "is not checked") {
		t.Errorf("dev base: warn = %q", warn.String())
	}

	// A configuration that writes no key at all asks nothing of the image —
	// nil, an empty config, a layer with nothing in it, and a layer that
	// writes the sibling agent knobs instead.
	other := jobsSkewLayerWith(t, "defaults: { agent: { review_rounds: 3 } }\n")
	for _, cfg := range []*config.Config{nil, {}, {Layer: &config.ProjectLayer{}}, {Layer: other}} {
		if cfg != nil && cfg.Layer != nil && cfg.Layer.SetsWorkspaceBeat() {
			t.Fatalf("%+v: the premise is a configuration that writes no key", cfg)
		}
		if err := r.gateWorkspaceBeat(r.o, "acme/app", lc(older), cfg); err != nil {
			t.Errorf("%+v: err = %v, want none", cfg, err)
		}
	}

	// --forget and --plan-only deploy nothing, so neither is refused;
	// --print-vars is judged like a deploy and writes nothing to stdout.
	gated := &config.Config{RepoWorkspaceBeatSet: true}
	for _, o := range []*initOptions{{planOnly: true}, {forget: true}} {
		if err := (&initRun{o: o, cmd: cmd, w: &out}).gateWorkspaceBeat(o, "acme/app", lc(older), gated); err != nil {
			t.Errorf("%+v: err = %v, want none", o, err)
		}
	}
	out.Reset()
	pv := &initOptions{printVars: true}
	if err := (&initRun{o: pv, cmd: cmd, w: io.Discard}).gateWorkspaceBeat(pv, "acme/app", lc(older), gated); err == nil {
		t.Fatal("--print-vars: want refused")
	}
	if out.Len() != 0 {
		t.Errorf("--print-vars wrote to stdout: %q", out.String())
	}
}

// TestValidateWarnsThatWorkspaceBeatNeedsEveryJobImage: the file is valid —
// the skew is the installation's, not the file's — so fugaro validate warns
// rather than refusing, the shape stopFractionImageWarnings has, and names
// both ways to move an image (the installation's base, and a workflow's own).
// The key written true counts: it is the line an older runner refuses,
// whatever it says.
func TestValidateWarnsThatWorkspaceBeatNeedsEveryJobImage(t *testing.T) {
	for _, lines := range []string{"  workspace_beat: false\n", "  workspace_beat: true\n"} {
		doc := validateStopFraction(t, lines)
		if !has(doc.Warnings, "agent.workspace_beat", "needs fugaro "+workspaceBeatSince) {
			t.Errorf("%q: warnings = %+v, want the keep-warm beat's warning", lines, doc.Warnings)
		}
		for _, want := range []string{"fugaro update --base base", "fugaro image refresh"} {
			if !has(doc.Warnings, "agent.workspace_beat", want) {
				t.Errorf("%q: the warning does not name %q: %+v", lines, want, doc.Warnings)
			}
		}
	}
	// A file that writes no key asks nothing of the image, and the warning is
	// not this key's: the beat's switch is absent and on.
	for _, lines := range []string{"", "  review_rounds: 3\n"} {
		doc := validateStopFraction(t, lines)
		if has(doc.Warnings, "agent.workspace_beat", "needs fugaro") {
			t.Errorf("%q: warnings = %+v, want none about the keep-warm beat", lines, doc.Warnings)
		}
	}
}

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
func TestWorkspaceBeatKeyGatedOnImage(t *testing.T) {
	for _, c := range []struct {
		rel     string
		refused bool
	}{
		{shiftRelease(t, workspaceBeatSince, -1), true},
		{workspaceBeatSince, false},
		{shiftRelease(t, workspaceBeatSince, 1), false},
	} {
		t.Run(c.rel, func(t *testing.T) {
			f := newCloudFixture(t)
			configSkewCheckout(t, f, configSkewWorkspaceBeat("false")+configSkewWorkflow)
			writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+c.rel)
			_, _, err := execute(t, "run", "--run-id", "20261120-100000-abcd", "A task")
			if !c.refused {
				if err != nil {
					t.Fatalf("release %s: err = %v, want launched", c.rel, err)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("err = %v, want the launch refused", err)
			}
			for _, want := range []string{
				"fugaro.yaml's agent.workspace_beat of acme/other",
				"needs a job image whose runner knows " + workspaceBeatKnows(true, false),
				"fugaro " + workspaceBeatSince + " or later",
				"ghcr.io/dimipaun/fugaro-base:" + c.rel + ", release " + c.rel,
				imageGateRemedy,
				"; or remove agent.workspace_beat from fugaro.yaml",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%v lacks %q", err, want)
				}
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions, want none", n)
			}
		})
	}
	// The key is judged as text and not as a value: `workspace_beat: true` is
	// the default — the beat on, which is what the release below does by having
	// no beat at all — and it is refused exactly as false is.
	t.Run("the switch written on", func(t *testing.T) {
		f := newCloudFixture(t)
		dir := configSkewCheckout(t, f, configSkewWorkspaceBeat("true")+configSkewWorkflow)
		writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", "ghcr.io/dimipaun/fugaro-base:"+shiftRelease(t, workspaceBeatSince, -1))
		_, _, err := execute(t, "run", "--run-id", "20261120-100000-abcd", "A task")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the launch refused", err)
		}
		if !strings.Contains(err.Error(), "fugaro.yaml's agent.workspace_beat of acme/other") {
			t.Errorf("%v lacks the key's own subject", err)
		}
		// The same image, the same repository, a file that writes no key:
		// nothing to gate, which is the way out the refusal names.
		testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": configSkewHead + configSkewWorkflow})
		commitRef(t, dir, "develop")
		if _, _, err := execute(t, "run", "--run-id", "20261120-100000-abce", "A task"); err != nil {
			t.Fatalf("a file that writes no agent.workspace_beat must not be gated on workspaceBeatSince: %v", err)
		}
	})
	// The layer's half: the key travels inside the task (task.Spec.ProjectLayer),
	// so a launch reads it from there when it can read no file of the
	// repository's — and every repository of the project dies at bootstrap on
	// it, which is why the gate judges the layer the run will read.
	t.Run("the project layer's key", func(t *testing.T) {
		f := newCloudFixture(t)
		isolateCache(t)
		older := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, workspaceBeatSince, -1)
		publishedLayer(t, f, layerWithRoles("workspace_beat: false"))
		dir := layerCheckout(t, f, minimalAnchored)
		registerOtherLocally(t, f)
		commitRef(t, dir, "main")
		writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, older)
		_, _, err := execute(t, "run", "--run-id", "20261120-100000-abcf", "A task")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the launch refused", err)
		}
		for _, want := range []string{
			"the project layer's defaults.agent.workspace_beat (read for acme/other)",
			"needs a job image whose runner knows " + workspaceBeatKnows(false, true),
			older,
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the layer's half: %v lacks %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "fugaro.yaml's agent.workspace_beat") {
			t.Errorf("the refusal blames the repository's file, which writes no key: %v", err)
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none", n)
		}
	})
	// A checkout: clone workflow has no build record: its gate is the
	// installation's own base image (checkCloneWorkspaceBeatImage), and the key
	// is the same break there.
	t.Run("a checkout: clone workflow", func(t *testing.T) {
		f := newCloudFixture(t)
		older := "ghcr.io/dimipaun/fugaro-base:" + shiftRelease(t, workspaceBeatSince, -1)
		f.appendConfig(t, "base_images: {base: "+older+"}\n")
		configSkewCheckout(t, f, configSkewWorkspaceBeat("false")+
			"workflows:\n  svc: { checkout: clone, commands: { build: sh build.sh, test: sh test.sh } }\n")
		_, _, err := execute(t, "run", "--run-id", "20261120-100000-abce", "A task")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the launch refused", err)
		}
		for _, want := range []string{
			"fugaro.yaml's agent.workspace_beat of acme/other",
			"needs a job image whose runner knows " + workspaceBeatKnows(true, false),
			older,
			"fugaro update --base base",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v lacks %q", err, want)
			}
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none", n)
		}
	})
}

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
func TestWorkspaceBeatSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `workspaceBeatSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no workspaceBeatSince bullet: the checklist is where a release verifies the constant")
	}
	if !strings.Contains(bullet, "currently `\""+workspaceBeatSince+"\"`") {
		t.Errorf("docs/release.md's workspaceBeatSince bullet does not carry the constant's release (%q)", workspaceBeatSince)
	}
	for _, want := range []string{"agent.workspace_beat", "not tagged yet", "config.RepoWorkspaceBeatSet", "ProjectLayer.SetsWorkspaceBeat"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's workspaceBeatSince bullet does not say %q", want)
		}
	}
	// The layer's half is the predicate both call sites ask, and the bullet has
	// to name that one: workspaceBeatSources and gateWorkspaceBeat read
	// SetsWorkspaceBeat, which counts a key written as null where SetsDefault
	// answers false for it.
	if strings.Contains(bullet, "SetsDefault") {
		t.Errorf("docs/release.md's workspaceBeatSince bullet names SetsDefault, which is not the predicate the gate asks: a layer that writes the key as null sets it and SetsDefault answers false for it")
	}
}

// TestWorkspaceBeatSinceIsTheReleaseTheDocsName: the key's own documentation
// names the release the gate holds the job image to — the schema's sentence,
// which a reader of fugaro.yaml and of the layer sees, and internal/config's
// for the layer's field. A reader told to upgrade for a release that does not
// read the key moves an image for nothing, and one told nothing meets the
// bootstrap failure the gate exists to prevent.
func TestWorkspaceBeatSinceIsTheReleaseTheDocsName(t *testing.T) {
	repoSchema, layerSchema := readDoc(t, "schemas/fugaro.schema.json"), readDoc(t, "schemas/project-layer.schema.json")
	layer := readDoc(t, "internal/config/layer.go")
	for _, c := range []struct {
		what string
		doc  string
		want string
	}{
		{"fugaro.yaml's schema, agent.workspace_beat", repoSchema, "Needs fugaro " + workspaceBeatSince},
		{"the layer schema's agent.workspace_beat", layerSchema, "Needs fugaro " + workspaceBeatSince},
		{"internal/config's LayerAgent.WorkspaceBeat", layer, "Fugaro before " + workspaceBeatSince + " refuses the key"},
	} {
		if !strings.Contains(c.doc, c.want) {
			t.Errorf("%s does not name the release the key ships in: want %q", c.what, c.want)
		}
	}
}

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
func TestIdentitySinceRefusesAnOlderImage(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x"}
	older := shiftRelease(t, identitySince, -1)

	f := newCloudFixture(t)
	strictIdentityGate(t)
	env := fileEnv(t, f)
	writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+older)
	err := env.identityGate(context.Background(), appSlug, spec, "base", false, io.Discard)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v, want the launch refused on a job image older than %s", err, identitySince)
	}
	for _, want := range []string{
		identitySubject,
		"needs a job image whose runner knows " + identityKnows,
		"fugaro " + identitySince + " or later",
		"was built from base image ghcr.io/dimipaun/fugaro-base:" + older + ", release " + older,
		imageGateRemedy + ", in your own terminal window (never in a coding agent's session",
		"its images stage verifies this release's base base image, pins it by digest through the installation's remote repository and rebuilds the workflow's image",
		causeMarkerJobImage,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}

	for _, rel := range []string{identitySince, shiftRelease(t, identitySince, 1)} {
		t.Run("a job image at "+rel, func(t *testing.T) {
			f := newCloudFixture(t)
			env := fileEnv(t, f)
			writeBuildRecord(t, f, appSlug, "web", "ghcr.io/dimipaun/fugaro-base:"+rel)
			if err := env.identityGate(context.Background(), appSlug, spec, "base", false, io.Discard); err != nil {
				t.Fatalf("a job image whose runner knows the claim was refused: %v", err)
			}
		})
	}

	// A checkout: clone workflow has no build record to judge: its gate is the
	// installation's own base image, through checkCloneImageSince, and the
	// boundary is the same one.
	t.Run("a checkout: clone workflow", func(t *testing.T) {
		f := newCloudFixture(t)
		f.appendConfig(t, "base_images: {base: ghcr.io/dimipaun/fugaro-base:"+older+"}\n")
		env := fileEnv(t, f)
		err := env.identityGate(context.Background(), appSlug, spec, "base", true, io.Discard)
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v, want the checkout: clone launch refused", err)
		}
		for _, want := range []string{identityKnows, "fugaro update --base base"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the clone refusal does not name %q: %v", want, err)
			}
		}
	})
}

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
func TestIdentitySinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `identitySince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no identitySince bullet: the checklist is where a release verifies the constant, and this constant names a release two minors past the one this tree makes")
	}
	if !strings.Contains(bullet, "currently `\""+identitySince+"\"`") {
		t.Errorf("docs/release.md's identitySince bullet does not carry the constant's release (%q)", identitySince)
	}
	for _, want := range []string{"FUGARO_IDENTITY_TICKET", "only for a launch that holds a ticket", "release A", "0.27.0", "refuses too late"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's identitySince bullet does not say %q", want)
		}
	}
}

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
func TestLaunchRefusesImageBelowNameFetch(t *testing.T) {
	const atFetch = "ghcr.io/dimipaun/fugaro-base:" + vaultSince
	const atName = "ghcr.io/dimipaun/fugaro-base:" + vaultNameSince
	for _, tc := range []struct {
		name    string
		yaml    string
		base    string
		block   string
		mode    string
		ready   bool
		refused bool
	}{
		{"a switched repository whose workflow declares a secret, on the image that fetches by container", vaultLaunchYAML, atFetch, proxiedBlock, "enforce", true, true},
		{"the workflow declares no secret", apiKeyLaunchYAML, atFetch, proxiedBlock, "enforce", true, false},
		{"the job image is at the by-name fetch's release", vaultLaunchYAML, atName, proxiedBlock, "enforce", true, false},
		{"the job image is a release after the by-name fetch's", vaultLaunchYAML, "ghcr.io/dimipaun/fugaro-base:0.31.0", proxiedBlock, "enforce", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchBudget(t, "enforce")
			strictServedGates(t)
			if tc.block != "" {
				f.appendConfig(t, tc.block)
			}
			publishPolicy(t, f, cascadePolicyWithMode(tc.mode))
			projectJobCheckoutYAML(t, tc.yaml)
			writeBuildRecord(t, f.cloudFixture, appSlug, "web", tc.base)
			_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", budgetRun, "Add a feature")
			switch {
			case tc.refused && err == nil:
				t.Fatal("a repository whose workflow secrets are fetched by name was launched onto a job image whose runner asks the version-1 way: the container it names is the project copy this release no longer derives, so the run would stop at bootstrap over a declared secret it has no value for (IS2, D3324)")
			case tc.refused:
				for _, want := range []string{vaultNameSince, "brokered by name", "by-name fetch", "fugaro update"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not name %q: %v", want, err)
					}
				}
				if launchedAny(f) {
					t.Error("the refused launch started an execution")
				}
				if storedTaskFor(t, f.cloudFixture, appSlug) {
					t.Error("the refused launch stored a task")
				}
			case !tc.refused && err != nil && imageGateOnly(err, tc.base):
				return
			case !tc.refused && err != nil:
				t.Fatalf("a launch this gate does not judge was refused: %v", err)
			case !launchedAny(f):
				t.Error("a launch this gate does not judge started no execution")
			}
		})
	}
}

// TestVaultNameGateLeavesAReviewLaunchAlone: a review launch is not judged by
// IS2's gate either, for vaultGate's reason — a review run does not run on the
// repository's own job at all but on the review-only variant, whose container
// mounts nothing and is told the service's address by its own deployment (O1).
// The pair is the same call twice with the mode moved, so the two gates'
// conditions cannot come apart.
func TestVaultNameGateLeavesAReviewLaunchAlone(t *testing.T) {
	const atFetch = "ghcr.io/dimipaun/fugaro-base:" + vaultSince
	f := newLaunchBudget(t, "enforce")
	strictServedGates(t)
	f.appendConfig(t, proxiedBlock)
	publishPolicy(t, f, cascadePolicyWithMode("enforce"))
	projectJobCheckoutYAML(t, vaultLaunchYAML)
	writeBuildRecord(t, f.cloudFixture, appSlug, "web", atFetch)
	env := fileEnv(t, f.cloudFixture)
	slug, spec := appSlug, &task.Spec{Version: 1, RunID: budgetRun, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "Add a feature"}
	if err := env.vaultNameGate(context.Background(), slug, spec, "", false, io.Discard); err == nil {
		t.Fatal("the ordinary launch of a switched repository declaring a secret was admitted on an image that fetches by container: this release's job mounts none of the workflow's own secrets and the container a version-1 fetch names is the project copy it no longer derives, so the image has to know the by-name fetch — and the review half below only means anything because this half refuses first")
	}
	spec.Mode = recipe.ModeReview
	if err := env.vaultNameGate(context.Background(), slug, spec, "", false, io.Discard); err != nil {
		t.Errorf("a review launch of the same repository was refused by the by-name gate: a review run holds no workflow secret of its own and mounts none, so no fetch of one is any part of it (O1): %v", err)
	}
}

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
func TestVaultNameSinceHasAReleaseBullet(t *testing.T) {
	var bullet string
	for _, line := range strings.Split(readDoc(t, "docs/release.md"), "\n") {
		if strings.HasPrefix(line, "- **Verify `vaultNameSince`") {
			bullet = line
			break
		}
	}
	if bullet == "" {
		t.Fatal("docs/release.md's Before-you-tag list has no vaultNameSince bullet: the checklist is where a release verifies the constant, and this constant names the release the by-name fetch and the flip ship in together")
	}
	if !strings.Contains(bullet, "currently `\""+vaultNameSince+"\"`") {
		t.Errorf("docs/release.md's vaultNameSince bullet does not carry the constant's release (%q)", vaultNameSince)
	}
	for _, want := range []string{"version 2 of the route", "IS6 stops deriving and IS13 retires and deletes", "S2 and S3 of that plan ship in one release", "refuses too late"} {
		if !strings.Contains(bullet, want) {
			t.Errorf("docs/release.md's vaultNameSince bullet does not say %q", want)
		}
	}
}
