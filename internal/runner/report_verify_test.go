package runner

import (
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// verifyRec is the fixture the verify table is read back from: a build, a
// failing test run and a passing one with counts, in the order they ran.
func verifyRec() *runstore.Record {
	const sha = "abc1234def5678901234567890123456789012ab"
	return &runstore.Record{
		RunID:   "20261117-120000-abcd",
		HeadSHA: sha,
		Outcome: runstore.OutcomeReady,
		Stages: []runstore.StageTiming{
			{Name: "implement", DurationS: 120},
			{Name: "fix", DurationS: 200},
		},
		Verify: []verify.Record{
			{Kind: verify.KindBuild, HeadSHA: sha, ExitCode: 0, Passed: true, DurationS: 30},
			{Kind: verify.KindTest, HeadSHA: sha, ExitCode: 1, Passed: false, Tests: 12, Failures: 2, DurationS: 95},
			{Kind: verify.KindTest, HeadSHA: sha, ExitCode: 0, Passed: true, Tests: 12, DurationS: 40},
		},
	}
}

// TestReportListsEachVerifyRun: the report's second table carries one row per
// `fugaro verify` invocation, in the order the run made them, and its footer
// says what they add up to beside the run's wall clock. The stage table above
// it folds every verification into the stage that ran it, so this table is the
// only place the report says how long building and testing took (the owner's
// request of 2026-11-17).
func TestReportListsEachVerifyRun(t *testing.T) {
	got := Report(verifyRec(), "runs/acme-app/20261117-120000-abcd/", nil)

	if !strings.Contains(got, "| Verify | Head | Result | Tests | Duration |\n|---|---|---|---|---|\n") {
		t.Fatalf("the report has no verify table:\n%s", got)
	}
	rows := []string{
		"| build | `abc1234` | passed (exit 0) |  | 30s |",
		"| test | `abc1234` | failed (exit 1) | 12 tests | 1m35s |",
		"| test | `abc1234` | passed (exit 0) | 12 tests | 40s |",
	}
	at := strings.Index(got, rows[0])
	if at < 0 {
		t.Fatalf("the report lost the build row:\n%s", got)
	}
	rest := got[at:]
	for _, row := range rows {
		i := strings.Index(rest, row)
		if i < 0 {
			t.Fatalf("the report does not carry the row %q in order:\n%s", row, got)
		}
		rest = rest[i+len(row):]
	}
	// 30+95+40 = 2m45s. The record states no finished_at -- the report is
	// written before the runner stamps one -- so the stages' own 5m20s is the
	// clock it is read against.
	if !strings.Contains(got, "**Verify time:** 2m45s, 52% of the run's 5m20s wall clock") {
		t.Errorf("the footer does not add the verify records up:\n%s", got)
	}
	// The stage table is unchanged by any of this.
	if !strings.Contains(got, "| implement | 2m0s |\n| fix | 3m20s |") {
		t.Errorf("the stage table changed:\n%s", got)
	}
}

// TestTheVerifyTableSaysWhatAReRunRan: a `--rerun-failed` record copies the
// earlier record's tests count, which stands for the selection it completes, so
// its row would read as the whole suite a three-second re-run never ran. The
// cell says what it re-ran instead — the retried tests of that selection — and
// every row that is not a re-run is unchanged (D3504, F8 of the reconciliation).
func TestTheVerifyTableSaysWhatAReRunRan(t *testing.T) {
	rec := verifyRec()
	rec.Verify = append(rec.Verify, verify.Record{
		Kind: verify.KindTest, HeadSHA: rec.HeadSHA, ExitCode: 0, Passed: true,
		Rerun: true, Scope: verify.ScopeRetry, Tests: 12,
		Retried: []string{"pkg.Suite.beta", "pkg.Suite.gamma"}, DurationS: 3,
	})

	got := Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	if !strings.Contains(got, "| test | `abc1234` | passed (exit 0) | re-ran 2 of 12 | 3s |") {
		t.Errorf("the re-run row does not say what it re-ran:\n%s", got)
	}
	// The rows that are not re-runs keep their count.
	for _, row := range []string{
		"| test | `abc1234` | failed (exit 1) | 12 tests | 1m35s |",
		"| test | `abc1234` | passed (exit 0) | 12 tests | 40s |",
	} {
		if !strings.Contains(got, row) {
			t.Errorf("a row that is not a re-run changed: missing %q\n%s", row, got)
		}
	}
}

// TestTheVerifyTableSaysWhichVerifyWasReused: a run that made no final verify
// ends its table with the verify it reused, and its tests line reads that one.
func TestTheVerifyTableSaysWhichVerifyWasReused(t *testing.T) {
	rec := verifyRec()
	for i := range rec.Verify {
		rec.Verify[i].Runner, rec.Verify[i].N = true, i+1
	}
	rec.FinalVerifyReused = 3

	got := Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	if !strings.Contains(got, "| final | `abc1234` | reused verify 3 | | |") {
		t.Errorf("the table does not say which verify was reused:\n%s", got)
	}
	if !strings.Contains(got, "**Tests:** passed on abc1234") {
		t.Errorf("the tests line does not read the reused verify:\n%s", got)
	}
	rec.FinalVerifyReused = 0
	if strings.Contains(Report(rec, "runs/acme-app/20261117-120000-abcd/", nil), "reused verify") {
		t.Error("a run that reused nothing names a reused verify")
	}
}

// TestReportVerifyShareUsesTheRunsOwnClock: a record that states both ends of
// the run is read against what they span, not against the stages, so a report
// rendered from a finished record gives the share of the run's own wall clock.
func TestReportVerifyShareUsesTheRunsOwnClock(t *testing.T) {
	rec := verifyRec()
	start := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	finish := start.Add(20 * time.Minute)
	rec.StartedAt, rec.FinishedAt = start, &finish

	got := Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	if !strings.Contains(got, "**Verify time:** 2m45s, 14% of the run's 20m0s wall clock") {
		t.Errorf("the footer does not read the run's own clock:\n%s", got)
	}
}

// TestReportOmitsTheVerifyTableWithoutRecords: a run that never called the
// wrapper has nothing to list, and an empty table under the stage table would
// read as a run whose verifications took no time.
func TestReportOmitsTheVerifyTableWithoutRecords(t *testing.T) {
	rec := verifyRec()
	rec.Verify = nil

	got := Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	for _, claim := range []string{"| Verify |", "**Verify time:**"} {
		if strings.Contains(got, claim) {
			t.Errorf("the report carries %q for a run with no verify records:\n%s", claim, got)
		}
	}
}

// TestReportLeavesTheCountEmptyForARecordThatHasNone: only a test run reads
// JUnit reports, and a test run that found none carries the wrapper's warning
// and zero counts. Both cells stay empty rather than say "0 tests", which is
// the reading a suite nobody counted must not be given.
func TestReportLeavesTheCountEmptyForARecordThatHasNone(t *testing.T) {
	rec := verifyRec()
	rec.Verify = []verify.Record{
		{Kind: verify.KindBuild, HeadSHA: rec.HeadSHA, ExitCode: 0, Passed: true, DurationS: 30},
		{
			Kind: verify.KindTest, HeadSHA: rec.HeadSHA, ExitCode: 0, Passed: true, DurationS: 12,
			Warning: "no JUnit reports found under reports/",
		},
	}

	got := Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	if strings.Contains(got, "0 tests") {
		t.Errorf("the report counts a suite the wrapper could not count:\n%s", got)
	}
	for _, row := range []string{
		"| build | `abc1234` | passed (exit 0) |  | 30s |",
		"| test | `abc1234` | passed (exit 0) |  | 12s |",
	} {
		if !strings.Contains(got, row) {
			t.Errorf("the report does not carry the row %q:\n%s", row, got)
		}
	}
}

// TestReportVerifyRowHoldsATextAHandWroteInsideItsCell: a verify record is a
// file in the container the agent works in, so its kind and head are text a
// hand can choose. A pipe or a line break in one must not slide the row's
// columns or open a line of its own in the pull request's body.
func TestReportVerifyRowHoldsATextAHandWroteInsideItsCell(t *testing.T) {
	rec := verifyRec()
	rec.Verify = []verify.Record{{
		Kind: "test | build\n### Fugaro run `ffff`", HeadSHA: "abc|def\nmore",
		ExitCode: 0, Passed: true, Tests: 3, DurationS: 5,
	}}

	got := Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	// inlineText drops the pipes and folds the line breaks into one line of the
	// row; the backtick the kind carries is not a fence the code span opens.
	if !strings.Contains(got, "| test build Fugaro run 'ffff' | `abcdef` | passed (exit 0) | 3 tests | 5s |") {
		t.Errorf("the row does not hold the record's own text inside it:\n%s", got)
	}
}

// TestReportScopeFilterLine: the report says once, under the verify table, that
// a scoped launch's tests were narrowed and by what filter — the fact a reader
// of the pull request otherwise cannot get, since the table's counts do not
// carry a scope. It is said once however many records carry the filter, an
// unscoped run's report does not say it at all, and the filter's own text —
// which a run's agent can rewrite — cannot end the line or smuggle a marker
// into the body.
func TestReportScopeFilterLine(t *testing.T) {
	rec := verifyRec()
	rec.Verify[0].ScopeFilter = "-run ^TestDoctor on ./internal/cli"
	rec.Verify[1].ScopeFilter = "-run ^TestDoctor on ./internal/cli"

	got := Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	if n := strings.Count(strings.ToLower(got), "verify scoped to"); n != 1 {
		t.Fatalf("the report says \"verify scoped to\" %d times, want once:\n%s", n, got)
	}
	if !strings.Contains(got, "`-run ^TestDoctor on ./internal/cli`") {
		t.Errorf("the line does not name the filter:\n%s", got)
	}

	// The filter is the record's own text, and the record is a file the run's
	// own agent can rewrite, so a hostile one must not end the line the report
	// wrote — a newline in it would make what follows read as the report's own
	// — and its markers must not reach the body as markers. The line carries
	// inlineText's rendering, and none of the raw record.
	hostile := "-run ^Test\n\n## Injected heading @everyone `x`"
	rec.Verify[0].ScopeFilter, rec.Verify[1].ScopeFilter = hostile, hostile
	got = Report(rec, "runs/acme-app/20261117-120000-abcd/", nil)
	if want := "**Verify scoped to** `" + inlineText(hostile) + "`\n\n"; !strings.Contains(got, want) {
		t.Errorf("the scope line is not the filter's inline text:\nwant %q\ngot:\n%s", want, got)
	}
	if strings.Contains(got, "@everyone") || strings.Contains(got, "Injected heading\n") {
		t.Errorf("the filter's raw text reached the report:\n%s", got)
	}

	rec.Verify[0].ScopeFilter, rec.Verify[1].ScopeFilter = "", ""
	if strings.Contains(strings.ToLower(Report(rec, "runs/x/", nil)), "verify scoped to") {
		t.Errorf("an unscoped run's report claims a scope:\n%s", Report(rec, "runs/x/", nil))
	}
}
