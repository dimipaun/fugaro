package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

const (
	moveFrom = "aurora"
	moveTo   = "aurora~me"
)

type moveRig struct {
	t *testing.T
	f *gcpfake.RTDB
}

func newMoveRig(t *testing.T) moveRig {
	f := gcpfake.NewRTDB(t)
	f.SetClock(func() time.Time { return o6Now() })
	return moveRig{t: t, f: f}
}

func (r moveRig) node(id string, shard orchestrator.Shard) *orchestrator.Node {
	r.t.Helper()
	n, err := orchestrator.NewNode(orchestrator.NodeOptions{DB: rtdbClient(r.t, r.f), AgentID: id, Role: orchestrator.RoleOrchestrator, Shard: shard})
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

func (r moveRig) put(id string, shard orchestrator.Shard, items []orchestrator.WorkItem, intents ...orchestrator.Intent) {
	r.t.Helper()
	n := r.node(id, shard)
	s, etag, err := n.Load(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	s.WorkItems, s.Intents, s.Rev = items, intents, s.Rev+1
	if err := n.Save(r.t.Context(), s, etag); err != nil {
		r.t.Fatal(err)
	}
}

func (r moveRig) ids(id string, shard orchestrator.Shard) string {
	r.t.Helper()
	s, _, err := r.node(id, shard).Load(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, w := range s.WorkItems {
		out = append(out, w.ID)
	}
	return strings.Join(out, " ")
}

func (r moveRig) move(db orchestrator.QueueDB, dry bool) (int, error) {
	items, _, err := orchestrator.MoveQueue(r.t.Context(), db, moveFrom, moveTo, orchestrator.RoleOrchestrator, dry)
	return len(items), err
}

func TestMoveQueue(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	failed, attempt := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-30*time.Minute))
	waits := workItemOf("wi-2")
	waits.DependsOn = []string{"wi-1"}
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{failed, waits}, attempt)
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{workItemOf("demo-a")})
	r.put(moveFrom, orchestrator.ShardBacklog, []orchestrator.WorkItem{workItemOf("b-1")})
	r.put(moveTo, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("mine")})

	if n, err := r.move(rtdbClient(t, r.f), true); err != nil || n != 3 {
		t.Fatalf("a dry run answered %d (%v), want 3", n, err)
	}
	if got := r.ids(moveTo, orchestrator.ShardState); got != "mine" {
		t.Fatalf("a dry run wrote: %q", got)
	}
	if n, err := r.move(rtdbClient(t, r.f), false); err != nil || n != 3 {
		t.Fatalf("the move answered %d (%v), want 3", n, err)
	}
	if got := r.ids(moveTo, orchestrator.ShardState); got != "mine wi-1 wi-2" {
		t.Errorf("the state node holds %q", got)
	}
	if got := r.ids(moveTo, orchestrator.PlanShard("demo")); got != "demo-a" {
		t.Errorf("the plan's node holds %q", got)
	}
	s, _, err := r.node(moveTo, orchestrator.ShardState).Load(t.Context())
	if err != nil || len(s.Intents) != 1 || s.Intents[0].RunID != attempt.RunID {
		t.Errorf("the attempt did not move with its item: %+v (%v)", s.Intents, err)
	}
	for _, shard := range []orchestrator.Shard{orchestrator.ShardState, orchestrator.PlanShard("demo")} {
		if got := r.ids(moveFrom, shard); got != "" {
			t.Errorf("%s still holds %q", shard, got)
		}
	}
	for _, id := range []string{moveFrom, moveTo} {
		if got := r.ids(id, orchestrator.ShardBacklog); got != "b-1" {
			t.Errorf("%s reads the backlog as %q: it is the project's one, and stays", id, got)
		}
	}
	if n, err := r.move(rtdbClient(t, r.f), false); err != nil || n != 0 {
		t.Errorf("a second move answered %d (%v)", n, err)
	}
}

// raceDB lets a test write between the copy and the delete.
type raceDB struct {
	orchestrator.QueueDB
	onDelete func()
}

func (d *raceDB) PutIfMatch(ctx context.Context, path, etag string, v any) error {
	if v == nil && d.onDelete != nil {
		f := d.onDelete
		d.onDelete = nil
		f()
	}
	return d.QueueDB.PutIfMatch(ctx, path, etag, v)
}

func TestMoveQueueTakesAWriteThatLandsMeanwhile(t *testing.T) {
	r := newMoveRig(t)
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("wi-1")})
	db := &raceDB{QueueDB: rtdbClient(t, r.f), onDelete: func() {
		edited := workItemOf("wi-1")
		edited.Title = "edited meanwhile"
		r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{edited, workItemOf("wi-2")})
	}}
	if n, err := r.move(db, false); err != nil || n != 2 {
		t.Fatalf("the move answered %d (%v), want 2", n, err)
	}
	s, _, err := r.node(moveTo, orchestrator.ShardState).Load(t.Context())
	if err != nil || len(s.WorkItems) != 2 || s.WorkItems[0].Title != "edited meanwhile" {
		t.Errorf("the write that landed during the move is lost: %+v (%v)", s.WorkItems, err)
	}
}

// An item both queues hold keeps the copy that went further, and holds nothing
// else back.
func TestMoveQueueSettlesAClash(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	ran, attempt := o6FailedItem("ran", now.Add(-time.Hour), now.Add(-30*time.Minute))
	edited, fresh := workItemOf("edited"), workItemOf("ran")
	edited.Title = "my newer copy"
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("edited"), ran, workItemOf("other")}, attempt)
	r.put(moveTo, orchestrator.ShardState, []orchestrator.WorkItem{edited, fresh})

	moved, kept, err := orchestrator.MoveQueue(t.Context(), rtdbClient(t, r.f), moveFrom, moveTo, orchestrator.RoleOrchestrator, false)
	if err != nil || len(moved) != 2 || strings.Join(kept, " ") != "edited" {
		t.Fatalf("moved %d, kept %v (%v)", len(moved), kept, err)
	}
	s, _, err := r.node(moveTo, orchestrator.ShardState).Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := s.Item("edited"); w.Title != "my newer copy" {
		t.Error("the target's copy was overwritten")
	}
	if w, _ := s.Item("ran"); w.Attempts != ran.Attempts || len(s.Intents) != 1 {
		t.Error("the attempt already made was lost, so the work would run twice")
	}
	if _, ok := s.Item("other"); !ok || r.ids(moveFrom, orchestrator.ShardState) != "" {
		t.Error("the clash held the rest of the queue back")
	}
}

// A move died after its copy, and the new daemon went on since.
func TestMoveQueueFinishesAfterTheNewDaemonWentOn(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	settled, attempt := o6FailedItem("wi-1", now.Add(-time.Hour), now.Add(-30*time.Minute))
	running, open := settled, attempt
	running.Phase, open.Outcome = orchestrator.PhaseRunning, ""
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{running, workItemOf("finished")}, open)
	r.put(moveTo, orchestrator.ShardState, []orchestrator.WorkItem{settled}, attempt)
	n := r.node(moveTo, orchestrator.ShardState)
	s, etag, err := n.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.Archived = []orchestrator.Archived{{ID: "finished", Outcome: "done", At: now}}
	s.Rev++
	if err := n.Save(t.Context(), s, etag); err != nil {
		t.Fatal(err)
	}
	if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
		t.Fatal(err)
	}
	s, _, err = n.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := s.Item("wi-1"); w.Phase != orchestrator.PhaseFailed || len(s.Intents) != 1 || s.Intents[0].Outcome == "" {
		t.Errorf("the stale copy came back: %+v %+v", w, s.Intents)
	}
	if _, ok := s.Item("finished"); ok {
		t.Error("finished work came back")
	}
	if r.ids(moveFrom, orchestrator.ShardState) != "" {
		t.Error("the old queue still stands")
	}
}

func TestMoveQueueTrimsHistory(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	for i, id := range []string{moveFrom, moveTo} {
		n := r.node(id, orchestrator.ShardState)
		s, etag, err := n.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for k := range orchestrator.MaxArchived {
			s.Archived = append(s.Archived, orchestrator.Archived{ID: fmt.Sprintf("a-%d-%d", i, k), Outcome: "done", At: now})
		}
		s.Rev++
		if err := n.Save(t.Context(), s, etag); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
		t.Errorf("history blocked the move: %v", err)
	}
}

// A merged queue over a count cap drops its history, and only its history.
func TestMoveQueueMakesRoomFromHistory(t *testing.T) {
	now := o6Now()
	old := now.Add(-30 * 24 * time.Hour)
	fill := func(r moveRig, id string, items int, done bool) {
		t.Helper()
		var work []orchestrator.WorkItem
		var its []orchestrator.Intent
		for k := range items {
			w := workItemOf(fmt.Sprintf("%s-%d", map[string]string{moveFrom: "old", moveTo: "new"}[id], k))
			if done {
				var it orchestrator.Intent
				w, it = o6FailedItem(w.ID, old, old)
				w.Phase, w.Approved = orchestrator.PhaseDone, nil
				it.Outcome = orchestrator.OutcomeSucceeded
				its = append(its, it)
			}
			work = append(work, w)
		}
		r.put(id, orchestrator.ShardState, work, its...)
	}
	r := newMoveRig(t)
	fill(r, moveFrom, 60, true)
	fill(r, moveTo, 60, false)
	if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
		t.Fatalf("finished work held the move back: %v", err)
	}
	s, _, err := r.node(moveTo, orchestrator.ShardState).Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for k := range 60 {
		if _, ok := s.Item(fmt.Sprintf("new-%d", k)); !ok {
			t.Fatalf("the move lost the live item new-%d", k)
		}
	}

	// Finished work somebody takes up again while it moves is live work.
	r = newMoveRig(t)
	fill(r, moveFrom, 60, true)
	fill(r, moveTo, 60, false)
	db := &raceDB{QueueDB: rtdbClient(t, r.f), onDelete: func() {
		if strings.Contains(r.ids(moveTo, orchestrator.ShardState)+" ", "old-50 ") {
			t.Fatal("old-50 was not dropped, so nothing is tested")
		}
		s, _, err := r.node(moveFrom, orchestrator.ShardState).Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		s.WorkItems[50].Phase = orchestrator.PhaseQueued
		r.put(moveFrom, orchestrator.ShardState, s.WorkItems, s.Intents...)
	}}
	if _, err := r.move(db, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.ids(moveTo, orchestrator.ShardState)+" ", "old-50 ") {
		t.Error("the move lost an item that was queued again meanwhile")
	}

	r = newMoveRig(t)
	fill(r, moveFrom, 60, false)
	fill(r, moveTo, 60, false)
	if _, err := r.move(rtdbClient(t, r.f), false); !errors.Is(err, orchestrator.ErrTooLarge) {
		t.Fatalf("120 live items moved: %v", err)
	}
	if n := len(strings.Fields(r.ids(moveFrom, orchestrator.ShardState))); n != 60 {
		t.Errorf("a refused move left %d of the old queue's 60 items", n)
	}
}

// Between a move's copy and its delete both queues hold an item, and an earlier
// release's daemon may still start it from the old one.
func TestAnItemStillInTheOldQueueIsNotStarted(t *testing.T) {
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	task := workItemOf("demo-a")
	task.PlanTask = cg4PlanTask
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("wi-1")})
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{task})
	take := func(owner, item string) (bool, error) {
		return cg4Claim(t, db, moveTo, clockAt(o6Now())).Take(t.Context(), orchestrator.ItemRef{Orchestrator: owner, Item: item})
	}
	deletes := 0
	between := &raceDB{QueueDB: db}
	between.onDelete = func() {
		deletes++
		if got := r.ids(moveTo, orchestrator.ShardState); got != "wi-1" {
			t.Fatalf("the copy is not there yet: %q", got)
		}
		for _, item := range []string{"wi-1", cg4PlanTask} {
			if ok, err := take(moveTo, item); ok || !errors.Is(err, orchestrator.ErrItemClaimed) {
				t.Errorf("%s may start while the old queue holds it: %v (%v)", item, ok, err)
			}
		}
		for owner, item := range map[string]string{moveTo: "mine", moveFrom: "b-1"} {
			if ok, err := take(owner, item); err != nil || !ok {
				t.Errorf("%s of %s, which the old queue does not hold: %v (%v)", item, owner, ok, err)
			}
		}
	}
	if _, err := r.move(between, false); err != nil || deletes != 1 {
		t.Fatalf("the move: %v, after %d looks", err, deletes)
	}
	for _, item := range []string{"wi-1", cg4PlanTask} {
		if ok, err := take(moveTo, item); err != nil || !ok {
			t.Errorf("%s cannot start after the move: %v (%v)", item, ok, err)
		}
	}
}

// The hand-over of the claim comes before the delete, so a claim that is already
// the new queue's does not say the old one has let the task go.
func TestAHandedOverClaimWaitsForTheOldQueue(t *testing.T) {
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	task := workItemOf("demo-a")
	task.PlanTask = cg4PlanTask
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{task})
	if ok, err := cg4Claim(t, db, moveFrom, clockAt(o6Now())).Take(t.Context(), cg4Ref(t, moveFrom)); err != nil || !ok {
		t.Fatalf("the old queue's take: %v (%v)", ok, err)
	}
	mine := cg4Claim(t, db, moveTo, clockAt(o6Now()))
	looked := false
	if _, err := r.move(&raceDB{QueueDB: db, onDelete: func() {
		looked = true
		var doc struct{ Holder string }
		if _, _, err := db.GetETag(t.Context(), cg4Path(t, moveTo), &doc); err != nil || doc.Holder != moveTo {
			t.Fatalf("the claim is %q's before the delete (%v)", doc.Holder, err)
		}
		if ok, err := mine.Take(t.Context(), cg4Ref(t, moveTo)); ok || !errors.Is(err, orchestrator.ErrItemClaimed) {
			t.Errorf("the task may start while the old queue holds it: %v (%v)", ok, err)
		}
	}}, false); err != nil || !looked {
		t.Fatalf("the move: %v, looked %v", err, looked)
	}
	if ok, err := mine.Take(t.Context(), cg4Ref(t, moveTo)); err != nil || !ok {
		t.Errorf("the task cannot start after the move: %v (%v)", ok, err)
	}
}

// A's move died between its copy and its delete, and B updates next: B finishes
// A's move, or the item would stand in both their queues.
func TestMoveTargetFinishesACutOffMove(t *testing.T) {
	const other = "aurora~b"
	now := o6Now()
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	target := func(to string) string {
		return orchestrator.MoveTarget(t.Context(), db, moveFrom, to, orchestrator.RoleOrchestrator)
	}
	item := o6ApprovedBy(workItemOf("wi-1"), now.Add(-time.Hour))
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{item, workItemOf("wi-2")})
	// The same ids in a queue of its own are other work.
	r.put("aurora~night", orchestrator.ShardState, []orchestrator.WorkItem{o6ApprovedBy(workItemOf("wi-1"), now), workItemOf("wi-2")})
	if got := target(other); got != other {
		t.Fatalf("a move nobody began goes to %s", got)
	}

	cut := errors.New("cut off")
	if _, err := r.move(&cutDB{QueueDB: db, err: cut}, false); !errors.Is(err, cut) {
		t.Fatalf("the move was not cut off: %v", err)
	}
	if got := target(moveTo); got != moveTo {
		t.Errorf("the person's own next update moves to %s", got)
	}
	got := target(other)
	if _, _, err := orchestrator.MoveQueue(t.Context(), db, moveFrom, got, orchestrator.RoleOrchestrator, false); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{moveFrom: "", moveTo: "wi-1 wi-2", other: ""} {
		if held := r.ids(id, orchestrator.ShardState); held != want {
			t.Errorf("%s holds %q, want %q", id, held, want)
		}
	}
}

// The same move, cut off at a plan's node: the state node is gone by then.
func TestMoveTargetFinishesAMoveCutOffInAPlan(t *testing.T) {
	const other = "aurora~b"
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	task := o6ApprovedBy(workItemOf("demo-a"), o6Now().Add(-time.Hour))
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{task})
	r.put(moveFrom, orchestrator.ShardBacklog, []orchestrator.WorkItem{o6ApprovedBy(workItemOf("b-1"), o6Now())})
	target := func(to string) string {
		return orchestrator.MoveTarget(t.Context(), db, moveFrom, to, orchestrator.RoleOrchestrator)
	}
	if got := target(other); got != other {
		t.Fatalf("a move nobody began goes to %s", got)
	}
	cut := errors.New("cut off")
	if _, err := r.move(&cutDB{QueueDB: db, err: cut}, false); !errors.Is(err, cut) {
		t.Fatalf("the move was not cut off: %v", err)
	}
	for _, to := range []string{moveTo, other} {
		if got := target(to); got != moveTo {
			t.Errorf("the update of %s moves to %s, want %s", to, got, moveTo)
		}
	}
	// A plan that cannot be read hides no other.
	r.f.Set("orchestrator/"+moveFrom+"/plans/broken", json.RawMessage(`{"schema_version":999}`))
	if got := target(other); got != moveTo {
		t.Errorf("with an unreadable plan the update moves to %s", got)
	}
}

// Two moves were cut off: each person's next update finishes their own.
func TestMoveTargetPrefersTheUpdatersOwnCopy(t *testing.T) {
	const other = "aurora~b"
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	item := o6ApprovedBy(workItemOf("wi-1"), o6Now().Add(-time.Hour))
	for _, id := range []string{moveFrom, moveTo, other} {
		r.put(id, orchestrator.ShardState, []orchestrator.WorkItem{item})
	}
	for _, to := range []string{moveTo, other} {
		if got := orchestrator.MoveTarget(t.Context(), db, moveFrom, to, orchestrator.RoleOrchestrator); got != to {
			t.Errorf("the update of %s moves to %s", to, got)
		}
	}
}

// cutDB fails the delete, which is where a move that dies halfway stops.
type cutDB struct {
	orchestrator.QueueDB
	err error
}

func (d *cutDB) PutIfMatch(ctx context.Context, path, etag string, v any) error {
	if v == nil {
		return d.err
	}
	return d.QueueDB.PutIfMatch(ctx, path, etag, v)
}

// A started plan task goes on in the queue it moved to, and stays closed to
// everybody else.
func TestMoveQueueHandsOverThePlansClaims(t *testing.T) {
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	task := workItemOf("demo-a")
	task.PlanTask = cg4PlanTask
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{task})
	take := func(id string) bool {
		t.Helper()
		ok, err := cg4Claim(t, db, id, clockAt(o6Now())).Take(t.Context(), cg4Ref(t, id))
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !take(moveFrom) || take(moveTo) {
		t.Fatal("the fixture's claim is not the old queue's")
	}
	if _, err := r.move(db, false); err != nil {
		t.Fatal(err)
	}
	if !take(moveTo) || take(moveFrom) || take("aurora~other") {
		t.Error("the claim did not move with its task")
	}
}

// The shared backlog's claim follows the approval; nobody else's does.
func TestABacklogClaimFollowsTheApprover(t *testing.T) {
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	for _, tc := range []struct {
		owner string
		want  bool
	}{{moveFrom, true}, {"aurora~a", false}} {
		ref := orchestrator.ItemRef{Orchestrator: tc.owner, Item: "b-1"}
		if ok, err := cg4Claim(t, db, "aurora~a", clockAt(o6Now())).Take(t.Context(), ref); err != nil || !ok {
			t.Fatalf("the first take: %v (%v)", ok, err)
		}
		if ok, err := cg4Claim(t, db, "aurora~b", clockAt(o6Now())).Take(t.Context(), ref); err != nil || ok != tc.want {
			t.Errorf("an item of %s: taken %v (%v), want %v", tc.owner, ok, err, tc.want)
		}
	}
}

func TestPersonalOrchestratorID(t *testing.T) {
	seen := map[string]string{}
	for person, want := range map[string]string{
		"Someone@Example.com": "aurora~someone-example-com",
		"o'brien@example.com": "",
		"o-brien@example.com": "",
		"a.very.long.address.of.somebody@a-long-company-name.example.com": "",
		"山田":               "",
		"dimi@lattica.com": "aurora~dimi-lattica-com",
		"a@b.example.com":  "aurora~a-b-example-com",
		"a.b@example.com":  "",
		"a.b.example@com":  "",
		"a@b@example.com":  "",
	} {
		id, err := orchestrator.PersonalOrchestratorID(moveFrom, person)
		if err != nil || !orchestrator.ValidOrchestratorID(id) || want != "" && id != want {
			t.Errorf("%s: %q (%v), want %q", person, id, err, want)
		}
		if who, dup := seen[id]; dup {
			t.Errorf("%s and %s share %s", who, person, id)
		}
		seen[id] = person
	}
	if _, err := orchestrator.PersonalOrchestratorID(moveFrom, " "); err == nil {
		t.Error("nobody has an orchestrator")
	}
}

func TestReadProjectStatesKeepsTheReadableOnes(t *testing.T) {
	r := newMoveRig(t)
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("wi-1")})
	r.put(moveTo, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("wi-2")})
	r.put("belong", orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("wi-3")})
	r.f.Set("orchestrator/aurora~broken/state", json.RawMessage(`{"schema_version":999}`))
	states, err := orchestrator.ReadProjectStates(t.Context(), rtdbClient(t, r.f), moveFrom, orchestrator.RoleOrchestrator)
	if err == nil || len(states) != 2 || states[0].AgentID != moveFrom || states[1].AgentID != moveTo {
		t.Errorf("read %d states (%v), want the project's two readable ones and the error", len(states), err)
	}
}

// An archived plan task has no item left to name it, so its claim is found by the
// plan. A claim of another orchestrator, or of a plan that did not move, stays.
func TestMoveQueueHandsOverAnArchivedTasksClaim(t *testing.T) {
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	n := r.node(moveFrom, orchestrator.PlanShard("demo"))
	s, etag, err := n.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.Archived, s.Rev = []orchestrator.Archived{{ID: "A", Outcome: "done", At: o6Now()}}, s.Rev+1
	if err := n.Save(t.Context(), s, etag); err != nil {
		t.Fatal(err)
	}
	take := func(id, item string) bool {
		t.Helper()
		ok, err := cg4Claim(t, db, id, clockAt(o6Now())).Take(t.Context(), orchestrator.ItemRef{Orchestrator: id, Item: item})
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !take(moveFrom, cg4PlanTask) || !take("aurora~other", "demo/B") || !take(moveFrom, "elsewhere/A") {
		t.Fatal("the fixture's claims were not taken")
	}
	if _, err := r.move(db, false); err != nil {
		t.Fatal(err)
	}
	if !take(moveTo, cg4PlanTask) {
		t.Error("the archived task cannot run again from the queue it moved to")
	}
	if take(moveTo, "demo/B") || take(moveTo, "elsewhere/A") {
		t.Error("the move took a claim that was not the moved plan's")
	}
}

// The old queue finished a task the target holds its own item of: the claim stays
// closed, or the target's daemon could run the task again. An open claim moves.
func TestMoveQueueKeepsAFinishedClaimFromTheTargetsOwnItem(t *testing.T) {
	for name, tc := range map[string]struct {
		held, finished, want bool
	}{
		"finished, the target holds an item": {held: true, finished: true},
		"finished, the target holds none":    {finished: true, want: true},
		"open, the target holds an item":     {held: true, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			db := rtdbClient(t, r.f)
			other, task := workItemOf("demo-b"), workItemOf("demo-a")
			other.PlanTask, task.PlanTask = "demo/B", cg4PlanTask
			r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{other})
			if tc.held {
				r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{task})
			}
			from := cg4Claim(t, db, moveFrom, clockAt(o6Now()))
			if ok, err := from.Take(t.Context(), cg4Ref(t, moveFrom)); err != nil || !ok {
				t.Fatalf("the fixture's claim: %v (%v)", ok, err)
			}
			if err := from.Refresh(t.Context(), []orchestrator.Held{{Ref: cg4Ref(t, moveFrom), Finished: tc.finished}}); err != nil {
				t.Fatal(err)
			}
			if _, err := r.move(db, false); err != nil {
				t.Fatal(err)
			}
			if ok, err := cg4Claim(t, db, moveTo, clockAt(o6Now())).Take(t.Context(), cg4Ref(t, moveTo)); err != nil || ok != tc.want {
				t.Errorf("the target may start the task: %v (%v), want %v", ok, err, tc.want)
			}
		})
	}
}

// The target's own item already ran, so its next run is one a person asks for: the
// old queue's finished claim comes along, or nothing could ever start the task.
func TestMoveQueueHandsOverAFinishedClaimToAnItemThatRan(t *testing.T) {
	now := o6Now()
	old, attempt := o6FailedItem("demo-a", now.Add(-2*time.Hour), now.Add(-time.Hour))
	old.PlanTask = cg4PlanTask
	attempt.SpecDigest = orchestrator.SpecDigest(old)
	again := o6ApprovedBy(old, now)
	byHand := workItemOf("20261107-110000-c0de")
	byHand.PlanTask, byHand.Attempts, byHand.Adopted = cg4PlanTask, 1, true
	retrying := o6ApprovedBy(old, attempt.ApprovalAt)
	for name, tc := range map[string]struct {
		mine orchestrator.WorkItem
		want bool
	}{
		"approved again after a move that was cut off": {again, true},
		"run by hand": {byHand, true},
		"with a retry left that nobody asked for": {retrying, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			db := rtdbClient(t, r.f)
			r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{old}, attempt)
			r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{tc.mine}, attempt)
			from := cg4Claim(t, db, moveFrom, clockAt(now))
			if ok, err := from.Take(t.Context(), cg4Ref(t, moveFrom)); err != nil || !ok {
				t.Fatalf("the fixture's claim: %v (%v)", ok, err)
			}
			if err := from.Refresh(t.Context(), []orchestrator.Held{{Ref: cg4Ref(t, moveFrom), Finished: true}}); err != nil {
				t.Fatal(err)
			}
			if _, err := r.move(db, false); err != nil {
				t.Fatal(err)
			}
			if ok, err := cg4Claim(t, db, moveTo, clockAt(now)).Take(t.Context(), cg4Ref(t, moveTo)); err != nil || ok != tc.want {
				t.Errorf("the task may start from the new queue: %v (%v), want %v", ok, err, tc.want)
			}
		})
	}
}

// A finished item that moves takes its claim along, so it can be approved again.
func TestMoveQueueHandsOverAMovedItemsFinishedClaim(t *testing.T) {
	r := newMoveRig(t)
	db := rtdbClient(t, r.f)
	task := workItemOf("demo-a")
	task.PlanTask = cg4PlanTask
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{task})
	r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{task})
	from := cg4Claim(t, db, moveFrom, clockAt(o6Now()))
	if ok, err := from.Take(t.Context(), cg4Ref(t, moveFrom)); err != nil || !ok {
		t.Fatalf("the fixture's claim: %v (%v)", ok, err)
	}
	if err := from.Refresh(t.Context(), []orchestrator.Held{{Ref: cg4Ref(t, moveFrom), Finished: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.move(db, false); err != nil {
		t.Fatal(err)
	}
	if ok, err := cg4Claim(t, db, moveTo, clockAt(o6Now())).Take(t.Context(), cg4Ref(t, moveTo)); err != nil || !ok {
		t.Errorf("a move that finishes an earlier one left the claim behind: %v (%v)", ok, err)
	}
}

// A move carries a running item's approval over; nothing approves it again.
func TestMoveQueueKeepsARunningItemsApproval(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	item, open := o6OpenItem("wi-1", "20261107-120000-eeee", now.Add(-time.Hour), now)
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{item}, open)
	if n, err := r.move(rtdbClient(t, r.f), false); err != nil || n != 1 {
		t.Fatalf("moved %d: %v", n, err)
	}
	s, _, err := r.node(moveTo, orchestrator.ShardState).Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := s.Item("wi-1"); w.Phase != orchestrator.PhaseRunning || w.Approved == nil || !w.Approved.At.Equal(item.Approved.At) {
		t.Errorf("the item arrived as %+v", w)
	}
}
