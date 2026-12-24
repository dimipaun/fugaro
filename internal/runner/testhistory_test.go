package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gcpfake"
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
	data, err := h.bucket.ReadAll(context.Background(), "runs/"+repoSlug+"/"+runID+"/tests.json")
	if err != nil {
		t.Fatal(err)
	}
	var res testreg.RunResult
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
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
