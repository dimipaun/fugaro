package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"os"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// splitRigConfig puts the rig's config through the seam, so its local keys
// move to the local half and a raw read of the project file no longer is what
// a run's later write has to compare with (D4485).
func splitRigConfig(t *testing.T, r *initRig) {
	t.Helper()
	if err := localcfg.WriteConfigFile(r.cfg, readJoined(t, r.cfg)); err != nil {
		t.Fatal(err)
	}
	if _, err := localcfg.ReadConfigFile(localcfg.LocalHalfPath(r.cfg)); err != nil {
		t.Fatalf("the rig has no local half to test against: %v", err)
	}
}

// TestRetiredKeyRemovalsLeaveTheRunsBaseJoined: the two removals that rewrite
// the project file end by refreshing the run's base, which its later write
// compares with the joined document; the project half alone would read as a
// file changed behind the run's back.
func TestRetiredKeyRemovalsLeaveTheRunsBaseJoined(t *testing.T) {
	noAgentSession(t)
	for _, c := range []struct {
		name, yaml string
		remove     func(*initEngine)
	}{
		{"proxy key", "project_secrets:\n  " + config.BitbucketSecret + ": { allow_data_to: [acme/other], proxy: true }\n", (*initEngine).removeProxyKey},
		{"profile keys", retiredLocalKeysYAML, (*initEngine).removeRetiredLocalJobShapeKeys},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := updateRig(t)
			r.appendConfig(t, c.yaml)
			splitRigConfig(t, r)
			e := rigEngine(t, r, &initOptions{door: updateDoor.name})
			e.r.w = &syncBuf{}
			c.remove(e)
			if want := readJoined(t, r.cfg); !bytes.Equal(e.old, want) {
				t.Errorf("the run's base is not the joined file:\nbase:\n%s\nfile:\n%s", e.old, want)
			}
		})
	}
}

// TestWriteConfigKeepsAnEarlierInMemoryEdit: with the base the joined file,
// the write sees no move and builds on the config the run holds; a project-half
// base reads as a moved file, so the config is reloaded and an earlier step's
// edit in memory is dropped. apply.go and project_enroll_bulk.go take their
// base this way.
func TestWriteConfigKeepsAnEarlierInMemoryEdit(t *testing.T) {
	noAgentSession(t)
	r := updateRig(t)
	splitRigConfig(t, r)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	e.lc.MaxParallel = 7
	old := readJoined(t, r.cfg)
	if err := e.r.writeConfig(context.Background(), e.lc, e.spec, infra.InstallationOutputs{ProjectName: e.lc.Name}, e.path, old, true); err != nil {
		t.Fatal(err)
	}
	got, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaxParallel != 7 {
		t.Errorf("max_parallel = %d, want the in-memory 7 kept", got.MaxParallel)
	}
}

// TestBudgetModeRewriteKeepsLocalKeysOutOfTheProjectFile: the run's base is
// the joined document, so the splice is written through the seam; a raw write
// would put user, endpoints and the rest into the shared file (R3).
func TestBudgetModeRewriteKeepsLocalKeysOutOfTheProjectFile(t *testing.T) {
	noAgentSession(t)
	r := updateRig(t)
	r.appendConfig(t, offBudgetBlock)
	splitRigConfig(t, r)
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	e.old = readJoined(t, r.cfg)
	e.r.w = &syncBuf{}
	e.rewriteLocalBudgetMode()

	raw, err := os.ReadFile(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["budget"] == nil || bytes.Contains(raw, []byte("mode: off")) {
		t.Fatalf("the step did not rewrite the mode:\n%s", raw)
	}
	for k := range doc {
		if localcfg.IsLocalKey(k) {
			t.Errorf("the project file holds the local key %q:\n%s", k, raw)
		}
	}
}
