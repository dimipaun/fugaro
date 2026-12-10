package cli

//fugaro:labels update

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_runindex_test.go is RI5's step as the owner meets it: one `fugaro
// update` rebuilds an installation's run index when it is behind, by the same
// walk `fugaro runs reindex` starts, over an installation whose runs are going
// right now.
//
// What the suite holds is the whole of the claim: the walk runs and the summary
// lands complete, the doctor check is quiet afterwards, an index that is not
// behind is left alone -- by the check's own condition, so a bucket holding more
// runs than a current index does not move it -- a bucket or a database the step
// cannot reach is a warning carrying its cause and never a failed update, and
// the fences the steps beside it keep are kept here too.

// reindexConvergeRig is the update door's own fixture with the two things the
// step writes to: the installation's Firestore (the index) and the runs bucket.
// The database is the rig's own fake rather than a second one, because the
// config the update loads -- the project config registerInstallation copied out
// of the rig's -- already names it.
func reindexConvergeRig(t *testing.T) (*convergeRig, *gcpfake.Firestore) {
	t.Helper()
	r := newConvergeRig(t, currentNode())
	// A fresh Firebase project has no Firestore database (newFBRigFor), and
	// the update's own firebase stage creates one where it is missing. The
	// fixture's project is one the update leaves alone, so the database the
	// index lives in is put there for this step to write into.
	r.fs.SetDatabase("us-east5")
	r.run.AddJob(infra.HistoryJob, "1", "2Gi")
	return r, r.fs
}

// TestUpdateRebuildsTheRunIndexWithARunInFlight is RI5's step and the HARD RULE
// together (docs/design/update-in-flight.md): an installation whose runs are
// going is upgraded exactly as an idle one is. The walk reads the runs bucket
// and writes the index and its summary, and the run in flight is neither waited
// for nor written to: its own later writes all still land.
func TestUpdateRebuildsTheRunIndexWithARunInFlight(t *testing.T) {
	r, fs := reindexConvergeRig(t)
	seedIncompleteIndex(t, fs)
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	// The two lines the step prints: what it is about to walk, and that it
	// reached the end. The fixture's bucket holds no run of its own, so the
	// count is zero and the walk finishes in one pass.
	if !strings.Contains(out, "run index: rebuilding from the runs bucket: 0 run(s) to walk") {
		t.Fatalf("the update does not say what it is about to walk:\n%s", out)
	}
	if !strings.Contains(out, "run index: rebuilt over the runs bucket's 0 run(s)") {
		t.Fatalf("the update does not say the rebuild reached the end:\n%s", out)
	}
	// The note about the runs in flight is the door's own: the step adds no
	// second line about them and waits for none of them.
	if line := inFlightLine(t, out); !strings.Contains(line, "1 run in flight") {
		t.Errorf("the update's note does not count the run in flight:\n%s", line)
	}
	if !summaryComplete(t, fs) {
		sum, _ := fs.Value(runindex.SummaryCollection, runindex.SummaryDocument)
		t.Fatalf("the walk did not latch the summary complete: %#v", sum)
	}

	// And the run in flight goes on: its lease, its ledger, its counters, its
	// record and its review session all still land.
	run.laterWrites(t, r)
}

// TestUpdateRebuildsABehindIndexAndDoctorGoesQuiet is the state the owner
// meets: `fugaro doctor` reports run-index-incomplete because the index holds
// none of the runs the bucket holds, and the one command they already run --
// `fugaro update` -- rebuilds it, after which doctor has nothing to say. The
// walk is runindex's own, so the entries it writes are the ones `fugaro runs
// reindex` writes.
func TestUpdateRebuildsABehindIndexAndDoctorGoesQuiet(t *testing.T) {
	e, out, _, _, fs := reindexStepEngine(t)
	ids := seedIndexRuns(t, e.lc, appSlug, 4)
	seedIncompleteIndex(t, fs)

	before := doctorRunIndexChecks(context.Background(), e.lc)
	if len(before) != 1 || before[0].ID != runIndexIncompleteCheckID {
		t.Fatalf("doctor does not report the index as behind before the update: %+v", before)
	}

	e.reindexRunIndex(context.Background())

	if !strings.Contains(out.String(), "run index: rebuilding from the runs bucket: 4 run(s) to walk") {
		t.Fatalf("the update does not say what it is about to walk:\n%s", out)
	}
	if !strings.Contains(out.String(), "run index: rebuilt over the runs bucket's 4 run(s)") {
		t.Fatalf("the update does not say the rebuild reached the end:\n%s", out)
	}
	sum, ok := fs.Value(runindex.SummaryCollection, runindex.SummaryDocument)
	if !ok {
		t.Fatal("the rebuild left no summary")
	}
	if !summaryComplete(t, fs) {
		t.Fatalf("the rebuilt summary is not complete: %v", sum)
	}
	if sum["runs"] != int64(4) {
		t.Fatalf("the rebuilt summary holds %v runs, want 4", sum["runs"])
	}
	for _, id := range ids {
		if _, ok := fs.Value(runindex.EntriesCollection, id); !ok {
			t.Errorf("the rebuild left no index entry for %s", id)
		}
	}
	if after := doctorRunIndexChecks(context.Background(), e.lc); len(after) != 0 {
		t.Fatalf("doctor still reports the index after the update rebuilt it: %+v", after)
	}
}

// TestUpdateLeavesACompleteIndexAlone: the walk reads every run in the bucket,
// so an index that is complete and folded within the days the budget database
// keeps is left exactly as it stands -- no lease, no entry, no rewrite of the
// summary, and no listing of the bucket at all. `fugaro runs reindex` is the
// command that asks for a rebuild by hand.
func TestUpdateLeavesACompleteIndexAlone(t *testing.T) {
	e, out, db, _, fs := reindexStepEngine(t)
	seedIndexRuns(t, e.lc, appSlug, 3)
	seedCompleteIndex(t, fs, 3)

	e.reindexRunIndex(context.Background())

	assertIndexUntouched(t, out, db, fs, 3)
}

// TestUpdateLeavesACurrentIndexAloneThoughTheBucketHoldsMore is the state of an
// installation whose runs are going: the index is complete and folded now, and
// the bucket holds more runs than it does, because a run has landed since the
// last fold or because a run directory holds no record to fold. That is the
// state `fugaro doctor` is quiet about, and it is not an index that is behind:
// a rebuild over it would begin by marking the summary incomplete (Fold.Walk),
// so an active installation's index would read as run-index-incomplete for the
// length of every walk. The bucket's count is the progress line's figure and
// never the gate.
func TestUpdateLeavesACurrentIndexAloneThoughTheBucketHoldsMore(t *testing.T) {
	e, out, db, _, fs := reindexStepEngine(t)
	seedIndexRuns(t, e.lc, appSlug, 4)
	seedCompleteIndex(t, fs, 3)

	e.reindexRunIndex(context.Background())

	assertIndexUntouched(t, out, db, fs, 3)
}

// assertIndexUntouched is what a step with nothing to do leaves behind: no
// line, no writer lease, no index entry, and the summary exactly as it stood.
func assertIndexUntouched(t *testing.T, out *strings.Builder, db *gcpfake.RTDB, fs *gcpfake.Firestore, runs int64) {
	t.Helper()
	if strings.Contains(out.String(), "run index:") {
		t.Fatalf("the step said something about a run index it had nothing to do with:\n%s", out)
	}
	if got := db.Value(runindex.PathLease); got != nil {
		t.Fatalf("the step took the writer lease over an index that is not behind: %#v", got)
	}
	if ids := fs.IDs(runindex.EntriesCollection); len(ids) != 0 {
		t.Fatalf("the step walked the bucket into an index that is not behind: %v", ids)
	}
	sum, _ := fs.Value(runindex.SummaryCollection, runindex.SummaryDocument)
	if sum["runs"] != runs {
		t.Fatalf("the step rewrote the summary of an index that is not behind: %v", sum)
	}
}

// TestUpdateSkipsTheRebuildWhenTheIndexIsAbsent: an installation whose index
// has never been built carries no summary document at all, which is not an
// index that is behind. There is nothing to rebuild, the history job's first
// fold builds it, and the step says nothing -- the same silence doctor keeps
// for the same document (doctor_runindex.go).
func TestUpdateSkipsTheRebuildWhenTheIndexIsAbsent(t *testing.T) {
	e, out, db, _, fs := reindexStepEngine(t)
	seedIndexRuns(t, e.lc, appSlug, 2)

	e.reindexRunIndex(context.Background())

	if strings.Contains(out.String(), "run index:") {
		t.Fatalf("an update over an index that was never built said something about it:\n%s", out)
	}
	if got := db.Value(runindex.PathLease); got != nil {
		t.Fatalf("the step took the writer lease over an index that does not exist: %#v", got)
	}
	if ids := fs.IDs(runindex.EntriesCollection); len(ids) != 0 {
		t.Fatalf("the step walked the bucket into an index that does not exist: %v", ids)
	}
}

// TestUpdateContinuesAResumableWalk is what makes a second update a
// continuation and not a restart (RI5, F39): a pass that ran out of its bound
// left its position beside the writer lease, and this update's pass reads that
// position and walks only what comes after it. The two runs the previous pass
// had already walked are left to the entries it wrote, which the fixture does
// not seed -- the walk trusts its cursor, which is the whole of the claim.
func TestUpdateContinuesAResumableWalk(t *testing.T) {
	e, _, db, _, fs := reindexStepEngine(t)
	ids := seedIndexRuns(t, e.lc, appSlug, 4)
	seedIncompleteIndex(t, fs)
	at := time.Now().UTC()
	db.Set(runindex.PathLease, map[string]any{
		"holder": "fugaro-runs-reindex", "at": at, "expires_at": at.Add(-time.Minute),
		"cursor": runindex.Cursor{Slug: appSlug, RunID: ids[1]}.Encode(),
	})

	e.reindexRunIndex(context.Background())

	for _, id := range ids[:2] {
		if _, ok := fs.Value(runindex.EntriesCollection, id); ok {
			t.Errorf("the resumed walk upserted %s, which the pass before it had already walked", id)
		}
	}
	for _, id := range ids[2:] {
		if _, ok := fs.Value(runindex.EntriesCollection, id); !ok {
			t.Errorf("the resumed walk did not upsert %s, the run after its position", id)
		}
	}
}

// TestUpdateLeavesTheRebuildToTheWriterThatHoldsTheLease: the history job's own
// sweep and a reindex execution take the same writer lease, so a step that
// finds one fresh reads nothing and writes nothing. The walk it is on is the
// one the index is owed, and the step says whose it is rather than walking
// beside it.
func TestUpdateLeavesTheRebuildToTheWriterThatHoldsTheLease(t *testing.T) {
	e, out, db, _, fs := reindexStepEngine(t)
	seedIndexRuns(t, e.lc, appSlug, 2)
	seedIncompleteIndex(t, fs)
	at := time.Now().UTC()
	db.Set(runindex.PathLease, map[string]any{
		"holder": "fugaro-history-abc", "at": at, "expires_at": at.Add(30 * time.Minute),
	})

	e.reindexRunIndex(context.Background())

	if !strings.Contains(out.String(), "fugaro-history-abc holds the index, so nothing was walked") {
		t.Fatalf("the step does not say whose walk the index is already on:\n%s", out)
	}
	if ids := fs.IDs(runindex.EntriesCollection); len(ids) != 0 {
		t.Fatalf("the step walked the bucket while another writer held the lease: %v", ids)
	}
}

// TestUpdateWarnsWhenTheRunsBucketCannotBeRead: a bucket the step cannot open
// is a warning carrying the real cause and never a failed upgrade (the HARD
// RULE), and the next `fugaro update` tries again.
func TestUpdateWarnsWhenTheRunsBucketCannotBeRead(t *testing.T) {
	e, out, _, _, fs := reindexStepEngine(t)
	seedIncompleteIndex(t, fs)
	boom := errors.New("the bucket is unreachable")
	prev := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return nil, boom }
	t.Cleanup(func() { sharedBucketOpener = prev })

	e.reindexRunIndex(context.Background())

	if !strings.Contains(out.String(), "the run index was not rebuilt") || !strings.Contains(out.String(), "the bucket is unreachable") {
		t.Fatalf("the step does not skip the rebuild with its cause:\n%s", out)
	}
}

// TestUpdateReindexLeavesAGSBucketBehindFakeEndpointsAlone pins the fence that
// keeps a config with fake endpoints from opening the real gs:// bucket.
func TestUpdateReindexLeavesAGSBucketBehindFakeEndpointsAlone(t *testing.T) {
	e, out, db, _, fs := reindexStepEngine(t)
	seedIncompleteIndex(t, fs)
	e.lc.Bucket = "gs://fugaro-runs-" + initProject
	prev := skipGSOnFakeEndpoints
	skipGSOnFakeEndpoints = true
	t.Cleanup(func() { skipGSOnFakeEndpoints = prev })

	e.reindexRunIndex(context.Background())

	if out.Len() != 0 || db.Value(runindex.PathLease) != nil {
		t.Fatalf("the step reached past the fence: %q", out)
	}
}

// TestUpdateReindexWritesNothingOutsideTheUpdateDoor: the step is `fugaro
// update`'s, and it keeps the fences the steps beside it keep (update.go's
// writeAdminList, update_summary.go's backfillRunSummary): `fugaro setup`
// converges the same installation through the same hook (init_stages.go's
// outcome), `--plan-only` writes nothing at all, and a coding agent's session
// under a marker changes nothing outside this machine unless the managed gate
// is the read that stands in for this run's confirmations (D1016).
//
// What is asserted is whether the step reached the installation's cloud at
// all -- the walk latches the summary complete -- which is the difference
// between "the step decided not to write" and "the step had nothing to write".
func TestUpdateReindexWritesNothingOutsideTheUpdateDoor(t *testing.T) {
	cases := []struct {
		name  string
		fence func(t *testing.T, e *initEngine)
		// reached is whether the step is expected to touch the cloud: the three
		// fenced cases never build a client, the two admitted ones do.
		reached bool
	}{
		{"fugaro setup", func(_ *testing.T, e *initEngine) { e.r.o.door = setupDoor.name }, false},
		{"--plan-only", func(_ *testing.T, e *initEngine) { e.r.o.planOnly = true }, false},
		{"a coding agent's session", func(t *testing.T, _ *initEngine) { agentSession(t) }, false},
		{"a coding agent's session in a managed project", func(t *testing.T, e *initEngine) {
			agentSession(t)
			e.r.gate = &initGate{managed: true}
		}, true},
		{"the update door at the owner's terminal", func(*testing.T, *initEngine) {}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, _, _, _, fs := reindexStepEngine(t)
			seedIncompleteIndex(t, fs)
			c.fence(t, e)
			e.reindexRunIndex(context.Background())
			if reached := summaryComplete(t, fs); reached != c.reached {
				t.Errorf("the step reached the installation's cloud: %v, want %v: what keeps it out of one is the door it is reached by, the preview it runs under and the session it is in", reached, c.reached)
			}
		})
	}
}

// seedIndexRuns puts n runs of one repository in the installation's runs
// bucket, newest first, each with the task and record the walk folds into an
// index entry. It answers their run IDs in the order the listing gives them.
func seedIndexRuns(t *testing.T, lc *localcfg.Config, slug string, n int) []string {
	t.Helper()
	ctx := context.Background()
	b, err := blobx.Open(ctx, lc.BucketURL())
	if err != nil {
		t.Fatalf("opening the runs bucket: %v", err)
	}
	defer b.Close()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	ids := make([]string, 0, n)
	for i := range n {
		id := at.Add(-time.Duration(i)*time.Hour).Format("20060102-150405") + "-abcd"
		ids = append(ids, id)
		s := runstore.Open(b.Bucket, slug, id)
		if err := s.WriteTask(ctx, &task.Spec{Version: 1, RunID: id, Repo: slug, Ref: "main", Task: "x"}); err != nil {
			t.Fatalf("seeding %s: %v", id, err)
		}
		fin := at.Add(-time.Duration(i) * time.Hour)
		if err := s.WriteRecord(ctx, &runstore.Record{Version: 1, RunID: id, Repo: slug,
			Status: runstore.StatusSucceeded, StartedAt: fin.Add(-time.Hour), FinishedAt: &fin}); err != nil {
			t.Fatalf("seeding %s: %v", id, err)
		}
	}
	return ids
}

// seedIncompleteIndex is the summary an installation whose index has never
// reached the end of history carries: the walk is owed, and it holds none of
// the bucket's runs.
func seedIncompleteIndex(t *testing.T, fs *gcpfake.Firestore) {
	t.Helper()
	fs.Set(runindex.SummaryCollection, runindex.SummaryDocument,
		map[string]any{"version": int64(1), "complete": false, "runs": int64(0)})
}

// seedCompleteIndex is the summary of an index that has caught up: complete,
// folded now, and holding runs of its own.
func seedCompleteIndex(t *testing.T, fs *gcpfake.Firestore, runs int64) {
	t.Helper()
	at := time.Now().UTC()
	fs.Set(runindex.SummaryCollection, runindex.SummaryDocument,
		map[string]any{"version": int64(1), "complete": true, "folded_through": at, "updated_at": at, "runs": runs})
}

// summaryComplete reports whether the installation's summary says the walk
// reached the end of history.
func summaryComplete(t *testing.T, fs *gcpfake.Firestore) bool {
	t.Helper()
	sum, ok := fs.Value(runindex.SummaryCollection, runindex.SummaryDocument)
	if !ok {
		return false
	}
	done, _ := sum["complete"].(bool)
	return done
}

// reindexStepEngine is the step's fixture without the call: the engine, where
// the step writes what it prints, the installation's budget database, its
// history job and its Firestore -- the things a step that got past its fences
// reads and writes. A test that has to say something about the run the step is
// reached by rather than about the step alone -- the door, the preview, the
// session, the gate -- takes the engine, sets that, and calls reindexRunIndex
// itself.
//
// The database is the fake the harness adopts (the project name and the mark
// every writer asks for), the job is the Run fake and the Firestore is a fresh
// fake the config names, so a step that got past its fences finds a database it
// may write, a bucket it may walk and a job it may start, and says what it did
// rather than failing on a missing endpoint.
func reindexStepEngine(t *testing.T) (e *initEngine, out *strings.Builder, db *gcpfake.RTDB, job *gcpfake.Run, fs *gcpfake.Firestore) {
	t.Helper()
	db = gcpfake.NewRTDB(t)
	adoptBudgetFake(db)
	job = gcpfake.NewRun(t)
	job.Project, job.Region = initProject, "us-east5"
	job.AddJob(infra.HistoryJob, "1", "2Gi")
	fs = gcpfake.NewFirestore(t)
	lc := &localcfg.Config{
		Version: 1, Name: initProjectName, GCPProject: initProject, Region: "us-east5",
		RunsBucket: "fugaro-runs-" + initProject,
		Bucket:     "file://" + t.TempDir(),
		Budget:     &localcfg.Budget{Mode: "enforce", PerRunUSD: 5, RTDBURL: db.URL, FirebaseProject: initProject},
		Endpoints:  localcfg.Endpoints{NoAuth: true, Firestore: fs.URL, Run: job.URL + "/"},
	}
	out = &strings.Builder{}
	e = &initEngine{r: &initRun{o: &initOptions{door: updateDoor.name}, w: out}, lc: lc}
	return e, out, db, job, fs
}
