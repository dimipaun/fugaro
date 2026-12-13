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

// configInitCheckout is the rig the config init tests run against: a checkout
// with no fugaro.yaml of its own, the project's published layer, and the fence
// rig the caller puts the stamp on, as release's binary reads it.
func configInitCheckout(t *testing.T, release string) (*fenceRig, string) {
	t.Helper()
	r := newFenceRig(t)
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
	return r, dir
}

// configInitWritesAtStamp runs `config init` as release whose project's
// required-CLI stamp is min, and returns the fugaro.yaml it wrote.
func configInitWritesAtStamp(t *testing.T, release, min string) string {
	t.Helper()
	r, dir := configInitCheckout(t, release)
	r.above(min)
	if _, _, err := execute(t, "config", "init", "--project", "aurora"); err != nil {
		t.Fatalf("config init: %v", err)
	}
	return readFileString(t, filepath.Join(dir, "fugaro.yaml"))
}

// TestConfigInitWritesV1WithoutARelease: the arms where no version can be
// chosen at all — a binary that names no release (a dev build) and a project
// whose stamp is not there — write the version every installation reads
// (D3953). Both are the fail-safe direction: a file a reader might refuse is
// never written on a guess.
func TestConfigInitWritesV1WithoutARelease(t *testing.T) {
	for _, tc := range []struct {
		name, release string
		above         string
	}{
		{name: "a dev build", release: "dev", above: "0.39.0"},
		{name: "no stamp", release: "0.40.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, dir := configInitCheckout(t, tc.release)
			if tc.above != "" {
				r.above(tc.above)
			} else {
				r.empty()
			}
			if _, _, err := execute(t, "config", "init", "--project", "aurora"); err != nil {
				t.Fatalf("config init: %v", err)
			}
			if got := readFileString(t, filepath.Join(dir, "fugaro.yaml")); !strings.HasPrefix(got, "version: 1\n") {
				t.Fatalf("wrote %q, want version 1", got)
			}
		})
	}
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

// TestConfigInitIsIdempotentAcrossTheStamp: a repository config init wrote
// before the installation's update holds version 1, and the rerun a script
// makes after that update finds the stamp at this release. The file is the one
// this command wrote, so the rerun is design §12's idempotent no-op, not the
// refusal meant for a fugaro.yaml somebody else wrote (D3953).
func TestConfigInitIsIdempotentAcrossTheStamp(t *testing.T) {
	r, dir := configInitCheckout(t, "0.40.0")
	r.above("0.39.0")
	if _, _, err := execute(t, "config", "init", "--project", "aurora"); err != nil {
		t.Fatalf("config init below the stamp: %v", err)
	}
	r.above("0.40.0")
	out, _, err := execute(t, "config", "init", "--project", "aurora")
	if err != nil {
		t.Fatalf("the rerun at the stamp: %v\n%s", err, out)
	}
	if !strings.Contains(out, "is already this minimal file") {
		t.Errorf("the rerun said %q, want the idempotent line", out)
	}
	if got := readFileString(t, filepath.Join(dir, "fugaro.yaml")); !strings.HasPrefix(got, "version: 1\n") {
		t.Errorf("the rerun rewrote the file as %q; config init never overwrites it", got)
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
