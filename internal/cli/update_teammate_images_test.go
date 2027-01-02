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
	"github.com/dimipaun/fugaro/internal/localcfg"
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
	_, todo, _ := strings.Cut(out, "To do")
	if !strings.Contains(out, policyMovedLine) || !strings.Contains(todo, policyMovedTodo) {
		t.Errorf("the owed publish is not said, or is not in the To do list:\n%s", out)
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

// The policy has no image catalog yet and someone changes another setting of it
// mid-run: the next update adds this machine's catalog beside that change. One
// whose entries a teammate removed meanwhile is not brought back (#7841).
func TestUpdateAddsTheFirstCatalogAfterALostRace(t *testing.T) {
	for name, want := range map[string][]string{"added": {"mine"}, "removed by a teammate": nil} {
		t.Run(name, func(t *testing.T) {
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
				if !raced {
					raced = true
					node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
					node["max_parallel"] = 7
					w.db.Set(projectpolicy.PathShared(), node)
				}
			}
			w.run(t, "update")
			if want == nil {
				moveDocument(t, b, func(d []byte) ([]byte, error) {
					d, err := yamledit.RemoveKey(d, []string{"image_catalog"})
					if err != nil {
						return nil, err
					}
					return yamledit.RemoveKey(d, []string{"repo_images"})
				})
			}
			w.run(t, "update")
			node := w.db.Value(projectpolicy.PathShared()).(map[string]any)
			if got := catalogNames(convergeNode(t, w.convergeRig)); !raced || !slices.Equal(got, want) {
				t.Errorf("raced %v, published %v, want %v", raced, got, want)
			}
			if got := jsonText(node["max_parallel"]); got != "7" {
				t.Errorf("the other change is lost: max_parallel %s", got)
			}
		})
	}
}

// A node with no images and a file behind it: what another machine took out of
// the project config is not brought back, and an own new entry lands (#7869).
func TestMergeIntoANodeWithNoImages(t *testing.T) {
	entry := func(name string) config.Entry {
		return config.Entry{Name: name, Source: config.Source{Kind: "image", Image: "example.com/" + name + ":1"}}
	}
	catalog := func(names ...string) *config.Catalog {
		c := &config.Catalog{}
		for _, n := range names {
			c.Entries = append(c.Entries, entry(n))
		}
		return c
	}
	base := publishedKeys{ImageCatalog: catalog("old"), RepoImages: map[string]string{"github/acme/old": "old"}}
	merge := func(lc *localcfg.Config) *localcfg.Config {
		out, _ := mergeImageKeys(lc, &projectpolicy.Policy{}, base, publishedKeys{}, true, true)
		return out
	}
	out := merge(&localcfg.Config{ImageCatalog: catalog("old"), RepoImages: map[string]string{"github/acme/old": "old"}})
	if out.ImageCatalog != nil || len(out.RepoImages) != 0 {
		t.Errorf("the removed images are back: %+v, %v", out.ImageCatalog, out.RepoImages)
	}
	out = merge(&localcfg.Config{ImageCatalog: catalog("old", "new")})
	if got := catalogNames(&projectpolicy.Policy{ImageCatalog: out.ImageCatalog}); !slices.Equal(got, []string{"new"}) {
		t.Errorf("merged %v, want new alone", got)
	}
}

// A file that records no project config generation gets one from this update's
// own publish, and the images land in the same run, not the next (#7869).
func TestUpdateAddsTheFirstCatalogWithNoGenerationRecorded(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineImages, func(node map[string]any) {
		for _, k := range []string{"repo_images", "image_catalog", "image_egress"} {
			delete(node, k)
		}
	})
	w.shareDocument(t)
	w.edit(t, func(b []byte) ([]byte, error) {
		return yamledit.RemoveKey(b, []string{"project_config_generation"})
	})
	w.record(t, generationOld)
	w.run(t, "update")
	p := convergeNode(t, w.convergeRig)
	if !slices.Equal(catalogNames(p), []string{"mine"}) || p.RepoImages["github/acme/mine"] != "mine" {
		t.Errorf("published %v, %v", catalogNames(p), p.RepoImages)
	}
}

// The same file behind a policy that holds images the project config lacks:
// the update adds its own and takes none of them away (#7869, #7883).
func TestUpdateWithNoGenerationRecordedKeepsPublishedImages(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineImages, nil)
	w.shareDocument(t)
	w.edit(t, func(b []byte) ([]byte, error) {
		return yamledit.RemoveKey(b, []string{"project_config_generation"})
	})
	w.record(t, generationOld)
	w.run(t, "update")
	p := convergeNode(t, w.convergeRig)
	if !slices.Equal(catalogNames(p), []string{"mine", "theirs"}) || p.RepoImages["github/acme/other"] != "theirs" || p.RepoImages["github/acme/mine"] != "mine" {
		t.Errorf("published %v, %v", catalogNames(p), p.RepoImages)
	}
}

// The batch stage writes its block into the config the run holds, so what a
// later publish merges reaches the engine too (#7841).
func TestBatchStageKeepsTheRunOnOneConfig(t *testing.T) {
	w := newImageWorld(t, "", nil)
	b := w.shareDocument(t)
	lc := w.localConfig(t)
	r := &initRun{cmd: &cobra.Command{}, o: &initOptions{}, w: io.Discard, lc: lc}
	e := &initEngine{r: r, lc: lc, path: w.cfg}
	lc.BaseImages = map[string]string{"base": "us-east5-docker.pkg.dev/proj-1234/fugaro-base/base:1.2.3"}
	s := &computeStage{e: e}
	s.outs.Network, s.outs.Subnetwork, s.outs.PreloadImage = "projects/proj-1234/global/networks/net", "projects/proj-1234/regions/us-east5/subnetworks/sub", "family"
	s.spec.Project = lc.GCPProject
	if block, why := s.batchBlock(); block == nil {
		t.Fatalf("no block to record: %s", why)
	}
	if err := s.recordBatchBlock(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.lc.Batch == nil || e.lc != r.lc {
		t.Fatalf("the block is not on the run's one config: %+v", e.lc.Batch)
	}
	moveDocument(t, b, func(d []byte) ([]byte, error) {
		return []byte(strings.Replace(string(d), "max_parallel: 20", "max_parallel: 40", 1)), nil
	})
	later, err := localcfg.Load(w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.publishSharedConfig(context.Background(), later)
	if e.lc.MaxParallel != 40 {
		t.Errorf("a later merge did not reach the engine: max_parallel %d, the merge holds %d", e.lc.MaxParallel, later.MaxParallel)
	}
}
