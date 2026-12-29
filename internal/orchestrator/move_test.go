package orchestrator_test

import (
	"context"
	"encoding/json"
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
	items, err := orchestrator.MoveQueue(r.t.Context(), db, moveFrom, moveTo, orchestrator.RoleOrchestrator, dry)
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

func TestMoveQueueKeepsBothSidesOfAClash(t *testing.T) {
	r := newMoveRig(t)
	r.put(moveFrom, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("wi-1")})
	other := workItemOf("wi-1")
	other.Title = "another item under that id"
	r.put(moveTo, orchestrator.ShardState, []orchestrator.WorkItem{other})
	if _, err := r.move(rtdbClient(t, r.f), false); err == nil || !strings.Contains(err.Error(), "wi-1 is in both") {
		t.Fatalf("the clash was not refused: %v", err)
	}
	if r.ids(moveFrom, orchestrator.ShardState) != "wi-1" || r.ids(moveTo, orchestrator.ShardState) != "wi-1" {
		t.Error("a refused move changed a queue")
	}

	// A move that died after its copy: the same item on both sides finishes.
	r.put(moveTo, orchestrator.ShardState, []orchestrator.WorkItem{workItemOf("wi-1")})
	if n, err := r.move(rtdbClient(t, r.f), false); err != nil || n != 1 || r.ids(moveFrom, orchestrator.ShardState) != "" {
		t.Errorf("a half-done move did not finish: %d (%v)", n, err)
	}
}

func TestPersonalOrchestratorID(t *testing.T) {
	seen := map[string]string{}
	for person, want := range map[string]string{
		"Someone@Example.com": "aurora~someone-example-com",
		"o'brien@example.com": "",
		"o-brien@example.com": "",
		"a.very.long.address.of.somebody@a-long-company-name.example.com": "",
		"山田": "",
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
