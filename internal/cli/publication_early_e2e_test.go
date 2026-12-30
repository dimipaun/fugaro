package cli

//fugaro:labels run,orchestrator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestPublicationEarlyE2E: the daemon launches A, whose agent publishes while
// it works. Off the record A's runner writes, the daemon's next cycle and a
// hand launch both start on that version before A ends on another.
func TestPublicationEarlyE2E(t *testing.T) {
	testutil.IsolateGit(t)
	ctx := context.Background()
	f := newDaemonFixture(t)
	repoConfigWithPublications(t)
	cfg := testutil.FixtureFiles(t)["fugaro.yaml"]
	for old, repl := range map[string]string{
		"\n  app:\n":    "\n  web:\n",
		"    timeouts:": "    publications:\n      - {names: [api, client], publish_at: on_request, build: [echo build], version: [echo 1.0.0-$(git rev-parse HEAD)]}\n    timeouts:",
	} {
		if !strings.Contains(cfg, old) {
			t.Fatalf("the fixture has no %q", old)
		}
		cfg = strings.Replace(cfg, old, repl, 1)
	}

	d, out := f.running(t, "")
	now := f.serverNow(t)
	a, b := approvedItem("a", now), approvedItem("b", now)
	a.Publish, b.PublicationsFrom = []string{"api"}, []string{"a:api"}
	a.Approved.SpecDigest, b.Approved.SpecDigest = specDigest(a), specDigest(b)
	f.putState(t, orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, Rev: 1, AgentID: orchestratorTestID,
		Role: orchestrator.RoleOrchestrator, Goal: "g", WorkItems: []orchestrator.WorkItem{a, b}})
	cycle := func() {
		t.Helper()
		if _, err := d.tick.Step(ctx); err != nil {
			t.Fatalf("the daemon's cycle: %v\n%s", err, out)
		}
	}
	cycle()
	up := f.item(t, "a").RunID
	if up == "" || f.item(t, "b").RunID != "" {
		t.Fatalf("the first cycle did not launch A alone:\n%s", out)
	}
	store := f.runStore(t, up)

	var early string
	runStoredTaskIn(t, store, readSpec(t, f.cloudFixture, up), cfg, func(req agent.Request) {
		shell(t, req, "echo contract > contract.txt && git add -A && git commit -qm 'Add the contract'")
		sha := testutil.Git(t, req.Dir, "rev-parse", "HEAD")
		early = "1.0.0-" + sha
		if err := os.WriteFile(filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "publish.json"), fmt.Appendf(nil, `{"api": %q}`, sha), 0o644); err != nil {
			t.Fatal(err)
		}
		rec := waitForPublication(t, store)
		if rec.Status != runstore.StatusRunning || rec.PR == nil {
			t.Fatalf("A is %s with the pull request %+v, want it running with one", rec.Status, rec.PR)
		}
		want := []task.PublicationInput{{Name: "api", Version: early, Run: up, Repo: "acme/app", PR: rec.PR.Number}}

		cycle()
		down := f.item(t, "b").RunID
		if down == "" {
			t.Fatalf("the daemon did not launch B:\n%s", out)
		}
		if got := readSpec(t, f.cloudFixture, down).PublicationInputs; !slices.Equal(got, want) {
			t.Fatalf("B pins %+v, want %+v", got, want)
		}
		if p := f.item(t, "a").Phase; p != orchestrator.PhaseRunning {
			t.Fatalf("A is %s after the cycle, want running", p)
		}

		// The fixture allows two runs at a time: B's slot goes to the hand launch.
		launched, err := f.runStore(t, down).ReadLaunch(ctx)
		if err != nil {
			t.Fatal(err)
		}
		f.run.SetState(launched.Execution, backend.StateSucceeded)
		const hand = "20261019-120000-abcd"
		if _, _, err := execute(t, "run", "--repo", "acme/app", "--workflow", "web", "--run-id", hand, "--publication-from", up+":api", "Use the contract"); err != nil {
			t.Fatal(err)
		}
		if got := readSpec(t, f.cloudFixture, hand).PublicationInputs; !slices.Equal(got, want) {
			t.Fatalf("the hand launch pins %+v, want %+v", got, want)
		}
	})

	rec, err := store.ReadRecord(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// FindPublication refuses a name recorded twice.
	p, found, err := rec.FindPublication("api")
	if err != nil || !found || p.Status != runstore.PublicationPublished || p.Version == early || p.Version != "1.0.0-"+rec.PushedHead {
		t.Fatalf("A ended with %+v (found %v, %v), want the version of %s", p, found, err, rec.PushedHead)
	}
}

// waitForPublication answers the first record in store that holds api as
// published. The runner reads a request, and saves its result, at polls ten seconds apart.
func waitForPublication(t *testing.T, store *runstore.Store) *runstore.Record {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		rec, err := store.ReadRecord(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if p, found, err := rec.FindPublication("api"); err != nil {
			t.Fatal(err)
		} else if found && p.Status == runstore.PublicationPublished {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatal("the running record never showed the early version")
		}
	}
}
