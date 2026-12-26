package runner_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// compressionHarness is a gateway-on harness with agent.compression on. The
// fixture's fugaro.yaml never carries a compression: key -- config.Validate
// refuses one while the key is reserved (P11) -- so Deps.CompressionForTest
// is what turns it on, in memory, after Validate has accepted the file. The
// sidecar is the harness's fake, so no test spawns a real process.
func compressionHarness(t *testing.T) *harness {
	t.Helper()
	h := newGW(t, gwConfig(t, ""), "observe", "", anthropicfake.MessageOK(sonnet, pricing.Usage{Output: 1})).harness
	h.deps.CompressionForTest = "headroom"
	return h
}

func TestRunnerStartsNoSidecarByDefault(t *testing.T) {
	h := newGW(t, gwConfig(t, ""), "observe", "").harness
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if h.compressionStarts != 0 {
		t.Fatalf("a sidecar was started %d times with agent.compression unset", h.compressionStarts)
	}
}

// TestRunnerCompressionOffStartsNoSidecar: a task's own --no-compression
// (task.Spec.CompressionOff) beats the configuration, and it is applied after
// Deps.CompressionForTest so a test's own compression-on cannot outrank it.
// The harness's config has compression on through CompressionForTest and the
// gateway is on, so nothing but the task's own field keeps the sidecar from
// starting.
//
// The agent's environment stands in for run.compression being nil: the test
// package cannot read the unexported field, and where Claude Code is pointed
// is what the field decides.
func TestRunnerCompressionOffStartsNoSidecar(t *testing.T) {
	h := compressionHarness(t)
	spec, err := h.store.ReadTask(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	spec.CompressionOff = true
	if err := h.store.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	probed := false
	inspect := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			if got := envValue(req.Env, "ANTHROPIC_BASE_URL"); got == sidecarURL {
				t.Fatalf("Claude Code is pointed at the sidecar %q despite compression_off", got)
			}
			probed = true
			return inner(t, ctx, req)
		}
	}
	if _, err := h.run(t, inspect(implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !probed {
		t.Fatal("no stage ran")
	}
	if h.compressionStarts != 0 {
		t.Fatalf("a sidecar was started %d times for a task with compression_off", h.compressionStarts)
	}
	if h.compressionStops != 0 {
		t.Fatalf("the sidecar was stopped %d times, want 0: none was started", h.compressionStops)
	}
}

// TestACompressionRunWithNoModeHasItsGateway (AB1b, F15): the mode used to be
// read at this step -- P9's refusal lived here, because a run whose job named
// no mode (or the word off) had no gateway, and the sidecar's upstream is the
// gateway's loopback address. There is always a budget, so such a run has its
// gateway and its sidecar with it: the sidecar starts, and what it was told to
// forward to answers as the run's own gateway.
//
// Mutation (make startCompression read the mode again, refusing the run whose
// job names none): no stage runs and the run is refused where it used to be.
func TestACompressionRunWithNoModeHasItsGateway(t *testing.T) {
	h := newGW(t, gwConfig(t, ""), "", "", anthropicfake.MessageOK(sonnet, pricing.Usage{Output: 1})).harness
	h.deps.CompressionForTest = "headroom"
	probed := false
	inspect := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			probed = true
			token := envValue(req.Env, "ANTHROPIC_API_KEY")
			if token == "" {
				t.Fatal("the stage has no gateway token: this run is meant to have a gateway")
			}
			if len(h.lastCompressionEnv) != 1 {
				t.Fatalf("the sidecar's env = %q, want the upstream variable alone", h.lastCompressionEnv)
			}
			_, upstream, _ := strings.Cut(h.lastCompressionEnv[0], "=")
			// Read inside the stage, while the gateway is up: the address is
			// the one the sidecar's every call goes to, and only the gateway
			// forwards to the fake upstream this run was given.
			if !isTheGateway(t, upstream, token) {
				t.Fatalf("the sidecar's upstream %q does not answer as the run's own gateway", upstream)
			}
			return inner(t, ctx, req)
		}
	}
	if _, err := h.run(t, inspect(implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !probed {
		t.Fatal("no stage ran")
	}
	if h.compressionStarts != 1 {
		t.Fatalf("the sidecar was started %d times for a run whose job names no mode, want 1", h.compressionStarts)
	}
}

// TestRunnerBuildsANarrowSidecarEnv is this task's headline security test:
// the sidecar's environment is built from the gateway's loopback URL and
// nothing else (P7). What it must not carry is the run's credentials -- the
// gateway's own per-run token, the real provider key, the git token -- and
// it must not inherit the runner's environment, which holds all three.
//
// The upstream entry is proved to be the gateway's URL by calling through
// it: only the gateway forwards to the fake Anthropic upstream, and the
// gateway's token is the one Claude Code itself presents.
//
// Hand mutation this fails on: building the sidecar's Env from r.d.Env
// (append(append([]string{}, r.d.Env...), upstream)), the inheritance P7
// exists to refuse -- the planted key and the runner's ANTHROPIC_API_KEY
// entry are then in the sidecar's environment. Mutation (dropping the
// upstream entry): nothing answers the call below.
func TestRunnerBuildsANarrowSidecarEnv(t *testing.T) {
	h := compressionHarness(t)
	probed := false
	inspect := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			gwToken := envValue(req.Env, "ANTHROPIC_API_KEY")
			if gwToken == "" {
				t.Fatal("the run has no gateway token, so this test proves nothing about leaking it")
			}
			if got := envValue(req.Env, "ANTHROPIC_BASE_URL"); got != sidecarURL {
				t.Fatalf("Claude Code is pointed at %q, want the sidecar %q", got, sidecarURL)
			}
			if len(h.lastCompressionEnv) != 1 {
				t.Fatalf("the sidecar's env = %q, want the upstream variable alone", h.lastCompressionEnv)
			}
			entry := h.lastCompressionEnv[0]
			for _, leaked := range []string{gwToken, plantedKey, "GH_TOKEN", "ANTHROPIC_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "FIXTURE_FAILS_FILE"} {
				if strings.Contains(entry, leaked) {
					t.Fatalf("the sidecar's env carries %q: %s", leaked, entry)
				}
			}
			name, upstream, ok := strings.Cut(entry, "=")
			if !ok || name == "" || upstream == "" {
				t.Fatalf("the sidecar's env entry is not a variable: %q", entry)
			}
			if !isTheGateway(t, upstream, gwToken) {
				t.Fatalf("the sidecar's upstream %q (%s) does not answer as the run's gateway", upstream, name)
			}
			probed = true
			return inner(t, ctx, req)
		}
	}
	if _, err := h.run(t, inspect(implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if !probed {
		t.Fatal("no stage ran")
	}
}

// isTheGateway posts one Messages call to url with key, as Claude Code
// would, and reports whether the gateway forwarded it: the fake upstream's
// own answer comes back, which nothing but the gateway can produce.
func isTheGateway(t *testing.T, url, key string) bool {
	t.Helper()
	status, body := postBody(t, url+"/v1/messages", key,
		fmt.Sprintf(`{"model":%q,"max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`, sonnet))
	return status == http.StatusOK && strings.Contains(body, "msg_fake")
}

// TestRunnerFailsStageOnSidecarDeath: a sidecar that dies under a stage
// fails that stage, the way an ordinary stage failure does -- Run returns a
// nil error and the record is failed/draft (TestStageTimeoutOpensDraft's own
// shape) -- and never a silent fallthrough to the gateway or the API. The
// step blocks, as that test's does, so the death lands while the agent is
// still running rather than after it returned.
func TestRunnerFailsStageOnSidecarDeath(t *testing.T) {
	h := compressionHarness(t)
	h.killSidecarDuring("implement")
	rec, err := h.run(t, blockUntilDone)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeDraft || !strings.Contains(rec.Reason, "Headroom sidecar") {
		t.Fatalf("a sidecar death mid-stage = %s/%s (%q), want failed/draft naming the sidecar", rec.Status, rec.Outcome, rec.Reason)
	}
	if !onlyPR(t, h.provider).Draft {
		t.Fatal("PR is not a draft")
	}
}

// TestRunnerFailsStageOnSidecarHang is the death test's twin: the fake's
// Dead() channel closes because the sidecar stopped answering rather than
// because it exited, and the runner must treat the two identically (P8,
// P10) -- there is no second code path, only a second way of causing the
// one the runner watches.
func TestRunnerFailsStageOnSidecarHang(t *testing.T) {
	h := compressionHarness(t)
	h.hangSidecarDuring("implement")
	rec, err := h.run(t, blockUntilDone)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != runstore.StatusFailed || rec.Outcome != runstore.OutcomeDraft || !strings.Contains(rec.Reason, "Headroom sidecar") {
		t.Fatalf("a sidecar hang mid-stage = %s/%s (%q), want failed/draft naming the sidecar", rec.Status, rec.Outcome, rec.Reason)
	}
	if !onlyPR(t, h.provider).Draft {
		t.Fatal("PR is not a draft")
	}
}

// haikuReviewer names another reviewer model than the coder's in a gwConfig, as
// a run with both review levels on must have.
func haikuReviewer(cfg string) string {
	return strings.Replace(cfg, "reviewer: "+sonnet, "reviewer: "+haiku, 1)
}

// TestSidecarDeathIsNotSkipped: a sidecar that dies under a stage the run may
// skip ends the run there, and no later stage starts.
func TestSidecarDeathIsNotSkipped(t *testing.T) {
	triageCfg := triageOn(t, strings.Replace(gwConfig(t, "  first_line_review: off\n"), "agent:\n", "rigor:\n  default: startup\nagent:\n", 1))
	for _, tc := range []struct {
		stage string
		cfg   string
		steps []step
		want  []string
	}{
		{"review_first", haikuReviewer(gwConfig(t, "  first_line_review: on\n")),
			[]step{implement("feature"), blockUntilDone, review("ship", 0)},
			[]string{"implement", "review_first"}},
		{"triage", triageCfg,
			[]step{implement("feature"), reviewScored("changes", blockingFinding()), blockUntilDone, review("ship", 0)},
			[]string{"implement", "review", "triage"}},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			h := newGW(t, tc.cfg, "observe", "", anthropicfake.MessageOK(sonnet, pricing.Usage{Output: 1})).harness
			h.deps.CompressionForTest = "headroom"
			h.killSidecarDuring(tc.stage)
			rec, err := h.run(t, tc.steps...)
			if err != nil {
				t.Fatal(err)
			}
			if got := stageNames(rec); !eq(got, tc.want...) {
				t.Errorf("stages = %v, want %v: the run ends where the sidecar died", got, tc.want)
			}
			if rec.Status != runstore.StatusFailed || !strings.Contains(rec.Reason, "stage "+tc.stage+": the Headroom sidecar") {
				t.Errorf("run = %s (%q), want failed naming the sidecar under %s", rec.Status, rec.Reason, tc.stage)
			}
		})
	}
}

// TestRunnerStopsSidecarOnRunEnd: the sidecar is stopped exactly once, on
// the same path the gateway is closed by, whatever became of the run.
func TestRunnerStopsSidecarOnRunEnd(t *testing.T) {
	h := compressionHarness(t)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if h.compressionStops != 1 {
		t.Fatalf("the sidecar was stopped %d times, want exactly 1", h.compressionStops)
	}
}
