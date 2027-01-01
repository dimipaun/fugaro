package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// ladderRecorder stands in for the two seams that reach outside the fixture.
type ladderRecorder struct {
	launched []orchestrator.LadderRequest
	comments int
}

func (r *ladderRecorder) LaunchLadder(_ context.Context, req orchestrator.LadderRequest) error {
	r.launched = append(r.launched, req)
	return nil
}

func (r *ladderRecorder) LadderComment(context.Context, orchestrator.WorkItem, string) error {
	r.comments++
	return nil
}

func (r *ladderRecorder) LadderEngines(context.Context, orchestrator.WorkItem) (map[string]int, string, error) {
	return map[string]int{"strong": 10, "strongest": 20}, "strong", nil
}

// stalledRun writes a failed item's run, which left pull request 7 a draft.
func (f *triageFixture) stalledRun(t *testing.T, repo, id string) orchestrator.WorkItem {
	t.Helper()
	store := runstore.Open(f.d.env.bucket.Bucket, mustSlug("github", repo), id)
	spec := []byte(`{"version":1,"run_id":"` + id + `","repo":"` + repo + `","ref":"main","workflow":"web","task":"x","requested_by":"someone@example.com"}`)
	if err := store.PutFile(context.Background(), "task.json", spec, "application/json"); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteRecord(context.Background(), &runstore.Record{
		Version: 1, RunID: id, Repo: repo, Workflow: "web", Status: runstore.StatusSucceeded, Stage: "finalize",
		Outcome: runstore.OutcomeDraft, StartedAt: orchestratorTestNow.Add(-time.Hour),
		Rigor: &runstore.RigorRecord{Level: rigor.Pro}, PR: &runstore.PRRef{Number: triagePRNumber},
	}); err != nil {
		t.Fatal(err)
	}
	w := orchestrator.WorkItem{ID: "wi-" + id[len(id)-4:], Title: "stalled", Repo: repo, Recipe: "standard",
		RigorTier: "medium", Brief: "Do it.", Phase: orchestrator.PhaseFailed, RunID: id, Attempts: 2}
	at := orchestratorTestNow.Add(-2 * time.Hour)
	w.SpentApprovalAt = &at
	return w
}

// spent is the one attempt each item's approval allowed, so the loop holds
// nothing for it and only the ladder may.
func spent(items []orchestrator.WorkItem) []orchestrator.Intent {
	var out []orchestrator.Intent
	for _, w := range items {
		for n := 1; n <= 2; n++ {
			out = append(out, orchestrator.Intent{ID: orchestrator.IntentID(w.ID, n), RunID: w.RunID,
				SpecDigest: orchestrator.SpecDigest(w), ApprovalAt: *w.SpentApprovalAt, At: *w.SpentApprovalAt, Outcome: orchestrator.OutcomeFailed})
		}
	}
	return out
}

// ladderWireFixture is a daemon with an identity, two repositories and a stalled
// pull request in each, on the main list.
func ladderWireFixture(t *testing.T) (*triageFixture, []orchestrator.WorkItem) {
	t.Helper()
	f := newTriageFixture(t, green())
	withLabelIdentity(t)
	holdOrchestratorWorkdir(t, f.d.env.lc.GCPProject, true)
	f.d.lc.CredentialsService = &localcfg.CredentialsService{URL: "https://credentials.example.invalid"}
	for _, repo := range []string{"acme/other", "acme/third"} {
		f.d.env.lc.Repos[repo] = f.d.env.lc.Repos["acme/app"]
	}
	items := []orchestrator.WorkItem{
		f.stalledRun(t, "acme/third", "20261101-090000-aaaa"),
		f.stalledRun(t, "acme/other", "20261101-090000-bbbb"),
	}
	s := f.state(t)
	s.WorkItems, s.Intents = items, spent(items)
	f.putState(t, s)
	return f, items
}

func ladderOn(t *testing.T, f *triageFixture, on bool) {
	t.Helper()
	writeLadderSwitch(t, on)
	f.d.lc.Escalation = &localcfg.Escalation{Enabled: &on}
}

func (f *triageFixture) rebuild(t *testing.T) {
	t.Helper()
	tick, err := f.d.newTick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.d.tick = tick
	f.d.tick.Judge = orchestrator.JudgeSeams{}
	f.d.tick.Runs = startedRuns{}
}

// stubLadder swaps what reaches outside; the reader stays the wired one, over
// the fixture's host.
func (f *triageFixture) stubLadder(t *testing.T) *ladderRecorder {
	t.Helper()
	if !f.d.tick.Ladder.Set() {
		t.Fatal("no ladder is wired")
	}
	rec := &ladderRecorder{}
	f.d.tick.Ladder.Read = orchestratorLadderReader{f.triage}
	f.d.tick.Ladder.Launch, f.d.tick.Ladder.Comment, f.d.tick.Ladder.Engines = rec, rec, rec
	return rec
}

func TestLadderOffIsTodaysTick(t *testing.T) {
	f, items := ladderWireFixture(t)
	f.findings(t)
	// A run due for triage beside them, under a token that reads CI green.
	f.seed(t, triageAge, func(s *orchestrator.State) {
		s.WorkItems, s.Intents = append(s.WorkItems, items...), append(s.Intents, spent(items)...)
	})
	f.rebuild(t)
	if l := f.d.tick.Ladder; l.Set() || l.Engines != nil || l.Beyond != nil || l.Thresholds.Rows != nil {
		t.Fatalf("the ladder is wired with the switch off: %+v", l)
	}
	f.d.tick.Triage = f.triage.seams()
	f.step(t)
	if n := len(f.run.Executions()); n != 0 || len(f.state(t).Decisions) != 0 || len(f.prov.Snapshot().Calls) != 0 {
		t.Fatalf("%d launches, decisions %+v, host calls %+v", n, f.state(t).Decisions, f.prov.Snapshot().Calls)
	}
	if got := f.line(t).Text; !strings.Contains(got, string(orchestrator.ReasonCIUnknown)) {
		t.Errorf("triage's line is %q, want %s", got, orchestrator.ReasonCIUnknown)
	}
}

func TestLadderOnClimbsToRungTwo(t *testing.T) {
	f, items := ladderWireFixture(t)
	ladderOn(t, f, true)
	f.rebuild(t)
	if f.d.tick.Ladder.Beyond == nil {
		t.Fatal("rung 3 is not wired")
	}
	rec := f.stubLadder(t)

	f.step(t)
	// The floor: the same head, no later, starts nothing.
	f.step(t)
	if len(rec.launched) != 2 {
		t.Fatalf("launched %+v, want one rebase each", rec.launched)
	}
	later := orchestratorTestNow.Add(time.Duration(f.d.tick.Ladder.Thresholds.Rows[rigor.Pro].R2Hours * float64(time.Hour)))
	f.db.SetClock(func() time.Time { return later })
	// The jump outlived the lease.
	if _, err := f.d.lease.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.step(t)

	got := map[string][]string{}
	for _, req := range rec.launched {
		got[req.Item.Repo] = append(got[req.Item.Repo], req.Recipe)
	}
	for _, w := range items {
		if want := []string{orchestrator.RecipeRebase, orchestrator.RecipeEscalate}; !slices.Equal(got[w.Repo], want) {
			t.Errorf("%s launched %v, want %v", w.Repo, got[w.Repo], want)
		}
		if e := f.item(t, w.ID).Escalation; e == nil || e.Rung != escalation.R2 {
			t.Errorf("%s is at %+v, want rung 2", w.ID, e)
		}
	}
	if rec.comments != 4 {
		t.Errorf("%d comments, want one a move", rec.comments)
	}
}

// Turning the switch off in the file stops a running daemon's rebases too.
func TestLadderSwitchedOffStartsNoRebase(t *testing.T) {
	f, _ := ladderWireFixture(t)
	ladderOn(t, f, true)
	f.rebuild(t)
	rec := f.stubLadder(t)
	writeLadderSwitch(t, false)
	f.step(t)
	if len(rec.launched) != 0 {
		t.Fatalf("launched %+v with the switch off", rec.launched)
	}
	writeLadderSwitch(t, true)
	f.step(t)
	if len(rec.launched) != 2 {
		t.Fatalf("launched %+v, want one rebase each once it is back on", rec.launched)
	}
}

func TestLadderLeavesImportedPlansAlone(t *testing.T) {
	f, items := ladderWireFixture(t)
	ladderOn(t, f, true)
	main := f.state(t)
	main.WorkItems, main.Intents = items[:1], spent(items[:1])
	f.putState(t, main)
	node, err := f.d.shardNode(orchestrator.PlanShard("wait"))
	if err != nil {
		t.Fatal(err)
	}
	_, etag, err := node.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	planned := main
	planned.WorkItems, planned.Intents = items[1:], spent(items[1:])
	if err := node.Save(context.Background(), planned, etag); err != nil {
		t.Fatal(err)
	}
	if err := f.d.refreshNodes(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.rebuild(t)
	if len(f.d.tick.Nodes) == 0 {
		t.Fatal("the plan is not worked")
	}
	rec := f.stubLadder(t)

	f.step(t)

	if len(rec.launched) != 1 || rec.launched[0].Item.ID != items[0].ID {
		t.Fatalf("launched %+v, want the main list's item alone", rec.launched)
	}
}

func TestLadderOnWithoutAnIdentityIsNotWired(t *testing.T) {
	f, _ := ladderWireFixture(t)
	ladderOn(t, f, true)
	f.d.lc.CredentialsService = nil
	f.out.Reset()
	f.rebuild(t)
	if f.d.tick.Ladder.Set() {
		t.Fatal("a ladder is wired with no identity")
	}
	if n := strings.Count(f.out.String(), "no ladder runs"); n != 1 {
		t.Fatalf("said %d times: %q", n, f.out.String())
	}
}

func TestLadderErrorsArePrintedAsOneLine(t *testing.T) {
	f, _ := ladderWireFixture(t)
	f.out.Reset()
	f.d.report(orchestrator.Report{LadderErr: errors.Join(errors.New("wi-1: a"), errors.New("wi-2: b"))}, nil)
	got := f.out.String()
	if !strings.Contains(got, "the ladder: wi-1: a") || !strings.Contains(got, "wi-2: b") || strings.Count(got, "the ladder:") != 1 || strings.Contains(got, "\nwi-2") {
		t.Fatalf("said %q", got)
	}
}
