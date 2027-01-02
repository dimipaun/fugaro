package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestApproveCommand(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	client := workItemUpsert("add-client", "Add the client")
	client.WorkItem.DependsOn = &[]string{"add-endpoint"}
	client.WorkItem.Brief = strPtr("one\ntwo\nthree\nfour\nfive\nsix")
	seedOrchestratorState(t, f, workItemUpsert("add-endpoint", "Add the endpoint"), client)
	approved := func(id string) *orchestrator.Approval {
		t.Helper()
		w, ok := storedOrchestratorState(t, f).Item(id)
		if !ok {
			t.Fatalf("the queue lost %s", id)
		}
		return w.Approved
	}
	run := func(args ...string) string {
		t.Helper()
		out, _, err := runOrchestrator(t, "", append([]string{"orchestrator"}, args...)...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return out
	}

	if out := run("state"); !strings.Contains(out, "add-client waits for approval: fugaro orchestrator approve add-client\n") {
		t.Errorf("the state does not print the command beside a waiting item:\n%s", out)
	}
	if out := run("approve"); !strings.Contains(out, "2 items wait for approval") || !strings.Contains(out, "  fugaro orchestrator approve add-endpoint\n") {
		t.Errorf("the list is\n%s", out)
	}
	if out := run("approve", "--dry-run", "add-client"); !strings.Contains(out, "six") || !strings.Contains(out, "nothing was approved") {
		t.Errorf("the dry run is\n%s", out)
	}
	if approved("add-endpoint") != nil || approved("add-client") != nil {
		t.Fatal("a list or a dry run approved an item")
	}

	// One name that is wrong approves none of them.
	if _, _, err := runOrchestrator(t, "", "orchestrator", "approve", "add-client", "nope"); err == nil || approved("add-client") != nil {
		t.Fatalf("a wrong name: err %v, approval %+v", err, approved("add-client"))
	}

	out := run("approve", "add-endpoint", "add-client", "add-client")
	for _, want := range []string{"approved add-endpoint: Add the endpoint\n", "acme/repo, queued\n", "five", "\nadd-client waits for add-endpoint\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("the approval does not say %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "only the start of the brief: fugaro orchestrator approve add-client --dry-run prints it all\n") ||
		strings.Contains(out, "approve add-endpoint --dry-run") {
		t.Errorf("the cut brief, and only it, does not say where the rest is:\n%s", out)
	}
	if strings.Contains(out, "six") {
		t.Errorf("the approval prints more than the brief's start:\n%s", out)
	}
	for _, id := range []string{"add-endpoint", "add-client"} {
		if a := approved(id); a == nil || a.By != orchestratorPerson {
			t.Fatalf("%s carries %+v", id, a)
		}
	}
	if out := run("approve"); out != "no item waits for approval\n" {
		t.Errorf("with everything approved the list is\n%s", out)
	}

	run("unapprove", "add-client")
	if approved("add-client") != nil || approved("add-endpoint") == nil {
		t.Error("unapprove did not take back the one approval it was given")
	}
	if _, _, err := runOrchestrator(t, "", "orchestrator", "unapprove", "add-client"); err == nil {
		t.Error("taking back an approval that is not there returned success")
	}
	if out := run("events"); !strings.Contains(out, "no longer approved") {
		t.Errorf("the log does not say the approval was taken back:\n%s", out)
	}
}

// The bare list reads every node, and its lines run as printed.
func TestApproveReachesPlansAndTheBacklog(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	seedOrchestratorState(t, f, workItemUpsert("mine", "Mine"))
	planPath, err := orchestrator.PathPlan(orchestratorTestID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	theirs := func(id string) orchestrator.WorkItem {
		w := shardItem(id, id, "small")
		w.Approved = &orchestrator.Approval{By: "ana@example.com", At: orchestratorTestNow,
			SpecDigest: orchestrator.SpecDigest(w), Attempts: orchestrator.ApprovalAttempts}
		return w
	}
	planned := shardItem("t1", "Planned", "small")
	planned.Spec = "demo"
	planned.Phase, planned.Note = orchestrator.PhaseBlocked, "why it stopped"
	moved := theirs("t2")
	seedOrchestratorShard(t, f, planPath, planned, moved)
	filed := orchestratorPath(t, orchestrator.BacklogNode)
	seedOrchestratorShard(t, f, filed, shardItem("20260101-01", "Filed", "small"), theirs("20260101-02"))

	if out, _, err := runOrchestrator(t, "", "orchestrator", "approve"); err != nil || !strings.Contains(out, "  note: why it stopped\n  fugaro orchestrator approve t1 --plan demo\n") {
		t.Errorf("the list does not say why t1 is blocked (%v):\n%s", err, out)
	}
	out, _, err := runOrchestrator(t, "", "orchestrator", "approve", "--json")
	if err != nil {
		t.Fatal(err)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc orchestratorApprovalsDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	// A teammate's approval waits in this person's plan, and not in the
	// backlog every daemon works.
	want := []string{
		"fugaro orchestrator approve mine",
		"fugaro orchestrator approve t1 --plan demo",
		"fugaro orchestrator approve t2 --plan demo",
		"fugaro orchestrator approve 20260101-01 --backlog",
	}
	var got []string
	for _, it := range doc.Items {
		got = append(got, it.Command)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the list names\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, line := range want {
		if out, _, err := runOrchestrator(t, "", strings.Fields(line)[1:]...); err != nil {
			t.Fatalf("%s: %v\n%s", line, err, out)
		}
	}
	if out, _, err := runOrchestrator(t, "", "orchestrator", "approve"); err != nil || out != "no item waits for approval\n" {
		t.Fatalf("after every line ran: %v\n%s", err, out)
	}
}

func TestUnapproveRefusesAStartedItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(strings.Replace(
		residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun}), `"agent_id":"aurora"`, `"agent_id":"`+orchestratorTestID+`"`, 1)))
	_, _, err := runOrchestrator(t, "", "orchestrator", "unapprove", "wi-1")
	if err == nil || !strings.Contains(err.Error(), "fugaro cancel") {
		t.Fatalf("err = %v", err)
	}
	if w, _ := storedOrchestratorState(t, f).Item("wi-1"); w.Approved == nil {
		t.Error("a running item lost its approval")
	}
}

func TestUnapproveOfAnItemInReviewNamesThePause(t *testing.T) {
	f := newOrchestratorFixture(t)
	w := shardItem("wi-1", "In review", "small")
	w.Phase = orchestrator.PhaseReview
	seedV10(t, f, orchestratorPath(t, orchestrator.StateNode), orchestratorTestID, w)
	_, _, err := runOrchestrator(t, "", "orchestrator", "unapprove", "wi-1")
	if err == nil || !strings.Contains(err.Error(), "orchestrator pause") || strings.Contains(err.Error(), "fugaro cancel") {
		t.Errorf("err = %v", err)
	}
}

// A printed line approves in the project it was printed for: two projects may
// hold the same backlog id, and here the environment selects the other one.
func TestApproveLineKeepsTheProjectItWasPrintedFor(t *testing.T) {
	asPerson(t)
	aurora := newOrchestratorFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	birch := &budgetFixture{db: gcpfake.NewRTDB(t), dir: t.TempDir()}
	birch.db.SetClock(func() time.Time { return orchestratorTestNow })
	birch.writeMarker(t, "birch", "proj-5678")
	birch.db.Set("fugaro/project", "birch")
	birch.db.Set(budget.PathMark, installMark("birch", "proj-5678"))
	config := strings.NewReplacer("name: aurora", "name: birch", "proj-1234", "proj-5678",
		aurora.db.URL, birch.db.URL, aurora.dir, birch.dir).Replace(string(raw))
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "birch.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", "")
	t.Setenv("FUGARO_PROJECT", "aurora")

	const id = "20261230-01"
	seed := func(f *budgetFixture, project string) string {
		node, err := orchestrator.PathBacklog(project)
		if err != nil {
			t.Fatal(err)
		}
		s, err := orchestrator.EncodeState(orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: project,
			Role: orchestrator.RoleOrchestrator, WorkItems: []orchestrator.WorkItem{shardItem(id, project, "small")}})
		if err != nil {
			t.Fatal(err)
		}
		f.db.Set(node, json.RawMessage(s))
		return node
	}
	auroraNode, birchNode := seed(aurora, "aurora"), seed(birch, "birch")

	out, _, err := runOrchestrator(t, "", "orchestrator", "approve", "--json", "--project", "birch")
	if err != nil {
		t.Fatal(err)
	}
	var doc orchestratorApprovalsDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Items) != 1 {
		t.Fatalf("%v\n%s", err, out)
	}
	out, _, err = runOrchestrator(t, "", strings.Fields(doc.Items[0].Command)[1:]...)
	if err != nil || !strings.Contains(out, "approved "+id+": birch\n") {
		t.Fatalf("%s: %v\n%s", doc.Items[0].Command, err, out)
	}
	approved := func(f *budgetFixture, node string) bool {
		raw, err := json.Marshal(f.db.Value(node))
		if err != nil {
			t.Fatal(err)
		}
		s, err := orchestrator.DecodeState(raw)
		if err != nil {
			t.Fatal(err)
		}
		w, _ := s.Item(id)
		return w.Approved != nil
	}
	if !approved(birch, birchNode) || approved(aurora, auroraNode) {
		t.Errorf("approved in birch: %v, in aurora: %v", approved(birch, birchNode), approved(aurora, auroraNode))
	}
}

// An approval a retry spent still covers the ladder's runs, so unapprove says
// what stops them, and only while one may start.
func TestUnapproveNamesWhatStopsASpentApproval(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	planPath, err := orchestrator.PathPlan(orchestratorTestID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	at := orchestratorTestNow.Add(-2 * time.Hour)
	spent := shardItem("wi-1", "Spent", "small")
	spent.Phase, spent.RunID, spent.Attempts, spent.SpentApprovalAt = orchestrator.PhaseFailed, "20261107-100000-bbbb", 2, &at
	spent.RunsLeft = new(int)
	*spent.RunsLeft = 2
	never := shardItem("wi-2", "Never approved", "small")
	seed := func(path string, held bool) {
		s := orchestrator.State{SchemaVersion: 10, AgentID: orchestratorTestID,
			Role: orchestrator.RoleOrchestrator, WorkItems: []orchestrator.WorkItem{spent, never}}
		for n, run := range []string{"20261107-090000-aaaa", "20261107-100000-bbbb"} {
			s.Intents = append(s.Intents, orchestrator.Intent{ID: orchestrator.IntentID("wi-1", n+1), RunID: run,
				SpecDigest: orchestrator.SpecDigest(spent), ApprovalAt: at, At: at.Add(time.Minute), Outcome: orchestrator.OutcomeFailed})
		}
		if held {
			s.Facts = map[string]orchestrator.Fact{orchestrator.HoldFactKey("wi-1"): {Value: "held", By: orchestrator.Person}}
		}
		raw, err := orchestrator.EncodeState(s)
		if err != nil {
			t.Fatal(err)
		}
		f.db.Set(path, json.RawMessage(raw))
	}
	for _, c := range []struct {
		name string
		held bool
		args []string
		want string
	}{
		{"spent", false, []string{"wi-1"}, "a run may still start under it: patch it with `hold: true`"},
		{"spent in a plan, where no hold lands", false, []string{"wi-1", "--plan", "demo"}, "patch it with `work_item_cancel`"},
		{"held", true, []string{"wi-1"}, "has no approval to take back"},
		{"never approved", false, []string{"wi-2"}, "has no approval to take back"},
	} {
		t.Run(c.name, func(t *testing.T) {
			seed(orchestratorPath(t, orchestrator.StateNode), c.held)
			seed(planPath, c.held)
			_, _, err := runOrchestrator(t, "", append([]string{"orchestrator", "unapprove"}, c.args...)...)
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "nothing was written") {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

// "waits for" is the daemon's rule: a cancelled dependency, an upstream in
// review and a finished item of another node or orchestrator hold nothing.
func TestApproveWaitsForWhatTheDaemonWaitsFor(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	in := func(id string, phase orchestrator.Phase) orchestrator.WorkItem {
		w := shardItem(id, id, "small")
		w.Phase = phase
		return w
	}
	waiting := in("waiting", orchestrator.PhaseQueued)
	waiting.DependsOn = []string{"dropped", "open", "beta/far-done", "beta/far-open", orchestratorTestID + "/t1"}
	waiting.PublicationsFrom = []string{"lib:npm"}
	seedOrchestratorShard(t, f, orchestratorPath(t, orchestrator.StateNode),
		in("dropped", orchestrator.PhaseCancelled), in("open", orchestrator.PhaseBlocked), in("lib", orchestrator.PhaseReview), waiting)
	planPath, err := orchestrator.PathPlan(orchestratorTestID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	planned := in("t2", orchestrator.PhaseQueued)
	planned.DependsOn = []string{orchestratorTestID + "/dropped", "beta/far-open"}
	seedOrchestratorShard(t, f, planPath, in("t1", orchestrator.PhaseDone), planned)
	far, err := orchestrator.PathState("beta")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := orchestrator.EncodeState(orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: "beta",
		Role: orchestrator.RoleOrchestrator, WorkItems: []orchestrator.WorkItem{in("far-done", orchestrator.PhaseDone), in("far-open", orchestrator.PhaseQueued)}})
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(far, json.RawMessage(raw))

	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, "waits for open, beta/far-open\n"},
		{[]string{"--dry-run", "waiting"}, "waits for open, beta/far-open\n"},
		{[]string{"waiting"}, "waits for open, beta/far-open\n"},
		{[]string{"--plan", "demo"}, "waits for beta/far-open\n"},
		{[]string{"t2", "--plan", "demo"}, "waits for beta/far-open\n"},
	} {
		out, _, err := runOrchestrator(t, "", append([]string{"orchestrator", "approve"}, c.args...)...)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("approve %v: %v, want %q in\n%s", c.args, err, c.want, out)
		}
	}
}

func TestApproveRefusalListsTheNodeItWasGiven(t *testing.T) {
	newOrchestratorFixture(t)
	asPerson(t)
	for _, args := range [][]string{{"--plan", "demo"}, {"--backlog"}, {"--name", "night"}} {
		_, _, err := runOrchestrator(t, "", append([]string{"orchestrator", "approve", "nope"}, args...)...)
		if want := "`fugaro orchestrator approve " + strings.Join(args, " ") + "`"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %s", err, want)
		}
	}
}

func TestApproveDryRunJSONCarriesTheIssue(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	const body = "it fails\nevery third run"
	issueItemSeed(t, f, "issue-1", "github:acme/repo#12", issueBodySHA256(body))
	testutil.FakeCommand(t, "gh", issueGHReply(t, "the flaky test", body))
	out, _, err := runOrchestrator(t, "", "orchestrator", "approve", "issue-1", "--backlog", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	orchestratorDocMatchesSchema(t, out)
	var doc orchestratorApprovalsDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Items) != 1 || doc.Items[0].Issue == nil || *doc.Items[0].Issue != (issueReadDoc{Title: "the flaky test", Body: body}) {
		t.Fatalf("the document is\n%s", out)
	}
}

// health and watch name the queue they read in the line they print.
func TestHealthAndWatchPrintTheApproveCommandOfTheirQueue(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	seedOrchestratorState(t, f, workItemUpsert("mine", "Mine"))
	night := orchestratorTestProject + "~night"
	path, err := orchestrator.PathState(night)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := orchestrator.EncodeState(orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: night,
		Role: orchestrator.RoleOrchestrator, WorkItems: []orchestrator.WorkItem{shardItem("late", "Late", "small")}})
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(path, json.RawMessage(raw))
	config := os.Getenv("FUGARO_CONFIG")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"orchestrator", "health", "--config", config}, "waiting for approval: fugaro orchestrator approve --config "},
		{[]string{"watch", "--once", "--plain", "--config", config}, "waiting for approval: fugaro orchestrator approve --config "},
		{[]string{"orchestrator", "health", "--name", "night"}, "waiting for approval: fugaro orchestrator approve --name night\n"},
		{[]string{"orchestrator", "health"}, "waiting for approval: fugaro orchestrator approve\n"},
	} {
		out, _, err := execute(t, c.args...)
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("%v: %v, want %q in\n%s", c.args, err, c.want, out)
		}
	}
}

// seedRunning is a queue of three: wi-1 running, wi-2 queued and wi-3 failed.
func seedRunning(t *testing.T, f *budgetFixture) {
	t.Helper()
	s, err := orchestrator.DecodeState([]byte(strings.Replace(
		residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun}), `"agent_id":"aurora"`, `"agent_id":"`+orchestratorTestID+`"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	failed := shardItem("wi-3", "Failed", "small")
	failed.Phase = orchestrator.PhaseFailed
	s.WorkItems = append(s.WorkItems, shardItem("wi-2", "Queued", "small"), failed)
	raw, err := orchestrator.EncodeState(s)
	if err != nil {
		t.Fatal(err)
	}
	f.db.Set(orchestratorPath(t, orchestrator.StateNode), json.RawMessage(raw))
}

// An approval would give a running item a fresh allowance, so it is refused,
// with every item named beside it; a failed item still takes one.
func TestApproveRefusesARunningItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	seedRunning(t, f)
	before := storedOrchestratorState(t, f)

	for _, args := range [][]string{{"wi-1"}, {"wi-2", "wi-1", "wi-3"}, {"--dry-run", "wi-1"}, {"--dry-run", "--json", "wi-2", "wi-1"}} {
		out, _, err := runOrchestrator(t, "", append([]string{"orchestrator", "approve"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "wi-1 is already running: approve it again if it fails: nothing was written") || out != "" {
			t.Errorf("approve %v: err %v, printed %q", args, err, out)
		}
	}
	if after := storedOrchestratorState(t, f); !reflect.DeepEqual(before, after) {
		t.Errorf("a refusal changed the queue:\n%+v\nwas\n%+v", after, before)
	}
	if out, _, err := runOrchestrator(t, "", "orchestrator", "approve"); err != nil || strings.Contains(out, "wi-1") || !strings.Contains(out, "2 items wait") {
		t.Errorf("the list: %v\n%s", err, out)
	}
	if out, _, err := runOrchestrator(t, "", "orchestrator", "approve", "wi-3"); err != nil {
		t.Fatalf("a failed item: %v\n%s", err, out)
	}
	if w, _ := storedOrchestratorState(t, f).Item("wi-3"); w.Approved == nil {
		t.Error("the failed item was not approved")
	}
}

// An item that starts between the command's read and its write is not approved.
func TestApproveRefusesAnItemThatStartsMeanwhile(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	running := strings.Replace(residentNode(t, orchestratorTestNow, [2]string{"wi-1", residentLaunchRun}),
		`"agent_id":"aurora"`, `"agent_id":"`+orchestratorTestID+`"`, 1)
	node := orchestratorPath(t, orchestrator.StateNode)
	seedOrchestratorShard(t, f, node, shardItem("wi-1", "Queued", "small"))
	read, answer := f.db.HoldNext(node)
	write, land := f.db.HoldNext(node)
	go func() {
		<-read
		answer()
		<-write
		f.db.Set(node, json.RawMessage(running))
		land()
	}()
	_, _, err := runOrchestrator(t, "", "orchestrator", "approve", "wi-1")
	if err == nil || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("err = %v", err)
	}
	if w, _ := storedOrchestratorState(t, f).Item("wi-1"); w.Phase != orchestrator.PhaseRunning || w.Approved == nil || w.Approved.By != "owner" {
		t.Errorf("the run's own approval was replaced: %+v", w)
	}
}

// patch refuses the same approval with every op beside it, and still lands a
// hold on the running item.
func TestPatchRefusesToApproveARunningItem(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	seedRunning(t, f)
	before := storedOrchestratorState(t, f)
	running, _ := before.Item("wi-1")
	send := func(op ...orchestrator.Op) error {
		_, _, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", patchFile(t, patchDoc(t, before.Rev, op...)))
		return err
	}
	hold := true
	held := orchestrator.Op{Op: orchestrator.OpWorkItemUpsert, WorkItem: &orchestrator.WorkItemOp{ID: "wi-1", Hold: &hold}}
	err := send(held, orchestrator.Op{Op: orchestrator.OpWorkItemApprove,
		Approve: &orchestrator.ApproveOp{ID: "wi-1", SpecDigest: orchestrator.SpecDigest(running)}})
	if err == nil || !strings.Contains(err.Error(), "wi-1 is already running") || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("err = %v", err)
	}
	if after := storedOrchestratorState(t, f); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused patch changed the queue:\n%+v", after)
	}
	if err := send(held); err != nil {
		t.Fatalf("a hold on a running item: %v", err)
	}
	after := storedOrchestratorState(t, f)
	if w, _ := after.Item("wi-1"); !after.Holds("wi-1") || !reflect.DeepEqual(w, running) {
		t.Errorf("held %v, item %+v", after.Holds("wi-1"), w)
	}
}

// A plan approval lands on the rest of the plan and says which item it left.
func TestPatchPlanApprovalNamesTheRunningItemItSkips(t *testing.T) {
	f := newOrchestratorFixture(t)
	asPerson(t)
	planPath, err := orchestrator.PathPlan(orchestratorTestID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	going, waiting := shardItem("t1", "Going", "small"), shardItem("t2", "Waiting", "small")
	going.Phase, going.RunID = orchestrator.PhaseRunning, residentLaunchRun
	twin := shardItem("t1-again", "Of the same task", "small")
	going.Spec, waiting.Spec, twin.Spec = "demo", "demo", "demo"
	going.PlanTask, twin.PlanTask = "demo/t1", "demo/t1"
	seedOrchestratorShard(t, f, planPath, going, waiting, twin)
	load := func() orchestrator.State {
		raw, err := json.Marshal(f.db.Value(planPath))
		if err != nil {
			t.Fatal(err)
		}
		s, err := orchestrator.DecodeState(raw)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := load()
	_, stderr, err := runOrchestrator(t, "", "orchestrator", "patch", "-f", patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "demo", "t1", "t2", "t1-again"))))
	if err != nil || !strings.Contains(stderr, "Warning: already running, so not approved: t1, t1-again (as t1)\n") {
		t.Fatalf("err %v, stderr %q", err, stderr)
	}
	s = load()
	t1, _ := s.Item("t1")
	t2, _ := s.Item("t2")
	if t1.Approved != nil || t2.Approved == nil {
		t.Errorf("t1 carries %+v, t2 %+v", t1.Approved, t2.Approved)
	}
	out, _, err := runOrchestrator(t, "", "orchestrator", "patch", "--json", "-f", patchFile(t, patchDoc(t, s.Rev, planApprove(t, s, "demo", "t1", "t2", "t1-again"))))
	if err != nil || !strings.Contains(strings.Join(strings.Fields(out), ""), `"skipped_running":["t1","t1-again"]`) {
		t.Fatalf("err %v, --json %s", err, out)
	}
	orchestratorDocMatchesSchema(t, out)
}

// The limit an approval stores is the published one: neither this checkout's
// config nor the patch can raise it, and one that cannot be read is the default.
func TestApproveStoresThePublishedRunsPerTask(t *testing.T) {
	for name, tc := range map[string]struct {
		node any
		want projectpolicy.RunsPerTask
	}{
		"published":   {map[string]any{"version": projectpolicy.Version, "orchestrator_runs_per_task": 3}, 3},
		"unset":       {map[string]any{"version": projectpolicy.Version}, projectpolicy.DefaultRunsPerTask},
		"unreadable":  {"not a policy", projectpolicy.DefaultRunsPerTask},
		"unpublished": {nil, projectpolicy.DefaultRunsPerTask},
	} {
		f := newOrchestratorFixture(t)
		asPerson(t)
		if tc.node != nil {
			f.db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
			f.db.Set(projectpolicy.PathShared(), tc.node)
		}
		f.appendConfig(t, "orchestrator_runs_per_task: 40\n")
		seedOrchestratorState(t, f, workItemUpsert("a", "A"))
		if out, _, err := runOrchestrator(t, "", "orchestrator", "approve", "a"); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if w := storedOrchestratorState(t, f).WorkItems[0]; w.RunsLeft == nil || *w.RunsLeft != int(tc.want) {
			t.Errorf("%s: %+v, want %d runs left", name, w, tc.want)
		}
	}
}
