package cli

//fugaro:labels project,update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/configmerge"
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
			const kept = "workflow_images: kept 1 not in this config; to remove one, add it, run fugaro update, delete it, run it again"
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
	moveDocument(t, b, func(data []byte) ([]byte, error) {
		return yamledit.RemoveKey(data, []string{"workflow_images", mateImageKey})
	})
	w.record(t, generationOld)
	w.converge(t, map[string]string{ownImageKey: "base"})
}

// moveDocument is another machine's publish of the project config.
func moveDocument(t *testing.T, b *blobx.Bucket, f func([]byte) ([]byte, error)) (gen int64) {
	t.Helper()
	data, gen, err := b.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	next, err := f(data)
	if err != nil {
		t.Fatal(err)
	}
	if gen, err = b.ReplaceIfType(context.Background(), infra.ProjectConfigObject, next, "application/yaml", gen, data); err != nil {
		t.Fatal(err)
	}
	return gen
}

func setImage(key, entry string) func([]byte) ([]byte, error) {
	return func(b []byte) ([]byte, error) {
		return yamledit.SetScalar(b, []string{"workflow_images", key}, entry)
	}
}

// TestUntouchedLineKeepsTheOtherMachinesChange: machine B changes an entry and
// publishes; machine A's line, untouched since the config both had, never puts
// the old value back, and B's next update finds its change everywhere.
func TestUntouchedLineKeepsTheOtherMachinesChange(t *testing.T) {
	for _, door := range []string{"project policy publish", "update"} {
		for _, gen := range []string{"recorded", "behind", "absent"} {
			t.Run(door+" "+gen, func(t *testing.T) {
				both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
				changed := map[string]string{ownImageKey: "base", mateImageKey: "team"}
				w := newImagesWorld(t, both)
				w.own(t, both)
				b := w.shareDocument(t)
				docGen := moveDocument(t, b, setImage(mateImageKey, "team"))
				w.publish(t, changed)
				etag := nodeEtagOf(t, w.convergeRig)
				w.record(t, map[string]string{"recorded": etag, "behind": generationOld}[gen])
				out := w.run(t, strings.Fields(door)...)
				w.wantNode(t, changed)
				if want := "workflow_images[" + mateImageKey + "]: took the published team\n"; door != "update" && !strings.Contains(out, want) {
					t.Errorf("the publish does not say it took the published value:\n%s", out)
				}

				w.own(t, changed) // machine B's config
				w.record(t, etag)
				w.edit(t, func(data []byte) ([]byte, error) {
					return yamledit.SetScalar(data, []string{"project_config_generation"}, strconv.FormatInt(docGen, 10))
				})
				w.converge(t, changed)
				if got := w.localConfig(t).WorkflowImages; !maps.Equal(got, changed) {
					t.Errorf("machine B's workflow_images = %v, want %v", got, changed)
				}
			})
		}
	}
}

// TestUntouchedLineAndHalfPublishedChange: the change reached only one of the
// node and the project config.
func TestUntouchedLineAndHalfPublishedChange(t *testing.T) {
	base, team := map[string]string{mateImageKey: "base"}, map[string]string{mateImageKey: "team"}
	const policyPublish = "project policy publish"
	for _, tc := range []struct {
		name, door, gen string
		node            map[string]string // published by the other machine
		document        bool              // whether the change is in the project config
		want            map[string]string
		line            string
	}{
		{"document only, publish", policyPublish, "recorded", base, true, team, "took the published team"},
		{"document only, update", "update", "recorded", base, true, team, ""},
		{"document only, behind", "update", "behind", base, true, team, ""},
		{"node only, publish behind", policyPublish, "behind", team, false, team, "took the published team"},
		{"node only, update behind", "update", "behind", team, false, team, ""},
		// The node is where this machine left it, so the config is what moved.
		{"node only, publish", policyPublish, "recorded", team, false, base, "replaced the published team with base"},
		{"node only, publish absent", policyPublish, "absent", team, false, base, "replaced the published team with base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newImagesWorld(t, base)
			w.own(t, base)
			b := w.shareDocument(t)
			if tc.document {
				moveDocument(t, b, setImage(mateImageKey, "team"))
			}
			w.publish(t, tc.node)
			w.record(t, map[string]string{"recorded": nodeEtagOf(t, w.convergeRig), "behind": generationOld}[tc.gen])
			out := w.run(t, strings.Fields(tc.door)...)
			w.wantNode(t, tc.want)
			if !strings.Contains(out, tc.line) {
				t.Errorf("the publish does not say %q:\n%s", tc.line, out)
			}
			w.converge(t, tc.want)
		})
	}
}

// TestPublishRetryJudgesTheEntryAgain: an entry changed between the read the
// deletion was judged on and the write is not the one the person deleted.
func TestPublishRetryJudgesTheEntryAgain(t *testing.T) {
	w := newImagesWorld(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
	w.own(t, map[string]string{ownImageKey: "base", mateImageKey: "base"})
	w.shareDocument(t)
	w.own(t, map[string]string{ownImageKey: "base"})
	changed := map[string]string{ownImageKey: "base", mateImageKey: "team"}
	node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
	node["workflow_images"] = policyMapBlockOn(t, projectpolicy.WorkflowImages(changed))
	c := &conflictOnce{rt: budgetTransport, f: &budgetFixture{db: w.db}, path: projectpolicy.PathShared(), val: node}
	budgetTransport = c
	w.run(t, "project", "policy", "publish")
	if !c.done {
		t.Fatal("the conflict never happened")
	}
	w.wantNode(t, changed)
}

// TestEmptyMapBehindKeepsWhatWasPublishedSince: update takes away what this
// config was written with, leaves what another machine published since, and says
// how to clear that. With no project config nothing tells the two apart.
func TestEmptyMapBehindKeepsWhatWasPublishedSince(t *testing.T) {
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	for name, tc := range map[string]struct {
		share bool
		want  map[string]string
	}{
		"with a project config": {true, map[string]string{mateImageKey: "base"}},
		"without one":           {false, both},
	} {
		t.Run(name, func(t *testing.T) {
			w := newImagesWorld(t, both)
			w.own(t, map[string]string{ownImageKey: "base"})
			if tc.share {
				w.shareDocument(t)
			}
			w.own(t, map[string]string{})
			w.record(t, generationOld)
			out := w.converge(t, tc.want)
			left := fmt.Sprintf("workflow_images: {} left %d entries: another machine published since; to clear them, add it back and run fugaro update", len(tc.want))
			if !strings.Contains(out, left) {
				t.Errorf("update does not say what it left:\n%s", out)
			}
			w.own(t, map[string]string{})
			w.converge(t, nil)
		})
	}
}

// TestUpdateMergesAMapThisConfigEmptied: this config's map ends empty while
// another machine changed the project config's; the entries merge one by one.
func TestUpdateMergesAMapThisConfigEmptied(t *testing.T) {
	own, mate := map[string]string{ownImageKey: "base"}, map[string]string{mateImageKey: "base"}
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	for name, tc := range map[string]struct {
		file, published map[string]string
	}{
		"its one entry was replaced elsewhere": {own, mate},
		"{} here, an entry added elsewhere":    {map[string]string{}, both},
		"its line deleted, an entry added":     {nil, both},
	} {
		for _, gen := range []string{"recorded", "behind", "absent"} {
			t.Run(name+" "+gen, func(t *testing.T) {
				w := newImagesWorld(t, own)
				w.own(t, own)
				b := w.shareDocument(t)
				moveDocument(t, b, func(data []byte) ([]byte, error) {
					data, err := yamledit.RemoveKey(data, []string{"workflow_images"})
					if err != nil {
						return nil, err
					}
					data = append(data, "workflow_images:\n"...)
					for _, k := range slices.Sorted(maps.Keys(tc.published)) {
						data = append(data, "  "+k+": "+tc.published[k]+"\n"...)
					}
					return data, nil
				})
				w.publish(t, tc.published)
				w.own(t, tc.file)
				w.record(t, map[string]string{"recorded": nodeEtagOf(t, w.convergeRig), "behind": generationOld}[gen])
				w.converge(t, mate)
				if data, _, err := b.Read(context.Background(), infra.ProjectConfigObject); err != nil || !strings.Contains(string(data), mateImageKey) || strings.Contains(string(data), ownImageKey) {
					t.Errorf("the project config does not hold the other machine's entry alone (%v):\n%s", err, data)
				}
			})
		}
	}
}

// TestUpdateAddsToAMapAnotherMachineEmptied is the same merge the other way.
func TestUpdateAddsToAMapAnotherMachineEmptied(t *testing.T) {
	mate := map[string]string{mateImageKey: "base"}
	w := newImagesWorld(t, mate)
	w.own(t, mate)
	b := w.shareDocument(t)
	moveDocument(t, b, func(data []byte) ([]byte, error) { return yamledit.RemoveKey(data, []string{"workflow_images"}) })
	w.publish(t, nil)
	w.own(t, map[string]string{mateImageKey: "base", ownImageKey: "base"})
	w.converge(t, map[string]string{ownImageKey: "base"})
}

// TestAgentPublishKeepsAnEntryTheFileNames: the project config a coding agent's
// session publishes from lost an entry this machine's file still names.
func TestAgentPublishKeepsAnEntryTheFileNames(t *testing.T) {
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	w := newImagesWorld(t, both)
	w.own(t, both)
	b := w.shareDocument(t)
	moveDocument(t, b, func(data []byte) ([]byte, error) {
		return yamledit.RemoveKey(data, []string{"workflow_images", mateImageKey})
	})
	t.Setenv("CLAUDECODE", "1")
	w.run(t, "project", "policy", "publish")
	w.wantNode(t, both)
}

// TestUpdateChecksTheImagesOtherMachinesMapped: the job switch counts the merged
// map and names an unbuilt image whichever machine mapped it.
func TestUpdateChecksTheImagesOtherMachinesMapped(t *testing.T) {
	w := newImagesWorld(t, map[string]string{ownImageKey: "base", mateImageKey: "unbuilt"})
	w.own(t, map[string]string{ownImageKey: "base"})
	out := w.run(t, "update") + updateLogs(t)
	for _, want := range []string{"(2 mapped entries)", "the image of unbuilt is not built yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("update does not say %q:\n%s", want, out)
		}
	}
}

// TestSeedReposKeepsTheKeysItEnrols: the old allow-list does not judge the keys
// of a repository this publish enrols from the shared config.
func TestSeedReposKeepsTheKeysItEnrols(t *testing.T) {
	w := newImagesWorld(t, map[string]string{goneImageKey: "base"})
	w.run(t, "project", "policy", "publish", "--seed-repos")
	w.wantNode(t, map[string]string{goneImageKey: "base"})
}

// TestAgentPublishKeepsAnUnenrolledKey: dropping the keys of a repository no
// longer enrolled is a person's publish.
func TestAgentPublishKeepsAnUnenrolledKey(t *testing.T) {
	published := map[string]string{goneImageKey: "base", mateImageKey: "base"}
	w := newImagesWorld(t, published)
	w.own(t, nil)
	w.shareDocument(t)
	t.Setenv("CLAUDECODE", "1")
	w.run(t, "project", "policy", "publish")
	w.wantNode(t, published)
}

// TestPublishedEmptyMapIsFinishedByUpdate: the policy door leaves the {} in the
// config and says so; update takes it out, and what another machine adds stays.
func TestPublishedEmptyMapIsFinishedByUpdate(t *testing.T) {
	images := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	w := newImagesWorld(t, images)
	w.own(t, images)
	b := w.shareDocument(t)
	w.own(t, map[string]string{})
	out := w.run(t, "project", "policy", "publish")
	const line = "workflow_images: {} clears published entries at every publish while it is in this config; run fugaro update to drop it"
	if !strings.Contains(out, line+"\n") {
		t.Errorf("the publish does not say the {} stays:\n%s", out)
	}
	w.converge(t, nil)
	if got := w.localConfig(t).WorkflowImages; got != nil {
		t.Errorf("the config still holds workflow_images %v", got)
	}
	data, _, err := b.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "workflow_images") {
		t.Errorf("the project config still holds workflow_images:\n%s", data)
	}
	mate := map[string]string{mateImageKey: "team"}
	w.publish(t, mate)
	w.run(t, "project", "policy", "publish")
	w.wantNode(t, mate)
}

// TestEmptyMapClearsNothingOverAnUnreadableNode: whether the node moved cannot
// be read, so nothing is taken from it.
func TestEmptyMapClearsNothingOverAnUnreadableNode(t *testing.T) {
	e := repoJobImagesEngine(t, newInitRig(t))
	e.lc.Budget = nil
	e.lc.PolicyGeneration = generationOld
	e.lc.WorkflowImages = map[string]string{}
	node := projectpolicy.WorkflowImages{mateImageKey: "base"}
	e.settleWorkflowImages(t.Context(), &projectpolicy.Policy{WorkflowImages: node})
	if got := workflowImagesForPublish(e.lc, node); !maps.Equal(got, node) {
		t.Errorf("the publish would write %v, want %v kept", got, node)
	}
}

// TestPolicyStageBehindKeepsThePublishedValue: a door that settles nothing first
// (settings set) reaches the policy stage with its own older line.
func TestPolicyStageBehindKeepsThePublishedValue(t *testing.T) {
	f := newProjectFixture(t, "policy_generation: "+generationOld+"\nworkflow_images:\n  "+mateImageKey+": base\n")
	node := currentPolicyNode()
	node["workflow_images"] = policyMapBlockOn(t, projectpolicy.WorkflowImages{mateImageKey: "team"})
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := publishedPolicy(t, f).WorkflowImages[mateImageKey]; got != "team" {
		t.Errorf("the node's %s is %q, want the published team", mateImageKey, got)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if got := lc.WorkflowImages[mateImageKey]; got != "team" {
		t.Errorf("the config's %s is %q, want the published team", mateImageKey, got)
	}
}

// TestKeptEntryRemovalAsTheLineSays: the published entry the kept line names
// leaves the node by the steps it gives, whether or not the project config still
// holds it, and no machine's next update brings it back.
func TestKeptEntryRemovalAsTheLineSays(t *testing.T) {
	own := map[string]string{ownImageKey: "base"}
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	for name, document := range map[string]map[string]string{"in the project config": both, "in the node alone": own} {
		t.Run(name, func(t *testing.T) {
			w := newImagesWorld(t, both)
			w.own(t, document)
			w.shareDocument(t)
			w.own(t, both)
			w.run(t, "update")
			w.own(t, own)
			w.converge(t, own)
		})
	}
}

// lostWorld is both machines' map published by one update, then a project config
// that lost mate: another machine's interrupted update, or its rollback. This
// config neither names mate nor was written from a project config that did.
func lostWorld(t *testing.T) *imagesWorld {
	t.Helper()
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	own := map[string]string{ownImageKey: "base"}
	w := newImagesWorld(t, both)
	w.own(t, both)
	b := w.shareDocument(t)
	w.run(t, "update")
	lost := moveDocument(t, b, func(data []byte) ([]byte, error) {
		return yamledit.RemoveKey(data, []string{"workflow_images", mateImageKey})
	})
	w.own(t, own)
	w.edit(t, func(data []byte) ([]byte, error) {
		return yamledit.SetScalar(data, []string{"project_config_generation"}, strconv.FormatInt(lost, 10))
	})
	return w
}

// TestUpdateNamesAnEntryTheProjectConfigLost: an interrupted removal keeps the
// entry on the node, and the way update names takes it out.
func TestUpdateNamesAnEntryTheProjectConfigLost(t *testing.T) {
	const line = "workflow_images: kept 1 not in the project config"
	const how = "; to remove one, add it, run fugaro update, delete it, run it again"
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	own := map[string]string{ownImageKey: "base"}
	for _, gen := range []string{"recorded", "behind", "absent"} {
		t.Run(gen, func(t *testing.T) {
			w := lostWorld(t)
			w.record(t, map[string]string{"recorded": nodeEtagOf(t, w.convergeRig), "behind": generationOld}[gen])
			out := w.converge(t, both)
			if !strings.Contains(out, line+how) {
				t.Errorf("update does not say what it kept:\n%s", out)
			}
			t.Setenv("CLAUDECODE", "1")
			if out := w.run(t, "update"); !strings.Contains(out, line) || strings.Contains(out, how) {
				t.Errorf("an agent's update names a way it cannot take:\n%s", out)
			}
			t.Setenv("CLAUDECODE", "")
			w.own(t, both)
			w.converge(t, both)
			w.own(t, own)
			if out := w.converge(t, own); strings.Contains(out, "workflow_images: kept") {
				t.Errorf("update says it kept what it removed:\n%s", out)
			}
		})
	}
}

// TestUpdateNamesAPublishedValueItReplaces: the change reached the node alone and
// this file is not behind it, so this file wins and update says over what.
func TestUpdateNamesAPublishedValueItReplaces(t *testing.T) {
	for _, gen := range []string{"recorded", "absent"} {
		t.Run(gen, func(t *testing.T) {
			base := map[string]string{mateImageKey: "base"}
			w := newImagesWorld(t, base)
			w.own(t, base)
			w.shareDocument(t)
			w.publish(t, map[string]string{mateImageKey: "team"})
			w.record(t, map[string]string{"recorded": nodeEtagOf(t, w.convergeRig)}[gen])
			out := w.converge(t, base)
			if want := "workflow_images[" + mateImageKey + "]: this config's base replaces the published team\n"; !strings.Contains(out, want) {
				t.Errorf("update does not name the value it replaces:\n%s", out)
			}
		})
	}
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

// TestUpdateKeepsAnUnknownPolicyKey: a node a newer Fugaro added a key to still
// takes this one's publish, and update names the key once.
func TestUpdateKeepsAnUnknownPolicyKey(t *testing.T) {
	w := newImagesWorld(t, nil)
	node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
	node["future_key"] = map[string]any{"a": "b"}
	w.db.Set(projectpolicy.PathShared(), node)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	own := map[string]string{ownImageKey: "base"}
	w.own(t, own)
	out := w.converge(t, own)
	if screen, _, _ := strings.Cut(out, "Log: "); strings.Count(screen, "policy: ignored future_key") != 1 {
		t.Errorf("update does not name the key once:\n%s", out)
	}
	if raw := nodeJSONOf(t, w.convergeRig); !strings.Contains(raw, `"future_key":{"a":"b"}`) {
		t.Errorf("update dropped the key:\n%s", raw)
	}
}

// TestBareImagesMapMergesAsEmpty: `workflow_images:` with no value is `{}`, so
// another machine's added entry is no conflict.
func TestBareImagesMapMergesAsEmpty(t *testing.T) {
	const other = "workflow_images:\n  a: x\n"
	for name, tc := range map[string]struct{ base, ours, want string }{
		"no base map":   {"project: p\n", "project: p\nworkflow_images:\n", "a: x"},
		"bare base too": {"project: p\nworkflow_images:\n", "project: p\nworkflow_images:\n", "a: x"},
		"base entry":    {"project: p\nworkflow_images:\n  b: y\n", "project: p\nworkflow_images:\n", "a: x"},
	} {
		theirs := "project: p\n" + other
		got, err := mergeProject([]byte(tc.base), []byte(tc.ours), []byte(theirs), configmerge.Resolution{}, io.Discard, false, nil, false)
		if err != nil || !strings.Contains(string(got), tc.want) {
			t.Errorf("%s: %v %s", name, err, got)
		}
	}
}

// TestEmptyMapWithUnreadConfigSaysSo: {} still clears, and says what it did not read.
func TestEmptyMapWithUnreadConfigSaysSo(t *testing.T) {
	lc := &localcfg.Config{WorkflowImages: map[string]string{}}
	line := dropRemovedWorkflowImages(context.Background(), filepath.Join(t.TempDir(), "none.yaml"), lc, projectpolicy.WorkflowImages{ownImageKey: "base"}, false)
	if want := "workflow_images: {} cleared 1 entries; the project config was not read"; line != want {
		t.Errorf("line = %q, want %q", line, want)
	}
}

func TestUnknownPolicyKeyHint(t *testing.T) {
	line := unknownPolicyKeysLine(&projectpolicy.Policy{UnknownKeys: []string{"alow_repos"}})
	if !strings.Contains(line, "(did you mean allow_repos?)") {
		t.Error(line)
	}
	if line := unknownPolicyKeysLine(&projectpolicy.Policy{UnknownKeys: []string{"future_key"}}); strings.Contains(line, "did you mean") {
		t.Error(line)
	}
}
