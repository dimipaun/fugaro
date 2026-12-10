package cli

//fugaro:labels plan

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/dimipaun/fugaro/internal/plan"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// The window tests (GW2b) read the real command: the window document and a
// paged expand are the CLI's own output, validated against
// schemas/plan-window.schema.json, which is the contract the console's decoder
// is written against (C-WINDOW). What they pin is the surface a screen calls:
// which plan the walk hands the window, that a done task's pull request is
// never asked about, that a page is a page of a fixed list, and that the read
// without --window is exactly the read it was.

// statusWindowGraph is a plan of five open tasks in a chain and two closed
// ones: the window draws the chain's head and three hops, cuts the rest, and
// counts the closed work. It is schema 2, so the read computes no estimate and
// the document carries no clock (S3).
const statusWindowGraph = `{
  "schema_version": 2,
  "plan": "a window plan",
  "nodes": [
    {"id": "a1", "title": "first task", "footprint": {"prediction": true, "paths": []}},
    {"id": "a2", "title": "second task", "footprint": {"prediction": true, "paths": []}},
    {"id": "a3", "title": "third task", "footprint": {"prediction": true, "paths": []}},
    {"id": "a4", "title": "fourth task", "footprint": {"prediction": true, "paths": []}},
    {"id": "a5", "title": "fifth task", "footprint": {"prediction": true, "paths": []}},
    {"id": "d1", "title": "done one", "footprint": {"prediction": true, "paths": []}},
    {"id": "d2", "title": "done two", "footprint": {"prediction": true, "paths": []}}
  ],
  "edges": [
    {"task": "a2", "needs": "a1", "reason": "in order"},
    {"task": "a3", "needs": "a2", "reason": "in order"},
    {"task": "a4", "needs": "a3", "reason": "in order"},
    {"task": "a5", "needs": "a4", "reason": "in order"}
  ]
}`

// statusWindowChain is a chain of n open tasks behind the closed tasks d1, d2
// and d3: long enough that the window's one cut hides more than a page, which
// is what a paged expand is read over.
func statusWindowChain(n int) string {
	nodes := make([]string, 0, n+3)
	edges := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		nodes = append(nodes, fmt.Sprintf(`{"id": "a%d", "title": "open %d", "footprint": {"prediction": true, "paths": []}}`, i, i))
		if i > 1 {
			edges = append(edges, fmt.Sprintf(`{"task": "a%d", "needs": "a%d", "reason": "in order"}`, i, i-1))
		}
	}
	for _, id := range []string{"d1", "d2", "d3"} {
		nodes = append(nodes, fmt.Sprintf(`{"id": %q, "title": "closed %s", "footprint": {"prediction": true, "paths": []}}`, id, id))
	}
	return fmt.Sprintf(`{"schema_version": 2, "plan": "a window plan", "nodes": [%s], "edges": [%s]}`,
		strings.Join(nodes, ","), strings.Join(edges, ","))
}

// windowSeed closes d1 and d2 with a merged pull request each and d3 with a
// cancelled run, so the plan's closed work is three and its chain is untouched.
func windowSeed(t *testing.T, f *cloudFixture) {
	t.Helper()
	today := runDay()
	for i, id := range []string{"d1", "d2"} {
		seedPlanRun(t, f, fmt.Sprintf("%s-09000%d-aaaa", today, i), "plan/"+id, &runstore.Record{
			Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
			PR: &runstore.PRRef{Number: 11 + i, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", 11+i)},
		})
	}
	seedPlanRun(t, f, today+"-100000-bbbb", "plan/d3", &runstore.Record{Status: runstore.StatusCancelled})
}

// planWindowJSON runs the window read and answers the document it printed and
// the bytes it printed: the schema is validated against the bytes, because a
// document that only survives a round trip through a Go type is not the wire.
func planWindowJSON(t *testing.T, args ...string) (plan.WindowDoc, string) {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"plan", "status", "--json"}, args...)...)
	if err != nil {
		t.Fatalf("plan status %v: %v (%s)", args, err, errOut)
	}
	var got plan.WindowDoc
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return got, out
}

// windowSchema compiles schemas/plan-window.schema.json, the contract both
// sides validate against. It is called before a rig chdirs into its own
// checkout: the schema is this repository's, and a fixture holds no copy of it.
func windowSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	return compileStreamSchema(t, "plan-window.schema.json")
}

// validateWindow holds one window document's own bytes to the schema above.
func validateWindow(t *testing.T, sch *jsonschema.Schema, out string) {
	t.Helper()
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(out))
	if err != nil {
		t.Fatalf("the read's output is not JSON: %v:\n%s", err, out)
	}
	if err := sch.Validate(inst); err != nil {
		t.Errorf("the read's output does not match schemas/plan-window.schema.json: %v\n%s", err, out)
	}
}

// TestPlanStatusWindow: --window prints the plan window -- every open task
// within three hops of a chain head, the edges between them, one count of the
// closed work and one cut where a chain runs past the edge -- and it is the
// document schemas/plan-window.schema.json describes, on the wire. Mutation
// caught: drawing the closed work as nodes, counting a cut's first hop instead
// of the run it hides, and a document whose keys are not the contract's.
func TestPlanStatusWindow(t *testing.T) {
	sch := windowSchema(t)
	mergedGH(t)
	f := planStatusRig(t, statusWindowGraph)
	windowSeed(t, f)

	got, out := planWindowJSON(t, "--window")
	validateWindow(t, sch, out)
	if len(got.Plans) != 1 {
		t.Fatalf("plans = %+v, want one", got.Plans)
	}
	p := got.Plans[0]
	if p.Plan != "plan" {
		t.Errorf("plan = %q, want the id the walk gave the artifact", p.Plan)
	}
	var ids []string
	for _, n := range p.Nodes {
		ids = append(ids, n.ID)
	}
	if want := "a1 a2 a3 a4"; strings.Join(ids, " ") != want {
		t.Errorf("nodes = %v, want %q: three hops past the chain head and no closed task", ids, want)
	}
	wantEdges := []plan.WindowEdge{{From: "a2", To: "a1"}, {From: "a3", To: "a2"}, {From: "a4", To: "a3"}}
	if len(p.Edges) != len(wantEdges) {
		t.Fatalf("edges = %+v, want %+v", p.Edges, wantEdges)
	}
	for i, e := range p.Edges {
		if e != wantEdges[i] {
			t.Errorf("edge %d = %+v, want %+v", i, e, wantEdges[i])
		}
	}
	if p.DoneCount != 2 {
		t.Errorf("done_count = %d, want the plan's two merged tasks", p.DoneCount)
	}
	if len(p.More) != 1 || p.More[0].After != "a4" || p.More[0].Count != 1 {
		t.Errorf("more = %+v, want one cut after a4 hiding a5", p.More)
	}
	if got.NextPage != "" {
		t.Errorf("next_page = %q, want none: a --window read is never paged", got.NextPage)
	}
	if len(got.Warnings) != 0 {
		t.Errorf("warnings = %q, want none", got.Warnings)
	}
	// A --window read carries no next_page key at all, and not a null: a screen
	// tells "the read is paged" from "this is the last page" by its presence.
	if strings.Contains(out, "next_page") {
		t.Errorf("the window document carries next_page:\n%s", out)
	}

	// The same picture for a person, without the JSON.
	human, _, err := execute(t, "plan", "status", "--window")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"plan\n", "  a4", "+1 more after a4", "  2 done"} {
		if !strings.Contains(human, want) {
			t.Errorf("the human window read does not carry %q:\n%s", want, human)
		}
	}
}

// TestPlanStatusWindowSchemaRefusesWhatItDoesNotDescribe holds the schema to
// refusing the shapes the window does not have, so that validating the read
// above is a check and not a formality: a state outside the six words, a cut
// that hides nothing and a node with no title are all documents a renderer must
// not be handed.
func TestPlanStatusWindowSchemaRefusesWhatItDoesNotDescribe(t *testing.T) {
	sch := windowSchema(t)
	for _, bad := range []string{
		`{"plans":[{"plan":"p","nodes":[{"id":"a","state":"finished","title":"t"}],"edges":[],"done_count":0,"more":[]}],"warnings":[]}`,
		`{"plans":[{"plan":"p","nodes":[],"edges":[],"done_count":0,"more":[{"after":"a","count":0}]}],"warnings":[]}`,
		`{"plans":[{"plan":"p","nodes":[{"id":"a","state":"ready"}],"edges":[],"done_count":0,"more":[]}],"warnings":[]}`,
		`{"plans":[{"plan":"p","nodes":[],"edges":[{"from":"a"}],"done_count":0,"more":[]}],"warnings":[]}`,
		`{"plans":[]}`,
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(bad))
		if err != nil {
			t.Fatalf("%s is not JSON: %v", bad, err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("the schema accepted %s, a window the contract does not describe", bad)
		}
	}
}

// TestPlanStatusWindowQueries: the window read makes one index query per plan
// and one per distinct pull request of a task the window draws, at any history
// size -- the same cost the plain read pays for its per-plan pass, and nothing
// that grows with the plan or with what is already done (D3535, the plan's own
// row for GW2b). Mutation caught: the second pass made for every pull request
// the plans' runs carry, which asks about the done work too.
func TestPlanStatusWindowQueries(t *testing.T) {
	for _, tasks := range []int{10, 1000} {
		t.Run(fmt.Sprintf("%d tasks", tasks), func(t *testing.T) {
			// gh answers MERGED for pull request 101 and OPEN for the rest, so
			// the plan has one done task and three that are still going.
			testutil.FakeCommand(t, "gh", "case \"$*\" in *\" view 101 \"*) echo MERGED;; *) echo OPEN;; esac\n")
			planStatusRig(t, statusGraphTasks(tasks))
			for i, pr := range []int{101, 102, 103, 104} {
				seedIndexRun(t, fmt.Sprintf("%s-%06d-b%03d", runDay(), 120000+i, i), "plan/"+taskName(i), &runstore.Record{
					Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
					PR: &runstore.PRRef{Number: pr, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", pr)},
				})
			}

			got, _ := planWindowJSON(t, "--window")
			if got.Plans[0].DoneCount != 1 {
				t.Fatalf("done_count = %d, want the one merged task", got.Plans[0].DoneCount)
			}
			byPlan, byTask, byPR := 0, 0, 0
			prs := []int{}
			for _, q := range planIndexFakeFor(t).planIndexQueries() {
				switch {
				case q.PlanPrefix != "":
					byPlan++
				case q.PlanTask != "":
					byTask++
				case q.PR != 0:
					byPR++
					prs = append(prs, q.PR)
				}
			}
			if byPlan != 1 || byTask != 0 || byPR != 3 {
				t.Errorf("the window read made %d per-plan, %d per-task and %d per-pull-request queries, want 1, 0 and 3; it asked %+v",
					byPlan, byTask, byPR, prs)
			}
			for _, pr := range prs {
				if pr == 101 {
					t.Errorf("the read asked the index about pull request 101, the done task's own: a window read asks about the work it draws")
				}
			}
		})
	}
}

// TestPlanStatusExpandPages: --expand pages one plan's closed or cut work --
// the done page with no --node, and the run a cut hides with one -- a page at a
// time, in the artifact's own order, with the plan's own done_count and more
// repeated on every page so paging moves neither (C-WINDOW). Mutation caught: a
// page that carries the whole run, a token that does not come back, and a page
// that loses the "N done" count.
func TestPlanStatusExpandPages(t *testing.T) {
	sch := windowSchema(t)
	mergedGH(t)
	f := planStatusRig(t, statusWindowChain(110))
	windowSeed(t, f)

	win, _ := planWindowJSON(t, "--window")
	if len(win.Plans[0].More) != 1 || win.Plans[0].More[0].After != "a4" || win.Plans[0].More[0].Count != 106 {
		t.Fatalf("the window's cuts = %+v, want one after a4 hiding the 106 past the third hop", win.Plans[0].More)
	}

	first, out := planWindowJSON(t, "--expand", "plan", "--node", "a4")
	validateWindow(t, sch, out)
	if len(first.Plans) != 1 || first.Plans[0].Plan != "plan" {
		t.Fatalf("an expand carries one plan block, the one it was asked for: %+v", first.Plans)
	}
	page := first.Plans[0]
	if len(page.Nodes) != 100 {
		t.Fatalf("page 1 carries %d nodes, want the read's own 100", len(page.Nodes))
	}
	if page.Nodes[0].ID != "a5" || page.Nodes[99].ID != "a104" {
		t.Errorf("page 1 runs %s..%s, want a5..a104", page.Nodes[0].ID, page.Nodes[99].ID)
	}
	if first.NextPage != "100" {
		t.Errorf("page 1 next_page = %q, want the token of the page after it", first.NextPage)
	}
	if page.DoneCount != win.Plans[0].DoneCount || len(page.More) != 1 || page.More[0] != win.Plans[0].More[0] {
		t.Errorf("page 1 carries done_count %d and more %+v, want the plan's %d and %+v unchanged",
			page.DoneCount, page.More, win.Plans[0].DoneCount, win.Plans[0].More)
	}

	second, out2 := planWindowJSON(t, "--expand", "plan", "--node", "a4", "--page", first.NextPage)
	validateWindow(t, sch, out2)
	if len(second.Plans[0].Nodes) != 6 {
		t.Fatalf("page 2 carries %d nodes, want the 6 left", len(second.Plans[0].Nodes))
	}
	if second.Plans[0].Nodes[0].ID != "a105" || second.Plans[0].Nodes[5].ID != "a110" {
		t.Errorf("page 2 runs %s..%s, want a105..a110", second.Plans[0].Nodes[0].ID, second.Plans[0].Nodes[5].ID)
	}
	if second.NextPage != "" {
		t.Errorf("page 2 next_page = %q, want none: the run is read out", second.NextPage)
	}

	// The done page: the plan's closed work, each task with the word it closed
	// with, and no cut.
	done, out3 := planWindowJSON(t, "--expand", "plan")
	validateWindow(t, sch, out3)
	var ids, states []string
	for _, n := range done.Plans[0].Nodes {
		ids, states = append(ids, n.ID), append(states, n.State)
	}
	if want := "d1 d2 d3"; strings.Join(ids, " ") != want {
		t.Errorf("the done page = %v, want %q in the artifact's order", ids, want)
	}
	if want := "done done cancelled"; strings.Join(states, " ") != want {
		t.Errorf("the done page's states = %v, want %q: a cancelled task keeps its own word", states, want)
	}
	if done.NextPage != "" {
		t.Errorf("the done page next_page = %q, want none: three tasks are one page", done.NextPage)
	}
}

// TestPlanStatusExpandUnknownPlanRefused: an --expand's plan word is looked up
// among the plans the read discovered and refused in one line when none of them
// is it -- never joined into a path, and never read as one: the read asks no run
// and reads no file outside the checkout's own docs tree (the plan's row for
// GW2b, and C-WINDOW's own rule). Mutation caught: a plan word that reaches the
// filesystem, and a refusal that is a stack of lines rather than one.
func TestPlanStatusExpandUnknownPlanRefused(t *testing.T) {
	calls := mergedGH(t)
	planStatusRig(t, statusWindowGraph)
	for _, word := range []string{"other", "../etc/passwd", "plan/sub", "plans/other"} {
		out, _, err := execute(t, "plan", "status", "--json", "--expand", word)
		if err == nil {
			t.Fatalf("--expand %s: no refusal, want one line naming the word:\n%s", word, out)
		}
		if !strings.Contains(err.Error(), word) {
			t.Errorf("--expand %s: the refusal %q does not name the word", word, err)
		}
		if strings.Contains(err.Error(), "\n") {
			t.Errorf("--expand %s: the refusal is more than one line: %q", word, err)
		}
		if out != "" {
			t.Errorf("--expand %s: the read printed %q, want nothing", word, out)
		}
	}
	// Nothing outside the walk was touched: no run was asked about, in the
	// index or of gh.
	if q := planIndexFakeFor(t).planIndexQueries(); len(q) != 0 {
		t.Errorf("an unknown plan word made %d index queries, want none: %+v", len(q), q)
	}
	if asked := ghLookups(t, calls); len(asked) != 0 {
		t.Errorf("an unknown plan word spawned gh %q, want nothing", asked)
	}

	// A --node that is no cut point of the plan, and the two words that page an
	// expand without one, are refused the same way.
	for _, args := range [][]string{
		{"--expand", "plan", "--node", "d1"},
		{"--expand", "plan", "--node", "nosuch"},
		{"--node", "a4"},
		{"--page", "3"},
		{"--window", "--expand", "plan"},
	} {
		out, _, err := execute(t, append([]string{"plan", "status", "--json"}, args...)...)
		if err == nil {
			t.Errorf("%v: no refusal, want one:\n%s", args, out)
			continue
		}
		if strings.Contains(err.Error(), "\n") {
			t.Errorf("%v: the refusal is more than one line: %q", args, err)
		}
	}

	// A page token this read never minted is refused too, in one line.
	if _, _, err := execute(t, "plan", "status", "--json", "--expand", "plan", "--page", "not-a-page"); err == nil {
		t.Error("--page not-a-page: no refusal, want one")
	}
}

// TestPlanStatusWithoutWindowUnchanged: the read without --window is the read
// it was, byte for byte -- the same plans, the same join, the same estimate
// block, the same totals (the plan's own row for GW2b). Mutation caught: any
// reordering of the plain read's own steps, which is what a window path bolted
// into the middle of it would be.
func TestPlanStatusWithoutWindowUnchanged(t *testing.T) {
	mergedGH(t)
	f := planStatusRig(t, statusGraph)
	today := runDay()
	seedPlanRun(t, f, today+"-090000-aaaa", "plan/A", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR: &runstore.PRRef{Number: 1, URL: "https://github.com/acme/app/pull/1"},
	})
	seedPlanRun(t, f, today+"-100000-bbbb", "plan/B", &runstore.Record{Status: runstore.StatusCancelled})

	out, errOut, err := execute(t, "plan", "status", "--json")
	if err != nil {
		t.Fatalf("plan status --json: %v (%s)", err, errOut)
	}
	if out != planStatusUnchangedGolden {
		t.Errorf("plan status --json no longer prints what it printed before the window:\n got:\n%s\nwant:\n%s", out, planStatusUnchangedGolden)
	}
}

// planStatusUnchangedGolden is `plan status --json` over the fixture above,
// captured from the read as it was before the window was added to it.
const planStatusUnchangedGolden = `{
  "repo": "acme/app",
  "plans": [
    {
      "id": "plan",
      "artifact": "docs/plan.graph.json",
      "plan": "a plan document",
      "stream": "cli",
      "nodes": [
        {
          "id": "C",
          "title": "third task",
          "state": "blocked",
          "closed": false,
          "level": 2,
          "critical": true,
          "needs": [
            "B"
          ],
          "release": "0.12"
        }
      ],
      "releases": [
        {
          "version": "0.11",
          "name": "Camel",
          "stream": "cli",
          "finished": true,
          "total": 2,
          "done": 1,
          "closed": 2,
          "open": 0
        },
        {
          "version": "0.12",
          "name": "Dolphin",
          "stream": "cli",
          "finished": false,
          "total": 1,
          "done": 0,
          "closed": 0,
          "open": 1
        }
      ],
      "tasks": 3,
      "closed": 2,
      "open": 1
    }
  ],
  "totals": {
    "plans": 1,
    "tasks": 3,
    "closed": 2,
    "open": 1
  },
  "streams": [
    {
      "name": "cli",
      "theme": "animals",
      "names": [
        "Badger",
        "Camel",
        "Dolphin"
      ],
      "current": "0.11.1",
      "next": "Dolphin",
      "tag_prefix": "v"
    },
    {
      "name": "console",
      "theme": "fruits",
      "names": [
        "Cherry",
        "Mango",
        "Melon"
      ],
      "current": "0.111.0",
      "next": "Melon",
      "tag_prefix": "console-v"
    },
    {
      "name": "mobile",
      "theme": "birds",
      "names": [
        "Falcon",
        "Pelican"
      ],
      "current": "0.0.0",
      "next": "Falcon",
      "tag_prefix": "mobile-v"
    }
  ],
  "warnings": [],
  "index_complete": true
}
`
