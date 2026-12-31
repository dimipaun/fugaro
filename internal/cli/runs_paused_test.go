package cli

//fugaro:labels runs

// PR7 of docs/model-credentials-routing: `runs ls` shows a paused run as paused,
// with the instant its resume is due at and the run that resumed it (R15,
// D3195), in text and in --json.
//
// A paused run is a finished row — its execution is terminal, so its registry
// entry is gone and the listing reads it from the runs bucket like any other
// run that is over — and the run's own record carries the word and nothing
// else. The two facts a reader wants beside it are elsewhere, and the test
// seeds both the way the installation writes them: the instant is the
// credentials service's node under paused/ (runstore.PauseNode), and the
// resumer is another run's task naming the paused run under `resumes`
// (task.Spec.Resumes). A reader that had only the record would show the word
// and neither fact, which is the degradation the last sub-test pins.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// seedResumer seeds the run that picked a pause up: a follow-up in the same
// chain whose own task names the paused run under `resumes` (R17), which is the
// only place a reader finds it — a chain is walked backwards, so the paused
// run's own chain holds its ancestors and never the run launched to continue
// it. Its record is an ordinary finished one: what makes it a resumer is its
// task and nothing else.
func seedResumer(t *testing.T, f *cloudFixture, id, paused string, at time.Time) {
	t.Helper()
	spec := followUpSpec(id, paused, paused, 7)
	spec.Resumes = paused
	spec.Title = "Resume of the fixture's chain"
	seedSpec(t, f, spec, false)
	rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Branch: "fugaro/" + paused, Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady,
		StartedAt: at, FollowUp: &runstore.FollowUp{PR: 7, PreviousRun: paused}}
	writeRecord(t, f, id, rec)
}

// rowJSON is the first row of a `runs ls --json` document whose run_id is id,
// as its own key set: the shape check the two new members are made on, because
// the members are new and no member beside them may be retyped.
func rowJSON(t *testing.T, id string, args ...string) map[string]json.RawMessage {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"runs", "ls", "--json"}, args...)...)
	if err != nil {
		t.Fatalf("ls: %v (%s)", err, errOut)
	}
	var doc struct {
		Runs []map[string]json.RawMessage `json:"runs"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, r := range doc.Runs {
		var got string
		if err := json.Unmarshal(r["run_id"], &got); err == nil && got == id {
			return r
		}
	}
	t.Fatalf("runs ls listed %d rows and none of them is %s: %s", len(doc.Runs), id, out)
	return nil
}

// TestRunsLsShowsThePauseAndItsResume is the task's own test: a paused run is
// listed as paused with its resume instant and its resumer, in both documents,
// and a run that is not paused carries neither fact.
func TestRunsLsShowsThePauseAndItsResume(t *testing.T) {
	f := newCloudFixture(t)
	at := lsNow().UTC().Truncate(time.Second)
	resume := at.Add(90 * time.Minute).Truncate(time.Second)
	suspended := wallRunIDAt(0, "160000", "7d3e")
	resumer := wallRunIDAt(0, "161000", "9f10")
	pausedRun(t, f, suspended, "", 7, at)
	pausedNode(t, f, suspended, suspended, resume, false)
	seedResumer(t, f, resumer, suspended, at.Add(time.Minute))

	t.Run("--json", func(t *testing.T) {
		got, _ := lsJSON(t, "--since", "0")
		row, ok := findRow(got.Runs, suspended)
		if !ok {
			t.Fatalf("runs ls = %+v, want the run that suspended itself listed", runIDs(got.Runs))
		}
		if row.Status != string(runstore.StatusPaused) {
			t.Errorf("status = %q, want %q: a pause is the run's own record's word", row.Status, runstore.StatusPaused)
		}
		if row.ResumeAt == nil || !row.ResumeAt.Equal(resume) {
			t.Errorf("resume_at = %v, want %s", row.ResumeAt, resume.Format(time.RFC3339))
		}
		if row.ResumedBy != resumer {
			t.Errorf("resumed_by = %q, want %q: the resumer is the run whose task names this one under `resumes`", row.ResumedBy, resumer)
		}
		// The resumer's own row is an ordinary finished run's: it was not
		// paused, so neither member has anything to say about it. That is what
		// makes the two members answers about a pause and not a second pair of
		// stamps on every row.
		other, ok := findRow(got.Runs, resumer)
		if !ok {
			t.Fatalf("runs ls did not list the resumer %s", resumer)
		}
		if other.ResumeAt != nil || other.ResumedBy != "" {
			t.Errorf("the resumer's own row carries resume_at %v and resumed_by %q, want neither", other.ResumeAt, other.ResumedBy)
		}
	})

	t.Run("the wire members are new, and none retyped", func(t *testing.T) {
		row := rowJSON(t, suspended, "--since", "0")
		if got := string(row["resume_at"]); got != `"`+resume.Format(time.RFC3339)+`"` {
			t.Errorf("resume_at on the wire = %s, want the instant as RFC 3339 UTC", got)
		}
		if got := string(row["resumed_by"]); got != `"`+resumer+`"` {
			t.Errorf("resumed_by on the wire = %s, want the resumer's run id, %q", got, resumer)
		}
		// `status` keeps its own spelling and its own meaning: a paused run's
		// row says `paused` where it always said the record's status, and the
		// two new members are beside it rather than instead of it (CLAUDE.md,
		// "A field never changes meaning").
		if got := string(row["status"]); got != `"`+string(runstore.StatusPaused)+`"` {
			t.Errorf("status on the wire = %s, want %q", got, runstore.StatusPaused)
		}
		// A run that is not paused carries neither member at all: both are
		// `omitempty`, so their absence is what says "no pause", exactly as the
		// contract's other optional members read.
		other := rowJSON(t, resumer, "--since", "0")
		for _, key := range []string{"resume_at", "resumed_by"} {
			if _, ok := other[key]; ok {
				t.Errorf("the resumer's row on the wire carries %s, want the key absent", key)
			}
		}
	})

	t.Run("the text table", func(t *testing.T) {
		out, _, err := execute(t, "runs", "ls", "--since", "0")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "RESUME") {
			t.Errorf("the listing has no RESUME column:\n%s", out)
		}
		// The same two facts, in the same row: the instant the chain comes
		// back, and the run that resumed it — the whole of what tells a reader
		// whether the wait is minutes or hours (R15).
		if want := resume.Format(time.RFC3339) + " by " + task.ShortRun(resumer); !strings.Contains(out, want) {
			t.Errorf("the listing does not carry %q for the paused run:\n%s", want, out)
		}
	})
}

// TestRunsLsListsAPausedRunWithOnlyTheWordItHas: the two facts degrade to
// absence, and neither degradation is a claim. A pause whose node this reader
// cannot see still reads `paused` — the run's own record says it suspended
// itself — and a listing whose window holds no resumer shows the instant alone;
// nothing is invented to fill either cell, and no member is dropped from the
// document. The column itself is the page's, so a listing with no paused run
// has no column to leave `-` down.
func TestRunsLsListsAPausedRunWithOnlyTheWordItHas(t *testing.T) {
	f := newCloudFixture(t)
	at := lsNow().UTC().Truncate(time.Second)
	resume := at.Add(30 * time.Minute).Truncate(time.Second)
	suspended := wallRunIDAt(0, "162000", "cafe")

	pausedRun(t, f, suspended, "", 0, at)
	// No node and no resumer: the record alone.
	got, _ := lsJSON(t, "--since", "0")
	row, ok := findRow(got.Runs, suspended)
	if !ok {
		t.Fatalf("runs ls did not list the paused run %s", suspended)
	}
	if row.Status != string(runstore.StatusPaused) || row.ResumeAt != nil || row.ResumedBy != "" {
		t.Errorf("a pause with no node = status %q resume_at %v resumed_by %q, want the word alone", row.Status, row.ResumeAt, row.ResumedBy)
	}
	out, _, err := execute(t, "runs", "ls", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "paused") {
		t.Errorf("the listing does not show the paused run as paused:\n%s", out)
	}

	// The node, and no resumer: the instant is shown and the resumer is not
	// named, because nothing in the listing read one.
	pausedNode(t, f, suspended, suspended, resume, false)
	raw := rowJSON(t, suspended, "--since", "0")
	if got := string(raw["resume_at"]); got != `"`+resume.Format(time.RFC3339)+`"` {
		t.Errorf("resume_at = %s, want %s", got, resume.Format(time.RFC3339))
	}
	if _, ok := raw["resumed_by"]; ok {
		t.Error("a pause nothing has resumed carries resumed_by: absence is the answer, not a name")
	}
	out, _, err = execute(t, "runs", "ls", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	line := rowLine(t, out, suspended)
	if want := resume.Format(time.RFC3339); !strings.Contains(line, want) {
		t.Errorf("the paused run's line does not carry the resume instant %q:\n%s", want, line)
	}
	if strings.Contains(line, "by ") {
		t.Errorf("the paused run's line names a resumer for a pause none has resumed:\n%s", line)
	}
}

// TestRunsLsMarksThePauseNothingHasResumed is the listing's half of the overdue
// reading `fugaro doctor` and `fugaro update` print a line for: a row whose
// resume instant passed more than pauseOverdue ago and that no run has taken up
// says so, and the two rows the mark must not reach — one still inside its
// grace, and one a run has resumed — are the difference between a chain that is
// waiting and one that is stuck.
func TestRunsLsMarksThePauseNothingHasResumed(t *testing.T) {
	f := newCloudFixture(t)
	at := lsNow().UTC().Truncate(time.Second)
	stuck := wallRunIDAt(0, "164000", "5a5a")
	waiting := wallRunIDAt(0, "164500", "6b6b")
	taken := wallRunIDAt(0, "165000", "7c7c")
	resumer := wallRunIDAt(0, "165500", "8d8d")

	pausedRun(t, f, stuck, "", 0, at)
	pausedNode(t, f, stuck, stuck, at.Add(-pauseOverdue-time.Minute), false)
	pausedRun(t, f, waiting, "", 0, at)
	pausedNode(t, f, waiting, waiting, at.Add(time.Minute), false)
	pausedRun(t, f, taken, "", 0, at)
	pausedNode(t, f, taken, taken, at.Add(-pauseOverdue-time.Minute), false)
	seedResumer(t, f, resumer, taken, at.Add(time.Minute))

	out, _, err := execute(t, "runs", "ls", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	if line := rowLine(t, out, stuck); !strings.Contains(line, "overdue") {
		t.Errorf("the row of a pause nothing resumed and that is past its grace does not say so:\n%s", line)
	}
	if line := rowLine(t, out, waiting); strings.Contains(line, "overdue") {
		t.Errorf("a pause still inside its grace is marked overdue:\n%s", line)
	}
	if line := rowLine(t, out, taken); strings.Contains(line, "overdue") {
		t.Errorf("a pause a run has resumed is marked overdue:\n%s", line)
	}
}

func TestRunsLsPauseUnderAHoldIsNotOverdue(t *testing.T) {
	reads := &holdReads{}
	reads.use(t)
	f := newCloudFixture(t)
	stuck := wallRunIDAt(0, "164000", "5a5a")
	at := lsNow().UTC().Truncate(time.Second)
	pausedRun(t, f, stuck, "", 0, at)
	overdue := func(name string, want bool) {
		t.Helper()
		out, _, err := execute(t, "runs", "ls", "--since", "0")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if line := rowLine(t, out, stuck); strings.Contains(line, "overdue") != want {
			t.Errorf("%s: overdue should be %v:\n%s", name, want, line)
		}
	}

	pausedNode(t, f, stuck, stuck, at.Add(time.Hour), false)
	overdue("not due", false)
	pausedNode(t, f, stuck, stuck, at.Add(-2*time.Hour), false)
	reads.n.Store(0)
	overdue("no hold", true)
	if n := reads.n.Load(); n != 1 {
		t.Errorf("one listing read the holds %d times, want once", n)
	}
	setHold(f.ledgerDB, budget.PathHoldGlobal, time.Time{})
	overdue("held", false)
	f.ledgerDB.Set(budget.PathHoldGlobal, map[string]any{"on": false, "at": lsNow().Add(-5 * time.Minute).UnixMilli()})
	overdue("lifted 5m ago", false)
	f.ledgerDB.Set(budget.PathHoldGlobal, map[string]any{"on": false, "at": lsNow().Add(-20 * time.Minute).UnixMilli()})
	overdue("lifted 20m ago", true)
	setHold(f.ledgerDB, budget.PathHoldRepo(appSlug), time.Time{})
	overdue("its repository held", false)
	f.ledgerDB.Set(budget.PathHold, nil)
	reads.fail = true
	overdue("holds unread", false)
}

// TestRunsLsHasNoResumeColumnWithoutAPausedRun: the column is the page's, and a
// listing whose window holds no paused run is the listing it always was — no
// widened row, and no cell left `-` down the side of it.
func TestRunsLsHasNoResumeColumnWithoutAPausedRun(t *testing.T) {
	f := newCloudFixture(t)
	plain := wallRunIDAt(0, "163000", "beef")
	seedRun(t, f, plain, "", "someone@example.com", false)
	writeRecord(t, f, plain, &runstore.Record{Version: 1, RunID: plain, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady})

	out, _, err := execute(t, "runs", "ls", "--since", "0")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "RESUME") {
		t.Errorf("a listing with no paused run widened every row for a RESUME column:\n%s", out)
	}
}

// rowLine is the listing's line for run id: the table is tab-aligned, so a row
// is read whole and a cell's own text is asserted inside it. The RUN cell names
// the run by its short form (task.ShortRun, SR1), which is what the line is
// found by.
func rowLine(t *testing.T, out, id string) string {
	t.Helper()
	short := task.ShortRun(id)
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, short) {
			return line
		}
	}
	t.Fatalf("the listing has no line for %s (%s):\n%s", id, short, out)
	return ""
}

// findRow is the row of run id in a listing, ok false when the listing does not
// hold it.
func findRow(rows []runview.Row, id string) (runview.Row, bool) {
	for _, r := range rows {
		if r.RunID == id {
			return r, true
		}
	}
	return runview.Row{}, false
}

func TestRunsLsShowsAHold(t *testing.T) {
	reads := &holdReads{}
	reads.use(t)
	f := newCloudFixture(t)
	run := recentRunID(t, time.Minute, "5a5a")
	seedRun(t, f, run, "", "someone@example.com", false)
	ls := func(args ...string) string {
		t.Helper()
		out, _, err := execute(t, append([]string{"runs", "ls", "--since", "0"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	type doc struct {
		Holds    []map[string]string `json:"holds"`
		Warnings []string            `json:"warnings"`
	}
	lsJSON := func() (d doc) {
		t.Helper()
		out := ls("--json")
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, `"holds"`) != (len(d.Holds) > 0) {
			t.Errorf("no hold, and the document has the key:\n%s", out)
		}
		return d
	}
	if out := ls(); strings.Contains(out, "on hold") || len(lsJSON().Holds) != 0 {
		t.Fatalf("no hold, and one is shown:\n%s", out)
	}

	setHold(f.ledgerDB, budget.PathHoldRepo("gh-acme-other"), time.Time{})
	if out := ls(); strings.Contains(out, "on hold") || len(lsJSON().Holds) != 0 {
		t.Errorf("the hold of a repository this listing does not list is shown:\n%s", out)
	}
	// --all asks the run index with no repository at all, which means every one.
	if out, _, err := execute(t, "runs", "ls", "--all"); err != nil || !strings.Contains(out, "new runs of gh-acme-other are on hold: ") {
		t.Errorf("--all does not show every repository's hold: %v\n%s", err, out)
	}
	setHold(f.ledgerDB, budget.PathHoldGlobal, lsNow().Add(time.Hour))
	setHold(f.ledgerDB, budget.PathHoldRepo(appSlug), time.Time{})
	out := ls()
	project, repo := strings.Index(out, holdSays), strings.Index(out, `new runs of acme/app are on hold: "Upgrading" (dana, `)
	if project < 0 || repo < project || strings.Index(out, "RUN ") < repo {
		t.Errorf("want the project's hold, the repository's, then the table:\n%s", out)
	}
	d := lsJSON()
	if len(d.Holds) != 2 || d.Holds[0]["scope"] != "project" || d.Holds[0]["slug"] != "" || d.Holds[0]["until"] == "" ||
		d.Holds[1]["scope"] != "repo" || d.Holds[1]["slug"] != appSlug || d.Holds[1]["until"] != "" {
		t.Fatalf("holds = %v", d.Holds)
	}
	for _, h := range d.Holds {
		if h["by"] != "dana@example.com" || h["reason"] != "Upgrading" || !strings.HasSuffix(h["at"], "Z") {
			t.Errorf("hold = %v", h)
		}
	}
	if out := ls("--group-by", "failure_class"); !strings.Contains(out, holdSays) {
		t.Errorf("a grouped listing shows no hold:\n%s", out)
	}

	reads.fail = true
	if out := ls(); strings.Contains(out, "hold") || !strings.Contains(out, task.ShortRun(run)) {
		t.Errorf("a failed read belongs in no table, and loses no row:\n%s", out)
	}
	d = lsJSON()
	if len(d.Holds) != 0 || len(d.Warnings) != 1 || !strings.HasPrefix(d.Warnings[0], "note: whether new runs are on hold could not be read: ") || utf8.RuneCountInString(d.Warnings[0]) > 140 {
		t.Errorf("holds %v, warnings %q", d.Holds, d.Warnings)
	}
}

// A repository's hold names who set it and why, so a listing shows it only to
// who may read that repository.
func TestRunsLsShowsNoHoldOfAHiddenRepository(t *testing.T) {
	f := newCloudFixture(t)
	idx := &indexFake{summary: runindex.Summary{Version: runindex.Version, Complete: true, States: map[string]int64{}}}
	lsIndex(t, idx)
	lsIndexRun(t, f, idx, 24*time.Hour, runstore.StatusSucceeded, "a1a1")
	lsIndexRunIn(t, f, idx, otherSlug, "acme/other", 24*time.Hour, runstore.StatusSucceeded, "b2b2")
	for path, by := range map[string]string{budget.PathHoldGlobal: "pat", budget.PathHoldRepo(appSlug): "ann", budget.PathHoldRepo(otherSlug): "oli"} {
		f.ledgerDB.Set(path, map[string]any{"on": true, "by": by + "@example.com", "reason": "reason of " + by})
	}
	accessRunAs(t, accessViewer)
	// This machine's config does not list acme/other, so its rows name it.
	for repo, want := range map[string][]string{accessRepoA: {"pat", "ann"}, accessRepoB: {"pat", "oli"}} {
		f.budget.DB.Set(accesslib.PathNode, accessNodeDoc(userStored(t, accessViewer, accesslib.RoleViewer, repo)))
		for _, args := range [][]string{{"--all"}, {"--all", "--json"}, {"--all", "--since", "72h"}} {
			out, errOut, err := execute(t, append([]string{"runs", "ls"}, args...)...)
			if err != nil {
				t.Fatalf("runs ls %v: %v", args, err)
			}
			for _, by := range []string{"pat", "ann", "oli"} {
				if shown := strings.Contains(out+errOut, "reason of "+by); shown != slices.Contains(want, by) {
					t.Errorf("a viewer of %s, runs ls %v: the hold of %s shown = %v:\n%s", repo, args, by, shown, out)
				}
			}
		}
	}
}

func TestRunsLsDegradedHasNoHolds(t *testing.T) {
	f := newCloudFixture(t)
	setHold(f.ledgerDB, budget.PathHoldGlobal, time.Time{})
	f.noBudget(t)
	for _, args := range [][]string{{"watch", "--once", "--json"}, {"runs", "ls", "--json"}} {
		out, _, err := execute(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "hold") {
			t.Errorf("%v names a hold with no database to hold one:\n%s", args, out)
		}
	}
}
