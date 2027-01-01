package cli

//fugaro:labels sharedcfg,config

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// Two steps of one run each publish the project config. What a teammate
// published stays published, and this machine's own edit still lands (#7800).
func TestApplyPublishingTwiceKeepsATeammatesChange(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineImages+
		"pools:\n    - {name: p1, members: [vertex], owner: owner@example.com, allowed_users: [kept@example.com, gone@example.com]}\n", nil)
	b := w.shareDocument(t)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	moveDocument(t, b, func(d []byte) ([]byte, error) {
		s := strings.Replace(string(d), "max_parallel: 20", "max_parallel: 40", 1)
		next := strings.Replace(strings.Replace(s, ", gone@example.com", "", 1), "- gone@example.com\n", "\n", 1)
		if s == string(d) || next == s {
			t.Fatalf("the fixture's keys are not in the document:\n%s", d)
		}
		return []byte(next), nil
	})
	w.edit(t, func(d []byte) ([]byte, error) {
		return append(d, "secret_rotation_days: 60\n"...), nil
	})
	owed(t, initflow.Installation, apply.Change{Kind: apply.Setting, Key: "secret_rotation_days"})
	owed(t, initflow.Policy, apply.Change{Kind: apply.Setting, Key: "secret_rotation_days"})
	out, errOut, err := executeStdin(t, "", "apply")
	if err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	versions, err := b.ListVersions(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := b.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(doc); !strings.Contains(s, "max_parallel: 40") || strings.Contains(s, "gone@") || !strings.Contains(s, "secret_rotation_days: 60") {
		t.Errorf("published, after %d versions:\n%s\n%s", len(versions), s, errOut)
	}
	lc := w.localConfig(t)
	if lc.MaxParallel != 40 || lc.SecretRotationDays != 60 || len(lc.Pools[0].AllowedUsers) != 1 {
		t.Errorf("the file holds max_parallel %d, rotation %d, pools %+v", lc.MaxParallel, lc.SecretRotationDays, lc.Pools)
	}
}
