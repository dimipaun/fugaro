package cli

//fugaro:labels runs

// runs_index_state_test.go is the read-count measurement this change is
// accepted on: `runs ls --state paused`, `--state running` and `--pr N` must
// read O(rows returned) objects of the runs bucket and never the window, which
// is what makes them seconds again on an installation with weeks of history.
//
// The fixture is an installation whose bucket holds stateIndexHistory runs
// across the last week -- stateIndexPaused of them paused, stateIndexRunning
// running, a dozen on pull request 7 -- and whose run index carries an entry
// for every one of them, a complete summary and a fold stamp in the window. A
// listing that answers from the index reads the handful of runs the index
// names; a listing that fell back to the window walks every run of the bucket
// and reads its objects, so the two are told apart by the bucket's own counts
// (the reads and the listings it served), whatever the wall clock says.
//
// The counts are printed, not only asserted: the number is the finding this
// file exists for, and a change that moves it says so in the test log.

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const (
	// stateIndexHistory is the window's runs: enough that a window read is
	// unmistakable from an index read, small enough that the fixture is quick.
	stateIndexHistory = 600
	stateIndexPaused  = 40
	stateIndexRunning = 20
	// stateIndexPR is the pull request a dozen of the window's runs are on.
	stateIndexPR     = 7
	stateIndexPRRuns = 12
	// stateIndexGap is how far apart the window's runs are, so the day a --pr
	// read unions with its index is a known slice of the window.
	stateIndexGap = 13 * time.Minute
	// stateIndexObjectReads caps what an index-answered listing may spend on
	// the bucket: three objects a row (task, launch, record), with room to
	// spare. A window read of the same listing spends three times the history.
	stateIndexObjectReads = stateIndexPaused * 5
	// stateIndexListings is the most bucket listings an index-answered listing
	// may walk. The index names the runs to read and lists nothing (D3205); the
	// one or two a live or --pr read still makes are the claim window and the
	// pull request's own recent window, bounded by a day and never by history.
	stateIndexListings = 4
)

// stateIndexDayReads caps what a --pr read may spend on the bucket: the pull
// request's own runs from the index, beside the last day's window, which
// prIndexRecent bounds and the window's history does not (D2964 keeps that
// union: the index is written by the folds, and the reader refuses overlay rows
// for a pull-request filter, so a run that changed since the last fold reaches
// the listing only through the day). Five objects a run, the same room the
// state cap leaves, and the whole of the window is six times the day.
func stateIndexDayReads(dayRuns int) int { return dayRuns * 5 }

// stateIndexRig is the installation the three reads are measured against.
type stateIndexRig struct {
	f  *cloudFixture
	fs *gcpfake.Firestore
	b  *lsWidthDriver
	// history, paused and running are the shape the rig seeded, so a test that
	// needs another one (more paused runs than the index answers with) asks for
	// it rather than reading the defaults.
	history, paused, running int
}

// newStateIndexRig seeds the history, the index and the counting bucket.
func newStateIndexRig(t *testing.T, at time.Time) *stateIndexRig {
	t.Helper()
	return newStateIndexRigShape(t, at, stateIndexHistory, stateIndexPaused, stateIndexRunning)
}

// newStateIndexRigShape is newStateIndexRig with the window's shape chosen by
// the caller.
func newStateIndexRigShape(t *testing.T, at time.Time, history, paused, running int) *stateIndexRig {
	t.Helper()
	f := newCloudFixture(t)
	fs := gcpfake.NewFirestore(t)
	// The installation has been through `fugaro update`, so its composite
	// indexes are there: a state's window is a range beside an equality, and
	// Firestore refuses that query until the index a state is read with exists
	// (status_updated_at, contract-index.md).
	fs.BuildIndexes()
	// The installation's own index: a Firestore at endpoints.firestore and the
	// Firebase project it lives in, as every read of the index is opened
	// (openRunIndex, runindex_wire.go).
	rewriteConfig(t, "endpoints: { ", "endpoints: { firestore: "+fs.URL+"/, ")
	rewriteConfig(t, "budget: { ", "budget: { firebase_project: proj-1234, ")
	r := &stateIndexRig{f: f, fs: fs, history: history, paused: paused, running: running}
	r.seed(t, at)
	// The counting bucket goes over the objects the seeding wrote, after every
	// seed, so the reads the commands make are what it counts.
	r.b = lsLimitFixture(t, f)
	return r
}

// seed writes the window's runs -- objects in the bucket and one entry each in
// the index -- and the installation's complete summary.
func (r *stateIndexRig) seed(t *testing.T, at time.Time) {
	t.Helper()
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, r.f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for i := range r.history {
		// Newest first, stateIndexGap apart, so every run of the fixture is
		// inside the seven-day window a default listing reads and the ids are
		// unique.
		when := at.Add(-time.Duration(i) * stateIndexGap)
		id := mintRunID(func() time.Time { return at }, time.Duration(i)*stateIndexGap, fmt.Sprintf("%04x", i))
		status, pr := runstore.StatusSucceeded, 0
		switch {
		case i < r.paused:
			status = runstore.StatusPaused
		case i < r.paused+r.running:
			status = runstore.StatusRunning
		case i < r.paused+r.running+stateIndexPRRuns:
			pr = stateIndexPR
		}
		finished := when.Add(time.Minute)
		rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
			Status: status, StartedAt: when, FinishedAt: &finished}
		if status == runstore.StatusRunning {
			rec.FinishedAt = nil
		}
		if pr != 0 {
			rec.PR = &runstore.PRRef{Number: pr, URL: "https://github.com/acme/app/pull/7"}
		}
		s := runstore.Open(b, appSlug, id)
		spec := firstRunSpec(id)
		if pr != 0 {
			spec = followUpSpec(id, id, id, pr)
		}
		if err := s.CreateTask(ctx, spec); err != nil {
			t.Fatal(err)
		}
		if err := s.WriteRecord(ctx, rec); err != nil {
			t.Fatal(err)
		}
		// A run that is going has a live execution the backend still reports,
		// so the live query (--state running) finds it the way it finds one on
		// a real installation: its launch.json names the execution, and the
		// execution is running.
		if status == runstore.StatusRunning {
			exec := startRunExecution(r.f, testutil.JobNamed(appSlug, "web"), appSlug, id)
			if err := s.WriteLaunch(ctx, &runstore.Launch{Version: 1, RunID: id, Execution: exec, LaunchedAt: when}); err != nil {
				t.Fatal(err)
			}
			r.f.run.SetState(exec, backend.StateRunning)
		}
		r.fs.Set(runindex.EntryCollection, id, indexEntryDoc(t, runindex.Entry{
			RunID: id, Slug: appSlug, Repo: "acme/app", UpdatedAt: when,
			Status: status, PR: pr, Workflow: "web", Record: rec,
			Launch: &runstore.Launch{Version: 1, RunID: id, LaunchedAt: when},
		}))
	}
	r.fs.Set(runindex.SummaryCollection, runindex.SummaryDocument, indexSummaryDoc(t, at, r.history))
}

// run executes one listing and answers its rows with what the bucket served:
// the objects read and the listings walked.
func (r *stateIndexRig) run(t *testing.T, args ...string) (lsOut, int, int) {
	t.Helper()
	beforeReads, beforeLists := len(r.b.keysRead()), r.b.listingCount()
	got, _ := lsJSON(t, args...)
	return got, len(r.b.keysRead()) - beforeReads, r.b.listingCount() - beforeLists
}

// stateIndexIDs is the run ids of the rows, sorted, so two readings are
// compared as sets of runs whatever order they printed in.
func stateIndexIDs(rows []runview.Row) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.RunID)
	}
	slices.Sort(ids)
	return ids
}

// TestStateAndPRReadTheIndex is the claim: --state paused, --state running and
// --pr N read O(rows returned) objects of the bucket and never the whole
// window, and the same rows the window would print. --pr N reads the index
// plus the last day, so its bound is a day and not the window (D2964).
func TestStateAndPRReadTheIndex(t *testing.T) {
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	at := time.Now().UTC().Truncate(time.Second)
	lsNow = func() time.Time { return at }
	rig := newStateIndexRig(t, at)
	// A day of the window, the bound a --pr read is held to beside its index.
	dayRuns := int(24*time.Hour/stateIndexGap) + 1

	for _, c := range []struct {
		name string
		args []string
		want int
		cap  int
		why  string
	}{
		{"--state paused", []string{"--state", string(runstore.StatusPaused)}, stateIndexPaused, stateIndexObjectReads,
			"a listing the index answers reads the runs it names, three objects each, never the " + fmt.Sprint(stateIndexHistory) + "-run window"},
		{"--state running", []string{"--state", string(runstore.StatusRunning)}, stateIndexRunning, stateIndexObjectReads,
			"the live set names the runs that are going, three objects each, never the " + fmt.Sprint(stateIndexHistory) + "-run window"},
		{"--pr 7", []string{"--pr", fmt.Sprint(stateIndexPR), "--repo", "acme/app"}, stateIndexPRRuns, stateIndexDayReads(dayRuns),
			"a --pr read is the index's own runs plus the last day, which prIndexRecent bounds and the window's history does not"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, reads, listings := rig.run(t, c.args...)
			t.Logf("%s: %d rows, %d objects read, %d bucket listings (window holds %d runs)",
				c.name, len(got.Runs), reads, listings, stateIndexHistory)
			if len(got.Runs) != c.want {
				t.Errorf("%s listed %d rows, want %d", c.name, len(got.Runs), c.want)
			}
			if reads > c.cap {
				t.Errorf("%s read %d objects of the runs bucket for %d rows (cap %d): %s",
					c.name, reads, len(got.Runs), c.cap, c.why)
			}
			if listings > stateIndexListings {
				t.Errorf("%s walked the runs bucket %d times: an index-answered listing lists the bucket only for the bounded recent and claim windows, never the window",
					c.name, listings)
			}
		})
	}

	// The index and the window answer with the same rows, field for field: the
	// two are one listing's two readings, and a page of the index that dropped
	// or added a run is the one thing the index's contract forbids (D3215).
	for _, state := range []string{string(runstore.StatusPaused), string(runstore.StatusRunning)} {
		got, _, _ := rig.run(t, "--state", state)
		if scan := scanState(t, rig.f, state); jsonRows(t, got.Runs) != jsonRows(t, scan) {
			t.Errorf("--state %s = %s, the scan's rows are %s", state, jsonRows(t, got.Runs), jsonRows(t, scan))
		}
	}
}

// TestStateListingHoldsTheWholeWindow: a state listing the index answers is
// every run of that state in the window and not a page of them. The index
// serves a state by its sort key and not the window's run id, so the window
// comes in as the sort key's own range (UpdatedAfter) -- a superset of the
// window -- and the listing holds the same runs a scan does, however many.
//
// The rig seeds more paused runs than one page of the default listing
// (lsIndexPage), and the assertion is that all of them are listed: a state
// listing that answered with the newest page would silently under-report every
// state a week holds more than 50 of, and its total would be that page's.
func TestStateListingHoldsTheWholeWindow(t *testing.T) {
	defer func(old func() time.Time) { lsNow = old }(lsNow)
	at := time.Now().UTC().Truncate(time.Second)
	lsNow = func() time.Time { return at }
	const paused = lsIndexPage * 2
	rig := newStateIndexRigShape(t, at, stateIndexHistory, paused, stateIndexRunning)

	got, reads, _ := rig.run(t, "--state", string(runstore.StatusPaused))
	t.Logf("--state paused: %d rows for %d paused runs in the window, %d objects read",
		len(got.Runs), paused, reads)
	if len(got.Runs) != paused {
		t.Errorf("--state paused listed %d rows of %d paused runs in the window, want all of them: a state listing is every run of that state the window holds, never a page",
			len(got.Runs), paused)
	}
	// The read is bounded by the runs of that state, not by the window: the
	// window's 600 runs would be three times this cap.
	if reads > paused*5 {
		t.Errorf("--state paused read %d objects for %d rows: the index names the runs of the state, three objects a run, never the %d-run window",
			reads, paused, stateIndexHistory)
	}
	if scan := scanState(t, rig.f, string(runstore.StatusPaused)); jsonRows(t, got.Runs) != jsonRows(t, scan) {
		t.Errorf("--state paused = %s, the scan's rows are %s", jsonRows(t, got.Runs), jsonRows(t, scan))
	}
}
