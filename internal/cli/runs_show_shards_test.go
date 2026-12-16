package cli

//fugaro:labels runs,diagnose

import (
	"context"
	"strings"
	"testing"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// TestRunsShowShards: a sharded verify's shards reach `runs show`, each named
// with why it ran, the skipped ones and the launch's variables (R10), and the
// record's own text is escaped the way every other string of the screen is.
func TestRunsShowShards(t *testing.T) {
	f := newCloudFixture(t)
	const id = "20261213-130000-a1b2"
	seedRun(t, f, id, "", "someone@example.com", true)
	rec := prRecord(id, "", 0, 1.5)
	rec.Status, rec.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
	rec.Verify = []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: true,
		Tests: 3,
		Shards: []verify.ShardResult{
			{Name: "cli", Ran: true, Why: "changed", Passed: true},
			{Name: "sync", Ran: false},
		},
		ShardEnv: []string{"RUN_E2E=1"}}}
	writeRecord(t, f, id, rec)

	out, _, err := execute(t, "runs", "show", id)
	if err != nil {
		t.Fatalf("runs show: %v", err)
	}
	for _, want := range []string{"shards: cli ran (changed), sync skipped", "shard env: RUN_E2E=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("runs show lacks %q:\n%s", want, out)
		}
	}

	// A shard name is the record's own text, and the record is a file the run's
	// agent can rewrite: a newline in it must not split the screen's line.
	rec.Verify[0].Shards[0].Name = "cli\npwn"
	writeRecord(t, f, id, rec)
	out, _, err = execute(t, "runs", "show", id)
	if err != nil || strings.Contains(out, "cli\npwn") {
		t.Fatalf("runs show printed a hostile shard name (%v):\n%s", err, out)
	}
	if !strings.Contains(out, "shards: cli?pwn ran (changed)") {
		t.Errorf("runs show did not escape the shard name:\n%s", out)
	}
}

// TestRunsShowNoShardsUnchanged: a verify record without shards prints exactly
// as it always has, with no shard line under it.
func TestRunsShowNoShardsUnchanged(t *testing.T) {
	f := newCloudFixture(t)
	const id = "20261213-130500-a1b3"
	seedRun(t, f, id, "", "someone@example.com", true)
	rec := prRecord(id, "", 0, 1.5)
	rec.Status, rec.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
	rec.Verify = []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: true, Tests: 3}}
	writeRecord(t, f, id, rec)

	out, _, err := execute(t, "runs", "show", id)
	if err != nil {
		t.Fatalf("runs show: %v", err)
	}
	if strings.Contains(out, "shards:") || strings.Contains(out, "shard env:") {
		t.Errorf("a record without shards rendered a shard line:\n%s", out)
	}
	if !strings.Contains(out, "fugaro verify test #1: passed") {
		t.Errorf("runs show lost the verify summary:\n%s", out)
	}
}

// TestDiagnoseShards: `diagnose` names the latest test record's shards under
// its Tests block, each with why, the skipped ones and the launch's variables
// (R10).
func TestDiagnoseShards(t *testing.T) {
	f := newCloudFixture(t)
	const id = "20261213-131000-a1b4"
	seedRun(t, f, id, "", "someone@example.com", true)
	ctx := context.Background()
	b, _ := blob.OpenBucket(ctx, f.bucket)
	defer b.Close()
	rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Outcome: runstore.OutcomeReady, HeadSHA: "abc1234",
		Verify: []verify.Record{{N: 1, Kind: verify.KindTest, HeadSHA: "abc1234", CleanTree: true, Passed: true, Tests: 3,
			Shards: []verify.ShardResult{
				{Name: "cli", Ran: true, Why: "changed", Passed: true},
				{Name: "sync", Ran: false},
			},
			ShardEnv: []string{"RUN_E2E=1"}}}}
	if err := runstore.Open(b, appSlug, id).WriteRecord(ctx, rec); err != nil {
		t.Fatal(err)
	}

	human, _, err := execute(t, "diagnose", id)
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	for _, want := range []string{"shards: cli ran (changed), sync skipped", "shard env: RUN_E2E=1"} {
		if !strings.Contains(human, want) {
			t.Errorf("diagnose lacks %q:\n%s", want, human)
		}
	}
}

// TestRunsShowBuildShards: a build record's shards print as a test's do.
func TestRunsShowBuildShards(t *testing.T) {
	f := newCloudFixture(t)
	const id = "20261216-100000-a1b4"
	seedRun(t, f, id, "", "someone@example.com", true)
	rec := prRecord(id, "", 0, 1.5)
	rec.Status, rec.Outcome = runstore.StatusSucceeded, runstore.OutcomeReady
	rec.Verify = []verify.Record{{N: 1, Kind: verify.KindBuild, HeadSHA: "abc1234", CleanTree: true, Passed: true,
		Shards: []verify.ShardResult{
			{Name: "web", Ran: true, Why: "changed", Passed: true},
			{Name: "api", Ran: false},
		}}}
	writeRecord(t, f, id, rec)

	out, _, err := execute(t, "runs", "show", id)
	if err != nil {
		t.Fatalf("runs show: %v", err)
	}
	if want := "shards: web ran (changed), api skipped"; !strings.Contains(out, want) {
		t.Errorf("runs show lacks %q:\n%s", want, out)
	}
}
