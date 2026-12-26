package cli

//fugaro:labels runs

// fugaro runs show: one run's chain and what is left of its limits
// (docs/run-limit-carry-over spec §7, D1055, D1056). The chain is the unit of
// work whose limits its runs share (D1045), so the command answers the question
// a halted run leaves — how much is left — and it answers it from the same two
// places the engine does: the chain's limit out of the run that began it
// (D1041, D1046) and what the chain has spent out of the budget database's
// per-run ledgers and the run records (D1046, D1047).
//
// The figures are pinned by hand here and every read is a fake: a file://
// bucket, the RTDB and Run fakes, and no network at all.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob"

	"github.com/santhosh-tekuri/jsonschema/v6"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// The three runs every test here shows: the root that began the chain, the
// follow-up of it, and the tip the command is asked about. The root's stored
// task carries the chain's limit, which is the only place a chain's limit
// lives (D1046).
const (
	showRoot = "20261101-090000-a1a1"
	showMid  = "20261101-120000-b2b2"
	showTip  = "20261101-150000-c3c3"
)

// showLimit is the chain limit the root's task carries: one figure in each of
// the four dimensions (D1042).
func showLimit() task.Overrides {
	usd, tokens, rounds := 4.0, int64(800000), 4
	return task.Overrides{MaxUSD: &usd, MaxTokens: &tokens, MaxTime: "45m", MaxReviewRounds: &rounds}
}

// showStarted is when every run of the chain here started, and showElapsed the
// five minutes each of them ran: three runs put 15m0s against the chain's 45m0s
// wall-time limit (D1060 reads the record's elapsed time).
var (
	showStarted = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	showElapsed = 5 * time.Minute
)

// showHalt is what a halted run of the chain carries in its record: the run cap
// the runner stopped it for, with the sentence it writes beside it.
var showHalt = runstore.Halt{Reason: runstore.HaltRunCap, Scope: "run", At: time.Date(2026, 11, 1, 15, 5, 0, 0, time.UTC), Detail: "run spent $5.00 of $5.00"}

// seedShowRun stores id as a run of the chain the root began: its task carries
// o (only the root's is the chain's limit) and its record is a follow-up of
// previous that ran five minutes, held rounds review rounds and states costUSD
// as its model spend — the figure a chain reads with the budget off (D1046).
func seedShowRun(t *testing.T, f *cloudFixture, id, previous string, o task.Overrides, costUSD float64, rounds int) {
	t.Helper()
	spec := firstRunSpec(id)
	if previous != "" {
		spec = followUpSpec(id, showRoot, previous, 7)
	}
	spec.Overrides = o
	seedSpec(t, f, spec, false)
	rec := prRecord(id, "", 7, costUSD)
	rec.Branch, rec.StartedAt = "fugaro/"+showRoot, showStarted
	finished := showStarted.Add(showElapsed)
	rec.FinishedAt = &finished
	rec.Reviews = make([]runstore.ReviewSummary, rounds)
	if previous != "" {
		rec.FollowUp = &runstore.FollowUp{PR: 7, PreviousRun: previous}
	}
	writeRecord(t, f, id, rec)
}

// showRecord is a run's record as the bucket holds it: the tests that change
// one field of it — the halt, the layers its policy names — read it back,
// change it and write it again.
func showRecord(t *testing.T, f *cloudFixture, id string) *runstore.Record {
	t.Helper()
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	rec, err := runstore.Open(b, appSlug, id).ReadRecord(ctx)
	if err != nil {
		t.Fatalf("result.json of %s: %v", id, err)
	}
	return rec
}

// showRig is the chain with the budget on: the three runs' ledgers hold 2.25
// dollars (reserved less released) and 550000 tokens between them, and the
// records put 15 minutes and two review rounds against the chain's limits.
func showRig(t *testing.T) *cloudFixture {
	t.Helper()
	f := newLaunchBudget(t, "enforce")
	seedChain(t, f.cloudFixture)
	for id, l := range map[string]budget.RunLedger{
		showRoot: {Reserved: 2_000_000, Released: 500_000, Tokens: 400_000},
		showMid:  {Reserved: 1_000_000, Released: 500_000, Tokens: 100_000},
		showTip:  {Reserved: 250_000, Released: 0, Tokens: 50_000},
	} {
		f.db.Set(budget.PathRun(appSlug, id), l)
	}
	return f.cloudFixture
}

// seedChain is the chain's three runs as their tasks and records alone, which
// is every figure a budget-off chain has (D1046).
func seedChain(t *testing.T, f *cloudFixture) {
	t.Helper()
	seedShowRun(t, f, showRoot, "", showLimit(), 1.5, 1)
	seedShowRun(t, f, showMid, showRoot, task.Overrides{}, 0.5, 1)
	seedShowRun(t, f, showTip, showMid, task.Overrides{}, 0.25, 0)
}

// showRow is one dimension's row of runs show's table, as the words after the
// dimension: limit, used, remaining, source. The row is found by its dimension
// cell, which is the vocabulary the JSON prints too.
func showRow(t *testing.T, out, dim string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 && fields[0] == dim {
			return strings.Join(fields[1:], " ")
		}
	}
	t.Fatalf("runs show printed no %s row:\n%s", dim, out)
	return ""
}

// TestRunsShowPrintsTheChainLimits is the headline: for one run the command
// prints the chain it belongs to, each dimension's limit, what the chain has
// used and what is left, and the source of each limit. The figures are three
// runs deep, so a chain read that stopped at the run it was asked about — the
// shortening D1047 exists to prevent — reads differently on every row.
func TestRunsShowPrintsTheChainLimits(t *testing.T) {
	showRig(t)
	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show %s: %v (%s)", showTip, err, errOut)
	}
	for _, tc := range []struct{ dim, want string }{
		{"usd", "4 dollars 2.25 dollars 1.75 dollars chain"},
		{"tokens", "800000 tokens 550000 tokens 250000 tokens chain"},
		{"time", "45m0s 15m0s 30m0s chain"},
		{"review_rounds", "4 rounds 2 rounds 2 rounds chain"},
	} {
		if got := showRow(t, out, tc.dim); got != tc.want {
			t.Errorf("%s row = %q, want %q\n%s", tc.dim, got, tc.want, out)
		}
	}
	if !strings.Contains(out, showRoot) || !strings.Contains(out, "3 runs") || !strings.Contains(out, "ENFORCED") {
		t.Errorf("runs show does not name the chain it read:\n%s", out)
	}
	if strings.Contains(out, "UNENFORCED") {
		t.Errorf("runs show marks an installation running the budget UNENFORCED:\n%s", out)
	}
}

// TestRunsShowNamesTheChainLayerAsChainSource: a chain limit's figure is the
// root launch's own, written by its `--max-*` flags and merged as the chain
// layer (D1041, D1043), so its source is policy.SourceChain (F4, D1055) — and
// it is that whatever the shown run's own record says. Before the layer had a
// name of its own every layer past the first two was called `branch`, and a
// limit printed as coming from the branch names a place the number did not come
// from (spec §2).
//
// The record is the trap. Sources names the layer that set each *merge* key,
// and the dollar key is also the repository's own per-run cap: a repository
// whose fugaro.yaml sets budget.per_run_usd writes `branch` there, so a source
// read off the shown run's record labels the chain's figure with a layer that
// set a different number. The tip's record here names all four other layers.
//
// A record that carries no policy block is the other half: the silence is the
// chain layer's too.
func TestRunsShowNamesTheChainLayerAsChainSource(t *testing.T) {
	t.Run("the record's merge names other layers", func(t *testing.T) {
		f := showRig(t)
		rec := showRecord(t, f, showTip)
		rec.Policy = &runstore.PolicyRecord{Sources: map[string]string{
			policy.KeyPerRunUSD:       policy.SourceBranch,
			policy.KeyMaxRunTokens:    policy.SourceCeiling,
			policy.KeyMaxRunTime:      policy.SourcePolicy,
			policy.KeyMaxReviewRounds: policy.SourceDefaultBranch,
		}}
		writeRecord(t, f, showTip, rec)

		out, errOut, err := execute(t, "runs", "show", showTip)
		if err != nil {
			t.Fatalf("runs show: %v (%s)", err, errOut)
		}
		for _, dim := range []string{"usd", "tokens", "time", "review_rounds"} {
			if got := showRow(t, out, dim); !strings.HasSuffix(got, " "+policy.SourceChain) {
				t.Errorf("%s row = %q, want its source to be %q\n%s", dim, got, policy.SourceChain, out)
			}
		}
		if strings.Contains(out, policy.SourceBranch) || strings.Contains(out, policy.SourceCeiling) {
			t.Errorf("a chain limit is printed as coming from the layer that set the run's own cap (F4):\n%s", out)
		}
		// The same column travels in the document the console, the coordinator
		// and an orchestrator read (D1056).
		jout, jerrOut, err := execute(t, "runs", "show", "--json", showTip)
		if err != nil {
			t.Fatalf("runs show --json: %v (%s)", err, jerrOut)
		}
		var doc struct {
			Limits []struct {
				Source string `json:"source"`
			} `json:"limits"`
		}
		if err := json.Unmarshal([]byte(jout), &doc); err != nil {
			t.Fatal(err)
		}
		for i, l := range doc.Limits {
			if l.Source != policy.SourceChain {
				t.Errorf("limits[%d].source = %q, want %q", i, l.Source, policy.SourceChain)
			}
		}
	})
	t.Run("a record with no policy block", func(t *testing.T) {
		showRig(t)
		out, errOut, err := execute(t, "runs", "show", showTip)
		if err != nil {
			t.Fatalf("runs show: %v (%s)", err, errOut)
		}
		if got := showRow(t, out, "usd"); !strings.HasSuffix(got, " "+policy.SourceChain) {
			t.Errorf("usd row = %q, want the chain layer's own name as its source\n%s", got, out)
		}
	})
}

// TestRunsShowSanitizesTheRecordsText: part of what this view prints comes out
// of result.json, an object the job's service account — and so the agent — can
// write, and a control character in a printed string rewrites the operator's
// screen, plants a hyperlink or sets the clipboard (safetext.go). The record's
// text in this view is the repository's name and the halt's own sentence; what
// a row's source cell holds is the chain layer's own name and not the record's
// (ChainLimit.Source), so the cell is defended rather than exercised here.
func TestRunsShowSanitizesTheRecordsText(t *testing.T) {
	f := showRig(t)
	rec := showRecord(t, f, showTip)
	h := showHalt
	h.Detail = "run spent \x1b[2J$5.00 of $5.00\nand $9.00 more\x07"
	rec.Repo, rec.Status, rec.Halt = "acme/app\x1b]52;c;AAAA\x07", runstore.StatusHalted, &h
	writeRecord(t, f, showTip, rec)

	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show: %v (%s)", err, errOut)
	}
	text := out + errOut
	for _, bad := range []string{"\x1b", "\x07", "\r"} {
		if strings.Contains(text, bad) {
			t.Errorf("runs show prints %q from the record:\n%s", bad, text)
		}
	}
	// A newline of the record's own would forge a line of the view: the halt
	// stays one line, and what the record wrote after its newline is inside
	// that line rather than at the head of one of its own.
	if strings.Contains(text, "\nand $9.00 more") {
		t.Errorf("a newline in the record's halt opened a line of the view:\n%s", text)
	}
	if !strings.Contains(text, "and $9.00 more") {
		t.Errorf("runs show dropped the halt's own text rather than neutralizing its controls:\n%s", text)
	}
}

// TestRunsShowMarksAChainWithNoDatabaseUnenforced: an installation with no
// budget database has no ledger, so the chain's dollar figure is the records'
// and the token dimension has no figure at all — the record carries no
// whole-run token total, and the cache sums it does carry are not one (D1046,
// D1051, T10). The command marks the chain UNENFORCED and prints the token
// dimension as unmeasured rather than approximating it or reading the limit as
// unspent.
//
// This is the installation of a release that never created a database, and
// `runs show` is the only command left that reads a chain there: every launch
// of one is refused, with the fix, because every run has a budget identity
// (AB4, F7). The state is asked for rather than assumed — the harness gives
// every fixture a database (noBudget).
func TestRunsShowMarksAChainWithNoDatabaseUnenforced(t *testing.T) {
	f := newCloudFixture(t)
	f.noBudget(t)
	seedChain(t, f)

	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show: %v (%s)", err, errOut)
	}
	if !strings.Contains(out, "UNENFORCED") {
		t.Errorf("runs show does not mark a chain no database can answer for UNENFORCED:\n%s", out)
	}
	if got, want := showRow(t, out, "usd"), "4 dollars 2.25 dollars 1.75 dollars chain"; got != want {
		t.Errorf("usd row = %q, want the records' own figure %q\n%s", got, want, out)
	}
	if got, want := showRow(t, out, "tokens"), "800000 tokens unmeasured unmeasured chain"; got != want {
		t.Errorf("tokens row = %q, want %q\n%s", got, want, out)
	}
}

// TestRunsShowJSONMarksAChainWithNoDatabaseUnenforced is the same report as the
// document a machine reads: the JSON `runs show` prints is one document with a
// launch's reply (D1056), so the ENFORCED member and the unmeasured token row
// are the same facts in both, and they are pinned here because a launch's reply
// can no longer carry them — the launch an unenforced chain would have to be
// read from is refused (AB4, F7). The unmeasured dimension stays absent rather
// than becoming a zero the chain never spent (D1051, F8, T10).
func TestRunsShowJSONMarksAChainWithNoDatabaseUnenforced(t *testing.T) {
	f := newCloudFixture(t)
	f.noBudget(t)
	seedChain(t, f)

	res := jsonRunsShow(t, showTip)
	if res.Enforced {
		t.Errorf("runs show --json = %+v, want a chain no database can answer for marked UNENFORCED", res)
	}
	if res.Chain != showRoot {
		t.Errorf("chain = %q, want %q", res.Chain, showRoot)
	}
	if want := jsonLimitRows(false); !reflect.DeepEqual(res.Limits, want) {
		t.Errorf("limits = %+v, want %+v", res.Limits, want)
	}
	for _, row := range res.Limits {
		if row.Dimension == runstore.Tokens && (row.Used != nil || row.Remaining != nil) {
			t.Errorf("the token row = %+v, want it unmeasured rather than a figure the records do not hold", row)
		}
	}
}

// dropStoredTask removes a run's task.json from the fixture's bucket, which is
// what an aged-out chain root looks like from here: the bucket drops a run's
// objects together once the run is older than its window, and the chain's limit
// lives in that one object (D1046).
func dropStoredTask(t *testing.T, f *cloudFixture, id string) {
	t.Helper()
	ctx := context.Background()
	b, err := blob.OpenBucket(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := runstore.Open(b, appSlug, id).DeleteFile(ctx, "task.json"); err != nil {
		t.Fatalf("deleting task.json of %s: %v", id, err)
	}
}

// TestRunsShowSaysWhenTheChainsLimitCouldNotBeRead: the chain's limit lives in
// the stored task of the run that began it (D1046) and the bucket ages a run's
// objects out, so a chain whose root is older than that window has no figure
// left to read. The empty limits that follows is not a chain that bounds
// nothing — read for each other, an unknown limit reads as an unlimited one and
// the answer says the opposite of the truth, which is what the null of an
// unmeasured dimension prevents one level down (D1051). limits_read is the
// member that keeps the two apart in the document too (D1056), and the chain
// itself is still answered: the runs the link reached and what they spent are a
// fact about them whatever the root's object held.
func TestRunsShowSaysWhenTheChainsLimitCouldNotBeRead(t *testing.T) {
	t.Run("the root's task is gone", func(t *testing.T) {
		f := showRig(t)
		dropStoredTask(t, f, showRoot)

		out, errOut, err := execute(t, "runs", "show", showTip)
		if err != nil {
			t.Fatalf("runs show %s: %v (%s)", showTip, err, errOut)
		}
		if !strings.Contains(out, "the chain's limit could not be read") {
			t.Errorf("runs show does not say the chain's limit could not be read:\n%s", out)
		}
		if strings.Contains(out, "bounds none") {
			t.Errorf("a chain whose limit could not be read is printed as one that bounds nothing:\n%s", out)
		}
		if !strings.Contains(out, showRoot) || !strings.Contains(out, "3 runs") {
			t.Errorf("runs show drops what it did read of the chain:\n%s", out)
		}

		jout, jerrOut, err := execute(t, "runs", "show", "--json", showTip)
		if err != nil {
			t.Fatalf("runs show --json: %v (%s)", err, jerrOut)
		}
		var got struct {
			Chain      string `json:"chain"`
			LimitsRead bool   `json:"limits_read"`
			Limits     []any  `json:"limits"`
		}
		if err := json.Unmarshal([]byte(jout), &got); err != nil {
			t.Fatal(err)
		}
		if got.Chain != showRoot || got.LimitsRead || len(got.Limits) != 0 {
			t.Errorf("chain = %q, limits_read = %v, %d limits: want the chain read, its limit not, and no rows", got.Chain, got.LimitsRead, len(got.Limits))
		}
	})
	t.Run("a chain that bounds nothing", func(t *testing.T) {
		f := newLaunchBudget(t, "enforce")
		seedShowRun(t, f.cloudFixture, showRoot, "", task.Overrides{}, 1.0, 0)
		seedShowRun(t, f.cloudFixture, showMid, showRoot, task.Overrides{}, 0.5, 0)
		seedShowRun(t, f.cloudFixture, showTip, showMid, task.Overrides{}, 0.25, 0)

		out, errOut, err := execute(t, "runs", "show", showTip)
		if err != nil {
			t.Fatalf("runs show %s: %v (%s)", showTip, err, errOut)
		}
		if !strings.Contains(out, "bounds none of the four dimensions") {
			t.Errorf("runs show does not say a chain with no limit bounds nothing:\n%s", out)
		}
		if strings.Contains(out, "could not be read") {
			t.Errorf("a chain that bounds nothing is printed as one whose limit could not be read:\n%s", out)
		}
		// The same two documents, told apart by the same member: the limit was
		// read here and it is empty, and a consumer that read the two empty
		// limits arrays for each other would bound neither chain.
		jout, jerrOut, err := execute(t, "runs", "show", "--json", showTip)
		if err != nil {
			t.Fatalf("runs show --json: %v (%s)", err, jerrOut)
		}
		var got struct {
			LimitsRead bool  `json:"limits_read"`
			Limits     []any `json:"limits"`
		}
		if err := json.Unmarshal([]byte(jout), &got); err != nil {
			t.Fatal(err)
		}
		if !got.LimitsRead || len(got.Limits) != 0 {
			t.Errorf("limits_read = %v with %d limits, want a limit that was read and bounds nothing", got.LimitsRead, len(got.Limits))
		}
	})
}

// TestRunsShowResolvesARepoPath: --repo is documented as taking a path inside a
// checkout, and repoArg is the one resolver of that value (repo_arg.go), which
// every sibling command runs. Without it the path is handed to the run resolver
// as though it were part of a run reference, and refused with a sentence naming
// neither the flag nor the value.
func TestRunsShowResolvesARepoPath(t *testing.T) {
	testutil.IsolateGit(t)
	showRig(t)
	checkout := repoArgCheckout(t, filepath.Join(t.TempDir(), "checkout"), githubOrigin)

	out, errOut, err := execute(t, "runs", "show", showTip, "--repo", checkout)
	if err != nil {
		t.Fatalf("runs show %s --repo %s: %v (%s)", showTip, checkout, err, errOut)
	}
	if !strings.Contains(out, showRoot) || !strings.Contains(out, "ENFORCED") {
		t.Errorf("runs show --repo <path> did not resolve the checkout to its repository:\n%s", out)
	}
}

// TestRunsShowNamesTheHalt: a halted run's first question is how much is left
// (D1055), and the halt itself is the rest of the answer — why it stopped, over
// what, and when.
func TestRunsShowNamesTheHalt(t *testing.T) {
	f := showRig(t)
	rec := showRecord(t, f, showTip)
	rec.Status, rec.Halt = runstore.StatusHalted, &showHalt
	writeRecord(t, f, showTip, rec)

	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show: %v (%s)", err, errOut)
	}
	want := "Halted:   run_cap (run) at 2026-11-01T15:05:00Z: run spent $5.00 of $5.00"
	if !strings.Contains(out, want) {
		t.Errorf("runs show lacks %q:\n%s", want, out)
	}
}

// TestRunsShowSaysWhyAPausedRunWasSuspended: a run the credentials service
// suspended says when it comes back and why it went (C3, contract-pause
// "why"). The pause lives on the service's own node — namespace `paused/`,
// written by the service alone (runstore.PauseNode, D3189) — and nowhere the
// runs bucket holds, so `runs show` reads it for the one run it was asked about
// and prints the resume instant and the cause, in text and in `--json`. A run
// that did not pause carries no `pause` member at all.
func TestRunsShowSaysWhyAPausedRunWasSuspended(t *testing.T) {
	f := showRig(t)
	const why = "usage limit on bmb (http 503; unified-header reset)"
	resume := time.Date(2026, 11, 1, 16, 0, 0, 0, time.UTC)
	rec := showRecord(t, f, showTip)
	rec.Status, rec.Outcome, rec.Halt = runstore.StatusPaused, runstore.OutcomeNone, nil
	writeRecord(t, f, showTip, rec)
	node := runstore.PauseNode{Launcher: "112233445566778899", ResumeAt: resume.UnixMilli(),
		Chain: showRoot, PausedSeconds: 600, Why: why}
	raw, err := node.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	f.ledgerDB.Set(runstore.PauseNodePath(appSlug, showTip), json.RawMessage(raw))

	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show: %v (%s)", err, errOut)
	}
	want := "Paused:   paused until " + resume.Format(pauseStamp) + ": " + why
	if !strings.Contains(out, want) {
		t.Errorf("runs show lacks %q:\n%s", want, out)
	}
	jout, jerrOut, err := execute(t, "runs", "show", "--json", showTip)
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, jerrOut)
	}
	validateRunsShowDoc(t, jout)
	var doc struct {
		Pause *struct {
			ResumeAt string `json:"resume_at"`
			Why      string `json:"why"`
		} `json:"pause"`
	}
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatalf("%v: %s", err, jout)
	}
	if doc.Pause == nil || doc.Pause.Why != why || doc.Pause.ResumeAt != resume.Format(time.RFC3339) {
		t.Errorf("pause on the wire = %+v, want why %q at %s", doc.Pause, why, resume.Format(time.RFC3339))
	}
}

// TestRunsShowJSONMatchesTheSchema validates the document against
// schemas/runs-show.schema.json, the contract the console, the coordinator and
// an orchestrator read it by (D1056), and pins the members a consumer branches
// on. The shape is the one L7's launch reply carries for `chain` and `limits[]`,
// so the two cannot drift.
func TestRunsShowJSONMatchesTheSchema(t *testing.T) {
	f := showRig(t)
	// The run's own message block is part of the document a consumer reads
	// (F13), so it is written onto the record the schema is checked against:
	// the validated document is the one a run that took messages produces.
	rec := showRecord(t, f, showTip)
	rec.Messages = showMessages()
	writeRecord(t, f, showTip, rec)
	out, errOut, err := execute(t, "runs", "show", "--json", showTip)
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, errOut)
	}
	validateRunsShowDoc(t, out)

	var got struct {
		Version    int    `json:"version"`
		Repo       string `json:"repo"`
		Run        string `json:"run"`
		Chain      string `json:"chain"`
		RunCount   int    `json:"run_count"`
		Enforced   bool   `json:"enforced"`
		LimitsRead bool   `json:"limits_read"`
		Limits     []struct {
			Dimension string   `json:"dimension"`
			Limit     float64  `json:"limit"`
			Used      *float64 `json:"used"`
			Remaining *float64 `json:"remaining"`
			Source    string   `json:"source"`
		} `json:"limits"`
		Halt     *runstore.Halt `json:"halt"`
		Messages *struct {
			Accepting bool     `json:"accepting"`
			Format    int      `json:"format"`
			Flags     []string `json:"flags"`
			Messages  []struct {
				Seq      int    `json:"seq"`
				State    string `json:"state"`
				Recorded bool   `json:"recorded"`
				Stage    string `json:"stage"`
				Object   *bool  `json:"object"`
			} `json:"messages"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 {
		t.Errorf("version = %d, and the document's first version is 1", got.Version)
	}
	// Repo is the repository's own name and Run is <storage-slug>/<run-id> —
	// the pair runview.Row and launchResult carry — while the chain is a bare
	// run id, the chain being one repository's runs (D1045).
	if got.Repo != "acme/app" || got.Run != appSlug+"/"+showTip {
		t.Errorf("the document is about %s/%s, want acme/app and %s/%s", got.Repo, got.Run, appSlug, showTip)
	}
	if got.Chain != showRoot || got.RunCount != 3 || !got.Enforced {
		t.Errorf("chain = %q, %d runs, enforced = %v, want %q and its three runs, enforced", got.Chain, got.RunCount, got.Enforced, showRoot)
	}
	// The limit was read, and the rows below are it: limits_read false would say
	// the chain's figure was never read, which is the other reading of a
	// document whose limits are empty (ChainLimits.LimitsRead).
	if !got.LimitsRead {
		t.Errorf("limits_read = false for a chain whose root's stored task holds the limit")
	}
	// The amounts are the engine's own figures, unconverted: micro-dollars for
	// the money — the unit the ledger, the caps and every other document count
	// in (runs summary's spent_micros) — whole tokens, seconds, a count. The
	// launch reply carries this same block (D1056), so the two documents print
	// one number for one figure and a conversion in one of them would be drift.
	want := []struct {
		dim                  string
		limit, used, remains float64
	}{
		{"usd", 4_000_000, 2_250_000, 1_750_000},
		{"tokens", 800000, 550000, 250000},
		{"time", 2700, 900, 1800},
		{"review_rounds", 4, 2, 2},
	}
	if len(got.Limits) != len(want) {
		t.Fatalf("limits holds %d dimensions, want %d: %+v", len(got.Limits), len(want), got.Limits)
	}
	for i, w := range want {
		l := got.Limits[i]
		if l.Dimension != w.dim || l.Limit != w.limit || l.Source != policy.SourceChain {
			t.Errorf("limits[%d] = %+v, want %s with limit %v from %q", i, l, w.dim, w.limit, policy.SourceChain)
			continue
		}
		if l.Used == nil || l.Remaining == nil || *l.Used != w.used || *l.Remaining != w.remains {
			t.Errorf("limits[%d] = %+v, want %v used and %v left", i, l, w.used, w.remains)
		}
	}
	if got.Halt != nil {
		t.Errorf("halt = %+v, want none for a run that did not halt", got.Halt)
	}
	// The message block is the run's own account of its channel (F13), read off
	// the record and nothing else: runs show never opens the bucket's tokens/
	// prefix, so the object member — the diagnosis's own answer about the
	// bucket — is absent here rather than false (RM10, F18).
	m := got.Messages
	if m == nil || !m.Accepting || m.Format != runmsg.Format || strings.Join(m.Flags, ",") != runmsg.FlagNow {
		t.Fatalf("messages = %+v, want the run's block, accepting and in format %d", m, runmsg.Format)
	}
	if len(m.Messages) != 2 || m.Messages[0].Seq != 1 || m.Messages[0].State != string(runmsg.StateDelivered) ||
		m.Messages[0].Stage != "implement" || !m.Messages[0].Recorded {
		t.Fatalf("messages = %+v, want the two messages the record holds", m.Messages)
	}
	for i, e := range m.Messages {
		if e.Object != nil {
			t.Errorf("messages[%d].object = %v, and runs show reads the record alone, so it has no answer about the bucket", i, *e.Object)
		}
	}
}

// TestRunsShowRefusesARunThatIsNotInThisRepository: --repo names the repository
// a bare run ID belongs to, so a run that already carries a slug has to agree
// with it — a chain is one repository's runs, and another repository's figures
// are not this one's (D1045). The refusal names both repositories.
func TestRunsShowRefusesARunThatIsNotInThisRepository(t *testing.T) {
	f := chainRig(t)
	addOtherRepo(t, f)
	other := mustSlug("github", "acme/other")
	seedTaskIn(t, f, other, showRoot)

	_, _, err := execute(t, "runs", "show", other+"/"+showRoot, "--repo", limitsRepo)
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "is in "+other) || !strings.Contains(err.Error(), "--repo names "+appSlug) {
		t.Fatalf("runs show %s/%s --repo %s: err = %v, want a refusal naming both repositories", other, showRoot, limitsRepo, err)
	}
	// The run itself is readable where it is: the refusal is about --repo.
	if _, _, err := execute(t, "runs", "show", other+"/"+showRoot, "--repo", "acme/other"); err != nil {
		t.Fatalf("runs show %s/%s --repo acme/other = %v", other, showRoot, err)
	}
}

// showMessages is the block a run's record carries for its message channel: one
// message a coder stage read and one the run never carried (F13).
func showMessages() *runmsg.Record {
	sent := time.Date(2026, 11, 1, 15, 1, 0, 0, time.UTC)
	delivered := sent.Add(90 * time.Second)
	return &runmsg.Record{Accepting: true, Format: runmsg.Format, Flags: []string{runmsg.FlagNow},
		Messages: []runmsg.Delivery{
			{Seq: 1, SentAt: &sent, SentBy: "dana@example.com", Flags: []string{runmsg.FlagNow},
				State: runmsg.StateDelivered, Stage: "implement", DeliveredAt: &delivered},
			{Seq: 2, SentAt: &sent, SentBy: "dana@example.com", State: runmsg.StateUndelivered,
				Reason: "the run ended before a coder stage carried it"},
		}}
}

// TestRunsShowMessages: the block a run keeps about the messages it was sent is
// part of what runs show prints, in the text and in --json, under the line that
// says whose account it is — the record is the run's own, which its agent can
// rewrite, so what it holds is what the run recorded and not proof (F20). The
// command reads the record alone: the message objects, the bucket's own copy
// and the second opinion a diagnosis takes, are not what this document is about
// (RM10, F18). A run whose record carries no block is unchanged.
func TestRunsShowMessages(t *testing.T) {
	f := showRig(t)
	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show %s: %v (%s)", showTip, err, errOut)
	}
	if strings.Contains(out, "Messages") {
		t.Errorf("a run whose record carries no messages block prints one:\n%s", out)
	}
	js, _, err := execute(t, "runs", "show", "--json", showTip)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(js, `"messages"`) {
		t.Errorf("a run whose record carries no messages block carries one in its document:\n%s", js)
	}

	rec := showRecord(t, f, showTip)
	rec.Messages = showMessages()
	writeRecord(t, f, showTip, rec)

	out, errOut, err = execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show %s: %v (%s)", showTip, err, errOut)
	}
	for _, want := range []string{
		"Messages (as the run recorded them)",
		"#1 delivered in implement by dana@example.com (now)",
		"#2 undelivered by dana@example.com: the run ended before a coder stage carried it",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("runs show lacks %q:\n%s", want, out)
		}
	}
	// The two things only a diagnosis can say are absent, not empty: runs show
	// has no line to send a message again and no answer about the bucket.
	if strings.Contains(out, "fugaro run") || strings.Contains(out, "text expired") {
		t.Errorf("runs show prints what only a diagnosis of the bucket can:\n%s", out)
	}

	var doc struct {
		Messages *MessagesDoc `json:"messages"`
	}
	js, _, err = execute(t, "runs", "show", "--json", showTip)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatalf("%v\n%s", err, js)
	}
	if doc.Messages == nil {
		t.Fatalf("runs show --json of a run with messages carries no block:\n%s", js)
	}
	if !doc.Messages.Accepting || doc.Messages.Format != runmsg.Format || strings.Join(doc.Messages.Flags, ",") != runmsg.FlagNow {
		t.Errorf("block = %+v, want the run accepting format %d with the flag it honours", doc.Messages, runmsg.Format)
	}
	if len(doc.Messages.Messages) != 2 {
		t.Fatalf("block holds %d messages, want the record's two: %+v", len(doc.Messages.Messages), doc.Messages.Messages)
	}
	if doc.Messages.Messages[0].DeliveredAt == nil {
		t.Errorf("message 1 = %+v, want it delivered at a time", doc.Messages.Messages[0])
	}
	if doc.Messages.Messages[1].Reason == "" || doc.Messages.Messages[1].State != runmsg.StateUndelivered {
		t.Errorf("message 2 = %+v, want the fate and the reason the record states", doc.Messages.Messages[1])
	}

	t.Run("a run that reads no messages says so", func(t *testing.T) {
		rec := showRecord(t, f, showTip)
		rec.Messages = &runmsg.Record{Accepting: false, Format: runmsg.Format}
		writeRecord(t, f, showTip, rec)
		out, _, err := execute(t, "runs", "show", showTip)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "this run reads no messages: accepting false in the run's record") {
			t.Errorf("a run that reads no messages does not say so:\n%s", out)
		}
	})
}

// TestRunsShowScopeFilter: the run's verify rows carry each record's
// scope_filter — the -run expression and packages a scoped launch narrowed its
// tests to — on the human screen and in the document (S3), so `runs show` says
// a run's tests were scoped and by what.
func TestRunsShowScopeFilter(t *testing.T) {
	f := newCloudFixture(t)
	const id = "20261208-120500-e3f3"
	seedRun(t, f, id, "", "someone@example.com", true)
	rec := prRecord(id, "", 0, 1.5)
	rec.Status, rec.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
	rec.Verify = []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: true,
		Tests: 3, ScopeFilter: "-run ^TestDoctor on ./internal/cli"}}
	writeRecord(t, f, id, rec)

	out, _, err := execute(t, "runs", "show", id)
	if err != nil {
		t.Fatalf("runs show: %v", err)
	}
	if !strings.Contains(out, "scoped: -run ^TestDoctor on ./internal/cli") {
		t.Errorf("the human screen lacks the scope filter:\n%s", out)
	}

	js, _, err := execute(t, "runs", "show", "--json", id)
	if err != nil {
		t.Fatalf("runs show --json: %v", err)
	}
	validateRunsShowDoc(t, js)
	var doc struct {
		Verify []verify.Record `json:"verify"`
	}
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Verify) != 1 || doc.Verify[0].ScopeFilter != "-run ^TestDoctor on ./internal/cli" {
		t.Fatalf("verify rows = %+v, want the scope filter", doc.Verify)
	}

	// The filter is the record's text and the record is a file the run's agent
	// can rewrite, so the CLI's own environment secrets are redacted from it
	// like the other strings the screen prints.
	const secret = "cli-env-secret-value"
	t.Setenv("ANTHROPIC_API_KEY", secret)
	rec.Verify[0].ScopeFilter = "-run ^TestDoctor" + secret + " on ./internal/cli"
	writeRecord(t, f, id, rec)
	out, _, err = execute(t, "runs", "show", id)
	if err != nil || strings.Contains(out, secret) {
		t.Fatalf("runs show prints the CLI's secret (%v):\n%s", err, out)
	}
	js, _, err = execute(t, "runs", "show", "--json", id)
	if err != nil || strings.Contains(js, secret) {
		t.Fatalf("runs show --json prints the CLI's secret (%v):\n%s", err, js)
	}
	if err := json.Unmarshal([]byte(js), &doc); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(doc.Verify[0].ScopeFilter, "[REDACTED]") {
		t.Fatalf("verify rows = %+v, want the filter redacted", doc.Verify)
	}
}

// inheritedRecord is a finished follow-up that made no test: an earlier run's
// stands for its head. The flaky name holds a line break and secret.
func inheritedRecord(id, secret string) *runstore.Record {
	rec := prRecord(id, "", 0, 1.5)
	rec.Status, rec.Outcome, rec.HeadSHA = runstore.StatusSucceeded, runstore.OutcomeReady, strings.Repeat("ab", 20)
	rec.InheritedVerify = &runstore.InheritedVerify{RunID: "20261225-120000-ef01", N: 3, HeadSHA: rec.HeadSHA, Tests: 12,
		Flaky: []string{"pkg.beta\n" + secret}}
	return rec
}

// wantInheritedJSON checks the document args print carries inheritedRecord's
// inherited test, with secret redacted.
func wantInheritedJSON(t *testing.T, secret string, args ...string) {
	t.Helper()
	js, _, err := execute(t, args...)
	var doc struct {
		InheritedVerify *runstore.InheritedVerify `json:"inherited_verify"`
	}
	if err != nil || json.Unmarshal([]byte(js), &doc) != nil || strings.Contains(js, secret) {
		t.Fatalf("%v: %v:\n%s", args, err, js)
	}
	iv := doc.InheritedVerify
	if iv == nil || iv.RunID != "20261225-120000-ef01" || iv.N != 3 || iv.Tests != 12 || !slices.Equal(iv.Flaky, []string{"pkg.beta\n[REDACTED]"}) {
		t.Fatalf("inherited_verify = %+v", iv)
	}
}

// TestRunsShowNamesTheInheritedRun: TestDiagnoseNamesTheInheritedRun, for this
// command, which lists every test of the run's own.
func TestRunsShowNamesTheInheritedRun(t *testing.T) {
	f := newCloudFixture(t)
	const id, secret = "20261226-120500-e3f5", "cli-env-secret-value"
	t.Setenv("ANTHROPIC_API_KEY", secret)
	seedRun(t, f, id, "", "someone@example.com", true)
	rec := inheritedRecord(id, secret)
	writeRecord(t, f, id, rec)

	out, _, err := execute(t, "runs", "show", id)
	if err != nil || !strings.Contains(out, "\nInherited tests\n  passed on abababa (from run ef01, verify #3), 12 tests\n  flaky:  pkg.beta?[REDACTED]\n") {
		t.Fatalf("runs show does not name the inherited run (%v):\n%s", err, out)
	}
	wantInheritedJSON(t, secret, "runs", "show", "--json", id)

	rec.Verify = []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: rec.HeadSHA, CleanTree: true, Passed: true, Tests: 7}}
	writeRecord(t, f, id, rec)
	out, _, err = execute(t, "runs", "show", id)
	if err != nil || !strings.Contains(out, "7 tests") || strings.Contains(out, "from run") {
		t.Fatalf("runs show does not show the run's own test (%v):\n%s", err, out)
	}
	wantInheritedJSON(t, secret, "runs", "show", "--json", id)

	// A selection is named as one, and its files are redacted like the rest.
	rec.InheritedVerify.Selected, rec.InheritedVerify.Total = 3, 900
	rec.Verify[0].HeadSHA = strings.Repeat("cd", 20)
	rec.Verify[0].TestSelection = &verify.RecordSelection{Selected: 1, Total: 900, Files: []string{secret + "_test.go"}}
	writeRecord(t, f, id, rec)
	out, _, err = execute(t, "runs", "show", id)
	if err != nil || !strings.Contains(out, "(from run ef01, verify #3), 12 tests, 3 of 900 selected\n") {
		t.Fatalf("runs show does not name the selection (%v):\n%s", err, out)
	}
	js, _, err := execute(t, "runs", "show", "--json", id)
	if err != nil || strings.Contains(js, secret) || !strings.Contains(js, `"[REDACTED]_test.go"`) {
		t.Fatalf("the selection's files are not redacted (%v):\n%s", err, js)
	}
	validateRunsShowDoc(t, js)
}

// validateRunsShowDoc validates one `runs show --json` document against
// schemas/runs-show.schema.json, the contract the console, the coordinator and
// an orchestrator read it by (D1056).
func validateRunsShowDoc(t *testing.T, out string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", "runs-show.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	id, _ := doc.(map[string]any)["$id"].(string)
	if id == "" {
		t.Fatal("schemas/runs-show.schema.json has no $id")
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(id, doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile(id)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(out))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("the document does not match schemas/runs-show.schema.json: %v\n%s", err, out)
	}
}

// showLive is a run of the new tests' own, so a launched (or lost) execution is
// read for it without touching the chain's three runs (showRoot, showMid,
// showTip).
const showLive = "20261101-180000-d4d4"

// showStatus is the three members the human line and the document carry (D3648).
type showStatus struct {
	Status  string `json:"status"`
	Outcome string `json:"outcome"`
	PR      int    `json:"pr"`
}

// TestRunsShowPrintsStatusOutcomeAndPR: the answer says what became of the run
// — the status `runs ls` judges it by, the outcome its record states once it has
// ended, and the pull request it is on — in the document and on the one line a
// person reads (D3648). The status comes through runview.Join over the run's
// objects and the backend's own execution, so a run whose execution ended
// without a final record reads `infra_error` here exactly as it does in the
// listing.
func TestRunsShowPrintsStatusOutcomeAndPR(t *testing.T) {
	// A run still going: no record yet, and an execution the backend reports
	// running. The status is the listing's own `running` rather than a reading
	// of the absent record, and the outcome is absent — a run that has not
	// ended has no ending to report.
	t.Run("running", func(t *testing.T) {
		f := newLaunchBudget(t, "enforce").cloudFixture
		exec := seedRun(t, f, showLive, "b1", "someone@example.com", true)
		f.run.SetState(exec, backend.StateRunning)

		js, errOut, err := execute(t, "runs", "show", "--json", showLive)
		if err != nil {
			t.Fatalf("runs show --json %s: %v (%s)", showLive, err, errOut)
		}
		var got showStatus
		if err := json.Unmarshal([]byte(js), &got); err != nil {
			t.Fatalf("%v\n%s", err, js)
		}
		if got.Status != string(runstore.StatusRunning) {
			t.Errorf("status = %q, want %q for a run whose execution is running", got.Status, runstore.StatusRunning)
		}
		if got.Outcome != "" {
			t.Errorf("outcome = %q, want none while the run is going", got.Outcome)
		}
		if got.PR != 0 {
			t.Errorf("pr = %d, want none for a run on no pull request", got.PR)
		}
		if strings.Contains(js, `"outcome"`) || strings.Contains(js, `"pr"`) {
			t.Errorf("a running run's document carries an outcome or a pull request:\n%s", js)
		}

		out, errOut, err := execute(t, "runs", "show", showLive)
		if err != nil {
			t.Fatalf("runs show %s: %v (%s)", showLive, err, errOut)
		}
		if !strings.Contains(out, "Status:   running\n") {
			t.Errorf("the human line does not read the run's status:\n%s", out)
		}
	})

	// A halted run: the record settled it, so its status and its outcome are
	// both there, and a run whose task names no pull request adds no number.
	t.Run("halted", func(t *testing.T) {
		f := newLaunchBudget(t, "enforce").cloudFixture
		seedSpec(t, f, firstRunSpec(showLive), false)
		rec := prRecord(showLive, "", 0, 1.5)
		rec.Status, rec.Outcome, rec.Halt = runstore.StatusHalted, runstore.OutcomeNone, &showHalt
		rec.PR = nil
		writeRecord(t, f, showLive, rec)

		js, errOut, err := execute(t, "runs", "show", "--json", showLive)
		if err != nil {
			t.Fatalf("runs show --json: %v (%s)", err, errOut)
		}
		var got showStatus
		if err := json.Unmarshal([]byte(js), &got); err != nil {
			t.Fatalf("%v\n%s", err, js)
		}
		if got.Status != string(runstore.StatusHalted) || got.Outcome != string(runstore.OutcomeNone) {
			t.Errorf("status = %q, outcome = %q, want halted and none", got.Status, got.Outcome)
		}
		if got.PR != 0 {
			t.Errorf("pr = %d, want none for a halted run on no pull request", got.PR)
		}

		out, errOut, err := execute(t, "runs", "show", showLive)
		if err != nil {
			t.Fatalf("runs show: %v (%s)", err, errOut)
		}
		if !strings.Contains(out, "Status:   halted (outcome: none)\n") {
			t.Errorf("the human line = %q, want the halted run's status and outcome", out)
		}
	})

	// A run that ended ready on a pull request: the outcome and the number are
	// printed beside the status, in the document and on the line.
	t.Run("ready", func(t *testing.T) {
		f := showRig(t)
		rec := showRecord(t, f, showTip)
		rec.Status, rec.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
		rec.PR = &runstore.PRRef{Number: 12, URL: "https://github.com/acme/app/pull/12"}
		writeRecord(t, f, showTip, rec)

		js, errOut, err := execute(t, "runs", "show", "--json", showTip)
		if err != nil {
			t.Fatalf("runs show --json: %v (%s)", err, errOut)
		}
		var got showStatus
		if err := json.Unmarshal([]byte(js), &got); err != nil {
			t.Fatalf("%v\n%s", err, js)
		}
		if got.Status != string(runstore.StatusSucceeded) || got.Outcome != string(runstore.OutcomeReady) || got.PR != 12 {
			t.Errorf("status = %q, outcome = %q, pr = %d, want succeeded, ready and 12", got.Status, got.Outcome, got.PR)
		}

		out, errOut, err := execute(t, "runs", "show", showTip)
		if err != nil {
			t.Fatalf("runs show: %v (%s)", err, errOut)
		}
		if !strings.Contains(out, "Status:   succeeded (outcome: ready, PR #12)\n") {
			t.Errorf("the human line = %q, want the ready run's status, outcome and pull request", out)
		}
	})

	// An execution that ended with no final record: the backend's own answer is
	// the only one there is, so the status is `infra_error` — the same reading
	// `runs ls` gives — and the outcome is absent (nothing settled the run).
	t.Run("an execution ended with no record", func(t *testing.T) {
		f := newLaunchBudget(t, "enforce").cloudFixture
		exec := seedRun(t, f, showLive, "b1", "someone@example.com", true)
		f.run.SetState(exec, backend.StateSucceeded)

		js, errOut, err := execute(t, "runs", "show", "--json", showLive)
		if err != nil {
			t.Fatalf("runs show --json %s: %v (%s)", showLive, err, errOut)
		}
		var got showStatus
		if err := json.Unmarshal([]byte(js), &got); err != nil {
			t.Fatalf("%v\n%s", err, js)
		}
		if got.Status != string(runstore.StatusInfraError) {
			t.Errorf("status = %q, want %q for an execution that ended with no record", got.Status, runstore.StatusInfraError)
		}
		if got.Outcome != "" {
			t.Errorf("outcome = %q, want none for a run no record settled", got.Outcome)
		}
	})
}

// TestRunsShowMatchesTheScriptFixture: scripts/testdata/runs-show-ready.json is
// the document the script fakes print for a ready run (CK1, CN1 read it), so it
// has to carry the members the real command prints, with the types a parser
// reads — a fixture that drifted from the real document would let a script's
// case pass against a shape no run produces. Only the shape is compared, never
// a value: the fixture states a run of its own. The fixture is validated against
// the schema too, since it is a document the schema describes.
func TestRunsShowMatchesTheScriptFixture(t *testing.T) {
	f := showRig(t)
	rec := showRecord(t, f, showTip)
	rec.Status, rec.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
	rec.PR = &runstore.PRRef{Number: 12, URL: "https://github.com/acme/app/pull/12"}
	writeRecord(t, f, showTip, rec)

	out, errOut, err := execute(t, "runs", "show", "--json", showTip)
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, errOut)
	}
	validateRunsShowDoc(t, out)

	raw, err := os.ReadFile(filepath.Join("..", "..", "scripts", "testdata", "runs-show-ready.json"))
	if err != nil {
		t.Fatal(err)
	}
	validateRunsShowDoc(t, string(raw))

	var fixture, real any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("scripts/testdata/runs-show-ready.json: %v", err)
	}
	if err := json.Unmarshal([]byte(out), &real); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	sameJSONShape(t, "runs show --json", fixture, real)
}

// sameJSONShape checks that got carries the same members, and the same JSON
// kinds, as want: every object's keys both ways, and each array by the shape of
// its first row — an empty array has no shape of its own. Values are never
// compared, so a fixture may state a run of its own; what it may not do is drift
// from the document's members or retype one.
func sameJSONShape(t *testing.T, path string, want, got any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			t.Errorf("%s: %s in the document, want an object", path, jsonKind(got))
			return
		}
		for k, wv := range w {
			gv, ok := g[k]
			if !ok {
				t.Errorf("%s.%s: the document does not carry the fixture's member", path, k)
				continue
			}
			sameJSONShape(t, path+"."+k, wv, gv)
		}
		for k := range g {
			if _, ok := w[k]; !ok {
				t.Errorf("%s.%s: the fixture does not carry the document's member", path, k)
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok {
			t.Errorf("%s: %s in the document, want an array", path, jsonKind(got))
			return
		}
		ws, gs := w, g
		if len(ws) == 0 {
			ws = gs
		}
		if len(gs) == 0 {
			gs = ws
		}
		if len(ws) > 0 {
			sameJSONShape(t, path+"[0]", ws[0], gs[0])
		}
	default:
		if jsonKind(want) != jsonKind(got) {
			t.Errorf("%s: %s in the document, %s in the fixture", path, jsonKind(got), jsonKind(want))
		}
	}
}

// jsonKind names a decoded JSON value's kind, as a person reads it: the type a
// script's parser branches on.
func jsonKind(v any) string {
	switch v.(type) {
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	case string:
		return "a string"
	case float64:
		return "a number"
	case bool:
		return "a boolean"
	case nil:
		return "null"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// TestRunsShowDoesNotFollowTheExecutionBeforeTheRoleCheck: the run's status is
// the backend's own answer about its execution (runview.Join), so following the
// execution is a read of the backend, and runs_show.go keeps it after the role
// check — a caller refused the run must not have reached the backend for it.
//
// The check is by the warning a follow leaves, not by a row: checkExecution
// refuses to follow an execution that reports another run's FUGARO_RUN, and
// says so on stderr. The out-of-scope fixture's execution is exactly that
// shape, so a command that followed it before the role check would print the
// line here; the refusal returns first and leaves stderr free of it
// (TestAccessRunsShowIsReadInScope pins the refusal itself).
func TestRunsShowDoesNotFollowTheExecutionBeforeTheRoleCheck(t *testing.T) {
	noAgentSession(t)
	const id = "20261112-120005-abd5"

	f := newLaunchBudget(t, "off")
	accessRunNode(t, f, userStored(t, accessViewer, accesslib.RoleViewer, accessRepoB))
	accessRunAs(t, accessViewer)
	// An execution whose FUGARO_RUN names another run — the one thing
	// checkExecution refuses to follow.
	exec := f.run.StartWithEnv(testutil.JobNamed(appSlug, "web"), map[string]string{"FUGARO_RUN": appSlug + "/20261112-120006-abd6"})
	seedSharedRun(t, f.cloudFixture, appSlug, "acme/app", id, exec)

	_, errOut, err := execute(t, "runs", "show", id)
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("runs show out of scope: err = %v (exit %d), stderr %q", err, ExitCode(err), errOut)
	}
	if strings.Contains(errOut, "not following its execution") {
		t.Errorf("the refused read followed the run's execution anyway: stderr %q", errOut)
	}
}

func TestRunsShowStageEfforts(t *testing.T) {
	f := showRig(t)
	rec := showRecord(t, f, showTip)
	rec.StageEfforts = map[string]string{"implement": "high", "review": "low"}
	writeRecord(t, f, showTip, rec)
	out, errOut, err := execute(t, "runs", "show", "--json", showTip)
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, errOut)
	}
	validateRunsShowDoc(t, out)
	var doc struct {
		StageEfforts map[string]string `json:"stage_efforts"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.StageEfforts["implement"] != "high" || doc.StageEfforts["review"] != "low" {
		t.Errorf("stage_efforts = %v", doc.StageEfforts)
	}
}

func TestRunsShowStageMaxOutput(t *testing.T) {
	f := showRig(t)
	rec := showRecord(t, f, showTip)
	rec.StageMaxOutput = map[string]int64{"implement": 50000, "review": 8192}
	writeRecord(t, f, showTip, rec)
	out, errOut, err := execute(t, "runs", "show", "--json", showTip)
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, errOut)
	}
	validateRunsShowDoc(t, out)
	var doc struct {
		StageMaxOutput map[string]int64 `json:"stage_max_output"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.StageMaxOutput["implement"] != 50000 || doc.StageMaxOutput["review"] != 8192 {
		t.Errorf("stage_max_output = %v", doc.StageMaxOutput)
	}
}
