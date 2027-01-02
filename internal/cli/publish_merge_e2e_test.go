package cli

//fugaro:labels project,update

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

const (
	mineCatalog = "image_catalog:\n  entries:\n    - name: mine\n      source:\n        kind: image\n        image: example.com/mine:1\n      default: true\n"
	mineAllow   = "  scan_allow:\n    - {rule: private-key, path: usr/share/sample, entry: mine}\n"
	mineImages  = "repo_images:\n  github/acme/mine: mine\n"
	goneImage   = "  github/acme/app: mine\n"
)

// imageWorld is this machine's config with config appended, and a node holding
// another machine's entry beside whatever extra adds.
func newImageWorld(t *testing.T, config string, extra func(node map[string]any)) *imagesWorld {
	t.Helper()
	w := newImagesWorld(t, nil)
	w.edit(t, func(b []byte) ([]byte, error) {
		if lc := w.localConfig(t); lc.ImageCatalog != nil || lc.RepoImages != nil {
			t.Fatalf("the config already states images:\n%s", b)
		}
		return append(b, config...), nil
	})
	node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
	node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{"github/acme/other": "theirs"})
	node["image_catalog"] = map[string]any{"entries": []any{map[string]any{
		"name": "theirs", "default": true, "source": map[string]any{"kind": "image", "image": "example.com/theirs:1"}}}}
	node["image_egress"] = map[string]any{"theirs": []any{"example.org:443"}}
	if extra != nil {
		extra(node)
	}
	w.db.Set(projectpolicy.PathShared(), node)
	return w
}

// withTheirs adds the other machine's catalog entry to the project config.
func withTheirs(doc []byte) []byte {
	m := regexp.MustCompile(`(?m)^( *)- name: mine$`).FindSubmatchIndex(doc)
	if m == nil {
		return doc
	}
	in := string(doc[m[2]:m[3]])
	item := in + "- name: theirs\n" + in + "  source: {kind: image, image: example.com/theirs:1}\n" + in + "  egress: [\"example.org:443\"]\n"
	return slices.Concat(doc[:m[0]], []byte(item), doc[m[0]:])
}

// teammatePublishes puts the other machine's entries into the project config.
func teammatePublishes(t *testing.T, w *imagesWorld) {
	t.Helper()
	moveDocument(t, w.shareDocument(t), func(b []byte) ([]byte, error) {
		b, err := yamledit.SetScalar(b, []string{"repo_images", "github/acme/other"}, "theirs")
		if err != nil {
			return nil, err
		}
		return withTheirs(b), nil
	})
}

func catalogNames(p *projectpolicy.Policy) (names []string) {
	if p.ImageCatalog != nil {
		for _, e := range p.ImageCatalog.Entries {
			names = append(names, e.Name)
		}
	}
	slices.Sort(names)
	return names
}

// TestPublishKeepsAnotherMachinesImages is #6764: neither door drops the
// repo_images key or the catalog entry another machine published.
func TestPublishKeepsAnotherMachinesImages(t *testing.T) {
	for _, door := range [][]string{{"update"}, {"project", "policy", "publish"}} {
		for _, gen := range []string{"recorded", "behind", "absent"} {
			t.Run(strings.Join(door, " ")+" "+gen, func(t *testing.T) {
				if door[0] == "project" && gen == "behind" {
					t.Skip("the explicit publish refuses a config behind the node")
				}
				w := newImageWorld(t, mineCatalog+mineImages, nil)
				teammatePublishes(t, w)
				switch gen {
				case "recorded":
					w.record(t, nodeEtagOf(t, w.convergeRig))
				case "absent":
					w.record(t, "")
				default:
					w.record(t, generationOld)
				}
				out := w.run(t, door...)
				p := convergeNode(t, w.convergeRig)
				if p.RepoImages["github/acme/other"] != "theirs" || p.RepoImages["github/acme/mine"] != "mine" {
					t.Errorf("repo_images = %v\n%s", p.RepoImages, out)
				}
				if names := catalogNames(p); !slices.Equal(names, []string{"mine", "theirs"}) || len(p.EgressFor("theirs")) != 1 {
					t.Errorf("catalog = %v, egress %v\n%s", names, p.ImageEgress, out)
				}
			})
		}
	}
}

// TestUpdateKeepsImagesNoConfigHeld: an image only the node holds stays and is
// counted, since nobody is known to have removed it. A leak-scan allowance no
// config lists goes (#7883).
func TestUpdateKeepsImagesNoConfigHeld(t *testing.T) {
	for _, gen := range []string{"recorded", "behind"} {
		t.Run(gen, func(t *testing.T) {
			w := newImageWorld(t, mineCatalog+mineImages, func(node map[string]any) {
				node["image_scan_allow"] = []any{map[string]any{"rule": "private-key", "path": "usr/share/sample", "entry": "theirs"}}
			})
			w.shareDocument(t)
			w.record(t, generationOld)
			if gen == "recorded" {
				w.record(t, nodeEtagOf(t, w.convergeRig))
			}
			for i := range 2 {
				out := w.run(t, "update")
				p := convergeNode(t, w.convergeRig)
				if p.RepoImages["github/acme/other"] != "theirs" || !slices.Equal(catalogNames(p), []string{"mine", "theirs"}) || len(p.EgressFor("theirs")) != 1 {
					t.Fatalf("published %v, %v\n%s", p.RepoImages, catalogNames(p), out)
				}
				if len(p.ImageScanAllow) != 0 {
					t.Errorf("the allowance stayed: %v", p.ImageScanAllow)
				}
				if i == 0 && (!strings.Contains(out, "repo_images: kept 1 not in this config") || !strings.Contains(out, "image_catalog: kept 1 not in this config")) {
					t.Errorf("the update does not say what it kept:\n%s", out)
				}
			}
		})
	}
}

// TestRemovedImagesLeaveTheNode: a repo_images key and a leak-scan allowance
// this machine removed leave the node, though the update publishes the project
// config first.
func TestRemovedImagesLeaveTheNode(t *testing.T) {
	published := func(node map[string]any) {
		node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{
			"github/acme/other": "theirs", "github/acme/mine": "mine", "github/acme/app": "mine"})
		node["image_scan_allow"] = []any{map[string]any{"rule": "private-key", "path": "usr/share/sample", "entry": "mine"}}
	}
	gone := func(t *testing.T, w *imagesWorld) {
		t.Helper()
		for range 2 {
			out := w.run(t, "update")
			p := convergeNode(t, w.convergeRig)
			if p.RepoImages["github/acme/app"] != "" || len(p.ImageScanAllow) != 0 {
				t.Fatalf("removed entries stayed: %v, %v\n%s", p.RepoImages, p.ImageScanAllow, out)
			}
			if p.RepoImages["github/acme/other"] != "theirs" || !slices.Contains(catalogNames(p), "theirs") {
				t.Fatalf("another machine's entries went: %v, %v\n%s", p.RepoImages, catalogNames(p), out)
			}
		}
	}
	t.Run("a teammate's edit waits in the project config", func(t *testing.T) {
		w := newImageWorld(t, mineCatalog+mineAllow+mineImages+goneImage, published)
		b := w.shareDocument(t)
		moveDocument(t, b, func(b []byte) ([]byte, error) {
			b, err := yamledit.SetScalar(b, []string{"repo_images", "github/acme/other"}, "theirs")
			if err != nil {
				return nil, err
			}
			return append(withTheirs(b), "max_parallel_note: teammate\n"...), nil
		})
		w.edit(t, func(data []byte) ([]byte, error) {
			s := strings.Replace(string(data), goneImage, "", 1)
			i := strings.Index(s, "scan_allow:")
			if i < 0 || s == string(data) {
				t.Fatalf("nothing to remove:\n%s", data)
			}
			start := strings.LastIndex(s[:i], "\n") + 1
			end := strings.Index(s, "repo_images:")
			return []byte(s[:start] + s[end:]), nil
		})
		w.record(t, nodeEtagOf(t, w.convergeRig))
		gone(t, w)
	})
}

// spareWorld is a node with an entry and a mapping no config holds, and an admin
// who can run the image commands.
func spareWorld(t *testing.T, config string, extra func(node map[string]any)) *imagesWorld {
	t.Helper()
	w := newImageWorld(t, config, func(node map[string]any) {
		cat := node["image_catalog"].(map[string]any)
		cat["entries"] = append(cat["entries"].([]any), map[string]any{
			"name": "spare", "source": map[string]any{"kind": "image", "image": "example.com/spare:1"}})
		node["image_egress"] = map[string]any{"theirs": []any{"example.org:443"}, "spare": []any{"example.org:443"}}
		node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{
			"github/acme/other": "theirs", "github/acme/third": "theirs"})
		if extra != nil {
			extra(node)
		}
	})
	w.shareDocument(t)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	w.run(t, "update")
	userPairAs(t, settingsAccessProjectUser)
	w.db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(settingsAccessProjectUser, accesslib.RoleAdmin)))
	return w
}

// TestImageRemovalReachesTheNode: what a command removed leaves the node though
// no project config ever held it, whichever command publishes it, and the record
// of it goes with it (#7883).
func TestImageRemovalReachesTheNode(t *testing.T) {
	add := func(name string) []string {
		return []string{"image", "add", name, "--image", "example.com/" + name + ":1", "--no-apply"}
	}
	for name, tc := range map[string]struct {
		gone  string
		steps [][]string
	}{
		"image rm, a config with no catalog":   {"spare", [][]string{{"image", "rm", "spare"}, {"update"}}},
		"image rm after an unpublished add":    {"spare", [][]string{add("mine"), {"image", "rm", "spare"}}},
		"image rm of a node-only publish":      {"fresh", [][]string{add("fresh"), {"project", "policy", "publish"}, {"image", "rm", "fresh"}}},
		"the config published before the node": {"spare", [][]string{{"image", "rm", "spare", "--no-apply"}, {"update", "--publish-config"}, {"apply"}}},
		"image map rm, then update":            {"github/acme/third", [][]string{{"image", "map", "rm", "github/acme/third"}, {"update"}}},
		"image map rm, then a policy publish":  {"github/acme/third", [][]string{{"image", "map", "rm", "github/acme/third"}, {"project", "policy", "publish"}}},
	} {
		t.Run(name, func(t *testing.T) {
			w := spareWorld(t, "", nil)
			var out string
			for _, args := range tc.steps {
				out += w.run(t, args...)
			}
			p := convergeNode(t, w.convergeRig)
			if slices.Contains(catalogNames(p), tc.gone) || p.RepoImages[tc.gone] != "" {
				t.Errorf("the removal did not reach the node: %v, %v\n%s", catalogNames(p), p.RepoImages, out)
			}
			if !slices.Contains(catalogNames(p), "theirs") || p.RepoImages["github/acme/other"] != "theirs" {
				t.Errorf("another machine's went too: %v, %v\n%s", catalogNames(p), p.RepoImages, out)
			}
			if r := w.localConfig(t).NodeRemovals; r != nil {
				t.Errorf("the record stayed: %+v\n%s", r, out)
			}
		})
	}
}

// TestASpentImageRemovalDeletesNothing: a removal another machine made first is
// dropped from the record, so an entry published under that name later stays.
func TestASpentImageRemovalDeletesNothing(t *testing.T) {
	w := spareWorld(t, "", nil)
	w.run(t, "image", "rm", "spare", "--no-apply")
	if r := w.localConfig(t).NodeRemovals; r == nil || !slices.Equal(r.Images, []string{"spare"}) {
		t.Fatalf("the removal is not recorded: %+v", r)
	}
	node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
	with := node["image_catalog"]
	egress := node["image_egress"]
	node["image_catalog"] = map[string]any{"entries": []any{map[string]any{
		"name": "theirs", "default": true, "source": map[string]any{"kind": "image", "image": "example.com/theirs:1"}}}}
	node["image_egress"] = map[string]any{"theirs": []any{"example.org:443"}}
	w.db.Set(projectpolicy.PathShared(), node)
	out := w.run(t, "update")
	if r := w.localConfig(t).NodeRemovals; r != nil {
		t.Errorf("the spent removal stayed: %+v\n%s", r, out)
	}
	node = maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
	node["image_catalog"], node["image_egress"] = with, egress
	w.db.Set(projectpolicy.PathShared(), node)
	out = w.run(t, "update")
	if got := catalogNames(convergeNode(t, w.convergeRig)); !slices.Contains(got, "spare") {
		t.Errorf("a teammate's later entry went: %v\n%s", got, out)
	}
}

// TestImageRmRefusesAnEntryOnlyTheNodeMaps: the publish keeps that mapping, so
// it would name an entry no catalog has.
func TestImageRmRefusesAnEntryOnlyTheNodeMaps(t *testing.T) {
	w := spareWorld(t, mineImages, func(node map[string]any) {
		node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{"github/acme/other": "spare"})
	})
	before := readFileString(t, w.cfg)
	_, _, err := executeStdin(t, "", "image", "rm", "spare")
	if err == nil || !strings.Contains(err.Error(), "github/acme/other") || readFileString(t, w.cfg) != before {
		t.Errorf("removed: %v", err)
	}
}

// TestRecordImageRemovals: only what the node holds is recorded, and a name the
// file states again is not a removal.
func TestRecordImageRemovals(t *testing.T) {
	node := &projectpolicy.Policy{RepoImages: projectpolicy.RepoImages{"github/acme/a": "x"}}
	lc := &localcfg.Config{}
	recordImageRemovals(lc, node, []string{"x"}, []string{"github/acme/a", "github/acme/b"})
	if r := lc.NodeRemovals; r == nil || len(r.Images) != 0 || !slices.Equal(r.RepoImages, []string{"github/acme/a"}) {
		t.Fatalf("recorded %+v", r)
	}
	lc.RepoImages = map[string]string{"github/acme/a": "y"}
	recordImageRemovals(lc, nil, nil, nil)
	if lc.NodeRemovals != nil {
		t.Errorf("a restated key stayed recorded: %+v", lc.NodeRemovals)
	}
}

// TestBehindWithNoProjectConfigAddsNoAllowance: an allowance another machine
// removed is not republished by a stale file that nothing can judge.
func TestBehindWithNoProjectConfigAddsNoAllowance(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineAllow+mineImages, nil)
	w.record(t, generationOld)
	out, errOut, _ := executeStdin(t, "", "update")
	if p := convergeNode(t, w.convergeRig); len(p.ImageScanAllow) != 0 {
		t.Errorf("the removed allowance is back: %v\n%s%s", p.ImageScanAllow, out, errOut)
	}
}
