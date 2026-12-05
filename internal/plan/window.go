package plan

import (
	"fmt"
	"sort"
	"strconv"
	"time"
)

// This file is the graph window (console-fixes-late-nov, GW2a): the read that
// turns a plan status document into the present and the near future of a plan.
//
// The graph screen used to draw every task a checkout holds — about 900 of them
// across 35 plans — which is a picture nobody can read and a layout that never
// finishes (F6, F9). The window is the answer: a plan's open work, each chain
// followed a few hops downstream of where it opens, everything past that
// collapsed into one "+N more" cut, and the finished work collapsed into one
// count per plan (D3533, D3545).
//
// Three rules decide the picture, and each refuses a tempting shortcut:
//
//   - **The window is over the open work.** A node is in the window when it is
//     open — running, blocked, ready or not-started — and it lies within
//     WindowDepth hops downstream of the head of its chain. Finished work is
//     never a window node: it is counted, once per plan, in DoneCount. The
//     window's own closed rule is WindowClosed (D3708): a task whose latest run
//     ended done counts closed whatever its merge mark, which is what keeps a
//     task nobody could confirm merged out of the picture and in the count.
//   - **A chain is cut at WindowDepth hops from its head, and it is measured on
//     the open graph.** A chain is the open tasks a task unblocks; a closed task
//     ends a chain rather than extending it, because its own successors are
//     reached from whatever open task unblocks them and not through it. This is
//     what keeps the window small on a plan whose finished work outnumbers its
//     live work, which is every plan this screen was built for.
//   - **Everything here is pure.** The window is a function of the status
//     document and nothing else — no clock, no bucket, no filesystem — so the
//     console's read and a test's read of one document are the same picture.
//
// The document's field names are C-WINDOW's to fix (schemas/plan-window.schema.json);
// this file declares the Go side of them, and `plan status --window` prints it
// (GW2b). Nothing here reads or writes anything.

// WindowDepth is how many hops downstream of a chain head the window follows:
// the spec's "current task plus the next three steps" (D3545). It is a named
// constant rather than a literal so that Expand, which takes no depth of its
// own, cuts at the same place Window does.
const WindowDepth = 3

// QuietWindow is how long a plan may hold no run before the window calls it
// dormant: D3709's fourteen days. A plan with no running or ready task and no
// run inside this window folds into the document's one quiet node instead of
// being drawn.
const QuietWindow = 14 * 24 * time.Hour

// WindowPageSize is how many nodes one `--expand` page carries when the caller
// names no size (C-WINDOW's 100). A page is bounded so that expanding a cut on
// a plan with hundreds of hidden nodes is a page and not the whole graph.
const WindowPageSize = 100

// WindowDoc is the `plan status --window` document, and the answer of one
// `--expand` page. Plans is one block per plan, in the read's own order.
// Warnings are the read's own lines — what it could not read, so a plan missing
// from Plans is said rather than implied — and they are the document's because a
// renderer draws them. NextPage is set only by an expand that has more to give:
// it is the token the next `--page` carries, and it is absent when the expansion
// is complete.
type WindowDoc struct {
	Plans    []WindowPlan `json:"plans"`
	Warnings []string     `json:"warnings"`
	NextPage string       `json:"next_page,omitempty"`
	// Quiet is the one "N quiet plans" node (D3709): the plans dormant by the
	// window's rule, folded out of Plans and drawn as one node. It is absent
	// when the read folded none, so a document without the node reads as one
	// that found no quiet plan.
	Quiet *WindowQuiet `json:"quiet,omitempty"`
}

// WindowQuiet is the window's one quiet node: how many plans were folded into
// it, and their ids in the walk's own path order. A plan is quiet when it has
// no running or ready task and no run inside QuietWindow (D3709); the node
// expands on demand, reading the folded plans by id.
type WindowQuiet struct {
	Count int      `json:"count"`
	Plans []string `json:"plans"`
}

// WindowPlan is one plan's window: the open nodes drawn, the edges between
// them, how much finished work the plan collapses into its "N done" node, and
// one cut per chain that runs past the window's edge.
type WindowPlan struct {
	// Plan is the plan's id, as IDFromPath gives it and as `--expand` names it.
	// It is the key a renderer joins a window block to a plan by.
	Plan string `json:"plan"`
	// Nodes are the window's nodes, in the artifact's own order: every open node
	// within WindowDepth hops of a chain head. A finished task is never here; it
	// is in DoneCount.
	Nodes []WindowNode `json:"nodes"`
	// Edges are the plan's own dependencies, kept only where both ends are
	// window nodes: an edge to a finished or a cut node is drawn as a done count
	// or a cut, not as a line to nowhere.
	Edges []WindowEdge `json:"edges"`
	// DoneCount is how many of the plan's tasks are closed by the window's own
	// rule (WindowClosed): done, whatever the merge mark, or cancelled, which
	// counts as done (A3, D3708). It is the figure the plan's one "N done" node
	// carries.
	DoneCount int `json:"done_count"`
	// More is one cut per chain that leaves the window: the node the cut sits
	// after, and how many nodes are hidden beyond it. Expanding the cut reads
	// them, a page at a time.
	More []WindowMore `json:"more"`
}

// WindowNode is one node of the window: what a screen draws and colours. Its
// state is the status read's own word (running, blocked, ready, not-started),
// mapped per A3, and nothing else about the task is carried — the window is a
// picture, and a screen that needs a task's run, release or pull request reads
// the plan's full document for it.
type WindowNode struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Title string `json:"title"`
}

// WindowEdge is one dependency between two window nodes, in the document's own
// direction: From needs To (C-WINDOW's `from`/`to`, the direction the CLI's wire
// edges already carry). Both ends are ids of the same plan block's Nodes: an
// edge to a node the window does not draw is drawn as a done count or a cut, not
// as a line to nowhere.
type WindowEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// WindowMore is one cut point: the window node a chain was cut after, and the
// number of nodes hidden beyond it. The count is the whole hidden run and not
// the first hop alone, so "+N more" states how much work expanding reveals.
type WindowMore struct {
	After string `json:"after"`
	Count int    `json:"count"`
}

// Window returns the window document for a set of plan status reads.
//
// depth is how many hops downstream of a chain head the window follows; the
// call with no depth, or one of zero or less, uses WindowDepth. It is a
// parameter so that a caller can state the cut rather than inherit it.
//
// The plans are taken as the read gave them, in the read's order, and a plan
// with no open task still gets a block: its whole work is then the "N done"
// count, which is a fact a screen draws (D3533). Nothing is dropped for being
// empty.
func Window(plans []StatePlan, depth ...int) WindowDoc {
	d := WindowDepth
	if len(depth) > 0 && depth[0] > 0 {
		d = depth[0]
	}
	doc := WindowDoc{Plans: make([]WindowPlan, 0, len(plans)), Warnings: []string{}}
	for _, p := range plans {
		doc.Plans = append(doc.Plans, windowOf(p, d))
	}
	return doc
}

// Expand returns one plan's window, paged: the finished tasks behind its "N
// done" node when node is empty, or the hidden run behind the cut at node
// otherwise. page is the token the previous page returned — empty for the first
// page — and size is how many nodes a page carries, WindowPageSize for a size
// of zero or less.
//
// The order is the artifact's own and never changes, so a page is a window onto
// a fixed list: the same token returns the same nodes however the caller
// arrived at it. The document's one plan block carries the page's nodes and the
// edges between them, and NextPage is set when there is more to read.
//
// The finished tasks are read from the full status document, because a
// collapsed one carries no closed node: the read that windows a plan is the
// read that asked for everything (StateOptions.All).
//
// A plan id this read does not carry is refused; a node that is no cut point
// answers an empty page rather than a refusal, because a renderer that has
// redrawn since it asked is a stale question and not a bad one.
func Expand(plans []StatePlan, planID, node, page string, size int) (WindowDoc, error) {
	if size <= 0 {
		size = WindowPageSize
	}
	offset, err := windowOffset(page)
	if err != nil {
		return WindowDoc{}, err
	}
	for _, p := range plans {
		if p.ID != planID {
			continue
		}
		ids := doneIDs(p)
		if node != "" {
			ids = newWindowView(p, WindowDepth).hidden(node)
		}
		return windowPage(p, ids, offset, size), nil
	}
	return WindowDoc{}, fmt.Errorf("no plan %q in this read", planID)
}

// WindowClosed is the window's own done rule (D3708): a task is closed when its
// latest run ended done or cancelled, whatever its merge mark. It is not
// StateNode.Closed, which keeps a merge-unknown task open so the plain read
// still asks about it; the window counts by the run's outcome, so a task whose
// pull request nobody could confirm is a figure in done_count rather than a node
// a screen has to ask about. Plain `plan status` is unchanged.
func WindowClosed(n StateNode) bool {
	return n.State == StateDone || n.State == StateCancelled
}

// windowDoneCount is how many of a plan's tasks the window counts closed: the
// nodes WindowClosed keeps, over every task the read carries (a window read is
// read with All, so closed tasks are in Nodes too).
func windowDoneCount(p StatePlan) int {
	n := 0
	for _, node := range p.Nodes {
		if WindowClosed(node) {
			n++
		}
	}
	return n
}

// windowOf computes one plan's window block.
func windowOf(p StatePlan, depth int) WindowPlan {
	v := newWindowView(p, depth)
	return WindowPlan{
		Plan: p.ID, Nodes: v.nodes(), Edges: v.edges(),
		DoneCount: windowDoneCount(p), More: v.more(),
	}
}

// FoldQuiet moves the plans dormant by D3709's rule out of plans and into the
// window's one quiet node. last is each plan's latest run time — zero for a plan
// with none — from the summaries and the recent entries the read laid over them.
//
// A plan is quiet when it has no running or ready task and its latest run is
// older than QuietWindow (or it has none). A quiet plan is not drawn; the node
// carries its id so a renderer can ask for it by id, and the returned slice is
// the read's own order. The node is nil — and so absent from the document —
// when the read folded no plan.
func FoldQuiet(plans []StatePlan, last map[string]time.Time, now time.Time) ([]StatePlan, *WindowQuiet) {
	kept := make([]StatePlan, 0, len(plans))
	var ids []string
	for _, p := range plans {
		if quietPlan(p, last[p.ID], now) {
			ids = append(ids, p.ID)
			continue
		}
		kept = append(kept, p)
	}
	if len(ids) == 0 {
		return plans, nil
	}
	return kept, &WindowQuiet{Count: len(ids), Plans: ids}
}

// quietPlan is D3709's rule for one plan: no running or ready task, and no run
// inside QuietWindow. A plan that has never run a task is dormant too — it holds
// no active work — so a zero last counts as older than the window.
func quietPlan(p StatePlan, last, now time.Time) bool {
	for _, n := range p.Nodes {
		if n.State == StateRunning || n.State == StateReady {
			return false
		}
	}
	return last.IsZero() || now.Sub(last) > QuietWindow
}

// nodes is the window's nodes, in the artifact's own order.
func (v windowView) nodes() []WindowNode {
	nodes := make([]WindowNode, 0, len(v.inW))
	for _, id := range v.g.order {
		if !v.inW[id] {
			continue
		}
		n := v.g.byID[id]
		nodes = append(nodes, WindowNode{ID: id, State: n.State, Title: n.Title})
	}
	return nodes
}

// edges is the dependencies between window nodes: an edge to a finished or a cut
// node is drawn as a done count or a cut, not as a line to nowhere.
func (v windowView) edges() []WindowEdge {
	edges := []WindowEdge{}
	for _, id := range v.g.order {
		if !v.inW[id] {
			continue
		}
		for _, need := range v.g.byID[id].Needs {
			if v.inW[need] {
				edges = append(edges, WindowEdge{From: id, To: need})
			}
		}
	}
	return edges
}

// more is one cut per chain that leaves the window, in the artifact's own order.
// It is the plan's own list, so an expand repeats it unchanged: paging never
// drops a "+N more" node.
//
// A cut sits only where a chain leaves the window, so the walk that counts the
// hidden run is made only where a direct successor is outside it — the cheap
// test that keeps the common node free.
func (v windowView) more() []WindowMore {
	more := []WindowMore{}
	for _, id := range v.g.order {
		if !v.inW[id] {
			continue
		}
		for _, s := range v.g.succ[id] {
			if !v.inW[s] {
				more = append(more, WindowMore{After: id, Count: len(v.hidden(id))})
				break
			}
		}
	}
	return more
}

// windowView is one plan's window, computed once: the open graph, each open
// node's distance from the nearest chain head, and which nodes are in the
// window. Window and Expand both build it, so a cut point and the page that
// expands it cannot disagree about where the window ends.
type windowView struct {
	g     openGraph
	dist  map[string]int
	inW   map[string]bool
	depth int
}

func newWindowView(p StatePlan, depth int) windowView {
	g := openGraphOf(p)
	dist := headDistances(g)
	inW := make(map[string]bool, len(g.order))
	for _, id := range g.order {
		if d, ok := dist[id]; ok && d <= depth {
			inW[id] = true
		}
	}
	return windowView{g: g, dist: dist, inW: inW, depth: depth}
}

// hidden is the run of nodes a cut after id reveals: every open node downstream
// of id that the window left out, in the artifact's own order. It is the whole
// run and not the first hop, so the "+N more" count and the pages an expansion
// returns describe the same nodes.
//
// The walk does not pass through a node the window kept: a chain that stays in
// the window up to some node is cut at that node and not here, so the run this
// answers with is the part of the graph that left the window along paths
// through id.
func (v windowView) hidden(id string) []string {
	var out []string
	seen := map[string]bool{}
	stack := append([]string(nil), v.g.succ[id]...)
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[s] || v.inW[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		stack = append(stack, v.g.succ[s]...)
	}
	sortByOrder(out, v.g.order)
	return out
}

// openGraph is a plan's open subgraph: the open tasks, and the dependencies
// between them. A dependency on a closed task is not an edge here — a closed
// task ends a chain rather than extending it — so a node whose dependencies are
// all closed is a chain head.
type openGraph struct {
	// order is the open node ids, in the artifact's own order.
	order []string
	byID  map[string]StateNode
	// succ maps a node to the open nodes that need it — the tasks it unblocks.
	succ  map[string][]string
	indeg map[string]int
}

func openGraphOf(p StatePlan) openGraph {
	g := openGraph{
		byID:  make(map[string]StateNode, len(p.Nodes)),
		succ:  map[string][]string{},
		indeg: map[string]int{},
	}
	for _, n := range p.Nodes {
		if WindowClosed(n) {
			continue
		}
		g.order = append(g.order, n.ID)
		g.byID[n.ID] = n
	}
	for _, id := range g.order {
		for _, need := range g.byID[id].Needs {
			if _, ok := g.byID[need]; !ok {
				continue
			}
			g.succ[need] = append(g.succ[need], id)
			g.indeg[id]++
		}
	}
	return g
}

// headDistances is each open node's distance from the nearest chain head, in
// hops downstream. A head — an open node no open node precedes — is at zero,
// and every other open node is one past the nearest node it needs. The walk is
// one breadth-first search from every head at once, so a node reached by two
// chains keeps the shorter distance, which is the one that puts it in the
// window.
func headDistances(g openGraph) map[string]int {
	dist := make(map[string]int, len(g.order))
	queue := make([]string, 0, len(g.order))
	for _, id := range g.order {
		if g.indeg[id] == 0 {
			dist[id] = 0
			queue = append(queue, id)
		}
	}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		for _, s := range g.succ[id] {
			if _, seen := dist[s]; seen {
				continue
			}
			dist[s] = dist[id] + 1
			queue = append(queue, s)
		}
	}
	return dist
}

// doneIDs is a plan's closed tasks, in the artifact's own order: the nodes the
// "N done" count stands for, by the window's own rule (WindowClosed, D3708), so
// the node a done page expands holds exactly what done_count counted.
func doneIDs(p StatePlan) []string {
	var out []string
	for _, n := range p.Nodes {
		if WindowClosed(n) {
			out = append(out, n.ID)
		}
	}
	return out
}

// windowPage is one page of ids as the document's single plan block: the page's
// nodes, the edges between them, and the token of the next page when there is
// one. DoneCount and More are the plan's own facts and are repeated unchanged,
// so a page moves neither the "N done" node nor a "+N more" one.
func windowPage(p StatePlan, ids []string, offset, size int) WindowDoc {
	byID := make(map[string]StateNode, len(p.Nodes))
	for _, n := range p.Nodes {
		byID[n.ID] = n
	}
	doc := WindowDoc{Warnings: []string{}, Plans: []WindowPlan{{
		Plan: p.ID, Nodes: []WindowNode{}, Edges: []WindowEdge{},
		More: newWindowView(p, WindowDepth).more(), DoneCount: windowDoneCount(p),
	}}}
	if offset < 0 || offset >= len(ids) {
		return doc
	}
	end := offset + size
	if end > len(ids) {
		end = len(ids)
	}
	page := ids[offset:end]
	onPage := make(map[string]bool, len(page))
	for _, id := range page {
		onPage[id] = true
		n := byID[id]
		doc.Plans[0].Nodes = append(doc.Plans[0].Nodes, WindowNode{ID: id, State: n.State, Title: n.Title})
	}
	for _, id := range page {
		for _, need := range byID[id].Needs {
			if onPage[need] {
				doc.Plans[0].Edges = append(doc.Plans[0].Edges, WindowEdge{From: id, To: need})
			}
		}
	}
	if end < len(ids) {
		doc.NextPage = strconv.Itoa(end)
	}
	return doc
}

// windowOffset reads a page token: an empty token is the first page, and a
// token that is not a non-negative whole number is refused. The token is opaque
// to a caller — it is the index the next page starts at — and a caller only
// ever echoes one back, so a token this read did not write is a refusal rather
// than a page nobody meant.
func windowOffset(page string) (int, error) {
	if page == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(page)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("page %q is not a page token", page)
	}
	return n, nil
}

// sortByOrder puts ids in the order the artifact lists them, so a page is the
// same page on every read and a cut's count is of a set rather than of a
// traversal's order.
func sortByOrder(ids []string, order []string) {
	if len(ids) < 2 {
		return
	}
	at := make(map[string]int, len(order))
	for i, id := range order {
		at[id] = i
	}
	sort.Slice(ids, func(i, j int) bool { return at[ids[i]] < at[ids[j]] })
}
