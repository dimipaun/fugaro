package orchestrator_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	v10Head   = "1f0a9c2b3d4e5f60718293a4b5c6d7e8f9012345"
	v10Digest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// withV10 is s at version 10 with every field that version added.
func withV10(s orchestrator.State) orchestrator.State {
	s = s.Clone()
	s.SchemaVersion = orchestrator.SchemaVersion
	at, left := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC), 3
	w := &s.WorkItems[0]
	w.Landing = &orchestrator.Landing{Step: "merge", At: at}
	w.LastMove = &orchestrator.LastMove{Move: "rework", At: at, HeadSHA: v10Head}
	w.RunsLeft = &left
	w.SplitFrom = "wi-parent"
	w.Land = &orchestrator.LandWord{By: "owner@example.com", At: at, HeadSHA: v10Head}
	w.Footprint = []string{"internal/orchestrator/**"}
	it := &s.Intents[0]
	it.Kind, it.Engine, it.Base, it.TaskDigest = orchestrator.IntentReview, "fast", "release/1.2", v10Digest
	return s
}

func TestMigrateV9KeepsApprovals(t *testing.T) {
	old := mustDecode(t, readFixture(t), true)
	if old.SchemaVersion != orchestrator.HeldSchemaVersion {
		t.Fatalf("the fixture is at version %d", old.SchemaVersion)
	}
	got, changed := orchestrator.Migrate(old.Clone())
	if !changed || got.SchemaVersion != 10 {
		t.Fatalf("changed = %v, version = %d", changed, got.SchemaVersion)
	}
	got.SchemaVersion = old.SchemaVersion
	if !reflect.DeepEqual(got, old) {
		t.Fatal("the raise changed more than the version")
	}
	w := got.WorkItems[0]
	if w.Approved == nil || w.Approved.SpecDigest != orchestrator.SpecDigest(w) || got.Intents[0].SpecDigest != w.Approved.SpecDigest {
		t.Fatal("the approval is not the item's own after the raise")
	}
	if with := withV10(old).WorkItems[0]; orchestrator.SpecDigest(with) != w.Approved.SpecDigest {
		t.Fatal("a field of version 10 moved the approval's digest")
	}
}

func TestStateV10RoundTrip(t *testing.T) {
	s := withV10(mustDecode(t, readFixture(t), true))
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := compileSchema(t, "../../schemas/orchestrator-state.schema.json").Validate(jsonValue(t, raw)); err != nil {
		t.Fatalf("the state schema refuses the new fields: %v", err)
	}
	back, err := orchestrator.DecodeState(raw)
	if err != nil || !reflect.DeepEqual(back, s) {
		t.Fatalf("round trip: %v", err)
	}
	c := s.Clone()
	w := c.WorkItems[0]
	w.Landing.Step, w.LastMove.Move, *w.RunsLeft, w.Land.By, w.Footprint[0] = "x", "x", 0, "x", "x"
	if !reflect.DeepEqual(back, s) {
		t.Fatal("Clone shares a field of version 10")
	}
}

func TestStateV10RefusesBadFields(t *testing.T) {
	fixture := mustDecode(t, readFixture(t), true)
	for name, spoil := range map[string]func(w *orchestrator.WorkItem, it *orchestrator.Intent){
		"landing step":    func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.Landing.Step = "" },
		"landing time":    func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.Landing.At = time.Time{} },
		"move":            func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.LastMove.Move = "merge" },
		"move head":       func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.LastMove.HeadSHA = "main" },
		"runs left":       func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { *w.RunsLeft = -1 },
		"its own piece":   func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.SplitFrom = w.ID },
		"land by nobody":  func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.Land.By = "" },
		"land at no head": func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.Land.HeadSHA = "" },
		"footprint":       func(w *orchestrator.WorkItem, _ *orchestrator.Intent) { w.Footprint = []string{"a\nb"} },
		"kind":            func(_ *orchestrator.WorkItem, it *orchestrator.Intent) { it.Kind = "merge" },
		"engine":          func(_ *orchestrator.WorkItem, it *orchestrator.Intent) { it.Engine = "a/b" },
		"base":            func(_ *orchestrator.WorkItem, it *orchestrator.Intent) { it.Base = "-x y" },
		"task digest":     func(_ *orchestrator.WorkItem, it *orchestrator.Intent) { it.TaskDigest = "abc" },
	} {
		s := withV10(fixture)
		spoil(&s.WorkItems[0], &s.Intents[0])
		if err := orchestrator.ValidateState(s); !errors.Is(err, orchestrator.ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// The moves of landing and of the next-move step wait for version 10, and a late
// report's fold (CanMoveTo) never makes one.
func TestStateV10Edges(t *testing.T) {
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	for _, e := range [][2]orchestrator.Phase{
		{orchestrator.PhaseFailed, orchestrator.PhaseReview},
		{orchestrator.PhaseBlocked, orchestrator.PhaseReview},
		{orchestrator.PhaseReview, orchestrator.PhaseQueued},
		{orchestrator.PhaseBlocked, orchestrator.PhaseDone},
	} {
		if e[0].CanMoveTo(e[1]) {
			t.Errorf("%s -> %s: a fold may make it", e[0], e[1])
		}
		for _, v := range []int{orchestrator.HeldSchemaVersion, orchestrator.SchemaVersion} {
			s := stateWithAQueuedItem(t, now)
			s.SchemaVersion, s.WorkItems[0].Phase = v, e[0]
			next, err := applyAs(t, s, orchestrator.Daemon, "orchestrator-a", now, phaseOp("wi-1", &e[1], nil))
			if v == orchestrator.HeldSchemaVersion {
				if !errors.Is(err, orchestrator.ErrInvalid) {
					t.Errorf("%s -> %s at version %d: err = %v", e[0], e[1], v, err)
				}
			} else if err != nil || next.WorkItems[0].Phase != e[1] || next.SchemaVersion != v {
				t.Errorf("%s -> %s at version %d: %v", e[0], e[1], v, err)
			}
		}
	}
	s := stateWithAQueuedItem(t, now)
	s.SchemaVersion, s.WorkItems[0].Phase = orchestrator.SchemaVersion, orchestrator.PhaseFailed
	done := orchestrator.PhaseDone
	if _, err := applyAs(t, s, orchestrator.Daemon, "orchestrator-a", now, phaseOp("wi-1", &done, nil)); !errors.Is(err, orchestrator.ErrInvalid) {
		t.Errorf("a failed item went straight to done: %v", err)
	}
}

func TestDaemonKeepsV9UntilUpdate(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	f := gcpfake.NewRTDB(t)
	node, err := orchestrator.NewNode(orchestrator.NodeOptions{DB: rtdbClient(t, f), AgentID: daemonID, Role: orchestrator.RoleOrchestrator})
	if err != nil {
		t.Fatal(err)
	}
	seed := stateWithAQueuedItem(t, now)
	seed.AgentID, seed.SchemaVersion = daemonID, orchestrator.HeldSchemaVersion
	_, etag, err := node.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := node.Save(ctx, seed, etag); err != nil {
		t.Fatal(err)
	}

	write := func(note string) orchestrator.State {
		t.Helper()
		s, etag, err := node.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := mustApply(t, s, orchestrator.Session, "s", now, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert,
			WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Note: &note}})
		if err := node.Save(ctx, next, etag); err != nil {
			t.Fatal(err)
		}
		return next
	}
	prev := compileSchema(t, "testdata/prev-release/state.schema.json")
	// Nothing raised it, an older release did, and a node that does not read.
	for _, raised := range []any{nil, 9, "x"} {
		if raised != nil {
			f.Set(orchestrator.RaisedPath, raised)
		}
		s := write("before")
		if v := nodeInt(t, document(t, storedNode(t, f, node.Path())), "schema_version"); v != 9 {
			t.Fatalf("with %v the node was written at version %d", raised, v)
		}
		raw, err := orchestrator.EncodeState(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := prev.Validate(jsonValue(t, raw)); err != nil {
			t.Fatalf("the service of the release behind refuses the node: %v", err)
		}
	}
	s, etag, err := node.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for name, only := range map[string]func(*orchestrator.State){
		"an item's": func(s *orchestrator.State) { s.WorkItems[0].RunsLeft = new(int) },
		"an intent's": func(s *orchestrator.State) {
			s.Intents = withV10(mustDecode(t, readFixture(t), true)).Intents
			s.WorkItems[0].Attempts = 1
			s.Intents[0].ID = "wi-1:1"
		},
	} {
		bad := s.Clone()
		only(&bad)
		if err := node.Save(ctx, bad, etag); err == nil || !strings.Contains(err.Error(), "needs schema version 10") {
			t.Errorf("%s field was written at version 9: %v", name, err)
		}
	}

	f.Set(orchestrator.RaisedPath, orchestrator.SchemaVersion)
	after := write("after")
	if after.SchemaVersion != 10 || nodeInt(t, document(t, storedNode(t, f, node.Path())), "schema_version") != 10 {
		t.Fatalf("after the update the node is at version %d", after.SchemaVersion)
	}
	if !reflect.DeepEqual(after.WorkItems[0].Approved, seed.WorkItems[0].Approved) {
		t.Fatal("the raise changed the approval")
	}
	// A plan imported after the update starts at the new version.
	plan, err := orchestrator.NewNode(orchestrator.NodeOptions{DB: rtdbClient(t, f), AgentID: daemonID, Role: orchestrator.RoleOrchestrator, Shard: orchestrator.PlanShard("demo")})
	if err != nil {
		t.Fatal(err)
	}
	if s, _, err := plan.Load(ctx); err != nil || s.SchemaVersion != 10 {
		t.Fatalf("a new node after the update: version %d, %v", s.SchemaVersion, err)
	}
}

func TestStateV10ImportKeepsTheFootprint(t *testing.T) {
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	in := planImportInput()
	in.Nodes[0].Footprint = []string{"internal/a.go"}
	run := func(s orchestrator.State, in orchestrator.PlanImportInput) (orchestrator.State, int) {
		t.Helper()
		p, _, err := orchestrator.PlanImportPatch(s, in)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Ops) == 0 {
			return s, 0
		}
		return mustApply(t, s, orchestrator.Session, "import", now, p.Ops...), len(p.Ops)
	}
	held := planImportState()
	held.SchemaVersion = orchestrator.HeldSchemaVersion
	held, _ = run(held, in)
	if w, _ := held.Item("A"); w.Footprint != nil {
		t.Fatal("a footprint was written at version 9")
	}
	// The same import after the raise adds it, and nothing else.
	raised, _ := orchestrator.Migrate(held)
	before, _ := raised.Item("A")
	raised, n := run(raised, in)
	w, _ := raised.Item("A")
	if n != 1 || !slices.Equal(w.Footprint, in.Nodes[0].Footprint) || orchestrator.SpecDigest(w) != orchestrator.SpecDigest(before) {
		t.Fatalf("%d ops, footprint %v", n, w.Footprint)
	}
	if _, n := run(raised, in); n != 0 {
		t.Fatalf("a second import wrote %d ops", n)
	}
	// A plan whose footprints would fill the node is imported without them.
	big := planImportInput()
	for i := range big.Nodes {
		for range orchestrator.MaxFootprint {
			big.Nodes[i].Footprint = append(big.Nodes[i].Footprint, strings.Repeat("a", orchestrator.MaxFootprintRunes))
		}
	}
	s, _ := run(planImportState(), big)
	if w, ok := s.Item("A"); !ok || w.Footprint != nil {
		t.Fatalf("item written %v, footprint of %d paths", ok, len(w.Footprint))
	}
	if big.Nodes[0].Footprint == nil {
		t.Fatal("the import changed its caller's graph")
	}
	// A re-import that leaves a footprint out clears the old one: absent is
	// unknown, and the old globs are not this graph's.
	bad := planImportInput()
	bad.Nodes[0].Footprint = []string{"a\nb"}
	for name, in := range map[string]orchestrator.PlanImportInput{"too large": big, "invalid": bad, "none": planImportInput()} {
		s, n := run(raised, in)
		if w, _ := s.Item("A"); n != 1 || w.Footprint != nil {
			t.Errorf("%s: %d ops, and the item keeps %d old paths", name, n, len(w.Footprint))
		}
		if _, n := run(s, in); n != 0 {
			t.Errorf("%s: a second import wrote %d ops", name, n)
		}
	}
	feet := []string{"**"}
	if _, err := applyAs(t, raised, orchestrator.DecisionAgent, "agent", now, orchestrator.Op{Op: orchestrator.OpWorkItemUpsert,
		WorkItem: &orchestrator.WorkItemOp{ID: "A", Footprint: &feet}}); !errors.Is(err, orchestrator.ErrActorNotAllowed) {
		t.Fatalf("the decision agent widened a footprint: %v", err)
	}
}

// A split piece becomes an item, so its limits are the item's.
func TestV10NextMovePieceFitsAnItem(t *testing.T) {
	if runstore.MaxMoveTitle != orchestrator.MaxTitleRunes || runstore.MaxMovePieceBrief != orchestrator.MaxBriefRunes {
		t.Error("a split piece and a backlog item are bounded differently")
	}
}
