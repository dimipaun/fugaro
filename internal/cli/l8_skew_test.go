package cli

//fugaro:labels unplaced

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// l8_skew_test.go is S5's half of lift L8: the release-A launch gate
// (checkL8Image, checkCloneL8Image), one case per trigger R16, D3297 and D3302
// name, and the notes a launch prints for the lifted keys its default branch
// still writes.

// l8Head and l8Workflow are the repository every launch here starts from, each
// case adding what its trigger writes: a file committed at main, which is both
// the ref a launch of it resolves (git.base_branch) and the default branch this
// gate's own read answers with, so one commit is what the run reads and what the
// gate judges.
const (
	l8Head     = "version: 1\nproject: aurora\ngit: { provider: github, base_branch: main }\n"
	l8Workflow = "workflows:\n  svc: { commands: { build: sh build.sh, test: sh test.sh } }\n"
)

// l8AgentKeys is a repository agent block writing two lifted keys — the model a
// run's coder takes and the background one — which is what the notes are read
// from.
const l8AgentKeys = "agent:\n" + pinnedAgent + "\n"

// l8Base is the base image a build record names for a job image built from
// release rel.
func l8Base(rel string) string { return "ghcr.io/dimipaun/fugaro-base:" + rel }

// l8Checkout makes the working directory a checkout of acme/other holding files,
// committed at main, with the Cloud Run job a launch of workflow svc resolves.
func l8Checkout(t *testing.T, f *cloudFixture, files map[string]string) {
	t.Helper()
	testutil.IsolateGit(t)
	f.run.AddJob(gcp.JobName(mustSlug("github", "acme/other"), "svc"), "2", "4Gi")
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "git@github.com:acme/other.git")
	all := map[string]string{"build.sh": "true\n", "test.sh": "true\n"}
	for path, text := range files {
		all[path] = text
	}
	testutil.WriteFiles(t, dir, all)
	commitRef(t, dir, "main")
	commitCheckoutRefs(t, dir)
	t.Chdir(dir)
}

// The four launches below, one per trigger: each builds its fixture, writes the
// build record of a job image built from base image rel and returns the fixture
// — for the executions a refusal must not have started — with what the launch
// answered.
type l8Launch func(t *testing.T, rel string) (*cloudFixture, error)

// l8LiftedKeyLaunch is T1's repository: its own file writes agent.models.background,
// one of the keys C1 lists, so an image before release A runs a runner that
// honours it.
func l8LiftedKeyLaunch(t *testing.T, rel string) (*cloudFixture, error) {
	f := newCloudFixture(t)
	l8Checkout(t, f, map[string]string{"fugaro.yaml": l8Head + "agent: { models: { background: claude-haiku-4-5 } }\n" + l8Workflow})
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", l8Base(rel))
	_, _, err := execute(t, "run", "--run-id", "20261124-100000-abcd", "A task")
	return f, err
}

// l8RecipesFolderLaunch is R16's repository: its default branch holds
// .fugaro/recipes/, which release A's launcher no longer reads a recipe from
// (PR1, PR2). The file is named team and not default, so nothing in this
// launcher resolves it: the folder alone is what the gate is judged on.
func l8RecipesFolderLaunch(t *testing.T, rel string) (*cloudFixture, error) {
	f := newCloudFixture(t)
	l8Checkout(t, f, map[string]string{
		"fugaro.yaml":               l8Head + "agent: {}\n" + l8Workflow,
		".fugaro/recipes/team.yaml": "version: 1\nname: team\nsteps:\n  - review: {}\n",
	})
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", l8Base(rel))
	_, _, err := execute(t, "run", "--run-id", "20261124-100000-abcd", "A task")
	return f, err
}

// l8ABReposLaunch is AB1's project: the layer it resolves over writes ab.repos,
// the per-repository map an older runner's strict decoder refuses whole. The
// repository's own file writes nothing lifted, and the models the launch needs
// are the layer's own defaults.agent.models, where the project states them —
// naming them in the file would trip the lifted-key trigger first, which is what
// that case is for.
func l8ABReposLaunch(t *testing.T, rel string) (*cloudFixture, error) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, l8ABReposLayer())
	dir := layerCheckout(t, f, minimalAnchored)
	registerOtherLocally(t, f)
	commitRef(t, dir, "main")
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), config.ImplicitWorkflow, l8Base(rel))
	_, _, err := execute(t, "run", "--run-id", "20261124-100000-abcd", "A task")
	return f, err
}

// l8ABReposNoCheckoutLaunch is the same project launched from outside a
// checkout of the repository (a --repo launch): the configuration the checkout
// resolves over is not there to read, so the layer the task itself carries is
// the only place the launcher can see ab.repos — and it is the layer the run
// reads, which is why the trigger cannot be read from the checkout alone.
func l8ABReposNoCheckoutLaunch(t *testing.T, rel string) (*cloudFixture, error) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, l8ABReposLayer())
	writeBuildRecord(t, f, appSlug, "web", l8Base(rel))
	_, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261124-100000-abcd", "A task")
	return f, err
}

// l8ABReposLayer is the project layer both ab.repos cases publish: AB1's key,
// and the models the layer states itself, because a repository that named them
// would trip the lifted-key trigger first.
func l8ABReposLayer() string {
	return testProjectLayer + "ab:\n  repos: { acme/other: 0 }\n"
}

// l8CopyName is acme/app's copy of the recipe review, the name D3302 spells.
func l8CopyName(t *testing.T) string {
	t.Helper()
	name := recipe.CopyName("review", "github", "acme/app")
	if !recipe.IsCopyName(name) {
		t.Fatalf("recipe.CopyName gave %q, which is no copy name: this test is about the name a task embeds", name)
	}
	return name
}

// TestL8GateRefusesAnOlderImage is the release-A launch gate: a job image built
// from a base before l8Since is refused, whatever writes the trigger — the
// default branch's lifted key, its .fugaro/recipes/, the layer's ab.repos or the
// copy name a task embeds — and the boundary is each trigger's own: the release
// before it is refused (0.29.0, the release L1 ships in, D3300), that release and
// the one above it are launched, and every refusal is the shared image gate's,
// naming the release, the image to move and `fugaro update` as the fix.

// TestL8SinceHasAReleaseBullet: l8Since names 0.30.0, which is not tagged, so
// docs/release.md's Before-you-tag list is what holds the constant to the release
// actually cut — the job every other *Since constant's bullet does, and the one
// this constant's own comment claims.

// TestLaunchRefusesLiftedKeysAndNamesNone: on the image of release B
// (liftRefusalSince) a launch whose repository writes a lifted key on its
// default branch is refused at once, naming the first key and the count of the
// rest (XB2); a repository that writes none launches and prints no note, because
// release A's note is a release behind the gate.
