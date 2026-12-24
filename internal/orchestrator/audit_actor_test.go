package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// A saved phase change writes one line naming the daemon, and the same change
// made again within the same attempt is a second line.
func TestAuditNamesTheActor(t *testing.T) {
	ctx := context.Background()
	f := gcpfake.NewRTDB(t)
	db := rtdbClient(t, f)
	node := mustNode(t, db, nil)
	node.SetAudit(mustAudit(t, db, clockAt(leaseAt)), func(err error) { t.Errorf("audit: %v", err) })

	write := func(phase orchestrator.Phase, note string) {
		t.Helper()
		s, etag, err := node.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{{
			Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Phase: &phase, Note: &note},
		}}}, orchestrator.Actor{Class: orchestrator.Daemon, Now: leaseAt})
		if err != nil {
			t.Fatal(err)
		}
		if err := node.Save(ctx, next, etag); err != nil {
			t.Fatal(err)
		}
	}
	// Filed queued: not a phase change.
	title, brief, repo, recipe, rigor := "t", "b", "acme/app", "default", "small"
	s, etag, err := node.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{{
		Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Title: &title, Brief: &brief, Repo: &repo, Recipe: &recipe, RigorTier: &rigor},
	}}}, orchestrator.Actor{Class: orchestrator.Session, Now: leaseAt})
	if err != nil {
		t.Fatal(err)
	}
	if err := node.Save(ctx, next, etag); err != nil {
		t.Fatal(err)
	}

	write(orchestrator.PhaseBlocked, "waits on wi-0")
	write(orchestrator.PhaseQueued, "")
	write(orchestrator.PhaseBlocked, "waits on wi-0 again")

	read, err := orchestrator.ReadAudit(ctx, db, daemonID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Entries) != 3 {
		t.Fatalf("got %d lines, want 3: %+v", len(read.Entries), read.Entries)
	}
	var blocked int
	for _, e := range read.Entries {
		if e.Actor != orchestrator.ActorDaemon || e.At.IsZero() || !strings.Contains(e.Text, " -> ") {
			t.Errorf("a line is missing its actor, time or change: %+v", e)
		}
		if strings.HasPrefix(e.Transition, "blocked-a0-r") {
			blocked++
		}
	}
	if blocked != 2 {
		t.Errorf("%d blocked lines, want 2: %+v", blocked, read.Entries)
	}
}

// A person's approval and cancel are each a line naming a person.
func TestAuditNamesTheActorOfAPersonsChange(t *testing.T) {
	prev := orchestrator.State{WorkItems: []orchestrator.WorkItem{
		{ID: "wi-1", Phase: orchestrator.PhaseQueued},
		{ID: "wi-2", Phase: orchestrator.PhaseFailed},
	}}
	next := orchestrator.State{Rev: 4, WorkItems: []orchestrator.WorkItem{
		{ID: "wi-1", Phase: orchestrator.PhaseQueued, Approved: &orchestrator.Approval{By: "dimi", At: leaseAt}},
		{ID: "wi-2", Phase: orchestrator.PhaseCancelled, Note: "not wanted"},
	}}
	got := orchestrator.ChangeEntries("plans/a", prev, next, orchestrator.ActorPerson)
	want := []orchestrator.Entry{
		{Subject: "wi-1", Transition: "approved-a0-r4", Actor: "person", Text: "approved by dimi"},
		{Subject: "wi-2", Transition: "cancelled-a0-r4", Actor: "person", Text: "failed -> cancelled: not wanted"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i, e := range got {
		// The last six characters name the node.
		w := want[i]
		w.Transition += "-"
		if !strings.HasPrefix(e.Transition, w.Transition) || len(e.Transition) != len(w.Transition)+6 {
			t.Errorf("got transition %q, want %q and a node", e.Transition, w.Transition)
		}
		e.Transition, w.Transition = "", ""
		if e != w {
			t.Errorf("got %+v, want %+v", e, w)
		}
	}
	// The same item id at the same revision in another node is another line.
	other := orchestrator.ChangeEntries("plans/b", prev, next, orchestrator.ActorPerson)
	if other[0].Transition == got[0].Transition {
		t.Errorf("two nodes share the line %s", other[0].Transition)
	}
}

// An item cancelled and archived in one patch still has its line.
func TestAuditNamesTheActorOfAnArchivedItem(t *testing.T) {
	prev := orchestrator.State{WorkItems: []orchestrator.WorkItem{
		{ID: "wi-1", Phase: orchestrator.PhaseQueued},
		{ID: "wi-2", Phase: orchestrator.PhaseDone},
	}}
	next := orchestrator.State{Rev: 4, Archived: []orchestrator.Archived{{ID: "wi-1", Outcome: "dropped"}, {ID: "wi-2", Outcome: "merged"}}}
	got := orchestrator.ChangeEntries("state", prev, next, orchestrator.ActorPerson)
	if len(got) != 1 || got[0].Subject != "wi-1" || got[0].Text != "queued -> archived: dropped" {
		t.Errorf("got %+v, want one line for the unfinished item", got)
	}
}

// A line that cannot be written never fails the save, which has landed.
func TestAuditNamesTheActorOrWarnsAndTheSaveStands(t *testing.T) {
	ctx := context.Background()
	f := gcpfake.NewRTDB(t)
	node := mustNode(t, rtdbClient(t, f), nil)
	var warned error
	node.SetAudit(mustAudit(t, refusingPatch{}, clockAt(leaseAt)), func(err error) { warned = err })
	s, etag, err := node.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Rev++
	s.WorkItems = []orchestrator.WorkItem{{ID: "wi-1", Title: "t", Repo: "acme/app", Recipe: "default", RigorTier: "small",
		Brief: "b", DependsOn: []string{}, Phase: orchestrator.PhaseBlocked}}
	if err := node.Save(ctx, s, etag); err != nil {
		t.Fatalf("the save failed over the log: %v", err)
	}
	if warned == nil {
		t.Error("nothing warned about the line that was not written")
	}
}

type refusingPatch struct{}

func (refusingPatch) Patch(context.Context, string, map[string]any) error {
	return errors.New("refused")
}

// A line an earlier release wrote has no actor and still reads.
func TestAuditReadsOldEntries(t *testing.T) {
	f := gcpfake.NewRTDB(t)
	f.Set(mustPath(t, orchestrator.PathAudit), map[string]any{
		"wi-1:cycle-blocked": map[string]any{"id": "wi-1:cycle-blocked", "at": "2026-11-07T22:05:30Z", "subject": "wi-1", "transition": "cycle-blocked"},
	})
	read, err := orchestrator.ReadAudit(context.Background(), rtdbClient(t, f), daemonID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Entries) != 1 || read.Entries[0].Actor != "" || read.Entries[0].Subject != "wi-1" {
		t.Errorf("got %+v", read.Entries)
	}
}
