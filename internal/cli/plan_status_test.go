package cli

//fugaro:labels plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/estimate"
	"github.com/dimipaun/fugaro/internal/plan"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/tier"
)

// statusGraph is the graph artifact the rig's checkout carries: three tasks in
// a chain, two of them in 0.11 (the CLI stream's shipped release, so the
// catalogue names it Camel) and the third in 0.12 (Dolphin, still open).
const statusGraph = `{
  "schema_version": 2,
  "plan": "a plan document",
  "stream": "cli",
  "nodes": [
    {"id": "A", "title": "first task", "run": null, "version": "0.11", "footprint": {"prediction": true, "paths": []}},
    {"id": "B", "title": "second task", "run": null, "version": "0.11", "footprint": {"prediction": true, "paths": []}},
    {"id": "C", "title": "third task", "run": null, "version": "0.12", "footprint": {"prediction": true, "paths": []}}
  ],
  "edges": [
    {"task": "B", "needs": "A", "reason": "B reads what A writes"},
    {"task": "C", "needs": "B", "reason": "C reads what B writes"}
  ]
}`

// statusGraphOne is a one-task graph, for the tests that are about one run's
// own columns rather than about the graph.
const statusGraphOne = `{
  "schema_version": 2,
  "plan": "a plan document",
  "stream": "cli",
  "nodes": [
    {"id": "R", "title": "the only task", "run": null, "version": "0.12", "footprint": {"prediction": true, "paths": []}}
  ],
  "edges": []
}`

// statusGraphOther is a second plan, written under docs/plans/ so that its id is
// "plans/other": the tests that read two plans at once use it, and its version
// is the console stream's next release.
const statusGraphOther = `{
  "schema_version": 2,
  "plan": "another plan document",
  "stream": "console",
  "nodes": [
    {"id": "X", "title": "another task", "run": null, "version": "0.112", "footprint": {"prediction": true, "paths": []}}
  ],
  "edges": []
}`

// statusStreams is the catalogue the rig's checkout carries.
const statusStreams = `streams:
  - name: cli
    theme: animals
    names: [Badger, Camel, Dolphin]
    current: "0.11.1"
    next: Dolphin
    tag_prefix: v
  - name: console
    theme: fruits
    names: [Cherry, Mango, Melon]
    current: "0.111.0"
    next: Melon
    tag_prefix: console-v
  - name: mobile
    theme: birds
    names: [Falcon, Pelican]
    current: "0.0.0"
    next: Falcon
    tag_prefix: mobile-v
`

// planStatusRig is a checkout of acme/app — the fixture's own repository, so a
// run of the fixture's bucket joins its plans — carrying one graph artifact and
// the streams catalogue, with a run index the read is pointed at (planIndexFake,
// in plan_status_index_test.go).
func planStatusRig(t *testing.T, graph string) *cloudFixture {
	t.Helper()
	// Before any git runs: CI has no identity of its own.
	testutil.IsolateGit(t)
	installPlanIndex(t)
	f := newCloudFixture(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	writeCheckoutFile(t, dir, "docs/plan.graph.json", graph)
	writeCheckoutFile(t, dir, "docs/release-streams.yaml", statusStreams)
	t.Chdir(dir)
	return f
}

func writeCheckoutFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// checkoutDir is the working directory the rig left the test in: the checkout
// planStatusRig built, for a test that writes another artifact into it.
func checkoutDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// runDay is the day these tests mint their run ids on. A run id is its run's
// own launch order, so this is what puts today's runs after yesterday's.
func runDay() string { return time.Now().UTC().Format("20060102") }

// seedPlanRun is a run of the fixture's repository whose launch recorded
// planTask, with rec as its result.json when one is given. It is written where
// the run left it — its own objects — and folded into the index, because the
// index is where this read's runs come from (D3205). A test that wants one of
// the two without the other calls seedRunObjects or seedIndexRun directly.
func seedPlanRun(t *testing.T, f *cloudFixture, id, planTask string, rec *runstore.Record) {
	t.Helper()
	seedRunObjects(t, f, id, planTask, rec)
	seedIndexRun(t, id, planTask, rec)
}

// seedRunObjects writes a run's own objects — its task, its execution and its
// launch, and its result.json when it has one — and folds nothing into the
// index.
func seedRunObjects(t *testing.T, f *cloudFixture, id, planTask string, rec *runstore.Record) {
	t.Helper()
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	s := runstore.Open(b, appSlug, id)
	spec := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web", Task: "x", RequestedBy: "someone@example.com"}
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	exec := startRunExecution(f, gcp.JobName(appSlug, "web"), appSlug, id)
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, Execution: exec, LaunchedAt: time.Now(), PlanTask: planTask}); err != nil {
		t.Fatal(err)
	}
	if rec == nil {
		return
	}
	rec.Version, rec.RunID, rec.Repo = 1, id, "acme/app"
	writeRecord(t, f, id, rec)
}

// mergedGH is a fake gh that says MERGED for every pull request number, and the
// file every invocation appends its argv to, so a test can count the lookups the
// read made.
func mergedGH(t *testing.T) (calls string) {
	t.Helper()
	return testutil.FakeCommand(t, "gh", "echo MERGED\n")
}

func planStatusJSON(t *testing.T, args ...string) (planStatusDoc, string) {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"plan", "status", "--json"}, args...)...)
	if err != nil {
		t.Fatalf("plan status: %v (%s)", err, errOut)
	}
	var got planStatusDoc
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return got, errOut
}

// TestArtifactCountCap: the walk reads a checkout's plans, and a directory that
// carries more of them than the cap is refused rather than read without end.
// Mutation caught: counting only what a read later succeeded on, or reading
// every artifact a checkout holds.
func TestArtifactCountCap(t *testing.T) {
	dir := t.TempDir()
	for i := range planMaxArtifacts {
		writeCheckoutFile(t, dir, filepath.Join("docs", "p"+string(rune('a'+i%26))+string(rune('a'+i/26))+".graph.json"), "{}")
	}
	got, err := planArtifacts(filepath.Join(dir, "docs"))
	if err != nil {
		t.Fatalf("at the cap: %v", err)
	}
	if len(got) != planMaxArtifacts {
		t.Fatalf("at the cap: %d artifacts, want %d", len(got), planMaxArtifacts)
	}
	writeCheckoutFile(t, dir, "docs/one-too-many.graph.json", "{}")
	if _, err := planArtifacts(filepath.Join(dir, "docs")); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("past the cap: err = %v, want a refusal naming the cap", err)
	}
}

// TestPlanStatusArtifactCap: the walk reads a checkout's plans up to 512 of
// them, which is the bound D3542 sets -- a repository adds roughly one plan
// graph a day, and a read that refused the docs tree it holds is worse than one
// that costs a little more (F10). Mutation caught: the cap left at the 64 it
// was, which fails on a repository that has already passed it.
func TestPlanStatusArtifactCap(t *testing.T) {
	dir := t.TempDir()
	for i := range 512 {
		writeCheckoutFile(t, dir, filepath.Join("docs", fmt.Sprintf("p%03d.graph.json", i)), "{}")
	}
	got, err := planArtifacts(filepath.Join(dir, "docs"))
	if err != nil {
		t.Fatalf("512 artifacts: %v, want them read", err)
	}
	if len(got) != 512 {
		t.Fatalf("512 artifacts: %d read, want 512", len(got))
	}
	writeCheckoutFile(t, dir, "docs/one-too-many.graph.json", "{}")
	if _, err := planArtifacts(filepath.Join(dir, "docs")); err == nil {
		t.Error("513 artifacts: no refusal, want the read stopped at the cap")
	}
}

// TestCheckoutConfined (GV2.1's probe, run here because this is the walk it
// probes): a symlink under docs/ ends the read instead of being followed, and a
// docs/ that is itself a link out of the checkout is refused. Mutation caught:
// a WalkDir that follows links, and a read that resolves a path before deciding
// whether to open it — either one reads and prints a directory the checkout
// does not hold.
func TestCheckoutConfined(t *testing.T) {
	outside := t.TempDir()
	writeCheckoutFile(t, outside, "secret.graph.json", statusGraph)

	dir := t.TempDir()
	writeCheckoutFile(t, dir, "docs/plan.graph.json", statusGraph)
	if err := os.Symlink(filepath.Join(outside, "secret.graph.json"), filepath.Join(dir, "docs", "linked.graph.json")); err != nil {
		t.Skipf("this filesystem has no symlinks: %v", err)
	}
	if _, err := planArtifacts(filepath.Join(dir, "docs")); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("a symlink under docs/: err = %v, want a refusal", err)
	}

	// The same link one level down: the walk must not enter the directory it
	// points at either.
	dir2 := t.TempDir()
	writeCheckoutFile(t, dir2, "docs/plan.graph.json", statusGraph)
	if err := os.Symlink(outside, filepath.Join(dir2, "docs", "elsewhere")); err != nil {
		t.Fatal(err)
	}
	if _, err := planArtifacts(filepath.Join(dir2, "docs")); err == nil {
		t.Error("a linked directory under docs/ was walked into")
	}

	// docs/ itself a link.
	dir3 := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir3, "docs")); err != nil {
		t.Fatal(err)
	}
	if _, err := planArtifacts(filepath.Join(dir3, "docs")); err == nil {
		t.Error("a linked docs/ was read")
	}

	// A checkout with no docs/ at all is no plans, not a refusal.
	if got, err := planArtifacts(filepath.Join(t.TempDir(), "docs")); err != nil || len(got) != 0 {
		t.Errorf("no docs/: %q, %v", got, err)
	}
}

// TestPlanStatusOpenWorkByDefault: through the command, merged and cancelled
// work collapses into its release's counters — the run of a merged pull request
// is the task's done fact, a cancelled only-run is its cancelled one — and the
// figures the header is drawn from are over every task either way.
func TestPlanStatusOpenWorkByDefault(t *testing.T) {
	mergedGH(t)
	f := planStatusRig(t, statusGraph)
	today := runDay()
	merged := &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR: &runstore.PRRef{Number: 1, URL: "https://github.com/acme/app/pull/1"}}
	seedPlanRun(t, f, today+"-090000-aaaa", "plan/A", merged)
	seedPlanRun(t, f, today+"-100000-bbbb", "plan/B", &runstore.Record{Status: runstore.StatusCancelled})

	got, _ := planStatusJSON(t)
	if got.Repo != "acme/app" {
		t.Fatalf("repo = %q, want the checkout's own", got.Repo)
	}
	if len(got.Plans) != 1 {
		t.Fatalf("plans = %+v", got.Plans)
	}
	p := got.Plans[0]
	if p.ID != "plan" || p.Plan != "a plan document" {
		t.Errorf("plan = %q of %q", p.ID, p.Plan)
	}
	if len(p.Nodes) != 1 || p.Nodes[0].ID != "C" {
		t.Fatalf("nodes = %+v, want only the open work", p.Nodes)
	}
	if c := p.Nodes[0]; c.State != plan.StateBlocked || c.Release != "0.12" {
		t.Errorf("C = %+v, want blocked: B is cancelled, so it is not done", c)
	}
	if p.Tasks != 3 || p.Closed != 2 || p.Open != 1 {
		t.Errorf("plan figures = %d/%d/%d, want 3 tasks, 2 closed, 1 open", p.Tasks, p.Closed, p.Open)
	}
	if len(p.Releases) != 2 {
		t.Fatalf("releases = %+v", p.Releases)
	}
	if r := p.Releases[0]; r.Version != "0.11" || r.Name != "Camel" || !r.Finished || r.Closed != 2 || r.Open != 0 {
		t.Errorf("release 0.11 = %+v, want the shipped Camel with both tasks closed", r)
	}
	if r := p.Releases[1]; r.Version != "0.12" || r.Name != "Dolphin" || r.Finished || r.Open != 1 {
		t.Errorf("release 0.12 = %+v", r)
	}
	if got.Totals != (planStatusTotals{Plans: 1, Tasks: 3, Closed: 2, Open: 1}) {
		t.Errorf("totals = %+v", got.Totals)
	}
	if len(got.Streams) != 3 || got.Streams[0].Current != "0.11.1" {
		t.Errorf("streams = %+v", got.Streams)
	}
	if len(got.Warnings) != 0 {
		t.Errorf("warnings = %q", got.Warnings)
	}
}

// TestPlanStatusAllShowsClosed: --all lists what the counters collapsed, with
// the state each was hidden by, and the same figures.
func TestPlanStatusAllShowsClosed(t *testing.T) {
	mergedGH(t)
	f := planStatusRig(t, statusGraph)
	today := runDay()
	merged := &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR: &runstore.PRRef{Number: 1, URL: "https://github.com/acme/app/pull/1"}}
	seedPlanRun(t, f, today+"-090000-aaaa", "plan/A", merged)
	seedPlanRun(t, f, today+"-100000-bbbb", "plan/B", &runstore.Record{Status: runstore.StatusCancelled})

	got, _ := planStatusJSON(t, "--all")
	p := got.Plans[0]
	if len(p.Nodes) != 3 {
		t.Fatalf("--all nodes = %+v, want every task", p.Nodes)
	}
	state := map[string]string{}
	for _, n := range p.Nodes {
		state[n.ID] = n.State
	}
	if state["A"] != plan.StateDone || state["B"] != plan.StateCancelled {
		t.Errorf("states = %v", state)
	}
	if got.Totals.Tasks != 3 || got.Totals.Closed != 2 || got.Totals.Open != 1 {
		t.Errorf("totals = %+v, want the same figures as the collapsed read", got.Totals)
	}
}

// TestPlanStatusRunningNodeShowsRecordPR: a running run's row carries the
// record's own pull request number, the run's label and the stage it is in, and
// the task it works on reads running rather than ready.
func TestPlanStatusRunningNodeShowsRecordPR(t *testing.T) {
	testutil.FakeCommand(t, "gh", "echo OPEN\n")
	f := planStatusRig(t, statusGraphOne)
	id := runDay() + "-090000-abcd"
	seedPlanRun(t, f, id, "plan/R", &runstore.Record{
		Status: runstore.StatusRunning, Stage: "implement",
		PR: &runstore.PRRef{Number: 7, URL: "https://github.com/acme/app/pull/7"},
	})

	got, _ := planStatusJSON(t)
	n := got.Plans[0].Nodes[0]
	if n.State != plan.StateRunning || n.Run != "abcd" || n.PRNumber != 7 || n.Stage != "implement" {
		t.Errorf("node = %+v, want a running task naming run abcd, PR 7 and stage implement", n)
	}
	if got.Plans[0].Open != 1 {
		t.Errorf("figures = %+v", got.Plans[0])
	}
}

// TestPlanStatusIgnoresAMisshapenPlanTask: the join reads only the id the run
// reader published, so a launch.json whose plan_task is not a plan task — the
// run's own service account can write that file — joins nothing, and neither
// that claim nor the stage beside it reaches the document or the table.
//
// What this pins is the claim: the run joins nothing, so its stage is never read
// at all. TestPlanStatusSanitisesAJoinedStage is the one that pins safetext.Field
// on the stage of a run that does join. Mutation caught: opening launch.json
// here rather than reading the id the row or the index entry already had
// shape-checked.
func TestPlanStatusIgnoresAMisshapenPlanTask(t *testing.T) {
	testutil.FakeCommand(t, "gh", "echo OPEN\n")
	f := planStatusRig(t, statusGraphOne)
	seedPlanRun(t, f, runDay()+"-090000-aaaa", "plan/R\necho pwned", &runstore.Record{
		Status: runstore.StatusRunning, Stage: "implement\nrm -rf /",
	})

	doc, _ := planStatusJSON(t)
	n := doc.Plans[0].Nodes[0]
	if n.Run != "" || n.Stage != "" || n.State != plan.StateReady {
		t.Errorf("node = %+v, want the misshapen claim joined to nothing", n)
	}
	human, _, err := execute(t, "plan", "status")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(human, "pwned") || strings.Contains(human, "rm -rf") {
		t.Errorf("the misshapen claim reached the table:\n%s", human)
	}
}

// TestPlanStatusSanitisesAJoinedStage: a run that does join carries a stage a job
// wrote, and it is the one job-written value this read prints. It goes through
// safetext.Field like every other such field, so no line break, escape sequence
// or control character can reach the document or the table. Mutation caught:
// planRunFacts carrying the row's stage through unchanged — the document's stage
// is then the raw string, newline and all.
func TestPlanStatusSanitisesAJoinedStage(t *testing.T) {
	testutil.FakeCommand(t, "gh", "echo OPEN\n")
	f := planStatusRig(t, statusGraphOne)
	const stage = "implement\necho pwned\r\x1b[31mred"
	seedPlanRun(t, f, runDay()+"-090000-abcd", "plan/R", &runstore.Record{
		Status: runstore.StatusRunning, Stage: stage,
	})

	doc, _ := planStatusJSON(t)
	n := doc.Plans[0].Nodes[0]
	if n.State != plan.StateRunning {
		t.Fatalf("node = %+v, want the run joined and running", n)
	}
	if n.Stage != safetext.Field(stage) {
		t.Errorf("stage = %q, want the sanitised %q", n.Stage, safetext.Field(stage))
	}
	if strings.ContainsAny(n.Stage, "\n\r\x1b") {
		t.Errorf("stage = %q, want one line of printable text", n.Stage)
	}
	human, _, err := execute(t, "plan", "status")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(human, stage) || strings.Contains(human, "\x1b") {
		t.Errorf("the raw stage reached the table:\n%q", human)
	}
}

// TestPlanStatusSumsEveryPlan: two artifacts are two plans, each joined on its
// own, and the header's figures are the sum of both. Mutation caught: a read that
// prints every plan but sums the first, and one whose scoping of the runs to the
// plans drops a plan's runs — the second plan's task would then read ready where
// its merged run says done.
func TestPlanStatusSumsEveryPlan(t *testing.T) {
	mergedGH(t)
	f := planStatusRig(t, statusGraph)
	writeCheckoutFile(t, checkoutDir(t), "docs/plans/other.graph.json", statusGraphOther)
	merged := func(n int) *runstore.Record {
		return &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
			PR: &runstore.PRRef{Number: n, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", n)}}
	}
	seedPlanRun(t, f, runDay()+"-090000-aaaa", "plan/A", merged(1))
	seedPlanRun(t, f, runDay()+"-100000-bbbb", "plans/other/X", merged(2))

	got, _ := planStatusJSON(t, "--all")
	if len(got.Plans) != 2 || got.Plans[0].ID != "plan" || got.Plans[1].ID != "plans/other" {
		t.Fatalf("plans = %+v, want both artifacts, in path order", got.Plans)
	}
	if got.Totals != (planStatusTotals{Plans: 2, Tasks: 4, Closed: 2, Open: 2}) {
		t.Errorf("totals = %+v, want both plans' figures added up", got.Totals)
	}
	other := got.Plans[1]
	if len(other.Nodes) != 1 || other.Nodes[0].ID != "X" || other.Nodes[0].State != plan.StateDone {
		t.Errorf("the second plan's nodes = %+v, want the merged run joined to its task", other.Nodes)
	}
	if r := other.Releases[0]; r.Version != "0.112" || r.Name != "Melon" || r.Finished || r.Done != 1 {
		t.Errorf("the second plan's release = %+v, want the console's next release, named and done", r)
	}
	human, _, err := execute(t, "plan", "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"docs/plan.graph.json", "docs/plans/other.graph.json", "2 plans, 4 tasks: 2 open, 2 closed",
	} {
		if !strings.Contains(human, want) {
			t.Errorf("the table is missing %q:\n%s", want, human)
		}
	}
}

// TestPlanStatusLooksUpOnlyJoinedRuns: the merge lookup is asked about the pull
// requests of the runs the join reads, and no others. A run of this repository
// that claims no task of any plan here — one with no plan task at all, and one
// claiming another plan — is never looked up, so the cost of a command the
// console calls to draw a graph follows the plans rather than the repository's
// whole run history. Mutation caught: handing planMerges every run the index
// answered with instead of plan.JoinedRuns.
func TestPlanStatusLooksUpOnlyJoinedRuns(t *testing.T) {
	calls := mergedGH(t)
	f := planStatusRig(t, statusGraphOne)
	merged := func(n int) *runstore.Record {
		return &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
			PR: &runstore.PRRef{Number: n, URL: fmt.Sprintf("https://github.com/acme/app/pull/%d", n)}}
	}
	seedPlanRun(t, f, runDay()+"-090000-aaaa", "plan/R", merged(1))
	seedPlanRun(t, f, runDay()+"-100000-bbbb", "", merged(2))
	seedPlanRun(t, f, runDay()+"-110000-cccc", "another-plan/R", merged(3))

	if _, errOut := planStatusJSON(t); strings.Contains(errOut, "warning") {
		t.Errorf("stderr = %q, want nothing to warn about", errOut)
	}
	asked := ghLookups(t, calls)
	if len(asked) != 1 || !strings.Contains(asked[0], " view 1 ") {
		t.Errorf("gh was asked %q, want the joined run's pull request (1) alone", asked)
	}
}

// TestPlanStatusReadsRunsPastTheBucketsLife: the runs this read joins are the
// index's, so a run older than the bucket's own age — the ninety-day window
// `run --pr` reads with, past which its objects are gone — still joins its task
// and is still looked up. What bounds the read is the checkout's plans, not the
// bucket's lifecycle (D3205, F1). Mutation caught: a read that joins from a
// listing of the bucket's objects, which has forgotten exactly the runs a
// plan's history is made of.
func TestPlanStatusReadsRunsPastTheBucketsLife(t *testing.T) {
	calls := mergedGH(t)
	planStatusRig(t, statusGraphOne)
	old := time.Now().UTC().Add(-followUpLookback - 24*time.Hour).Format("20060102")
	seedIndexRun(t, old+"-090000-aaaa", "plan/R", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR: &runstore.PRRef{Number: 1, URL: "https://github.com/acme/app/pull/1"},
	})

	doc, _ := planStatusJSON(t, "--all")
	p := doc.Plans[0]
	if p.Closed != 1 || p.Open != 0 {
		t.Errorf("plan = %d closed, %d open, want the task closed: its run is in the index however old it is", p.Closed, p.Open)
	}
	for _, n := range p.Nodes {
		if n.State != plan.StateDone || n.Run == "" {
			t.Errorf("node = %+v, want done and joined: the index keeps a run the bucket has forgotten", n)
		}
	}
	if asked := ghLookups(t, calls); len(asked) != 1 || !strings.Contains(asked[0], " view 1 ") {
		t.Errorf("gh was asked %q, want the old run's own pull request (1)", asked)
	}
}

// ghLookups is what gh was asked, one entry per invocation: the fake gh records
// its own argv, and a lookup that never ran leaves no file at all.
func ghLookups(t *testing.T, calls string) []string {
	t.Helper()
	b, err := os.ReadFile(calls)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// TestPlanStatusWarnsOnARefusedArtifact: a graph this build will not render is
// skipped with a warning naming it, and the plans that do render are still
// listed — one unreadable artifact does not take the read down with it.
// Mutation caught: failing the whole read on the first bad artifact, and listing
// it as a plan with no tasks.
func TestPlanStatusWarnsOnARefusedArtifact(t *testing.T) {
	planStatusRig(t, statusGraph)
	writeCheckoutFile(t, checkoutDir(t), "docs/future.graph.json",
		`{"schema_version": 99, "plan": "a plan from a newer CLI", "nodes": [], "edges": []}`)

	doc, errOut := planStatusJSON(t)
	if len(doc.Plans) != 1 || doc.Plans[0].ID != "plan" {
		t.Fatalf("plans = %+v, want the readable plan alone", doc.Plans)
	}
	if len(doc.Warnings) != 1 || !strings.Contains(doc.Warnings[0], "docs/future.graph.json") {
		t.Errorf("warnings = %q, want one naming the artifact", doc.Warnings)
	}
	if !strings.Contains(errOut, "schema version 99") {
		t.Errorf("stderr = %q, want the read's own refusal", errOut)
	}
	human, _, err := execute(t, "plan", "status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(human, "warning: docs/future.graph.json") {
		t.Errorf("the human read does not say what it skipped:\n%s", human)
	}
}

// TestPlanStatusWarnsOnAnUnreadableCatalogue: the streams catalogue names
// releases and dates them, and it is not what a task's state is made of — so a
// catalogue this build refuses is a warning, the plans are still read, and every
// release simply has no name. Mutation caught: failing the read on a bad
// catalogue, and naming a release from a catalogue that was not read.
func TestPlanStatusWarnsOnAnUnreadableCatalogue(t *testing.T) {
	planStatusRig(t, statusGraph)
	writeCheckoutFile(t, checkoutDir(t), "docs/release-streams.yaml", "streams: [\n")

	doc, errOut := planStatusJSON(t)
	if len(doc.Streams) != 0 {
		t.Errorf("streams = %+v, want none from a catalogue this build refuses", doc.Streams)
	}
	if len(doc.Warnings) != 1 || !strings.Contains(doc.Warnings[0], "release-streams.yaml") {
		t.Errorf("warnings = %q, want one naming the catalogue", doc.Warnings)
	}
	if !strings.Contains(errOut, "release-streams.yaml") {
		t.Errorf("stderr = %q, want the catalogue's own refusal", errOut)
	}
	if len(doc.Plans) != 1 || doc.Plans[0].Tasks != 3 {
		t.Fatalf("plans = %+v, want the plans read anyway", doc.Plans)
	}
	if r := doc.Plans[0].Releases[0]; r.Name != "" || r.Finished {
		t.Errorf("release = %+v, want no name and nothing finished without a catalogue", r)
	}
}

// TestPlanStatusWarnsOnAnUnreadableOrigin: the checkout's repository scopes the
// join, and a checkout whose origin cannot be read joins nothing — the read is
// fail-closed rather than joining every run in the bucket. The graph itself is
// still read: it is not what the repository is for. Mutation caught: treating an
// unknown repository as "every repository".
func TestPlanStatusWarnsOnAnUnreadableOrigin(t *testing.T) {
	testutil.IsolateGit(t)
	newCloudFixture(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q") // a checkout with no origin remote
	writeCheckoutFile(t, dir, "docs/plan.graph.json", statusGraphOne)
	writeCheckoutFile(t, dir, "docs/release-streams.yaml", statusStreams)
	t.Chdir(dir)

	doc, _ := planStatusJSON(t)
	if doc.Repo != "" {
		t.Errorf("repo = %q, want unknown: the checkout has no origin to take it from", doc.Repo)
	}
	if len(doc.Warnings) != 1 || !strings.Contains(doc.Warnings[0], "repository") {
		t.Errorf("warnings = %q, want one about the repository", doc.Warnings)
	}
	if len(doc.Plans) != 1 || len(doc.Plans[0].Nodes) != 1 || doc.Plans[0].Nodes[0].State != plan.StateReady {
		t.Fatalf("plans = %+v, want the plan read with its task ready and nothing joined", doc.Plans)
	}
}

// TestPlanStatusRefusesADuplicatePlanID: a plan's id is where its artifact sits,
// and two artifacts can derive one id — docs/plans/dup.graph.json and
// docs/plans/dup/other.graph.json both give "plans/dup". They cannot be joined
// apart, since a run claiming plans/dup/A would paint a task of both, so the
// second is not listed and a warning names both. Mutation caught: listing both
// under one id, where one run's state and one set of figures would be read for
// two plans.
func TestPlanStatusRefusesADuplicatePlanID(t *testing.T) {
	mergedGH(t)
	f := planStatusRig(t, statusGraph)
	dir := checkoutDir(t)
	writeCheckoutFile(t, dir, "docs/plans/dup.graph.json", statusGraph)
	writeCheckoutFile(t, dir, "docs/plans/dup/other.graph.json", statusGraphOther)
	seedPlanRun(t, f, runDay()+"-090000-aaaa", "plans/dup/A", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR: &runstore.PRRef{Number: 1, URL: "https://github.com/acme/app/pull/1"},
	})

	doc, errOut := planStatusJSON(t, "--all")
	if len(doc.Plans) != 2 || doc.Plans[1].ID != "plans/dup" || doc.Plans[1].Artifact != "docs/plans/dup.graph.json" {
		t.Fatalf("plans = %+v, want the first artifact in path order to keep the id", doc.Plans)
	}
	if len(doc.Warnings) != 1 ||
		!strings.Contains(doc.Warnings[0], "docs/plans/dup.graph.json") ||
		!strings.Contains(doc.Warnings[0], "docs/plans/dup/other.graph.json") {
		t.Errorf("warnings = %q, want one naming both artifacts", doc.Warnings)
	}
	if !strings.Contains(errOut, "docs/plans/dup/other.graph.json") {
		t.Errorf("stderr = %q, want the refusal naming the artifact it dropped", errOut)
	}
	// The plan that kept the id is the one the run joins.
	if n := doc.Plans[1].Nodes[0]; n.ID != "A" || n.State != plan.StateDone {
		t.Errorf("the kept plan's first node = %+v, want the merged run joined to it", n)
	}
	if doc.Totals != (planStatusTotals{Plans: 2, Tasks: 6, Closed: 1, Open: 5}) {
		t.Errorf("totals = %+v, want only the two plans listed, added up", doc.Totals)
	}
}

// TestPlanStatusRefusesANonRegularArtifact: a fifo planted where an artifact
// would sit is refused rather than opened — opening one is a read that never
// returns — and the walk says so instead of hanging. Mutation caught: a walk that
// takes every entry with the artifact suffix and lets plan.ReadFile open it.
//
// It is pinned on the walk and not through the command on purpose: a mutation
// here would hang the read, and a test that hangs is a test that says nothing.
func TestPlanStatusRefusesANonRegularArtifact(t *testing.T) {
	dir := t.TempDir()
	writeCheckoutFile(t, dir, "docs/plan.graph.json", statusGraph)
	if err := syscall.Mkfifo(filepath.Join(dir, "docs", "planted.graph.json"), 0o600); err != nil {
		t.Skip(err)
	}
	if _, err := planArtifacts(filepath.Join(dir, "docs")); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a fifo under docs/: err = %v, want a refusal naming what it is", err)
	}
}

// TestPlanStatusAsksOnlyAboutItsOwnRepository: a run's pr_url is job-written,
// so a job could point its record at any merged pull request and have its own
// task shown done. A GitHub URL of another repository is never handed to gh,
// and it answers "not merged" rather than "merge unknown": the task stays open
// and unmarked. Mutation caught: dropping the repository check in planMerges.
func TestPlanStatusAsksOnlyAboutItsOwnRepository(t *testing.T) {
	calls := mergedGH(t)
	f := planStatusRig(t, statusGraphOne)
	seedPlanRun(t, f, runDay()+"-090000-aaaa", "plan/R", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR: &runstore.PRRef{Number: 5, URL: "https://github.com/someone/else/pull/5"},
	})
	doc, _ := planStatusJSON(t)
	p := doc.Plans[0]
	if len(p.Nodes) != 1 || p.Nodes[0].State != plan.StateNotStarted || p.Nodes[0].Mark != "" || p.Closed != 0 {
		t.Errorf("plan = %+v, want the task open and unmarked: its run points at another repository's pull request", p)
	}
	if asked := ghLookups(t, calls); len(asked) != 0 {
		t.Errorf("gh was asked %q, want nothing: the URL is not this checkout's repository", asked)
	}
}

// TestPlanStatusMergedOnMain: a task whose merge is on the default branch is
// done whatever its earlier runs ended as. The merge is found from a commit
// whose subject names the plan and the task — the rule docs/status.md counts by
// — so a merged task with no run at all, or one whose run left a draft, reads
// done and its dependents stop being blocked. Mutation caught: a read that
// answered only from the runs and the gh lookup, which is what showed a plan's
// merged tasks as blocked.
func TestPlanStatusMergedOnMain(t *testing.T) {
	testutil.FakeCommand(t, "gh", "echo OPEN\n")
	f := planStatusRig(t, statusGraph)
	// B's own attempt: a run that ended a draft and whose pull request gh says
	// is open. A and C have no run at all.
	seedPlanRun(t, f, runDay()+"-090000-abcd", "plan/B", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeDraft,
		PR: &runstore.PRRef{Number: 9, URL: "https://github.com/acme/app/pull/9"},
	})
	dir := checkoutDir(t)
	testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "plan A: the first task")
	testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "plan B: the second task")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")

	got, _ := planStatusJSON(t, "--all")
	if len(got.Plans) != 1 {
		t.Fatalf("plans = %+v", got.Plans)
	}
	state := map[string]plan.StateNode{}
	for _, n := range got.Plans[0].Nodes {
		state[n.ID] = n
	}
	if a := state["A"]; a.State != plan.StateDone || a.Mark != "" || !a.Closed {
		t.Errorf("A = %+v, want done and closed: a commit on the default branch names its merge", a)
	}
	if b := state["B"]; b.State != plan.StateDone || b.Mark != "" || b.Run != "abcd" {
		t.Errorf("B = %+v, want done with its superseded run named: the branch's merge outranks the draft run", b)
	}
	if c := state["C"]; c.State != plan.StateReady {
		t.Errorf("C = %+v, want ready: both tasks it needs are merged", c)
	}
}

// TestPlanStatusNoMergesReadsNoBranch: --no-merges is the read a screen paints
// before merge state, so it consults no merge at all — not the gh lookup and
// not a commit on the default branch. A merged task with no run reads what the
// graph says, and the document still says merges_read is false. Mutation
// caught: a --no-merges that still read the branch and closed a merged task.
func TestPlanStatusNoMergesReadsNoBranch(t *testing.T) {
	planStatusRig(t, statusGraph)
	dir := checkoutDir(t)
	testutil.Git(t, dir, "commit", "-q", "--allow-empty", "-m", "plan A: the first task")
	testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")

	got, _ := planStatusJSON(t, "--all", "--no-merges")
	if got.MergesRead == nil || *got.MergesRead {
		t.Fatalf("merges_read = %v, want a false the document carries", got.MergesRead)
	}
	state := map[string]plan.StateNode{}
	for _, n := range got.Plans[0].Nodes {
		state[n.ID] = n
	}
	if a := state["A"]; a.State != plan.StateReady || a.Closed {
		t.Errorf("A = %+v, want ready and open: --no-merges reads no merge, the branch's commit included", a)
	}
}

// TestPlanMergedIDs: a commit subject names a task when it carries the plan id
// as a whole word and the task id as the next one — `plan X10:` in this
// repository's subjects, and `# Task: plan X10: ...` for one that carries a
// brief's title line. A word that is no task id of the plan, and a plan id that
// only appears inside another word, name nothing.
func TestPlanMergedIDs(t *testing.T) {
	doc := plan.Document{Nodes: []plan.Node{{ID: "X1"}, {ID: "X10"}, {ID: "PL4"}}}
	got := planMergedIDs("plan", doc, []string{
		"plan X10: release 2: the notes (#4800)",
		"# Task: plan X1: the installation's old keys go (#4793)",
		"plan PL4: something, and more",
		"plan X1: but X10 is the longer task",
		"docs(plan): the spec (#4810)",
		"plan: a no-auth run's model calls",
		"plan X9: a task this plan does not have",
	})
	want := map[string]bool{"X1": true, "X10": true, "PL4": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("planMergedIDs = %v, want %v", got, want)
	}
}

// TestPlanMergesCapsTheLookups: one read spawns at most planMaxLookups gh
// processes, the newest runs' pull requests first; the rest have no answer
// (merge unknown) and a warning says so. Mutation caught: dropping the cap.
func TestPlanMergesCapsTheLookups(t *testing.T) {
	calls := mergedGH(t)
	facts := []plan.RunFact{}
	for i := 1; i <= planMaxLookups+3; i++ {
		facts = append(facts, plan.RunFact{
			RunID: fmt.Sprintf("20261025-%06d-aaaa", i), Repo: "acme/app",
			PRURL: fmt.Sprintf("https://github.com/acme/app/pull/%d", i),
		})
	}
	var warnings []string
	merge := planMerges(context.Background(), facts, "acme/app", nil, func(s string) { warnings = append(warnings, s) })
	if asked := ghLookups(t, calls); len(asked) != planMaxLookups {
		t.Errorf("gh was asked %d times, want the cap, %d", len(asked), planMaxLookups)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "3 more pull requests") {
		t.Errorf("warnings = %q, want one naming the three left unasked", warnings)
	}
	if merged, known := merge("https://github.com/acme/app/pull/1"); merged || known {
		t.Errorf("the oldest run's pull request = %v, %v, want no answer: it is past the cap", merged, known)
	}
	if merged, known := merge(fmt.Sprintf("https://github.com/acme/app/pull/%d", planMaxLookups+3)); !merged || !known {
		t.Errorf("the newest run's pull request = %v, %v, want merged: the newest are asked first", merged, known)
	}
}

// TestPlanMergesGhLookupsStayEightWide: a read asks gh about at most
// planLookupWorkers pull requests at once. GitHub's secondary rate limits
// discourage concurrent requests, and this read is not the listing's own —
// its width is the bucket's. The fake gh is what measures it: each run marks
// itself live in a directory, counts the marks, holds for a moment and then
// unmarks itself, so the widest count any run saw is the widest the lookups
// got. Mutation caught: putting planMerges back on parallel(), which is
// lsWorkers wide.
func TestPlanMergesGhLookupsStayEightWide(t *testing.T) {
	dir := t.TempDir()
	live, counts := filepath.Join(dir, "live"), filepath.Join(dir, "counts")
	if err := os.Mkdir(live, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.FakeCommand(t, "gh", fmt.Sprintf(`mkdir -p '%[1]s'
: > "%[1]s/$$"
printf '%%s\n' "$(ls '%[1]s' | wc -l)" >> '%[2]s'
sleep 0.1
rm -f "%[1]s/$$"
echo MERGED
`, live, counts))

	facts := []plan.RunFact{}
	for i := 1; i <= planMaxLookups; i++ {
		facts = append(facts, plan.RunFact{
			RunID: fmt.Sprintf("20261025-%06d-aaaa", i), Repo: "acme/app",
			PRURL: fmt.Sprintf("https://github.com/acme/app/pull/%d", i),
		})
	}
	planMerges(context.Background(), facts, "acme/app", nil, func(string) {})

	b, err := os.ReadFile(counts)
	if err != nil {
		t.Fatalf("gh was never asked: %v", err)
	}
	counted := strings.Fields(string(b))
	if len(counted) != planMaxLookups {
		t.Fatalf("the fake gh ran %d times, want one per lookup, %d", len(counted), planMaxLookups)
	}
	widest := 0
	for _, field := range counted {
		n, err := strconv.Atoi(field)
		if err != nil {
			t.Fatalf("the fake gh counted %q: %v", field, err)
		}
		widest = max(widest, n)
	}
	if widest > planLookupWorkers {
		t.Errorf("gh was asked about %d pull requests at once, want at most %d: GitHub's secondary rate limits discourage concurrent requests", widest, planLookupWorkers)
	}
}

// statusTieredGraph is the graph the estimate tests read: two tasks of one tier
// in a chain, so the plan's path is both of them and the history behind a tier
// is the whole of what answers it.
const statusTieredGraph = `{
  "schema_version": 3,
  "plan": "a tiered plan",
  "nodes": [
    {"id": "A", "title": "first task", "tier": "small", "size": 2, "footprint": {"prediction": true, "paths": []}},
    {"id": "B", "title": "second task", "tier": "small", "size": 2, "footprint": {"prediction": true, "paths": []}}
  ],
  "edges": [
    {"task": "B", "needs": "A", "reason": "B reads what A writes"}
  ]
}`

// seedHistoryRun is one run of the repository's own history: a run that carries
// the tier, the mode and the cost a sample is drawn from and claims no plan
// task. It is not work on the plan — it is what the plan's tasks are estimated
// from.
func seedHistoryRun(t *testing.T, f *cloudFixture, id string, tr tier.Tier, minutes, usd float64) {
	t.Helper()
	seedPlanRun(t, f, id, "", historyRecord(tr, minutes, usd))
}

// TestPlanStatusPrintsEstimateLine: the read estimates the plan it has just
// joined, from the repository's own runs, and prints one line over it — every
// task of the plan, the collapsed ones among them, because a done task weighs
// nothing on the path and counts what it actually cost (D2722, D2723).
// Mutation caught: totalling the tasks a reader is shown, which would read a
// plan ready the moment its last task was done, and pricing a done task at its
// tier's estimate rather than at what it cost.
func TestPlanStatusPrintsEstimateLine(t *testing.T) {
	mergedGH(t)
	f := planStatusRig(t, statusTieredGraph)
	today := runDay()
	for i := range estimate.MinRuns {
		seedHistoryRun(t, f, fmt.Sprintf("%s-09000%d-aa0%d", today, i, i), tier.Small, 30, 2)
	}
	// A's own run, merged, so A is done. It is a run of another tier and mode,
	// so it is not also a sixth sample of the history the two tasks are
	// estimated from.
	start := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	seedPlanRun(t, f, today+"-120000-bbbb", "plan/A", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		PR:        &runstore.PRRef{Number: 1, URL: "https://github.com/acme/app/pull/1"},
		StartedAt: start, FinishedAt: &end,
		Tier: &runstore.TierRecord{Tier: tier.Medium}, Rigor: &runstore.RigorRecord{Level: rigor.Pro},
		Cost: &runstore.Cost{TotalUSD: 2.5},
	})

	human, _, err := execute(t, "plan", "status")
	if err != nil {
		t.Fatal(err)
	}
	want := "  ready in 30–30 min, $4.5–$4.5 (2 tasks; history for 2)\n"
	if !strings.Contains(human, want) {
		t.Errorf("the estimate line is not %q:\n%s", want, human)
	}

	// The listing is still the open work alone: the estimate is over the plan's
	// tasks, and the table is over the ones a reader asked for.
	got, _ := planStatusJSON(t)
	if len(got.Plans) != 1 || len(got.Plans[0].Nodes) != 1 || got.Plans[0].Nodes[0].ID != "B" {
		t.Errorf("plans = %+v, want the open task alone", got.Plans)
	}
}

// TestPlanStatusJSONHasEstimate: the estimate is one additive block on the plan
// it is about — every key the console already reads stays where it was, at the
// same depth — and an artifact older than the schema that carries a task's tier
// carries no block at all, which is what a screen reads as "no estimate here"
// rather than as a plan that is instantly ready and free (D2711, S3).
// Mutation caught: replacing the plan's document with the estimate, which would
// move every key a console reads today.
func TestPlanStatusJSONHasEstimate(t *testing.T) {
	f := planStatusRig(t, statusTieredGraph)
	writeCheckoutFile(t, checkoutDir(t), "docs/plans/old.graph.json", statusGraph)
	today := runDay()
	for i := range estimate.MinRuns {
		seedHistoryRun(t, f, fmt.Sprintf("%s-09000%d-aa0%d", today, i, i), tier.Small, 30, 2)
	}

	got, _ := planStatusJSON(t, "--all")
	if len(got.Plans) != 2 {
		t.Fatalf("plans = %+v, want the tiered one and the v2 one", got.Plans)
	}
	p := got.Plans[0]
	if p.ID != "plan" || p.Estimate == nil {
		t.Fatalf("plans[0] = %+v, want the tiered plan with its estimate", p)
	}
	// Both tasks are unanswered by a run of their own and answered by the
	// history: the path is the two of them, and the cap is the person's own
	// max_parallel (A6) rather than a default this read invented.
	if e := *p.Estimate; e.ReadyInMinutes != (estimate.Range{Low: 60, High: 60}) || e.MaxRunning != 2 {
		t.Errorf("estimate = %+v, want 60–60 minutes at the fixture's own cap of 2", e)
	}
	if p.Estimate.CostUSD == nil || *p.Estimate.CostUSD != (estimate.Range{Low: 4, High: 4}) || p.Estimate.CostUnknownTasks != 0 {
		t.Errorf("cost = %+v (%d unknown), want $4–$4 with nothing unknown", p.Estimate.CostUSD, p.Estimate.CostUnknownTasks)
	}
	if p.Estimate.ComputedAt.IsZero() {
		t.Error("the estimate carries no computed_at, so a screen cannot say how stale it is")
	}
	if len(p.Estimate.Nodes) != 2 || p.Estimate.Nodes[0].ID != "A" || p.Estimate.Nodes[0].Basis != estimate.BasisHistory {
		t.Errorf("nodes = %+v, want both tasks in the plan's own order, answered by the history", p.Estimate.Nodes)
	}

	out, _, err := execute(t, "plan", "status", "--json", "--all")
	if err != nil {
		t.Fatal(err)
	}
	var top struct {
		Plans []map[string]any `json:"plans"`
	}
	if err := json.Unmarshal([]byte(out), &top); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := []string{"artifact", "closed", "estimate", "id", "nodes", "open", "plan", "releases", "tasks"}
	if k := keysOf(t, top.Plans[0]); !reflect.DeepEqual(k, want) {
		t.Errorf("a plan's keys = %v, want the keys it always had and the estimate beside them", k)
	}
	est, ok := top.Plans[0]["estimate"].(map[string]any)
	if !ok {
		t.Fatalf("the plan's document carries an estimate of %v, not a block: %v",
			top.Plans[0]["estimate"], top.Plans[0])
	}
	if k := keysOf(t, est); !reflect.DeepEqual(k,
		[]string{"computed_at", "cost_usd", "max_running", "nodes", "ready_in_minutes"}) {
		t.Errorf("the estimate's keys = %v", k)
	}
	if got.Plans[1].Estimate != nil {
		t.Errorf("the v2 plan carries an estimate: %+v", got.Plans[1].Estimate)
	}
	for _, k := range keysOf(t, top.Plans[1]) {
		if k == "estimate" {
			t.Errorf("the v2 plan's document carries an estimate key: %v", top.Plans[1])
		}
	}
}

// planSummaryFake is planIndexFake plus the per-plan summaries C-PLANSUM
// declares: the reader a test points the window at when it wants the index to
// have folded summaries. A bare planIndexFake answers none for every plan --
// it is the stub's shape, not the fold's -- so a test about the summary path
// installs this one instead (installPlanSummaryIndex).
type planSummaryFake struct {
	*planIndexFake
	mu        sync.Mutex
	summaries map[string]runindex.PlanSummary
	// summaryCalls is every plan set Summaries was asked for, so a test can see
	// which plans the read asked the summaries about.
	summaryCalls [][]string
}

// Summaries answers the summaries the fold wrote, keyed by plan id. It returns
// the fake's own map and not a copy, so a read that wrote to it -- which only
// the fold may do (D3710) -- is caught by TestPlanStatusWindowWritesNothing.
func (f *planSummaryFake) Summaries(_ context.Context, plans []string) (map[string]runindex.PlanSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.summaryCalls = append(f.summaryCalls, append([]string(nil), plans...))
	return f.summaries, nil
}

// List serves the recent-entries range query -- a filter bounding the entry's
// own UpdatedAt and nothing else -- which a summary read makes to cover the
// runs the fold has not reached. It answers it the way the real reader does:
// every entry updated at or after the bound, in the index's order (updated_at
// descending, then the run id), and bounded by nothing else. The run's start is
// not the entry's sort key, so an entry updated after the bound is returned
// whatever its run id says -- which is why a read that came with the old
// start-clock bound is refused rather than answered as if it matched: this fake
// does not reimplement Filter.Since, and planIndexFake refuses it. Everything
// else goes to planIndexFake.List, whose own contract (one plan, one task or
// one pull request) still holds.
func (f *planSummaryFake) List(ctx context.Context, q runindex.Filter) (runindex.Page, error) {
	if q.UpdatedAfter.IsZero() {
		return f.planIndexFake.List(ctx, q)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	out := []runindex.Entry{}
	for _, e := range f.entries {
		if e.UpdatedAt.Before(q.UpdatedAfter) {
			continue
		}
		if len(q.Slugs) > 0 && !indexHasSlug(q.Slugs, e.Slug) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].RunID > out[j].RunID
	})
	return runindex.Page{Entries: out, IndexComplete: f.complete, FoldedThrough: f.folded}, nil
}

// installPlanSummaryIndex points the CLI's plan reads at a fresh fake index that
// keeps per-plan summaries, and returns it: installPlanIndex with the summaries
// the fold would have written.
func installPlanSummaryIndex(t *testing.T) *planSummaryFake {
	t.Helper()
	idx := &planSummaryFake{planIndexFake: newPlanIndexFake(), summaries: map[string]runindex.PlanSummary{}}
	prevReader, prevIndex := runIndexReader, planIndex
	planIndex, runIndexReader = idx.planIndexFake, func(context.Context, *cloudEnv) (runindex.Reader, error) { return idx, nil }
	t.Cleanup(func() { planIndex, runIndexReader = prevIndex, prevReader })
	return idx
}

// seedSummary writes one plan's summary, as the fold would: the moment it was
// last written and the latest run of each plan task it names, keyed by the plan
// task id a launch recorded.
func seedSummary(t *testing.T, f *planSummaryFake, id string, updated time.Time, latest map[string]runindex.TaskLatest) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.summaries[id] = runindex.PlanSummary{Plan: id, UpdatedAt: updated, Tasks: latest}
}

// summaryOf is one plan's summary as the fake holds it, for a test that reads
// it back after the command ran.
func summaryOf(f *planSummaryFake, id string) (runindex.PlanSummary, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.summaries[id], len(f.summaries)
}

// summaryQueries is every plan set Summaries was asked for, in the order it was
// asked, which is what a test that counts the window's summary reads reads.
func (f *planSummaryFake) summaryQueries() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.summaryCalls...)
}

// TestWindowRecentEntryBeatsSummary: the window reads the per-plan summaries and
// then one range query over the entries updated after the oldest summary, which
// are laid over it, so a run the fold has not reached shows and a plan with one
// is never quiet (D3710). The summary says the plan's task finished long ago;
// the index carries a run of the plan that finished after the summary folded,
// and the window counts it rather than folding the plan away.
//
// The run's id is older than the summary's own moment and its record is newer:
// the run started before the plan folded and finished after it. A bound on the
// run's start -- Filter.Since, which is what "after the last fold" is not --
// would miss exactly this row, and the fake refuses such a bound rather than
// answering it (C-INDEX: Since is a run's start, not UpdatedAt). Mutation
// caught: reading the summaries alone, which would fold the dormant plan away
// and never show the run that beats it.
func TestWindowRecentEntryBeatsSummary(t *testing.T) {
	mergedGH(t)
	planStatusRig(t, statusGraphOne)
	idx := installPlanSummaryIndex(t)

	old := time.Now().UTC().Add(-30 * 24 * time.Hour)
	oldRun := old.Format("20060102") + "-090000-aaaa"
	seedSummary(t, idx, "plan", old, map[string]runindex.TaskLatest{
		"plan/R": {RunID: oldRun, State: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, PR: 5, At: old},
	})
	// A run launched before the summary folded and finished after it: a run id
	// older than the summary's moment, and a record an hour old. It is in the
	// index and in no summary, which is the gap the recent-entries query covers.
	started := old.Add(-10 * 24 * time.Hour)
	finished := time.Now().UTC().Add(-time.Hour)
	seedIndexRun(t, started.Format("20060102")+"-080000-cccc", "plan/R", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		StartedAt: started, FinishedAt: &finished,
	})

	got, _ := planWindowJSON(t, "--window")
	if got.Quiet != nil {
		t.Fatalf("quiet = %+v, want none: a plan with a run finished an hour ago is never quiet", got.Quiet)
	}
	if len(got.Plans) != 1 {
		t.Fatalf("plans = %+v, want the plan the recent run keeps on the screen", got.Plans)
	}
	if p := got.Plans[0]; p.DoneCount != 1 || len(p.Nodes) != 0 {
		t.Errorf("plan = %+v, want the done task counted: the recent entry beats the summary", p)
	}
	// The plan was read from its summary: no per-plan query was made for it, only
	// the one recent-entries query, and that query is bounded by the oldest
	// summary's own moment and not by a run's start.
	byPlan, recent := 0, 0
	for _, q := range planIndexFakeFor(t).planIndexQueries() {
		if q.PlanPrefix != "" {
			byPlan++
		}
		if !q.UpdatedAfter.IsZero() {
			recent++
			if !q.UpdatedAfter.Equal(old) {
				t.Errorf("the recent query is bounded at %v, want the oldest summary's %v", q.UpdatedAfter, old)
			}
		}
	}
	if byPlan != 0 || recent != 1 {
		t.Errorf("the read made %d per-plan and %d recent-entries queries, want 0 and 1", byPlan, recent)
	}
}

// TestWindowRecentEntryReplacesAStaleSummary: a summary folded a run as running
// and the index has updated it since -- the run finished ready. The window lays
// the newer entry over the summary, so the task reads done rather than the
// running the summary still holds (D3710's "laid over the summaries"). Mutation
// caught: keeping the first entry per run id, which shows the stale summary.
func TestWindowRecentEntryReplacesAStaleSummary(t *testing.T) {
	mergedGH(t)
	planStatusRig(t, statusGraphOne)
	idx := installPlanSummaryIndex(t)

	id := runDay() + "-090000-aaaa"
	summaryAt := time.Now().UTC().Add(-30 * time.Minute)
	seedSummary(t, idx, "plan", summaryAt, map[string]runindex.TaskLatest{
		"plan/R": {RunID: id, State: runstore.StatusRunning, At: summaryAt.Add(-30 * time.Minute)},
	})
	finished := time.Now().UTC().Add(-10 * time.Minute)
	seedIndexRun(t, id, "plan/R", &runstore.Record{
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, FinishedAt: &finished,
		PR: &runstore.PRRef{Number: 7},
	})

	got, _ := planWindowJSON(t, "--window")
	if got.Quiet != nil {
		t.Fatalf("quiet = %+v, want none: a plan with a run finished ten minutes ago is never quiet", got.Quiet)
	}
	if len(got.Plans) != 1 {
		t.Fatalf("plans = %+v, want the one plan", got.Plans)
	}
	if p := got.Plans[0]; p.DoneCount != 1 || len(p.Nodes) != 0 {
		t.Errorf("plan = %+v, want the finished run counted done: the index entry is newer than the summary's running", p)
	}
}

// TestWindowRecentEntriesBoundedByTheSummary: the recent-entries read is bounded
// by the oldest summary's own moment, so a long history of plan-task runs costs
// the same one query as a short one and none of the old runs is read -- the F26
// cost D3710 exists to remove. Mutation caught: an unbounded read (the plan task
// range), which walks every plan run the repository has ever had.
func TestWindowRecentEntriesBoundedByTheSummary(t *testing.T) {
	mergedGH(t)
	planStatusRig(t, statusGraphOne)
	idx := installPlanSummaryIndex(t)

	old := time.Now().UTC().Add(-30 * 24 * time.Hour)
	seedSummary(t, idx, "plan", old, map[string]runindex.TaskLatest{
		"plan/R": {RunID: old.Format("20060102") + "-090000-aaaa", State: runstore.StatusSucceeded,
			Outcome: runstore.OutcomeReady, PR: 5, At: old},
	})
	// Four hundred plan-task runs, every one older than the summary.
	for i := 0; i < 400; i++ {
		at := old.Add(-time.Duration(i+1) * time.Minute)
		seedIndexRun(t, at.Format("20060102-150405")+"-aaaa", "plan/R", &runstore.Record{
			Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, FinishedAt: &at,
		})
	}

	got, _ := planWindowJSON(t, "--window")
	if got.Quiet == nil || got.Quiet.Count != 1 {
		t.Fatalf("quiet = %+v, want the plan folded: no run is newer than the summary", got.Quiet)
	}
	byPlan, recent := 0, 0
	for _, q := range planIndexFakeFor(t).planIndexQueries() {
		if q.PlanPrefix != "" {
			byPlan++
		}
		if !q.UpdatedAfter.IsZero() {
			recent++
			if !q.UpdatedAfter.Equal(old) {
				t.Errorf("the recent query is bounded at %v, want the oldest summary's %v", q.UpdatedAfter, old)
			}
		}
	}
	if byPlan != 0 || recent != 1 {
		t.Errorf("the read made %d per-plan and %d recent-entries queries over 400 old runs, want 0 and 1", byPlan, recent)
	}
}

// TestPlanStatusWindowWritesNothing: the window reads the index and writes none
// of it. plan status is not the fold -- only the fold writes a summary, in the
// same leased write that folds a run (D3710) -- so a read that rewrote a
// summary, or made one for a plan the fold had not reached, would be a second,
// unleased writer. Mutation caught: a read that backfilled or refreshed a
// summary as it went.
func TestPlanStatusWindowWritesNothing(t *testing.T) {
	mergedGH(t)
	planStatusRig(t, statusGraphOne)
	idx := installPlanSummaryIndex(t)
	now := time.Now().UTC()
	seedSummary(t, idx, "plan", now, map[string]runindex.TaskLatest{
		"plan/R": {RunID: runDay() + "-090000-aaaa", State: runstore.StatusSucceeded,
			Outcome: runstore.OutcomeReady, PR: 5, At: now},
	})
	before, count := summaryOf(idx, "plan")

	first, _ := planWindowJSON(t, "--window")
	second, _ := planWindowJSON(t, "--window")

	after, count2 := summaryOf(idx, "plan")
	if !reflect.DeepEqual(after, before) {
		t.Errorf("the read changed the plan's summary:\n got %+v\nwant %+v", after, before)
	}
	if count2 != count {
		t.Errorf("the read wrote %d summaries, want the %d the fold left", count2, count)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("the same read twice gave two windows:\n got %+v\nwant %+v", second, first)
	}
}

// A Bitbucket pull request of another repository is never looked up, and one
// of this repository is read through the option.
func TestPlanMergesReadsOnlyThisRepositorysBitbucketPRs(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	stub := func(_ context.Context, ws, name string, _ int) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, ws+"/"+name)
		return "merged", nil
	}
	other, own := "https://bitbucket.org/other/app/pull-requests/1", "https://bitbucket.org/acme/app/pull-requests/2"
	facts := []plan.RunFact{
		{RunID: "20261025-000002-aaaa", Repo: "acme/app", PRURL: other},
		{RunID: "20261025-000001-aaaa", Repo: "acme/app", PRURL: own},
	}
	merge := planMerges(context.Background(), facts, "acme/app", stub, func(string) {})
	if !reflect.DeepEqual(asked, []string{"acme/app"}) {
		t.Errorf("the option was asked for %v, want only acme/app", asked)
	}
	if m, k := merge(other); m || k {
		t.Errorf("other/app = merged %v, known %v, want unknown", m, k)
	}
	if m, k := merge(own); !m || !k {
		t.Errorf("acme/app = merged %v, known %v, want merged and known", m, k)
	}
}
