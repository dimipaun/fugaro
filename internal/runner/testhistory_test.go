package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// historyHarness is a run whose fixture reports name their test file, with
// test_selection on or off.
func historyHarness(t *testing.T, on bool) *harness {
	t.Helper()
	files := testutil.FixtureFiles(t)
	cfg := files["fugaro.yaml"]
	if on {
		cfg = strings.Replace(cfg, "    secrets:\n", "    test_selection: { loop_budget: 1m, final_budget: 2m }\n    secrets:\n", 1)
	}
	test := strings.ReplaceAll(files["test.sh"], `<testcase classname`, `<testcase file=\"suite_test.sh\" time=\"2\" classname`)
	return newHarnessFiles(t, cfg, nil, map[string]string{"test.sh": test, "suite_test.sh": "# the suite\n"})
}

// flakyThenFixed verifies a failure and a pass on one commit: flaky.
func flakyThenFixed(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
	shell(t, req, "echo x > x.txt && git add -A && git commit -qm x")
	fails := envValue(req.Env, "FIXTURE_FAILS_FILE")
	if err := os.WriteFile(fails, []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	verifyTest(t, ctx, req)
	if err := os.Remove(fails); err != nil {
		t.Fatal(err)
	}
	verifyTest(t, ctx, req)
	return implement("feature")(t, ctx, req)
}

func TestTestHistory(t *testing.T) {
	h := historyHarness(t, true)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	rec, err := h.run(t, flakyThenFixed, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"runs/" + repoSlug + "/" + runID + "/tests.json", "cache2/" + repoSlug + "/_tests/pending/" + runID + ".json"} {
		data, err := h.bucket.ReadAll(context.Background(), key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		var res testreg.RunResult
		if err := json.Unmarshal(data, &res); err != nil {
			t.Fatal(err)
		}
		if res.Run != runID || res.PR != rec.PR.Number || res.At.IsZero() || len(res.Changed) == 0 {
			t.Errorf("%s: %+v", key, res)
		}
		// Three 2s cases, one execution of them, however many verifies ran.
		want := testreg.FileResult{Path: "suite_test.sh", Seconds: 6, Flaky: true}
		if len(res.Files) != 1 || res.Files[0] != want {
			t.Errorf("%s: files = %+v, want %+v", key, res.Files, want)
		}
	}
}

func TestTestHistoryRealFailure(t *testing.T) {
	// A failure a later commit fixed is real, not flaky.
	h := historyHarness(t, true)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	_, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		fails := envValue(req.Env, "FIXTURE_FAILS_FILE")
		if err := os.WriteFile(fails, []byte("beta"), 0o644); err != nil {
			t.Fatal(err)
		}
		verifyTest(t, ctx, req)
		if err := os.Remove(fails); err != nil {
			t.Fatal(err)
		}
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	res := readHistory(t, h)
	if len(res.Files) != 1 || !res.Files[0].Failed || res.Files[0].Flaky {
		t.Fatalf("files = %+v, want one real failure", res.Files)
	}
}

func TestTestHistoryOff(t *testing.T) {
	h := historyHarness(t, false)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if ok, err := h.bucket.Exists(context.Background(), "runs/"+repoSlug+"/"+runID+"/tests.json"); err != nil || ok {
		t.Fatalf("tests.json written without the key (%v, %v)", ok, err)
	}
	if _, err := os.Stat(filepath.Join(h.deps.StateDir, "verify-cases")); !os.IsNotExist(err) {
		t.Fatalf("cases kept without the key: %v", err)
	}
	if recs, err := verify.Records(h.deps.StateDir); err != nil || len(recs) == 0 {
		t.Fatalf("no verify ran: %v", err)
	}
}

func TestTestHistoryWriteFails(t *testing.T) {
	h := historyHarness(t, true)
	g := gcpfake.NewGCS(t)
	g.AddBucket("runs-bucket", 1, nil)
	g.DenyWrites("runs-bucket", "cache2/")
	h.deps.Bucket = g.Bucket(t, "runs-bucket")
	var logs bytes.Buffer
	h.deps.Log = runner.NewLogger(&logs)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("outcome = %s (%q)", rec.Outcome, rec.Reason)
	}
	if !strings.Contains(logs.String(), "test history not saved") {
		t.Fatalf("no warning:\n%s", logs.String())
	}
}

// A report that lists a case failed and then passed is a rerun: flaky, on a
// dirty tree too.
func TestTestHistoryRerunInOneReport(t *testing.T) {
	h := historyHarness(t, true)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	_, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, `cp test.sh test.sh.orig && printf '%s\n' 'mkdir -p build/test-results' 'echo "<testsuite><testcase file=\"suite_test.sh\" name=\"a\"><failure/></testcase><testcase file=\"suite_test.sh\" name=\"a\"/></testsuite>" > build/test-results/TEST-suite.xml' > test.sh`)
		verifyTest(t, ctx, req)
		shell(t, req, "mv test.sh.orig test.sh")
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	res := readHistory(t, h)
	if len(res.Files) != 1 || res.Files[0].Failed || !res.Files[0].Flaky {
		t.Fatalf("files = %+v, want flaky only", res.Files)
	}
}

// A cases file the agent forged over the cap warns, and the run ends ready.
func TestTestHistoryForgedCases(t *testing.T) {
	h := historyHarness(t, true)
	h.deps.Bucket = blobx.Wrap(h.bucket)
	var logs bytes.Buffer
	h.deps.Log = runner.NewLogger(&logs)
	start := time.Now()
	rec, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		// Sparse: over the cap without the disk.
		if err := os.Truncate(filepath.Join(envValue(req.Env, "FUGARO_STATE_DIR"), "verify-cases", "0001.json"), 65<<20); err != nil {
			t.Fatal(err)
		}
		return res, err
	}, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Outcome != runstore.OutcomeReady || time.Since(start) > time.Minute {
		t.Fatalf("outcome = %s (%q) after %s", rec.Outcome, rec.Reason, time.Since(start))
	}
	if !strings.Contains(logs.String(), "over the size limit") {
		t.Fatalf("no warning:\n%s", logs.String())
	}
}

// A challenger arm repeats its pair's run: it writes no history.
func TestTestHistoryShadow(t *testing.T) {
	cfg := strings.Replace(armCfg(t), "    secrets:\n", "    test_selection: { loop_budget: 1m, final_budget: 2m }\n    secrets:\n", 1)
	g, _ := armGW(t, cfg, "50", challengerModel, armLayer)
	g.deps.Bucket = blobx.Wrap(g.bucket)
	if _, err := g.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if recs, err := verify.Records(g.deps.StateDir); err != nil || len(recs) == 0 {
		t.Fatalf("no verify ran: %v", err)
	}
	for _, key := range []string{"runs/" + repoSlug + "/" + runID + "/tests.json", "cache2/" + repoSlug + "/_tests/pending/" + runID + ".json"} {
		if ok, err := g.bucket.Exists(context.Background(), key); err != nil || ok {
			t.Errorf("%s written by a challenger arm (%v, %v)", key, ok, err)
		}
	}
}

func readHistory(t *testing.T, h *harness) testreg.RunResult {
	t.Helper()
	data, err := h.bucket.ReadAll(context.Background(), "runs/"+repoSlug+"/"+runID+"/tests.json")
	if err != nil {
		t.Fatal(err)
	}
	var res testreg.RunResult
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	return res
}

// TestSelectionRun: a run with test_selection hands its last verify the list,
// records what the selector cost and keeps the selection in its history.
func TestSelectionRun(t *testing.T) {
	files := testutil.FixtureFiles(t)
	cfg := strings.Replace(gwConfig(t, ""),
		"    secrets:\n", "    test_selection: { loop_budget: 1m, final_budget: 2m }\n    secrets:\n", 1)
	test := files["test.sh"] + ""
	test = strings.Replace(test, "fails=\"\"\n", "[ -z \"$FUGARO_TEST_SELECTION\" ] || cp \"$FUGARO_TEST_SELECTION\" build.seen\nfails=\"\"\n", 1)
	g := newGWFiles(t, cfg, "observe", "", map[string]string{"test.sh": test, "old_test.go": "package x\n", ".gitignore": files[".gitignore"] + "\nbuild.seen\n"},
		// One call ranks, the other asks for summaries.
		anthropicfake.MessageOK(sonnet, pricing.Usage{Input: 1000, Output: 40}),
		anthropicfake.MessageOK(sonnet, pricing.Usage{Input: 1000, Output: 40}))
	g.deps.Bucket = blobx.Wrap(g.bucket)
	rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo package x > feature_test.go")
		return implement("feature")(t, ctx, req)
	}, review("ship", 0))
	if err != nil {
		t.Fatal(err)
	}
	if seen, err := os.ReadFile(filepath.Join(g.deps.WorkDir, "build.seen")); err != nil || string(seen) != "feature_test.go\n" {
		t.Fatalf("the command saw %q (%v)", seen, err)
	}
	i := slices.IndexFunc(rec.Stages, func(s runstore.StageTiming) bool { return s.Name == "test-selector" })
	if i < 0 || rec.Stages[i].ModelUSD <= 0 || *rec.Stages[i].Calls != 2 {
		t.Errorf("stages = %+v", rec.Stages)
	}
	last := rec.Verify[len(rec.Verify)-1]
	if s := last.TestSelection; s == nil || !s.End || s.Selected != 1 || s.Total != 2 || rec.Outcome != runstore.OutcomeReady {
		t.Errorf("last verify = %+v, outcome %s (%s)", last, rec.Outcome, rec.Reason)
	}
	data, err := g.bucket.ReadAll(context.Background(), "runs/"+repoSlug+"/"+runID+"/tests.json")
	if err != nil {
		t.Fatal(err)
	}
	var res testreg.RunResult
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	if res.Selection == nil || len(res.Selection.End) != 1 || res.CostUSD <= 0 {
		t.Errorf("result = %+v", res)
	}
}
