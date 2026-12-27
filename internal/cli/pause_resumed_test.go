package cli

//fugaro:labels pause

// A pause the orchestrator already resumed does not stand.
//
// A resume starts a new run of the chain and never rewrites the old record, so
// a run that suspended itself keeps the status `paused` forever. The one thing
// that says a pause was picked up is a later run of the chain whose own task
// names the paused run under `resumes` (task.Spec.Resumes, contract-pause R17),
// and the orchestrator reads exactly that before it resumes a pause a second
// time (orchestrator.duePauses skips a PausedRun with a ResumedBy).
//
// The read side did not: pauseStands and pauseInFlight asked only the
// credentials service's node, so a resumed chain went on refusing the
// follow-up, went on counting as in flight in the duplicate guard, and had its
// pull request read as paused -- the 2026-12-07 defect, where 19 resumed runs
// ended halted and their pull requests stayed `paused` forever.
//
// These tests pin the new reading at every guard, hermetically: a chain with a
// run ended paused and a newer run whose task names it under `resumes`. The
// cases the old reading got right are kept beside it -- a pause nothing resumed
// still stands, a cancelled pause is over, and a pause whose resumer is itself
// still running is in flight through that run.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// dupLiveResumerRun stores a run of planTask that is in flight and whose task
// names a pause under `resumes`: the run the orchestrator launched to pick the
// pause up, still going. Its row reads `pending` -- a launch claim with no
// execution yet -- which is the word liveStatus counts as a run in flight.
func dupLiveResumerRun(t *testing.T, f *cloudFixture, id, planTask, root, paused string, pr int) {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	s := runstore.Open(b, appSlug, id)
	spec := followUpSpec(id, root, paused, pr)
	spec.PlanTask, spec.Resumes = planTask, paused
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, PlanTask: planTask, LaunchedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

// seedResumerEnding stores the run that picked a pause up, with the ending its
// test needs: its task names the paused run under `resumes` (task.Spec.Resumes,
// contract-pause R17) and continues it (the two members are the same, Spec's own
// rule), and its record is an ordinary finished one -- what makes it a resumer
// is its task and nothing else.
func seedResumerEnding(t *testing.T, f *cloudFixture, id, paused, root string, pr int, at time.Time, status runstore.Status, outcome runstore.Outcome, pushed bool) {
	t.Helper()
	spec := followUpSpec(id, root, paused, pr)
	spec.Resumes = paused
	spec.Title = "Resume of the fixture's chain"
	seedSpec(t, f, spec, false)
	seedTitleAwareImage(t, f)
	rec := prRecord(id, "", pr, 1)
	rec.Branch, rec.StartedAt, rec.Status, rec.Outcome = "fugaro/"+root, at, status, outcome
	rec.FollowUp = &runstore.FollowUp{PR: pr, PreviousRun: paused}
	if !pushed {
		rec.PushedHead = ""
	}
	writeRecord(t, f, id, rec)
}

// seedHaltedResumer stores a resumer that ended halted and carries the plan
// task's pull request behind it: the run whose own task names the pause under
// `resumes`, with the launch record the duplicate guard reads its plan task
// from (runview.Row.PlanTask is launch.json's, never the task's).
func seedHaltedResumer(t *testing.T, f *cloudFixture, id, planTask, root, paused string, pr int, at time.Time) {
	t.Helper()
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	s := runstore.Open(b, appSlug, id)
	spec := followUpSpec(id, root, paused, pr)
	spec.PlanTask, spec.Resumes = planTask, paused
	spec.Title = "Resume of the fixture's chain"
	if err := s.CreateTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, PlanTask: planTask, LaunchedAt: at}); err != nil {
		t.Fatal(err)
	}
	rec := prRecord(id, "", pr, 1)
	rec.Branch, rec.StartedAt, rec.Status, rec.Outcome = "fugaro/"+root, at, runstore.StatusHalted, runstore.OutcomeNone
	rec.FollowUp = &runstore.FollowUp{PR: pr, PreviousRun: paused}
	writeRecord(t, f, id, rec)
}

// TestAPauseARunResumedDoesNotStand is the task's own test: the run that names
// the pause under `resumes` is its resumer, and every guard that asked the node
// alone now reads that first.
func TestAPauseARunResumedDoesNotStand(t *testing.T) {
	const slug = "acme-app-3f9c1d2e4b5a6078" // a storage slug, one token, as a row's run reference carries it
	at := lsNow()
	standing := func(s, r string) (pauseFact, bool) { return pauseFact{resumeAt: at.Add(time.Hour)}, true }

	t.Run("the fold reads the newest run", func(t *testing.T) {
		pausedID, resumerID := runIDAt(0, "090000", "bb71"), runIDAt(0, "090001", "cc71")
		// A run of PR 71 that suspended itself, and a newer run of the chain
		// that resumed it and halted with no word for the pull request: the
		// pause does not stand, and the pull request falls to what is left --
		// stalled, because no run of the chain said what it left.
		rows := []runview.Row{
			prStateRow(slug, pausedID, at, runstore.StatusPaused, runstore.OutcomeNone, 71),
			prStateRow(slug, resumerID, at.Add(time.Minute), runstore.StatusHalted, runstore.OutcomeNone, 71),
		}
		markPRStates(rows, nil, map[string]string{pauseRowKey(slug, pausedID): resumerID}, standing)
		for _, r := range rows {
			if r.PRState != prStateStalled {
				t.Errorf("row %s carries pr_state %q, want %q: a run resumed the pause, so the newest run decides", r.RunID, r.PRState, prStateStalled)
			}
		}

		// The same chain with a resumer that left the pull request ready reads
		// ready: the paused run is not a newer, larger fact about it any more.
		pausedID, resumerID = runIDAt(0, "090010", "bb72"), runIDAt(0, "090011", "cc72")
		rows = []runview.Row{
			prStateRow(slug, pausedID, at, runstore.StatusPaused, runstore.OutcomeNone, 72),
			prStateRow(slug, resumerID, at.Add(time.Minute), runstore.StatusSucceeded, runstore.OutcomeReady, 72),
		}
		markPRStates(rows, nil, map[string]string{pauseRowKey(slug, pausedID): resumerID}, standing)
		for _, r := range rows {
			if r.PRState != prStateReady {
				t.Errorf("row %s carries pr_state %q, want %q", r.RunID, r.PRState, prStateReady)
			}
		}
	})

	t.Run("a listing states the pull request by the newest run", func(t *testing.T) {
		f := newCloudFixture(t)
		resume := at.Add(90 * time.Minute)
		suspended := runIDAt(0, "090000", "d1a1")
		resumer := runIDAt(0, "091000", "d2a2")
		pausedRun(t, f, suspended, "", 7, at)
		pausedNode(t, f, suspended, suspended, resume, false)
		seedResumerEnding(t, f, resumer, suspended, suspended, 7, at.Add(time.Minute), runstore.StatusHalted, runstore.OutcomeNone, true)

		got, _ := lsJSON(t, "--pr", "7", "--repo", "acme/app")
		if len(got.Runs) != 2 {
			t.Fatalf("runs ls --pr 7 = %v, want the paused run and its resumer", runIDs(got.Runs))
		}
		for _, r := range got.Runs {
			if r.PRState != prStateStalled {
				t.Errorf("row %s carries pr_state %q, want %q: a run resumed the pause, so the pull request is stalled", r.RunID, r.PRState, prStateStalled)
			}
		}
		// The paused row keeps its own word and its resumer: the run's record
		// still says it suspended itself, and the fact that it was resumed is
		// what takes the pull request out of `paused` (CLAUDE.md, "A field
		// never changes meaning").
		row, ok := findRow(got.Runs, suspended)
		if !ok || row.Status != string(runstore.StatusPaused) || row.ResumedBy != resumer {
			t.Errorf("the paused row = %+v, want status %q and resumed_by %q", row, runstore.StatusPaused, resumer)
		}
	})

	t.Run("a listing reads ready once the resumer left it ready", func(t *testing.T) {
		f := newCloudFixture(t)
		resume := at.Add(90 * time.Minute)
		suspended := runIDAt(0, "092000", "d3a3")
		resumer := runIDAt(0, "093000", "d4a4")
		pausedRun(t, f, suspended, "", 7, at)
		pausedNode(t, f, suspended, suspended, resume, false)
		seedResumerEnding(t, f, resumer, suspended, suspended, 7, at.Add(time.Minute), runstore.StatusSucceeded, runstore.OutcomeReady, true)

		got, _ := lsJSON(t, "--pr", "7", "--repo", "acme/app")
		for _, r := range got.Runs {
			if r.PRState != prStateReady {
				t.Errorf("row %s carries pr_state %q, want %q: the resumer left the pull request ready", r.RunID, r.PRState, prStateReady)
			}
		}
	})

	t.Run("a follow-up is admitted", func(t *testing.T) {
		f := newCloudFixture(t)
		resume := at.Add(90 * time.Minute)
		seedRoot(t, f, rootID, time.Now().Add(-time.Hour))
		suspended := wallRunIDAt(0, "170000", "a1a1")
		seedFollowUp(t, f, suspended, rootID, rootID, at, runstore.StatusPaused, true)
		pausedNode(t, f, suspended, rootID, resume, false)
		resumer := wallRunIDAt(0, "171000", "a2a2")
		seedResumerEnding(t, f, resumer, suspended, rootID, 7, at.Add(time.Minute), runstore.StatusHalted, runstore.OutcomeNone, true)

		if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID); err != nil {
			t.Fatalf("the follow-up was refused over a pause a run resumed: %v", err)
		}
		if n := len(f.run.Executions()); n != 1 {
			t.Fatalf("%d executions, want the follow-up's one: a resumed pause does not hold the chain", n)
		}
	})

	t.Run("the duplicate guard does not name the paused row as in flight", func(t *testing.T) {
		f := duplicateRig(t)
		resume := at.Add(90 * time.Minute)
		suspended := wallRunIDAt(0, "000700", "e1e1")
		pausedRun(t, f, suspended, duplicatePlan, 0, at)
		pausedNode(t, f, suspended, suspended, resume, false)
		// The run that resumed the pause carries the same plan task and ended
		// halted, so the task is held by the pull request it left and no run of
		// it is in flight. Before the resumer was read, the paused row was the
		// run in flight here and the refusal offered only a wait for a resume
		// that had already happened.
		resumer := wallRunIDAt(0, "000800", "e2e2")
		seedHaltedResumer(t, f, resumer, duplicatePlan, suspended, suspended, 7, at.Add(time.Minute))

		msg := dupRefused(t, f, "continue that pull request",
			"run", "--repo", "acme/app", "--run-id", dupNext, "--plan-task", duplicatePlan, "Add a feature")
		if strings.Contains(msg, "paused") {
			t.Errorf("the refusal names the paused row as in flight: %q", msg)
		}
		if strings.Contains(msg, task.ShortRun(suspended)) {
			t.Errorf("the refusal names the paused row %s: %q", task.ShortRun(suspended), msg)
		}
	})
}

// TestAPauseNoRunResumedStillStands keeps the cases the old reading got right:
// a pause nothing resumed still stands, a cancelled pause is over, and a pause
// whose resumer is itself still going is in flight through that run.
func TestAPauseNoRunResumedStillStands(t *testing.T) {
	const slug = "acme-app-3f9c1d2e4b5a6078"
	at := lsNow()
	standing := func(s, r string) (pauseFact, bool) { return pauseFact{resumeAt: at.Add(time.Hour)}, true }
	cancelled := func(s, r string) (pauseFact, bool) { return pauseFact{cancelled: true}, true }

	t.Run("a pause nothing resumed is paused", func(t *testing.T) {
		rows := []runview.Row{
			prStateRow(slug, runIDAt(0, "090020", "aa81"), at, runstore.StatusPaused, runstore.OutcomeNone, 81),
		}
		markPRStates(rows, nil, nil, standing)
		if rows[0].PRState != prStatePaused {
			t.Errorf("a pause nothing resumed carries pr_state %q, want %q", rows[0].PRState, prStatePaused)
		}
	})

	t.Run("a cancelled pause is over", func(t *testing.T) {
		rows := []runview.Row{
			prStateRow(slug, runIDAt(0, "090030", "aa82"), at, runstore.StatusPaused, runstore.OutcomeNone, 82),
		}
		markPRStates(rows, nil, nil, cancelled)
		if rows[0].PRState != prStateStalled {
			t.Errorf("a cancelled pause carries pr_state %q, want %q", rows[0].PRState, prStateStalled)
		}
	})

	t.Run("a resumer still running is in flight", func(t *testing.T) {
		pausedID, resumerID := runIDAt(0, "090040", "bb83"), runIDAt(0, "090041", "cc83")
		rows := []runview.Row{
			prStateRow(slug, pausedID, at, runstore.StatusPaused, runstore.OutcomeNone, 83),
			prStateRow(slug, resumerID, at.Add(time.Minute), runstore.StatusRunning, runstore.OutcomeNone, 83),
		}
		markPRStates(rows, nil, map[string]string{pauseRowKey(slug, pausedID): resumerID}, standing)
		for _, r := range rows {
			if r.PRState != prStateLive {
				t.Errorf("row %s carries pr_state %q, want %q: a run resumed the chain and is still going", r.RunID, r.PRState, prStateLive)
			}
		}
	})

	t.Run("a follow-up meets the resumer still running", func(t *testing.T) {
		f := newCloudFixture(t)
		resume := at.Add(90 * time.Minute)
		seedRoot(t, f, rootID, time.Now().Add(-time.Hour))
		suspended := wallRunIDAt(0, "172000", "a3a3")
		seedFollowUp(t, f, suspended, rootID, rootID, at, runstore.StatusPaused, true)
		pausedNode(t, f, suspended, rootID, resume, false)
		resumer := wallRunIDAt(0, "173000", "a4a4")
		dupLiveResumerRun(t, f, resumer, "", rootID, suspended, 7)

		wantRefused(t, f, "is still pending",
			"run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID)
	})
}

// resumerEvidence is what a resumer left beside its task, one entry per answer
// resumerStarted gives; nil is a resume that stored its task and never started.
var resumerEvidence = map[string]func(*testing.T, *runstore.Store){
	"a launch record": func(t *testing.T, s *runstore.Store) {
		if err := s.WriteLaunch(context.Background(), &runstore.Launch{Version: 1, RunID: s.RunID(), LaunchedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	},
	"a result and no launch record": func(t *testing.T, s *runstore.Store) {
		if err := s.WriteRecord(context.Background(), &runstore.Record{Version: 1, RunID: s.RunID(), Repo: "acme/app", Workflow: "web",
			Status: runstore.StatusRunning, StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	},
	"a cancel marker": func(t *testing.T, s *runstore.Store) {
		if err := s.RequestCancel(context.Background()); err != nil {
			t.Fatal(err)
		}
	},
}

// resumedByReaders answers who each of the four readers says resumed one overdue
// pause of PR 7, whose resumer holds a task and what evidence wrote beside it.
// doctor names no resumer, so its answer is the resumer where it is silent.
func resumedByReaders(t *testing.T, evidence func(*testing.T, *runstore.Store)) (resumer string, got map[string]string) {
	t.Helper()
	got = map[string]string{}

	f := newCloudFixture(t)
	due := time.Now().Add(-pauseOverdue - time.Hour)
	suspended := wallRunID(t, 3*time.Hour, "a1a1")
	resumer = wallRunID(t, time.Hour, "a2a2")
	pausedRun(t, f, suspended, "", 7, time.Now().Add(-3*time.Hour))
	pausedNode(t, f, suspended, suspended, due, false)
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	s := runstore.Open(b, appSlug, resumer)
	spec := followUpSpec(resumer, suspended, suspended, 7)
	spec.Resumes = suspended
	if err := s.CreateTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if evidence != nil {
		evidence(t, s)
	}

	rows, _ := lsJSON(t, "--since", "0")
	row, ok := findRow(rows.Runs, suspended)
	if !ok {
		t.Fatalf("runs ls does not list the paused run: %v", runIDs(rows.Runs))
	}
	got["runs ls"] = row.ResumedBy

	out, _, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Finished []struct {
			Run       string `json:"run"`
			ResumedBy string `json:"resumed_by"`
		} `json:"finished"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, r := range doc.Finished {
		if r.Run == suspended {
			seen, got["watch"] = true, r.ResumedBy
		}
	}
	if !seen {
		t.Fatalf("watch does not list the paused run: %s", out)
	}

	got["doctor"] = resumer
	if _, overdue := doctorCheckByID(doctorJSON(t).Checks, pauseOverdueCheckID); overdue {
		got["doctor"] = ""
	}

	df := newDaemonFixture(t)
	d, warned := df.daemon(t, "")
	p := df.seedPausedRun(t, suspended, 7, due)
	daemonResumer := df.seedResumerTask(t, p)
	if evidence != nil {
		evidence(t, df.runStore(t, daemonResumer))
	}
	if err := runstore.PutResumeIndex(context.Background(), df.pausesBucket(t), runstore.ResumeIndexEntry{
		Slug: appSlug, PausedRun: p.run, Resumer: daemonResumer, At: p.resume,
	}); err != nil {
		t.Fatal(err)
	}
	pauses, err := df.pauses(t, d, map[int]orchestrator.MergeState{7: orchestrator.MergeOpen}).Pauses(context.Background())
	if err != nil || len(pauses) != 1 {
		t.Fatalf("the daemon read %v, %v; want the one pause", pauses, err)
	}
	got["the daemon"] = pauses[0].ResumedBy
	if got["the daemon"] == daemonResumer {
		got["the daemon"] = resumer
	}
	if strings.Contains(warned.String(), "ended paused") {
		t.Errorf("the daemon warned about a resumer it could read:\n%s", warned.String())
	}
	return resumer, got
}

// TestAnUnstartedResumerLeavesThePauseStanding: a resume that stored its task and
// never started resumed nothing, for every reader; one with a launch record or a
// result did (D5184).
func TestAnUnstartedResumerLeavesThePauseStanding(t *testing.T) {
	t.Run("a task alone", func(t *testing.T) {
		_, got := resumedByReaders(t, nil)
		for reader, by := range got {
			if by != "" {
				t.Errorf("%s reads the pause as resumed by %s, which never started", reader, by)
			}
		}
	})
	for _, name := range []string{"a launch record", "a result and no launch record"} {
		t.Run(name, func(t *testing.T) {
			resumer, got := resumedByReaders(t, resumerEvidence[name])
			for reader, by := range got {
				if by != resumer {
					t.Errorf("%s reads the pause as resumed by %q, want %s", reader, by, resumer)
				}
			}
		})
	}
	t.Run("a resumer whose task is missing warns about nothing", func(t *testing.T) {
		f := newDaemonFixture(t)
		d, warned := f.daemon(t, "")
		p := f.seedPausedRun(t, wallRunID(t, 2*time.Hour, "abcd"), 7, time.Now().Add(-time.Hour))
		if err := runstore.PutResumeIndex(context.Background(), f.pausesBucket(t), runstore.ResumeIndexEntry{
			Slug: appSlug, PausedRun: p.run, Resumer: wallRunID(t, time.Hour, "beef"), At: p.resume,
		}); err != nil {
			t.Fatal(err)
		}
		pauses, err := f.pauses(t, d, nil).Pauses(context.Background())
		if err != nil || len(pauses) != 1 || pauses[0].ResumedBy != "" {
			t.Fatalf("the daemon read %+v, %v; want the pause standing", pauses, err)
		}
		if strings.Contains(warned.String(), "ended paused") {
			t.Errorf("the daemon warned about a resume that never stored its task:\n%s", warned.String())
		}
	})
}

// TestACancelledResumerEndsThePause: a resumer cancelled before it launched is a
// chain a person ended, so nothing resumes the pause again and nothing holds it.
func TestACancelledResumerEndsThePause(t *testing.T) {
	resumer, got := resumedByReaders(t, resumerEvidence["a cancel marker"])
	for reader, by := range got {
		if by != resumer {
			t.Errorf("%s reads the pause as resumed by %q, want %s", reader, by, resumer)
		}
	}
}

// TestAPauseWhoseResumerCannotBeReadIsNotActedOn: a launch record that could not
// be read is not a resume that never started. The daemon starts no second run and
// says why, and the overdue figures leave the pause out.
func TestAPauseWhoseResumerCannotBeReadIsNotActedOn(t *testing.T) {
	f := newDaemonFixture(t)
	p := f.seedPausedRun(t, wallRunID(t, 3*time.Hour, "a1a1"), 7, time.Now().Add(-pauseOverdue-time.Hour))
	resumer := f.seedResumerTask(t, p)
	if err := runstore.PutResumeIndex(context.Background(), f.pausesBucket(t), runstore.ResumeIndexEntry{
		Slug: appSlug, PausedRun: p.run, Resumer: resumer, At: p.resume,
	}); err != nil {
		t.Fatal(err)
	}
	gen := genObjectsOf(t, f.cloudFixture)
	gen.failing = map[string]bool{runstore.Open(nil, appSlug, resumer).Prefix() + "launch.json": true}
	installGenBucket(t, f.cloudFixture, gen)
	d, warned := f.daemon(t, "")
	pauses, err := f.pauses(t, d, nil).Pauses(context.Background())
	if err != nil || len(pauses) != 1 || pauses[0].ResumedBy != resumer {
		t.Fatalf("the daemon read %+v, %v; want the pause held by %s", pauses, err, resumer)
	}
	if !strings.Contains(warned.String(), "started could not be read (") {
		t.Errorf("the daemon does not say why it left the pause:\n%s", warned.String())
	}

	var said strings.Builder
	fig := pauseFigures(context.Background(), d.env.bucket, d.db,
		func(format string, a ...any) { fmt.Fprintf(&said, format, a...) }, time.Now())
	if fig.paused != 0 || len(fig.overdue) != 0 || fig.unread == nil {
		t.Errorf("paused, overdue, unread = %d, %v, %v; want the pause in neither figure and the cause", fig.paused, fig.overdue, fig.unread)
	}
	c, ok := doctorCheckByID(doctorJSON(t).Checks, pauseUnreadCheckID)
	if !ok || !strings.Contains(c.Problem, "the bucket did not answer") || len(c.Problem)+1+len(c.Fix) > 140 {
		t.Errorf("doctor's line about the pause it could not read = %+v, %v; want the cause, under 140 characters", c, ok)
	}
	if out, _, _ := execute(t, "doctor"); !strings.Contains(out, "the bucket did") {
		t.Errorf("doctor's screen does not show the cause:\n%s", out)
	}
	if !strings.Contains(said.String(), "started could not be read (") {
		t.Errorf("the scan does not say what it could not read: %q", said.String())
	}
}

// TestAFollowUpIsRefusedWhileAResumeIsUnstarted: the resume may still be retried,
// so both launch guards hold the chain, and the follow-up's refusal names the way
// out in full, since cancel takes no ending.
func TestAFollowUpIsRefusedWhileAResumeIsUnstarted(t *testing.T) {
	at := time.Now()
	resume := at.Add(-time.Hour)

	t.Run("a follow-up", func(t *testing.T) {
		f := newCloudFixture(t)
		seedRoot(t, f, rootID, at.Add(-time.Hour))
		suspended := wallRunID(t, 3*time.Hour, "a1a1")
		seedFollowUp(t, f, suspended, rootID, rootID, at, runstore.StatusPaused, true)
		pausedNode(t, f, suspended, rootID, resume, false)
		spec := followUpSpec(wallRunID(t, time.Hour, "a2a2"), rootID, suspended, 7)
		spec.Resumes = suspended
		seedSpec(t, f, spec, false)

		_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "`fugaro cancel "+suspended+"`") {
			t.Fatalf("err = %v, want a refusal naming the cancel of %s", err, suspended)
		}
		if n := len(err.Error()); n > 140 {
			t.Errorf("the refusal is %d characters, want at most 140: %v", n, err)
		}
		if n := len(f.run.Executions()); n != 0 {
			t.Errorf("%d executions, want none", n)
		}
	})

	t.Run("a duplicate launch", func(t *testing.T) {
		f := duplicateRig(t)
		suspended := wallRunID(t, 3*time.Hour, "e1e1")
		pausedRun(t, f, suspended, duplicatePlan, 7, at)
		pausedNode(t, f, suspended, suspended, resume, false)
		spec := followUpSpec(wallRunID(t, time.Hour, "e2e2"), suspended, suspended, 7)
		spec.Resumes = suspended
		seedSpec(t, f, spec, false)

		dupRefused(t, f, "is still paused until",
			"run", "--repo", "acme/app", "--run-id", dupNext, "--plan-task", duplicatePlan, "Add a feature")
	})
}
