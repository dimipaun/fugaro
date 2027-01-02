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
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/report"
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

// A policy write that lost a race leaves the To do list once the late default
// catalog entry publishes the policy in the same update (#7887). One that leaves the local
// edits out settles nothing, and another step's lost race stays.
func TestALatePolicyPublishSettlesTheLostRace(t *testing.T) {
	t.Run("whole", func(t *testing.T) { latePolicyPublish(t, false) })
	t.Run("migration only", func(t *testing.T) { latePolicyPublish(t, true) })
}

func latePolicyPublish(t *testing.T, cut bool) {
	t.Helper()
	w := &imagesWorld{ownImageRig(t)}
	convergeOn(t, w.convergeRig, []string{"policy-vs-jobs"})
	w.cfg = installationConfigPath()
	node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
	delete(node, "image_catalog")
	w.db.Set(projectpolicy.PathShared(), node)
	rewriteRigConfig(t, w.imagesRig, func(lc *localcfg.Config) { lc.ImageCatalog = nil })
	w.shareDocument(t)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	node = maps.Clone(node)
	node["max_parallel"] = 7
	if cut {
		noTerminal(t)
		t.Setenv("CLAUDECODE", "")
		node["budget"] = map[string]any{"mode": "off", "per_run_usd": 5}
		w.edit(t, func(b []byte) ([]byte, error) { return yamledit.SetScalar(b, []string{"budget", "per_run_usd"}, "50") })
	}
	w.db.Set(projectpolicy.PathShared(), node)
	if cut {
		w.record(t, nodeEtagOf(t, w.convergeRig))
	}
	lc := w.localConfig(t)
	var said strings.Builder
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	r := &initRun{cmd: cmd, o: &initOptions{}, w: &said, lc: lc, rep: report.New(report.Options{Out: io.Discard, Getenv: func(string) string { return "" }, NoColor: true})}
	e := &initEngine{r: r, lc: lc, path: w.cfg}
	e.policy = newPolicyMigrateStage(e)
	res := &initflow.Result{Stages: []initflow.StageResult{{Name: initflow.Policy, State: initflow.Done, Warned: true, Todo: []string{policyMovedTodo}}}}
	if b := e.summaryBlock(res, report.Outcome{}); !slices.Contains(b.Todo, policyMovedTodo) {
		t.Fatalf("the lost race is not in the To do list: %q", b.Todo)
	}
	if err := e.defaultCatalogEntryAfterMove(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	want := []string{defaultCatalogEntryName}
	if cut {
		want = nil
	}
	if p := convergeNode(t, w.convergeRig); !slices.Equal(catalogNames(p), want) {
		t.Fatalf("the late publish wrote %v, want %v:\n%s", catalogNames(p), want, &said)
	}
	if b := e.summaryBlock(res, report.Outcome{}); slices.Contains(b.Todo, policyMovedTodo) != cut {
		t.Errorf("the To do list after the late publish: %q", b.Todo)
	}
	res.Stages = append(res.Stages, initflow.StageResult{Name: initflow.EffortPublish, State: initflow.Done, Warned: true, Todo: []string{policyMovedTodo}})
	if b := e.summaryBlock(res, report.Outcome{}); !slices.Contains(b.Todo, policyMovedTodo) {
		t.Errorf("a later step's lost race is not in the To do list: %q", b.Todo)
	}
}
