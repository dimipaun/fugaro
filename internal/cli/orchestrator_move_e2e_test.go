package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// judged has the judge that the daemon just started answer move, in the runner.
func (w *signedWorld) judged(move map[string]any) {
	w.t.Helper()
	review := w.answer
	w.answer = move
	run, rec := w.runs()
	w.answer = review
	if run == w.coding || rec.Status != runstore.StatusSucceeded {
		w.t.Fatalf("the judge run %s ended %s: %s", run, rec.Status, rec.Reason)
	}
}

// stops ends the item's run with its work left as a draft, and has the daemon ask
// a judge about it.
func (w *signedWorld) stops() {
	w.t.Helper()
	w.tick()
	w.coding = w.runOf("wi-1")
	w.works(w.coding, func(rec *runstore.Record) {
		rec.Status, rec.Outcome, rec.FailureClass, rec.Reason = runstore.StatusFailed, runstore.OutcomeDraft, failure.TestsFailed, "TestFetch failed"
	})
	w.prov.State.Changes = map[string]gitprov.PRChanges{w.head: {Files: []gitprov.PRChange{{Path: "fetch.sh", Patch: "@@ -0,0 +1 @@\n+echo retry"}}}}
	n := len(w.be.starts())
	w.tick()
	if len(w.be.starts()) != n+1 {
		w.t.Fatalf("no judge started: %+v\n%s", w.df.state(w.t), w.out)
	}
}

// The daemon as it is wired, its service and the runner: a failed first run, a
// judge, a rework, a signed review and the merge, and no run beside them.
func TestStalledItemMovesFromAFailedRunToDoneEndToEnd(t *testing.T) {
	w := newSignedWorld(t)
	w.stops()
	w.judged(map[string]any{"version": 1, "move": "rework", "engine": "same", "reason": "one test fails", "blocking_issues": []string{"fix TestFetch"}})
	if !strings.Contains(w.prompt, "TestFetch failed") {
		t.Errorf("the judge was not told why the run stopped:\n%s", w.prompt)
	}
	w.tick()
	second := w.runOf("wi-1")
	ts, err := w.store(second).ReadTask(context.Background())
	if err != nil || second == w.coding || ts.PR != signedPR || !strings.Contains(ts.Task, "fix TestFetch") {
		t.Fatalf("the rework %s: %+v, %v\n%s", second, ts, err, w.out)
	}
	if it := w.df.item(t, "wi-1"); it.LastMove == nil || it.LastMove.Move != "rework" {
		t.Errorf("the item says %+v", it.LastMove)
	}
	w.works(second, nil)
	w.reviews()
	w.tick()
	w.tick()
	if it := w.df.item(t, "wi-1"); it.Phase != orchestrator.PhaseDone || len(w.merges()) != 1 || w.merges()[0] != "sha="+w.head {
		t.Errorf("the item is %s after merges %v\n%s", it.Phase, w.merges(), w.out)
	}
	if n := len(w.be.starts()); n != 4 {
		t.Errorf("%d runs, want the first, the judge, the rework and the review", n)
	}
}

// A task split by the real judge: a piece that leaves the task's scope waits for a
// person, whatever its review says.
func TestStalledItemMovesSplitPieceOutsideItsScopeEndToEnd(t *testing.T) {
	w := newSignedWorld(t)
	s := w.df.state(t)
	s.WorkItems[0].Footprint = []string{"lib/**"}
	s.WorkItems[0].Approved.SpecDigest = orchestrator.SpecDigest(s.WorkItems[0])
	w.df.putState(t, s)
	w.stops()
	w.judged(map[string]any{"version": 1, "move": "split", "reason": "two things in one", "pieces": []map[string]string{
		{"title": "The fetch", "brief": "Retry the fetch."}, {"title": "The check", "brief": "Keep the auth check."}}})
	w.tick()
	w.tick()
	piece := ""
	for _, it := range w.df.state(t).WorkItems {
		if it.SplitFrom == "wi-1" && it.RunID != "" {
			piece = it.ID
			break
		}
	}
	if piece == "" {
		t.Fatalf("no piece runs: %+v\n%s", w.df.state(t).WorkItems, w.out)
	}
	// It writes fetch.sh, which is not under lib/.
	w.works(w.runOf(piece), nil)
	n := len(w.be.starts())
	for range 3 {
		w.tick()
		w.ahead += time.Hour
	}
	if got := w.merges(); len(got) != 0 {
		t.Fatalf("it landed: %v", got)
	}
	asked := false
	for _, d := range w.df.state(t).Decisions {
		asked = asked || strings.Contains(d.Question, piece) && strings.Contains(d.Question, "outside the task it was split from")
	}
	if it := w.df.item(t, "wi-1"); !asked || it.Phase != orchestrator.PhaseBlocked {
		t.Errorf("the task is %s, asked %+v, %d runs\n%s", it.Phase, w.df.state(t).Decisions, len(w.be.starts())-n, w.out)
	}
}

// A person sees which move was made and what the item waits for now.
func TestStalledItemMovesAreShownInTheState(t *testing.T) {
	f := newOrchestratorFixture(t)
	s := seedOrchestratorState(t, f, workItemUpsert("wi-1", "one"))
	s.WorkItems[0].LastMove = &orchestrator.LastMove{Move: "rework", At: orchestratorTestNow}
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
	path, err := orchestrator.HealthPath(orchestratorTestID)
	if err != nil {
		t.Fatal(err)
	}
	wait := func(key, reason string) map[string]any {
		return map[string]any{"key": key, "item": "wi-1", "state": "judge", "since": orchestratorTestNow, "reason": reason, "held_by": "a cap on running or started runs"}
	}
	f.db.Set(path, map[string]any{"last_cycle": orchestratorTestNow, "waiting": []any{
		wait(orchestrator.WaitKey(orchestratorTestID, s.WorkItems[0], orchestrator.WaitJudge), "its next move is rework"),
		// Another node holds an item of the same id.
		wait(orchestrator.WaitKey("another~node", s.WorkItems[0], orchestrator.WaitJudge), "another item's")}})

	const waits = "its next move is rework (held by a cap on running or started runs)"
	out, _, err := runOrchestrator(t, "", "orchestrator", "state", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc struct {
		Items []orchestratorStateItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Items) != 1 || doc.Items[0].Waits != waits || doc.Items[0].LastMove == nil || doc.Items[0].LastMove.Move != "rework" {
		t.Errorf("%v\n%s", err, out)
	}
	for _, args := range [][]string{{"orchestrator", "state"}, {"orchestrator", "state", "--item", "wi-1"}} {
		if out, _, err := runOrchestrator(t, "", args...); err != nil || !strings.Contains(out, waits) || !strings.Contains(out, "last move: rework at ") {
			t.Errorf("%v: %v\n%s", args, err, out)
		}
	}
}
