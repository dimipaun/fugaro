package cli

//fugaro:labels project,update

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// TestPublishKeepsAnotherMachinesImages is #6764: neither door drops the
// repo_images key or the catalog entry only the node holds.
func TestPublishKeepsAnotherMachinesImages(t *testing.T) {
	for _, door := range [][]string{{"update"}, {"project", "policy", "publish"}} {
		for _, gen := range []string{"recorded", "behind", "absent"} {
			t.Run(strings.Join(door, " ")+" "+gen, func(t *testing.T) {
				if door[0] == "project" && gen == "behind" {
					t.Skip("the explicit publish refuses a config behind the node")
				}
				w := newImagesWorld(t, nil)
				w.edit(t, func(b []byte) ([]byte, error) {
					if w.localConfig(t).ImageCatalog != nil || w.localConfig(t).RepoImages != nil {
						t.Fatalf("the config already states images:\n%s", b)
					}
					return append(b, "image_catalog:\n  entries:\n    - name: mine\n      default: true\n      source: {kind: image, image: example.com/mine:1}\nrepo_images:\n  github/acme/mine: mine\n"...), nil
				})
				node := maps.Clone(w.db.Value(projectpolicy.PathShared()).(map[string]any))
				node["repo_images"] = policyMapBlockOn(t, projectpolicy.RepoImages{"github/acme/other": "theirs"})
				node["image_catalog"] = map[string]any{"entries": []any{map[string]any{
					"name": "theirs", "default": true, "source": map[string]any{"kind": "image", "image": "example.com/theirs:1"}}}}
				node["image_egress"] = map[string]any{"theirs": []any{"example.org:443"}}
				w.db.Set(projectpolicy.PathShared(), node)
				if gen == "recorded" {
					w.record(t, nodeEtagOf(t, w.convergeRig))
				} else if gen == "absent" {
					w.record(t, "")
				} else {
					w.record(t, generationOld)
				}
				out := w.run(t, door...)
				p := convergeNode(t, w.convergeRig)
				if got := p.RepoImages["github/acme/other"]; got != "theirs" {
					t.Errorf("repo_images = %v\n%s", p.RepoImages, out)
				}
				if got := p.RepoImages["github/acme/mine"]; got != "mine" {
					t.Errorf("repo_images = %v\n%s", p.RepoImages, out)
				}
				var names []string
				if p.ImageCatalog != nil {
					for _, e := range p.ImageCatalog.Entries {
						names = append(names, e.Name)
					}
				}
				slices.Sort(names)
				if !slices.Equal(names, []string{"mine", "theirs"}) || len(p.EgressFor("theirs")) != 1 {
					t.Errorf("catalog = %v, egress %v\n%s", names, p.ImageEgress, out)
				}
				if door[0] != "update" {
					return
				}
				// A key this machine published and then deleted is removed.
				w.edit(t, func(b []byte) ([]byte, error) {
					return yamledit.SetScalar(b, []string{"repo_images", "github/acme/app"}, "mine")
				})
				w.run(t, "update")
				w.shareDocument(t)
				w.edit(t, func(b []byte) ([]byte, error) {
					return yamledit.RemoveKey(b, []string{"repo_images", "github/acme/app"})
				})
				out = w.run(t, "update")
				got := convergeNode(t, w.convergeRig).RepoImages
				if got["github/acme/app"] != "" || got["github/acme/other"] != "theirs" {
					t.Errorf("repo_images after a removal = %v\n%s", got, out)
				}
			})
		}
	}
}
