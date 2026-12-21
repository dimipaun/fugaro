package cli

//fugaro:labels update,init

import (
	"bytes"
	"context"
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
