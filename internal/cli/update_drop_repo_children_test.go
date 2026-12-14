package cli

//fugaro:labels update

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestUpdateDropsRepoChildren: an installation at the previous release, with
// per-repository admission children and a run in flight, converges with one
// update that deletes every child and touches nothing the run holds; a second
// update finds nothing to do.
func TestUpdateDropsRepoChildren(t *testing.T) {
	r := newConvergeRig(t, noTieNode())
	noTieChild(t, r)
	other, err := task.Slug("github", "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	r.db.Set(projectpolicy.PathRepo(other), map[string]any{"credentials": map[string]any{"accounts": []string{"ops"}}})
	slug, err := task.Slug("github", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	tieTheAccountToTheRepository(t)
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	for _, s := range []string{slug, other} {
		if v := r.db.Value(projectpolicy.PathRepo(s)); v != nil {
			t.Errorf("the update left %s: %v", projectpolicy.PathRepo(s), v)
		}
	}
	if !strings.Contains(out, "deleted 2 per-repository admission record(s)") {
		t.Errorf("the update does not say what it deleted:\n%s", out)
	}
	if askedSomething(out) {
		t.Errorf("the update asked something:\n%s", out)
	}
	if rec, err := run.store.ReadRecord(context.Background()); err != nil || rec.Status != runstore.StatusRunning {
		t.Errorf("the run in flight is not left running: %+v, %v", rec, err)
	}
	if _, ok := convergeNode(t, r).Accounts["ops"]; !ok {
		t.Errorf("the update took the account the run is launched against off the node")
	}

	again, errOut, err := executeStdin(t, "aurora\n", "update")
	if err != nil {
		t.Fatalf("the second update failed: %v\n%s\n%s", err, again, errOut)
	}
	if strings.Contains(again, "per-repository admission") {
		t.Errorf("the second update deletes again:\n%s", again)
	}
}
