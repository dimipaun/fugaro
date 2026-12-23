package cli

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// update_runindex.go is RI5's step of the upgrade: the run index an installation
// of the release behind has never built, or has stopped building, is rebuilt
// here, by the same walk `fugaro runs reindex` starts.
//
// The index is a derived object like the run summaries beside it
// (update_summary.go) and the checkout's backlog (update_backlog.go), so nothing
// here may fail the update: a rebuild this run could not finish is one the next
// `fugaro update` carries on, and `fugaro runs reindex` asks for one by hand.
//
// It is the walk and not a mark-and-start (RI5). `fugaro update` is the whole
// upgrade (the HARD RULE), so the state `fugaro doctor` reports as
// run-index-incomplete -- an index behind the runs bucket -- is repaired by the
// one command the owner already runs rather than by a second one they are told
// to run. The walk is runindex.Fold.Walk, the same function the history job's
// --reindex pass runs, so what an index entry is is defined in one place.
//
// It is bounded and resumable. A pass that reaches reindexStepBudget stops at
// the run it is on and leaves its position beside the writer lease
// (Fold.StartLimit, Lease.Stop), so a bucket of thousands of runs costs the
// upgrade its bound and not its whole timeout, and the NEXT `fugaro update`
// continues from that position rather than starting at the top of history. Only
// a cursor the pass cannot read makes it begin again, and the walk says so
// (WalkReport.Restarted).
//
// No run in flight is waited for and none is touched: the walk reads the runs
// bucket, writes the index, and gives up the lease when a pass ends, so an
// upgrade reaches an installation whose runs are going exactly as it reaches
// one that is idle (the HARD RULE, docs/design/update-in-flight.md).
//
// reindexNotRebuilt is what a converge says when it could not rebuild the
// installation's run index: what happened, and the one command that does it by
// hand. The error goes in the verbs rather than in the sentence, so the line
// stays one line whatever the platform answered.
const reindexNotRebuilt = "the run index was not rebuilt (%s): `fugaro runs reindex` rebuilds it by hand"

// reindexStepBudget is how long the upgrade's own pass of the walk may start
// work for. It is the bound the walk stops at and leaves its position behind,
// so a bucket larger than one pass costs the next `fugaro update` a pass rather
// than costing this upgrade its own timeout.
const reindexStepBudget = 2 * time.Minute

func (e *initEngine) reindexRunIndex(ctx context.Context) {
	r, o := e.r, e.r.o
	// The door first, as in backfillRunSummary: this is the upgrade's step, and
	// the hook the doors share is the end of the converge (init_stages.go's
	// outcome). `fugaro setup` creates an installation, and an installation it
	// has just created has no history to walk.
	if o.doorName() != updateDoor.name || o.planOnly {
		return
	}
	// Then the session, the rule the steps beside it keep: this step writes the
	// installation's database, and a coding agent's session under a marker
	// `--yes`'s help promises it "changes nothing outside this machine". The
	// gate's exception is D1016's — where the marks say the project is managed,
	// the session IS the run that converges the installation.
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway() {
		return
	}
	if e.lc == nil {
		return
	}
	// The index lives in the installation's Firestore, named by the config's
	// budget.firebase_project and reached with the person's own credentials or,
	// in a no-auth config, at endpoints.firestore. A config that names neither
	// is one whose index this run cannot reach at all -- there is nothing to
	// rebuild and nothing to say -- and it is left alone silently.
	if noIndexDatabase(e.lc) {
		return
	}
	if fakeEndpointsOnGS(e.lc, e.lc.BucketURL()) {
		// The config's endpoints are fakes (tests, emulators): the gs:// bucket
		// is not the one they stand for, and opening it would reach the real
		// network with the developer's credentials.
		return
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		r.warn(fmt.Sprintf(reindexNotRebuilt, safetext.FieldErr(err)))
		return
	}
	// The one ownership question every writer into that database asks
	// (budgetDBUnadopted): a database that is not this installation's is not
	// this step's to rebuild.
	if why := budgetDBUnadopted(ctx, e.lc, infra.NewDB(db, e.lc.Name, e.lc.GCPProject, ""), "the run index was not rebuilt", selfCommand()+" update"); why != "" {
		r.warn(why)
		return
	}
	fs, err := newReportFirestore(ctx, e.lc)
	if err != nil {
		r.warn(fmt.Sprintf(reindexNotRebuilt, safetext.FieldErr(err)))
		return
	}
	sum, found, err := readRunIndexSummary(ctx, fs)
	if err != nil {
		r.warn(fmt.Sprintf(reindexNotRebuilt, safetext.FieldErr(err)))
		return
	}
	// An installation whose index has never been built carries no summary
	// document at all, which is not an index that is behind: there is nothing to
	// rebuild, the history job's first fold builds it, and doctor keeps the same
	// silence for the same reason (doctor_runindex.go).
	if !found {
		return
	}
	now := time.Now().UTC()
	// The gate is doctor's own condition and nothing else, so that the state the
	// check reports and the state this step repairs are one state: an index that
	// is complete and folded within the days the budget database keeps is the one
	// `fugaro doctor` is quiet about, and this step leaves it alone.
	//
	// The runs bucket's own count is not part of the gate. A complete index holds
	// fewer runs than the bucket the moment a run has landed since the last fold
	// -- fifteen minutes of an active installation -- so a count compare would
	// rebuild on almost every update, and a rebuild begins by marking the summary
	// incomplete (Fold.Walk): a healthy index would be reported as
	// run-index-incomplete for the length of the walk, and again at every update
	// that overtook a fold. The count is read after the gate and said in the
	// progress line alone, so an index this step has nothing to do costs one
	// summary read and no listing at all.
	if sum.Complete && !runIndexFoldStale(sum, now) {
		return
	}
	b, err := sharedBucketOpener(ctx, e.lc.BucketURL())
	if err != nil {
		r.warn(fmt.Sprintf(reindexNotRebuilt, safetext.FieldErr(err)))
		return
	}
	defer b.Close()
	count, err := countBucketRuns(ctx, b.Bucket)
	if err != nil {
		r.warn(fmt.Sprintf(reindexNotRebuilt, safetext.FieldErr(err)))
		return
	}
	fmt.Fprintf(r.stageDetail(), "run index: rebuilding from the runs bucket: %d run(s) to walk\n", count)
	// The walk is resumable, which is what makes a second update a continuation
	// and not a restart: a pass that reaches reindexStepBudget leaves its cursor
	// beside the writer lease, and the next update's pass reads that cursor and
	// carries on from it (Fold.Walk, rep.From).
	f := &runindex.Fold{
		DB: db, FS: fs, Bucket: b.Bucket,
		Holder: reindexHolder(ctx, e.lc),
		Warn:   func(s string) { r.warn("the run index: " + oneLine(s)) },
		// The bound is the moment the pass may start work until and not the
		// moment it must be done: the walk checks it after each run, so a pass
		// cut off here leaves the run it was on as its position.
		StartLimit: now.Add(reindexStepBudget),
	}
	rep, err := f.Walk(ctx)
	if err != nil {
		// A pass that failed left its position behind where it could (Fold.Walk)
		// and the next update continues: a failed walk is a warning, never a
		// failed upgrade.
		r.warn(fmt.Sprintf(reindexNotRebuilt, safetext.FieldErr(err)))
		return
	}
	switch {
	case rep.Held:
		// Another writer -- the history job's own sweep or a reindex execution --
		// holds the lease, so nothing was read and nothing written: the walk it
		// is on is the one the index is owed. The line names no command for the
		// reader to run, because there is none: this step is the upgrade's.
		fmt.Fprintf(r.stageDetail(), "run index: %s holds the index, so nothing was walked; its walk is the one the index is owed\n", oneLine(rep.Holder))
	case rep.Done:
		fmt.Fprintf(r.w, "run index: rebuilt over the runs bucket's %d run(s), so `fugaro runs ls` reads the whole history. No run was waited for.\n", count)
	default:
		// The position is left beside the lease, so the pass that comes after
		// this one carries on from it rather than beginning at the top of
		// history (Fold.Walk, the code comment above).
		fmt.Fprintf(r.w, "run index: walked %d of the runs bucket's %d run(s) and left its position; a later pass carries on from there\n", rep.Walked, count)
	}
}
