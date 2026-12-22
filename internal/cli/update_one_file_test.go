package cli

//fugaro:labels update,sharedcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestUpdateConvergesToOneFile: a config in the shape an older release left,
// its local keys in <project>.yaml and no local file, comes out of the update's
// publish with those keys in <project>.local.yaml, the newly shared key
// published, and <project>.yaml byte-equal to the published document (R8).
func TestUpdateConvergesToOneFile(t *testing.T) {
	r := newPubRig(t, projProjectKeys)
	if err := os.WriteFile(r.path, []byte(projProjectKeys+projPersonalKeys+"secret_rotation_days: 30\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Remove(localcfg.LocalHalfPath(r.path))
	r.mustPublish()
	project := string(r.projectBytes())
	local, _ := os.ReadFile(localcfg.LocalHalfPath(r.path))
	for _, k := range []string{"user:", "commit_name:", "commit_email:"} {
		if strings.Contains(project, k) || !strings.Contains(string(local), k) {
			t.Errorf("%s was not moved to the local file:\nproject:\n%s\nlocal:\n%s", k, project, local)
		}
	}
	obj, _ := r.object()
	if string(obj) != project {
		t.Errorf("the project file is not the published document:\nfile:\n%s\npublished:\n%s", project, obj)
	}
	if !strings.Contains(string(obj), "secret_rotation_days: 30") {
		t.Errorf("the newly shared key was not published:\n%s", obj)
	}
}

// inlineLocalKeys folds the local half back into the project file, the shape
// an older release left, so the joined document is the one it was.
func inlineLocalKeys(t *testing.T, r *initRig) {
	t.Helper()
	lp := localcfg.LocalHalfPath(r.cfg)
	local := rawFile(t, lp)
	if err := os.Remove(lp); err != nil {
		t.Fatal(err)
	}
	r.appendConfig(t, local)
}

// convergedRig is a rig whose first update has run, so the next one has
// nothing of its own to write, and whose project file holds local keys inline.
func convergedRig(t *testing.T) *initRig {
	t.Helper()
	r := updateRig(t)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	inlineLocalKeys(t, r)
	return r
}

func requireSplit(t *testing.T, r *initRig) {
	t.Helper()
	project := rawFile(t, r.cfg)
	local := rawFile(t, localcfg.LocalHalfPath(r.cfg))
	for _, k := range []string{"user:", "endpoints:"} {
		if strings.Contains(project, k) || !strings.Contains(local, k) {
			t.Errorf("%s was not moved to the local file:\nproject:\n%s\nlocal:\n%s", k, project, local)
		}
	}
	if objs := r.gcs.Bucket(t, "fugaro-runs-"+initProject); objs != nil {
		if _, _, err := objs.Read(t.Context(), infra.ProjectConfigObject); err == nil {
			t.Errorf("the update wrote the project document")
		}
	}
}

// TestUpdateSkippedPublishKeepsLocalKeysLocal: an update whose publish is
// skipped and that changes nothing else still splits a one-file config.
func TestUpdateSkippedPublishKeepsLocalKeysLocal(t *testing.T) {
	r := convergedRig(t)
	if out, errOut, err := executeStdin(t, "", "update"); err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	requireSplit(t, r)
}

func TestUpdateInAnAgentSessionKeepsLocalKeysLocal(t *testing.T) {
	r := convergedRig(t)
	t.Setenv("CLAUDECODE", "1")
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s%s", err, out, errOut)
	}
	requireSplit(t, r)
	if all := out + errOut + updateLogs(t); !strings.Contains(all, initflow.AgentProceeded("CLAUDECODE")) {
		t.Errorf("the gate's sentence is missing:\n%s", all)
	}
}

// TestUpdateConfigOnlyInAnUngatedAgentSessionLeavesTheFilesAlone: where the gate
// does not stand in, a marked session could not write a changed config, so the
// split is not made either.
func TestUpdateConfigOnlyInAnUngatedAgentSessionLeavesTheFilesAlone(t *testing.T) {
	r := convergedRig(t)
	r.removeManagedInstallation(t)
	t.Setenv("CLAUDECODE", "1")
	lp := localcfg.LocalHalfPath(r.cfg)
	was, _ := filepath.Glob(r.cfg + ".bak-*")
	before := rawFile(t, r.cfg)
	executeStdin(t, "", "update", "--config-only")
	if rawFile(t, r.cfg) != before {
		t.Errorf("the project file changed")
	}
	if _, err := os.Stat(lp); err == nil {
		t.Errorf("the local file was written")
	}
	if m, _ := filepath.Glob(r.cfg + ".bak-*"); len(m) != len(was) {
		t.Errorf("a backup was made: %v", m)
	}
}
