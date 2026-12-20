package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestLiftedRowsAreProjectOnly (D3237, lift L8): every lifted key's row in the
// settings surface gives it the project scope and no repository scope. The
// settings surface is two documents a person and a consumer read before an
// edit — the registry row, whose Layers are the layers `settings set --layer`
// admits, and the schema's $defs.keyDefaults entry, which is what a consumer of
// the settings document draws an edit from — and release B (XB3) is where a
// repository's file stops writing each of the nineteen keys, so neither surface
// may still offer the repository scope for one.
//
// The one key with no layer of this table is ab.rate: what replaced it is
// `ab.repos.<owner/name>` in the layer file's own ab: block, a path
// config.Scopes does not govern (InNoLayer), and the row's own sentence names
// the project as its owner — so the key is held here to that and not to a
// project row it must not have.
//
// This is the coverage the settings half shares with the config: the rows come
// from config.Scopes, so a lifted key that regained InRepo would widen this
// surface with it, and this test is the second place that goes red.
func TestLiftedRowsAreProjectOnly(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", "settings.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs struct {
			KeyDefaults struct {
				Properties map[string]struct {
					Description string `json:"description"`
				} `json:"properties"`
			} `json:"keyDefaults"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	props := doc.Defs.KeyDefaults.Properties
	if len(props) == 0 {
		t.Fatal("settings.schema.json has no $defs.keyDefaults.properties")
	}
	for _, k := range config.LiftedKeys {
		r, ok := Lookup(k.Key)
		if !ok {
			t.Errorf("%s: no registry row, and the key is one a repository's file may not write from release B on", k.Key)
			continue
		}
		for _, l := range r.Layers {
			if l != LayerProject && l != LayerFlag {
				t.Errorf("%s: the registry admits the %s layer, and a lifted key is the project's (D3237): %v", k.Key, l, r.Layers)
			}
		}
		if k.Key == "ab.rate" || strings.HasPrefix(k.Key, "model_grades.") {
			if len(r.Layers) != 0 {
				t.Errorf("ab.rate: Layers = %v, want none: the path a repository wrote is one no layer of this table sets, and its replacement (ab.repos.<owner/name>) is the project layer's own ab: block", r.Layers)
			}
		} else if !slices.Contains(r.Layers, LayerProject) {
			t.Errorf("%s: Layers = %v, want the project layer among them: the key's home is the project layer's defaults (D3237)", k.Key, r.Layers)
		}
		// The schema's own statement of the same fact: the entry is there, and
		// it names the home the key moved to, so a consumer that reads the key
		// out of the settings document reads where it lives now.
		entry, ok := props[k.Key]
		if !ok {
			t.Errorf("%s: no $defs.keyDefaults entry", k.Key)
			continue
		}
		if !strings.Contains(entry.Description, k.Home) {
			t.Errorf("%s: the schema entry says %q, and the home the key moved to is %s (D3237)", k.Key, entry.Description, k.Home)
		}
	}
}
