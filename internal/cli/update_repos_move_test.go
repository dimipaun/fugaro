package cli

//fugaro:labels update,init

import (
	"errors"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"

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
	"github.com/dimipaun/fugaro/internal/initflow"
)

func legacyPath(t *testing.T) string {
	t.Helper()
	return strings.TrimSuffix(localLayerPath(t), ".repos.yaml") + legacyReposFileSuffix
}

func TestUpdateMovesLayerFile(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	// No commands: a first publish of some is refused, and the edit would then
	// survive for that reason alone.
	edited, _, _ := strings.Cut(layerWithRounds("2"), "templates:")
	layerRigFile(t, legacyPath(t), edited)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if _, err := os.Stat(legacyPath(t)); !os.IsNotExist(err) {
		t.Errorf("the old file is still there: %v", err)
	}
	if data, err := os.ReadFile(localLayerPath(t)); err != nil || string(data) != edited {
		t.Errorf("the file was not moved as it was: %v\n%s", err, data)
	}
	if got, _ := layerObject(t, r); got != edited {
		t.Errorf("the edit was not published:\n%s", got)
	}
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil || strings.Contains(out+errOut, "repo settings file") {
		t.Errorf("a repeat update is not silent: %v\n%s%s", err, out, errOut)
	}
}

// The object is where this release reads it and the file is not: an unpublished
// edit in the file is published, not replaced by the object.
func TestUpdateMovesLayerFileWithAnUnpublishedEdit(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, gen := layerOnGCS(t)
	recordLayer(t, layerWithRounds("2"), strconv.FormatInt(gen, 10))
	if err := os.Rename(localLayerPath(t), legacyPath(t)); err != nil {
		t.Fatal(err)
	}
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if got := readFileString(t, localLayerPath(t)); got != layerWithRounds("2") {
		t.Errorf("the edit was lost:\n%s", got)
	}
	if got := rig.bucketText(t); got != layerWithRounds("2") {
		t.Errorf("the edit was not published:\n%s", got)
	}
}

func TestUpdateConvergesWhenTheRecordedGenerationIsGone(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	ctx := t.Context()
	if err := r.b.b.Delete(ctx, config.ReposKey); err != nil {
		t.Fatal(err)
	}
	published := layerAfterUpdate(t, retiredLayer())
	gen, err := r.b.b.Create(ctx, legacyReposKey, []byte(published), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	recordLayer(t, layerAfterUpdate(t, layerNewer("2")), strconv.FormatInt(gen+7, 10))
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil {
		t.Fatalf("the update said nothing and converged nothing:\n%s%s", out, errOut)
	}
	if msg := err.Error(); !strings.Contains(msg, "fugaro config pull") || len([]rune(msg)) > 140 {
		t.Fatalf("the refusal is long or names no remedy (%d): %s", len([]rune(msg)), msg)
	}
	if got, _, gerr := r.b.b.Read(ctx, config.ReposKey); gerr != nil || string(got) != published {
		t.Fatalf("the move did not copy the settings to their new name (%v):\n%s", gerr, got)
	}
	if out, errOut, err := executeStdin(t, "", "config", "pull"); err != nil {
		t.Fatalf("config pull does not work from the refusal: %v\n%s%s", err, out, errOut)
	}
	r.converges(t)
}

// The previous release left this state: the settings under their old name and a
// record of a generation the bucket no longer holds. With nothing of its own in
// the file, one update converges (#7224).
func TestUpdateAloneConvergesOverAGoneGenerationWithTheSameSettings(t *testing.T) {
	r := newLocalRetiredRig(t)
	fakeTerminal(t)
	ctx := t.Context()
	if err := r.b.b.Delete(ctx, config.ReposKey); err != nil {
		t.Fatal(err)
	}
	published := layerAfterUpdate(t, retiredLayer())
	gen, err := r.b.b.Create(ctx, legacyReposKey, []byte(published), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	recordLayer(t, "# mine\n"+published, strconv.FormatInt(gen+7, 10))
	r.converges(t)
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
	if _, err := reposMergeBeforeMove(ctx, &w, r.b, r.lc, r.file, old, gen, configmerge.Resolution{}); err != nil {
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

// legacyOnGCS puts the runs bucket on a versioned fake that holds
// testProjectLayer under the old key, and answers its generation.
func legacyOnGCS(t *testing.T) (*layerMergeRig, int64) {
	t.Helper()
	gcs := gcpfake.NewGCS(t)
	b := gcs.Bucket(t, layerMergeBucket)
	gen, err := b.Create(context.Background(), legacyReposKey, []byte(testProjectLayer), "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	old := openRecordBucket
	t.Cleanup(func() { openRecordBucket = old })
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return gcs.Bucket(t, layerMergeBucket), nil }
	return &layerMergeRig{b: b, baseGen: gen}, gen
}

func (r *layerMergeRig) text(t *testing.T, key string) (string, error) {
	t.Helper()
	data, _, err := r.b.Read(context.Background(), key)
	return string(data), err
}

func (r *layerMergeRig) putLegacy(t *testing.T, text string) {
	t.Helper()
	_, gen, err := r.b.ReadMaxStrict(context.Background(), legacyReposKey, config.ReposMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.b.ReplaceIfType(context.Background(), legacyReposKey, []byte(text), "application/yaml", gen, nil); err != nil {
		t.Fatal(err)
	}
}

// The merge runs at the call site: a file written from an older generation of
// the old object takes in what was published since, through `update`.
func TestUpdateMergesBeforeMoveThroughUpdate(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, base := legacyOnGCS(t)
	rig.putLegacy(t, layerWithRigor("critical"))
	recordLayer(t, layerWithRounds("2"), strconv.FormatInt(base, 10))
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	got, gerr := rig.text(t, config.ReposKey)
	if gerr != nil || !strings.Contains(got, "review_rounds: 2") || !strings.Contains(got, "default: critical") {
		t.Errorf("the moved object lost a side of the merge (%v):\n%s", gerr, got)
	}
	if _, oerr := rig.text(t, legacyReposKey); oerr == nil {
		t.Error("the old object is still there")
	}
}

// A teammate's record names a generation of the old key; their update merges
// against it with no hand step.
func TestUpdateOnATeammatesMachineAfterTheMove(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, base := legacyOnGCS(t)
	ctx := context.Background()
	if _, err := rig.b.Create(ctx, config.ReposKey, []byte(layerWithRigor("critical")), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	rig.putLegacy(t, layerWithRigor("critical"))
	if err := rig.b.Delete(ctx, legacyReposKey); err != nil {
		t.Fatal(err)
	}
	recordLayer(t, layerWithRounds("2"), strconv.FormatInt(base, 10))
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	got, _ := rig.text(t, config.ReposKey)
	if !strings.Contains(got, "review_rounds: 2") || !strings.Contains(got, "default: critical") {
		t.Errorf("the teammate's merge lost a side:\n%s", got)
	}
}

// Copy before delete: a failure between them leaves both objects, the next
// update finishes the move, and nothing the old object held is lost.
func TestUpdateFailureBetweenCopyAndDeleteIsRetried(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, _ := legacyOnGCS(t)
	prev := reposMoveBeforeDelete
	reposMoveBeforeDelete = func() error { return errors.New("boom") }
	t.Cleanup(func() { reposMoveBeforeDelete = prev })
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if got, gerr := rig.text(t, config.ReposKey); gerr != nil || got != testProjectLayer {
		t.Errorf("the new object is not the copy (%v):\n%s", gerr, got)
	}
	if _, oerr := rig.text(t, legacyReposKey); oerr != nil {
		t.Errorf("the old object went before the move finished: %v", oerr)
	}
	reposMoveBeforeDelete = prev
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("second update: %v\n%s%s", err, out, errOut)
	}
	if _, oerr := rig.text(t, legacyReposKey); oerr == nil {
		t.Error("the retry left the old object")
	}
	if got, _ := rig.text(t, config.ReposKey); got != testProjectLayer {
		t.Errorf("the retry changed the new object:\n%s", got)
	}
}

// A publish while the move is owed refuses and writes nothing.
func TestConfigPublishRefusesWhileTheMoveIsOwed(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	oldObj := filepath.Join(r.runs, filepath.FromSlash(legacyReposKey))
	layerRigFile(t, oldObj, layerWithRigor("critical"))
	layerRigFile(t, localLayerPath(t), testProjectLayer)
	out, errOut, err := executeStdin(t, "", "config", "publish", "--executable-changes")
	if err == nil || !strings.Contains(out+errOut+err.Error(), "still at "+legacyReposKey) {
		t.Fatalf("err = %v\n%s%s", err, out, errOut)
	}
	if _, gerr := os.Stat(filepath.Join(r.runs, filepath.FromSlash(config.ReposKey))); !os.IsNotExist(gerr) {
		t.Error("a new object was written beside the old one")
	}
	if got, _ := os.ReadFile(oldObj); string(got) != layerWithRigor("critical") {
		t.Error("the old object changed")
	}
}

// A bucket that cannot be read leaves the move owed: nothing is first-published.
func TestUpdateWithAnUnreadableBucketDoesNotFirstPublish(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	layerRigFile(t, localLayerPath(t), testProjectLayer)
	old := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return nil, errors.New("no route") }
	t.Cleanup(func() { openRecordBucket = old })
	executeStdin(t, "", "update")
	if _, err := os.Stat(filepath.Join(r.runs, filepath.FromSlash(config.ReposKey))); !os.IsNotExist(err) {
		t.Errorf("an object was published with the bucket unreadable: %v", err)
	}
}

func TestUpdateWithAnUnreadableOldObjectDoesNotFirstPublish(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	// An old object the process may not read fails with something other than not-exist.
	oldObj := filepath.Join(r.runs, filepath.FromSlash(legacyReposKey))
	layerRigFile(t, oldObj, testProjectLayer)
	if err := os.Chmod(oldObj, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(oldObj, 0o644) })
	layerRigFile(t, localLayerPath(t), testProjectLayer)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("an unreadable old object blocked the update: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(out+errOut, legacyReposKey+" was not moved") || !strings.Contains(out, "published repo settings are still under their old name") {
		t.Errorf("the owed move and the layer skip are not named:\n%s%s", out, errOut)
	}
	if _, err := os.Stat(filepath.Join(r.runs, filepath.FromSlash(config.ReposKey))); !os.IsNotExist(err) {
		t.Errorf("the layer stage first-published with the old key unreadable: %v", err)
	}
}

// An older CLI's publish after the move lands at the new key beside a leftover
// old object; the next update must not delete the old one over it.
func TestUpdateKeepsBothWhenAnOlderCLIPublishedAfterTheMove(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, _ := legacyOnGCS(t)
	theirs := layerWithRigor("critical")
	if _, err := rig.b.Create(context.Background(), config.ReposKey, []byte(theirs), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if got, gerr := rig.text(t, legacyReposKey); gerr != nil || got != testProjectLayer {
		t.Errorf("the old object was deleted or changed (%v):\n%s", gerr, got)
	}
	if got, _ := rig.text(t, config.ReposKey); got != theirs {
		t.Errorf("the teammate's publish was replaced:\n%s", got)
	}
	if !strings.Contains(out+errOut, "project-repos.yaml differs from project-layer.yaml (generation") {
		t.Errorf("the owed move is not named:\n%s%s", out, errOut)
	}
	for _, line := range strings.Split(out+errOut, "\n") {
		if strings.Contains(line, "differs from project-layer.yaml") && len(strings.TrimSpace(line)) > 140 {
			t.Errorf("the warning is %d chars: %s", len(strings.TrimSpace(line)), line)
		}
	}
	if got := (reposDifferErr{1 << 62}).Error(); len("warning: "+got) > 140 {
		t.Errorf("the longest warning is %d chars", len("warning: "+got))
	}
}

// A write to the old key between the copy and the delete leaves both, named as a difference.
func TestUpdateConcurrentWriteToTheOldKeyLeavesTheMoveOwed(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, _ := legacyOnGCS(t)
	changed := layerWithRigor("critical")
	prev := reposMoveBeforeDelete
	reposMoveBeforeDelete = func() error { rig.putLegacy(t, changed); return nil }
	t.Cleanup(func() { reposMoveBeforeDelete = prev })
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if got, gerr := rig.text(t, legacyReposKey); gerr != nil || got != changed {
		t.Errorf("the old object was deleted over a concurrent write (%v):\n%s", gerr, got)
	}
	if !strings.Contains(out+errOut, "project-repos.yaml differs from project-layer.yaml") {
		t.Errorf("the owed move is not named:\n%s%s", out, errOut)
	}
}

// A bucket that changes on every try ends the move with one line, not a loop
// (#7634).
func TestUpdateGivesUpAMoveTheBucketKeepsOvertaking(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, _ := legacyOnGCS(t)
	tries, prev := 0, reposMoveBeforeDelete
	reposMoveBeforeDelete = func() error {
		if tries++; tries > reposMoveTries {
			return errors.New("the move has no cap")
		}
		rig.putLegacy(t, testProjectLayer)
		return nil
	}
	t.Cleanup(func() { reposMoveBeforeDelete = prev })
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if tries != reposMoveTries || !strings.Contains(out+errOut, "warning: "+errReposMoved.Error()+"\n") {
		t.Errorf("%d tries, want %d and the reason:\n%s%s", tries, reposMoveTries, out, errOut)
	}
	if got, gerr := rig.text(t, legacyReposKey); gerr != nil || got != testProjectLayer {
		t.Errorf("the old object was deleted (%v):\n%s", gerr, got)
	}
}

// A publish to the new key between its read and the copy: other settings keep
// both objects, the same ones finish the move.
func TestUpdateConcurrentPublishToTheNewKeyIsCompared(t *testing.T) {
	for _, c := range []struct {
		name, published string
		keepsOld        bool
	}{
		{"other settings", layerWithRigor("critical"), true},
		{"the same settings", testProjectLayer, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			newLayerRig(t, "")
			fakeTerminal(t)
			rig, _ := legacyOnGCS(t)
			prev := reposMoveBeforeCopy
			reposMoveBeforeCopy = func() {
				if _, err := rig.b.Create(context.Background(), config.ReposKey, []byte(c.published), "application/yaml"); err != nil {
					t.Error(err)
				}
			}
			t.Cleanup(func() { reposMoveBeforeCopy = prev })
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("update: %v\n%s%s", err, out, errOut)
			}
			if got, _ := rig.text(t, config.ReposKey); got != c.published {
				t.Errorf("the concurrent publish was replaced:\n%s", got)
			}
			if _, gerr := rig.text(t, legacyReposKey); (gerr == nil) != c.keepsOld {
				t.Errorf("the old object is kept: %v, want %v", gerr == nil, c.keepsOld)
			}
			if named := strings.Contains(out+errOut, "project-repos.yaml differs from project-layer.yaml"); named != c.keepsOld {
				t.Errorf("the difference is named: %v, want %v:\n%s%s", named, c.keepsOld, out, errOut)
			}
		})
	}
}

// Another update that finishes the whole move first is not a failure of this one.
func TestUpdateMoveFinishedByAnotherUpdateIsNoFailure(t *testing.T) {
	newLayerRig(t, "")
	fakeTerminal(t)
	rig, _ := legacyOnGCS(t)
	prev := reposMoveBeforeCopy
	reposMoveBeforeCopy = func() {
		ctx := context.Background()
		if _, err := rig.b.Create(ctx, config.ReposKey, []byte(testProjectLayer), "application/yaml"); err != nil {
			t.Error(err)
		}
		if err := rig.b.Delete(ctx, legacyReposKey); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { reposMoveBeforeCopy = prev })
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, "was not moved") {
		t.Errorf("a finished move is told as a failure:\n%s%s", out, errOut)
	}
	if got, _ := rig.text(t, config.ReposKey); got != testProjectLayer {
		t.Errorf("the moved settings changed:\n%s", got)
	}
}

// The move asks nothing: a stage that is not self-confirming waits for a
// typed confirmation, which a pipe or an agent cannot give.
func TestUpdateMoveAsksNothing(t *testing.T) {
	var st any = &reposMoveStage{}
	if _, ok := st.(initflow.SelfConfirming); !ok {
		t.Fatal("the move would ask for a typed confirmation")
	}
}

// TestAnAgentSessionRefusesAnInvalidLocalFileWithTheMoveOwed: the old-name
// published object cannot be moved in an agent's session, so the run leaves it
// for the owner; a local settings file this CLI cannot read is refused before
// anything plans or applies its default schedules.
func TestAnAgentSessionRefusesAnInvalidLocalFileWithTheMoveOwed(t *testing.T) {
	r := newLayerRig(t, "")
	fakeTerminal(t)
	t.Setenv("CLAUDECODE", "1")
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(legacyReposKey)), testProjectLayer)
	r.appendConfig(t, scheduleCatalog)
	r.save(t)
	recordLayer(t, "nonsense: 1\n", "0")
	applies := len(r.ran(t, "apply"))
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(err.Error(), "nonsense") {
		t.Fatalf("the invalid settings file was accepted with the move owed: %v\n%s%s", err, out, errOut)
	}
	if got := len(r.ran(t, "apply")); got != applies {
		t.Errorf("the update applied %d roots", got-applies)
	}
}

// Until the move is done a resolve reads the settings under their old name.
func TestLayerReadFallsBackToTheOldObject(t *testing.T) {
	r := newLayerRig(t, "")
	layerRigFile(t, filepath.Join(r.runs, filepath.FromSlash(legacyReposKey)), testProjectLayer)
	b, err := blobx.Open(context.Background(), "file://"+r.runs)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	data, _, err := layerRead(context.Background(), b)
	if err != nil || string(data) != testProjectLayer {
		t.Fatalf("layerRead = %q, %v; want the old object", data, err)
	}
}
