package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rigor"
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

// daemon is the orchestrator id's own cycle over its nodes as they stand.
func (r moveRig) daemon(id string, now time.Time, runs ...string) *cg4Orchestrator {
	r.t.Helper()
	o := &cg4Orchestrator{t: r.t, launcher: &o6Launcher{}, mint: &o6Mint{t: r.t, runs: runs}, reader: &tickReader{}, plan: r.node(id, orchestrator.PlanShard("demo"))}
	o.tick = &orchestrator.Tick{
		Store: r.node(id, orchestrator.ShardState), Nodes: []orchestrator.Store{o.plan}, Runs: o.reader, Launcher: o.launcher,
		Mint: o.mint.mint, Caps: o6Caps(), Claims: cg4Claim(r.t, rtdbClient(r.t, r.f), id, clockAt(now)), Now: clockAt(now), Notifier: &tickSink{},
	}
	return o
}

// claim is id's claim of the plan task, last stamped at at.
func (r moveRig) claim(id string, at time.Time, finished bool) {
	r.t.Helper()
	c := cg4Claim(r.t, rtdbClient(r.t, r.f), id, clockAt(at))
	if ok, err := c.Take(r.t.Context(), cg4Ref(r.t, id)); err != nil || !ok {
		r.t.Fatalf("the fixture's claim: %v (%v)", ok, err)
	}
	if err := c.Refresh(r.t.Context(), []orchestrator.Held{{Ref: cg4Ref(r.t, id), Finished: finished}}); err != nil {
		r.t.Fatal(err)
	}
}

// approve is a person's approval of one item of id's plan.
func (r moveRig) approve(id, item string, at time.Time) error {
	r.t.Helper()
	n := r.node(id, orchestrator.PlanShard("demo"))
	s, etag, err := n.Load(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	w, ok := s.Item(item)
	if !ok {
		r.t.Fatalf("no item %s", item)
	}
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{{
		Op: orchestrator.OpWorkItemApprove, Approve: &orchestrator.ApproveOp{ID: item, SpecDigest: orchestrator.SpecDigest(w)},
	}}}, orchestrator.Actor{Class: orchestrator.Session, Name: "owner", Now: at})
	if err != nil {
		return err
	}
	return n.Save(r.t.Context(), next, etag)
}

const (
	moveLiveRun = "20261107-100000-aaaa"
	moveNewRun  = "20261107-130000-bbbb"
)

// taskItems is one plan task as both queues hold it: the old queue's item with
// an attempt, and the target's own, approved at own. sameID gives both one id, the
// target's having failed once by hand before that approval.
func taskItems(sameID bool, phase orchestrator.Phase, started, own time.Time) (theirs, mine orchestrator.WorkItem, their orchestrator.Intent, my []orchestrator.Intent) {
	theirs, their = o6OpenItem("demo-a", moveLiveRun, started, started)
	theirs.PlanTask = cg4PlanTask
	theirs = o6ApprovedBy(theirs, started)
	their.SpecDigest = orchestrator.SpecDigest(theirs)
	switch theirs.Phase = phase; phase {
	case orchestrator.PhaseDone:
		theirs.Approved, their.Outcome = nil, orchestrator.OutcomeSucceeded
	case orchestrator.PhaseFailed:
		their.Outcome = orchestrator.OutcomeFailed
	}
	mine = workItemOf("my-a")
	if sameID {
		var failed orchestrator.Intent
		mine, failed = o6FailedItem("demo-a", started.Add(-2*time.Hour), started.Add(-2*time.Hour))
		my = []orchestrator.Intent{failed}
	}
	mine.PlanTask = cg4PlanTask
	mine = o6ApprovedBy(mine, own)
	for i := range my {
		my[i].SpecDigest = orchestrator.SpecDigest(mine)
	}
	return theirs, mine, their, my
}

// The target's own approved item of a task does not start beside the run the old
// queue has going, nor on that approval once the run finished it; a person's
// next approval starts it (#7596).
func TestAMovedLiveRunIsNotDoubled(t *testing.T) {
	now := o6Now()
	for _, sameID := range []bool{false, true} {
		for _, own := range []time.Duration{-3 * time.Hour, -time.Minute} {
			for _, cutOff := range []bool{false, true} {
				t.Run(fmt.Sprintf("sameID=%v own=%v cutOff=%v", sameID, own, cutOff), func(t *testing.T) {
					r := newMoveRig(t)
					theirs, mine, their, my := taskItems(sameID, orchestrator.PhaseRunning, now.Add(-time.Hour), now.Add(own))
					r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{theirs}, their)
					r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{mine}, my...)
					r.claim(moveFrom, now, false)
					if cutOff {
						if _, err := r.move(&cutDB{QueueDB: rtdbClient(t, r.f), err: errors.New("cut off")}, false); err == nil {
							t.Fatal("the move was not cut off")
						}
					}
					if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
						t.Fatal(err)
					}
					d := r.daemon(moveTo, now, moveNewRun)
					d.reader.reports = []orchestrator.RunReport{{RunID: moveLiveRun, Started: true}}
					d.step()
					if len(d.launcher.asked) != 0 {
						t.Fatalf("a run started beside the live one: %v", d.launcher.asked)
					}
					var running *orchestrator.ItemRunningError
					if err := r.approve(moveTo, mine.ID, now); !errors.As(err, &running) {
						t.Errorf("an approval while the task's run is going: %v", err)
					}
					d.reader.reports = []orchestrator.RunReport{{RunID: moveLiveRun, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded}}
					d.step()
					d.step()
					if len(d.launcher.asked) != 0 {
						t.Fatalf("the finished task ran again on an older approval: %v", d.launcher.asked)
					}
					if sameID {
						return // One item, and it is done.
					}
					if w, _ := d.planState().Item(mine.ID); w.Phase != orchestrator.PhaseBlocked || w.Note == "" {
						t.Errorf("nothing says why the item waits: %+v", w)
					}
					later := now.Add(time.Minute)
					if err := r.approve(moveTo, mine.ID, later); err != nil {
						t.Fatal(err)
					}
					d = r.daemon(moveTo, later, moveNewRun)
					if d.step(); len(d.launcher.asked) != 1 {
						t.Error("the task is stuck: a new approval does not start it")
					}
				})
			}
		}
	}
}

// A task the old queue finished runs again only on an approval given after it,
// however close to the finish the older one came (#7596).
func TestAMovedFinishedTaskNeedsANewApproval(t *testing.T) {
	now := o6Now()
	beat := now.Add(-time.Minute)
	for _, sameID := range []bool{false, true} {
		for name, own := range map[string]time.Time{"before the last beat": beat.Add(-time.Minute), "between it and the finish": beat.Add(10 * time.Second)} {
			for _, archived := range []bool{false, true} {
				t.Run(fmt.Sprintf("sameID=%v archived=%v %s", sameID, archived, name), func(t *testing.T) {
					r := newMoveRig(t)
					theirs, mine, their, my := taskItems(sameID, orchestrator.PhaseDone, now.Add(-time.Hour), own)
					items := []orchestrator.WorkItem{theirs}
					intents := []orchestrator.Intent{their}
					if archived {
						items, intents = []orchestrator.WorkItem{workItemOf("demo-b")}, nil
					}
					r.put(moveFrom, orchestrator.PlanShard("demo"), items, intents...)
					r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{mine}, my...)
					r.claim(moveFrom, beat, true)
					if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
						t.Fatal(err)
					}
					d := r.daemon(moveTo, now, moveNewRun)
					d.step()
					if len(d.launcher.asked) != 0 {
						t.Fatalf("the finished task ran again on an older approval: %v", d.launcher.asked)
					}
					if w, _ := d.planState().Item(mine.ID); w.Phase != orchestrator.PhaseBlocked || w.Note == "" {
						t.Errorf("nothing says why the item waits: %+v", w)
					}
					later := now.Add(time.Minute)
					if err := r.approve(moveTo, mine.ID, later); err != nil {
						t.Fatal(err)
					}
					d = r.daemon(moveTo, later, moveNewRun)
					if d.step(); len(d.launcher.asked) != 1 {
						t.Error("the task is stuck: a new approval does not start it")
					}
				})
			}
		}
	}
}

// The other way round: the target finished the task, and the old queue's item of
// it was approved before that.
func TestAMovedItemDoesNotRepeatWhatTheTargetFinished(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	done, waits, attempt, _ := taskItems(false, orchestrator.PhaseDone, now.Add(-time.Hour), now.Add(-2*time.Hour))
	r.claim(moveTo, now, true)
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{waits})
	r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{done}, attempt)
	if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
		t.Fatal(err)
	}
	d := r.daemon(moveTo, now, moveNewRun)
	if d.step(); len(d.launcher.asked) != 0 {
		t.Fatalf("the finished task ran again on an older approval: %v", d.launcher.asked)
	}
	later := now.Add(time.Minute)
	if err := r.approve(moveTo, waits.ID, later); err != nil {
		t.Fatal(err)
	}
	d = r.daemon(moveTo, later, moveNewRun)
	if d.step(); len(d.launcher.asked) != 1 {
		t.Error("the task is stuck: a new approval does not start it")
	}
}

// twoOfOneTask is a queue after a move left it two approved items of one task,
// one of which its daemon has started. It answers the one that waits.
func twoOfOneTask(t *testing.T, r moveRig, now time.Time) (*cg4Orchestrator, string) {
	t.Helper()
	theirs, mine, their, _ := taskItems(false, orchestrator.PhaseFailed, now.Add(-time.Hour), now.Add(-time.Minute))
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{theirs}, their)
	r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{mine})
	r.claim(moveFrom, now.Add(-2*time.Minute), false)
	if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
		t.Fatal(err)
	}
	d := r.daemon(moveTo, now, moveNewRun, "20261107-130000-cccc")
	d.step()
	d.step()
	if len(d.launcher.asked) != 1 {
		t.Fatalf("one task has %d runs going: %v", len(d.launcher.asked), d.launcher.asked)
	}
	for _, w := range d.planState().WorkItems {
		if w.RunID != moveNewRun {
			return d, w.ID
		}
	}
	t.Fatal("no item waits")
	return nil, ""
}

// Two items of one task, both approved and neither running: one run at a time,
// and the second not at all once the first has brought the task to an end, with
// a pull request or without. It is blocked with the reason, and stays so when the
// finished item leaves the list; a new approval starts it.
func TestTwoMovedItemsOfOneTaskRunOnce(t *testing.T) {
	now := o6Now()
	for name, tc := range map[string]struct {
		outcome orchestrator.Outcome
		pr      int
		ends    bool
	}{
		"done": {orchestrator.OutcomeSucceeded, 0, true}, "in review": {orchestrator.OutcomeSucceeded, 12, true},
		"cancelled": {orchestrator.OutcomeCancelled, 0, true},
		"failed":    {orchestrator.OutcomeFailed, 0, false}, "refused": {orchestrator.OutcomeRefused, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			d, waits := twoOfOneTask(t, r, now)
			// It waits for room too, so only the look at every item can block it.
			d.tick.Caps.MaxRunning = 0
			d.reader.reports = []orchestrator.RunReport{{RunID: moveNewRun, Started: true, Finished: true, Outcome: tc.outcome, PRNumber: tc.pr}}
			d.step()
			d.tick.Caps = o6Caps()
			w, _ := d.planState().Item(waits)
			if !tc.ends {
				if d.step(); len(d.launcher.asked) != 2 {
					t.Errorf("a run that ended %s keeps the task's other item from starting: %+v", tc.outcome, w)
				}
				return
			}
			if w.Phase != orchestrator.PhaseBlocked || w.Approved != nil || !strings.HasPrefix(w.Note, "daemon: "+waits+" is held") || len(w.Note) > 140 || strings.Contains(w.Note, "another orchestrator") {
				t.Errorf("nothing says why the item waits: %+v", w)
			}
			s := d.planState()
			r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{w}, s.Intents...)
			d.step()
			if d.step(); len(d.launcher.asked) != 1 {
				t.Fatalf("the finished task ran again on an older approval: %v", d.launcher.asked)
			}
			later := now.Add(time.Minute)
			if err := r.approve(moveTo, waits, later); err != nil {
				t.Fatal(err)
			}
			d = r.daemon(moveTo, later, "20261107-130000-cccc")
			if d.step(); len(d.launcher.asked) != 1 {
				t.Error("the task is stuck: a new approval does not start it")
			}
		})
	}
}

// The item that finished the task has left the list: its claim still holds the
// old approval of the other one, which failed once and has a retry left.
func TestAFinishedClaimOutlivesTheItemThatFinished(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	mine, _, it, _ := taskItems(false, orchestrator.PhaseFailed, now.Add(-2*time.Hour), now)
	r.claim(moveTo, now.Add(-time.Hour), true)
	r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{mine}, it)
	d := r.daemon(moveTo, now, moveNewRun, "20261107-130000-cccc")
	d.tick.Caps.MaxRunning = 0
	d.step() // Only settles the claims.
	d.tick.Caps = o6Caps()
	if d.step(); len(d.launcher.asked) != 0 {
		t.Fatalf("the finished task ran again on an older approval: %v", d.launcher.asked)
	}
	if w, _ := d.planState().Item(mine.ID); w.Phase != orchestrator.PhaseBlocked || !strings.HasPrefix(w.Note, "daemon: "+mine.ID+" is held") {
		t.Errorf("nothing says why the item waits: %+v", w)
	}
	later := now.Add(time.Minute)
	if err := r.approve(moveTo, mine.ID, later); err != nil {
		t.Fatal(err)
	}
	d = r.daemon(moveTo, later, moveNewRun, "20261107-130000-cccc")
	if d.step(); len(d.launcher.asked) != 1 {
		t.Fatal("the task is stuck: a new approval does not start it")
	}
	d.reader.reports = []orchestrator.RunReport{{RunID: moveNewRun, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed}}
	if d.step(); len(d.launcher.asked) != 2 {
		t.Error("the new approval's retry was refused over the older finish")
	}
}

// A put-back task's retry is not held by the copy that finished it before.
func TestARetryBesideAFinishedTwinStillStarts(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	done, mine, attempt, _ := taskItems(false, orchestrator.PhaseDone, now.Add(-time.Hour), now)
	r.claim(moveTo, now.Add(-30*time.Minute), true)
	r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{done, mine}, attempt)
	d := r.daemon(moveTo, now, moveNewRun, "20261107-130000-cccc")
	d.step()
	d.reader.reports = []orchestrator.RunReport{{RunID: moveNewRun, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed}}
	d.tick.Caps.MaxRunning = 0
	d.step()
	d.tick.Caps = o6Caps()
	if d.step(); len(d.launcher.asked) != 2 {
		t.Errorf("%d runs, want the first attempt and its retry", len(d.launcher.asked))
	}
}

// A committed attempt never started, and another run of the task ended since: the
// attempt is closed, so that the new approval the note asks for can be given.
func TestAnUnstartedAttemptOfAnEndedTaskIsClosed(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"the daemon's note":                   nil,
		"a person's note":                     func(string) string { return "ask Ann first" },
		"a person's note marked twice":        func(string) string { return "daemon: daemon: ask Ann first" },
		"a person's words after the daemon's": func(note string) string { return note + " (asked Ann)" },
	} {
		t.Run(name, func(t *testing.T) { unstartedAttemptOfAnEndedTask(t, edit) })
	}
}

// edit is what a person makes of the note the daemon left, nil for nothing.
func unstartedAttemptOfAnEndedTask(t *testing.T, edit func(string) string) {
	now := o6Now()
	r := newMoveRig(t)
	const adopted = "20261107-113000-dddd"
	open, _, attempt, _ := taskItems(false, orchestrator.PhaseRunning, now.Add(-time.Hour), now)
	byHand := workItemOf(adopted)
	byHand.PlanTask, byHand.Phase, byHand.RunID, byHand.Attempts, byHand.Adopted = cg4PlanTask, orchestrator.PhaseRunning, adopted, 1, true
	run := orchestrator.Intent{ID: orchestrator.IntentID(adopted, 1), RunID: adopted, SpecDigest: orchestrator.SpecDigest(byHand), ApprovalAt: now, At: now}
	r.claim(moveTo, now.Add(-time.Hour), false)
	r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{open, byHand}, attempt, run)
	d := r.daemon(moveTo, now, moveNewRun)
	d.reader.reports = []orchestrator.RunReport{{RunID: adopted, Started: true}}
	if d.step(); len(d.launcher.asked) != 0 {
		t.Fatalf("the attempt was started beside the adopted run: %v", d.launcher.asked)
	}
	d.reader.reports = []orchestrator.RunReport{{RunID: adopted, Started: true, Finished: true, Outcome: orchestrator.OutcomeSucceeded, PRNumber: 12}}
	d.step()
	if w, _ := d.planState().Item(open.ID); w.Phase != orchestrator.PhaseBlocked || w.Note == "" || len(d.launcher.asked) != 0 {
		t.Fatalf("the attempt was not closed: %+v, asked %v", w, d.launcher.asked)
	}
	later := now.Add(time.Minute)
	if err := r.approve(moveTo, open.ID, later); err != nil {
		t.Fatalf("the approval the note asks for: %v", err)
	}
	want := ""
	if edit != nil {
		s := d.planState()
		w, _ := s.Item(open.ID)
		want = strings.ReplaceAll(edit(w.Note), "daemon: ", "")
		s = mustApply(t, s, orchestrator.Session, "session", later, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert,
			WorkItem: &orchestrator.WorkItemOp{ID: open.ID, Note: ptr(edit(w.Note))}})
		r.put(moveTo, orchestrator.PlanShard("demo"), s.WorkItems, s.Intents...)
	}
	d = r.daemon(moveTo, later, moveNewRun)
	if d.step(); len(d.launcher.asked) != 1 {
		t.Error("the new approval does not start the item")
	}
	if w, _ := d.planState().Item(open.ID); w.Note != want {
		t.Errorf("the item started, and its note says %q, want %q", w.Note, want)
	}
}

// startedSince answers a cycle's first read of the runs, and says started after it.
type startedSince struct {
	*tickReader
	run   string
	reads int
}

func (r *startedSince) Runs(ctx context.Context, ids []string) ([]orchestrator.RunReport, error) {
	if r.reads++; r.reads > 1 {
		return []orchestrator.RunReport{{RunID: r.run, Started: true}}, nil
	}
	return r.tickReader.Runs(ctx, ids)
}

// An attempt of an ended task that may be starting stays open: closed, its run
// would go on unseen beside the next one.
func TestAnAttemptThatMayBeStartingStaysOpen(t *testing.T) {
	now := o6Now()
	for name, tc := range map[string]struct {
		arrange func(*cg4Orchestrator)
		closed  bool
	}{
		"never started":          {func(*cg4Orchestrator) {}, true},
		"started since the read": {func(d *cg4Orchestrator) { d.tick.Runs = &startedSince{tickReader: d.reader, run: moveLiveRun} }, false},
		"an execution is going":  {func(d *cg4Orchestrator) { d.tick.Executions = executions{going: true} }, false},
		"the fence says it may run": {func(d *cg4Orchestrator) {
			d.tick.Fence = func(context.Context, string, string) (bool, error) { return false, errors.New("starting") }
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			open, done, attempt, _ := taskItems(false, orchestrator.PhaseRunning, now.Add(-time.Hour), now)
			done.Phase, done.Approved, done.RunID, done.Attempts = orchestrator.PhaseDone, nil, moveNewRun, 1
			ended := orchestrator.Intent{ID: orchestrator.IntentID(done.ID, 1), RunID: moveNewRun, SpecDigest: orchestrator.SpecDigest(done), ApprovalAt: now, At: now, Outcome: orchestrator.OutcomeSucceeded}
			r.claim(moveTo, now, true)
			r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{open, done}, attempt, ended)
			d := r.daemon(moveTo, now)
			tc.arrange(d)
			d.step()
			s := d.planState()
			i := slices.IndexFunc(s.Intents, func(it orchestrator.Intent) bool { return it.ID == attempt.ID })
			if i < 0 || (s.Intents[i].Outcome != "") != tc.closed {
				t.Errorf("the attempt's outcome, want closed %v: %+v", tc.closed, s.Intents)
			}
			if len(d.launcher.asked) != 0 {
				t.Errorf("started %v", d.launcher.asked)
			}
		})
	}
}

// While the attempt stays open no approval is taken, so nothing may ask for one,
// or promise that the run starts.
func TestAnAttemptLeftOpenAsksForNoApproval(t *testing.T) {
	now := o6Now()
	w, it := o6OpenItem("wi-1", sweepRun, now.Add(-time.Hour), now.Add(-time.Hour))
	twin := w
	twin.ID, twin.Phase, twin.Approved, twin.RunID, twin.Attempts = "wi-2", orchestrator.PhaseDone, nil, moveNewRun, 1
	w.PlanTask, twin.PlanTask = cg4PlanTask, cg4PlanTask
	it.SpecDigest = orchestrator.SpecDigest(w)
	w.Approved.SpecDigest = it.SpecDigest
	ended := orchestrator.Intent{ID: orchestrator.IntentID(twin.ID, 1), RunID: moveNewRun, SpecDigest: orchestrator.SpecDigest(twin), ApprovalAt: it.ApprovalAt, At: now, Outcome: orchestrator.OutcomeSucceeded}
	h := newSweep(t, newHarness(t, tickState(t, now, []orchestrator.WorkItem{w, twin}, []orchestrator.Intent{it, ended}), now), now)
	h.tick.Fence = func(context.Context, string, string) (bool, error) { return false, errors.New("the run is starting") }
	h.clock.at = h.clock.at.Add(time.Minute)
	rep, err := h.tick.Step(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.HeldErrs) != 1 || rep.HeldErrs[0].Error() != "wi-1: the run is starting" {
		t.Errorf("said %v, want the fence's own reason", rep.HeldErrs)
	}
	q := h.questions()
	if len(q) != 1 || !strings.Contains(q[0].Question, "closes by itself") || strings.Contains(q[0].Question, "starts by itself") {
		t.Errorf("asked %+v", q)
	}
	if len(h.launcher.asked) != 0 {
		t.Errorf("started %v", h.launcher.asked)
	}
}

// checkedLauncher answers CheckLaunch with held.
type checkedLauncher struct {
	*o6Launcher
	held error
}

func (l *checkedLauncher) CheckLaunch(context.Context, orchestrator.Spec) error { return l.held }

// A new approval of an ended task outlives a launch that was held, or that failed
// after its attempt was written: the finish put back on the claim is the old one.
func TestANewApprovalOutlivesALaunchThatDidNotStart(t *testing.T) {
	now := o6Now()
	for name, failed := range map[string]bool{"held": false, "failed": true} {
		t.Run(name, func(t *testing.T) {
			r := newMoveRig(t)
			done, mine, attempt, _ := taskItems(false, orchestrator.PhaseDone, now.Add(-time.Hour), now.Add(-2*time.Hour))
			r.claim(moveTo, now.Add(-30*time.Minute), true)
			r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{done, mine}, attempt)
			d := r.daemon(moveTo, now, moveNewRun, "20261107-130000-cccc")
			clock := func(at time.Time) {
				d.tick.Now, d.tick.Claims = clockAt(at), cg4Claim(t, rtdbClient(t, r.f), moveTo, clockAt(at))
			}
			d.step()
			at := now.Add(time.Minute)
			if err := r.approve(moveTo, mine.ID, at); err != nil {
				t.Fatal(err)
			}
			at = at.Add(time.Minute)
			clock(at)
			l := &checkedLauncher{o6Launcher: d.launcher}
			d.tick.Launcher = l
			if failed {
				d.launcher.refuse = errors.New("the platform answered 500")
			} else {
				l.held = &orchestrator.LaunchHeld{By: "a pool", CycleGoesOn: true, Err: errors.New("no pool")}
			}
			if _, err := d.tick.Step(t.Context()); (err != nil) != failed {
				t.Fatalf("the cycle: %v", err)
			}
			if err := d.tick.Claims.Refresh(t.Context(), d.tick.Held()); err != nil {
				t.Fatal(err)
			}
			if len(d.launcher.started) != 0 {
				t.Fatal("the launch was meant not to start")
			}
			l.held, d.launcher.refuse = nil, nil
			clock(at.Add(orchestrator.ClaimTTL + time.Minute))
			if d.step(); len(d.launcher.started) != 1 {
				w, _ := d.planState().Item(mine.ID)
				t.Errorf("the approval was lost: %s %q", w.Phase, w.Note)
			}
		})
	}
}

// The resident pass takes no claim, and starts nothing beside a twin's run either.
func TestResidentCarryWaitsForATwinsRun(t *testing.T) {
	now := o6Now()
	w, it := o6OpenItem("wi-1", sweepRun, now.Add(-time.Hour), now.Add(-time.Hour))
	twin, live := o6OpenItem("wi-2", moveLiveRun, now, now)
	for _, same := range []bool{false, true} {
		if same {
			w.PlanTask, twin.PlanTask = cg4PlanTask, cg4PlanTask
		}
		it.SpecDigest, live.SpecDigest = orchestrator.SpecDigest(w), orchestrator.SpecDigest(twin)
		w.Approved.SpecDigest, twin.Approved.SpecDigest = it.SpecDigest, live.SpecDigest
		l := &o6Launcher{}
		orchestrator.ResidentCarry(t.Context(), orchestrator.Starter{Launcher: l}, stack(t, now, []orchestrator.WorkItem{w, twin}, []orchestrator.Intent{it, live}), orchestrator.RunView{}, orchestrator.Caps{}, now)
		if started := len(l.started) > 0; started == same {
			t.Errorf("one task %v: started %v", same, l.started)
		}
	}
}

// The ladder starts nothing for an item whose task another item is running.
func TestTickLadderWaitsForATwinsRun(t *testing.T) {
	now := o6Now()
	w, its := spentOn(t, "wi-1", now, nil)
	w.PlanTask = cg4PlanTask
	for i := range its {
		its[i].SpecDigest = orchestrator.SpecDigest(w)
	}
	for _, running := range []bool{false, true} {
		items, intents := []orchestrator.WorkItem{w}, its
		if running {
			twin, it := o6OpenItem("twin", moveLiveRun, now, now)
			twin.PlanTask = cg4PlanTask
			items, intents = append(items, twin), append(intents[:len(intents):len(intents)], it)
		}
		h, l := ladderTick(t, stack(t, now, items, intents), now, moveNewRun)
		h.reader.reports = []orchestrator.RunReport{{RunID: moveLiveRun, Started: true}}
		l.reads["wi-1"] = reading(rigor.Pro, time.Hour, headA)
		if h.step(); (len(l.launched) == 0) != running {
			t.Errorf("twin running %v: the ladder launched %d", running, len(l.launched))
		}
	}
}

// An older release's command can write the plan's old node again: the item then
// waits for the next update, and an empty node holds nothing.
func TestTheOldQueuesPlanWrittenAgainAsksForAnUpdate(t *testing.T) {
	now := o6Now()
	for _, items := range [][]orchestrator.WorkItem{{workItemOf("demo-b")}, {}} {
		r := newMoveRig(t)
		r.claim(moveFrom, now, true)
		r.put(moveFrom, orchestrator.PlanShard("demo"), items)
		took, err := cg4Claim(t, rtdbClient(t, r.f), moveTo, clockAt(now)).TakeApproved(t.Context(), cg4Ref(t, moveTo), now.Add(time.Minute))
		if stands := len(items) > 0; took == stands || stands != (err != nil && strings.Contains(err.Error(), "run fugaro update")) {
			t.Errorf("%d items in the old node: %v (%v)", len(items), took, err)
		}
	}
}

// stopDB fails every write after the first left ones.
type stopDB struct {
	orchestrator.QueueDB
	left int
}

func (d *stopDB) PutIfMatch(ctx context.Context, path, etag string, v any) error {
	if d.left--; d.left < 0 {
		return errors.New("cut off")
	}
	return d.QueueDB.PutIfMatch(ctx, path, etag, v)
}

// A move cut off after any of its writes, and finished by the same or another
// person, starts nothing beside the live run in either person's queue.
func TestACutOffMoveDoublesNoRun(t *testing.T) {
	const other = "aurora~b"
	now := o6Now()
	for _, sameID := range []bool{false, true} {
		for writes := range 3 {
			for _, next := range []string{moveTo, other} {
				t.Run(fmt.Sprintf("sameID=%v after %d writes, then %s", sameID, writes, next), func(t *testing.T) {
					r := newMoveRig(t)
					db := rtdbClient(t, r.f)
					theirs, mine, their, my := taskItems(sameID, orchestrator.PhaseRunning, now.Add(-time.Hour), now.Add(-time.Minute))
					r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{theirs}, their)
					for _, id := range []string{moveTo, other} {
						r.put(id, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{mine}, my...)
					}
					r.claim(moveFrom, now, false)
					if _, err := r.move(&stopDB{QueueDB: db, left: writes}, false); err == nil {
						t.Fatal("the move was not cut off")
					}
					quiet := func(when string) {
						t.Helper()
						for _, id := range []string{moveTo, other} {
							d := r.daemon(id, now, moveNewRun)
							d.reader.reports = []orchestrator.RunReport{{RunID: moveLiveRun, Started: true}}
							if d.step(); len(d.launcher.asked) != 0 {
								t.Fatalf("%s, %s started a run beside the live one", when, id)
							}
						}
					}
					quiet("after the cut")
					target := orchestrator.MoveTarget(t.Context(), db, moveFrom, next, orchestrator.RoleOrchestrator)
					if _, _, err := orchestrator.MoveQueue(t.Context(), db, moveFrom, target, orchestrator.RoleOrchestrator, false); err != nil {
						t.Fatal(err)
					}
					quiet("after the second move")
					if r.ids(moveFrom, orchestrator.PlanShard("demo")) != "" {
						t.Error("the old queue still stands")
					}
				})
			}
		}
	}
}

// Both queues have a run of the task going: neither is retried on the approval it
// had, which would start beside the other.
func TestTwoLiveRunsOfOneTaskAreNotRetried(t *testing.T) {
	now := o6Now()
	for _, sameID := range []bool{false, true} {
		r := newMoveRig(t)
		theirs, mine, their, my := taskItems(sameID, orchestrator.PhaseRunning, now.Add(-time.Hour), now.Add(-time.Minute))
		const byHand = "20261107-113000-dddd"
		mine.Phase, mine.RunID, mine.Attempts = orchestrator.PhaseRunning, byHand, len(my)+1
		my = append(my, orchestrator.Intent{ID: orchestrator.IntentID(mine.ID, mine.Attempts), RunID: byHand,
			SpecDigest: orchestrator.SpecDigest(mine), ApprovalAt: mine.Approved.At, At: mine.Approved.At})
		r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{theirs}, their)
		r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{mine}, my...)
		r.claim(moveFrom, now, false)
		if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
			t.Fatal(err)
		}
		d := r.daemon(moveTo, now, moveNewRun)
		d.reader.reports = []orchestrator.RunReport{{RunID: moveLiveRun, Started: true}, {RunID: byHand, Started: true, Finished: true, Outcome: orchestrator.OutcomeFailed}}
		d.step()
		if d.step(); len(d.launcher.asked) != 0 {
			t.Errorf("sameID=%v: a retry started beside the live run", sameID)
		}
	}
}

// Neither of two live attempts turns out to have started: each is closed, and
// the note does not claim that a person approved the item again.
func TestTwoUnstartedAttemptsSayWhyTheyWereClosed(t *testing.T) {
	now := o6Now()
	r := newMoveRig(t)
	theirs, mine, their, _ := taskItems(false, orchestrator.PhaseRunning, now.Add(-time.Hour), now.Add(-time.Hour))
	mine.Phase, mine.RunID, mine.Attempts = orchestrator.PhaseRunning, moveNewRun, 1
	my := orchestrator.Intent{ID: orchestrator.IntentID(mine.ID, 1), RunID: moveNewRun, SpecDigest: orchestrator.SpecDigest(mine), ApprovalAt: mine.Approved.At, At: mine.Approved.At}
	r.claim(moveFrom, now, false)
	r.put(moveFrom, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{theirs}, their)
	r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{mine}, my)
	if _, err := r.move(rtdbClient(t, r.f), false); err != nil {
		t.Fatal(err)
	}
	d := r.daemon(moveTo, now)
	if d.step(); len(d.launcher.asked) != 0 {
		t.Fatalf("started %v", d.launcher.asked)
	}
	for _, w := range d.planState().WorkItems {
		if w.Phase != orchestrator.PhaseBlocked || !strings.Contains(w.Note, "taken off") || strings.Contains(w.Note, "a person approved") {
			t.Errorf("%s is %s: %q", w.ID, w.Phase, w.Note)
		}
	}
}

// The run that ended the task may have left its item in any phase: a closed pull
// request or a failed bump takes it out of review again.
func TestASucceededRunHoldsItsTwinInAnyPhase(t *testing.T) {
	now := o6Now()
	for _, phase := range []orchestrator.Phase{orchestrator.PhaseFailed, orchestrator.PhaseBlocked} {
		r := newMoveRig(t)
		ran, waits, attempt, _ := taskItems(false, orchestrator.PhaseDone, now.Add(-time.Hour), now.Add(-2*time.Hour))
		ran.Phase = phase
		r.claim(moveTo, now.Add(-3*time.Hour), false)
		r.put(moveTo, orchestrator.PlanShard("demo"), []orchestrator.WorkItem{ran, waits}, attempt)
		d := r.daemon(moveTo, now, moveNewRun)
		d.step()
		if w, _ := d.planState().Item(waits.ID); len(d.launcher.asked) != 0 || w.Phase != orchestrator.PhaseBlocked {
			t.Errorf("beside a %s item whose run succeeded: started %v, item %s", phase, d.launcher.asked, w.Phase)
		}
	}
}
