package cli

//fugaro:labels orchestrator

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// splitFixture is moveFixture with wi-1 split into the piece p1, which may run.
func splitFixture(t *testing.T) (*daemonFixture, *orchestratorDaemon) {
	t.Helper()
	f, d := moveFixture(t)
	s := f.state(t)
	w := &s.WorkItems[0]
	w.Phase, w.LastMove = orchestrator.PhaseBlocked, &orchestrator.LastMove{Move: string(runstore.MoveSplit), At: f.now}
	p := approvedItem("p1", *w.SpentApprovalAt)
	p.Title, p.Brief, p.SplitFrom = `Piece 1 of 2 of wi-1: "the lock"`, "A model wrote this.\n\n> Keep the lock.", w.ID
	p.Approved.SpecDigest, p.Approved.By = orchestrator.SpecDigest(p), w.SpentApprovalBy
	s.WorkItems = append(s.WorkItems, p)
	f.putState(t, s)
	return f, d
}

// A piece runs its parent's approved brief with the piece after it, and is
// reviewed against the approved one alone.
func TestSplitLaunchKeepsTheApprovedBriefApart(t *testing.T) {
	f, d := splitFixture(t)
	if _, err := d.tick.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	parent, piece := f.item(t, "wi-1"), f.item(t, "p1")
	if piece.RunID == "" || len(f.run.Executions()) != 1 {
		t.Fatalf("%d executions, the piece is %+v", len(f.run.Executions()), piece)
	}
	ts := readSpec(t, f.cloudFixture, piece.RunID)
	if want := parent.Brief + "\n\n" + followup.PiecePosture + "\n\n" + piece.Brief; ts.Task != want {
		t.Errorf("the brief is %q", ts.Task)
	}
	if !ts.FromFindings || ts.OwnText != followup.PieceReviewNote+"\n\n"+parent.Brief || strings.Contains(ts.PersonText(), "Keep the lock") {
		t.Errorf("from_findings %v, own_text %q", ts.FromFindings, ts.OwnText)
	}
	if ts.TitleLine() != piece.Title || ts.Repo != parent.Repo || ts.PR != 0 || ts.PreviousRun != "" {
		t.Errorf("the task is %+v", ts)
	}
}

// With no parent to read there is no approved brief, and nothing runs.
func TestSplitLaunchNeedsTheParent(t *testing.T) {
	f, _ := splitFixture(t)
	spec := orchestrator.SpecOf(f.item(t, "p1"))
	if _, err := f.launcher(t).attemptBrief(context.Background(), spec, nil); err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("err = %v", err)
	}
}

func TestSplitPauseReachesThePieces(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	parent, piece := shardItem("T1", "Big", "small"), shardItem("T1-p1", "Piece", "small")
	piece.SplitFrom = "T1"
	seedOrchestratorShard(t, f, demoPlanPath(t), parent, piece)
	taskRun(t, "pause", "T1-p1")
	taskRun(t, "pause", "T1")
	// Its own pause comes off, and the task still holds it.
	if out, err := taskSays(t, "resume", "T1-p1"); err != nil || !strings.Contains(out, "still paused with T1") {
		t.Errorf("a piece with both pauses: %v\n%s", err, out)
	}
	if _, err := taskSays(t, "resume", "T1-p1"); err == nil || !strings.Contains(err.Error(), "is paused with T1") {
		t.Errorf("a piece resumed alone: %v", err)
	}
	// A piece with a pause of its own too is not resumed by taking that one off.
	taskRun(t, "pause", "T1-p1")
	taskRun(t, "resume", "T1")
	taskRun(t, "resume", "T1-p1")
	if storedShard(t, f, demoPlanPath(t)).Holds("T1-p1") {
		t.Error("the piece is still held")
	}
}
