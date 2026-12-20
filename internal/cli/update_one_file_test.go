package cli

//fugaro:labels update,sharedcfg

import (
	"os"
	"strings"
	"testing"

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
