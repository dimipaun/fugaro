package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_lift_refuse_test.go holds XB5's tests
// (docs/repo-override-rulings/implementation-plan.md): the release D3305 ends
// the migration in is the release the lift step NAMES in — every repository `fugaro
// update` can list is told what its default branch still writes that this
// release refuses, in the sentence `validate` prints and the diff `doctor` and a
// launch print — and migrates nothing at all.
//
// The registered planners are tested in internal/lift and are reached by no
// stage any more (update_lift.go); what is left for this file to pin is what the
// door does with the repositories it read, and the seam M1 was written against
// (liftRepositories) is what answers them, because a test has no account to read
// a repository with.

// liftStillWrittenFile is a repository's own fugaro.yaml writing keys this
// release refuses: the model a role runs as (C1's fourteen), ab.rate (B9) and
// rigor.default (B11). The value of agent.model is a name no other document in
// the fixture holds, so a test can tell the repository's value from the
// project's by looking for it.
const liftStillWrittenFile = `version: 1
project: aurora
gcp_project: ` + initProject + `
git: { provider: github, base_branch: main }
agent:
  model: acme-repository-model
ab: { rate: 0 }
rigor:
  default: pro
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
  api: { commands: { build: sh build.sh, test: sh test.sh } }
`

// liftStillWrittenRepos are the repositories this project lists, and the two
// halves of PR5's diff: acme/app keeps a recipe the project store already holds
// (so the folder may go), acme/sandbox keeps one no store holds (so it may not).
var liftStillWrittenRepos = []string{"acme/app", "acme/sandbox"}

const (
	liftRecipeName = "nightly"
	liftRecipeText = "version: 1\nname: " + liftRecipeName + "\nsteps:\n  - review: { max_rounds: 1 }\n"
	// liftOtherRecipeText is the sandbox's copy of the same name: the same
	// recipe, other text, which is a file the store does not hold.
	liftOtherRecipeText = "version: 1\nname: " + liftRecipeName + "\nsteps:\n  - review: { max_rounds: 2 }\n"
)

// liftStale is what a converge rig is behind on before any of these tests runs
// it: the previous release's rules generation, and the plugin pin that release
// left in the checkout.
var liftStale = []string{"policy-rules-skew", "repo-plugin-pin"}

// liftStillWrittenRig is a converge rig whose project lists the named
// repositories, every one of them writing the keys this release refuses and
// keeping a recipes folder. M1 is replaced by a fixture for the reason that seam
// exists: a test has no account to read a repository with, and what these tests
// are about is what the door does with what it read.
//
// The store holds the project's copy of the recipe — readLiftStore reads it at
// the bucket URL the rig's own config names, so it is planted in that directory
// — the project publishes a layer of its own (testProjectLayer, which the layer
// stage seeds this machine's file from and republishes only if something
// changed it), and acme/sandbox's file holds other text under the same name.
//
// It returns the rig, the directory the run reads its runs bucket from, and the
// repositories it listed.
func liftStillWrittenRig(t *testing.T, repos ...string) (*convergeRig, string) {
	t.Helper()
	r := newConvergeRig(t, currentNode())
	records[config.ReposKey] = testProjectLayer
	dir := liftConvergeBucket(t)
	layerRigFile(t, filepath.Join(dir, filepath.FromSlash(recipe.ObjectKey(liftRecipeName))), liftRecipeText)
	list := make([]lift.Repo, 0, len(repos))
	for _, repo := range repos {
		text := liftRecipeText
		if repo == liftStillWrittenRepos[1] {
			text = liftOtherRecipeText
		}
		list = append(list, lift.Repo{
			Repo: repo, Provider: "github", Branch: "main",
			Config:  []byte(liftStillWrittenFile),
			Recipes: []lift.RecipeFile{{Path: liftRecipeName + ".yaml", Data: []byte(text)}},
		})
	}
	old := liftRepositories
	liftRepositories = func(context.Context, *initEngine, *localcfg.Config, []string) ([]lift.Repo, []string, error) {
		return list, nil, nil
	}
	t.Cleanup(func() { liftRepositories = old })
	return r, dir
}

// TestUpdateNamesALiftedKeyStillWritten is XB5's acceptance over a project whose
// repositories write keys this release refuses and keep a `.fugaro/recipes/`
// folder: one `fugaro update` names, for each of them, every key its default
// branch still writes — in C1's sentence, the one `validate` prints and a
// launch refuses with — and PR5's lines for the folder, with the removal only
// where every file's copy is in the project store. It converges everything else,
// it asks nothing, and it writes nothing for any of them.
func TestUpdateNamesALiftedKeyStillWritten(t *testing.T) {
	r, dir := liftStillWrittenRig(t, liftStillWrittenRepos...)

	out := convergeOn(t, r, liftStale)

	// C1's own sentences, one per key a repository's file writes: each begins
	// with the key's path, and the repository it is about is named in front of
	// it (nameRepo).
	for _, repo := range liftStillWrittenRepos {
		for _, want := range []string{
			repo + ": agent.model is the project's choice",
			repo + ": ab.rate is the project's",
			repo + ": rigor.default is the project's",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("the run never says %q:\n%s", want, out)
			}
			// Said once on the screen, though the loop reads this stage twice
			// (the preview's pass and the execution pass): the plan is one read.
			if got := strings.Count(screenOf(out), want); got != 1 {
				t.Errorf("%q is printed %d times, want once:\n%s", want, got, out)
			}
		}
	}

	// PR5's diff, per repository: the file the store already holds is named
	// with the name it is stored under, and the folder may go — every file in
	// it is stored. The sandbox's file is not the store's text, so it gets the
	// publish first and no removal is offered: it is the only place that text
	// exists.
	stored := liftStillWrittenRepos[0]
	unstored := liftStillWrittenRepos[1]
	for _, want := range []string{
		stored + ": " + recipe.RepoDir + "/" + liftRecipeName + ".yaml is in the project store as " + liftRecipeName,
		stored + ": " + recipe.RepoDir + " every file here is in the project store: remove the folder with `git rm -r " + recipe.RepoDir + "`",
		unstored + ": " + recipe.RepoDir + "/" + liftRecipeName + ".yaml has no copy in the project store: run `fugaro recipes publish " + recipe.RepoDir + "/" + liftRecipeName + ".yaml` first",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the run never says %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, stored+": "+recipe.RepoDir) || strings.Contains(out, unstored+": "+recipe.RepoDir+" every file") {
		t.Errorf("the removal is offered for the folder whose file is not stored, which would lose it:\n%s", out)
	}

	// Nothing is migrated, asked or stopped: no key of either repository moved
	// into the project, no recipe reached the store, and no record claims one
	// did — and the run converged (convergeOn fails on a run that stopped).
	for _, repo := range liftStillWrittenRepos {
		if _, ok := liftRecordFile(t, dir, liftSlug(t, repo)); ok {
			t.Errorf("%s was recorded as migrated by a release that migrates nothing (D3305)", repo)
		}
	}
	for _, said := range []string{"wrote the lifted values", "published the lifted recipe", "recorded the migration of"} {
		if strings.Contains(out, said) {
			t.Errorf("the run took the migration up again (%q):\n%s", said, out)
		}
	}
	for _, key := range []string{config.ReposKey, recipe.ObjectKey(liftRecipeName)} {
		if got, ok := liftBucketFile(t, dir, key); ok && strings.Contains(got, "acme-repository-model") {
			t.Errorf("the repository's own value reached the project's %s:\n%s", key, got)
		}
	}
	if storedText, ok := liftBucketFile(t, dir, recipe.ObjectKey(liftRecipeName)); !ok || storedText != liftRecipeText {
		t.Errorf("the project's store reads %q (%v), want the text it already held: the run writes nothing there:\n%s", storedText, ok, out)
	}
}

// TestReleaseBMigratesNothing is the other half of the acceptance, over a
// project whose repositories still write every family of lifted key: the run
// that names them converges and no key of any repository's moved into the
// project — this release migrates nothing (D3305) but X5's retired routing keys
// — and the person is the one who removes what the run named, in their own
// checkout.
func TestReleaseBMigratesNothing(t *testing.T) {
	r, dir := liftStillWrittenRig(t, liftStillWrittenRepos...)

	out := convergeOn(t, r, liftStale)
	if !strings.Contains(out, liftStillWrittenRepos[0]+": agent.model is the project's choice") {
		t.Fatalf("the stage named nothing, so this run is not the release-B step this test is about:\n%s", out)
	}

	// The local layer file and the object every run of the project resolves
	// against: both are the document the fixture published with the retired
	// routing keys out of it — X5's rewrite is the one thing `fugaro update`
	// does reach them with, and it is not a migration of any repository's key
	// — and neither answers at any home this release's keys would have moved
	// into: no model of a repository's, no ab.repos entry, no rigor.repos one.
	converged := layerAfterUpdate(t, testProjectLayer)
	text, ok := localLayerText(t)
	if !ok {
		t.Fatalf("this run left no local layer file, so the layer stage of this release did not run:\n%s", out)
	}
	published, ok := liftBucketFile(t, dir, config.ReposKey)
	if !ok {
		t.Fatalf("this run left no published project layer:\n%s", out)
	}
	for _, tc := range []struct {
		what string
		text string
	}{{"the local layer file", text}, {"the published project layer", published}} {
		if tc.text != converged {
			t.Errorf("%s is not the document the project published:\n%s\nwant\n%s", tc.what, tc.text, converged)
		}
		layer, ps := config.ParseProjectRepos([]byte(tc.text), config.ReposAnchor{Project: initProjectName, GCPProject: initProject})
		if len(ps) > 0 {
			t.Fatalf("%s does not read back: %s\n%s", tc.what, pluginwire.Printable(layerProblemsText(ps)), tc.text)
		}
		if layer.Defaults.Agent.Model == "acme-repository-model" {
			t.Errorf("%s answers %q at defaults.agent.model, the repository's own model: release B migrates no model into the project (D3305, XB5)",
				tc.what, layer.Defaults.Agent.Model)
		}
		for _, repo := range liftStillWrittenRepos {
			if got := string(layer.Defaults.Rigor.Repos[repo]); got != "" {
				t.Errorf("%s states rigor.repos[%s] = %q: release B migrates no level into the project (D3305, XB5)", tc.what, repo, got)
			}
		}
		if layer.AB != nil {
			for repo, rate := range layer.AB.Repos {
				t.Errorf("%s states ab.repos[%s] = %v: release B migrates no opt-out into the project (D3305, XB5)", tc.what, repo, rate)
			}
		}
	}

	// And nothing of the two writes the migration used to make: no recipe in
	// the store, no record per repository.
	for _, repo := range liftStillWrittenRepos {
		if _, ok := liftRecordFile(t, dir, liftSlug(t, repo)); ok {
			t.Errorf("%s was recorded as migrated by a release that migrates nothing (D3305)", repo)
		}
	}
	if got, ok := liftBucketFile(t, dir, recipe.ObjectKey(liftRecipeName)); !ok || got != liftRecipeText {
		t.Errorf("the project's store reads %q (%v), want the copy the fixture planted and nothing else", got, ok)
	}
	if got, _ := liftBucketFile(t, dir, recipe.ObjectKey(liftRecipeName+".acme-app")); got != "" {
		t.Errorf("the run wrote %q into the project's store", got)
	}
}

// slug is the storage slug of a repository of a fixture.
func liftSlug(t *testing.T, repo string) string {
	t.Helper()
	slug, err := task.Slug("github", repo)
	if err != nil {
		t.Fatal(err)
	}
	return slug
}

// liftBucketFile reads one object of the rig's bucket, or answers false for an
// object that is not there.
func liftBucketFile(t *testing.T, dir, key string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(key)))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

// liftRecordFile is the repository's migration record in the rig's bucket: the
// record release A wrote, and the one a release that migrates nothing must never
// write (D3305).
func liftRecordFile(t *testing.T, dir, slug string) (string, bool) {
	t.Helper()
	return liftBucketFile(t, dir, lift.RecordPath(slug))
}

// localLayerText reads the local layer file, or answers false for a file that
// is not there.
func localLayerText(t *testing.T) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(localLayerPath(t))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

// liftJSON is a value's JSON spelling, for reading a node as the value it is
// rather than as the bytes it happens to be written with.
func liftJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
