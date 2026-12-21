package cli

//fugaro:labels update,init

import (
	"errors"

	"bytes"
	"context"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"strconv"

	"github.com/dimipaun/fugaro/internal/configmerge"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

func legacyPath(t *testing.T) string {
	t.Helper()
	return strings.TrimSuffix(localLayerPath(t), ".repos.yaml") + legacyReposFileSuffix
}

func TestUpdateMovesLayerFile(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	layerRigFile(t, legacyPath(t), testProjectLayer)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(legacyPath(t)); !os.IsNotExist(err) {
		t.Errorf("the old file is still there: %v", err)
	}
	if data, err := os.ReadFile(localLayerPath(t)); err != nil || !strings.Contains(string(data), "project: aurora") {
		t.Errorf("the file was not moved: %v\n%s", err, data)
	}
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil || strings.Contains(out+errOut, "repo settings file") {
		t.Errorf("a repeat update is not silent: %v\n%s%s", err, out, errOut)
	}
}

func TestUpdateKeepsReposFileWhenBothExist(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	layerRigFile(t, legacyPath(t), "old: 1\n")
	layerRigFile(t, localLayerPath(t), testProjectLayer)
	out, errOut, _ := executeStdin(t, "", "update")
	if data, _ := os.ReadFile(localLayerPath(t)); string(data) != testProjectLayer {
		t.Errorf("the repos file changed:\n%s", data)
	}
	if _, err := os.Stat(legacyPath(t)); err != nil {
		t.Errorf("the old file was touched: %v", err)
	}
	if !strings.Contains(out+errOut, legacyPath(t)) {
		t.Errorf("the old file is not named:\n%s%s", out, errOut)
	}
}

func TestUpdateMovesLayerObject(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(legacyReposKey)), testProjectLayer)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(r.runs, filepath.FromSlash(legacyReposKey))); !os.IsNotExist(err) {
		t.Errorf("the old object is still there: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(r.runs, filepath.FromSlash(config.ReposKey)))
	if err != nil || string(data) != testProjectLayer {
		t.Errorf("the object was not moved: %v\n%s", err, data)
	}
}

func TestUpdateMergesBeforeMove(t *testing.T) {
	r := newLayerMergeRig(t)
	ctx := context.Background()
	// The rig publishes at the canonical key; the move reads the old one.
	if _, err := r.b.Create(ctx, legacyReposKey, []byte(testProjectLayer), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	_, base, err := r.b.ReadMaxStrict(ctx, legacyReposKey, config.ReposMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	r.lc.LayerGeneration = strconv.FormatInt(base, 10)
	if err := os.WriteFile(r.file, []byte(layerWithRounds("2")), 0o600); err != nil {
		t.Fatal(err)
	}
	theirs := layerWithRigor("critical")
	if _, err := r.b.ReplaceIfType(ctx, legacyReposKey, []byte(theirs), "application/yaml", base, nil); err != nil {
		t.Fatal(err)
	}
	old, gen, err := r.b.ReadMaxStrict(ctx, legacyReposKey, config.ReposMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	var w bytes.Buffer
	if err := reposMergeBeforeMove(ctx, &w, r.b, r.lc, r.file, old, gen, configmerge.Resolution{}); err != nil {
		t.Fatalf("%v\n%s", err, w.String())
	}
	got, _ := os.ReadFile(r.file)
	if !strings.Contains(string(got), "review_rounds: 2") || !strings.Contains(string(got), "default: critical") {
		t.Errorf("the file lost one side of the merge:\n%s", got)
	}
}

// A failed move must not let the layer stage publish the stale local file at
// the new key: the control shows that stage would, with nothing to compare.
func TestUpdateFailedMoveLeavesTheLayerAlone(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	oldObj := filepath.Join(r.runs, filepath.FromSlash(legacyReposKey))
	layerRigFile(t, oldObj, testProjectLayer)
	layerRigFile(t, legacyPath(t), layerWithRounds("2"))

	prev := moveReposObject
	moveReposObject = func(*reposMoveStage, context.Context, *reposMovePlan) error { return errors.New("boom") }
	t.Cleanup(func() { moveReposObject = prev })

	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("a failed move blocked the update: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out+errOut, legacyReposKey+" was not moved") {
		t.Errorf("the failed move is not named:\n%s%s", out, errOut)
	}
	if _, err := os.Stat(filepath.Join(r.runs, filepath.FromSlash(config.ReposKey))); !os.IsNotExist(err) {
		t.Errorf("the layer stage published over the old object: %v", err)
	}
	if data, _ := os.ReadFile(oldObj); string(data) != testProjectLayer {
		t.Errorf("the old object changed:\n%s", data)
	}

	// Control: without the skip, this plan is a first publish of the local file.
	lc, lerr := localcfg.Load(r.cfg)
	if lerr != nil {
		t.Fatal(lerr)
	}
	p, perr := layerPlanFor(context.Background(), lc, "")
	if perr != nil || !p.publish || p.pubExists {
		t.Errorf("control: plan = %+v, err %v; the stage would not have published a stale file", p, perr)
	}
}

func TestUpdateByAnAgentMovesTheFileOnly(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	t.Setenv("CLAUDECODE", "1")
	oldObj := filepath.Join(r.runs, filepath.FromSlash(legacyReposKey))
	layerRigFile(t, oldObj, testProjectLayer)
	layerRigFile(t, legacyPath(t), testProjectLayer)
	out, errOut, _ := executeStdin(t, "", "update")
	if _, err := os.Stat(localLayerPath(t)); err != nil {
		t.Errorf("the file was not moved: %v", err)
	}
	if _, err := os.Stat(oldObj); err != nil {
		t.Errorf("an agent moved the object: %v", err)
	}
	if n := strings.Count(out+errOut, "published object waits"); n == 0 {
		t.Errorf("the object step is not named:\n%s%s", out, errOut)
	}
}
