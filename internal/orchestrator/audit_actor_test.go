package orchestrator_test

//fugaro:labels orchestrator

import (
	"context"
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
	got := orchestrator.ChangeEntries(prev, next, orchestrator.ActorPerson)
	want := []orchestrator.Entry{
		{Subject: "wi-1", Transition: "approved-a0-r4", Actor: "person", Text: "approved by dimi"},
		{Subject: "wi-2", Transition: "cancelled-a0-r4", Actor: "person", Text: "failed -> cancelled: not wanted"},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %+v, want %+v", got, want)
	}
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
