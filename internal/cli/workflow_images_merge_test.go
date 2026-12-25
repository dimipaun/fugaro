package cli

//fugaro:labels project,update

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

const (
	goneImageKey  = "github/acme/gone/web"  // a removed repository's
	mateImageKey  = "github/acme/other/web" // another machine's
	ownImageKey   = "github/acme/mine/web"  // this machine's
	generationOld = "a-generation-behind"
)

// imagesWorld is an installation at this release whose node carries published,
// and this machine's config, whose recorded generation is current until a test
// moves it.
type imagesWorld struct{ *convergeRig }

func newImagesWorld(t *testing.T, published map[string]string) *imagesWorld {
	t.Helper()
	node := v7Node()
	node["allow_repos"] = []string{"github/acme/app", "github/acme/other", "github/acme/mine"}
	w := &imagesWorld{newConvergeRig(t, node)}
	w.cfg = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	convergeOn(t, w.convergeRig, nil)
	w.publish(t, published)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	return w
}

// publish sets the node's map, as another machine's publish would.
func (w *imagesWorld) publish(t *testing.T, images map[string]string) {
	t.Helper()
	node := w.db.Value(projectpolicy.PathShared()).(map[string]any)
	node = maps.Clone(node)
	delete(node, "workflow_images")
	if len(images) > 0 {
		node["workflow_images"] = policyMapBlockOn(t, projectpolicy.WorkflowImages(images))
	}
	w.db.Set(projectpolicy.PathShared(), node)
}

func nodeEtagOf(t *testing.T, r *convergeRig) string {
	t.Helper()
	lc := r.localConfig(t)
	lc, db, err := budgetDBFor(context.Background(), lc)
	if err != nil {
		t.Fatal(err)
	}
	etag, _, _, err := readPolicyNode(context.Background(), db, lc)
	if err != nil {
		t.Fatal(err)
	}
	return etag
}

func (w *imagesWorld) edit(t *testing.T, f func([]byte) ([]byte, error)) {
	t.Helper()
	data, err := localcfg.ReadConfigFile(w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	out, err := f(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(w.cfg, out); err != nil {
		t.Fatal(err)
	}
}

// record sets the generation this machine's policy keys were written from; ""
// takes the record away.
func (w *imagesWorld) record(t *testing.T, gen string) {
	t.Helper()
	w.edit(t, func(b []byte) ([]byte, error) {
		if gen == "" {
			return yamledit.RemoveKey(b, []string{"policy_generation"})
		}
		return yamledit.SetScalar(b, []string{"policy_generation"}, gen)
	})
}

// own sets this machine's own workflow_images; nil leaves the config without one.
func (w *imagesWorld) own(t *testing.T, images map[string]string) {
	t.Helper()
	w.edit(t, func(b []byte) ([]byte, error) {
		if w.localConfig(t).WorkflowImages != nil {
			var err error
			if b, err = yamledit.RemoveKey(b, []string{"workflow_images"}); err != nil {
				return nil, err
			}
		}
		switch {
		case images == nil:
			return b, nil
		case len(images) == 0:
			return append(b, "workflow_images: {}\n"...), nil
		}
		b = append(b, "workflow_images:\n"...)
		for k, v := range images {
			b = append(b, "  "+k+": "+v+"\n"...)
		}
		return b, nil
	})
}

func (w *imagesWorld) run(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "", args...)
	if err != nil {
		t.Fatalf("fugaro %s: %v\n%s%s", strings.Join(args, " "), err, out, errOut)
	}
	return out + errOut
}

func (w *imagesWorld) wantNode(t *testing.T, want map[string]string) {
	t.Helper()
	if got := convergeNode(t, w.convergeRig).WorkflowImages; !maps.Equal(got, want) {
		t.Errorf("the node's workflow_images = %v, want %v", got, want)
	}
}

// converge runs update twice: the first leaves the node at want and records its
// generation, the second changes neither the node nor the config.
func (w *imagesWorld) converge(t *testing.T, want map[string]string) string {
	t.Helper()
	out := w.run(t, "update")
	w.wantNode(t, want)
	etag := nodeEtagOf(t, w.convergeRig)
	if got := w.localConfig(t).PolicyGeneration; got != etag {
		t.Errorf("the config records generation %q, want the node's %q", got, etag)
	}
	images := w.localConfig(t).WorkflowImages
	w.run(t, "update")
	if got := nodeEtagOf(t, w.convergeRig); got != etag {
		t.Errorf("a second update wrote the node again")
	}
	if got := w.localConfig(t).WorkflowImages; !maps.Equal(got, images) || (got == nil) != (images == nil) {
		t.Errorf("a second update changed the config's workflow_images from %v to %v", images, got)
	}
	return out
}

// TestUpdateConvergesOverARemovedRepositorysKey is #6745: the key is published,
// its repository is not admitted, and one update takes it away whatever
// generation this config records and whether or not it holds a map.
func TestUpdateConvergesOverARemovedRepositorysKey(t *testing.T) {
	for _, gen := range []string{"recorded", "behind", "absent"} {
		t.Run(gen, func(t *testing.T) {
			w := newImagesWorld(t, map[string]string{goneImageKey: "base", mateImageKey: "base"})
			w.own(t, nil)
			switch gen {
			case "behind":
				w.record(t, generationOld)
			case "absent":
				w.record(t, "")
			}
			w.converge(t, map[string]string{mateImageKey: "base"})
			if got := w.localConfig(t).WorkflowImages; got != nil {
				t.Errorf("the config gained a map it never stated: %v", got)
			}
		})
	}
}

// TestUpdateBehindKeepsBothMachinesKeys: a config with its own map, behind a
// node another machine published to and still holding a removed repository's key.
func TestUpdateBehindKeepsBothMachinesKeys(t *testing.T) {
	w := newImagesWorld(t, map[string]string{goneImageKey: "base", mateImageKey: "base"})
	w.own(t, map[string]string{goneImageKey: "base", ownImageKey: "base"})
	w.record(t, generationOld)
	w.converge(t, map[string]string{mateImageKey: "base", ownImageKey: "base"})
	if got := w.localConfig(t).WorkflowImages; !maps.Equal(got, map[string]string{ownImageKey: "base"}) {
		t.Errorf("the config's workflow_images = %v, want its own key alone", got)
	}
}

// shareDocument publishes this config as the project config, the base the next
// publishes of it are judged against.
func (w *imagesWorld) shareDocument(t *testing.T) *blobx.Bucket {
	t.Helper()
	b := w.gcs.Bucket(t, "fugaro-runs-"+initProject)
	// A published config names a real database address and never a fake's.
	base, err := url.Parse(w.db.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	w.edit(t, func(data []byte) ([]byte, error) {
		data, err := yamledit.SetScalar(data, []string{"budget", "rtdb_url"}, "https://"+initProject+"-default-rtdb.firebaseio.com")
		if err != nil {
			return nil, err
		}
		return yamledit.SetScalar(data, []string{"budget", "token_signer"}, "fugaro-token-signer@"+initProject+".iam.gserviceaccount.com")
	})
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return w.gcs.Bucket(t, "fugaro-runs-"+initProject), nil
	}
	t.Cleanup(func() { sharedBucketOpener = old })
	doc := (&pinRig{initRig: &initRig{cfg: w.cfg}}).ourProjectDocument(t)
	if err := checkProjectDocument(doc, SharedAnchor{Name: initProjectName, GCPProject: initProject, Bucket: "fugaro-runs-" + initProject, ImageSource: w.localConfig(t).ImageSource}); err != nil {
		t.Fatal(err)
	}
	gen, err := b.Create(context.Background(), infra.ProjectConfigObject, doc, "application/yaml")
	if err != nil {
		t.Fatal(err)
	}
	w.edit(t, func(data []byte) ([]byte, error) {
		return yamledit.SetScalar(data, []string{"project_config_generation"}, strconv.FormatInt(gen, 10))
	})
	return b
}

// TestPublishKeepsAnotherMachinesKeys is #6747: this machine's map sets its own
// entries, wins the key both name, and takes nothing else away.
func TestPublishKeepsAnotherMachinesKeys(t *testing.T) {
	for _, door := range []string{"project policy publish", "update"} {
		t.Run(door, func(t *testing.T) {
			w := newImagesWorld(t, map[string]string{mateImageKey: "base", ownImageKey: "team"})
			w.own(t, map[string]string{ownImageKey: "base"})
			out := w.run(t, strings.Fields(door)...)
			w.wantNode(t, map[string]string{mateImageKey: "base", ownImageKey: "base"})
			const kept = "workflow_images: kept entries this config does not name (1); to remove one, run fugaro config pull and delete its line"
			if door != "update" && !strings.Contains(out, kept+"\n") {
				t.Errorf("the publish does not say what it kept:\n%s", out)
			}
		})
	}
}

// TestUpdateBehindTakesThePublishedValue: behind the node, the published value
// wins the key both name, and this config follows it.
func TestUpdateBehindTakesThePublishedValue(t *testing.T) {
	w := newImagesWorld(t, map[string]string{mateImageKey: "base", ownImageKey: "team"})
	w.own(t, map[string]string{ownImageKey: "base"})
	w.record(t, generationOld)
	w.converge(t, map[string]string{mateImageKey: "base", ownImageKey: "team"})
	if got := w.localConfig(t).WorkflowImages[ownImageKey]; got != "team" {
		t.Errorf("the config's %s is %q, want the published team", ownImageKey, got)
	}
}

// TestDeletedLineLeavesTheNode: a line deleted from the config takes its
// published entry away, and an entry that config never held stays.
func TestDeletedLineLeavesTheNode(t *testing.T) {
	for _, door := range []string{"project policy publish", "update", "update behind"} {
		t.Run(door, func(t *testing.T) {
			own := map[string]string{ownImageKey: "base", "github/acme/mine/api": "base"}
			published := maps.Clone(own)
			published[mateImageKey] = "base"
			w := newImagesWorld(t, published)
			w.own(t, own)
			w.shareDocument(t)
			delete(own, "github/acme/mine/api")
			w.own(t, own)
			args, behind := strings.CutSuffix(door, " behind")
			if behind {
				w.record(t, generationOld)
			}
			want := map[string]string{ownImageKey: "base", mateImageKey: "base"}
			w.run(t, strings.Fields(args)...)
			w.wantNode(t, want)
			w.converge(t, want)
		})
	}
}

// TestDeletedMapLeavesTheNode: the last line deleted leaves a config with no
// map, and the entry it held still goes.
func TestDeletedMapLeavesTheNode(t *testing.T) {
	w := newImagesWorld(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
	w.own(t, map[string]string{ownImageKey: "base"})
	w.shareDocument(t)
	w.own(t, nil)
	w.converge(t, map[string]string{mateImageKey: "base"})
}

// TestDeletedLineKeepsAChangedEntry: the published entry another machine
// changed since is not the one the person deleted.
func TestDeletedLineKeepsAChangedEntry(t *testing.T) {
	w := newImagesWorld(t, map[string]string{ownImageKey: "base", mateImageKey: "team"})
	w.own(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
	w.shareDocument(t)
	w.own(t, map[string]string{ownImageKey: "base"})
	w.run(t, "project", "policy", "publish")
	w.wantNode(t, map[string]string{ownImageKey: "base", mateImageKey: "team"})
}

// TestDeletedLineWithNoReadableBaseDeletesNothing: without the project config
// this file was written from, a missing line is not known to be a deletion.
func TestDeletedLineWithNoReadableBaseDeletesNothing(t *testing.T) {
	w := newImagesWorld(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
	w.own(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
	w.shareDocument(t)
	w.own(t, map[string]string{ownImageKey: "base"})
	old := cfgReadGeneration
	t.Cleanup(func() { cfgReadGeneration = old })
	cfgReadGeneration = func(context.Context, *blobx.Bucket, string, int64) ([]byte, error) {
		return nil, errors.New("the bucket is unreachable")
	}
	w.run(t, "project", "policy", "publish")
	w.wantNode(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
}

// TestEmptyMapTakesThePublishedOneAway: a written empty map is still the whole
// removal, and update converges on it.
func TestEmptyMapTakesThePublishedOneAway(t *testing.T) {
	for _, door := range []string{"project policy publish", "update"} {
		t.Run(door, func(t *testing.T) {
			w := newImagesWorld(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
			w.own(t, map[string]string{})
			w.run(t, strings.Fields(door)...)
			w.wantNode(t, nil)
		})
	}
}

// TestUpdateDoesNotBringBackARemovedKey: another machine removed the entry and
// published, and this config, not pulled since, still names it.
func TestUpdateDoesNotBringBackARemovedKey(t *testing.T) {
	w := newImagesWorld(t, map[string]string{ownImageKey: "base"})
	w.own(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
	b := w.shareDocument(t)
	data, gen, err := b.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	next, err := yamledit.RemoveKey(data, []string{"workflow_images", mateImageKey})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.ReplaceIfType(context.Background(), infra.ProjectConfigObject, next, "application/yaml", gen, data); err != nil {
		t.Fatal(err)
	}
	w.record(t, generationOld)
	w.converge(t, map[string]string{ownImageKey: "base"})
}

// TestAgentPublishRemovesNoKey: a coding agent's session publishes from the
// project config, so a line deleted from this machine's file removes nothing.
func TestAgentPublishRemovesNoKey(t *testing.T) {
	own := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	w := newImagesWorld(t, own)
	w.own(t, own)
	w.shareDocument(t)
	w.own(t, map[string]string{ownImageKey: "base"})
	t.Setenv("CLAUDECODE", "1")
	w.run(t, "project", "policy", "publish")
	w.wantNode(t, own)
}

// TestReposRmThenPublishDropsItsKeys: rm takes the keys out of this config and
// leaves the node's map alone; the next publish or update takes them out of it.
func TestReposRmThenPublishDropsItsKeys(t *testing.T) {
	for _, door := range []string{"project policy publish", "update"} {
		t.Run(door, func(t *testing.T) {
			own := map[string]string{ownImageKey: "base"}
			published := map[string]string{ownImageKey: "base", mateImageKey: "base"}
			w := newImagesWorld(t, published)
			w.own(t, own)
			w.shareDocument(t)
			// No roster, so the access gate has nobody to refuse.
			w.db.Set(accesslib.PathNode, nil)
			w.db.Set(accesslib.PathMigrated, nil)
			w.run(t, "project", "repos", "rm", "github/acme/mine")
			w.wantNode(t, published)
			w.run(t, strings.Fields(door)...)
			w.wantNode(t, map[string]string{mateImageKey: "base"})
			w.converge(t, map[string]string{mateImageKey: "base"})
		})
	}
}
