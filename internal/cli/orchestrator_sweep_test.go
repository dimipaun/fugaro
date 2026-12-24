package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestSweepOverTheRealRunView: a run whose execution cannot be read is left
// alone inside its limit and goes to a person past it, in the health document
// too.
func TestSweepOverTheRealRunView(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	ctx := context.Background()
	s := f.runStore(t, cs.runID)
	l, err := s.ReadLaunch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	l.Execution = strings.Replace(l.Execution, "/locations/"+f.run.Region+"/", "/locations/us-central1/", 1)
	l.LaunchedAt = f.now
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutFile(ctx, "launch.json", data, "application/json"); err != nil {
		t.Fatal(err)
	}
	deadline := f.now.Add(time.Hour)
	if err := s.WriteRecord(ctx, &runstore.Record{Version: 1, RunID: cs.runID, Execution: "exec-1", Status: runstore.StatusRunning,
		Stage: "implement", Outcome: runstore.OutcomeNone, StartedAt: f.now, Deadline: &deadline}); err != nil {
		t.Fatal(err)
	}
	cycle := func(after time.Duration) {
		t.Helper()
		f.db.SetClock(func() time.Time { return f.now.Add(after) })
		if err := d.lease.Beat(ctx); err != nil {
			t.Fatal(err)
		}
		_, err := d.tick.Step(ctx)
		if err != nil {
			t.Fatal(err)
		}
		d.writeHealth(ctx, err)
	}
	cycle(time.Hour)
	if n := len(f.state(t).Decisions); n != 0 {
		t.Fatalf("%d questions inside the limit", n)
	}
	cycle(time.Hour + 16*time.Minute)
	q := f.state(t).Decisions
	if len(q) != 1 || !orchestrator.OverdueQuestion(q[0].ID) || !strings.Contains(q[0].Question, "us-central1") {
		t.Fatalf("questions %+v", q)
	}
	if w := f.item(t, cs.item.ID); w.Phase != orchestrator.PhaseRunning {
		t.Errorf("the item is %s", w.Phase)
	}
	out, _, err := runOrchestrator(t, "", "orchestrator", "health", "--json")
	if err != nil {
		t.Fatal(err)
	}
	orchestratorDocMatchesSchema(t, out)
	if !strings.Contains(out, `"overdue": true`) || !strings.Contains(out, "answer "+q[0].ID) {
		t.Errorf("health:\n%s", out)
	}
}

// TestSweepFindsAnExecutionWithNoRecord: a launch cut before launch.json is
// written leaves a run going, which must not be given up.
func TestSweepFindsAnExecutionWithNoRecord(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	find := launchedExecutions{env: d.env}
	if going, err := find.RunGoing(context.Background(), cs.item, cs.runID); err != nil || !going {
		t.Errorf("the run's own execution: %v, %v", going, err)
	}
	if going, err := find.RunGoing(context.Background(), cs.item, "20261109-101500-abcd"); err != nil || going {
		t.Errorf("another run's id: %v, %v", going, err)
	}
	// The same execution fills a project of one, and the refusal says so.
	setMaxParallel(t, 1)
	_, err := f.launcher(t).Launch(context.Background(), orchestrator.Spec{ItemID: "wi-2", Title: "another", Repo: "acme/app", Recipe: "standard", Brief: "Do it."}, "20261109-101500-abcd")
	var held *orchestrator.LaunchHeld
	if !errors.As(err, &held) || held.By != "a full project" || err.Error() != "1 runs active; max_parallel is 1" {
		t.Errorf("a full project refused with %v", err)
	}
}

func TestRunDeadline(t *testing.T) {
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	launch := &runstore.Launch{LaunchedAt: at}
	rec := func(d time.Duration) *runstore.Record {
		end := at.Add(d)
		return &runstore.Record{StartedAt: at, Deadline: &end}
	}
	resume := &runstore.PauseNode{ResumeAt: at.Add(10 * time.Hour).UnixMilli()}
	for name, c := range map[string]struct {
		l     *runstore.Launch
		rec   *runstore.Record
		pause *runstore.PauseNode
		want  time.Duration
	}{
		"its own limit":        {launch, rec(5 * time.Hour), nil, 5 * time.Hour},
		"no record":            {launch, nil, nil, unrecordedRunLimit},
		"no deadline recorded": {nil, &runstore.Record{StartedAt: at}, nil, unrecordedRunLimit},
		"a forged one":         {launch, rec(1000 * time.Hour), nil, backend.MaxRunTime + backend.TaskTimeoutSlack},
		"paused":               {launch, rec(2 * time.Hour), resume, 12 * time.Hour},
	} {
		if got := runDeadline(c.l, c.rec, c.pause); !got.Equal(at.Add(c.want)) {
			t.Errorf("%s: %s, want %s", name, got.Sub(at), c.want)
		}
	}
	if !runDeadline(nil, nil, nil).IsZero() {
		t.Error("a run nothing shows started has a deadline")
	}
}
