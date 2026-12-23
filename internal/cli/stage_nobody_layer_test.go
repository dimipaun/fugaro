package cli

//fugaro:labels layer, update

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// nobody is a session with no terminal and no coding agent's marker.
func nobody(t *testing.T) {
	t.Helper()
	noTerminal(t)
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
}

// TestLayerStageSeedsWithNobodyAtTheSession: seed, shell and re-seed are this
// machine's own file, written with one line (D4846).
func TestLayerStageSeedsWithNobodyAtTheSession(t *testing.T) {
	for name, tc := range map[string]struct{ published, local, generation, want, says string }{
		"seed":   {testProjectLayer, "", "", testProjectLayer, layerSeedWhat},
		"shell":  {"", "", "", "project: aurora", layerShellWhat},
		"reseed": {testProjectLayer, localEdit, "7", testProjectLayer, "the file this run replaced is at "},
	} {
		t.Run(name, func(t *testing.T) {
			nobody(t)
			r := newLayerStageRig(t, tc.published, tc.local, tc.generation)
			if _, err := r.s.Apply(context.Background(), initflow.Env{}); err != nil {
				t.Fatalf("apply: %v\n%s", err, r.out)
			}
			if got := readFileString(t, localLayerPath(t)); !strings.Contains(got, tc.want) {
				t.Errorf("the local layer file is:\n%s", got)
			}
			// The confirmation writes to the command's output, the stage to the run's.
			if !strings.Contains(r.out.String(), tc.says) {
				t.Errorf("no line %q:\n%s", tc.says, r.out)
			}
		})
	}
}

// TestLayerPublishWithNobodyAtTheSessionIsCut: the published layer is every
// repository's base, so it waits for a person, --yes or not.
func TestLayerPublishWithNobodyAtTheSessionIsCut(t *testing.T) {
	for name, tc := range map[string]struct{ yes, ask bool }{"bare": {}, "yes": {yes: true}, "ask": {ask: true}} {
		t.Run(name, func(t *testing.T) {
			nobody(t)
			r := newLayerStageRigFor(t, testProjectLayer, localEdit, "0", &initOptions{door: updateDoor.name, ask: tc.ask})
			if _, err := r.s.Apply(context.Background(), initflow.Env{Yes: tc.yes}); err != nil {
				t.Fatalf("apply: %v\n%s", err, r.out)
			}
			if got, _ := rigorObject(t, r); got != testProjectLayer {
				t.Errorf("the edit was published:\n%s", got)
			}
			if !strings.Contains(r.out.String(), "update at a terminal") {
				t.Errorf("no line names fugaro update:\n%s", r.out)
			}
			if err := r.s.Verify(context.Background()); err != nil {
				t.Errorf("verify after the cut: %v", err)
			}
		})
	}
}

func cloneURLImportFixture(t *testing.T) (*projectFixture, *migrationRig) {
	t.Helper()
	f := newProjectFixture(t, "")
	marker := os.Getenv("CLAUDECODE")
	t.Setenv("CLAUDECODE", "")
	nodeWithCloneURLs(t, f)
	t.Setenv("CLAUDECODE", marker)
	return f, newMigrationRig(t, f, &initOptions{})
}

func TestCloneURLImportWithNobodyAtTheSession(t *testing.T) {
	nobody(t)
	f, h := cloneURLImportFixture(t)
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if got := readFileString(t, f.path); !strings.Contains(got, "clone_urls") {
		t.Errorf("the block was not imported:\n%s\n%s", got, out)
	}
}

func staleNodeFixture(t *testing.T) (*projectFixture, *migrationRig) {
	t.Helper()
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	f.db.Set(projectpolicy.PathShared(), derivedV3Node(map[string]any{
		"budget": map[string]any{"mode": "enforce", "per_run_usd": 9},
	}))
	h := newMigrationRig(t, f, &initOptions{})
	blockBudgetConfig(t, f)
	return f, h
}

func TestPolicyReseedWithNobodyAtTheSessionNamesTheBackup(t *testing.T) {
	nobody(t)
	f, h := staleNodeFixture(t)
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if got := readFileString(t, f.path); !strings.Contains(got, "per_run_usd: 9") {
		t.Errorf("the config was not re-seeded:\n%s", got)
	}
	if !strings.Contains(out, ".bak-") {
		t.Errorf("no line names the backup:\n%s", out)
	}
}

func TestStageWritesStillRefuseAnAgentSession(t *testing.T) {
	noTerminal(t)
	t.Setenv("CLAUDECODE", "1")
	for name, local := range map[string]string{"seed": "", "publish": localEdit} {
		r := newLayerStageRig(t, testProjectLayer, local, "0")
		if _, err := r.s.Apply(context.Background(), initflow.Env{}); err == nil {
			t.Errorf("%s: an agent's session was not refused:\n%s", name, r.out)
		}
	}
	for name, mk := range map[string]func(*testing.T) (*projectFixture, *migrationRig){
		"clone URL import": cloneURLImportFixture, "re-seed": staleNodeFixture,
	} {
		f, h := mk(t)
		before := readFileString(t, f.path)
		if out, err := h.apply(t, false); err == nil {
			t.Errorf("%s: an agent's session was not refused:\n%s", name, out)
		}
		if readFileString(t, f.path) != before {
			t.Errorf("%s: the config changed", name)
		}
	}
}
