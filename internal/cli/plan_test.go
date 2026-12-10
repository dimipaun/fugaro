package cli

//fugaro:labels plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/estimate"
	"github.com/dimipaun/fugaro/internal/plan"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/tier"
)

// planGraphFixture writes a plan and its graph artifact into a directory of the
// test's own and returns the plan's path. The artifact is a real one, in the
// shape the planner writes: the path is derived from the plan, so the test
// exercises the naming rule rather than passing a path the command could not
// have found for itself.
func planGraphFixture(t *testing.T, graph string) (dir, planPath string) {
	t.Helper()
	dir = t.TempDir()
	planPath = filepath.Join(dir, "plan.md")
	if err := os.WriteFile(planPath, []byte("# a plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan.ArtifactPath(planPath), []byte(graph), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, planPath
}

const planGraphDoc = `{
  "schema_version": 2,
  "plan": "docs/desktop-console-v2/implementation-plan.md",
  "nodes": [
    {"id": "V2.2.1", "title": "the graph document and the read that prints it",
     "run": "console-graph-1", "version": "0.9.0",
     "footprint": {"prediction": true, "paths": ["internal/plan/**", "internal/cli/plan.go"]}},
    {"id": "V2.2.2", "title": "the footprint", "run": null, "version": "0.9.0",
     "footprint": {"prediction": true, "paths": []}}
  ],
  "edges": [
    {"task": "V2.2.2", "needs": "V2.2.1", "reason": "the footprint is a field of the document V2.2.1 defines"}
  ]
}`

// TestPlanGraphPrintsTheArtifact: `fugaro plan graph --json` is the read the
// console spawns, and its schema is pinned key by key -- every key of the
// document, of a node, of an edge and of a footprint, so a field added to any
// of them fails a named test rather than reaching a screen.
func TestPlanGraphPrintsTheArtifact(t *testing.T) {
	_, planPath := planGraphFixture(t, planGraphDoc)
	out, _, err := execute(t, "plan", "graph", "--plan", planPath, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc plan.Document
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// planGraphDoc is a v2 document, and the read carries the version it read
	// rather than the newest this build writes: a graph written before the
	// current schema stays the document it is.
	if doc.SchemaVersion != 2 || len(doc.Nodes) != 2 || len(doc.Edges) != 1 {
		t.Fatalf("read back %+v, want the fixture's schema version, two nodes and one edge", doc)
	}

	var top map[string]any
	if err := json.Unmarshal([]byte(out), &top); err != nil {
		t.Fatal(err)
	}
	if k := keysOf(t, top); !reflect.DeepEqual(k, goldenKeys(t, "plan_graph_keys.golden")) {
		t.Errorf("plan graph --json top-level keys = %v", k)
	}
	nodes, _ := top["nodes"].([]any)
	if len(nodes) != 2 {
		t.Fatalf("nodes = %v, want two", nodes)
	}
	node, _ := nodes[0].(map[string]any)
	if k := keysOf(t, node); !reflect.DeepEqual(k, goldenKeys(t, "plan_graph_node_keys.golden")) {
		t.Errorf("plan graph --json nodes[] keys = %v", k)
	}
	footprint, _ := node["footprint"].(map[string]any)
	if k := keysOf(t, footprint); !reflect.DeepEqual(k, goldenKeys(t, "plan_graph_footprint_keys.golden")) {
		t.Errorf("plan graph --json nodes[].footprint keys = %v", k)
	}
	if footprint["prediction"] != true {
		t.Errorf("footprint = %v, want the prediction label (D28)", footprint)
	}
	edges, _ := top["edges"].([]any)
	edge, _ := edges[0].(map[string]any)
	if k := keysOf(t, edge); !reflect.DeepEqual(k, goldenKeys(t, "plan_graph_edge_keys.golden")) {
		t.Errorf("plan graph --json edges[] keys = %v", k)
	}
	criticalPath, _ := top["critical_path"].(map[string]any)
	if k := keysOf(t, criticalPath); !reflect.DeepEqual(k, goldenKeys(t, "plan_graph_critical_path_keys.golden")) {
		t.Errorf("plan graph --json critical_path keys = %v", k)
	}

	// The three statements a renderer has to keep apart, spelled out in the
	// document: a node with no run (null), a node with a run, and a footprint
	// that predicts nothing (an empty array, never a null).
	second, _ := nodes[1].(map[string]any)
	if second["run"] != nil {
		t.Errorf("V2.2.2's run = %v, want null", second["run"])
	}
	if p, _ := second["footprint"].(map[string]any); p["paths"] == nil {
		t.Errorf("an empty footprint came out as a null: %v", second["footprint"])
	}
	if !strings.Contains(out, `"paths": []`) {
		t.Errorf("the document does not carry an empty paths array:\n%s", out)
	}

	// The human form names the plan, the tasks and the dependencies, and it
	// labels the footprint a prediction rather than printing bare globs.
	text, _, err := execute(t, "plan", "graph", "--plan", planPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"V2.2.1", "V2.2.2", "the footprint", "predicted:", "console-graph-1"} {
		if !strings.Contains(text, want) {
			t.Errorf("text graph does not carry %q:\n%s", want, text)
		}
	}
}

// planDecoupledDoc is a schema-3 graph the decoupling pass ran on: two large
// sides that no longer wait for each other, a small contract between them with
// a stub it leaves behind, and the integration task that re-joins them. It is
// the shape CD3 computes a gain from, written here as the command's own
// document so the CLI tests exercise what the command prints.
const planDecoupledDoc = `{
  "schema_version": 3,
  "plan": "docs/plans/decoupled.md",
  "nodes": [
    {"id": "A", "title": "one side", "size": 5, "footprint": {"prediction": true, "paths": ["internal/a/**"]}},
    {"id": "B", "title": "the other side", "size": 5, "footprint": {"prediction": true, "paths": ["internal/b/**"]}},
    {"id": "C1", "title": "the contract", "kind": "contract", "size": 0.5,
     "stubs": ["internal/contract/stub.go"],
     "footprint": {"prediction": true, "paths": ["internal/contract/types.go", "internal/contract/stub.go"]}},
    {"id": "I1", "title": "the integration", "kind": "integration",
     "footprint": {"prediction": true, "paths": ["internal/contract/stub.go"]}}
  ],
  "edges": [
    {"task": "B", "needs": "C1", "reason": "B is built against the contract"},
    {"task": "I1", "needs": "A", "reason": "the integration runs both sides"},
    {"task": "I1", "needs": "B", "reason": "the integration runs both sides"}
  ],
  "decoupling": [
    {"contract": "C1", "was": {"task": "B", "needs": "A"}, "integration": "I1", "reason": "B needed A's interface only"}
  ]
}`

// decoupledCheckout writes the decoupled fixture into a checkout of the test's
// own, with the contract's stub on disk, and returns the plan's path. The stub
// is what the read resolves against the checkout the artifact stands in, so the
// fixture only reads in a tree that has one.
func decoupledCheckout(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	planPath := filepath.Join(dir, "plan.md")
	if err := os.WriteFile(planPath, []byte("# a plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plan.ArtifactPath(planPath), []byte(planDecoupledDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "internal", "contract", "stub.go")
	if err := os.MkdirAll(filepath.Dir(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stub, []byte("package contract\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	return planPath
}

// TestPlanGraphPrintsDecouplingBlock: the terminal form carries what the pass
// did, not only the nodes it left behind -- every edge it broke with the
// contract and the integration task that cover it, what the break bought
// measured before and after, and the contract stubs still in the checkout. The
// figures are the read's, so the words a planner reads are the same ones the
// --json document carries.
func TestPlanGraphPrintsDecouplingBlock(t *testing.T) {
	planPath := decoupledCheckout(t)
	text, _, err := execute(t, "plan", "graph", "--plan", planPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"DECOUPLING",
		"B needed A's interface only",
		"gain: 1 broken, 0 kept, 2 added; before 2 tasks, weight 10; after 3 tasks, weight 6.5; improves",
		"stubs remaining: C1: internal/contract/stub.go",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the text graph does not carry %q:\n%s", want, text)
		}
	}
	// The broken edge is named as it stood -- task, needed task -- and the two
	// nodes that cover it are named beside it, so a reader can find them in the
	// table above.
	row := ""
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, "B needed A's interface only") {
			row = l
		}
	}
	for _, want := range []string{"B", "A", "C1", "I1"} {
		if !strings.Contains(row, want) {
			t.Errorf("the broken edge's row is %q, want it to name %s", row, want)
		}
	}
}

// TestPlanGraphJSONCarriesGain: the read's --json document is the console's
// input, so the pass's record and the gain CD3 computes travel in it -- the
// broken edges, the before and after measures, the added task count and which
// of a contract's stubs are still in the tree.
func TestPlanGraphJSONCarriesGain(t *testing.T) {
	planPath := decoupledCheckout(t)
	out, _, err := execute(t, "plan", "graph", "--plan", planPath, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var g plan.Graph
	if err := json.Unmarshal([]byte(out), &g); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(g.Decoupling) != 1 || g.Decoupling[0].Was != (plan.BrokenEdge{Task: "B", Needs: "A"}) {
		t.Errorf("decoupling = %+v, want the one recorded break B needs A", g.Decoupling)
	}
	if g.Gain == nil {
		t.Fatalf("the document carries no gain:\n%s", out)
	}
	gain := *g.Gain
	want := plan.Gain{
		Broken:     1,
		Kept:       0,
		AddedTasks: 2,
		Before:     plan.PathMeasure{Tasks: 2, Weight: 10},
		After:      plan.PathMeasure{Tasks: 3, Weight: 6.5},
		Improves:   true,
	}
	if gain != want {
		t.Errorf("gain = %+v, want %+v", gain, want)
	}
	var contract *plan.NodeState
	for i, n := range g.Nodes {
		if n.ID == "C1" {
			contract = &g.Nodes[i]
		}
	}
	if contract == nil {
		t.Fatalf("the document carries no C1 node:\n%s", out)
	}
	if strings.Join(contract.StubsPresent, " ") != "internal/contract/stub.go" {
		t.Errorf("C1's stubs_present = %v, want the stub that is still in the checkout", contract.StubsPresent)
	}
}

// TestPlanGraphV2OutputIsUnchanged: the block is a schema-3 answer, so a v2
// artifact prints the document it always did -- byte for byte, because a
// console that reads a v2 graph must not see a key or a line it never had.
func TestPlanGraphV2OutputIsUnchanged(t *testing.T) {
	_, planPath := planGraphFixture(t, planGraphDoc)
	text, _, err := execute(t, "plan", "graph", "--plan", planPath)
	if err != nil {
		t.Fatal(err)
	}
	const want = `plan docs/desktop-console-v2/implementation-plan.md (schema version 2, 2 levels)
ID      TITLE                                           LEVEL  STATE    VERSION  RUN              NEEDS   FOOTPRINT
V2.2.1  the graph document and the read that prints it  0      ready    0.9.0    console-graph-1  -       predicted: internal/plan/** internal/cli/plan.go
V2.2.2  the footprint                                   1      blocked  0.9.0    -                V2.2.1  predicted: none
critical path (2 tasks): V2.2.1 -> V2.2.2
bottleneck: V2.2.1
`
	if text != want {
		t.Errorf("a v2 graph prints\n%s\nwant\n%s", text, want)
	}
}

// TestPlanGraphPrintsTheStream: the read carries the artifact's stream through
// to the document it prints, which is what a console draws the release columns
// from (GV1.3, GD7) -- and a v1 artifact, which carries no such field, prints
// no stream key at all rather than an empty one.
func TestPlanGraphPrintsTheStream(t *testing.T) {
	const streamed = `{
	  "schema_version": 2,
	  "plan": "docs/desktop-console-v2/implementation-plan.md",
	  "stream": "console",
	  "nodes": [
	    {"id": "a", "title": "one", "run": null, "version": "0.11",
	     "footprint": {"prediction": true, "paths": []}}
	  ],
	  "edges": []
	}`
	_, planPath := planGraphFixture(t, streamed)
	out, _, err := execute(t, "plan", "graph", "--plan", planPath, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var g plan.Graph
	if err := json.Unmarshal([]byte(out), &g); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if g.Stream == nil || *g.Stream != "console" {
		t.Errorf("stream = %v, want the artifact's console", g.Stream)
	}

	_, v1Path := planGraphFixture(t, `{"schema_version": 1, "plan": "p.md", "nodes": [], "edges": []}`)
	out, _, err = execute(t, "plan", "graph", "--plan", v1Path, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "stream") {
		t.Errorf("a v1 artifact's document carries a stream key:\n%s", out)
	}
}

// TestPlanGraphRefusesWhatItCannotRender: the three refusals the design names,
// through the command rather than through the package -- a malformed artifact,
// one from a future schema version, and a cycle, which is a refusal and not a
// render.
func TestPlanGraphRefusesWhatItCannotRender(t *testing.T) {
	for _, tc := range []struct {
		name  string
		graph string
		want  string
	}{
		{"malformed", `{"schema_version": 1, "plan": "p.md", "nodes": [`, "not JSON"},
		{"a future schema version", `{"schema_version": 9, "plan": "p.md", "nodes": [], "edges": []}`,
			"schema version 9 and this build reads version 3"},
		{"a cycle", `{"schema_version": 1, "plan": "p.md", "nodes": [
			{"id": "a", "title": "one", "footprint": {"prediction": true, "paths": []}},
			{"id": "b", "title": "two", "footprint": {"prediction": true, "paths": []}}],
			"edges": [
				{"task": "a", "needs": "b", "reason": "a waits for b"},
				{"task": "b", "needs": "a", "reason": "and b waits for a"}]}`,
			"a -> b -> a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, planPath := planGraphFixture(t, tc.graph)
			out, _, err := execute(t, "plan", "graph", "--plan", planPath, "--json")
			if err == nil {
				t.Fatalf("plan graph rendered %s:\n%s", tc.name, out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal = %q, want it to say %q", err, tc.want)
			}
			if strings.Contains(out, `"nodes"`) {
				t.Errorf("a refused graph still printed a document:\n%s", out)
			}
		})
	}
}

// TestPlanGraphFindsTheArtifactBesideThePlan: the artifact's name is derived
// from the plan's, and with no --plan the checkout's docs/plans is searched --
// one artifact is read, none is a refusal that says what to pass, and more
// than one is a refusal that lists them rather than picking.
func TestPlanGraphFindsTheArtifactBesideThePlan(t *testing.T) {
	dir, _ := planGraphFixture(t, planGraphDoc)
	if got := plan.ArtifactPath(filepath.Join(dir, "plan.md")); got != filepath.Join(dir, "plan.graph.json") {
		t.Fatalf("the fixture's artifact is at %q", got)
	}

	// A checkout-shaped directory with one plan and its graph.
	root := t.TempDir()
	plans := filepath.Join(root, "docs", "plans")
	if err := os.MkdirAll(plans, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plans, "the-plan.graph.json"), []byte(planGraphDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	out, _, err := execute(t, "plan", "graph", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "V2.2.1") {
		t.Errorf("the discovered artifact did not read:\n%s", out)
	}

	// Two artifacts: a refusal naming both, never a pick.
	if err := os.WriteFile(filepath.Join(plans, "another.graph.json"), []byte(planGraphDoc), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = execute(t, "plan", "graph", "--json")
	if err == nil || !strings.Contains(err.Error(), "another.graph.json") {
		t.Fatalf("two artifacts gave %v, want a refusal listing them", err)
	}

	// None: a refusal that says what to pass.
	if err := os.RemoveAll(plans); err != nil {
		t.Fatal(err)
	}
	_, _, err = execute(t, "plan", "graph", "--json")
	if err == nil || !strings.Contains(err.Error(), "--plan") {
		t.Fatalf("no artifact gave %v, want a refusal naming --plan", err)
	}
}

// TestPlanGraphIsALocalRead: the command takes no cloud flags, which is what
// makes it safe to spawn without a project selected -- and it is the fact
// the console's JSON contract states about it in its flag inventory.
func TestPlanGraphIsALocalRead(t *testing.T) {
	cmd := newPlanGraphCmd()
	for _, flag := range []string{"project", "config", "gcp-project", "region"} {
		if cmd.Flags().Lookup(flag) != nil {
			t.Errorf("plan graph takes --%s; it is a local read and needs no installation", flag)
		}
	}
	if cmd.Flags().Lookup("json") == nil || cmd.Flags().Lookup("plan") == nil {
		t.Errorf("plan graph's flags are %s, want --plan and --json", cmd.Flags().FlagUsages())
	}
}

// TestPlanGraphTextIsTerminalSafe: the artifact is checkout text anyone with
// push access writes, so the human form escapes what would drive a terminal
// and keeps a tab from opening a column of its own in the table.
func TestPlanGraphTextIsTerminalSafe(t *testing.T) {
	graph := `{"schema_version": 1, "plan": "p.md", "nodes": [
		{"id": "a", "title": "evil\u001b]52;c;aGk=\u0007\ttitle", "footprint": {"prediction": true, "paths": []}}],
		"edges": []}`
	_, planPath := planGraphFixture(t, graph)
	text, _, err := execute(t, "plan", "graph", "--plan", planPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(text, "\x1b\x07") {
		t.Errorf("text graph carries a raw control character:\n%q", text)
	}
	for _, l := range strings.Split(text, "\n") {
		if strings.Contains(l, "evil") && strings.Contains(l, "\t") {
			t.Errorf("a title's tab reached the table: %q", l)
		}
	}
}

// planDiamondDoc is the fixture the readiness tests read: two arms off one base,
// joined at the end. It is the same shape as internal/plan's testdata fixture,
// written here as the command's own document so the CLI tests exercise the read
// rather than the package.
const planDiamondDoc = `{
  "schema_version": 2,
  "plan": "docs/plans/diamond.md",
  "nodes": [
    {"id": "a", "title": "the base", "run": null, "version": "0.9.0",
     "footprint": {"prediction": true, "paths": ["internal/plan/**"]}},
    {"id": "b", "title": "the left arm", "run": null, "version": "0.9.0",
     "footprint": {"prediction": true, "paths": []}},
    {"id": "c", "title": "the right arm", "run": null, "version": null,
     "footprint": {"prediction": true, "paths": []}},
    {"id": "d", "title": "the join", "run": null, "version": null,
     "footprint": {"prediction": true, "paths": []}}
  ],
  "edges": [
    {"task": "b", "needs": "a", "reason": "b builds on a"},
    {"task": "c", "needs": "a", "reason": "c builds on a"},
    {"task": "d", "needs": "b", "reason": "d needs the left arm"},
    {"task": "d", "needs": "c", "reason": "d needs the right arm"}
  ]
}`

// TestPlanGraphPrintsReadiness: the read computes readiness where the graph is
// read (design F7) and prints it in the same document -- a task is ready when
// every task it needs is done, and the done set is what the caller says it is
// (--done), because "this run finished" is not the same claim as "this task is
// done". Levels and the critical path are the same read's answers (D26).
func TestPlanGraphPrintsReadiness(t *testing.T) {
	_, planPath := planGraphFixture(t, planDiamondDoc)
	out, _, err := execute(t, "plan", "graph", "--plan", planPath, "--json", "--done", "a")
	if err != nil {
		t.Fatal(err)
	}
	var g plan.Graph
	if err := json.Unmarshal([]byte(out), &g); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	states := map[string]string{}
	for _, n := range g.Nodes {
		switch {
		case n.Done:
			states[n.ID] = "done"
		case n.Ready:
			states[n.ID] = "ready"
		case n.Blocked:
			states[n.ID] = "blocked"
		default:
			states[n.ID] = "none"
		}
	}
	want := map[string]string{"a": "done", "b": "ready", "c": "ready", "d": "blocked"}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("with --done a the states are %v, want %v", states, want)
	}
	if g.Levels != 3 || g.CriticalPath.Length != 3 || strings.Join(g.CriticalPath.Tasks, " ") != "a b d" {
		t.Errorf("levels = %d, critical path = %+v, want 3 levels and the path a b d", g.Levels, g.CriticalPath)
	}
	if g.Bottleneck == nil || *g.Bottleneck != "a" {
		t.Errorf("bottleneck = %v, want a", g.Bottleneck)
	}

	// With no --done, nothing is done: the base is ready and the rest blocked.
	out, _, err = execute(t, "plan", "graph", "--plan", planPath, "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &g); err != nil {
		t.Fatal(err)
	}
	states = map[string]string{}
	for _, n := range g.Nodes {
		switch {
		case n.Done:
			states[n.ID] = "done"
		case n.Ready:
			states[n.ID] = "ready"
		case n.Blocked:
			states[n.ID] = "blocked"
		default:
			states[n.ID] = "none"
		}
	}
	if !reflect.DeepEqual(states, map[string]string{"a": "ready", "b": "blocked", "c": "blocked", "d": "blocked"}) {
		t.Errorf("with no --done the states are %v, want only a ready", states)
	}

	// The human form names the same answers, so the terminal shows what the
	// document carries.
	text, _, err := execute(t, "plan", "graph", "--plan", planPath, "--done", "a,b")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"LEVEL", "STATE", "ready", "blocked", "done", "critical path", "a -> b -> d", "bottleneck: a"} {
		if !strings.Contains(text, want) {
			t.Errorf("the text graph does not carry %q:\n%s", want, text)
		}
	}
}

// TestPlanGraphRefusesADoneSetItCannotPlace: a --done id that is not a task of
// the graph is refused rather than ignored -- an ignored one reads exactly like
// a task nobody has done, which is a wrong answer to the question the flag is
// asked.
func TestPlanGraphRefusesADoneSetItCannotPlace(t *testing.T) {
	_, planPath := planGraphFixture(t, planDiamondDoc)
	for _, tc := range []struct {
		name string
		done []string
		want string
	}{
		{"a task that is not there", []string{"ghost"}, `"ghost"`},
		{"an empty id", []string{"a,"}, "empty task id"},
		// `--done ""` is pflag's empty list rather than a done set, and the
		// contract (§6.9) promises an empty id is refused: it must not be read
		// as "no tasks are done".
		{"an empty flag", []string{""}, "names no task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"plan", "graph", "--plan", planPath, "--json"}, "--done", strings.Join(tc.done, ","))
			out, _, err := execute(t, args...)
			if err == nil {
				t.Fatalf("plan graph accepted %s:\n%s", tc.name, out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal = %q, want it to say %q", err, tc.want)
			}
		})
	}
}

// planTieredDoc is the fixture the estimate tests read: three tasks in a chain,
// each a size the planner wrote itself, two of them carrying the tier a run is
// launched under and the third leaving it out -- the three bases a task's figure
// can come from (D2711, D2722), with the sizes deliberately unlike the tiers so
// a figure drawn from a size rather than a tier fails the pinned line.
const planTieredDoc = `{
  "schema_version": 3,
  "plan": "docs/plans/tiered.md",
  "nodes": [
    {"id": "A", "title": "the base", "tier": "small", "size": 2, "run": null, "version": "0.12",
     "footprint": {"prediction": true, "paths": ["internal/a/**"]}},
    {"id": "B", "title": "the middle", "tier": "medium", "size": 3, "run": null, "version": "0.12",
     "footprint": {"prediction": true, "paths": ["internal/b/**"]}},
    {"id": "C", "title": "the end", "size": 1, "run": null, "version": "0.13",
     "footprint": {"prediction": true, "paths": ["internal/c/**"]}}
  ],
  "edges": [
    {"task": "B", "needs": "A", "reason": "B reads what A writes"},
    {"task": "C", "needs": "B", "reason": "C reads what B writes"}
  ]
}`

// TestPlanGraphMakesNoNetworkCall: the read answers when there is no
// installation, no project and no credential at all -- the machine every
// repository starts on, and the one the console spawns the read from with
// nothing selected -- and it spawns nothing that could reach the network
// (D2714 as amended). Mutation caught: opening the runs bucket here to read the
// history rather than reading the cache this machine already has.
func TestPlanGraphMakesNoNetworkCall(t *testing.T) {
	isolateProjects(t, t.TempDir())
	gh := testutil.FakeCommand(t, "gh", "exit 1\n")
	gcloud := testutil.FakeCommand(t, "gcloud", "exit 1\n")
	_, planPath := planGraphFixture(t, planTieredDoc)

	text, _, err := execute(t, "plan", "graph", "--plan", planPath)
	if err != nil {
		t.Fatalf("a checkout with no installation: %v", err)
	}
	want := "ready in 105–420 min, no history yet for 3 tasks (3 tasks; seeds for 2, assumed for 1; from the seeds: no history is cached on this machine yet)"
	if !strings.Contains(text, want) {
		t.Errorf("the estimate line is not %q:\n%s", want, text)
	}
	for name, calls := range map[string]string{"gh": gh, "gcloud": gcloud} {
		if _, err := os.Stat(calls); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s ran during a local read: %v", name, err)
		}
	}
}

// TestPlanGraphUsesCacheThenSeeds: the offline read answers from the history
// table the network-side read cached, and from the seeds where the cache holds
// none -- a machine that has cached nothing, and a tier no run of it has paid
// for, are the same answer with a different sentence (D2714 as amended), and
// --done recalibrates what is left (D2722). Mutation caught: reading the cache
// and ignoring it, or estimating a done task's minutes as if it were still
// ahead of the plan.
func TestPlanGraphUsesCacheThenSeeds(t *testing.T) {
	isolateProjects(t, t.TempDir())
	_, planPath := planGraphFixture(t, planTieredDoc)
	stamp := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	text, _, err := execute(t, "plan", "graph", "--plan", planPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ready in 105–420 min, no history yet for 3 tasks (3 tasks; seeds for 2, assumed for 1; from the seeds: no history is cached on this machine yet)"; !strings.Contains(text, want) {
		t.Errorf("with no cache the line is not %q:\n%s", want, text)
	}

	// The table `plan status` writes, written here through the same path that
	// command uses: five runs of the small tier have paid for a task at it.
	path, err := estimate.CachePath(os.Getenv, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	var records []runstore.Record
	for i := range estimate.MinRuns {
		records = append(records, runstore.Record{
			Version: 1, RunID: fmt.Sprintf("20261116-09000%d-aaaa", i), Repo: "acme/app",
			Status: runstore.StatusSucceeded, StartedAt: start, FinishedAt: &end,
			Tier: &runstore.TierRecord{Tier: tier.Small}, Rigor: &runstore.RigorRecord{Level: rigor.Pro},
			Cost: &runstore.Cost{TotalUSD: 2},
		})
	}
	if err := estimate.Build(records, stamp).WriteCache(path); err != nil {
		t.Fatal(err)
	}

	text, _, err = execute(t, "plan", "graph", "--plan", planPath)
	if err != nil {
		t.Fatal(err)
	}
	want := "ready in 120–390 min, no history yet for 2 tasks (3 tasks; history for 1, seeds for 1, assumed for 1; from the cached history of 2026-11-17 09:00 UTC)"
	if !strings.Contains(text, want) {
		t.Errorf("with a cache the line is not %q:\n%s", want, text)
	}

	text, _, err = execute(t, "plan", "graph", "--plan", planPath, "--done", "A")
	if err != nil {
		t.Fatal(err)
	}
	want = "ready in 90–360 min, no history yet for 3 tasks (3 tasks; history for 1, seeds for 1, assumed for 1; from the cached history of 2026-11-17 09:00 UTC)"
	if !strings.Contains(text, want) {
		t.Errorf("with A done the line is not %q:\n%s", want, text)
	}
}
