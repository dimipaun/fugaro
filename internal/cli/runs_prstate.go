package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/watch"
)

// The five words for the state of a pull request: the four the owner defined
// on 2026-11-12, and the fifth D3195 added on 2026-11-21.
//
//   - live: a run is going on the pull request.
//   - paused: a run of it suspended itself and the orchestrator will resume it
//     at a named time (D3195, R15). The chain is still in flight, so nothing
//     may be launched on it while the pause stands (pauseStands).
//   - ready: no run is going and the pull request waits only on a merge (a
//     non-draft, or a draft whose last run succeeded with outcome ready).
//   - stalled: the pull request had a run, no run is going, and it is not
//     ready.
//   - orphan: no run ever produced or follows the pull request.
//
// A listing of runs can answer the first four and never the last: orphan
// is a pull request with no run on it at all, so the runs bucket holds no row
// of it and no listing can see it. Naming one would take a call to the forge
// (every open pull request of the repository, matched against the runs a
// listing holds), which `runs ls` does not make: it reads the bucket and the
// compute backend, and the read of a repository's pull requests is `fugaro
// runs ls --pr`'s caller's, a PR number at a time.
//
// None of the five changes meaning, and paused is a value of the same `pr_state`
// member the other four are, not a new member: a reader of a release behind
// draws a value it does not know rather than a field it cannot place
// (CLAUDE.md, "A field never changes meaning").
const (
	prStateLive    = "live"
	prStatePaused  = "paused"
	prStateReady   = "ready"
	prStateStalled = "stalled"
	// prStateOrphan is named here and answered by no listing: it is the one
	// word --state refuses with a sentence of its own rather than with the
	// list of the words it takes, so a reader who asks for it is told why the
	// flag has no answer instead of being shown a list that omits it.
	prStateOrphan = "orphan"
)

// lsPRStates are the pull request states a run listing answers, in the order
// the help text and the refusal name them. It is the closed set --state
// matches a word against (rowInState), the way lsStates is the closed set it
// matched before: a word outside both lists is refused rather than read as a
// run status nothing carries.
//
// paused is deliberately not one of them, although it is one of the pull
// request's states. It is already a word --state takes — the run's own status,
// the one a suspended run's record carries (runstore.StatusPaused, R15) — and
// rowInState matches the pull request's words *before* the run's, so adding it
// here would take `--state paused` away from the vocabulary it has and answer
// it with the pull request's word instead: a listing would stop answering "the
// runs that suspended themselves" and start answering "every run of a pull
// request one of them is on", which is a different question and a second
// meaning for one flag. A reader who wants the pull request's own state reads
// the state column, or asks --pr.
var lsPRStates = []string{prStateLive, prStateReady, prStateStalled}

// lsStateWords is every word --state takes: the run's own states, then the
// three states of the pull request a run carries that are not also a run's
// state. The two are one list because the flag asks one question — which rows
// are in this state — and no word is in both vocabularies: no run status is
// spelled live, ready or stalled, and `paused` is a run status and so is in
// the first list alone (lsPRStates).
func lsStateWords() []string {
	return append(slices.Clone(lsStates), lsPRStates...)
}

// rowInState reports whether a row is in the state --state named: one of the
// three states of the pull request it carries, when the word is one of them,
// else the run's own status — the vocabulary --state has always matched
// against, which is the one --json's `status` carries and never the decorated
// cell (`halted (run_cap)` is --state halted).
func rowInState(r runview.Row, state string) bool {
	if slices.Contains(lsPRStates, state) {
		return r.PRState == state
	}
	return string(r.Status) == state
}

// prGroup is the runs of one pull request a listing read, as markPRStates
// folds them: whether a run of it is going, whether one of them suspended
// itself into a pause that still stands, and the newest run whose record says
// what the pull request is — prVerdict's rows.
type prGroup struct {
	verdict runview.Row // the newest run of the pull request whose outcome is the record's word for it
	said    bool        // a row is in verdict
	live    bool        // a run of it is going
	paused  bool        // a run of it ended paused and the pause still stands (pauseStands)
}

// state is the group's pull request in the vocabulary above, decided in that
// order: a run going means live whatever the runs that ended left behind — a
// run that finished and a run still going are both on a live pull request —
// then a suspended run whose pause still stands means paused, and otherwise the
// newest run that said what the pull request is decides.
//
// paused comes before ready on purpose, and the two are not the same fact: a
// pull request whose chain is paused is not one waiting only on a merge, even
// when the run behind it left it ready for review — the work is not finished
// and the chain will resume on its own, which is what a person reading the
// listing has to see. The pause is the newer, larger fact about it (D3195).
//
// It is ready when that run's outcome is `ready`, which is the record's own
// word for a pull request left ready for review rather than a draft: the
// owner's definition names both halves of "waits only on a merge" ("a
// non-draft, or a draft whose last run succeeded with outcome ready"), and
// they are one test, because the outcome is the only word a run record has for
// either — a run that ends ready leaves the pull request a non-draft, and the
// draft marker a host may still show is the one a mark-ready call left behind,
// which the record cannot see. An outcome of `draft` is the other word, and it
// stalls the pull request.
//
// Everything else is stalled: the pull request had a run (it has this row), no
// run is going, and it is not ready — a run whose outcome left a draft, a run
// that failed or halted, an error row whose objects could not be read, a run
// that never launched, and a pull request whose runs here all ended without
// saying what they left behind (prVerdict) among them.
func (g prGroup) state() string {
	switch {
	case g.live:
		return prStateLive
	case g.paused:
		return prStatePaused
	case g.said && g.verdict.Outcome == string(runstore.OutcomeReady):
		return prStateReady
	default:
		return prStateStalled
	}
}

// prVerdict reports whether a run's record says what its pull request is: its
// outcome, `ready` or `draft`, which is the only word a record has for the
// pull request's own state — the runner writes `ready` for a run that left the
// pull request ready for review and `draft` for one that left it, or could
// have left it, a draft.
//
// Everything else says nothing about the pull request and is not a verdict: a
// `none` outcome is a run that never had one to leave behind — a follow-up
// that only put the branch back on its base (internal/runner's rebase, which
// pushes for nobody's review), an artifact run, a run that failed before it
// reached any pull request — and `reviewed` is a review run, which never
// pushes and never edits a pull request of its own. None of them may decide
// how the pull request they were launched on reads: a rebase that succeeded on
// a pull request waiting only on a merge leaves it exactly that, and a review
// run leaves it as it found it, so the fold looks past both for the newest run
// that did say (prGroup.verdict).
func prVerdict(r runview.Row) bool {
	switch r.Outcome {
	case string(runstore.OutcomeReady), string(runstore.OutcomeDraft):
		return true
	}
	return false
}

// markPRStates sets PRState on every row that is on a pull request, from the
// runs of that pull request the listing read: the rows are grouped by the pull
// request they are on, the newest run of each group that said what the pull
// request is is taken (prVerdict), and the vocabulary above is applied to the
// group.
//
// reviewing is the pull request each of those rows reviews, by run id, for the
// review runs whose row cannot say it yet (prGroupKey's third case).
//
// pauses is the databases read a paused row is asked about, and nil is the
// caller that made none: a row whose status is paused is one whose pause may
// have been cancelled since (D3197), and the cancellation is written on the
// service's node and nowhere the runs bucket holds, so the word cannot be read
// off the row. A nil lookup reads every paused row as a standing pause, which
// is the safe direction — the run's own record says it ended paused and the
// chain is in flight until the service says otherwise (pauseStands).
//
// resumers is the run that resumed each paused run of the rows, by the paused
// run's key (the map loadRowsResumers builds from the rows' own tasks): a chain
// a run of the window resumed is not suspended any more, whatever its own
// record still says, and the newest run of the chain decides the pull request
// (pauseStands).
//
// It is the listing's read and not the row's, which is why it is done here and
// not in runview.Join: whether a run is going on a pull request is a fact about
// the other runs of that pull request, and one row says nothing about them. The
// grouping is over the rows the listing read — the window, as --pr and --debt
// narrowed it — and it runs before --mine, --batch and --state pick the rows
// that are printed, so every row of a page carries the state of its pull
// request and not the state of the page.
func markPRStates(rows []runview.Row, reviewing map[string]int, resumers map[string]string, pauses pauseLookup) {
	groups := map[string]*prGroup{}
	keys := make([]string, len(rows))
	for i, r := range rows {
		key, ok := prGroupKey(r, reviewing[r.RunID])
		if !ok {
			continue
		}
		keys[i] = key
		g := groups[key]
		if g == nil {
			g = &prGroup{}
			groups[key] = g
		}
		if prGoing(r.Status) {
			g.live = true
		}
		if r.Status == string(runstore.StatusPaused) && pauseStands(pauses, resumers, rowRef(r).Slug, r.RunID) {
			g.paused = true
		}
		if prVerdict(r) && (!g.said || newerRow(r, g.verdict)) {
			g.verdict, g.said = r, true
		}
	}
	for i, key := range keys {
		if key != "" {
			rows[i].PRState = groups[key].state()
		}
	}
}

// pauseFact is what one read of a paused node says about the pause it records:
// whether the service marked it cancelled, the instant its resume is due at and
// the cause the service named, each when the node could be read.
type pauseFact struct {
	cancelled bool
	resumeAt  time.Time
	// why is the cause the credentials service named for the suspension (C3),
	// one short closed line, and is empty for a service of a release behind and
	// for a node that carries none.
	why string
	// reason is why the pause exists at all, for the one pause no credential
	// decided (the node's own member, runstore.PauseReasonRequested): it is
	// what a listing draws the word with, and it is empty for every refusal's
	// pause and for a service of a release behind.
	reason string
}

// pauseLookup answers what a run's paused node says, by the repository's slug
// and the run id. ok is false for a node this reader could not read at all — no
// database in reach, a read that failed, a node absent, or one this release does
// not know (runstore.ParsePauseNode) — and every caller reads that the same way
// it reads a standing pause: the run's own record already says it ended paused,
// and a guard that turned a pause it could not see into a finished run would
// admit the second launch the pause is there to stop.
//
// It is a function and not a struct so that the node is read once per row that
// needs it and never for a listing that holds no paused run: markPRStates asks
// it only for a row whose status is paused, and a repo whose chain has never
// paused one opens no database at all.
type pauseLookup func(slug, run string) (pauseFact, bool)

// pauseFactsFor is the lookup a read of rows makes of the pauses database: the
// project's own client (budgetDBFor), opened on the first paused row it is
// asked about, and one node read per paused run.
//
// One read per run, not per question: a listing asks a paused row's node twice
// — once for the state of its pull request (markPRStates) and once for the
// resume instant its own row shows (markPauses) — and the two are the same
// node, so the answer is kept by row key and the second question is answered
// from it. A read that failed is not kept: the row is asked again by the next
// question, which is one more attempt at a node that may have been written
// since, and the line about it is said once either way (warnOnce).
//
// Every failure answers the way a standing pause does and prints one line —
// once, so a listing of a repository whose project has no pauses database is
// not one line per paused row. It is not an error the caller returns: `runs ls`
// still lists the rows it read, exactly as it does when a run's own objects
// cannot be read, and the state of one pull request is worth less than the
// listing.
func pauseFactsFor(ctx context.Context, env *cloudEnv, warn func(string, ...any)) pauseLookup {
	warn = warnOnce(warn)
	var (
		db     *rtdb.Client
		opened bool
		fail   error
	)
	read := map[string]pauseFact{}
	return func(slug, run string) (pauseFact, bool) {
		if !opened {
			opened = true
			if env == nil || env.lc == nil {
				fail = errors.New("no project config is loaded")
			} else if _, db, fail = budgetDBFor(ctx, env.lc); fail != nil {
				db = nil
			}
		}
		if fail != nil {
			warn("warning: run %s/%s ended paused and the pause could not be read (%s); it is counted as paused until the database says otherwise\n",
				safetext.Field(slug), task.ShortRun(oneLine(run)), safetext.OneLine(fail.Error()))
			return pauseFact{}, false
		}
		key := pauseRowKey(slug, run)
		if f, ok := read[key]; ok {
			return f, true
		}
		f, ok := pauseNode(ctx, db, slug, run, warn)
		if ok {
			read[key] = f
		}
		return f, ok
	}
}

// markPauses stamps each paused row with the pause it ended in (contract-pause
// R15, D3195): the instant the orchestrator will resume its chain at, from the
// service's own node, and the run that resumed it, from the resumer's own task.
// It is the listing's counterpart of `internal/watch`'s MergePaused, and the
// two read the same two facts: the node the credentials service writes and the
// `resumes` member the resumer's task carries.
//
// resumers is the run that resumed each paused run, by the paused run's key
// (pauseRowKey): the resumer's task names the paused run under `resumes`
// (task.Spec.Resumes), and nothing on the paused run's own records does — a
// chain is walked backwards, so a paused run's chain holds its ancestors and
// never the run the orchestrator launched to pick it up.
//
// Only a row whose own status is `paused` is touched: a run that is not paused
// is not one a pause is about, whatever a stale node under its id might say.
// The two facts degrade independently and both degrade to absence: a node the
// lookup could not read leaves ResumeAt unset, and a chain no run of the
// listing resumed leaves ResumedBy empty, so the row reads `paused` and claims
// nothing this read did not see.
func markPauses(rows []runview.Row, resumers map[string]string, pauses pauseLookup) {
	for i := range rows {
		if rows[i].Status != string(runstore.StatusPaused) {
			continue
		}
		slug := rowRef(rows[i]).Slug
		if by := resumers[pauseRowKey(slug, rows[i].RunID)]; by != "" {
			rows[i].ResumedBy = by
		}
		if pauses == nil {
			continue
		}
		if f, ok := pauses(slug, rows[i].RunID); ok {
			if !f.resumeAt.IsZero() {
				at := f.resumeAt
				rows[i].ResumeAt = &at
			}
			rows[i].PauseReason = f.reason
			if f.why != "" {
				rows[i].Pause = &runview.RowPause{Cause: f.why}
			}
		}
	}
}

// pauseRowKey is the key a paused run is looked up by in the resumer map
// (markPauses) and the key one node read is kept under (pauseFactsFor): the
// repository's storage slug and the run's id, the pair rowRef splits out of
// Row.Run. Neither half can hold the separator — a slug is a bucket key and a
// run id is digits, dashes and hex — so the join names exactly one pair.
func pauseRowKey(slug, run string) string { return slug + "\x00" + run }

// stampPause stamps one paused row with its pause, for a reader that holds a
// single run and no listing (`diagnose`): the instant the service's own node
// names, and the run of the repository whose task resumed it. It is markPauses
// over a one-row listing, so the two facts degrade exactly as they do there —
// a node this read could not see, and a chain nothing in the scan resumed,
// leave the row with the word its own record carries and nothing invented
// beside it.
//
// It hands the node's own reading back with the row as well as stamping it
// (markPauses): `diagnose` prints the row, whose own pause block carries the
// cause (runview.Row.Pause), and it reads the fact for the lines it draws from
// the members the row does not spell — the word a launcher's own pause is
// listed under, and the resumer's run.
func stampPause(ctx context.Context, env *cloudEnv, row runview.Row, warn func(string, ...any)) (runview.Row, pauseFact) {
	if row.Status != string(runstore.StatusPaused) {
		return row, pauseFact{}
	}
	ref := rowRef(row)
	pauses := pauseFactsFor(ctx, env, warn)
	rows := []runview.Row{row}
	// A resumer that could not be read is one line and an absent fact.
	resumers, _, _ := resumersOf(ctx, env.bucket, ref, pauses, warn)
	markPauses(rows, resumers, pauses)
	fact, _ := pauses(ref.Slug, ref.RunID)
	return rows[0], fact
}

// pauseResumerScan bounds the runs one single-run read asks about: the number of
// the repository's runs, nearest in time to the pause's own resume instant, whose
// task a `diagnose` of a paused run reads.
//
// A single-run read has no window of its own to take the resumer from, so it
// makes one, and that instant is where the resumer is: the service refuses a
// resume asked for before it, and the orchestrator's tick after it starts the
// run whose task names the pause. The runs beside the instant are therefore the
// ones worth asking, and a window that ran on to the repository's newest run
// would grow with every run minted after the pause — a paused run's node is
// never deleted and its instant is never bumped, so nothing ends that growth —
// at one task read per run, on a read the console's Run screen makes when a
// person opens a paused run.
//
// A scan that fills this many candidates without one of them naming the pause
// stops there: the row keeps the word alone and one line says so. That is a
// pause nothing resumed (a cancelled one, or an installation whose orchestrator
// was down through the instant) and a repository that minted more than this many
// runs around the instant alike, and in both the fact is absent rather than
// invented — which is what a listing whose window holds no resumer draws too.
const pauseResumerScan = 32

// resumersOf is the resumer map markPauses reads, for a reader that holds one
// run and no listing: the repository's runs whose own task names the paused run
// under `resumes` (task.Spec.Resumes, contract-pause R17). It is the scan
// `runs ls` makes over its window, narrowed to the window a resumer of this
// pause can be in and bounded by pauseResumerScan. A run that names the pause
// and never started is no resumer (resumerStarted).
//
// unstarted is the run that names the pause and never started, "" for none.
//
// The error is a read that leaves the question open: the listing's, or the
// launch objects of a run that names the pause. It is warned about here, and a
// caller that acts on "nothing resumed it" must not read it as that.
//
// That window starts an hour under the pause's own resume instant: a resume
// asked for before it is refused (contract-pause, "Resuming"), so no resumer can
// have been launched before then, and the hour is the allowance for clock
// difference the listing's execution read makes — an id's mint time is the
// launcher's clock and the instant is the service's. Within it the scan reads
// the candidates pauseResumerCandidates picks, oldest first, and the first id
// that names the pause and started wins.
//
// A pause whose node this read could not see has no instant to bound the scan
// by, and no scan is made: the row then carries the word alone, which is what a
// listing whose window holds no resumer draws.
func resumersOf(ctx context.Context, b *blobx.Bucket, ref task.Ref, pauses pauseLookup, warn func(string, ...any)) (resumed map[string]string, unstarted string, err error) {
	if pauses == nil || b == nil {
		return nil, "", nil
	}
	f, ok := pauses(ref.Slug, ref.RunID)
	if !ok || f.resumeAt.IsZero() {
		return nil, "", nil
	}
	ids, err := runstore.ListRunIDs(ctx, b.Bucket, ref.Slug, f.resumeAt.Add(-time.Hour))
	if err != nil {
		if warn != nil {
			warn("warning: run %s/%s ended paused and the runs that could have resumed it could not be listed (%s); the run that resumed it is not named\n",
				safetext.Field(ref.Slug), task.ShortRun(oneLine(ref.RunID)), safetext.OneLine(err.Error()))
		}
		return nil, "", err
	}
	candidates, stopped := pauseResumerCandidates(ids, f.resumeAt)
	var unread error
	for _, id := range candidates {
		if id == ref.RunID {
			continue
		}
		spec, err := runstore.Open(b.Bucket, ref.Slug, id).ReadTask(ctx)
		if err != nil && !errors.Is(err, runstore.ErrNotFound) && !corruptObject(err) {
			// It may be the resumer, so nobody may conclude there is none.
			unread = fmt.Errorf("reading the task of run %s: %w", task.ShortRun(oneLine(id)), err)
		}
		if err != nil || spec == nil || spec.Resumes != ref.RunID {
			continue
		}
		// The scan found a run that names the pause, so it did not stop short.
		stopped = false
		started, err := readResumerStarted(ctx, runstore.Open(b.Bucket, ref.Slug, id))
		if err != nil {
			unread = err
			if warn != nil {
				warn("warning: whether run %s, the resume of %s/%s, started could not be read (%s); it is not named\n",
					task.ShortRun(oneLine(id)), safetext.Field(ref.Slug), task.ShortRun(oneLine(ref.RunID)), safetext.OneLine(err.Error()))
			}
			continue
		}
		if started {
			return map[string]string{pauseRowKey(ref.Slug, ref.RunID): id}, "", nil
		}
		unstarted = id
	}
	if stopped && warn != nil {
		warn("warning: run %s/%s ended paused and the %d runs nearest its resume instant name no resume of it; the run that resumed it is not named\n",
			safetext.Field(ref.Slug), task.ShortRun(oneLine(ref.RunID)), pauseResumerScan)
	}
	return nil, unstarted, unread
}

// resumerStarted is the one rule every reader of a pause asks of the run whose
// task names it (D5184): the pause counts as resumed once that run has a launch
// record, a result or a cancel marker. A task alone is a resume that never
// started, and a launch claim beside it is one that still may not. An object
// that is there and does not decode was still written by a run that started.
func resumerStarted(r runObjects) bool {
	return r.in.Launch != nil || r.in.Record != nil || r.unreadRecord || r.in.CancelMarker
}

// readResumerStarted is resumerStarted for a reader that holds no row of the
// run: the launch record first, and the others only while the answer is open.
// An error is a read that failed, which is not "never started".
func readResumerStarted(ctx context.Context, s *runstore.Store) (bool, error) {
	var r runObjects
	var err error
	r.in.Launch, _, err = recordedLaunch(ctx, s)
	r.unreadRecord = corruptObject(err)
	if err != nil && !r.unreadRecord {
		return false, err
	}
	if !resumerStarted(r) {
		if r.in.CancelMarker, err = s.CancelRequested(ctx); err != nil {
			return false, err
		}
	}
	return resumerStarted(r), nil
}

// pauseResumerCandidates is what one scan will ask: the pauseResumerScan ids of
// the window whose mint time is nearest the pause's own resume instant, oldest
// first, and whether the window held more than that.
//
// The ids come newest first (ListRunIDs' order) and this is the only order the
// bound leaves free: a resume the service granted is the run its own tick after
// the instant started, so the runs beside the instant are the ones a bounded
// scan spends its reads on, and a run minted an hour later is read only where
// the instant's own neighbourhood is thinner than the bound. Two runs an equal
// distance away are broken by the id, so two reads of one repository ask the
// same runs; which of the runs that name a pause is answered does not depend on
// the order, because a pause is granted to one run (contract-pause, "Resuming" — once).
func pauseResumerCandidates(ids []string, resumeAt time.Time) ([]string, bool) {
	if len(ids) <= pauseResumerScan {
		out := slices.Clone(ids)
		slices.Sort(out)
		return out, false
	}
	nearest := slices.Clone(ids)
	slices.SortFunc(nearest, func(a, b string) int {
		switch da, db := pauseRunGap(a, resumeAt), pauseRunGap(b, resumeAt); {
		case da < db, da == db && a < b:
			return -1
		case da > db, da == db && a > b:
			return 1
		}
		return 0
	})
	out := nearest[:pauseResumerScan]
	slices.Sort(out)
	return out, true
}

// pauseRunGap is how far a run's mint time is from the pause's own resume
// instant, either way: the ordering key above. An id whose mint time cannot be
// read is as far as a run can be — every id of the window has one (ListRunIDs
// parses each before it keeps it), so this is a shape the scan never meets and
// answers without inventing a neighbour for it.
func pauseRunGap(id string, at time.Time) time.Duration {
	t, err := runstore.RunTime(id)
	if err != nil {
		return time.Duration(math.MaxInt64)
	}
	d := t.Sub(at)
	if d < 0 {
		return -d
	}
	return d
}

// pauseLookupWith is pauseFactsFor over a client the caller already holds: the
// daemon's own, which is the same database the state node lives in
// (orchestrator_cmd.openBudget), so the orchestrator's view reads a pause
// through the connection it already opened this cycle rather than making a
// second one.
func pauseLookupWith(ctx context.Context, db *rtdb.Client, warn func(string, ...any)) pauseLookup {
	if db == nil {
		return nil
	}
	warn = warnOnce(warn)
	return func(slug, run string) (pauseFact, bool) { return pauseNode(ctx, db, slug, run, warn) }
}

// pauseNode reads one paused node and holds it to the pause contract's own
// reader (runstore.ParsePauseNode): a node this release does not know is a pause
// this reader cannot answer for, and it answers with the standing pause every
// failure answers with.
func pauseNode(ctx context.Context, db *rtdb.Client, slug, run string, warn func(string, ...any)) (pauseFact, bool) {
	var raw json.RawMessage
	found, err := db.Get(ctx, runstore.PauseNodePath(slug, run), &raw)
	if err != nil {
		warn("warning: run %s/%s ended paused and the pause could not be read (%s); it is counted as paused until the database says otherwise\n",
			safetext.Field(slug), task.ShortRun(oneLine(run)), safetext.OneLine(err.Error()))
		return pauseFact{}, false
	}
	if !found {
		// The service writes the node before the run ends paused (C3, R19), so
		// a row saying paused with no node under it is a pause nothing will
		// resume. The line is the whole of what this reader can do about it,
		// and the pause is counted as standing so no second run is launched on
		// the chain meanwhile.
		warn("warning: run %s/%s ended paused and no pause of it is recorded; nothing will resume it\n",
			safetext.Field(slug), task.ShortRun(oneLine(run)))
		return pauseFact{}, false
	}
	node, err := runstore.ParsePauseNode(raw)
	if err != nil {
		warn("warning: run %s/%s ended paused and its pause is not one this release can read (%s); nothing will resume it\n",
			safetext.Field(slug), task.ShortRun(oneLine(run)), safetext.OneLine(err.Error()))
		return pauseFact{}, false
	}
	return pauseFact{cancelled: node.Cancelled, resumeAt: time.UnixMilli(node.ResumeAt).UTC(),
		why: node.Why, reason: node.Reason}, true
}

// pauseOverdue is watch's own grace, so no two surfaces disagree. Past it, a pause
// nothing resumed is the defect `fugaro resume` exists for (contract-pause
// "Resuming", D3186 revisited), and it is what `doctor`, `update` and
// `runs ls` name.
const pauseOverdue = watch.PauseOverdue

// overduePause is one pause standing past its time with nothing resuming it: the
// repository, the run that suspended itself, and the instant its resume was due
// at, which is the service's own figure (runstore.PauseNode).
type overduePause struct {
	slug string
	run  string
	at   time.Time
	// cancel is the run whose `fugaro cancel` ends the pause, this one or its
	// resumer, "" where `fugaro resume` continues it (pauseHold).
	cancel string
	// updateFirst, retried, cancelNow, newer and unread are pauseHold's.
	updateFirst, retried, cancelNow, newer, unread bool
	// holds is whether the phase-2 gate waits for this pause.
	holds bool
}

// pauseCounts is what pauseFigures answers.
type pauseCounts struct {
	paused, standing int
	// unstarted is how many of paused have a resume that never started, or one
	// that a release up to 0.49.0 can never start (pauseHold.updateFirst). Such a
	// pause can stand for good, so the phase-2 gate does not wait for it
	// (credentialsClaimGate).
	unstarted int
	overdue   []overduePause
	// heldScope is the scope ("project" or "repo") of a hold that keeps a due
	// pause the phase-2 gate waits for from resuming, "" for none; heldSlug is
	// the repository of a "repo" one.
	heldScope, heldSlug string
	// unread is one read that left a pause out of the figures, nil for none.
	unread error
	// holderUnread is one failed read of the run a pause was granted to, nil for
	// none. That pause stays in the figures, so the phase-2 gate still waits.
	holderUnread error
}

// pauseUnreadProblem says in one line which read of a pause failed, what the
// figures do with that pause, and why.
func pauseUnreadProblem(fig pauseCounts) string {
	// The one that holds the gate is said first.
	problem, err := "a paused run's resume could not be read, so it is counted: ", fig.holderUnread
	if err == nil {
		problem, err = "some paused runs could not be read and are not counted: ", fig.unread
	}
	if err == nil {
		return ""
	}
	// The end of the text is the cause; its start spells the object's long name.
	cause := []rune(safetext.FieldErr(err).Error())
	if len(cause) > 50 {
		cause = append([]rune("..."), cause[len(cause)-50:]...)
	}
	return problem + string(cause)
}

// pauseHold is what the service's own records and the resumer's objects say of a
// pause no started run names (pauseHolder).
type pauseHold struct {
	// resumed is a resumer that started.
	resumed bool
	// stranded is a resumer that never did and that nothing is launching now,
	// since a launch takes its claim before it asks for the grant.
	stranded bool
	// cancel is the run `fugaro cancel` ends the pause by, "" where `fugaro
	// resume` is the command that works.
	cancel string
	// updateFirst is a pause nobody holds of a run that reads other repositories.
	// A daemon up to 0.49.0 never resumes it, and `fugaro resume` against a
	// service that old starts a run signed none of them, which loses the work.
	updateFirst bool
	// retried is an attempt the orchestrator began and still retries by itself.
	retried bool
	// cancelNow is a pause nobody holds whose task is not JSON: nothing can
	// resume it, and every release's service cancels it.
	cancelNow bool
	// newer is a pause whose own task or whose resume's this release cannot use,
	// and a newer one may.
	newer bool
	// unread is a pause nobody holds whose task could not be read now: whether
	// `fugaro resume` is safe for it is not known.
	unread bool
}

// pauseHolderOf is the run the credentials service granted a pause to, "" for
// none. The read is the caller's IAM on the whole database, as `accounts pool
// rename` reads the same record, and it takes the one member it needs, so a
// record of any release answers.
func pauseHolderOf(ctx context.Context, db *rtdb.Client, slug, run string) (string, error) {
	var holder string
	if _, err := db.Get(ctx, creds.PathPause(slug, run)+"/resumed_by", &holder); err != nil {
		return "", err
	}
	if holder != "" && !task.ValidRunID(holder) {
		return "", errors.New("its resumed_by is not a run ID")
	}
	return holder, nil
}

// pauseHolder says what became of the run a pause was granted to, and which
// command ends or continues the pause. unstarted is the run the resumer scan
// found (resumersOf). The scan alone does not answer: an older release deleted
// the task of a resume that failed after its grant, and a newer one stores its
// own beside a pause such a run still holds.
func pauseHolder(ctx context.Context, b *blobx.Bucket, db *rtdb.Client, slug, run, unstarted string, now time.Time) (h pauseHold, err error) {
	holder, err := pauseHolderOf(ctx, db, slug, run)
	if err != nil {
		return h, err
	}
	// next is the run `fugaro resume` would ask for (pauseResumer).
	next := unstarted
	e, err := runstore.ReadResumeIndex(ctx, b.Bucket, slug, run)
	if err != nil {
		return h, err
	}
	if e != nil {
		next = e.Resumer
	}
	resumer := cmp.Or(holder, next)
	if resumer == "" {
		err = h.readUnheld(ctx, b, slug, run)
		return h, err
	}
	s := runstore.Open(b.Bucket, slug, resumer)
	spec, taskErr := s.ReadTask(ctx)
	switch {
	case errors.Is(taskErr, runstore.ErrNotFound):
		if holder == "" {
			// An index entry alone: nothing was asked for yet.
			err = h.readUnheld(ctx, b, slug, run)
			return h, err
		}
	case taskUnusable(taskErr):
		// It may be a newer release's, and its run a healthy one.
	case taskErr != nil:
		return h, taskErr
	case spec.Resumes != run:
		// Another run's ID on the pause: whatever that run did, it resumed nothing.
		return pauseHold{stranded: true, cancel: run}, nil
	}
	// The claim before the launch: a launch that ends between the two reads has its
	// record by the second.
	claim, err := s.ReadClaim(ctx)
	if err != nil && !errors.Is(err, runstore.ErrNotFound) {
		return h, err
	}
	if h.resumed, err = readResumerStarted(ctx, s); err != nil || h.resumed {
		return h, err
	}
	if claim != nil && now.Sub(claim.At) < runstore.ClaimTTL {
		return h, nil
	}
	h.stranded = true
	started, orchestrators, err := credsvc.ResumerRecords(ctx, db, slug, resumer)
	switch {
	case err != nil:
		return h, err
	case started:
		// The service refuses to end the pause of a run it started; that run's own
		// cancel ends both.
		h.cancel = resumer
	case holder != "" && holder != next, taskNotJSON(taskErr):
		h.cancel = run
	case orchestrators:
		h.cancel, h.retried = run, true
	case taskUnusable(taskErr):
		h.newer = true
	case holder == "":
		err = h.readUnheld(ctx, b, slug, run)
	}
	return h, err
}

// readUnheld is what the paused run's own task says of a pause nobody holds.
func (h *pauseHold) readUnheld(ctx context.Context, b *blobx.Bucket, slug, run string) error {
	spec, err := runstore.Open(b.Bucket, slug, run).ReadTask(ctx)
	switch {
	case taskNotJSON(err):
		h.cancel, h.cancelNow = run, true
		return err
	case taskUnusable(err):
		h.newer = true
		return nil
	case err != nil:
		h.unread = !errors.Is(err, runstore.ErrNotFound)
		return err
	}
	h.updateFirst = len(spec.ContextRepos) > 0
	return nil
}

// taskUnusable is a task.json that was read and that this release cannot use.
// corruptObject also takes a read cut short, which the next read may not be.
func taskUnusable(err error) bool {
	return errors.Is(err, runstore.ErrCorrupt) || errors.Is(err, runstore.ErrTooLarge) || errors.Is(err, blobx.ErrTooLarge)
}

// taskNotJSON is an unusable task that no release can use.
func taskNotJSON(err error) bool {
	var syn *json.SyntaxError
	return errors.Is(err, runstore.ErrCorrupt) &&
		(errors.As(err, &syn) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF))
}

const pauseReadsAtOnce = 8

// pauseReadTimeout is a variable so a test can shorten it.
var pauseReadTimeout = 30 * time.Second

// readPauseRecord is a variable so a test can count the reads in flight.
var readPauseRecord = func(ctx context.Context, b *blobx.Bucket, slug, run string) (*runstore.Record, error) {
	return runstore.Open(b.Bucket, slug, run).ReadRecord(ctx)
}

// pauseFigures is the one walk `fugaro update` and `fugaro doctor` both make of
// this project's pauses: how many suspended chains are in flight at all, how
// many of those a pause still holds (the pausedRuns reading, contract-pause C3
// and R26), and which of them stand past pauseOverdue with nothing resuming
// them. A pause already resumed is in none of them, and time on hold makes none
// overdue.
//
// It is one function because the two readers print one line each off it and the
// two lines must not disagree: the update's count under its note, and doctor's
// line naming the pause a person should resume by hand.
//
// A node on its own is not a paused run: the service's node records that a pause
// was asked for, and the run's own record is what says the run ended `paused` —
// the reading every guard makes of a pause (pauseInFlight) and the one a resume
// itself reads (a node whose run has not ended paused is resumed no more than a
// cancelled one). A cancelled node is a chain that is over (D3197) and is in no
// figure here.
//
// Whether anything resumed the pause is the question the node cannot answer. The
// contract puts no resumed mark on the node (C3), so the answer is the chain's
// own — a started run whose task names the paused run under `resumes`
// (resumersOf, resumerStarted) — and it is asked only of a pause already past
// its time, so a healthy installation pays none of its reads. Where no started run
// names the pause, the service's own records are asked (pauseHolder).
//
// A node this release cannot read, a run record that could not be read and a
// resumer scan that could not be made each leave their pause out of the figures,
// because a line that sent a person to resume a chain the orchestrator already
// brought back is worse than no line. The bucket's failures are in unread, which
// both callers say (pauseUnreadProblem).
func pauseFigures(ctx context.Context, b *blobx.Bucket, db *rtdb.Client, warn func(string, ...any), now time.Time) (fig pauseCounts) {
	if b == nil || db == nil {
		return fig
	}
	var nodes map[string]map[string]json.RawMessage
	if _, err := db.Get(ctx, runstore.PauseNodeRoot, &nodes); err != nil {
		return fig
	}
	if len(nodes) == 0 {
		return fig
	}
	var clock holdClock
	clock.holds, clock.err = budget.ReadAllHolds(ctx, db)
	pauses := pauseLookupWith(ctx, db, warn)
	type pauseJob struct {
		slug, run string
		node      *runstore.PauseNode
	}
	var jobs []pauseJob
	for slugKey, runs := range nodes {
		slug, err := budget.Unkey(slugKey)
		if err != nil {
			continue
		}
		for runKey, raw := range runs {
			node, err := runstore.ParsePauseNode(raw)
			if err != nil || node.Cancelled {
				continue
			}
			run, err := budget.Unkey(runKey)
			if err != nil {
				continue
			}
			jobs = append(jobs, pauseJob{slug, run, node})
		}
	}
	// One bucket read per pause is the door's slow walk on an installation with
	// many of them; the counts and the sorted overdue list do not depend on the
	// order the reads finish in.
	var mu sync.Mutex
	var wg sync.WaitGroup
	unread := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		fig.unread = err
	}
	sem := make(chan struct{}, pauseReadsAtOnce)
	for _, j := range jobs {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			rctx, cancel := context.WithTimeout(ctx, pauseReadTimeout)
			rec, err := readPauseRecord(rctx, b, j.slug, j.run)
			cancel()
			if err != nil && !errors.Is(err, runstore.ErrNotFound) {
				unread(err)
			}
			if err != nil || rec == nil || rec.Status != runstore.StatusPaused {
				return
			}
			at := time.UnixMilli(j.node.ResumeAt).UTC()
			if at.After(now) {
				// Its time has not come, so the pause still stands: only this
				// figure is what the paused line under the update's count may
				// claim.
				mu.Lock()
				fig.paused++
				fig.standing++
				mu.Unlock()
				return
			}
			// A resume leaves the paused record paused for good, so a pause
			// past its time is in flight only while no later run resumed it.
			sctx, cancel := context.WithTimeout(ctx, pauseReadTimeout)
			r, unstarted, err := resumersOf(sctx, b, task.Ref{Slug: j.slug, RunID: j.run}, pauses, warn)
			cancel()
			if err != nil {
				unread(err)
				return
			}
			if r[pauseRowKey(j.slug, j.run)] != "" {
				return
			}
			hctx, cancel := context.WithTimeout(ctx, pauseReadTimeout)
			hold, holderErr := pauseHolder(hctx, b, db, j.slug, j.run, unstarted, now)
			cancel()
			if hold.resumed {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if holderErr != nil {
				fig.holderUnread = holderErr
			}
			fig.paused++
			overdue := now.Sub(laterOf(at, clock.clearSince(j.slug, now))) > pauseOverdue
			// By its own time: a hold set for an upgrade must not make that upgrade
			// wait for a pause only the upgrade can resume.
			holds := unstarted == "" && !hold.stranded && !(now.Sub(at) > pauseOverdue && hold.updateFirst)
			if !holds {
				fig.unstarted++
			} else if h, scope := clock.holds.For(j.slug).InForce(now); h != nil {
				slug := ""
				if scope == "repo" {
					slug = j.slug
				}
				if fig.heldScope == "" || slug < fig.heldSlug {
					fig.heldScope, fig.heldSlug = scope, slug
				}
			}
			if overdue {
				fig.overdue = append(fig.overdue, overduePause{slug: j.slug, run: j.run, at: at,
					cancel: hold.cancel, updateFirst: hold.updateFirst, retried: hold.retried, cancelNow: hold.cancelNow,
					newer: hold.newer, unread: hold.unread, holds: holds})
			}
		}()
	}
	wg.Wait()
	// Oldest first: the line names the one pause a person should resume, and the
	// longest-standing one is the one to start with. Two pauses due at the same
	// instant are ordered by run id, so two readings of one installation print
	// the same line.
	slices.SortFunc(fig.overdue, func(a, b overduePause) int {
		switch {
		case a.at.Before(b.at):
			return -1
		case a.at.After(b.at):
			return 1
		}
		return strings.Compare(a.run, b.run)
	})
	return fig
}

// pauseOverdueProblem is the fact a person reads about the pauses nothing has
// resumed: how many of them stand past their resume instant, and, where there is
// more than one, the longest-standing (which the walk sorts first), so the
// command that follows names the pause to start with. One a cancel ends is named
// by its command alone, which spells the ID in full.
//
// It is the sentence and not the command, because the two doors that print it
// carry the command differently: `fugaro update` has one line and joins the two
// (pauseOverdueLine), while a doctor check has a fix field of its own. Written
// once here so the two cannot describe the same installation differently.
func pauseOverdueProblem(overdue []overduePause) string {
	if len(overdue) == 0 {
		return ""
	}
	if overdue[0].retried {
		if len(overdue) == 1 {
			return "1 paused run is overdue; the orchestrator retries it itself"
		}
		return fmt.Sprintf("%d paused runs are overdue; the orchestrator retries the oldest itself", len(overdue))
	}
	if overdue[0].updateFirst {
		if len(overdue) == 1 {
			return "1 paused run is past its resume time; the updated orchestrator resumes it by itself"
		}
		return fmt.Sprintf("%d paused runs are past their resume time; the updated orchestrator resumes the oldest by itself", len(overdue))
	}
	if overdue[0].newer {
		if len(overdue) == 1 {
			return "1 overdue pause needs a newer fugaro"
		}
		return fmt.Sprintf("%d overdue pauses; one needs a newer fugaro", len(overdue))
	}
	if len(overdue) == 1 {
		return "1 paused run is past its resume time and nothing has resumed it"
	}
	problem := fmt.Sprintf("%d paused runs are past their resume time and nothing has resumed them", len(overdue))
	if overdue[0].cancel != "" {
		return problem
	}
	return problem + ", the oldest being " + task.ShortRun(overdue[0].run)
}

// pauseOverdueLine is that sentence with the command that resumes the oldest by
// hand (contract-pause "Resuming"): the one line `fugaro update` prints, and it
// stays under 140 characters — a run id is spelled short (task.ShortRun) and the
// count is a number. A pause nothing can resume is ended instead: `fugaro cancel`
// takes no short ID, and only the service this update brings accepts it for a
// pause a run holds. A resumer that started is cancelled as any run is. A
// pause only the updated service resumes in full names no command: this line is
// printed before it is known whether this update moves the service.
func pauseOverdueLine(overdue []overduePause) string {
	problem := pauseOverdueProblem(overdue)
	if problem == "" {
		return ""
	}
	switch oldest := overdue[0]; {
	case oldest.updateFirst:
		return problem
	case oldest.cancel == "", oldest.cancelNow:
	case oldest.retried:
		return fmt.Sprintf("%s; to give up, run `fugaro cancel %s` after updating", problem, safetext.Field(oldest.run))
	case oldest.cancel == oldest.run:
		return fmt.Sprintf("%s; after the update, run `fugaro cancel %s`", problem, safetext.Field(oldest.run))
	}
	return problem + ", so " + overdue[0].runNow()
}

// runNow is what `fugaro update` says to run for a pause that needs no update
// first.
func (p overduePause) runNow() string {
	if p.newer {
		return "run `brew upgrade dimipaun/tap/fugaro`" + p.giveUp()
	}
	if p.unread {
		return "run `fugaro update` again"
	}
	if p.cancel != "" {
		return "run `fugaro cancel " + safetext.Field(p.cancel) + "`"
	}
	return "run `fugaro resume " + task.ShortRun(p.run) + "`"
}

// giveUp ends the line of a newer pause: no upgrade clears a task that is JSON
// and no release's.
func (p overduePause) giveUp() string {
	return "; to give up, `fugaro cancel " + safetext.Field(p.run) + "`"
}

// pauseHoldingLine names the oldest overdue pause the phase-2 gate waits for,
// which may not be the oldest of all, "" for none.
func pauseHoldingLine(overdue []overduePause) string {
	for _, p := range overdue {
		if p.holds {
			return "the overdue paused run " + task.ShortRun(p.run) + " holds it back: " + p.runNow()
		}
	}
	return ""
}

// pauseStamp is how a pause's resume instant is written wherever a person reads
// it (pauseLine, runs show): the minute and the zone, the shape the CLI's own
// stamps use (accounts' "exhausted until", watch's stampText).
const pauseStamp = "2006-01-02 15:04Z"

// pauseLine is the one line a paused run prints for what its pause records: the
// instant the service resumes the chain at, and -- when the service named one --
// the cause of the suspension. It stays under 140 characters because the cause
// is bounded at runstore.PauseWhyMaxBytes.
//
// Empty for a pause this reader could not read at all (no instant and no
// cause), so a run whose node is unreadable prints no line here and leaves the
// word its record carries to stand alone (pauseNode's warning says the rest).
func pauseLine(f pauseFact) string {
	switch {
	case f.resumeAt.IsZero() && f.why == "":
		return ""
	case f.why == "":
		return "paused until " + f.resumeAt.Format(pauseStamp)
	case f.resumeAt.IsZero():
		return "paused: " + f.why
	}
	return "paused until " + f.resumeAt.Format(pauseStamp) + ": " + f.why
}

// warnOnce wraps a warning function so a reader that meets the same trouble on
// every row of a listing says it once: the listing is the thing the caller
// reads, and one line about a database this machine may not have beats one per
// paused row of it.
func warnOnce(warn func(string, ...any)) func(string, ...any) {
	if warn == nil {
		return func(string, ...any) {}
	}
	var said bool
	var mu sync.Mutex
	return func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		if said {
			return
		}
		said = true
		warn(format, a...)
	}
}

// pauseStands reports whether the pause a run's `paused` status names is one
// that still holds the run in flight: nothing resumed it, and the node says it
// stands — or this reader could not read the node at all, which answers as a
// standing pause does, because the run's own record says it ended paused and a
// guard that read a pause it could not see as a finished run would admit the
// second launch the pause is there to stop. Only two things take the run out of
// flight: the service's own cancellation mark (D3197), and a later run of the
// chain whose task names the paused run under `resumes` (task.Spec.Resumes,
// contract-pause R17) and that started (resumerStarted) — the pause is over and
// the resumer's own row is what says what the chain is doing.
//
// resumers is the run that resumed each paused run, by the paused run's key
// (the map loadRowsResumers builds from the rows' own tasks); nil is a caller
// that holds no window of rows (the daemon's own adoption reads one run), and a
// resumer it cannot see leaves the pause standing, exactly as a node it could
// not read does.
//
// It is one function because three places ask the same question — the fold
// above, the duplicate guard and the follow-up guard — and the answer has to be
// the same one in all three: a pull request that reads paused while a launch on
// it is admitted is the incoherence F64 named.
func pauseStands(pauses pauseLookup, resumers map[string]string, slug, run string) bool {
	if resumers != nil && resumers[pauseRowKey(slug, run)] != "" {
		return false
	}
	if pauses == nil {
		// The caller made no lookup at all (a unit test folding rows by hand):
		// the pause stands, as it does when a read fails.
		return true
	}
	f, ok := pauses(slug, run)
	return !(ok && f.cancelled)
}

// pauseInFlight reports whether a row is a run a pause still holds in flight,
// and answers the pause's own node beside it: true for a row that ended paused
// and whose pause nothing has resumed and the service has not cancelled, false
// for every other row — including one that ended paused and was cancelled
// (D3197) and one a later run of the chain resumed, which are chains that are
// over and runs the guards read as the finished runs they are.
//
// It is pauseStands over a row, with the node handed back: a guard that refuses
// on a standing pause names the instant the chain comes back, and asking twice
// would read the node twice.
func pauseInFlight(r runview.Row, resumers map[string]string, pauses pauseLookup) (pauseFact, bool) {
	if r.Status != string(runstore.StatusPaused) {
		return pauseFact{}, false
	}
	if resumers != nil && resumers[pauseRowKey(rowRef(r).Slug, r.RunID)] != "" {
		return pauseFact{}, false
	}
	if pauses == nil {
		return pauseFact{}, true
	}
	f, ok := pauses(rowRef(r).Slug, r.RunID)
	if ok && f.cancelled {
		return pauseFact{}, false
	}
	return f, true
}

// prGroupKey is the pull request a row is on, as the identity a listing groups
// its runs by: the repository's storage slug (two repositories number their
// pull requests from 1, so a number alone is not a pull request) and the number
// the run's record or its task names — or, for a record that names a pull
// request whose number it does not carry, the URL, which is the only thing left
// of it to group by. reviewing is the third case, the pull request a review run
// was launched to review: its record carries no number at all until the
// artifact stage writes one, which is what ends the review
// (internal/runner/reviewartifact.go), so while the review is going its task is
// the only thing that says which pull request it is on.
//
// ok is false for a row that is on no pull request at all: a run that opened
// none, and an artifact run among them. A review run is not one of those, in
// either half of its life: a finished review of PR N records N, so its row is
// grouped with that pull request's runs and reads their state, while its own
// outcome says nothing about it (prVerdict), and a review still going is
// grouped by the number its task names (reviewing), which is the same key the
// record gives it once the review ends.
func prGroupKey(r runview.Row, reviewing int) (string, bool) {
	slug := rowRef(r).Slug
	switch {
	case r.PR > 0:
		return slug + "#" + strconv.Itoa(r.PR), true
	case r.PRURL != "":
		return slug + " " + r.PRURL, true
	case reviewing > 0:
		return slug + "#" + strconv.Itoa(reviewing), true
	}
	return "", false
}

// newerRow reports whether a is newer than b in the listing's own order:
// created descending, then the run id descending (loadRows's sort). A pull
// request's newest run is the one the listing prints first among its runs.
func newerRow(a, b runview.Row) bool {
	if c := a.Created.Compare(b.Created); c != 0 {
		return c > 0
	}
	return a.RunID > b.RunID
}

// prGoing reports whether a run is going on its pull request: it is running,
// or its launch is in flight — the backend has taken it (pending) or a fresh
// claim says it is being launched. An unlaunched run is not going, which is
// what runview's own Settled says of it (nobody is launching it), and a
// terminal one is not either, whatever it ended as.
func prGoing(status string) bool {
	switch status {
	case string(runstore.StatusRunning), runview.StatusPending, runview.StatusLaunching:
		return true
	}
	return false
}
