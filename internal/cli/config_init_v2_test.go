package cli

//fugaro:labels config,project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
)

// The version a new fugaro.yaml is written at (T6, docs/command-lists). The
// printed template and every file a new repository starts from are version 2
// (the list form); `config init` and the enroll starter write version 1 until
// the project's required-CLI stamp reaches this release, then version 2
// (D3953), because a version-2 file is refused by an installation whose
// credentials service still runs an older release (F2).

// TestConfigExampleIsV2: `fugaro config example` prints the embedded template,
// and the template a repository starts from is version 2 — its workflows write
// each of the six commands as a list of lines (D3950).
func TestConfigExampleIsV2(t *testing.T) {
	var doc struct {
		Version   int `yaml:"version"`
		Workflows map[string]struct {
			Commands map[string]any `yaml:"commands"`
		} `yaml:"workflows"`
	}
	if err := yaml.Unmarshal(config.Example, &doc); err != nil {
		t.Fatalf("example.yaml does not parse: %v", err)
	}
	if doc.Version != 2 {
		t.Fatalf("example.yaml is version %d, want 2", doc.Version)
	}
	if len(doc.Workflows) == 0 {
		t.Fatal("example.yaml declares no workflow")
	}
	for name, wf := range doc.Workflows {
		for _, key := range []string{"build", "test"} {
			items, ok := wf.Commands[key].([]any)
			if !ok {
				t.Errorf("workflow %s: commands.%s is %T, want a list", name, key, wf.Commands[key])
				continue
			}
			if len(items) == 0 {
				t.Errorf("workflow %s: commands.%s is an empty list", name, key)
			}
		}
	}
	// And this release reads it: the version rule is enforced on the file's own
	// tree (R3), so a list in a version-2 file really is what a reader gets.
	if _, problems := config.Parse(config.Example); len(problems) > 0 {
		t.Fatalf("config.Parse refuses the example: %v", problems)
	}
}

// configInitWritesAtStamp runs `config init` as release whose project's
// required-CLI stamp is min, and returns the fugaro.yaml it wrote.
func configInitWritesAtStamp(t *testing.T, release, min string) string {
	t.Helper()
	r := newFenceRig(t)
	r.above(min)
	prev := Version
	Version = release
	t.Cleanup(func() { Version = prev })

	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, testProjectLayer)
	dir := layerCheckout(t, f, minimalAnchored)
	if err := os.Remove(filepath.Join(dir, "fugaro.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute(t, "config", "init", "--project", "aurora"); err != nil {
		t.Fatalf("config init: %v", err)
	}
	return readFileString(t, filepath.Join(dir, "fugaro.yaml"))
}

// TestConfigInitWritesV1BelowStamp: a repository whose installation has not run
// `fugaro update` of this release gets the version every reader of that
// installation still reads (D3953).
func TestConfigInitWritesV1BelowStamp(t *testing.T) {
	if got := configInitWritesAtStamp(t, "0.40.0", "0.39.0"); !strings.HasPrefix(got, "version: 1\n") {
		t.Fatalf("config init below the stamp wrote %q, want version 1", got)
	}
}

// TestConfigInitWritesV2AtStamp: once the stamp names this release, the
// installation's readers are new enough for the list form (D3953).
func TestConfigInitWritesV2AtStamp(t *testing.T) {
	if got := configInitWritesAtStamp(t, "0.40.0", "0.40.0"); !strings.HasPrefix(got, "version: 2\n") {
		t.Fatalf("config init at the stamp wrote %q, want version 2", got)
	}
}

// TestEnrollStarterFollowsStamp: `project repos add`'s starter fugaro.yaml is
// written at the same version config init writes, by the same rule (D3953): a
// version-1 installation gets version 1, and a repository is never handed a
// file its installation's own readers would refuse (F2).
func TestEnrollStarterFollowsStamp(t *testing.T) {
	starterAt := func(t *testing.T, release, min string) string {
		t.Helper()
		r := newFenceRig(t)
		r.above(min)
		prev := Version
		Version = release
		t.Cleanup(func() { Version = prev })

		rig := enrolRig(t)
		publishedLayerAt(t, rig, testProjectLayer)
		host := useStarterHost(t, &starterHost{})
		if err := os.Remove(enrolCheckoutFile(t)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := rig.enrol(t, enrolRepo); err != nil {
			t.Fatalf("project repos add %s: %v", enrolRepo, err)
		}
		if len(host.got) != 1 {
			t.Fatalf("publishes = %d, want 1", len(host.got))
		}
		return string(host.got[0].Bytes)
	}
	t.Run("below", func(t *testing.T) {
		if got := starterAt(t, "0.40.0", "0.39.0"); !strings.HasPrefix(got, "version: 1\n") {
			t.Fatalf("the starter below the stamp is %q, want version 1", got)
		}
	})
	t.Run("at", func(t *testing.T) {
		if got := starterAt(t, "0.40.0", "0.40.0"); !strings.HasPrefix(got, "version: 2\n") {
			t.Fatalf("the starter at the stamp is %q, want version 2", got)
		}
	})
}
