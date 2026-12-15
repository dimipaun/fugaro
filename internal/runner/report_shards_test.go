package runner

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// TestReportShardLines: a sharded verify's shards reach the run's report, each
// named with why it ran, the skipped ones and the launch's variables, and "no
// shard selected" when a verify ran none (R10, spec §5). A record with no
// shards adds no line at all: it renders as it always has.
func TestReportShardLines(t *testing.T) {
	rec := &runstore.Record{
		RunID: "20261213-120000-abcd", Outcome: runstore.OutcomeDraft, Reason: "x",
		HeadSHA: "abcdef1234567",
		Verify: []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true, Tests: 3,
			Shards: []verify.ShardResult{
				{Name: "cli", Ran: true, Why: "changed", Passed: true},
				{Name: "sync", Ran: false},
				{Name: "unit", Ran: true, Why: "always", Passed: true},
			},
			ShardEnv: []string{"RUN_E2E=1"}}},
	}
	got := Report(rec, "loc/", nil)
	for _, want := range []string{
		"**Shards** on `abcdef1`: cli ran (changed), sync skipped, unit ran (always)",
		"**Shard env:** RUN\\_E2E=1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}

	// A verify that selected nothing says so.
	rec.Verify = []verify.Record{{N: 2, Kind: verify.KindTest, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true,
		Shards: []verify.ShardResult{{Name: "cli", Ran: false}}}}
	if got := Report(rec, "loc/", nil); !strings.Contains(got, "**Shards** on `abcdef1`: no shard selected") {
		t.Errorf("report lacks the no-shard-selected line:\n%s", got)
	}

	// A record with no shards renders exactly as it always has.
	rec.Verify = []verify.Record{{N: 3, Kind: verify.KindTest, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true, Tests: 3}}
	if got := Report(rec, "loc/", nil); strings.Contains(got, "**Shards") || strings.Contains(got, "**Shard env:**") {
		t.Errorf("a record without shards rendered a shard line:\n%s", got)
	}
}

// TestReportShardHostileText: a shard name and a launch variable are the
// record's own bytes, and the record is a file the run's own agent can rewrite
// (F24, R8b), so the report renders them through inlineText: a newline cannot
// end the line the report wrote and a mention cannot notify anyone.
func TestReportShardHostileText(t *testing.T) {
	const hostile = "cli\n**pwn** @everyone"
	rec := &runstore.Record{
		RunID: "20261213-120500-abcd", Outcome: runstore.OutcomeDraft, Reason: "x",
		HeadSHA: "abcdef1234567",
		Verify: []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true,
			Shards:   []verify.ShardResult{{Name: hostile, Ran: true, Why: "changed", Passed: true}},
			ShardEnv: []string{"RUN_E2E=1"}}},
	}
	got := Report(rec, "loc/", nil)
	if strings.Contains(got, hostile) || strings.Contains(got, "**pwn**") || strings.Contains(got, "@everyone") {
		t.Errorf("the shard name reached the report unescaped:\n%s", got)
	}
	if !strings.Contains(got, "cli") {
		t.Errorf("the shard name is missing from the report:\n%s", got)
	}
	// The name stays on the line the report wrote.
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "**Shards**") && !strings.Contains(line, "cli") {
			t.Errorf("the shard line does not carry the name:\n%s", got)
		}
	}
}

// TestStatusSectionShards: the pull request's status section names the latest
// test record's shards, each with why, the skipped ones and the launch's
// variables (R10), and renders a record with no shards as it always has.
func TestStatusSectionShards(t *testing.T) {
	records := []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abcdef1234", CleanTree: true, Passed: true, Tests: 3,
		Shards: []verify.ShardResult{
			{Name: "cli", Ran: true, Why: "changed", Passed: true},
			{Name: "sync", Ran: false},
		},
		ShardEnv: []string{"RUN_E2E=1"}}}
	got := verifyPart(records)
	for _, want := range []string{
		"tests passed on `abcdef1`",
		"shards: cli ran (changed), sync skipped",
		"shard env: RUN\\_E2E=1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("verifyPart lacks %q: %q", want, got)
		}
	}

	plain := []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abcdef1234", CleanTree: true, Passed: true, Tests: 3}}
	if got := verifyPart(plain); got != "tests passed on `abcdef1`" {
		t.Errorf("verifyPart of a record without shards = %q, want it unchanged", got)
	}
}

// TestTestsLineCountsRunnerRecordsOnly: the report's "Tests:" line and the
// branch's "verified" mark count only the records the runner itself marked
// (Runner, R8), never one the run's own agent wrote to the state directory
// (F26). A list carrying no mark at all is the agent's own records — a run
// whose runner made no verify (budget exhausted, D3980) — and counts nothing.
func TestTestsLineCountsRunnerRecordsOnly(t *testing.T) {
	// The agent's record is the newest, so a reader that took the latest record
	// (latestVerifiedTest) would say the run passed: only the F26 filter reaches
	// the runner's own, older record.
	rec := &runstore.Record{HeadSHA: "abc1234", Verify: []verify.Record{
		{N: 1, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: false, Tests: 2, Failures: 1, Runner: true},
		{N: 2, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: true, Tests: 9},
	}}
	got := testsLine(rec)
	if !strings.Contains(got, "failed") || !strings.Contains(got, "2 tests, 1 failure") {
		t.Errorf("testsLine = %q, want the runner's record, not the agent's", got)
	}
	if pushedVerified(rec.Verify, "abc1234", "") {
		t.Errorf("pushedVerified trusted an agent-written record")
	}

	// An unmarked record is the agent's: it is never counted, even when it is
	// the only one — the forged record a budget-exhausted run leaves.
	rec.Verify = []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: true, Tests: 9}}
	if got := testsLine(rec); !strings.Contains(got, "no recorded test run") {
		t.Errorf("testsLine of an unmarked run = %q, want no recorded test run", got)
	}
	if pushedVerified(rec.Verify, "abc1234", "") {
		t.Errorf("pushedVerified trusted an unmarked record")
	}

	// The runner's own passing record still marks the branch verified.
	runnerPassed := []verify.Record{{N: 3, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: true, Tests: 3, Runner: true}}
	if !pushedVerified(runnerPassed, "abc1234", "") {
		t.Errorf("pushedVerified ignored the runner's passing record")
	}
}
