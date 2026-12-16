package cli

//fugaro:labels runs

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

type reportWire struct {
	Report struct {
		Batch   string `json:"batch"`
		Running []struct {
			RunID string `json:"run_id"`
			State string `json:"state"`
		}
		Passed []struct {
			RunID string `json:"run_id"`
			State string `json:"state"`
		}
		NeedsAttention []struct {
			RunID string `json:"run_id"`
			State string `json:"state"`
			PR    int    `json:"pr"`
		} `json:"needs_attention"`
	} `json:"report"`
	Runs []json.RawMessage `json:"runs"`
}

func seedReportBatch(t *testing.T, f *cloudFixture) (running, paused, ready, stalled, failed, unlaunched string) {
	t.Helper()
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	id := func(n int, hex string) string { return runIDAt(0, "0"+string(rune('0'+n))+"0000", hex) }
	running, paused, ready, stalled, failed, unlaunched = id(1, "a001"), id(2, "a002"), id(3, "a003"), id(4, "a004"), id(5, "a005"), id(6, "a006")
	spec := func(run string, pr int) {
		s := prStateTaskFor(run, pr)
		if pr == 0 {
			s.PR, s.PreviousRun, s.Branch, s.Task = 0, "", "", "x"
		}
		s.Batch = "fanout-x"
		_ = seedSpec(t, f, s, false)
	}
	exec := seedSpec(t, f, func() *task.Spec {
		s := prStateTaskFor(running, 0)
		s.PR, s.PreviousRun, s.Branch, s.Task, s.Batch = 0, "", "", "x", "fanout-x"
		return s
	}(), true)
	f.run.SetState(exec, backend.StateRunning)
	writeRecord(t, f, running, &runstore.Record{Version: 1, RunID: running, Repo: "acme/app", Workflow: "web", Status: runstore.StatusRunning, Stage: "implement", Execution: exec})
	spec(paused, 0)
	writeRecord(t, f, paused, &runstore.Record{Version: 1, RunID: paused, Repo: "acme/app", Workflow: "web", Status: runstore.StatusPaused, Stage: "implement"})
	spec(ready, 12)
	writeRecord(t, f, ready, &runstore.Record{Version: 1, RunID: ready, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize", PR: &runstore.PRRef{Number: 12, URL: "https://github.com/acme/app/pull/12"}})
	spec(stalled, 13)
	writeRecord(t, f, stalled, prRecord(stalled, "", 13, 1))
	spec(failed, 0)
	writeRecord(t, f, failed, &runstore.Record{Version: 1, RunID: failed, Repo: "acme/app", Workflow: "web", Status: runstore.StatusFailed, Stage: "verify", Reason: "x"})
	spec(unlaunched, 0)
	other := prStateTaskFor(id(7, "a007"), 0)
	other.PR, other.PreviousRun, other.Branch, other.Task, other.Batch = 0, "", "", "x", "elsewhere"
	_ = seedSpec(t, f, other, false)
	return
}

func reportJSON(t *testing.T, args ...string) reportWire {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"runs", "ls", "--json", "--report", "--since", "0"}, args...)...)
	if err != nil {
		t.Fatalf("runs ls --report: %v (%s)", err, errOut)
	}
	var w reportWire
	if err := json.Unmarshal([]byte(out), &w); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return w
}

func TestRunsReportGroupsTheBatch(t *testing.T) {
	f := newCloudFixture(t)
	running, paused, ready, stalled, failed, unlaunched := seedReportBatch(t, f)
	w := reportJSON(t, "--batch", "fanout-x")

	var run, pass []string
	for _, e := range w.Report.Running {
		run = append(run, e.RunID)
	}
	for _, e := range w.Report.Passed {
		pass = append(pass, e.RunID)
	}
	att := map[string]string{}
	for _, e := range w.Report.NeedsAttention {
		att[e.RunID] = e.State
	}
	if len(run) != 2 || !(run[0] == running || run[1] == running) || !(run[0] == paused || run[1] == paused) {
		t.Errorf("running = %v, want the live run and the paused one", run)
	}
	if len(pass) != 1 || pass[0] != ready {
		t.Errorf("passed = %v, want only the ready pull request's run", pass)
	}
	if len(att) != 3 || att[stalled] == "" || att[failed] != "failed" || att[unlaunched] != "unlaunched" {
		t.Errorf("needs attention = %v, want the stalled, failed and unlaunched runs with their status words", att)
	}
	if len(w.Runs) != 6 || w.Report.Batch != "fanout-x" {
		t.Errorf("document holds %d runs for batch %q, want the batch's 6 beside the report", len(w.Runs), w.Report.Batch)
	}
}

func TestRunsReportTextIsOneLinePerRun(t *testing.T) {
	f := newCloudFixture(t)
	_, _, ready, _, _, _ := seedReportBatch(t, f)
	out, _, err := execute(t, "runs", "ls", "--report", "--batch", "fanout-x", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"running (2)", "passed (1)", "needs attention (3)", ready[len(ready)-4:] + "  acme/app  succeeded  #12"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
}

func TestRunsReportRefusesWithoutBatch(t *testing.T) {
	newCloudFixture(t)
	_, _, err := execute(t, "runs", "ls", "--report")
	if err == nil || !strings.Contains(err.Error(), "--batch") {
		t.Fatalf("err = %v, want a refusal naming --batch", err)
	}
}

func TestRunsReportEmptyBatch(t *testing.T) {
	newCloudFixture(t)
	out, _, err := execute(t, "runs", "ls", "--report", "--batch", "none")
	if err != nil || !strings.Contains(out, "no runs in batch none in the last 7d; --since 0 for all") {
		t.Fatalf("out %q err %v, want the empty line", out, err)
	}
}

func reportSeed(t *testing.T, f *cloudFixture, id string, pr int, batch string, rec *runstore.Record) {
	t.Helper()
	s := prStateTaskFor(id, pr)
	s.Task, s.Batch = "x", batch
	_ = seedSpec(t, f, s, false)
	if rec != nil {
		rec.RunID, rec.Repo, rec.Workflow, rec.Version = id, "acme/app", "web", 1
		writeRecord(t, f, id, rec)
	}
}

func prRef(n int) *runstore.PRRef {
	return &runstore.PRRef{Number: n, URL: "https://github.com/acme/app/pull/" + strconv.Itoa(n)}
}

// A pull request's state is read from every run of it, so a follow-up outside
// the batch that is still going makes the batch's ready run running -- on the
// index path too, which is why --report reads the window.
func TestRunsReportReadsEveryRunOfThePullRequest(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	a, b := runIDAt(0, "010000", "b001"), runIDAt(0, "020000", "b002")
	reportSeed(t, f, a, 21, "fanout-x", &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize", PR: prRef(21)})
	s := prStateTaskFor(b, 21)
	s.Task = "x"
	exec := seedSpec(t, f, s, true)
	f.run.SetState(exec, backend.StateRunning)
	writeRecord(t, f, b, &runstore.Record{Version: 1, RunID: b, Repo: "acme/app", Workflow: "web", Status: runstore.StatusRunning, Stage: "implement", Execution: exec, PR: prRef(21)})
	idx := &indexFake{summary: runindex.Summary{Complete: true}}
	idx.entries = append(idx.entries, runindex.Entry{RunID: a, Slug: appSlug, Repo: "acme/app", UpdatedAt: lsNow().UTC(), Status: runstore.StatusSucceeded, Workflow: "web", Batch: "fanout-x"})
	lsIndex(t, idx)

	w := reportJSON(t, "--batch", "fanout-x")
	if len(w.Report.Running) != 1 || len(w.Report.Passed) != 0 || w.Report.Running[0].RunID != a {
		t.Fatalf("report = %+v, want the batch run under running while a follow-up goes on its pull request", w.Report)
	}
}

func TestRunsReportPausedRunByItsPullRequest(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	p, r := runIDAt(0, "030000", "c001"), runIDAt(0, "040000", "c002")
	reportSeed(t, f, p, 30, "fanout-x", &runstore.Record{Status: runstore.StatusPaused, Stage: "implement", PR: prRef(30)})
	s := prStateTaskFor(r, 30)
	s.Task, s.Batch, s.Resumes, s.PreviousRun = "x", "fanout-x", p, p
	_ = seedSpec(t, f, s, false)
	writeRecord(t, f, r, &runstore.Record{Version: 1, RunID: r, Repo: "acme/app", Workflow: "web", Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize", PR: prRef(30)})

	w := reportJSON(t, "--batch", "fanout-x")
	if len(w.Report.Running) != 0 || len(w.Report.Passed) != 2 {
		t.Fatalf("report = %+v, want a resumed paused run under passed with its pull request", w.Report)
	}
}

// Passed is the pull request's state, not the run's status.
func TestRunsReportPassedIsThePullRequestNotTheRun(t *testing.T) {
	f := newCloudFixture(t)
	f.run.Project, f.run.Region = "proj-1234", "us-east5"
	draft, okRun, bad := runIDAt(0, "050000", "d001"), runIDAt(0, "060000", "d002"), runIDAt(0, "070000", "d003")
	reportSeed(t, f, draft, 40, "fanout-x", &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeDraft, Stage: "finalize", PR: prRef(40)})
	reportSeed(t, f, okRun, 41, "fanout-x", &runstore.Record{Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize", PR: prRef(41)})
	reportSeed(t, f, bad, 41, "fanout-x", &runstore.Record{Status: runstore.StatusFailed, Stage: "verify", Reason: "x", PR: prRef(41)})

	w := reportJSON(t, "--batch", "fanout-x")
	att := map[string]bool{}
	for _, e := range w.Report.NeedsAttention {
		att[e.RunID] = true
	}
	pass := map[string]bool{}
	for _, e := range w.Report.Passed {
		pass[e.RunID] = true
	}
	if !att[draft] || len(att) != 1 {
		t.Errorf("needs attention = %v, want only the succeeded run that left a draft", att)
	}
	if !pass[okRun] || !pass[bad] {
		t.Errorf("passed = %v, want both runs of the ready pull request, the failed one included", pass)
	}
}

func TestRunsReportRefusesWhatItIgnores(t *testing.T) {
	newCloudFixture(t)
	for _, extra := range [][]string{{"--stream", "--json"}, {"--group-by", "failure_class"}, {"--limit", "1"}, {"--after", "x"}} {
		_, _, err := execute(t, append([]string{"runs", "ls", "--report", "--batch", "b"}, extra...)...)
		if err == nil || !strings.Contains(err.Error(), "--report") {
			t.Errorf("%v: err = %v, want a --report refusal", extra, err)
		}
	}
}
