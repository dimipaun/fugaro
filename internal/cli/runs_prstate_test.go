package cli

//fugaro:labels runs

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// prStateRoot is the run the fixture's follow-ups continue: a follow-up names
// its branch, its pull request and the run before it together, and the run it
// names need not be in the bucket for the task to be readable.
const prStateRoot = "20261101-090000-0000"

// prStateTaskFor is the task of a follow-up on PR pr of acme/app, for the
// fixtures below: the pull request a run's task names is the one a listing
// groups it by when the record cannot say.
func prStateTaskFor(id string, pr int) *task.Spec {
	return followUpSpec(id, prStateRoot, prStateRoot, pr)
}

// prStateRuns is the fixture of the tests below: one pull request per state of
// the owner's 2026-11-12 ruling, plus a run that carries none.
type prStateRuns struct {
	live       string // PR 11: a run of it is going
	readyOld   string // PR 12: a follow-up that failed
	ready      string // PR 12: the newest run, succeeded with outcome ready
	stalled    string // PR 13: the newest run ended a draft
	unlaunched string // PR 14: a run that never launched on the pull request
	broken     string // PR 15: a run whose result.json cannot be read
	rebased    string // PR 16: the run that left the pull request ready
	rebase     string // PR 16: the newer run, a rebase that said nothing about it
	reviewing  string // PR 17: a review run in flight, whose record names no pull request yet
	noPR       string // a run that opened no pull request
}

// seedPRStateRuns seeds the fixture above in one repository, acme/app. Every
// record it writes is a run record as the runner writes one; nothing here is
// read from a forge.
func seedPRStateRuns(t *testing.T, f *cloudFixture) prStateRuns {
	t.Helper()
	r := prStateRuns{
		live:       runIDAt(0, "000100", "a001"),
		readyOld:   runIDAt(1, "000200", "b001"),
		ready:      runIDAt(0, "000200", "b002"),
		stalled:    runIDAt(0, "000300", "c001"),
		unlaunched: runIDAt(0, "000400", "d001"),
		broken:     runIDAt(0, "000500", "e001"),
		rebased:    runIDAt(0, "000700", "1a01"),
		rebase:     runIDAt(0, "000800", "1b01"),
		reviewing:  runIDAt(0, "000900", "2a01"),
		noPR:       runIDAt(0, "000600", "f001"),
	}
	// PR 11: the newest run of the pull request is still going, so the pull
	// request is live whatever its other runs ended as.
	exec := seedSpec(t, f, prStateTaskFor(r.live, 11), true)
	f.run.SetState(exec, backend.StateRunning)
	writeRecord(t, f, r.live, &runstore.Record{Version: 1, RunID: r.live, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "implement", Execution: exec,
		PR: &runstore.PRRef{Number: 11, URL: "https://github.com/acme/app/pull/11"}})

	// PR 12: the newest run succeeded with outcome ready, which is the
	// record's own word for a pull request left ready for review; the older
	// one failed, and the newest decides.
	seedSpec(t, f, prStateTaskFor(r.readyOld, 12), false)
	writeRecord(t, f, r.readyOld, prRecord(r.readyOld, "", 12, 1))
	seedSpec(t, f, prStateTaskFor(r.ready, 12), false)
	writeRecord(t, f, r.ready, &runstore.Record{Version: 1, RunID: r.ready, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize",
		PR: &runstore.PRRef{Number: 12, URL: "https://github.com/acme/app/pull/12"}})

	// PR 13: the run that had the pull request ended a draft and no run is
	// going, so the pull request is stalled.
	seedSpec(t, f, prStateTaskFor(r.stalled, 13), false)
	writeRecord(t, f, r.stalled, prRecord(r.stalled, "", 13, 1))

	// PR 14: a run that never launched is not going (nobody is launching
	// it), so a pull request whose only run is that one is stalled.
	seedSpec(t, f, prStateTaskFor(r.unlaunched, 14), false)

	// PR 15: a run whose result.json cannot be read is an error row, and an
	// error row is not going: the pull request is stalled.
	seedSpec(t, f, prStateTaskFor(r.broken, 15), false)
	putBuildObject(t, f, "runs/"+appSlug+"/"+r.broken+"/result.json", []byte("{not json"))

	// PR 16: the newest run is a follow-up that only put the branch back on
	// its base (internal/runner's rebase, which ends succeeded with outcome
	// none and pushes for nobody's review), so the pull request is still the
	// ready one the run before it left behind: a run that says nothing about
	// the pull request does not take it off ready.
	seedSpec(t, f, prStateTaskFor(r.rebased, 16), false)
	writeRecord(t, f, r.rebased, &runstore.Record{Version: 1, RunID: r.rebased, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize",
		PR: &runstore.PRRef{Number: 16, URL: "https://github.com/acme/app/pull/16"}})
	seedSpec(t, f, prStateTaskFor(r.rebase, 16), false)
	writeRecord(t, f, r.rebase, &runstore.Record{Version: 1, RunID: r.rebase, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeNone, Stage: "rebase",
		Branch: "fugaro/" + r.rebased, FollowUp: &runstore.FollowUp{PR: 16, PreviousRun: r.rebased},
		PR: &runstore.PRRef{Number: 16, URL: "https://github.com/acme/app/pull/16"}})

	// PR 17: a review run that is going. Its own record names no pull request
	// -- a review writes one only at the artifact stage, which is what ends
	// the review -- so the pull request it is on is the one its task names as
	// the subject of the review, and a run going on it is what makes it live.
	exec = seedSpec(t, f, reviewTaskFor(r.reviewing, 17), true)
	f.run.SetState(exec, backend.StateRunning)
	writeRecord(t, f, r.reviewing, &runstore.Record{Version: 1, RunID: r.reviewing, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "review", Execution: exec})

	// A run that opened no pull request carries no state at all.
	seedSpec(t, f, firstRunSpec(r.noPR), false)
	return r
}

// reviewTaskFor is the task of a review run of PR pr of acme/app: a review
// names the pull request it reviews in Spec.ReviewPRs, which is the only thing
// that says which one it is on until its record names it.
func reviewTaskFor(id string, pr int) *task.Spec {
	s := firstRunSpec(id)
	s.Mode = recipe.ModeReview
	s.ReviewPRs = []int{pr}
	return s
}

// prStatesOf is each row of a listing by its run ID, as the state of the pull
// request it carries.
func prStatesOf(rows []runview.Row) map[string]string {
	byID := make(map[string]string, len(rows))
	for _, r := range rows {
		byID[r.RunID] = r.PRState
	}
	return byID
}

// TestRunsLsPRStateVocabulary: the state of a pull request is read from the
// runs on it and from nothing else -- no forge is called -- and each of the
// three states a listing answers is read the way the owner defined it on
// 2026-11-12: live when a run is going, ready when the newest run succeeded
// with outcome ready, stalled when the pull request had a run, no run is going
// and it is not ready. Every row of a pull request carries the state of that
// pull request, not the state of its own run.
func TestRunsLsPRStateVocabulary(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRStateRuns(t, f)

	got, _ := lsJSON(t, "--since", "0")
	states := prStatesOf(got.Runs)
	want := map[string]string{
		r.live:       prStateLive,
		r.readyOld:   prStateReady, // the newest run of PR 12 decides, not this one
		r.ready:      prStateReady,
		r.stalled:    prStateStalled,
		r.unlaunched: prStateStalled,
		r.broken:     prStateStalled,
		r.rebased:    prStateReady, // the rebase below that run said nothing about the pull request
		r.rebase:     prStateReady,
		r.reviewing:  prStateLive, // a review going is a run going on the pull request its task names
		r.noPR:       "",          // no pull request, no state
	}
	if len(got.Runs) != len(want) {
		t.Fatalf("the fixture lists %d runs, want its %d: %v", len(got.Runs), len(want), runIDs(got.Runs))
	}
	for id, state := range want {
		if states[id] != state {
			t.Errorf("run %s carries pr_state %q, want %q", id, states[id], state)
		}
	}
}

// TestRunsLsPRStateFilter: --state takes the three states of a pull request
// beside the run's own states. The state is the pull request's, so every row
// of a live pull request is listed by --state live -- a row that ended is on a
// pull request a run is going on -- and a row that carries no pull request is
// in none of the three.
func TestRunsLsPRStateFilter(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRStateRuns(t, f)

	for state, want := range map[string][]string{
		prStateLive:    {r.reviewing, r.live}, // newest first: the review was minted after the running run
		prStateReady:   {r.rebase, r.rebased, r.ready, r.readyOld},
		prStateStalled: {r.broken, r.unlaunched, r.stalled}, // newest first, the listing's own order
	} {
		got, _ := lsJSON(t, "--since", "0", "--state", state)
		if gotIDs := runIDs(got.Runs); !slices.Equal(gotIDs, want) {
			t.Errorf("runs ls --state %s listed %v, want the runs of the pull requests in that state, %v", state, gotIDs, want)
		}
		if got.Totals.Runs != len(want) {
			t.Errorf("runs ls --state %s totals %d runs, want %d: the totals are the filtered window's", state, got.Totals.Runs, len(want))
		}
	}
	// The run's own vocabulary is untouched by the three new words: a run
	// status is still matched against the status --json carries.
	if got, _ := lsJSON(t, "--since", "0", "--state", "failed"); len(got.Runs) != 2 {
		t.Errorf("runs ls --state failed listed %v, want the two runs whose own status is failed", runIDs(got.Runs))
	}
	// orphan is the one word the flag refuses with a sentence of its own: no
	// run produced such a pull request, so no listing of runs holds a row of
	// it, and the refusal says that rather than offering a list without it.
	_, _, err := execute(t, "runs", "ls", "--state", "orphan")
	if err == nil || !strings.Contains(err.Error(), "no run produced or follows") {
		t.Errorf("runs ls --state orphan: err = %v, want a refusal saying why a listing of runs cannot name one", err)
	}
}

// TestRunsLsPRStateJSONField: `pr_state` is on every row that carries a pull
// request and on none of the rows that carry none -- absence is how a reader
// tells "no pull request" from a state, and the key is the one the console
// reads.
func TestRunsLsPRStateJSONField(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRStateRuns(t, f)

	rows := lsRawRuns(t, "--since", "0")
	if len(rows) == 0 {
		t.Fatal("the fixture lists no row")
	}
	words := []string{prStateLive, prStateReady, prStateStalled}
	for _, row := range rows {
		id := strings.Trim(string(row["run_id"]), `"`)
		raw, ok := row["pr_state"]
		switch {
		case id == r.noPR:
			if ok {
				t.Errorf("the row of the run that opened no pull request carries pr_state %s, want no key at all", raw)
			}
		case !ok:
			t.Errorf("the row of %s carries no pr_state key: it is on a pull request", id)
		default:
			if state := strings.Trim(string(raw), `"`); !slices.Contains(words, state) {
				t.Errorf("the row of %s carries pr_state %s, want one of %v", id, raw, words)
			}
		}
	}
}

// TestRunsLsPRStateHelpNamesTheFourthWord: --help names the three states the
// flag answers and says in one sentence why it answers no fourth: orphan is a
// pull request no run ever produced or follows, which no listing of runs can
// see.
func TestRunsLsPRStateHelpNamesTheFourthWord(t *testing.T) {
	out, _, err := execute(t, "runs", "ls", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{prStateLive, prStateReady, prStateStalled, prStateOrphan, "no run ever produced or follows"} {
		if !strings.Contains(out, want) {
			t.Errorf("runs ls --help does not name %q:\n%s", want, out)
		}
	}
	// The flag's own line lists the words it takes, and orphan is not one of
	// them: the sentence above is where a reader learns why.
	if !strings.Contains(out, strings.Join(lsStateWords(), ", ")) {
		t.Errorf("runs ls --help does not list the words --state takes (%s)", strings.Join(lsStateWords(), ", "))
	}
}

// TestDiagnoseDoesNotGuessAPRState: diagnose reads one run, so it cannot answer
// what that run's pull request is doing -- whether a run is going on a pull
// request is a fact about the other runs of it -- and its row carries no
// pr_state at all rather than a state read from the one run it holds. The pull
// request the run is on is still named.
func TestDiagnoseDoesNotGuessAPRState(t *testing.T) {
	f := newCloudFixture(t)
	r := seedPRStateRuns(t, f)

	out, errOut, err := execute(t, "diagnose", "--json", r.ready)
	if err != nil {
		t.Fatalf("diagnose: %v (%s)", err, errOut)
	}
	var doc struct {
		Row map[string]json.RawMessage `json:"row"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if raw, ok := doc.Row["pr_state"]; ok {
		t.Errorf("diagnose --json carries pr_state %s on its row, want no key at all: one run cannot say what its pull request is doing", raw)
	}
	if _, ok := doc.Row["pr"]; !ok {
		t.Errorf("diagnose --json's row carries no pr, want the pull request the run is on: %v", doc.Row)
	}
}

// prStateRow is a row as a listing's own read of a record leaves it: the run's
// identity, the moment it was created and the fields the state of its pull
// request is read from, and nothing else.
func prStateRow(slug, id string, created time.Time, status runstore.Status, outcome runstore.Outcome, pr int) runview.Row {
	row := runview.Row{Run: slug + "/" + id, RunID: id, Created: created, Status: string(status), Outcome: string(outcome)}
	if pr > 0 {
		row.PR = pr
		row.PRURL = "https://github.com/acme/app/pull/" + strconv.Itoa(pr)
	}
	return row
}

// TestPRStateFromTheListingsOwnRows: the state is folded from the rows a
// listing read, in the listing's own order, so the fold holds without a bucket
// or a backend: a run of the pull request that is going makes it live whatever
// the newest run ended as, otherwise the newest run decides, and two pull
// requests never share an answer.
func TestPRStateFromTheListingsOwnRows(t *testing.T) {
	const slug = "acme-app-3f9c1d2e4b5a6078" // a storage slug, one token, as a row's run reference carries it
	at := func(daysAgo int) time.Time { return lsNow().AddDate(0, 0, -daysAgo) }
	rows := []runview.Row{
		// PR 1: a run is going on it, and a newer run of it ended ready --
		// the pull request is live, because a run is going on it.
		prStateRow(slug, "20261110-090000-aaaa", at(2), runstore.StatusRunning, runstore.OutcomeNone, 1),
		prStateRow(slug, "20261112-090000-bbbb", at(0), runstore.StatusSucceeded, runstore.OutcomeReady, 1),
		// PR 2: the newest run failed, so the older ready run does not decide.
		prStateRow(slug, "20261111-090000-cccc", at(1), runstore.StatusSucceeded, runstore.OutcomeReady, 2),
		prStateRow(slug, "20261112-090000-dddd", at(0), runstore.StatusFailed, runstore.OutcomeDraft, 2),
		// PR 3: a follow-up that never launched is not going.
		prStateRow(slug, "20261112-090000-eeee", at(0), runview.StatusUnlaunched, runstore.OutcomeNone, 3),
		// PR 4: the run that left it ready is older than a rebase that only
		// put the branch back on its base and a review run that pushed
		// nothing -- neither says what the pull request is, so neither takes
		// the pull request off ready.
		prStateRow(slug, "20261110-090000-aa11", at(2), runstore.StatusSucceeded, runstore.OutcomeReady, 4),
		prStateRow(slug, "20261112-090000-bb11", at(0), runstore.StatusSucceeded, runstore.OutcomeNone, 4),
		prStateRow(slug, "20261112-090000-cc11", at(0), runstore.StatusSucceeded, runstore.OutcomeReviewed, 4),
		// PR 5: the same rebase after a run that left a draft leaves it a
		// draft: looking past the runs that said nothing is not looking past
		// the newest one that did.
		prStateRow(slug, "20261111-090000-dd11", at(1), runstore.StatusFailed, runstore.OutcomeDraft, 5),
		prStateRow(slug, "20261112-090000-ee11", at(0), runstore.StatusSucceeded, runstore.OutcomeNone, 5),
		// A run that opened no pull request.
		prStateRow(slug, "20261112-090000-ffff", at(0), runstore.StatusFailed, runstore.OutcomeNone, 0),
	}
	markPRStates(rows, nil, nil, nil)
	want := []string{prStateLive, prStateLive, prStateStalled, prStateStalled, prStateStalled,
		prStateReady, prStateReady, prStateReady, prStateStalled, prStateStalled, ""}
	for i, row := range rows {
		if row.PRState != want[i] {
			t.Errorf("row %s carries pr_state %q, want %q", row.RunID, row.PRState, want[i])
		}
	}

	// A run whose launch is in flight is going too, in the two shapes the read
	// side gives it, and a run nobody is launching is not.
	for status, going := range map[string]bool{
		runview.StatusPending: true, runview.StatusLaunching: true, string(runstore.StatusRunning): true,
		runview.StatusUnlaunched: false, string(runstore.StatusCancelled): false, runview.StatusError: false,
	} {
		if got := prGoing(status); got != going {
			t.Errorf("prGoing(%q) = %v, want %v", status, got, going)
		}
	}
}

// TestPRStateGroupsOneRepositoryAtATime: two repositories number their pull
// requests from 1, so a pull request is a repository and a number, never a
// number alone: a live PR 1 in one repository does not make PR 1 of another
// live.
func TestPRStateGroupsOneRepositoryAtATime(t *testing.T) {
	at := lsNow()
	rows := []runview.Row{
		{Run: "acme-app-3f9c1d2e4b5a6078/20261112-090000-aaaa", RunID: "20261112-090000-aaaa", Created: at,
			Status: string(runstore.StatusRunning), PR: 1},
		{Run: "acme-other-8b1e5a9d3c7f2046/20261112-090000-bbbb", RunID: "20261112-090000-bbbb", Created: at,
			Status: string(runstore.StatusFailed), Outcome: string(runstore.OutcomeDraft), PR: 1},
	}
	markPRStates(rows, nil, nil, nil)
	if rows[0].PRState != prStateLive || rows[1].PRState != prStateStalled {
		t.Fatalf("PR 1 of acme/app is %q and PR 1 of acme/other is %q, want live and stalled: a pull request number means one repository",
			rows[0].PRState, rows[1].PRState)
	}
}

// TestPRStateReadsTheTaskWhenTheRunHasNoRecord: a run that has not written a
// record still names the pull request its task carries, and a listing groups
// it by that: a run going on the pull request is what makes its state live,
// exactly as it is for a run whose record is readable.
func TestPRStateReadsTheTaskWhenTheRunHasNoRecord(t *testing.T) {
	f := newCloudFixture(t)
	id := runIDAt(0, "000700", "a701")
	exec := seedSpec(t, f, prStateTaskFor(id, 21), true)
	f.run.SetState(exec, backend.StateRunning)

	got, _ := lsJSON(t, "--since", "0")
	if len(got.Runs) != 1 || got.Runs[0].PRState != prStateLive {
		t.Fatalf("a running run whose record has not arrived carries %+v, want the live state of the pull request its task names", got.Runs)
	}
}

// TestRunsLsPRStateIsTheSameUnderPRAndDebt: --pr N and --debt choose which rows
// a listing prints and never what its fold reads, so a row they print carries
// the state the plain listing gives it. Two runs going on a pull request are
// what shows it: a review run of one, which --pr N keeps for the fold and does
// not print (a review is not one of the pull request's own runs), and a run
// --debt leaves out of its listing, which is still a run of the pull request
// whose row it prints.
func TestRunsLsPRStateIsTheSameUnderPRAndDebt(t *testing.T) {
	f := newCloudFixture(t)
	own := runIDAt(0, "000100", "a001")    // PR 31: the run that left it ready
	review := runIDAt(0, "000200", "b001") // PR 31: a review of it, in flight
	debt := runIDAt(1, "000300", "c001")   // PR 32: a run filed from a triage deferral
	going := runIDAt(0, "000400", "d001")  // PR 32: a run going on the pull request

	// PR 31: a run that ended ready, and a review of it that is going -- the
	// review's own record names no pull request until its artifact stage.
	seedSpec(t, f, prStateTaskFor(own, 31), false)
	writeRecord(t, f, own, &runstore.Record{Version: 1, RunID: own, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize",
		PR: &runstore.PRRef{Number: 31, URL: "https://github.com/acme/app/pull/31"}})
	exec := seedSpec(t, f, reviewTaskFor(review, 31), true)
	f.run.SetState(exec, backend.StateRunning)
	writeRecord(t, f, review, &runstore.Record{Version: 1, RunID: review, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "review", Execution: exec})

	// PR 32: a debt run that ended ready, and a run going on the pull request.
	// The mark is the task's own field on a follow-up spec as the CLI files one
	// (a task that names a pull request names the run before it too).
	debtTask := prStateTaskFor(debt, 32)
	debtTask.Debt = true
	seedSpec(t, f, debtTask, false)
	writeRecord(t, f, debt, &runstore.Record{Version: 1, RunID: debt, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, Stage: "finalize",
		PR: &runstore.PRRef{Number: 32, URL: "https://github.com/acme/app/pull/32"}})
	exec = seedSpec(t, f, prStateTaskFor(going, 32), true)
	f.run.SetState(exec, backend.StateRunning)
	writeRecord(t, f, going, &runstore.Record{Version: 1, RunID: going, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "implement", Execution: exec,
		PR: &runstore.PRRef{Number: 32, URL: "https://github.com/acme/app/pull/32"}})

	all, _ := lsJSON(t, "--since", "0")
	want := prStatesOf(all.Runs)
	for _, id := range []string{own, review, debt, going} {
		if want[id] != prStateLive {
			t.Fatalf("the fixture's run %s carries pr_state %q, want live: a run is going on both pull requests", id, want[id])
		}
	}

	// --pr 31 prints the pull request's own run alone: the review run going on
	// it is a run of it and not one of its runs, so it is kept for the fold and
	// not printed -- and the run that is printed carries the state of the pull
	// request, live, not the ready its own record ended with.
	got, _ := lsJSON(t, "--since", "0", "--pr", "31")
	if ids := runIDs(got.Runs); !slices.Equal(ids, []string{own}) {
		t.Fatalf("runs ls --pr 31 listed %v, want the pull request's own runs alone: a review run of it in flight is kept for the fold, not printed", ids)
	}
	if got.Runs[0].PRState != want[own] {
		t.Errorf("runs ls --pr 31 gives %s pr_state %q and the plain listing gives it %q, want the same state",
			own, got.Runs[0].PRState, want[own])
	}
	// Which is what --state reads: a review going is a run going on the pull
	// request, so the pull request's runs are the live ones.
	got, _ = lsJSON(t, "--since", "0", "--pr", "31", "--state", "live")
	if ids := runIDs(got.Runs); !slices.Equal(ids, []string{own}) {
		t.Errorf("runs ls --pr 31 --state live listed %v, want %v: a review of the pull request is going", ids, []string{own})
	}

	// --debt prints the debt run alone, and its state is the pull request's:
	// the run going on it is not a debt run and is still a run of it.
	got, _ = lsJSON(t, "--since", "0", "--debt")
	if ids := runIDs(got.Runs); !slices.Equal(ids, []string{debt}) {
		t.Fatalf("runs ls --debt listed %v, want the run whose task is marked debt alone", ids)
	}
	if got.Runs[0].PRState != prStateLive {
		t.Errorf("runs ls --debt gives %s pr_state %q, want %q: a run is going on its pull request", debt, got.Runs[0].PRState, prStateLive)
	}
}

// TestPRStateReadsAReviewRunsTask: a review run is a run going on the pull
// request it reviews, and its own record says which that is only at the
// artifact stage, which is what ends the review -- so the fold takes the number
// from the task (markPRStates' reviewing), and while the review is going the
// pull request reads live and the review's own row carries that state. A review
// of several is on no single pull request (chain_continues.go's
// continuesPRChain) and the listing places it on none.
func TestPRStateReadsAReviewRunsTask(t *testing.T) {
	const slug = "acme-app-3f9c1d2e4b5a6078"
	at := lsNow()
	rows := []runview.Row{
		// PR 21: the run that left it ready, then a review of it that is going.
		prStateRow(slug, "20261112-090000-aa21", at, runstore.StatusSucceeded, runstore.OutcomeReady, 21),
		{Run: slug + "/20261112-090000-bb21", RunID: "20261112-090000-bb21", Created: at,
			Status: string(runstore.StatusRunning)},
	}
	markPRStates(rows, map[string]int{"20261112-090000-bb21": 21}, nil, nil)
	for i, want := range []string{prStateLive, prStateLive} {
		if rows[i].PRState != want {
			t.Errorf("row %s carries pr_state %q, want %q", rows[i].RunID, rows[i].PRState, want)
		}
	}

	// The same review run of a launch that names several: no number is a
	// number the run's task gives it, so the pull request it reviews stays
	// whatever its own runs said and the review's row carries no state.
	rows = []runview.Row{
		prStateRow(slug, "20261112-090000-cc21", at, runstore.StatusSucceeded, runstore.OutcomeReady, 22),
		{Run: slug + "/20261112-090000-dd21", RunID: "20261112-090000-dd21", Created: at,
			Status: string(runstore.StatusRunning)},
	}
	markPRStates(rows, nil, nil, nil)
	for i, want := range []string{prStateReady, ""} {
		if rows[i].PRState != want {
			t.Errorf("row %s carries pr_state %q, want %q", rows[i].RunID, rows[i].PRState, want)
		}
	}
}

// seedManyPauses seeds n pauses, a third overdue with nothing resuming them
// and the rest standing, and answers the client that reads their nodes.
func seedManyPauses(t *testing.T, n int) (*cloudFixture, *rtdb.Client) {
	t.Helper()
	f := newCloudFixture(t)
	for i := range n {
		due := time.Hour
		if i%3 == 0 {
			due = -(pauseOverdue + time.Duration(i)*time.Minute)
		}
		run := wallRunIDAt(0, "170000", fmt.Sprintf("%04x", i))
		pausedRun(t, f, run, "", 0, time.Now().UTC().Truncate(time.Second))
		pausedNode(t, f, run, run, time.Now().Add(due), false)
	}
	db, err := rtdb.New(f.budget.DB.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	return f, db
}

func openPauseBucket(t *testing.T, f *cloudFixture) *blobx.Bucket {
	t.Helper()
	b, err := blobx.Open(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestPauseFiguresReadsInParallel(t *testing.T) {
	f, db := seedManyPauses(t, 40)
	var cur, peak atomic.Int32
	prev := readPauseRecord
	readPauseRecord = func(ctx context.Context, b *blobx.Bucket, slug, run string) (*runstore.Record, error) {
		n := cur.Add(1)
		defer cur.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		return prev(ctx, b, slug, run)
	}
	t.Cleanup(func() { readPauseRecord = prev })
	pauseFigures(context.Background(), openPauseBucket(t, f), db, nil, time.Now())
	if p := peak.Load(); p < 2 || p > pauseReadsAtOnce {
		t.Errorf("peak concurrent reads = %d, want between 2 and %d", p, pauseReadsAtOnce)
	}
}

func TestPauseFiguresSameAnswer(t *testing.T) {
	const n = 200
	f, db := seedManyPauses(t, n)
	fig := pauseFigures(context.Background(), openPauseBucket(t, f), db, nil, time.Now())
	paused, standing, overdue := fig.paused, fig.standing, fig.overdue
	wantOverdue := (n + 2) / 3
	if paused != n || standing != n-wantOverdue || len(overdue) != wantOverdue {
		t.Fatalf("paused, standing, overdue = %d, %d, %d; want %d, %d, %d", paused, standing, len(overdue), n, n-wantOverdue, wantOverdue)
	}
	for i := 1; i < len(overdue); i++ {
		if overdue[i].at.Before(overdue[i-1].at) {
			t.Fatalf("overdue not oldest first at %d", i)
		}
	}
}

func TestPauseFiguresOrdersEqualInstantsByRunID(t *testing.T) {
	f := newCloudFixture(t)
	at := time.Now().Add(-(pauseOverdue + time.Hour))
	for _, hex := range []string{"0c0c", "0a0a", "0f0f", "0b0b", "0e0e", "0d0d", "090a", "0909", "0808", "0707", "0606", "0505"} {
		run := wallRunIDAt(0, "170000", hex)
		pausedRun(t, f, run, "", 0, time.Now().UTC().Truncate(time.Second))
		pausedNode(t, f, run, run, at, false)
	}
	db, err := rtdb.New(f.budget.DB.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	overdue := pauseFigures(context.Background(), openPauseBucket(t, f), db, nil, time.Now()).overdue
	if len(overdue) != 12 {
		t.Fatalf("overdue = %d, want 12", len(overdue))
	}
	if !slices.IsSortedFunc(overdue, func(a, b overduePause) int { return strings.Compare(a.run, b.run) }) {
		t.Errorf("equal instants are not ordered by run id: %v", overdue)
	}
}

func TestPauseFiguresBoundsEachRead(t *testing.T) {
	f, db := seedManyPauses(t, 3)
	prevT, prevR := pauseReadTimeout, readPauseRecord
	pauseReadTimeout = 50 * time.Millisecond
	readPauseRecord = func(ctx context.Context, _ *blobx.Bucket, _, _ string) (*runstore.Record, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t.Cleanup(func() { pauseReadTimeout, readPauseRecord = prevT, prevR })
	done := make(chan int)
	go func() {
		done <- pauseFigures(context.Background(), openPauseBucket(t, f), db, nil, time.Now()).paused
	}()
	select {
	case paused := <-done:
		if paused != 0 {
			t.Errorf("paused = %d, want 0: a read that timed out is dropped", paused)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pauseFigures did not return: the read is not bounded")
	}
}

func TestPauseFiguresUnderAHold(t *testing.T) {
	f := newCloudFixture(t)
	now := time.Now()
	run := wallRunIDAt(0, "170000", "0c0c")
	pausedRun(t, f, run, "", 0, now.UTC().Truncate(time.Second))
	pausedNode(t, f, run, run, now.Add(-2*time.Hour), false)
	db, err := rtdb.New(f.budget.DB.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]any{"on": true}
	lifted := func(ago time.Duration) map[string]any {
		return map[string]any{"on": false, "at": now.Add(-ago).UnixMilli()}
	}
	for name, tc := range map[string]struct {
		path    string
		node    any
		overdue int
	}{
		"held":              {budget.PathHoldGlobal, held, 0},
		"its repo held":     {budget.PathHoldRepo(appSlug), held, 0},
		"another repo held": {budget.PathHoldRepo("gh-acme-other"), held, 1},
		"lifted 5m ago":     {budget.PathHoldGlobal, lifted(5 * time.Minute), 0},
		"lifted 20m ago":    {budget.PathHoldGlobal, lifted(20 * time.Minute), 1},
		"lifted before it":  {budget.PathHoldGlobal, lifted(3 * time.Hour), 1},
		"the holds unread":  {"", nil, 0},
		"never on hold":     {budget.PathHoldGlobal, nil, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f.budget.DB.Set(budget.PathHold, nil)
			if tc.path != "" {
				f.budget.DB.Set(tc.path, tc.node)
			} else {
				f.budget.DB.DenyRead(budget.PathHold)
				defer f.budget.DB.DenyRead("")
			}
			fig := pauseFigures(context.Background(), openPauseBucket(t, f), db, nil, now)
			if len(fig.overdue) != tc.overdue || fig.paused != 1 || fig.unstarted != 0 {
				t.Errorf("overdue %d, paused %d, unstarted %d; want %d, 1, 0", len(fig.overdue), fig.paused, fig.unstarted, tc.overdue)
			}
		})
	}
}

// The gate must not wait for a pause only this release can resume, or a hold
// set for the upgrade would block it.
func TestPauseFiguresUnderAHoldKeepTheGateOpen(t *testing.T) {
	f := newCloudFixture(t)
	run := wallRunIDAt(0, "170000", "0c0c")
	pausedRun(t, f, run, "", 0, time.Now().UTC().Truncate(time.Second))
	pausedNode(t, f, run, run, time.Now().Add(-2*time.Hour), false)
	b := openPauseBucket(t, f)
	s := runstore.Open(b.Bucket, appSlug, run)
	ts, err := s.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ts.ContextRepos = []string{"acme/lib"}
	if err := s.WriteTask(context.Background(), ts); err != nil {
		t.Fatal(err)
	}
	f.budget.DB.Set(budget.PathHoldGlobal, map[string]any{"on": true})
	db, err := rtdb.New(f.budget.DB.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	if fig := pauseFigures(context.Background(), b, db, nil, time.Now()); fig.paused != 1 || fig.unstarted != 1 || len(fig.overdue) != 0 {
		t.Errorf("paused %d, unstarted %d, overdue %d; want 1, 1, 0", fig.paused, fig.unstarted, len(fig.overdue))
	}
}
