package plan

import (
	"encoding/json"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The window tests (GW2a) are all one shape: a plan status document built by
// hand, and the window it must produce. The window is a pure function of that
// document — it reads no clock, no bucket and no file — so what is pinned here
// is the picture itself: which nodes are drawn, where the chains are cut, how
// much finished work is counted, and that a page is a page of a fixed list.

// windowTask is an open task of a hand-built plan: ready, with the tasks it
// needs. A closed one is windowDone below.
func windowTask(id string, needs ...string) StateNode {
	return StateNode{ID: id, Title: "task " + id, State: StateReady, Needs: needs}
}

func windowDone(id string, needs ...string) StateNode {
	return StateNode{ID: id, Title: "task " + id, State: StateDone, Closed: true, Needs: needs}
}

// windowPlan is a plan status document over the given nodes, with the figures
// State would have set: Tasks over all of them and Closed over the closed ones.
func windowPlan(id string, nodes ...StateNode) StatePlan {
	closed := 0
	for _, n := range nodes {
		if n.Closed {
			closed++
		}
	}
	return StatePlan{ID: id, Nodes: nodes, Tasks: len(nodes), Closed: closed, Open: len(nodes) - closed}
}

// windowChain is n open tasks in a line, a1 -> a2 -> ... -> an.
func windowChain(n int) []StateNode {
	nodes := make([]StateNode, 0, n)
	for i := 1; i <= n; i++ {
		id := "a" + strconv.Itoa(i)
		if i == 1 {
			nodes = append(nodes, windowTask(id))
			continue
		}
		nodes = append(nodes, windowTask(id, "a"+strconv.Itoa(i-1)))
	}
	return nodes
}

func nodeIDs(nodes []WindowNode) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.ID)
	}
	return out
}

func TestWindowCutsAtThreeHops(t *testing.T) {
	// a -> b -> c -> d -> e, every one open. The chain head is a, the window
	// keeps a, b, c and d — three hops — and e is one "+1 more" cut after d.
	doc := Window([]StatePlan{windowPlan("p", windowChain(5)...)})
	if len(doc.Plans) != 1 {
		t.Fatalf("plans: got %d, want 1", len(doc.Plans))
	}
	got := doc.Plans[0]
	if want := []string{"a1", "a2", "a3", "a4"}; !reflect.DeepEqual(nodeIDs(got.Nodes), want) {
		t.Errorf("nodes: got %v, want %v", nodeIDs(got.Nodes), want)
	}
	wantEdges := []WindowEdge{
		{From: "a2", To: "a1"}, {From: "a3", To: "a2"}, {From: "a4", To: "a3"},
	}
	if !reflect.DeepEqual(got.Edges, wantEdges) {
		t.Errorf("edges: got %v, want %v", got.Edges, wantEdges)
	}
	wantMore := []WindowMore{{After: "a4", Count: 1}}
	if !reflect.DeepEqual(got.More, wantMore) {
		t.Errorf("more: got %v, want %v", got.More, wantMore)
	}
	if got.DoneCount != 0 {
		t.Errorf("done_count: got %d, want 0", got.DoneCount)
	}
	if doc.NextPage != "" {
		t.Errorf("next_page: got %q, want none on a window", doc.NextPage)
	}
}

func TestWindowCutsEachChainAtItsOwnHead(t *testing.T) {
	// Two chains, one of seven and one of two, so the cut counts a whole run
	// rather than a hop, and a chain shorter than the cut is not cut at all.
	nodes := append(windowChain(7), windowTask("b1"), windowTask("b2", "b1"))
	got := Window([]StatePlan{windowPlan("p", nodes...)}).Plans[0]
	if want := []string{"a1", "a2", "a3", "a4", "b1", "b2"}; !reflect.DeepEqual(nodeIDs(got.Nodes), want) {
		t.Errorf("nodes: got %v, want %v", nodeIDs(got.Nodes), want)
	}
	wantMore := []WindowMore{{After: "a4", Count: 3}}
	if !reflect.DeepEqual(got.More, wantMore) {
		t.Errorf("more: got %v, want %v", got.More, wantMore)
	}
}

func TestWindowCountsDone(t *testing.T) {
	// The finished work is counted, never drawn: a closed task downstream of an
	// open one is part of the count and not a node or a cut, and an open task
	// whose every dependency is closed is a chain head of its own.
	nodes := []StateNode{
		windowTask("open1"),
		windowDone("done1", "open1"),
		windowDone("done2"),
		windowTask("open2", "done2"),
		windowDone("done3", "open2"),
		windowDone("done4"),
	}
	got := Window([]StatePlan{windowPlan("p", nodes...)}).Plans[0]
	if want := []string{"open1", "open2"}; !reflect.DeepEqual(nodeIDs(got.Nodes), want) {
		t.Errorf("nodes: got %v, want %v", nodeIDs(got.Nodes), want)
	}
	if len(got.Edges) != 0 {
		t.Errorf("edges: got %v, want none", got.Edges)
	}
	if len(got.More) != 0 {
		t.Errorf("more: got %v, want none", got.More)
	}
	if got.DoneCount != 4 {
		t.Errorf("done_count: got %d, want 4", got.DoneCount)
	}
}

func TestWindowDoneByOutcome(t *testing.T) {
	// The run's outcome decides (D3708): a task whose latest run ended done with
	// a merge nobody could confirm carries the mark and is closed all the same —
	// it is a figure in the done count, not a node a screen still has to ask
	// about. The plain read keeps such a task open (StateNode.Closed), which is a
	// different read's rule.
	unknown := StateNode{ID: "u1", Title: "task u1", State: StateDone, Mark: MergeUnknown}
	got := Window([]StatePlan{windowPlan("p", unknown, windowDone("d1"))}).Plans[0]
	if len(got.Nodes) != 0 {
		t.Errorf("nodes: got %v, want none: a done task is counted, whatever its merge mark", nodeIDs(got.Nodes))
	}
	if got.DoneCount != 2 {
		t.Errorf("done_count: got %d, want 2", got.DoneCount)
	}
}

func TestWindowWithNoOpenNodeIsOneDoneNode(t *testing.T) {
	// A plan whose work is all finished draws no node and one count: the block
	// is still there, because "this plan has 3 done" is what the screen says.
	doc := Window([]StatePlan{windowPlan("p", windowDone("d1"), windowDone("d2"), windowDone("d3"))})
	if len(doc.Plans) != 1 {
		t.Fatalf("plans: got %d, want 1", len(doc.Plans))
	}
	got := doc.Plans[0]
	if len(got.Nodes) != 0 {
		t.Errorf("nodes: got %v, want none", nodeIDs(got.Nodes))
	}
	if len(got.More) != 0 {
		t.Errorf("more: got %v, want none", got.More)
	}
	if got.DoneCount != 3 {
		t.Errorf("done_count: got %d, want 3", got.DoneCount)
	}
}

func TestWindowFoldsQuietPlans(t *testing.T) {
	// D3709's rule, both halves. A plan is quiet when it has no running or ready
	// task and no run inside the fourteen days: it is folded out of the window
	// and into one node, whose ids are in the walk's own order. A plan with a
	// running or a ready task is never quiet, however stale its runs, and a plan
	// whose last run is inside the window is not quiet either.
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	old, recent := now.Add(-30*24*time.Hour), now.Add(-time.Hour)
	notStarted := func(id string) []StateNode {
		return []StateNode{{ID: id, Title: "task " + id, State: StateNotStarted}}
	}
	plans := []StatePlan{
		windowPlan("ready", windowTask("a1")),                           // a ready task: never quiet
		windowPlan("running", StateNode{ID: "r1", State: StateRunning}), // a running task: never quiet
		windowPlan("fresh", notStarted("x1")...),                        // its run is inside the window
		windowPlan("plans/abandoned", notStarted("y1")...),              // dormant, with a run long past
		windowPlan("never", notStarted("z1")...),                        // dormant, and no run at all
	}
	last := map[string]time.Time{
		"ready": old, "running": old, "fresh": recent, "plans/abandoned": old,
		// "never" is absent: a plan no run has worked on.
	}
	kept, quiet := FoldQuiet(plans, last, now)
	var keptIDs []string
	for _, p := range kept {
		keptIDs = append(keptIDs, p.ID)
	}
	if want := "ready running fresh"; strings.Join(keptIDs, " ") != want {
		t.Errorf("kept = %v, want %q", keptIDs, want)
	}
	if quiet == nil {
		t.Fatalf("quiet = nil, want the folded plans")
	}
	if quiet.Count != 2 {
		t.Errorf("quiet.count = %d, want 2", quiet.Count)
	}
	if want := "plans/abandoned never"; strings.Join(quiet.Plans, " ") != want {
		t.Errorf("quiet.plans = %v, want %q in the walk's own order", quiet.Plans, want)
	}

	// And the node is absent — nil, not an empty one — when nothing is quiet, so
	// a read that folded no plan carries no `quiet` member at all.
	if _, none := FoldQuiet([]StatePlan{windowPlan("ready", windowTask("a1"))}, last, now); none != nil {
		t.Errorf("quiet = %+v, want nil when no plan is dormant", none)
	}
}

func TestExpandPagesStable(t *testing.T) {
	// A chain of ten open tasks behind a cut, and five finished ones behind the
	// done count. Every page is a window onto a fixed, artifact-ordered list:
	// the same token returns the same nodes, a short last page has no next
	// token, and a page carries only the edges between its own nodes.
	nodes := append(windowChain(10),
		windowDone("d1"), windowDone("d2"), windowDone("d3"), windowDone("d4"), windowDone("d5"))
	plans := []StatePlan{windowPlan("p", nodes...)}

	win := Window(plans).Plans[0]
	if want := []WindowMore{{After: "a4", Count: 6}}; !reflect.DeepEqual(win.More, want) {
		t.Fatalf("window more: got %v, want %v", win.More, want)
	}
	if win.DoneCount != 5 {
		t.Fatalf("window done_count: got %d, want 5", win.DoneCount)
	}

	page1, err := Expand(plans, "p", "a4", "", 3)
	if err != nil {
		t.Fatalf("Expand page 1: %v", err)
	}
	if want := []string{"a5", "a6", "a7"}; !reflect.DeepEqual(nodeIDs(page1.Plans[0].Nodes), want) {
		t.Errorf("page 1 nodes: got %v, want %v", nodeIDs(page1.Plans[0].Nodes), want)
	}
	if page1.NextPage != "3" {
		t.Errorf("page 1 next_page: got %q, want %q", page1.NextPage, "3")
	}
	wantEdges := []WindowEdge{{From: "a6", To: "a5"}, {From: "a7", To: "a6"}}
	if !reflect.DeepEqual(page1.Plans[0].Edges, wantEdges) {
		t.Errorf("page 1 edges: got %v, want %v", page1.Plans[0].Edges, wantEdges)
	}
	// The plan's own two facts are repeated unchanged, so paging moves neither
	// the "N done" node nor a "+N more" one (C-WINDOW).
	if !reflect.DeepEqual(page1.Plans[0].More, win.More) || page1.Plans[0].DoneCount != win.DoneCount {
		t.Errorf("page 1 more/done_count: got %v/%d, want the plan's %v/%d",
			page1.Plans[0].More, page1.Plans[0].DoneCount, win.More, win.DoneCount)
	}

	page2, err := Expand(plans, "p", "a4", "3", 3)
	if err != nil {
		t.Fatalf("Expand page 2: %v", err)
	}
	if want := []string{"a8", "a9", "a10"}; !reflect.DeepEqual(nodeIDs(page2.Plans[0].Nodes), want) {
		t.Errorf("page 2 nodes: got %v, want %v", nodeIDs(page2.Plans[0].Nodes), want)
	}
	if page2.NextPage != "" {
		t.Errorf("page 2 next_page: got %q, want none", page2.NextPage)
	}

	again, err := Expand(plans, "p", "a4", "", 3)
	if err != nil {
		t.Fatalf("Expand again: %v", err)
	}
	if !reflect.DeepEqual(again, page1) {
		t.Errorf("the same token gave a different page:\n got %+v\nwant %+v", again, page1)
	}

	past, err := Expand(plans, "p", "a4", "6", 3)
	if err != nil {
		t.Fatalf("Expand past the end: %v", err)
	}
	if len(past.Plans[0].Nodes) != 0 || past.NextPage != "" {
		t.Errorf("a page past the end: got %v, next %q, want none", nodeIDs(past.Plans[0].Nodes), past.NextPage)
	}

	// The done node pages the finished tasks, in the artifact's own order.
	done, err := Expand(plans, "p", "", "", 2)
	if err != nil {
		t.Fatalf("Expand done: %v", err)
	}
	if want := []string{"d1", "d2"}; !reflect.DeepEqual(nodeIDs(done.Plans[0].Nodes), want) {
		t.Errorf("done page nodes: got %v, want %v", nodeIDs(done.Plans[0].Nodes), want)
	}
	if done.NextPage != "2" {
		t.Errorf("done page next_page: got %q, want %q", done.NextPage, "2")
	}
	doneLast, err := Expand(plans, "p", "", "4", 2)
	if err != nil {
		t.Fatalf("Expand done last: %v", err)
	}
	if want := []string{"d5"}; !reflect.DeepEqual(nodeIDs(doneLast.Plans[0].Nodes), want) {
		t.Errorf("done last page nodes: got %v, want %v", nodeIDs(doneLast.Plans[0].Nodes), want)
	}
	if doneLast.NextPage != "" {
		t.Errorf("done last next_page: got %q, want none", doneLast.NextPage)
	}
}

func TestExpandUnknownPlanRefused(t *testing.T) {
	plans := []StatePlan{windowPlan("p", windowChain(2)...)}
	if _, err := Expand(plans, "other", "", "", 0); err == nil {
		t.Fatal("Expand of a plan this read does not carry: want a refusal, got none")
	}
}

func TestExpandBadPageTokenRefused(t *testing.T) {
	plans := []StatePlan{windowPlan("p", windowChain(2)...)}
	if _, err := Expand(plans, "p", "", "not-a-page", 0); err == nil {
		t.Fatal("Expand with a token this read did not write: want a refusal, got none")
	}
}

// TestWindowFieldNames pins the document's wire keys, which C-WINDOW fixes in
// schemas/plan-window.schema.json: a rename here is a wire change and not a
// refactor.
func TestWindowFieldNames(t *testing.T) {
	doc := Window([]StatePlan{windowPlan("p", windowChain(5)...)})
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	assertKeys(t, "document", got, "plans", "warnings")

	plans := got["plans"].([]any)
	if len(plans) != 1 {
		t.Fatalf("plans: got %d, want 1", len(plans))
	}
	plan := plans[0].(map[string]any)
	assertKeys(t, "plan", plan, "plan", "nodes", "edges", "done_count", "more")

	node := plan["nodes"].([]any)[0].(map[string]any)
	assertKeys(t, "node", node, "id", "state", "title")

	edge := plan["edges"].([]any)[0].(map[string]any)
	assertKeys(t, "edge", edge, "from", "to")

	more := plan["more"].([]any)[0].(map[string]any)
	assertKeys(t, "more", more, "after", "count")

	// A page is the same document, and only a page that has more to give carries
	// the token: a --window read is never paged, so it never writes one.
	page, err := Expand([]StatePlan{windowPlan("p", windowChain(8)...)}, "p", "a4", "", 2)
	if err != nil {
		t.Fatalf("Expand: %v", err)
	}
	raw, err = json.Marshal(page)
	if err != nil {
		t.Fatalf("Marshal page: %v", err)
	}
	got = nil
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("Unmarshal page: %v", err)
	}
	assertKeys(t, "page", got, "plans", "warnings", "next_page")
}

func assertKeys(t *testing.T, what string, got map[string]any, want ...string) {
	t.Helper()
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sort.Strings(want)
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("%s keys: got %v, want %v", what, keys, want)
	}
}
