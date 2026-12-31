package cli

//fugaro:labels sharedcfg,layer,update

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const runsOf052 = "fugaro-runs-" + initProject

func copyText(t *testing.T, b *blobx.Bucket, key string) string {
	t.Helper()
	data, _, err := b.ReadMaxStrict(t.Context(), key, config.ReposMaxBytes)
	if err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	return string(data)
}

// TestASecondUpdateRedoesAFailedCopy: the update that follows a publish whose
// copy failed writes that copy, and the one after it writes nothing (#7582).
func TestASecondUpdateRedoesAFailedCopy(t *testing.T) {
	p := new052Rig(t)
	updateOnce(t)
	slugs := p.slugs(t)
	app := config.ReposCopyKey(slugs[0])
	settled := copyText(t, p.b, config.ReposKey)
	writeFileText(t, localLayerPath(t), readFileString(t, localLayerPath(t))+"governance: { max_subagents: 7 }\n")

	p.gcs.FailObjectWrites(runsOf052, app, 1)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the update whose copy failed ended 0:\n%s%s", out, errOut)
	}
	published := copyText(t, p.b, config.ReposKey)
	if published == settled || copyText(t, p.b, app) != settled || copyText(t, p.b, config.ReposCopyKey(slugs[1])) != published {
		t.Fatalf("the fixture did not publish with one copy left behind:\n%s%s", out, errOut)
	}

	before := settingsGenerations(t, p.b, slugs)
	out, errOut, err = executeStdin(t, "", "update", "--plan-only")
	if err != nil || !strings.Contains(out+errOut, "1 repository's copy is") {
		t.Errorf("the plan does not name the copy (%v):\n%s%s", err, out, errOut)
	}
	if after := settingsGenerations(t, p.b, slugs); !maps.Equal(before, after) {
		t.Errorf("the plan wrote: %v, then %v", before, after)
	}

	updateOnce(t)
	if got := copyText(t, p.b, app); got != published {
		t.Errorf("the second update left the copy as:\n%s", got)
	}
	after := settingsGenerations(t, p.b, slugs)
	delete(before, app)
	for key, gen := range before {
		if after[key] != gen {
			t.Errorf("the second update wrote %s again", key)
		}
	}
	updateOnce(t)
	if again := settingsGenerations(t, p.b, slugs); !maps.Equal(after, again) {
		t.Errorf("a converged update wrote: %v, then %v", after, again)
	}

	if err := p.b.Delete(t.Context(), app); err != nil {
		t.Fatal(err)
	}
	updateOnce(t)
	if got := copyText(t, p.b, app); got != published {
		t.Errorf("the update did not write the missing copy:\n%s", got)
	}
}

// A copy that cannot be written says why, and stops neither the other copies
// nor the rest of the update.
func TestUpdateWarnsOfACopyItCannotWrite(t *testing.T) {
	p := new052Rig(t)
	updateOnce(t)
	keys := []string{config.ReposCopyKey(p.slugs(t)[0]), config.ReposCopyKey(p.slugs(t)[1])}
	for _, key := range keys {
		p.put(t, key, "stale")
	}
	p.gcs.DenyWrites(runsOf052, keys[0])
	out, errOut, err := executeStdin(t, "", "update")
	all := out + errOut
	if err != nil {
		t.Fatalf("one copy stopped the update: %v\n%s", err, all)
	}
	for _, want := range []string{"acme/app: not copied: ", "ask an admin to run fugaro update", "1 repository's copy of the repo settings not written"} {
		if !strings.Contains(all, want) {
			t.Errorf("the update does not say %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "the layer was published, but") {
		t.Errorf("an update that published nothing says it did:\n%s", all)
	}
	if got := copyText(t, p.b, keys[1]); got != copyText(t, p.b, config.ReposKey) {
		t.Errorf("the other copy was not written:\n%s", got)
	}
}

// A copy that answers 403 on read says so and stops no copy after it, and a
// missing one that answers 403 is still created (#7617).
func TestUpdateGoesOnPastACopyItCannotRead(t *testing.T) {
	p := new052Rig(t)
	updateOnce(t)
	keys := []string{config.ReposCopyKey(p.slugs(t)[0]), config.ReposCopyKey(p.slugs(t)[1])}
	p.put(t, keys[0], "stale")
	if err := p.b.Delete(t.Context(), keys[1]); err != nil {
		t.Fatal(err)
	}
	p.gcs.FailObjectGetsAfter(runsOf052, keys[0], 0)
	p.gcs.AnswerMissingAs403(runsOf052, keys[1])
	writes := p.gcs.ObjectWrites(runsOf052, keys[0])
	out, errOut, err := executeStdin(t, "", "update")
	all := out + errOut
	if err != nil {
		t.Fatalf("one copy stopped the update: %v\n%s", err, all)
	}
	if want := "acme/app: not copied: reading the old copy was denied; ask an admin to run fugaro update"; !strings.Contains(all, want) {
		t.Errorf("the update does not say %q:\n%s", want, all)
	}
	if strings.Contains(all, "another publisher") {
		t.Errorf("the update blames another publisher:\n%s", all)
	}
	if p.gcs.ObjectWrites(runsOf052, keys[0]) != writes {
		t.Error("a copy that was not read was replaced")
	}
	if got := copyText(t, p.b, keys[1]); got != copyText(t, p.b, config.ReposKey) {
		t.Errorf("the missing copy was not created:\n%s", got)
	}
}

// staleCopyStage is the layer stage over a project whose one copy is stale and
// whose local file is the published one.
func staleCopyStage(t *testing.T) (r *layerStageRig, read func() string) {
	t.Helper()
	fakeTerminal(t)
	r = newLayerStageRig(t, testProjectLayer, testProjectLayer, "0")
	path := filepath.Join(r.runs, filepath.FromSlash(config.ReposCopyKey(mustSlug("bitbucket", "acme/sandbox"))))
	layerRigFile(t, path, "stale")
	return r, func() string { t.Helper(); return readFileString(t, path) }
}

func TestLayerStageLeavesACopyItMayNotWrite(t *testing.T) {
	for name, tc := range map[string]struct {
		with func(*testing.T, *layerStageRig)
		want string
	}{
		"an agent's session": {func(t *testing.T, _ *layerStageRig) { t.Setenv("CLAUDECODE", "1") }, "1 repository's copy of the repo settings not up to date: run fugaro update in your own terminal"},
		"a person the roles refuse": {func(t *testing.T, r *layerStageRig) {
			layerGateRoles(r)
			userPairAs(t, layerGateOperator)
		}, "not up to date: ask an admin to run fugaro update"},
		"no known provider": {func(_ *testing.T, r *layerStageRig) {
			r.s.e.lc.Repos = map[string]localcfg.Repo{"acme/sandbox": {}}
		}, "cannot tell the git provider of acme/sandbox: set provider in its repos entry of the local config"},
		"a provider the checkout contradicts": {func(t *testing.T, r *layerStageRig) {
			baseBranchCheckout(t, "acme/sandbox", checkoutYAML("github", "oauth", initProjectName, ""), "main")
		}, "says acme/sandbox is on bitbucket, but this checkout's fugaro.yaml says github"},
	} {
		t.Run(name, func(t *testing.T) {
			r, read := staleCopyStage(t)
			tc.with(t, r)
			st, err := r.s.Check(t.Context())
			if err != nil || st.State != initflow.Done {
				t.Errorf("check = %+v, %v, want done", st, err)
			}
			if out := r.out.String(); strings.Count(out, tc.want) != 1 {
				t.Errorf("the screen does not say %q once:\n%s", tc.want, out)
			}
			for _, w := range r.s.e.r.res.Warnings {
				if len(w) > 140 {
					t.Errorf("a warning of %d characters: %s", len(w), w)
				}
			}
			if out, err := r.s.Apply(t.Context(), initflow.Env{Yes: true}); name != "an agent's session" && (err != nil || out.Changed || out.Warned) {
				t.Errorf("apply = %+v, %v", out, err)
			}
			if got := read(); got != "stale" {
				t.Errorf("the copy was written:\n%s", got)
			}
		})
	}
}

// Another publisher's fan-out writes its own copies: this run's older ones stay out.
func TestLayerStageLeavesTheCopiesToANewerPublish(t *testing.T) {
	fakeTerminal(t)
	r := newLayerStageRig(t, testProjectLayer, testProjectLayer, "0")
	rig, gen := layerOnGCS(t)
	r.s.e.lc.LayerGeneration = strconv.FormatInt(gen, 10)
	if st, err := r.s.Check(t.Context()); err != nil || st.State != initflow.Todo {
		t.Fatalf("check = %+v, %v, want the missing copy", st, err)
	}
	rig.moveBucket(t, layerWithRounds("2"))
	out, err := r.s.Apply(t.Context(), initflow.Env{Yes: true})
	if err != nil || out.Changed || out.Warned {
		t.Errorf("apply = %+v, %v\n%s", out, err, r.out)
	}
	if _, _, err := rig.b.Read(t.Context(), config.ReposCopyKey(mustSlug("bitbucket", "acme/sandbox"))); !errors.Is(err, blobx.ErrNotExist) {
		t.Errorf("the older settings were copied (%v)", err)
	}
}

// TestApplyRedoesAnOwedCopy: a write that owes another step beside the copy
// records both and names `apply`, which writes the copy too (#7583).
func TestApplyRedoesAnOwedCopy(t *testing.T) {
	r := writeOutputWorld(t)
	noAgentSession(t)
	var key string
	old := layerCopyWriteRace
	t.Cleanup(func() { layerCopyWriteRace = old })
	layerCopyWriteRace = func(ctx context.Context, b *blobx.Bucket, k string) {
		key = k
		if err := b.Put(ctx, k, []byte("stale"), "application/yaml"); err != nil {
			t.Error(err)
		}
	}
	lines, err := writeOutputUse(t)
	layerCopyWriteRace = old
	if err == nil || key == "" {
		t.Fatalf("the copy did not fail:\n%s", strings.Join(lines, "\n"))
	}
	owed(t, initflow.Layer, apply.Change{Kind: apply.Setting, Key: "layer.defaults.agent.models.vision"})
	if out, errOut, err := execute(t, "apply"); err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	path := func(key string) string { return filepath.Join(r.runs, filepath.FromSlash(key)) }
	if got, _ := os.ReadFile(path(key)); string(got) != readFileString(t, path(config.ReposKey)) {
		t.Errorf("apply left the copy as:\n%s", got)
	}
	if left := record(t).Steps; len(left) != 0 {
		t.Errorf("apply still owes %+v", left)
	}
}

// A copy that fails is a warning of the stage, so the step stays owed.
func TestLayerStageWarnsOfACopyItCannotWrite(t *testing.T) {
	fakeTerminal(t)
	r := newLayerStageRig(t, testProjectLayer, testProjectLayer, "0")
	gcs := gcpfake.NewGCS(t)
	b := gcs.Bucket(t, layerMergeBucket)
	putObject(t, b, config.ReposKey, testProjectLayer)
	gcs.DenyWrites(layerMergeBucket, "builds/")
	old := openRecordBucket
	t.Cleanup(func() { openRecordBucket = old })
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return gcs.Bucket(t, layerMergeBucket), nil }
	out, err := r.s.Apply(t.Context(), initflow.Env{Yes: true})
	if err != nil || !out.Warned {
		t.Fatalf("apply = %+v, %v, want a warning\n%s", out, err, r.out)
	}
	const want = "  acme/sandbox: not copied: writing it needs the admin role; ask an admin to run fugaro update\n"
	if !strings.Contains(r.out.String(), want) {
		t.Errorf("the screen does not say %q:\n%s", want, r.out)
	}
	for _, chain := range []bool{false, true} {
		st := initflow.StageResult{Name: initflow.Layer, State: initflow.Changed, Warned: out.Warned}
		if applyStepAnswered(initflow.Layer, st, applyOptions{chain: chain}) {
			t.Errorf("a warned layer step is answered (chain %v)", chain)
		}
		st.Warned = false
		if !applyStepAnswered(initflow.Layer, st, applyOptions{chain: chain}) {
			t.Errorf("a layer step that wrote everything stays owed (chain %v)", chain)
		}
	}
}

// Under a marker the seed plans no publish of the new key names (D5495).
func TestSeedPlansNoRenameInAnAgentSession(t *testing.T) {
	for _, marker := range []string{"", "1"} {
		fakeTerminal(t)
		r := newLayerStageRig(t, toOldRepos.Replace(testProjectLayer), "", "")
		t.Setenv("CLAUDECODE", marker)
		done := config.ReadOldNames()
		p, err := r.s.plan(t.Context())
		done()
		if err != nil || !p.seed || p.renameSeed != (marker == "") {
			t.Errorf("marker %q: plan = %+v, %v", marker, p, err)
		}
	}
}
