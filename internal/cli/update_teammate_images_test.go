package cli

//fugaro:labels project,update

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// A teammate publishes an image to the project config and the policy while an
// update runs: the update ends well, theirs stands, and the next update
// publishes this machine's beside it (#7813).
func TestUpdateKeepsATeammatesImagePublishedMidRun(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineImages, func(node map[string]any) {
		for _, k := range []string{"repo_images", "image_catalog", "image_egress"} {
			delete(node, k)
		}
	})
	b := w.shareDocument(t)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	old := projectPublishRace
	t.Cleanup(func() { projectPublishRace = old })
	raced := false
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		if raced {
			return
		}
		raced = true
		moveDocument(t, b, func(d []byte) ([]byte, error) {
			d, err := yamledit.SetScalar(d, []string{"repo_images", "github/acme/other"}, "theirs")
			return withTheirs(d), err
		})
		node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
		node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{"github/acme/other": "theirs"})
		node["image_catalog"] = map[string]any{"entries": []any{
			map[string]any{"name": "theirs", "source": map[string]any{"kind": "image", "image": "example.com/theirs:1"}}}}
		node["image_egress"] = map[string]any{"theirs": []any{"example.org:443"}}
		w.db.Set(projectpolicy.PathShared(), node)
	}
	out := w.run(t, "update")
	if p := convergeNode(t, w.convergeRig); !raced || !slices.Equal(catalogNames(p), []string{"theirs"}) {
		t.Errorf("raced %v, published %v", raced, catalogNames(p))
	}
	if !strings.Contains(out, policyMovedLine) {
		t.Errorf("the owed publish is not said:\n%s", out)
	}
	w.run(t, "update")
	p := convergeNode(t, w.convergeRig)
	if !slices.Equal(catalogNames(p), []string{"mine", "theirs"}) || p.RepoImages["github/acme/other"] != "theirs" || p.RepoImages["github/acme/mine"] != "mine" {
		t.Errorf("published %v, %v", catalogNames(p), p.RepoImages)
	}
}

// A lost race over a node whose version this run was to raise stays an error:
// this release cannot read the node that is left.
func TestUpdateThatLostTheVersionRaiseFails(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineImages, func(node map[string]any) { node["version"] = newestRefusedVersion(t) })
	w.shareDocument(t)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	old := projectPublishRace
	t.Cleanup(func() { projectPublishRace = old })
	raced := false
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		if !raced {
			raced = true
			node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
			node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{"github/acme/other": "mine"})
			w.db.Set(projectpolicy.PathShared(), node)
		}
	}
	out, errOut, err := executeStdin(t, "", "update")
	if !raced || err == nil || !strings.Contains(err.Error(), "the published policy is still version") {
		t.Errorf("raced %v, update: %v\n%s%s", raced, err, out, errOut)
	}
}

// What the images stage's own publish merges reaches the config the later
// stages write from, which would else put the old values back (#7813).
func TestImagesStageKeepsTheRunOnOneConfig(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineImages, nil)
	b := w.shareDocument(t)
	moveDocument(t, b, func(d []byte) ([]byte, error) {
		next := strings.Replace(string(d), "max_parallel: 20", "max_parallel: 40", 1)
		if next == string(d) {
			t.Fatalf("no max_parallel in the document:\n%s", d)
		}
		return []byte(next), nil
	})
	lc := w.localConfig(t)
	r := &initRun{cmd: &cobra.Command{}, o: &initOptions{}, w: io.Discard, lc: lc}
	e := &initEngine{r: r, lc: lc, path: w.cfg}
	pin := pinnedRef("base", convergePrev)
	if _, _, err := (&imagesStage{e: e}).record(context.Background(), []planned{{item: imageItem{kind: config.BaseKind, version: convergePrev}, pin: pin}}); err != nil {
		t.Fatal(err)
	}
	if got := w.localConfig(t).MaxParallel; got != 40 {
		t.Fatalf("the publish did not merge: the file holds max_parallel %d", got)
	}
	if e.lc.MaxParallel != 40 || e.lc.ProjectConfigGeneration != r.lc.ProjectConfigGeneration {
		t.Errorf("the engine holds max_parallel %d at generation %s, the run %d at %s",
			e.lc.MaxParallel, e.lc.ProjectConfigGeneration, r.lc.MaxParallel, r.lc.ProjectConfigGeneration)
	}
}
