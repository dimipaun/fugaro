package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func submitBrief(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// taskRun runs one of the four with --json and holds its document to the schema.
func taskRun(t *testing.T, args ...string) orchestratorTaskDoc {
	t.Helper()
	out, _, err := runOrchestrator(t, "", append(append([]string{"orchestrator"}, args...), "--json")...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc orchestratorTaskDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// taskSays runs one of the four and holds each line it says to one short line.
func taskSays(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, _, err := runOrchestrator(t, "", append([]string{"orchestrator"}, args...)...)
	said := out
	if err != nil {
		said = err.Error()
	}
	for line := range strings.Lines(said) {
		if utf8.RuneCountInString(strings.TrimSpace(line)) > 140 {
			t.Errorf("%v says a line over 140 characters: %s", args, line)
		}
	}
	return out, err
}

func storedShard(t *testing.T, f *budgetFixture, path string) orchestrator.State {
	t.Helper()
	raw, err := json.Marshal(f.db.Value(path))
	if err != nil {
		t.Fatal(err)
	}
	s, err := orchestrator.DecodeState(raw)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func demoPlanPath(t *testing.T) string {
	t.Helper()
	path, err := orchestrator.PathPlan(orchestratorTestID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOrchestratorSubmitTwiceIsOneItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	backlog := orchestratorPath(t, orchestrator.BacklogNode)
	brief := submitBrief(t, "# Task: Add the endpoint\n\nDo it.\n")
	submit := []string{"submit", brief, "--repo", "acme/repo"}

	first := taskRun(t, submit...)
	if !first.Changed || !first.Approved || first.Phase != "queued" || first.Node != orchestrator.BacklogNode || first.Item == "" {
		t.Fatalf("the first submit says %+v", first)
	}
	w, ok := storedShard(t, f, backlog).Item(first.Item)
	if !ok || w.Title != "Add the endpoint" || w.Repo != "acme/repo" || w.Approved == nil || w.Approved.By != orchestratorPerson {
		t.Fatalf("the backlog holds %+v", w)
	}

	// The host's spelling and the editor's line ends are not another task.
	again := taskRun(t, "submit", submitBrief(t, "# Task: Add the endpoint\r\n\r\nDo it."), "--repo", "Acme/Repo")
	if again.Changed || again.Item != first.Item || !again.Approved {
		t.Errorf("the second submit says %+v", again)
	}
	if out, err := taskSays(t, submit...); err != nil || !strings.Contains(out, "already submitted: it is queued, approved by "+orchestratorPerson) {
		t.Errorf("the repeat says (%v)\n%s", err, out)
	}
	if other := taskRun(t, "submit", brief, "--repo", "acme/other"); other.Item == first.Item || !other.Changed {
		t.Errorf("another repository's task is %+v", other)
	}
	if n := len(storedShard(t, f, backlog).WorkItems); n != 2 {
		t.Errorf("the backlog holds %d items, want 2", n)
	}

	// An item whose approval was taken back stays so, and the command says how to give it.
	if _, err := taskSays(t, "unapprove", first.Item, "--backlog"); err != nil {
		t.Fatal(err)
	}
	if out, err := taskSays(t, submit...); err != nil || !strings.Contains(out, "not approved") || !strings.Contains(out, "approve "+first.Item+" --backlog") {
		t.Errorf("an unapproved repeat says (%v)\n%s", err, out)
	}
}

// Two machines read the backlog before either has written it.
func TestOrchestratorSubmitTwiceAtTheSameMoment(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	backlog := orchestratorPath(t, orchestrator.BacklogNode)
	brief := submitBrief(t, "# Task: Add the endpoint\n")
	var other orchestratorTaskDoc
	budgetTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, backlog) {
			budgetTransport = nil
			other = taskRun(t, "submit", brief, "--repo", "acme/repo")
		}
		return http.DefaultTransport.RoundTrip(r)
	})
	t.Cleanup(func() { budgetTransport = nil })
	mine := taskRun(t, "submit", brief, "--repo", "acme/repo")
	if !other.Changed || mine.Changed || mine.Item != other.Item {
		t.Errorf("one machine says %+v and the other %+v", other, mine)
	}
	if s := storedShard(t, f, backlog); len(s.WorkItems) != 1 || s.Rev != 1 {
		t.Errorf("the backlog holds %d items at revision %d", len(s.WorkItems), s.Rev)
	}
}

func TestOrchestratorSubmitTwiceDoesNotReopenAFinishedItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	backlog := orchestratorPath(t, orchestrator.BacklogNode)
	brief := submitBrief(t, "# Task: Add the endpoint\n")
	id := taskRun(t, "submit", brief, "--repo", "acme/repo").Item

	done := shardItem(id, "Add the endpoint", "small")
	done.Phase = orchestrator.PhaseDone
	seedOrchestratorShard(t, f, backlog, done)
	if got := taskRun(t, "submit", brief, "--repo", "acme/repo"); got.Changed || got.Phase != "done" {
		t.Errorf("a finished item: %+v", got)
	}
	if out, err := taskSays(t, "submit", brief, "--repo", "acme/repo"); err != nil || !strings.Contains(out, "is done: change the brief") {
		t.Errorf("a finished item says (%v)\n%s", err, out)
	}

	s := storedShard(t, f, backlog)
	s.WorkItems, s.Archived = nil, []orchestrator.Archived{{ID: id, Outcome: "merged", At: orchestratorTestNow}}
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(backlog, json.RawMessage(raw))
	if got := taskRun(t, "submit", brief, "--repo", "acme/repo"); got.Changed || got.Item != id || got.Phase != phaseArchived {
		t.Errorf("an archived item: %+v", got)
	}
}

// A full backlog drops an ended item and its archive line; the log still knows it.
func TestOrchestratorSubmitTwiceAfterTheBacklogForgot(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	backlog := orchestratorPath(t, orchestrator.BacklogNode)
	brief := submitBrief(t, "# Task: Add the endpoint\n")
	id := taskRun(t, "submit", brief, "--repo", "acme/repo").Item
	seedOrchestratorShard(t, f, backlog, shardItem("other", "Another task", "small"))
	if got := taskRun(t, "submit", brief, "--repo", "acme/repo"); got.Changed || got.Item != id || got.Phase != phaseArchived {
		t.Errorf("a forgotten item: %+v", got)
	}
	if out, err := taskSays(t, "submit", brief, "--repo", "acme/repo"); err != nil || !strings.Contains(out, "has ended (no longer kept)") {
		t.Errorf("a forgotten item says (%v)\n%s", err, out)
	}
}

// An item names the recipe its repository's fugaro.yaml does.
func TestFiledItemsTakeTheRepositorysRecipe(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	dir := planImportCheckout(t, planImportGraph, planImportPlanMD)
	testutil.WriteFiles(t, dir, map[string]string{"fugaro.yaml": publishFilePinsHere(t,
		"version: 1\nproject: aurora\ngit: { provider: github }\nagent: { recipe: thorough }\nworkflows:\n  web: { commands: { build: sh build.sh, test: sh test.sh } }\n")})
	t.Chdir(dir)
	if out, err := taskSays(t, "submit", submitBrief(t, "# Task: Add the endpoint\n")); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := runOrchestrator(t, "", "backlog", "add", "--title", "Left open"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, _, err := runOrchestrator(t, "", "orchestrator", "import", "--plan", "docs/demo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	items := append(storedShard(t, f, orchestratorPath(t, orchestrator.BacklogNode)).WorkItems, storedPlanState(t, f, "demo").WorkItems...)
	if len(items) != 5 {
		t.Fatalf("%d items, want 5", len(items))
	}
	for _, w := range items {
		if w.Recipe != "thorough" {
			t.Errorf("%s names the recipe %s", w.ID, w.Recipe)
		}
	}
}

func TestOrchestratorSubmitTwiceNeedsATitle(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	for _, text := range []string{"Add the endpoint\n", "# Task:\nDo it.\n"} {
		if _, err := taskSays(t, "submit", submitBrief(t, text), "--repo", "acme/repo"); err == nil || !strings.Contains(err.Error(), "# Task:") {
			t.Errorf("%q: %v", text, err)
		}
	}
	if f.db.Value(orchestratorPath(t, orchestrator.BacklogNode)) != nil {
		t.Error("a brief with no title was filed")
	}
}

func TestOrchestratorPauseResumeReachesEveryNode(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	seedOrchestratorState(t, f, workItemUpsert("mine", "Mine"), workItemUpsert("both", "Both"))
	planned := shardItem("T1", "Planned", "small")
	planned.Spec, planned.PlanTask = "demo", "demo/T1"
	planned.Approved = &orchestrator.Approval{By: orchestratorPerson, At: orchestratorTestNow,
		SpecDigest: orchestrator.SpecDigest(planned), Attempts: orchestrator.ApprovalAttempts}
	seedOrchestratorShard(t, f, demoPlanPath(t), planned, shardItem("both", "Both", "small"))
	backlog := orchestratorPath(t, orchestrator.BacklogNode)
	finished := shardItem("over", "Over", "small")
	finished.Phase = orchestrator.PhaseDone
	seedOrchestratorShard(t, f, backlog, shardItem("20260101-01", "Filed", "small"), finished)

	for _, tc := range []struct{ name, id, node, path string }{
		{"mine", "mine", "state", orchestratorPath(t, orchestrator.StateNode)},
		{"T1", "T1", "demo", demoPlanPath(t)},
		{"demo/T1", "T1", "demo", demoPlanPath(t)},
		{"20260101-01", "20260101-01", "backlog", backlog},
	} {
		if got := taskRun(t, "pause", tc.name); got.Item != tc.id || got.Node != tc.node || !got.Held || !got.Changed {
			t.Errorf("pause %s: %+v", tc.name, got)
		}
		if !storedShard(t, f, tc.path).Holds(tc.id) {
			t.Errorf("%s is not held", tc.name)
		}
		if got := taskRun(t, "pause", tc.name); !got.Held || got.Changed {
			t.Errorf("a second pause of %s: %+v", tc.name, got)
		}
		if got := taskRun(t, "resume", tc.name); got.Held || !got.Changed {
			t.Errorf("resume %s: %+v", tc.name, got)
		}
		if storedShard(t, f, tc.path).Holds(tc.id) {
			t.Errorf("%s is still held", tc.name)
		}
	}
	if w, _ := storedShard(t, f, demoPlanPath(t)).Item("T1"); w.Approved == nil {
		t.Error("a pause took the approval back")
	}

	if _, err := taskSays(t, "pause", "both"); err == nil || !strings.Contains(err.Error(), "--plan") {
		t.Errorf("an id two nodes carry: %v", err)
	}
	if got := taskRun(t, "pause", "both", "--plan", "demo"); got.Node != "demo" {
		t.Errorf("--plan chose %+v", got)
	}
	for _, name := range []string{"nope", "over"} {
		if _, err := taskSays(t, "pause", name); err == nil {
			t.Errorf("pause %s returned success", name)
		}
	}
	if out, err := taskSays(t, "events"); err != nil || !strings.Contains(out, "paused") || !strings.Contains(out, "resumed") {
		t.Errorf("the log does not say so (%v):\n%s", err, out)
	}
}

func TestOrchestratorPauseResumePassesOverAnUnreadableNode(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	seedOrchestratorState(t, f, workItemUpsert("mine", "Mine"), workItemUpsert("both", "Both"))
	seedOrchestratorShard(t, f, demoPlanPath(t), shardItem("T1", "Planned", "small"), shardItem("both", "Both", "small"))
	broken, err := orchestrator.PathPlan(orchestratorTestID, "broken")
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(broken, map[string]any{"schema_version": "x"})
	for _, name := range []string{"mine", "T1"} {
		if got := taskRun(t, "pause", name); !got.Held {
			t.Errorf("pause %s: %+v", name, got)
		}
		if got := taskRun(t, "resume", name); got.Held {
			t.Errorf("resume %s: %+v", name, got)
		}
	}
	if _, _, err := runOrchestrator(t, "", "orchestrator", "pause", "nope"); err == nil || !strings.Contains(err.Error(), "broken could not be") {
		t.Errorf("an item no readable node has: %v", err)
	}
	if _, err := taskSays(t, "pause", "both"); err == nil || !strings.Contains(err.Error(), "--plan") {
		t.Errorf("an id two nodes carry: %v", err)
	}
}

func TestOrchestratorPauseResumeLeavesARunGoing(t *testing.T) {
	f := newOrchestratorFixture(t)
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(strings.Replace(
		residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun}), `"agent_id":"aurora"`, `"agent_id":"`+orchestratorTestID+`"`, 1)))
	out, err := taskSays(t, "pause", "wi-1")
	if err != nil || !strings.Contains(out, "wi-1 is paused\n") || !strings.Contains(out, "fugaro cancel "+residentLaunchRun) {
		t.Errorf("pausing a running item says (%v)\n%s", err, out)
	}
	if w, _ := storedOrchestratorState(t, f).Item("wi-1"); w.Phase != orchestrator.PhaseRunning {
		t.Errorf("the item is %s", w.Phase)
	}
}

// landTaskFixture is a plan's item in review, whose ready pull request waits for
// a person under the manual policy.
type landTaskFixture struct {
	*landFixture
	nodes *budgetFixture
}

func newLandTaskFixture(t *testing.T) *landTaskFixture {
	t.Helper()
	lf := newLandFixture(t)
	clearAgentMarkers(t)
	asPerson(t)
	lf.policy(t, "manual", "")
	old := openLandProvider
	openLandProvider = func(*cloudEnv) gitprov.Opener { return gitprov.Static(landBot{lf.prov}) }
	t.Cleanup(func() { openLandProvider = old })
	f := &landTaskFixture{landFixture: lf, nodes: &budgetFixture{db: lf.db}}

	w := shardItem("T1", "Planned", "small")
	w.Repo, w.Spec, w.PlanTask, w.Phase, w.RunID, w.Attempts = "acme/app", "demo", "demo/T1", orchestrator.PhaseReview, triageRunID, 1
	at := orchestratorTestNow.Add(-2 * time.Hour)
	w.Approved = &orchestrator.Approval{By: orchestratorPerson, At: at, SpecDigest: orchestrator.SpecDigest(w), Attempts: orchestrator.ApprovalAttempts}
	raw, err := orchestrator.EncodeState(orchestrator.State{
		SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		WorkItems: []orchestrator.WorkItem{w},
		Intents: []orchestrator.Intent{{ID: "T1:1", RunID: triageRunID, SpecDigest: orchestrator.SpecDigest(w), ApprovalAt: at, At: at,
			Outcome: orchestrator.OutcomeSucceeded, Kind: orchestrator.IntentRun, Base: "main"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	lf.db.Set(demoPlanPath(t), json.RawMessage(raw))
	return f
}

func (f *landTaskFixture) word(t *testing.T) *orchestrator.LandWord {
	t.Helper()
	w, _ := storedShard(t, f.nodes, demoPlanPath(t)).Item("T1")
	return w.Land
}

func TestLandReachesAPlanItem(t *testing.T) {
	f := newLandTaskFixture(t)
	head := f.prov.State.LandReads[triageHeadSHA]
	head.Conflict, head.Reviews, head.PathsComplete = gitprov.LandConflictNone, gitprov.LandReviewsNoneMissing, true
	f.prov.State.LandReads[triageHeadSHA] = head
	f.prov.State.PRs[0].AuthorID = "42"

	got := taskRun(t, "land", "demo/T1")
	if got.Item != "T1" || got.Node != "demo" || got.PullRequest != triagePRNumber || got.HeadSHA != triageHeadSHA || got.Gate != string(orchestrator.LandNow) {
		t.Errorf("land says %+v", got)
	}
	if l := f.word(t); l == nil || l.By != orchestratorPerson || l.HeadSHA != triageHeadSHA || l.At.IsZero() {
		t.Fatalf("the item carries %+v", l)
	}
	if merged := f.prov.State.PRs[0].State; merged != gitprov.PROpen {
		t.Errorf("the command left the pull request %s", merged)
	}
	out, err := taskSays(t, "land", "T1")
	if err != nil || !strings.Contains(out, fmt.Sprintf("pull request #%d at %s", triagePRNumber, shortSha(triageHeadSHA))) || !strings.Contains(out, "Every gate passes") {
		t.Errorf("land says (%v)\n%s", err, out)
	}

	// Another gate still holds it, and a pause wins over the word.
	head.Checks, head.ChecksMoving = gitprov.LandChecksPending, true
	f.prov.State.LandReads[triageHeadSHA] = head
	if out, err := taskSays(t, "land", "T1"); err != nil || !strings.Contains(out, "checks are still running") {
		t.Errorf("with checks running land says (%v)\n%s", err, out)
	}
	taskRun(t, "pause", "T1")
	if got := taskRun(t, "land", "T1"); !got.Held || got.Gate != string(orchestrator.LandWait) || !strings.Contains(got.Reason, "paused") {
		t.Errorf("a paused item says %+v", got)
	}
}

func TestOrchestratorLandIsThePersonsWord(t *testing.T) {
	refused := func(t *testing.T, f *landTaskFixture, want string) {
		t.Helper()
		if _, err := taskSays(t, "land", "T1"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("land answered %v, want %q", err, want)
		}
		if l := f.word(t); l != nil {
			t.Errorf("the word was stored: %+v", l)
		}
	}
	t.Run("not in an agent's session", func(t *testing.T) {
		f := newLandTaskFixture(t)
		t.Setenv("CLAUDECODE", "1")
		refused(t, f, "only a person")
	})
	t.Run("not at version 9", func(t *testing.T) {
		f := newLandTaskFixture(t)
		s := storedShard(t, f.nodes, demoPlanPath(t))
		s.SchemaVersion = 9
		s.Intents[0].Kind, s.Intents[0].Base = "", ""
		raw, err := orchestrator.EncodeState(s)
		if err != nil {
			t.Fatal(err)
		}
		f.db.Set(orchestrator.RaisedPath, 9)
		f.db.Set(demoPlanPath(t), json.RawMessage(raw))
		refused(t, f, "fugaro update")
	})
	t.Run("not for a merged pull request", func(t *testing.T) {
		f := newLandTaskFixture(t)
		f.prov.State.PRs[0].State = gitprov.PRMerged
		refused(t, f, "merged")
	})
	t.Run("not when another run took the item meanwhile", func(t *testing.T) {
		f := newLandTaskFixture(t)
		s := storedShard(t, f.nodes, demoPlanPath(t))
		next := s.Intents[0]
		next.ID, next.RunID = "T1:2", residentLaunchRun
		s.Intents, s.Rev = append(s.Intents, next), s.Rev+1
		s.WorkItems[0].RunID, s.WorkItems[0].Attempts = next.RunID, 2
		raw, err := orchestrator.EncodeState(s)
		if err != nil {
			t.Fatal(err)
		}
		budgetTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPut && strings.Contains(r.URL.Path, demoPlanPath(t)) {
				budgetTransport = nil
				f.db.Set(demoPlanPath(t), json.RawMessage(raw))
			}
			return http.DefaultTransport.RoundTrip(r)
		})
		t.Cleanup(func() { budgetTransport = nil })
		refused(t, f, "another run has worked on T1")
	})
	t.Run("for the commit the pull request is at", func(t *testing.T) {
		f := newLandTaskFixture(t)
		later := strings.Repeat("c", 40)
		f.prov.State.PRs[0].Head = later
		if got := taskRun(t, "land", "T1"); got.HeadSHA != later || got.Gate != string(orchestrator.LandNeedsPerson) {
			t.Errorf("land says %+v", got)
		}
		if l := f.word(t); l == nil || l.HeadSHA != later {
			t.Errorf("the word is %+v", l)
		}
	})
}

// The layer under every command refuses it, whatever the session is.
func TestPatchRefusesTheWordFromAnAgent(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	w := shardItem("wi-1", "In review", "small")
	w.Phase = orchestrator.PhaseReview
	path := orchestratorPath(t, orchestrator.StateNode)
	seedOrchestratorShard(t, f, path, w)
	op := orchestrator.Op{Op: orchestrator.OpWorkItemLand, Land: &orchestrator.LandOp{ID: "wi-1", HeadSHA: triageHeadSHA}}
	doc := patchFile(t, patchDoc(t, 0, op))

	for _, marker := range []string{"", "1"} {
		clearAgentMarkers(t)
		t.Setenv("CLAUDECODE", marker)
		for _, verb := range []string{"patch", "import"} {
			if _, _, err := runOrchestrator(t, "", "orchestrator", verb, "-f", doc); err == nil || !strings.Contains(err.Error(), "only a person") {
				t.Errorf("%s with the marker %q answered %v", verb, marker, err)
			}
		}
	}
	s := storedShard(t, f, path)
	for _, class := range orchestrator.Classes {
		next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: []orchestrator.Op{op}},
			orchestrator.Actor{Class: class, Name: orchestratorPerson, Now: orchestratorTestNow})
		got, _ := next.Item("wi-1")
		if stored := err == nil && got.Land != nil; stored != (class == orchestrator.Person) {
			t.Errorf("a %s: stored %v, %v", class, stored, err)
		}
	}
	if got, _ := s.Item("wi-1"); got.Land != nil {
		t.Errorf("a document stored the word: %+v", got.Land)
	}
}
