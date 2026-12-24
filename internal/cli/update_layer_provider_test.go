package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
)

// TestWriteConfigKeepsTheLayerProviderOverAMovedFile: a file moved mid-run is
// re-read, and the later stages must still see the provider only the project
// layer says (#6658).
func TestWriteConfigKeepsTheLayerProviderOverAMovedFile(t *testing.T) {
	noAgentSession(t)
	r := updateRig(t)
	data, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte("provider: bitbucket, "), nil, 1)
	if err := os.WriteFile(r.cfg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	lc := rigEngine(t, r, &initOptions{door: updateDoor.name}).lc
	layer := "project: " + lc.Name + "\ngcp_project: " + lc.GCPProject + "\ndefaults:\n  git: { provider: bitbucket }\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(r.cfg), lc.Name+".repos.yaml"), []byte(layer), 0o600); err != nil {
		t.Fatal(err)
	}
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	old := readJoined(t, r.cfg)
	r.appendConfig(t, "max_parallel: 7\n")
	if err := e.r.writeConfig(context.Background(), e.lc, e.spec, infra.InstallationOutputs{ProjectName: e.lc.Name}, e.path, old, true); err != nil {
		t.Fatal(err)
	}
	if got := e.lc.Repos["acme/sandbox"].Provider; got != "bitbucket" || e.lc.MaxParallel != 7 {
		t.Errorf("provider = %q, max_parallel = %d, want the re-read file filled from the layer", got, e.lc.MaxParallel)
	}
}
