package runner_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// shardsCfg is the fixture's configuration at version 2 whose test is two
// shards, each narrowed by a when.changed glob: the shape T4 hands the verify
// engine through the settings bootstrap resolves.
func shardsCfg(t *testing.T, cliGlob, syncGlob string) string {
	t.Helper()
	cfg := gwConfig(t, "")
	cfg = strings.Replace(cfg, "version: 1\n", "version: 2\n", 1)
	cfg = strings.Replace(cfg, "      build: sh build.sh\n", "      build: [sh build.sh]\n", 1)
	cfg = strings.Replace(cfg, "      test: sh test.sh\n",
		"      test:\n        - name: cli\n          run: [sh test.sh]\n          when: {changed: ["+cliGlob+"]}\n"+
			"        - name: sync\n          run: [sh test.sh]\n          when: {changed: ["+syncGlob+"]}\n", 1)
	if !strings.Contains(cfg, "name: sync") {
		t.Fatalf("the fixture's test line did not take the shard shape:\n%s", cfg)
	}
	return cfg
}

// finalTest is the newest test record the run published: the run's own final
// verify, which is the last one it made.
func finalTest(t *testing.T, rec *runstore.Record) verify.Record {
	t.Helper()
	var last *verify.Record
	for i := range rec.Verify {
		if rec.Verify[i].Kind == verify.KindTest {
			last = &rec.Verify[i]
		}
	}
	if last == nil {
		t.Fatalf("the record publishes no test verify: %+v", rec.Verify)
	}
	return *last
}

// TestBootstrapWritesShards: the settings bootstrap writes carry the workflow's
// shards, the base commit it froze and the launch's variables, all before the
// agent starts (R3, R6, F21, F25).
func TestBootstrapWritesShards(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app",
		Task: "Add a feature", ShardEnv: map[string]string{"RUN_E2E": "1"}}
	h := newHarness(t, shardsCfg(t, "feature.txt", "vendor/**"), spec)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	st, err := verify.LoadSettings(h.deps.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Shards) != 2 || st.Shards[0].Name != "cli" || st.Shards[1].Name != "sync" {
		t.Fatalf("settings shards = %+v", st.Shards)
	}
	if !slices.Equal(st.Shards[0].When.Changed, []string{"feature.txt"}) || !slices.Equal(st.Shards[1].When.Changed, []string{"vendor/**"}) {
		t.Fatalf("settings shard globs = %+v", st.Shards)
	}
	if !slices.Equal(st.Shards[0].Run, []string{"sh test.sh"}) {
		t.Fatalf("settings shard run = %v", st.Shards[0].Run)
	}
	if base := testutil.Git(t, h.remote, "rev-parse", "main"); st.BaseSHA != base {
		t.Fatalf("BaseSHA = %q, want main's %q", st.BaseSHA, base)
	}
	if len(st.ShardEnv) != 1 || st.ShardEnv["RUN_E2E"] != "1" {
		t.Fatalf("ShardEnv = %v", st.ShardEnv)
	}
}

// TestBootstrapRefusesSecretShardEnv: a launch variable that names a variable
// the workflow declares for a secret would hand a secret's place to a shard's
// when.env and to every shard's command, so bootstrap refuses the run (F28).
func TestBootstrapRefusesSecretShardEnv(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Workflow: "app",
		Task: "Add a feature", ShardEnv: map[string]string{"FIXTURE_FAILS_FILE": "1"}}
	h := newHarness(t, shardsCfg(t, "feature.txt", "vendor/**"), spec)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err == nil || !strings.Contains(err.Error(), "FIXTURE_FAILS_FILE") {
		t.Fatalf("a secret's variable in shard_env was not refused: %v", err)
	}
	if !strings.Contains(err.Error(), "shard_env") {
		t.Fatalf("the refusal does not name shard_env: %v", err)
	}
	if rec != nil && rec.FailureClass != failure.ConfigInvalid {
		t.Fatalf("class = %q, want %q", rec.FailureClass, failure.ConfigInvalid)
	}
}

// TestForgedGraftStillSelects: the selection is measured from the SHA bootstrap
// froze, so a replace ref the agent plants — a graft that would make the base
// commit parentless and the merge base unresolvable — changes nothing: the
// shard whose glob the change matches still runs, by `changed` (F21, F25).
func TestForgedGraftStillSelects(t *testing.T) {
	h := newHarness(t, shardsCfg(t, "feature.txt", "vendor/**"), nil)
	graft := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo feature > feature.txt && git add -A && git commit -qm 'Add feature'\n"+
			"git replace --graft $(git rev-parse HEAD)")
		verifyTest(t, ctx, req)
		pr := filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "pr.md")
		if err := os.WriteFile(pr, []byte("# Add feature\n\nAdds feature.txt."), 0o644); err != nil {
			t.Fatal(err)
		}
		return agent.Result{CostUSD: 1}, nil
	}
	rec, err := h.run(t, graft, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("a grafted base changed the run: %+v", rec)
	}
	got := finalTest(t, rec)
	if len(got.Shards) != 2 || !got.Shards[0].Ran || got.Shards[0].Why != "changed" || got.Shards[1].Ran {
		t.Fatalf("a grafted base changed the selection: %+v", got.Shards)
	}
}

// TestPickedRecordNeverReady: a record the agent narrowed with `--shard` ran
// only what it named, so it is never the final commit's verified test (F5).
func TestPickedRecordNeverReady(t *testing.T) {
	sha := strings.Repeat("a", 40)
	recs := []verify.Record{{
		N: 1, Kind: verify.KindTest, Scope: verify.ScopeRun, HeadSHA: sha,
		CleanTree: true, Passed: true, Picked: true,
	}}
	dec := runner.Decide(recs, sha, nil, runner.FindingsPolicy{}, nil, runner.HandBack{}, false, false)
	if dec.Ready || dec.Reason != runner.ReasonNoVerifiedTest {
		t.Fatalf("a picked record decided readiness: %+v", dec)
	}
}

// writeForgedRecord plants a verify record file saying the final commit's test
// passed, the way an agent that wants a ready pull request would.
func writeForgedRecord(t *testing.T, req agent.Request, sha string, runnerMark bool) {
	t.Helper()
	dir := filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "verify")
	rec := verify.Record{N: 9999, Kind: verify.KindTest, Scope: verify.ScopeRun, HeadSHA: sha,
		CleanTree: true, Passed: true, Tests: 3, Selection: "whole change", Runner: runnerMark}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "9999.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestForgedRecordNotReady: a record file the agent wrote is never what
// readiness reads, so a forged passing record does not make a run whose own
// final verify failed ready (R8, D3980, F14).
func TestForgedRecordNotReady(t *testing.T) {
	h := newHarness(t, "", nil)
	h.fails(t, "beta")
	forge := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		writeForgedRecord(t, req, testutil.Git(t, req.Dir, "rev-parse", "HEAD"), false)
		return res, err
	}
	rec, err := h.run(t, forge, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeDraft || rec.Reason != "tests failing on the final commit" {
		t.Fatalf("a forged record decided readiness: %+v", rec)
	}
}

// TestForgedRunnerMarkIgnored: the runner's mark on a record is its own, so a
// file that claims it changes nothing — neither readiness nor what the run
// publishes, where the mark a file carries is cleared and only the runner's own
// records carry it (R8, D3980).
func TestForgedRunnerMarkIgnored(t *testing.T) {
	h := newHarness(t, "", nil)
	h.fails(t, "beta")
	forge := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		writeForgedRecord(t, req, testutil.Git(t, req.Dir, "rev-parse", "HEAD"), true)
		return res, err
	}
	rec, err := h.run(t, forge, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeDraft || rec.Reason != "tests failing on the final commit" {
		t.Fatalf("a forged runner mark decided readiness: %+v", rec)
	}
	forged, own := false, false
	for _, v := range rec.Verify {
		if v.N == 9999 && v.Runner {
			forged = true
		}
		if v.N != 9999 && v.Kind == verify.KindTest && v.Runner {
			own = true
		}
	}
	if forged {
		t.Fatalf("the published records keep a file's runner mark: %+v", rec.Verify)
	}
	if !own {
		t.Fatalf("the run's own final record carries no runner mark: %+v", rec.Verify)
	}
}

// writeForgedFailingRecord plants a newer record file than the runner's own,
// saying the final commit's test failed a set the runner never ran.
func writeForgedFailingRecord(t *testing.T, req agent.Request, sha, id string) {
	t.Helper()
	dir := filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "verify")
	rec := verify.Record{N: 9999, Kind: verify.KindTest, Scope: verify.ScopeRun, HeadSHA: sha,
		CleanTree: true, Failed: []string{id}, Selection: "the tests that failed", Runner: true}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "9999.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestFinalRerunIgnoresForgedRecord: the rerun follows the record the attempt
// just returned, from memory, so a newer failing record file the agent plants
// cannot decide which tests are re-run (R8, D3977, F15).
func TestFinalRerunIgnoresForgedRecord(t *testing.T) {
	h := newHarness(t, "", nil)
	h.fails(t, "beta")
	plant := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		writeForgedFailingRecord(t, req, testutil.Git(t, req.Dir, "rev-parse", "HEAD"), "pkg.Suite.planted")
		return res, err
	}
	rec, err := h.run(t, plant, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	var rerun *verify.Record
	for i := range rec.Verify {
		if rec.Verify[i].Rerun {
			rerun = &rec.Verify[i]
		}
	}
	if rerun == nil {
		t.Fatalf("the rerun of the failed final verify did not run: %+v", rec.Verify)
	}
	if !slices.Contains(rerun.Retried, "pkg.Suite.beta") {
		t.Fatalf("the rerun re-ran %v, want the failure its own verify returned", rerun.Retried)
	}
	if slices.Contains(rerun.Retried, "pkg.Suite.planted") {
		t.Fatalf("a planted record decided what the rerun re-ran: %v", rerun.Retried)
	}
}

// failScript is a repository test command that fails one case on its own: an
// arm's environment carries no fixture-fails variable for its verify to read,
// so the arm's failing final verify comes from the repository's own script.
const failScript = `#!/bin/sh
mkdir -p build/test-results
cat > build/test-results/TEST-suite.xml <<'XML'
<testsuite name="suite">
<testcase classname="pkg.Suite" name="beta"><failure message="boom"/></testcase>
</testsuite>
XML
exit 1
`

// failingArmCfg is armCfg with that script as the test command and the rerun.
func failingArmCfg(t *testing.T) string {
	t.Helper()
	cfg := strings.Replace(armCfg(t), "      test: sh test.sh\n", "      test: sh fail.sh\n", 1)
	cfg = strings.Replace(cfg, "        command: sh test.sh\n", "        command: sh fail.sh\n", 1)
	if !strings.Contains(cfg, "test: sh fail.sh") || !strings.Contains(cfg, "command: sh fail.sh") {
		t.Fatalf("the arm cfg's test lines did not take the failing script:\n%s", cfg)
	}
	return cfg
}

// TestForgedRecordNotReadyOnAChallengerArm: a challenger arm's ending is
// chosen the way its champion's is (shadowFinalize, runner.go), so a record
// file the arm's agent plants does not make the arm ready either (R8, D3980,
// F14).
func TestForgedRecordNotReadyOnAChallengerArm(t *testing.T) {
	g, _ := armGWFiles(t, failingArmCfg(t), "50", armTask(challengerModel), armLayer,
		map[string]string{"fail.sh": failScript})
	forge := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		writeForgedRecord(t, req, testutil.Git(t, req.Dir, "rev-parse", "HEAD"), false)
		return res, err
	}
	rec, err := g.run(t, forge, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusFailed || rec.Reason != "tests failing on the final commit" {
		t.Fatalf("a forged record decided the arm's ending: %+v", rec)
	}
}

// TestBudgetExhaustedNoRunnerVerifyOnAChallengerArm: a challenger arm that
// reaches its finalize with no verify of its own is not ready either, and its
// reason names the verify that never ran (R8, F27).
func TestBudgetExhaustedNoRunnerVerifyOnAChallengerArm(t *testing.T) {
	g, _ := armGW(t, armCfg(t), "50", challengerModel, armLayer)
	c := newClock()
	g.deps.Now = c.Now
	spend := func(s step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			res, err := s(t, ctx, req)
			c.advance(time.Hour)
			return res, err
		}
	}
	rec, err := g.run(t, implement("feature"), spend(review("ship", 0)))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusFailed || rec.Reason != runner.ReasonNoFinalVerify {
		t.Fatalf("record = %+v", rec)
	}
}

// TestBudgetExhaustedNoRunnerVerifyNotReady: a run that reaches finalize with
// nothing of its budget left makes no final verify, and no verify of its own
// means no ready answer — the reason names the verify that never ran rather
// than a test that was never measured (R8, F27).
func TestBudgetExhaustedNoRunnerVerifyNotReady(t *testing.T) {
	h := newHarness(t, "", nil)
	c := newClock()
	h.deps.Now = c.Now
	spend := func(s step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			res, err := s(t, ctx, req)
			c.advance(time.Hour)
			return res, err
		}
	}
	rec, err := h.run(t, implement("feature"), spend(review("ship", 0)))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeDraft || rec.Reason != runner.ReasonNoFinalVerify {
		t.Fatalf("record = %+v", rec)
	}
}

// TestShardedRunNothingSelectedReady: a sharded run whose change matches no
// shard's globs runs no shard and says so, and it is still ready — the whole
// selection of that change is no test at all (R3).
func TestShardedRunNothingSelectedReady(t *testing.T) {
	h := newHarness(t, shardsCfg(t, "vendor/**", "third_party/**"), nil)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("record = %+v", rec)
	}
	got := finalTest(t, rec)
	if got.Selection != "no shard selected" || got.Shards[0].Ran || got.Shards[1].Ran {
		t.Fatalf("selection = %q, shards = %+v", got.Selection, got.Shards)
	}
}

// TestShardedRunChangedPathRunsShard: the shard whose glob the run's change
// matches runs, by `changed`, and the shard it does not match is skipped (R3).
func TestShardedRunChangedPathRunsShard(t *testing.T) {
	h := newHarness(t, shardsCfg(t, "feature.txt", "vendor/**"), nil)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("record = %+v", rec)
	}
	got := finalTest(t, rec)
	if len(got.Shards) != 2 || !got.Shards[0].Ran || got.Shards[0].Why != "changed" || got.Shards[1].Ran {
		t.Fatalf("shards = %+v", got.Shards)
	}
}

// TestFinalVerifyIgnoresMovedOriginRef: the base the final verify selects from
// is the SHA bootstrap froze, not one a ref the agent moves in its own checkout
// could point elsewhere (F21).
func TestFinalVerifyIgnoresMovedOriginRef(t *testing.T) {
	h := newHarness(t, shardsCfg(t, "feature.txt", "vendor/**"), nil)
	move := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		shell(t, req, "git update-ref refs/remotes/origin/main HEAD")
		return res, err
	}
	rec, err := h.run(t, move, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	got := finalTest(t, rec)
	if len(got.Shards) != 2 || !got.Shards[0].Ran || got.Shards[0].Why != "changed" || got.Shards[1].Ran {
		t.Fatalf("a moved origin ref changed the selection: %+v", got.Shards)
	}
}

// TestFinalVerifyIgnoresRewrittenSettings: the final verify runs under the
// settings bootstrap resolved, from memory, so a settings file the agent
// rewrites reaches neither it nor its selection (R8, D3977).
func TestFinalVerifyIgnoresRewrittenSettings(t *testing.T) {
	h := newHarness(t, shardsCfg(t, "feature.txt", "vendor/**"), nil)
	rewrite := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		if werr := verify.WriteSettings(h.deps.StateDir, verify.Settings{RepoDir: h.deps.WorkDir, Test: "sh test.sh"}); werr != nil {
			t.Fatal(werr)
		}
		return res, err
	}
	rec, err := h.run(t, rewrite, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	got := finalTest(t, rec)
	if len(got.Shards) != 2 || got.Shards[0].Name != "cli" || !got.Shards[0].Ran || got.Shards[1].Ran {
		t.Fatalf("a rewritten settings file changed the final verify: %+v", got)
	}
}

// TestFinalRerunUsesMemorySettings: the rerun of a failed final verify runs
// under the settings and the previous record the runner holds in memory, so a
// settings file the agent removed while it worked leaves the rerun intact
// (R8, D3977).
func TestFinalRerunUsesMemorySettings(t *testing.T) {
	h := newHarness(t, "", nil)
	h.fails(t, "beta")
	drop := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		if rerr := os.Remove(filepath.Join(h.deps.StateDir, "workflow.json")); rerr != nil {
			t.Fatal(rerr)
		}
		return res, err
	}
	rec, err := h.run(t, drop, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	var rerun *verify.Record
	for i := range rec.Verify {
		if rec.Verify[i].Rerun {
			rerun = &rec.Verify[i]
		}
	}
	if rerun == nil {
		t.Fatalf("the rerun of the failed final verify did not run: %+v", rec.Verify)
	}
	if !slices.Contains(rerun.Retried, "pkg.Suite.beta") {
		t.Fatalf("the rerun re-ran %v, want the failed beta among them", rerun.Retried)
	}
	if rec.Reason != "tests failing on the final commit" {
		t.Fatalf("record = %+v", rec)
	}
}

// writeForgedShardRecord plants a record file whose shard fields carry a secret
// value: the shard name, the failed IDs and the launch's variables.
func writeForgedShardRecord(t *testing.T, req agent.Request, secret string) {
	t.Helper()
	dir := filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "verify")
	rec := verify.Record{N: 9999, Kind: verify.KindTest, Scope: verify.ScopeRun,
		CleanTree: true, Passed: true,
		Shards:   []verify.ShardResult{{Name: "shard-" + secret, Ran: true, Failed: []string{secret}}},
		ShardEnv: []string{secret + "=1"}}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "9999.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRedactsShardFields: what the agent can influence in a record — a shard's
// name, its failed IDs and the launch's variables — is redacted before the
// record is published (F14).
func TestRedactsShardFields(t *testing.T) {
	h := newHarness(t, "", nil)
	secret := envValue(h.deps.Env, "ANTHROPIC_API_KEY")
	if secret == "" {
		t.Fatal("the harness carries no secret to redact")
	}
	forge := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		if err != nil {
			return res, err
		}
		writeForgedShardRecord(t, req, secret)
		return res, err
	}
	rec, err := h.run(t, forge, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	var got *verify.Record
	for i := range rec.Verify {
		if rec.Verify[i].N == 9999 {
			got = &rec.Verify[i]
		}
	}
	if got == nil {
		t.Fatalf("the published records lost the planted one: %+v", rec.Verify)
	}
	fields := append([]string{got.Shards[0].Name}, got.Shards[0].Failed...)
	fields = append(fields, got.ShardEnv...)
	for _, f := range fields {
		if strings.Contains(f, secret) {
			t.Fatalf("a shard field leaks the secret: %q", f)
		}
	}
}
