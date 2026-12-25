package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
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

// TestStatusSectionsNameBuild: both sections carry the build line.
func TestStatusSectionsNameBuild(t *testing.T) {
	r := buildStatusRun("", buildRec("abcdef1234567890abcdef1234567890abcdef12", true, true))
	r.d.StateDir, r.d.Now, r.cfg, r.spec = t.TempDir(), time.Now, &config.Config{}, &task.Spec{Repo: "acme/app"}
	if got := r.runningSection("implement", false); !strings.Contains(got, "build passed on `abcdef1`") {
		t.Errorf("running section lacks the build line:\n%s", got)
	}
	if got := r.finalSection(false, "x", nil); !strings.Contains(got, "build passed on `abcdef1`") {
		t.Errorf("final section lacks the build line:\n%s", got)
	}
}

func TestStatusBuildLineNoHead(t *testing.T) {
	if got := buildStatusRun("", buildRec("", false, true)).buildPart(); got != "build failed" {
		t.Errorf("buildPart = %q", got)
	}
}

// TestStatusBuildPartRace: a verify noted while the checkpoint goroutine
// builds the status section is a data race without verifiesMu (run with -race).
func TestStatusBuildPartRace(t *testing.T) {
	r := buildStatusRun("")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			r.noteRunnerVerify(buildRec("abcdef1234567890abcdef1234567890abcdef12", true, true), false)
		}
	}()
	for i := 0; i < 200; i++ {
		_ = r.buildPart()
	}
	<-done
}

// The section names flaky tests while the run goes on, and escapes the names:
// a secret in one is redacted first, or no later redaction matches it.
func TestRunningSectionRedactsAFlakyTestsName(t *testing.T) {
	const secret = "flaky_secret_value_1234"
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "verify"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := `{"n":1,"kind":"test","passed":true,"clean_tree":true,"head_sha":"abcdef1","flaky":["test_login[` + secret + `]"]}`
	if err := os.WriteFile(filepath.Join(state, "verify", "1.json"), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	r := buildStatusRun("")
	r.d.StateDir, r.d.Now, r.cfg, r.spec = state, time.Now, &config.Config{}, &task.Spec{Repo: "acme/app"}
	r.addSecret(secret)
	got := r.runningSection("implement", false)
	if strings.Contains(strings.ReplaceAll(got, "\\", ""), secret) || !strings.Contains(got, "test\\_loginREDACTED") {
		t.Errorf("want the flaky test named with its secret redacted:\n%s", got)
	}
}

// A file the agent writes in the state directory can claim the runner made it:
// while the run goes on, as at its end, that claim verifies nothing.
func TestRunningSectionIgnoresAForgedRunnerMark(t *testing.T) {
	const sha = "abcdef1234567890abcdef1234567890abcdef12"
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "verify"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := verify.Record{N: 1, Kind: verify.KindTest, HeadSHA: sha, CleanTree: true, Passed: true, Runner: true}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "verify", "1.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	r := buildStatusRun(sha)
	r.d.StateDir, r.d.Now, r.cfg, r.spec = state, time.Now, &config.Config{}, &task.Spec{Repo: "acme/app"}
	if got := r.runningSection("implement", false); !strings.Contains(got, "work in progress, not verified") || strings.Contains(got, ": verified") {
		t.Errorf("a forged mark verified the branch:\n%s", got)
	}
	r.runnerVerifies = []verify.Record{rec}
	if got := r.runningSection("implement", false); strings.Contains(got, "not verified") || !strings.Contains(got, ": verified") {
		t.Errorf("the runner's own record did not verify the branch:\n%s", got)
	}
}

func TestRedactRecordsLeavesItsInputAlone(t *testing.T) {
	const secret = "shard_secret_value_1234"
	r := buildStatusRun("", buildRec("abcdef1", true, true, verify.ShardResult{Name: secret, Why: secret, Failed: []string{secret}}))
	r.addSecret(secret)
	got := r.redactRecords(r.runnerVerifies)[0].Shards[0]
	if strings.Contains(got.Name+got.Why+got.Failed[0], secret) {
		t.Errorf("the shard kept a secret: %+v", got)
	}
	if in := r.runnerVerifies[0].Shards[0]; in.Name != secret || in.Why != secret || in.Failed[0] != secret {
		t.Errorf("the runner's own record was rewritten: %+v", in)
	}
}

func TestStatusBuildLineRedactsAShardsName(t *testing.T) {
	const secret = "shard_secret_value_1234"
	r := buildStatusRun("", buildRec("abcdef1", true, true, verify.ShardResult{Name: secret, Ran: true, Why: "changed", Passed: true}))
	r.addSecret(secret)
	if got := r.buildPart(); strings.Contains(strings.ReplaceAll(got, "\\", ""), secret) || !strings.Contains(got, "REDACTED") {
		t.Errorf("want the shard's name redacted: %q", got)
	}
}
