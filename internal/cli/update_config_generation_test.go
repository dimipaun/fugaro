package cli

//fugaro:labels update

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

func generationRun(t *testing.T) *initRun {
	t.Helper()
	isolateProjects(t, t.TempDir())
	t.Chdir(t.TempDir())
	cmd := newSetupCmd()
	cmd.SetOut(&bytes.Buffer{})
	r := newInitRun(cmd, &initOptions{yes: true, cloud: cloudOptions{stderr: discard}})
	r.repoDoor, r.repLog = true, detailSink{&bytes.Buffer{}}
	return r
}

const generationConfig = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
project_config_generation: "%s"
`

func readJoined(t *testing.T, path string) []byte {
	t.Helper()
	b, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func generationOf(t *testing.T, path string) string {
	t.Helper()
	return parseLocalConfig(t, string(readJoined(t, path))).ProjectConfigGeneration
}

// TestWriteLocalConfigKeepsTheNewerGeneration: a write from a copy that
// pinned an older generation leaves the file's newer one in place.
func TestWriteLocalConfigKeepsTheNewerGeneration(t *testing.T) {
	r := generationRun(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	stale := parseLocalConfig(t, fmt.Sprintf(generationConfig, "1"))
	fresh := *stale
	fresh.ProjectConfigGeneration = "2"
	if err := r.writeLocalConfig(&fresh, path, nil, true); err != nil {
		t.Fatal(err)
	}
	next := *stale
	next.Name = "aurora-two"
	if err := r.writeLocalConfig(&next, path, readJoined(t, path), true); err != nil {
		t.Fatal(err)
	}
	if got := generationOf(t, path); got != "2" {
		t.Errorf("generation = %q after a write from a stale copy, want 2", got)
	}
	if got := parseLocalConfig(t, string(readJoined(t, path))).Name; got != "aurora-two" {
		t.Errorf("the write itself was lost: name %q", got)
	}
	// A copy with no readable generation takes the file's.
	empty := *stale
	empty.ProjectConfigGeneration = ""
	empty.Name = "aurora-three"
	if err := r.writeLocalConfig(&empty, path, readJoined(t, path), true); err != nil {
		t.Fatal(err)
	}
	if got := generationOf(t, path); got != "2" {
		t.Errorf("generation = %q after a write from a copy with none, want 2", got)
	}
}

// TestWriteLocalConfigNeverLowersTheGenerationAcrossWrites: a later writer's older copy
// does not put back the generation a publish recorded, and a newer one moves it.
func TestWriteLocalConfigNeverLowersTheGenerationAcrossWrites(t *testing.T) {
	r := generationRun(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	lc := parseLocalConfig(t, fmt.Sprintf(generationConfig, "9"))
	if err := r.writeLocalConfig(lc, path, nil, true); err != nil {
		t.Fatal(err)
	}
	for _, gen := range []string{"10", "3"} {
		next := *lc
		next.ProjectConfigGeneration = gen
		if err := r.writeLocalConfig(&next, path, readJoined(t, path), true); err != nil {
			t.Fatal(err)
		}
	}
	if got := generationOf(t, path); got != "10" {
		t.Errorf("generation = %q, want 10 (numeric, not text, order)", got)
	}
}
