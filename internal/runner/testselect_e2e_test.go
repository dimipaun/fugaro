package runner_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/testreg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

var registryKey = "cache2/" + repoSlug + "/_tests/registry.json"

func withSelection(t *testing.T, cfg, extra string) string {
	t.Helper()
	out := strings.Replace(cfg, "    secrets:\n", "    test_selection: { loop_budget: 1m, final_budget: 2m"+extra+" }\n    secrets:\n", 1)
	if out == cfg {
		t.Fatal("the fixture has no secrets line")
	}
	return out
}

func putRegistry(t *testing.T, h *harness, reg testreg.Registry) {
	t.Helper()
	data, err := json.Marshal(reg)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.bucket.WriteAll(context.Background(), registryKey, data, nil); err != nil {
		t.Fatal(err)
	}
}

func getRegistry(t *testing.T, h *harness) testreg.Registry {
	t.Helper()
	reg, err := testreg.BucketStore{Bucket: blobx.Wrap(h.bucket), Slug: repoSlug}.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// selectorModel answers the selector's two questions: every file it is shown
// is likely to break, and has a summary.
func selectorModel(_ *http.Request, body []byte) anthropicfake.Reply {
	var req struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	var prompt struct {
		Changed []string `json:"changed_files"`
		Files   []struct{ Path string }
		Tests   []struct{ Path string } `json:"test_files"`
		Dirs    []struct{ Path string } `json:"directories"`
	}
	_ = json.Unmarshal(body, &req)
	_ = json.Unmarshal([]byte(req.Messages[0].Content), &prompt)
	answer := map[string]any{}
	if prompt.Changed != nil {
		var picks []map[string]any
		for _, f := range prompt.Tests {
			picks = append(picks, map[string]any{"path": f.Path, "likelihood": 0.9, "reason": "uses core"})
		}
		answer["picks"] = picks
	} else {
		sums := map[string]string{}
		for _, f := range append(prompt.Tests, prompt.Dirs...) {
			sums[f.Path] = "about " + f.Path
		}
		answer["summaries"] = sums
	}
	text, _ := json.Marshal(answer)
	r := anthropicfake.MessageOK(sonnet, pricing.Usage{Input: 1000, Output: 40})
	quoted, _ := json.Marshal(string(text))
	r.Body = strings.Replace(r.Body, `"text":"ok"`, `"text":`+string(quoted), 1)
	return r
}

// TestTestSelectionEndToEnd: a change to a core package, over a registry of
// more test time than any budget, selects within both budgets; a model that
// fails leaves rules 1 to 3 and never the whole suite.
func TestTestSelectionEndToEnd(t *testing.T) {
	const beside, past = "core/core_test.go", "app/past_test.go"
	extra := map[string]string{"core/core.go": "package core\n", beside: "package core\n", past: "package app\n"}
	reg := testreg.Registry{Files: map[string]testreg.Entry{
		beside: {Durations: []float64{20}},
		past:   {Durations: []float64{20}, LastFailure: &testreg.Failure{Changed: []string{"core/core.go"}}},
	}}
	for i := range 20 {
		f := fmt.Sprintf("app/m%02d_test.go", i)
		extra[f] = fmt.Sprintf("package app // %d\n", i)
		reg.Files[f] = testreg.Entry{Durations: []float64{15}}
	}
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprint("model fails ", fails), func(t *testing.T) {
			g := newGWFiles(t, withSelection(t, gwConfig(t, ""), ""), "observe", "", extra)
			g.fake.Func = selectorModel
			if fails {
				g.fake.Func = func(*http.Request, []byte) anthropicfake.Reply {
					return anthropicfake.Error(http.StatusBadRequest, "invalid_request_error", "no")
				}
			}
			g.deps.Bucket = blobx.Wrap(g.bucket)
			putRegistry(t, g.harness, reg)
			rec, err := g.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
				shell(t, req, "echo '// changed' >> core/core.go")
				return implement("feature")(t, ctx, req)
			}, review("ship", 0))
			if err != nil || rec.Outcome != runstore.OutcomeReady {
				t.Fatalf("%v, outcome %s (%s)", err, rec.Outcome, rec.Reason)
			}
			sel := readHistory(t, g.harness).Selection
			if sel == nil || sel.Total != 22 {
				t.Fatalf("selection = %+v", sel)
			}
			total := func(picks []testreg.Pick) (seconds float64, rules []int) {
				for _, p := range picks {
					seconds += p.Seconds
					rules = append(rules, p.Rule)
				}
				return seconds, rules
			}
			loop, loopRules := total(sel.Loop)
			end, endRules := total(sel.End)
			if loop > 60 || end > 120 || sel.Loop[0].Path != beside || sel.Loop[1].Path != past {
				t.Errorf("loop %vs %+v, end %vs", loop, sel.Loop, end)
			}
			want, wantEnd := []int{2, 3, 4}, []int{2, 3, 4, 4, 4, 4, 4}
			if fails {
				want, wantEnd = []int{2, 3}, []int{2, 3}
			}
			if !slices.Equal(loopRules, want) || !slices.Equal(endRules, wantEnd) {
				t.Errorf("rules: loop %v, end %v", loopRules, endRules)
			}
			// What the model was shown is summarized for the runs after this one.
			after := getRegistry(t, g.harness)
			if s := after.Files["app/m00_test.go"].Summary; (s != nil) == fails || (after.Dirs["app"].Text != "") == fails {
				t.Errorf("summary = %+v, dirs %+v", s, after.Dirs)
			}
			if !fails && after.Files["app/m00_test.go"].Summary.Text != "about app/m00_test.go" {
				t.Errorf("summary = %+v", after.Files["app/m00_test.go"].Summary)
			}
		})
	}
}

type staticToken string

func (s staticToken) Token(context.Context, time.Duration) (string, time.Time, error) {
	return string(s), time.Now().Add(time.Hour), nil
}

// fakeCI is GitHub Actions with one JUnit report for each full run.
type fakeCI struct {
	mu      sync.Mutex
	runs    []map[string]any
	reports map[string]string
	broken  bool
}

func (f *fakeCI) add(id int, sha, report string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, map[string]any{"id": id, "head_sha": sha, "event": "schedule", "status": "completed",
		"conclusion": "failure", "created_at": time.Now(), "head_repository": map[string]any{"full_name": "acme/app"}})
	f.reports[fmt.Sprint(id)] = report
}

func (f *fakeCI) serve(t *testing.T, token string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/blob/") {
			zw := zip.NewWriter(w)
			e, _ := zw.Create("junit.xml")
			_, _ = io.WriteString(e, f.reports[strings.TrimPrefix(r.URL.Path, "/blob/")])
			_ = zw.Close()
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("%s: not the Actions token", r.URL.Path)
		}
		rest := strings.TrimPrefix(r.URL.Path, "/repos/acme/app/actions/")
		parts := strings.Split(rest, "/")
		switch {
		case f.broken:
			w.WriteHeader(http.StatusForbidden)
		case rest == "workflows/ci.yml/runs" && r.URL.Query().Get("event") == "schedule":
			_ = json.NewEncoder(w).Encode(map[string]any{"workflow_runs": f.runs})
		case rest == "workflows/ci.yml/runs":
			_, _ = io.WriteString(w, `{"workflow_runs":[]}`)
		case parts[0] == "runs":
			fmt.Fprintf(w, `{"artifacts":[{"id":%s,"name":"fugaro-junit-all"}]}`, parts[1])
		case parts[0] == "artifacts":
			http.Redirect(w, r, "/blob/"+parts[1], http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestTestHistoryBuilds: a run leaves its results, a later one folds them and
// counts the full CI runs, and a miss is named in its record. The Actions token
// reaches no agent and is redacted.
func TestTestHistoryBuilds(t *testing.T) {
	const token = "actions-token-fixture"
	files := testutil.FixtureFiles(t)
	test := strings.ReplaceAll(files["test.sh"], `<testcase classname`, `<testcase file=\"suite_test.sh\" time=\"2\" classname`)
	ci := &fakeCI{reports: map[string]string{}}
	cfg := withSelection(t, followUpYAML(t, ""), ", full_ci: { workflow: ci.yml }")
	var logs bytes.Buffer
	h := followUpHarness(t, cfg, func(h *harness) {
		h.deps.Bucket = blobx.Wrap(h.bucket)
		pushMain(t, h, "tests", map[string]string{"test.sh": test, "suite_test.sh": "# the suite\n", "nightly_test.sh": "# slow\n"})
		runner.SetActionsToken(t, staticToken(token))
		h.deps.Env = append(h.deps.Env, providers.EnvGitHubAPIURL+"="+ci.serve(t, token))
		h.deps.Log = runner.NewLogger(&logs)
		// A run whose CI cannot be read goes on without it.
		ci.broken = true
	}, failThenFix, review("ship", 0))
	if !strings.Contains(logs.String(), "full CI was not fully read") {
		t.Fatalf("no warning:\n%s", logs.String())
	}
	if res := readHistory(t, h.harness); len(res.Files) != 1 || !res.Files[0].Failed {
		t.Fatalf("first run's history = %+v", res)
	}

	const report = `<testsuite><testcase file="nightly_test.sh" classname="n" name="slow" time="9">%s</testcase></testsuite>`
	ci.broken = false
	ci.add(1, mainSHA(t, h.harness), fmt.Sprintf(report, ""))
	pushMain(t, h.harness, "break the nightly (#7)", map[string]string{"lib.txt": "broken\n"})
	ci.add(2, mainSHA(t, h.harness), fmt.Sprintf(report, "<failure/>"))

	var handle *runner.RunHandle
	runner.OnRun(t, func(r *runner.RunHandle) { handle = r })
	var envs []string
	h.followUp(t, followID, runID, "Tidy up.")
	if _, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		envs = append(envs, req.Env...)
		shell(t, req, "echo more > more.txt && git add -A && git commit -qm more")
		verifyTest(t, ctx, req)
		return agent.Result{CostUSD: 1}, nil
	}, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	reg := getRegistry(t, h.harness)
	if !slices.Contains(reg.Folded, runID) || reg.Files["suite_test.sh"].Failures != 1 {
		t.Errorf("the first run was not folded: %+v", reg)
	}
	if !slices.Equal(reg.Ingested, []int64{1, 2}) || reg.Files["nightly_test.sh"].Runs != 2 ||
		!slices.Contains(reg.Files["nightly_test.sh"].LastFailure.Changed, "lib.txt") {
		t.Errorf("full CI was not counted: %+v", reg)
	}
	data, err := h.bucket.ReadAll(context.Background(), "runs/"+repoSlug+"/"+followID+"/tests.json")
	if err != nil {
		t.Fatal(err)
	}
	var res testreg.RunResult
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Misses) != 1 || res.Misses[0].Test != "n.slow" || res.Misses[0].File != "nightly_test.sh" {
		t.Errorf("misses = %+v", res.Misses)
	}
	if len(envs) == 0 || strings.Contains(strings.Join(envs, "\n"), token) {
		t.Error("the Actions token is in the agent's environment")
	}
	if strings.Contains(handle.Redact("x "+token), token) {
		t.Error("the Actions token is not redacted")
	}
}

// TestTestSelectionFollowsPreviousFailures: a follow-up selects the test file
// the run before it failed, though the registry was lost and the change names
// nothing beside it.
func TestTestSelectionFollowsPreviousFailures(t *testing.T) {
	files := testutil.FixtureFiles(t)
	test := strings.ReplaceAll(files["test.sh"], `<testcase classname`, `<testcase file=\"suite_test.sh\" time=\"2\" classname`)
	h := followUpHarness(t, withSelection(t, followUpYAML(t, ""), ""), func(h *harness) {
		h.deps.Bucket = blobx.Wrap(h.bucket)
		pushMain(t, h, "tests", map[string]string{"test.sh": test, "suite_test.sh": "# the suite\n"})
	}, failThenFix, review("ship", 0))
	ctx := context.Background()
	if err := h.bucket.Delete(ctx, "cache2/"+repoSlug+"/_tests/pending/"+runID+".json"); err != nil {
		t.Fatal(err)
	}
	if err := h.bucket.Delete(ctx, registryKey); err != nil {
		t.Fatal(err)
	}
	h.followUp(t, followID, runID, "Tidy up.")
	if _, err := h.run(t, func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		shell(t, req, "echo more > more.txt && git add -A && git commit -qm more")
		verifyTest(t, ctx, req)
		return agent.Result{CostUSD: 1}, nil
	}, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	data, err := h.bucket.ReadAll(ctx, "runs/"+repoSlug+"/"+followID+"/tests.json")
	if err != nil {
		t.Fatal(err)
	}
	var res testreg.RunResult
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	if s := res.Selection; s == nil || len(s.Loop) != 1 || s.Loop[0].Path != "suite_test.sh" || s.Loop[0].Rule != 3 {
		t.Fatalf("selection = %+v", res.Selection)
	}
}

// failThenFix verifies a failure, then commits: a real failure, not a flaky one.
func failThenFix(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
	fails := envValue(req.Env, "FIXTURE_FAILS_FILE")
	shell(t, req, "echo beta > "+fails)
	verifyTest(t, ctx, req)
	shell(t, req, "rm "+fails)
	return implement("feature")(t, ctx, req)
}

// pushMain commits files to the remote's main branch.
func pushMain(t *testing.T, h *harness, msg string, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	testutil.Git(t, dir, "clone", "--quiet", h.remote, "seed")
	seed := filepath.Join(dir, "seed")
	testutil.WriteFiles(t, seed, files)
	testutil.Git(t, seed, "add", "-A")
	testutil.Git(t, seed, "commit", "--quiet", "-m", msg)
	testutil.Git(t, seed, "push", "--quiet", "origin", "HEAD:refs/heads/main")
}

func mainSHA(t *testing.T, h *harness) string {
	t.Helper()
	return strings.TrimSpace(testutil.Git(t, h.remote, "rev-parse", "refs/heads/main"))
}

// TestTestSelectionSummariesDoNotHoldTheRun: a summary call that hangs is
// stopped at the run's end, not waited out.
func TestTestSelectionSummariesDoNotHoldTheRun(t *testing.T) {
	runner.SetSummaryGrace(t, 10*time.Millisecond)
	g := newGWFiles(t, withSelection(t, gwConfig(t, ""), ""), "observe", "", map[string]string{"app/a_test.go": "package app\n"})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	g.fake.Func = func(r *http.Request, body []byte) anthropicfake.Reply {
		if !bytes.Contains(body, []byte("changed_files")) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}
		return selectorModel(r, body)
	}
	g.deps.Bucket = blobx.Wrap(g.bucket)
	start := time.Now()
	rec, err := g.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Outcome != runstore.OutcomeReady {
		t.Fatalf("%v, outcome %s (%s)", err, rec.Outcome, rec.Reason)
	}
	if took := time.Since(start); took > time.Minute {
		t.Errorf("the run took %v", took)
	}
	if readHistory(t, g.harness).Selection == nil {
		t.Error("the run selected nothing")
	}
}
