package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

func buildStatusRun(pushed string, recs ...verify.Record) *run {
	return &run{rec: &runstore.Record{RunID: "20261216-100000-abcd", PushedHead: pushed}, runnerVerifies: recs}
}

func buildRec(sha string, passed, clean bool, shards ...verify.ShardResult) verify.Record {
	return verify.Record{N: 1, Kind: verify.KindBuild, HeadSHA: sha, CleanTree: clean, Passed: passed, Shards: shards}
}

// TestStatusBuildLine: the newest build the runner held is named, with its shards.
func TestStatusBuildLine(t *testing.T) {
	const sha = "abcdef1234567890abcdef1234567890abcdef12"
	r := buildStatusRun(sha,
		buildRec("0000000000000000000000000000000000000000", false, true),
		buildRec(sha, true, true,
			verify.ShardResult{Name: "web", Ran: true, Why: "changed", Passed: true},
			verify.ShardResult{Name: "api", Ran: false}))
	want := "build passed on `abcdef1`; shards: web ran (changed), api skipped"
	if got := r.buildPart(); got != want {
		t.Errorf("buildPart = %q, want %q", got, want)
	}
	r.runnerVerifies[1].Passed = false
	if got := r.buildPart(); !strings.HasPrefix(got, "build failed on `abcdef1`") {
		t.Errorf("buildPart = %q, want failed", got)
	}
}

func TestStatusBuildLineNotClean(t *testing.T) {
	const sha = "abcdef1234567890abcdef1234567890abcdef12"
	r := buildStatusRun(sha, buildRec(sha, true, false))
	if got := r.buildPart(); got != "build passed (tree not clean) on `abcdef1`" {
		t.Errorf("buildPart = %q", got)
	}
}

func TestStatusBuildLineOtherHead(t *testing.T) {
	r := buildStatusRun("1111111222222233333334444444555555566666", buildRec("abcdef1234567890abcdef1234567890abcdef12", true, true))
	if got := r.buildPart(); got != "build passed on `abcdef1` (not the pushed head)" {
		t.Errorf("buildPart = %q", got)
	}
}

func TestStatusNoBuildLine(t *testing.T) {
	test := verify.Record{N: 1, Kind: verify.KindTest, HeadSHA: "abcdef1234", CleanTree: true, Passed: true}
	if got := buildStatusRun("abcdef1234", test).buildPart(); got != "" {
		t.Errorf("buildPart = %q, want none for a test-only run", got)
	}
	if got := buildStatusRun("").buildPart(); got != "" {
		t.Errorf("buildPart = %q, want none with no verify", got)
	}
}

// TestStatusBuildLineIgnoresPlantedRecord: a build record the agent writes to
// the state directory never reaches the status section (R8).
func TestStatusBuildLineIgnoresPlantedRecord(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "verify"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(buildRec("abcdef1234567890abcdef1234567890abcdef12", true, true))
	if err := os.WriteFile(filepath.Join(dir, "verify", "1.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	r := buildStatusRun("")
	r.d.StateDir, r.d.Now = dir, time.Now
	if got := r.buildPart(); got != "" {
		t.Errorf("buildPart = %q, want none: only the runner's own records count", got)
	}
	if got := r.runningSection("implement", false); strings.Contains(got, "build ") {
		t.Errorf("the running section named a planted build:\n%s", got)
	}
}

func TestStatusBuildLineHostileText(t *testing.T) {
	const hostile = "web\n**pwn** @everyone"
	r := buildStatusRun("", buildRec("abcdef1234567890abcdef1234567890abcdef12", true, true,
		verify.ShardResult{Name: hostile, Ran: true, Why: "changed", Passed: true}))
	got := r.buildPart()
	if strings.Contains(got, "\n") || strings.Contains(got, "**pwn**") || strings.Contains(got, "@everyone") {
		t.Errorf("the shard name reached the line unescaped: %q", got)
	}
	if !strings.Contains(got, "web") {
		t.Errorf("the shard name is missing: %q", got)
	}
}

func TestReportBuildShardsLabelled(t *testing.T) {
	rec := &runstore.Record{
		RunID: "20261216-100500-abcd", Outcome: runstore.OutcomeDraft, Reason: "x", HeadSHA: "abcdef1234567",
		Verify: []verify.Record{
			{N: 1, Kind: verify.KindBuild, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true,
				Shards: []verify.ShardResult{{Name: "web", Ran: true, Why: "changed", Passed: true}}},
			{N: 2, Kind: verify.KindTest, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true, Tests: 1,
				Shards: []verify.ShardResult{{Name: "cli", Ran: true, Why: "changed", Passed: true}}},
		},
	}
	got := Report(rec, "loc/", nil)
	for _, want := range []string{"**Build shards** on `abcdef1`: web ran (changed)", "**Shards** on `abcdef1`: cli ran (changed)"} {
		if !strings.Contains(got, want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
}
