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
			const kept = "workflow_images: kept entries this config does not name (1)"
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

// TestEmptyMapBehindClearsNothing: another machine published since this config
// was written, so update leaves its entries and says how to clear them.
func TestEmptyMapBehindClearsNothing(t *testing.T) {
	published := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	w := newImagesWorld(t, published)
	w.own(t, map[string]string{})
	w.record(t, generationOld)
	out := w.converge(t, published)
	const left = "workflow_images: {} left 2 entries: another machine published since; to clear them, add it back and run fugaro update"
	if !strings.Contains(out+updateLogs(t), left) {
		t.Errorf("update does not say what it left:\n%s", out)
	}
	w.own(t, map[string]string{})
	w.converge(t, nil)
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
	const line = "workflow_images: {} clears the published map at every publish while it is in this config; run fugaro update to drop it"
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

// settledWorld is both machines' map settled by one update, then a project config
// that lost mate: another machine's interrupted update, or its rollback. This
// config neither names mate nor was written from a project config that did.
func settledWorld(t *testing.T) (*imagesWorld, *blobx.Bucket) {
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
	return w, b
}

const unnamedImage = "workflow_images: kept entries not in the project config (1); to remove one, add its line, run fugaro update, delete it, run fugaro update"

// TestUpdateFinishesARemoval: the project config lost an entry and the node never
// heard of it; one update takes it out, from a file current with the node or not.
func TestUpdateFinishesARemoval(t *testing.T) {
	for _, gen := range []string{"recorded", "behind", "absent"} {
		t.Run(gen, func(t *testing.T) {
			w, _ := settledWorld(t)
			w.record(t, map[string]string{"recorded": nodeEtagOf(t, w.convergeRig), "behind": generationOld}[gen])
			out := w.converge(t, map[string]string{ownImageKey: "base"})
			if strings.Contains(out, "workflow_images: kept") {
				t.Errorf("update says it kept what it removed:\n%s", out)
			}
		})
	}
}

// TestUpdateAfterARollback: a rollback past the generation that added an entry
// removes it at the next update, and one that brings it back keeps it.
func TestUpdateAfterARollback(t *testing.T) {
	own := map[string]string{ownImageKey: "base"}
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	w := newImagesWorld(t, own)
	w.own(t, own)
	w.shareDocument(t)
	w.run(t, "update")
	without := w.localConfig(t).ProjectConfigGeneration
	w.own(t, both)
	w.converge(t, both)
	with := w.localConfig(t).ProjectConfigGeneration
	if with == without {
		t.Fatal("update did not publish the project config")
	}
	w.run(t, "config", "rollback", without)
	w.converge(t, own)
	w.run(t, "config", "rollback", with)
	w.converge(t, both)
}

// TestUpdateKeepsAnEntryNothingProvesRemoved: no proof is no deletion, and
// update says what it kept.
func TestUpdateKeepsAnEntryNothingProvesRemoved(t *testing.T) {
	setBase := func(v any) func(*testing.T, *imagesWorld) {
		return func(t *testing.T, w *imagesWorld) {
			node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
			delete(node, "workflow_images_base")
			if v != nil {
				node["workflow_images_base"] = v
			}
			w.db.Set(projectpolicy.PathShared(), node)
		}
	}
	for name, spoil := range map[string]func(*testing.T, *imagesWorld){
		"no base on the node":          setBase(nil),
		"a base that is no string":     setBase(7),
		"a generation the bucket lost": setBase("999999"),
		"a base that cannot be read": func(t *testing.T, w *imagesWorld) {
			base, old := convergeNode(t, w.convergeRig).WorkflowImagesBase, cfgReadGeneration
			cfgReadGeneration = func(ctx context.Context, b *blobx.Bucket, key string, gen int64) ([]byte, error) {
				if strconv.FormatInt(gen, 10) == base {
					return nil, errors.New("unavailable")
				}
				return old(ctx, b, key, gen)
			}
			t.Cleanup(func() { cfgReadGeneration = old })
		},
		"an entry changed since": func(t *testing.T, w *imagesWorld) {
			w.publish(t, map[string]string{ownImageKey: "base", mateImageKey: "team"})
		},
		"an entry no generation held": func(t *testing.T, w *imagesWorld) {
			w.publish(t, map[string]string{ownImageKey: "base", "github/acme/other/api": "base"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, _ := settledWorld(t)
			spoil(t, w)
			w.record(t, nodeEtagOf(t, w.convergeRig))
			out := w.converge(t, convergeNode(t, w.convergeRig).WorkflowImages)
			if !strings.Contains(out, unnamedImage) {
				t.Errorf("update does not say what it kept:\n%s", out)
			}
		})
	}
}

// TestEntryPutBackAfterItsRemovalStays: another machine's policy publish states
// the entry again, once its removal reached the node or before it did.
func TestEntryPutBackAfterItsRemovalStays(t *testing.T) {
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	for name, finished := range map[string]bool{"after the removal": true, "before it reached the node": false} {
		t.Run(name, func(t *testing.T) {
			w, _ := settledWorld(t)
			own := w.localConfig(t).WorkflowImages
			if finished {
				w.converge(t, own)
			}
			w.own(t, both) // the other machine's file
			w.run(t, "project", "policy", "publish")
			w.wantNode(t, both)
			w.own(t, own)
			w.converge(t, both)
		})
	}
}

// TestAgentPublishFinishesNoRemoval: the removal waits for a person's update.
func TestAgentPublishFinishesNoRemoval(t *testing.T) {
	w, _ := settledWorld(t)
	both := convergeNode(t, w.convergeRig).WorkflowImages
	t.Setenv("CLAUDECODE", "1")
	w.run(t, "project", "policy", "publish")
	w.wantNode(t, both)
	t.Setenv("CLAUDECODE", "")
	w.converge(t, map[string]string{ownImageKey: "base"})
}

// TestUpdateReadsNoSettledConfigWhileTheTwoAgree: the generation the node names
// is read only for an entry the project config lacks.
func TestUpdateReadsNoSettledConfigWhileTheTwoAgree(t *testing.T) {
	both := map[string]string{ownImageKey: "base", mateImageKey: "base"}
	w := newImagesWorld(t, both)
	w.own(t, both)
	b := w.shareDocument(t)
	w.run(t, "update")
	settled := convergeNode(t, w.convergeRig).WorkflowImagesBase
	moved := moveDocument(t, b, func(data []byte) ([]byte, error) { return append(data, "\n# moved\n"...), nil })
	w.edit(t, func(data []byte) ([]byte, error) {
		return yamledit.SetScalar(data, []string{"project_config_generation"}, strconv.FormatInt(moved, 10))
	})
	old := cfgReadGeneration
	cfgReadGeneration = func(ctx context.Context, b *blobx.Bucket, key string, gen int64) ([]byte, error) {
		if strconv.FormatInt(gen, 10) == settled {
			t.Errorf("update read generation %s", settled)
		}
		return old(ctx, b, key, gen)
	}
	t.Cleanup(func() { cfgReadGeneration = old })
	w.converge(t, both)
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
