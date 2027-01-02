package cli

//fugaro:labels project,update

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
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

// TestImageRmReachesAPublishedEntryNoConfigHeld: `image rm` from a config that
// names no catalog takes the entry out of the node, and with --no-apply, which
// nothing later could finish, it refuses (#7883).
func TestImageRmReachesAPublishedEntryNoConfigHeld(t *testing.T) {
	w := newImageWorld(t, "", func(node map[string]any) {
		delete(node, "repo_images")
		cat := node["image_catalog"].(map[string]any)
		cat["entries"] = append(cat["entries"].([]any), map[string]any{
			"name": "spare", "source": map[string]any{"kind": "image", "image": "example.com/spare:1"}})
		node["image_egress"] = map[string]any{"theirs": []any{"example.org:443"}, "spare": []any{"example.org:443"}}
	})
	w.shareDocument(t)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	w.run(t, "update")
	userPairAs(t, settingsAccessProjectUser)
	w.db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(settingsAccessProjectUser, accesslib.RoleAdmin)))
	before := readFileString(t, w.cfg)
	if _, _, err := executeStdin(t, "", "image", "rm", "spare", "--no-apply"); err == nil || !strings.Contains(err.Error(), "without --no-apply") || readFileString(t, w.cfg) != before {
		t.Errorf("--no-apply: %v, file changed %v", err, readFileString(t, w.cfg) != before)
	}
	for _, args := range [][]string{{"image", "rm", "spare"}, {"update"}} {
		out := w.run(t, args...)
		if got := catalogNames(convergeNode(t, w.convergeRig)); !slices.Equal(got, []string{"theirs"}) {
			t.Fatalf("after %v: published %v\n%s", args, got, out)
		}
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
