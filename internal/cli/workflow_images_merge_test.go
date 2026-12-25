package cli

//fugaro:labels project,update

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
