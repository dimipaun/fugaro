package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// pinnedConfig is the fixture's configuration with models per role, all in
// the price table so the gateway can start: sonnet for the coder, opus for
// the reviewer, haiku in the background.
func pinnedConfig(t *testing.T) string {
	t.Helper()
	cfg := gwConfig(t, "")
	out := strings.Replace(cfg, "models: { coder: "+sonnet+", reviewer: "+sonnet+", background: "+haiku+" }", "models: { coder: "+sonnet+", reviewer: "+opus+", background: "+haiku+" }", 1)
	out = strings.Replace(out, "max_output_tokens: { coder: 4096, reviewer: 4096 }", "max_output_tokens: { coder: 4096, reviewer: 2048 }", 1)
	if out == cfg {
		t.Fatal("gwConfig changed shape")
	}
	return out
}

// settingsEnv reads the managed settings file as an agent would at its start.
func settingsEnv(t *testing.T, h *harness) (env map[string]string, deny []string, raw string) {
	t.Helper()
	data, err := os.ReadFile(h.deps.ManagedSettingsPath)
	if err != nil {
		t.Fatalf("the managed settings are not there when the agent starts: %v", err)
	}
	var s struct {
		Env         map[string]string
		Permissions struct{ Deny []string }
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("managed settings %s: %v", data, err)
	}
	return s.Env, s.Permissions.Deny, string(data)
}

// idle is an agent step that does nothing, as a fix would.
func idle(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
	return agent.Result{}, nil
}

func TestStagePinsPerRole(t *testing.T) {
	h := newGW(t, pinnedConfig(t), "observe", "").harness
	if _, err := h.run(t, implement("feature"), review("changes", 1), idle, review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) != 4 {
		t.Fatalf("%d agent calls, want implement, review, fix, review", len(h.agent.calls))
	}
	for i, want := range []struct {
		model  string
		output string
	}{{sonnet, "4096"}, {opus, "2048"}, {sonnet, "4096"}, {opus, "2048"}} {
		req := h.agent.calls[i]
		if req.Model != want.model {
			t.Errorf("call %d: --model = %q, want %q", i, req.Model, want.model)
		}
		for _, k := range []string{"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"} {
			if got := envValue(req.Env, k); got != want.model {
				t.Errorf("call %d: %s = %q, want %q", i, k, got, want.model)
			}
		}
		if got := envValue(req.Env, "ANTHROPIC_DEFAULT_HAIKU_MODEL"); got != haiku {
			t.Errorf("call %d: the background model = %q", i, got)
		}
		if got := envValue(req.Env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS"); got != want.output {
			t.Errorf("call %d: CLAUDE_CODE_MAX_OUTPUT_TOKENS = %q, want %q", i, got, want.output)
		}
	}
}

func TestStagePinsFollowTheModelOverride(t *testing.T) {
	spec := &task.Spec{Version: 1, RunID: runID, Repo: "acme/app", Ref: "main", Task: "Add a feature", Overrides: task.Overrides{Model: "claude-opus-5-5"}}
	h := newGW(t, pinnedConfig(t), "observe", "").harness
	h.taskWithLayer(spec)
	if err := h.store.WriteTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	impl, rev := h.agent.calls[0], h.agent.calls[1]
	if impl.Model != "claude-opus-5-5" || envValue(impl.Env, "ANTHROPIC_DEFAULT_SONNET_MODEL") != "claude-opus-5-5" {
		t.Errorf("implement: model %q, pin %q", impl.Model, envValue(impl.Env, "ANTHROPIC_DEFAULT_SONNET_MODEL"))
	}
	if rev.Model != opus {
		t.Errorf("the reviewer's model = %q", rev.Model)
	}
}

func TestManagedSettingsBeforeEveryStage(t *testing.T) {
	g := newGW(t, gwConfig(t, ""), "observe", "", anthropicfake.MessageOK(sonnet, pricing.Usage{Output: 1}))
	h := g.harness
	var seen []map[string]string
	read := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			env, deny, raw := settingsEnv(t, h)
			seen = append(seen, env)
			if strings.Contains(raw, plantedKey) {
				t.Errorf("the real key is in the managed settings: %s", raw)
			}
			if !slices.Contains(deny, "WebSearch") || !slices.Contains(deny, "WebFetch") {
				t.Errorf("the web tools are not denied: %s", raw)
			}
			return inner(t, ctx, req)
		}
	}
	if _, err := h.run(t, read(implement("feature")), read(review("changes", 1)), read(idle), read(review("ship", 0))); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 4 {
		t.Fatalf("%d stages read the settings", len(seen))
	}
	for i := range seen {
		env := seen[i]
		if env["ANTHROPIC_DEFAULT_SONNET_MODEL"] != sonnet || !strings.HasPrefix(env["ANTHROPIC_BASE_URL"], "http://127.0.0.1:") ||
			env["ANTHROPIC_API_KEY"] == "" || env["ANTHROPIC_API_KEY"] == plantedKey || env["ANTHROPIC_BASE_URL"] != seen[0]["ANTHROPIC_BASE_URL"] {
			t.Errorf("stage %d settings env = %v, want the pins and the gateway", i, env)
		}
		if !strings.Contains(env["NO_PROXY"], "127.0.0.1") {
			t.Errorf("stage %d: NO_PROXY = %q", i, env["NO_PROXY"])
		}
	}
}

// The managed settings take precedence over the agent's environment, so a
// file still naming the gateway would route Claude Code around the sidecar
// however right the environment is (P5). Both name the sidecar when
// compression is on -- the file from writeManagedSettings, the environment
// from the EnvSpec the runner builds -- and the file carries no real key.
func TestWriteManagedSettingsCarriesCompressionURL(t *testing.T) {
	h := newGW(t, gwConfig(t, ""), "observe", "", anthropicfake.MessageOK(sonnet, pricing.Usage{Output: 1})).harness
	h.deps.CompressionForTest = "headroom"
	read := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			env, _, raw := settingsEnv(t, h)
			if env["ANTHROPIC_BASE_URL"] != sidecarURL {
				t.Errorf("managed settings ANTHROPIC_BASE_URL = %q, want the sidecar's %q: %s", env["ANTHROPIC_BASE_URL"], sidecarURL, raw)
			}
			if strings.Contains(raw, plantedKey) {
				t.Errorf("the real key is in the managed settings: %s", raw)
			}
			if got := envValue(req.Env, "ANTHROPIC_BASE_URL"); got != sidecarURL {
				t.Errorf("the agent's environment ANTHROPIC_BASE_URL = %q, want the sidecar's %q", got, sidecarURL)
			}
			return inner(t, ctx, req)
		}
	}
	if _, err := h.run(t, read(implement("feature")), read(review("ship", 0))); err != nil {
		t.Fatal(err)
	}
}

// TestManagedSettingsDenyBinaryReadsInReviewStages: both review stages'
// settings deny a Read of every binary kind, and the stages that are not
// reviews carry the web tools alone. The prompt already tells the reviewer
// not to read a binary file (reviewinput.go's binaryRule), but a prompt is
// not a permission: the reviewer runs with --dangerously-skip-permissions
// and a full Read tool, and one Read of a changed PNG puts a base64 image
// block in the next request, which the gateway refuses for a model with no
// image rate — `stage review: images aren't priced for model ...` (run
// 20261021-002046-31cc).
//
// Mutation (pass a constant review=false to agent.DenyRules): every stage
// carries the web tools alone and the review assertions fail. Mutation (a
// constant review=true): the implement and fix assertions fail.
func TestManagedSettingsDenyBinaryReadsInReviewStages(t *testing.T) {
	// first_line_rounds comes with first_line_review: this case scripts one
	// cheap round, and an unset knob takes the resolved mode's row instead
	// (internal/rigor's DefaultRounds). Level 1 on is what the cheap round
	// needs, and the fixture's coder and reviewer are one model, which D721
	// refuses once both levels run: the senior level takes a model of its
	// own, which is what a repository with a first-line review does.
	g := newGW(t, gwConfig(t, "  first_line_review: on\n  first_line_rounds: 1\n  levels: { l2: { model: "+opus+" } }\n"), "observe", "")
	h := g.harness
	var denies [][]string
	read := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			_, deny, _ := settingsEnv(t, h)
			denies = append(denies, deny)
			return inner(t, ctx, req)
		}
	}
	rec, err := h.run(t, read(implement("feature")), read(review("changes", 1)), read(idle), read(review("ship", 0)))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	names := stageNames(rec)
	if !eq(names, "implement", "review_first", "fix", "review") || len(denies) != len(names) {
		t.Fatalf("stages = %v, with %d settings read", names, len(denies))
	}
	for i, name := range names {
		want := name == "review" || name == "review_first"
		for _, ext := range []string{"png", "jpg", "jpeg", "gif", "webp", "bmp", "ico", "pdf", "heic", "tiff"} {
			rule := "Read(**/*." + ext + ")"
			if got := slices.Contains(denies[i], rule); got != want {
				t.Errorf("stage %s: %s is denied = %v, want %v: %v", name, rule, got, want, denies[i])
			}
		}
		for _, rule := range denies[i] {
			if !strings.HasPrefix(rule, "Read(") && !slices.Contains([]string{"WebSearch", "WebFetch"}, rule) {
				t.Errorf("stage %s: unexpected rule %q: %v", name, rule, denies[i])
			}
		}
		if !slices.Contains(denies[i], "WebSearch") {
			t.Errorf("stage %s: the web tools are not denied: %v", name, denies[i])
		}
	}
}

// TestTextOnlyCoderIsDeniedBinaryReads: a stage whose own model is priced
// without an image rate is denied a Read of every image kind, exactly as a
// review stage is. The gateway refuses a request carrying an image for such a
// model (internal/gateway/forward.go), and Claude Code puts what a Read
// returned into the next Messages body as a base64 image block, so one Read
// of a golden PNG ends the stage — the failure the issue reports, at
// `implement` rather than at `review` (D2014). The rule is a permission and
// not the brief's sentence, for the reason settings.go's own comment gives
// about the review path: the coder runs with --dangerously-skip-permissions
// and a full Read tool, and a prompt is not a permission.
//
// Mutation (a constant denyBinaries=false in agent.DenyRules): the implement
// and fix stages carry the web tools alone and this test fails.
func TestTextOnlyCoderIsDeniedBinaryReads(t *testing.T) {
	g := providerRun(t, providerPinned(t), "enforce", "50", nil, "acme/app")
	if m, ok := g.deps.Spend.Prices.Lookup(deepseek); !ok || m.ImageTokens != 0 {
		t.Fatalf("the coder's price row is %+v (found %v), want one with no image rate", m, ok)
	}
	var denies [][]string
	read := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			_, deny, _ := settingsEnv(t, g.harness)
			denies = append(denies, deny)
			return inner(t, ctx, req)
		}
	}
	rec, err := g.run(t, read(implement("feature")), read(review("changes", 1)), read(idle), read(review("ship", 0)))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	names := stageNames(rec)
	if !eq(names, "implement", "review", "fix", "review") || len(denies) != len(names) {
		t.Fatalf("stages = %v, with %d settings read", names, len(denies))
	}
	for i, name := range names {
		for _, ext := range agent.ImageReadExtensions() {
			if rule := "Read(**/*." + ext + ")"; !slices.Contains(denies[i], rule) {
				t.Errorf("stage %s: %s is not denied: %v", name, rule, denies[i])
			}
		}
	}
}

// TestReviewStageKeepsItsDenyList: a review stage is denied the image reads
// whatever its own model's price row says. That half of the list was never
// about the model — the built review input names a binary file with its size
// and never attaches it (reviewinput.go's binaryRule) — so the reviewer of a
// run that has an image rate still must not Read the PNG it could send.
// D2014's rule is added to this list, never in place of it: the review
// stage's settings carry the web tools and one Read rule per image kind and
// nothing else.
func TestReviewStageKeepsItsDenyList(t *testing.T) {
	g := newGW(t, pinnedConfig(t), "observe", "")
	if m, ok := g.deps.Spend.Prices.Lookup(opus); !ok || m.ImageTokens == 0 {
		t.Fatalf("the reviewer's price row is %+v (found %v), want one with an image rate", m, ok)
	}
	var denies [][]string
	read := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			_, deny, _ := settingsEnv(t, g.harness)
			denies = append(denies, deny)
			return inner(t, ctx, req)
		}
	}
	rec, err := g.run(t, read(implement("feature")), read(review("changes", 1)), read(idle), read(review("ship", 0)))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	names := stageNames(rec)
	if !eq(names, "implement", "review", "fix", "review") || len(denies) != len(names) {
		t.Fatalf("stages = %v, with %d settings read", names, len(denies))
	}
	for i, name := range names {
		want := name == "review"
		for _, ext := range agent.ImageReadExtensions() {
			rule := "Read(**/*." + ext + ")"
			if got := slices.Contains(denies[i], rule); got != want {
				t.Errorf("stage %s: %s is denied = %v, want %v: %v", name, rule, got, want, denies[i])
			}
		}
		for _, rule := range denies[i] {
			if !strings.HasPrefix(rule, "Read(") && !slices.Contains([]string{"WebSearch", "WebFetch"}, rule) {
				t.Errorf("stage %s: unexpected rule %q: %v", name, rule, denies[i])
			}
		}
	}
}

// TestClaudeCoderKeepsItsTools: a coder whose own price row has an image rate
// gains no deny rule at all (D2016). It can send what it reads, so the read
// is not the stage's death, and the web tools it already had are the whole of
// its list.
func TestClaudeCoderKeepsItsTools(t *testing.T) {
	g := newGW(t, gwConfig(t, "  first_line_review: off\n"), "observe", "")
	if m, ok := g.deps.Spend.Prices.Lookup(sonnet); !ok || m.ImageTokens == 0 {
		t.Fatalf("the coder's price row is %+v (found %v), want one with an image rate", m, ok)
	}
	var denies [][]string
	read := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			_, deny, _ := settingsEnv(t, g.harness)
			denies = append(denies, deny)
			return inner(t, ctx, req)
		}
	}
	rec, err := g.run(t, read(implement("feature")), read(review("changes", 1)), read(idle), read(review("ship", 0)))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	names := stageNames(rec)
	if !eq(names, "implement", "review", "fix", "review") || len(denies) != len(names) {
		t.Fatalf("stages = %v, with %d settings read", names, len(denies))
	}
	for i, name := range names {
		if name == "review" {
			continue
		}
		got := slices.Clone(denies[i])
		slices.Sort(got)
		if !slices.Equal(got, []string{"WebFetch", "WebSearch"}) {
			t.Errorf("stage %s: the settings deny %v, want the web tools alone", name, denies[i])
		}
	}
}

// TestTextOnlyCoderWithNoGatewayKeepsItsImageReads: a run whose calls reach no
// gateway refuses nothing, denies nothing and must say nothing. It writes no
// managed settings file at all (writeManagedSettings' first rule), so the
// coder runs under no deny list, and the brief it is handed carries no image
// rule either: a coder told it is denied a read it can make, and pointed at a
// price its own installation has no gateway to charge, learns to read past the
// rule rather than to keep it.
//
// The coder here is pinned to a Claude ID the run's own price table has no row
// for — an ID newer than the shipped table, which is what a repository pins
// before the table carries it, and one the gateway would serve and price at
// the table's maximum (forward.go's modelFor) — so this is the case a rule
// read off the price row alone would get wrong. The run is an oauth one, the
// credential the gateway does not carry (D3026, R12): that is the fact that
// leaves it gateway-less now, where the mode used to (AB1b, D3009), and its
// job carries no database at all, so it has no session to read either. Its
// price table is built all the same, and a provider-served coder is refused at
// bootstrap without the gateway, so this is the shape the case really has.
//
// Mutation (denyBinaryReads' price-row answer without its gatewayOn): the
// implement stage's brief gains the rule and this test fails.
func TestTextOnlyCoderWithNoGatewayKeepsItsImageReads(t *testing.T) {
	const coder = "claude-opus-6"
	cfg := oauthCfg(t, strings.Replace(pinnedConfig(t), "coder: "+sonnet, "coder: "+coder, 1))
	g := newGW(t, cfg, "", "")
	// The job names no database: from AB1a on a run that names one opens a
	// session against it, and this is a run with no session, no cap and no
	// gateway — the shape whose brief must carry no image rule.
	g.harness.noBudget()
	g.harness.deps.Env = append(g.harness.deps.Env, "CLAUDE_CODE_OAUTH_TOKEN="+oauthToken)
	if g.deps.Spend.Prices == nil {
		t.Fatal("the run built no price table: from AB1a on one is built whatever the mode is, and the price-row answer is what this test mutates")
	}
	if _, ok := pricing.Embedded().Lookup(coder); ok {
		t.Fatalf("%s has a price row: this test is about a model the run's own table does not carry", coder)
	}
	h := g.harness
	var under []bool
	read := func(inner step) step {
		return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			_, err := os.Stat(h.deps.ManagedSettingsPath)
			under = append(under, err == nil)
			return inner(t, ctx, req)
		}
	}
	rec, err := h.run(t, read(implement("feature")), read(review("ship", 0)))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if len(under) != 2 || len(h.agent.calls) != 2 {
		t.Fatalf("%d settings reads for %d agent calls, want implement and review", len(under), len(h.agent.calls))
	}
	for i, file := range under {
		if file {
			t.Errorf("call %d ran under a managed settings file, in a run whose calls reach no gateway", i)
		}
	}
	if sys := h.agent.calls[0].AppendSystemPrompt; strings.Contains(sys, "Never read an image") || strings.Contains(sys, "*.png") {
		t.Errorf("the coder's brief claims an image read is denied:\n%s", sys)
	}
}

func TestGatewayRunKeepsRealKeyFromAgent(t *testing.T) {
	g := newGW(t, gwConfig(t, ""), "observe", "")
	h := g.harness
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	for i, req := range h.agent.calls {
		for _, kv := range req.Env {
			if strings.Contains(kv, plantedKey) {
				t.Errorf("call %d: the real key is in the agent's env: %s", i, kv)
			}
		}
		if k := envValue(req.Env, "ANTHROPIC_API_KEY"); k == "" || len(k) != 64 || !strings.HasPrefix(envValue(req.Env, "ANTHROPIC_BASE_URL"), "http://127.0.0.1:") {
			t.Errorf("call %d: the agent's env lacks the gateway: %v", i, req.Env)
		}
	}
}

// A run the gateway does not carry — oauth, the one credential it never holds
// (D3026, R12), and so the only gateway-less run there is now that no mode
// takes one away (AB1b, D3009) — is what it was before the gateway existed:
// models set in the configuration change nothing but --model. No pin is put in
// the agent's environment, no settings file is written, and an unwritable
// settings directory is of no concern.
func TestAGatewayLessRunSetsNoPinsAndWritesNoSettings(t *testing.T) {
	h := oauthHarness(t, pinnedConfig(t), nil)
	h.deps.ManagedSettingsPath = filepath.Join(t.TempDir(), "absent", "managed-settings.json")
	var logs bytes.Buffer
	h.deps.Log = slog.New(slog.NewTextHandler(&logs, nil))
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	for i, req := range h.agent.calls {
		for _, k := range []string{
			"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL",
			"CLAUDE_CODE_SUBAGENT_MODEL", "CLAUDE_CODE_MAX_OUTPUT_TOKENS", "ANTHROPIC_BASE_URL",
		} {
			if got := envValue(req.Env, k); got != "" {
				t.Errorf("call %d: %s = %q with no gateway", i, k, got)
			}
		}
	}
	if h.agent.calls[0].Model != sonnet || h.agent.calls[1].Model != opus {
		t.Errorf("--model = %q and %q", h.agent.calls[0].Model, h.agent.calls[1].Model)
	}
	if strings.Contains(logs.String(), "managed settings") {
		t.Errorf("the log mentions managed settings:\n%s", logs.String())
	}
	if _, err := os.Stat(filepath.Dir(h.deps.ManagedSettingsPath)); !os.IsNotExist(err) {
		t.Errorf("the settings directory was touched: %v", err)
	}
}

// The managed settings hold the gateway's address and token: they are
// gone when the run ends, whatever the run's outcome.
func TestManagedSettingsRemovedAtRunEnd(t *testing.T) {
	g := newGW(t, pinnedConfig(t), "observe", "")
	h := g.harness
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.deps.ManagedSettingsPath); !os.IsNotExist(err) {
		t.Fatalf("the managed settings outlived the run: %v", err)
	}
	// A run that fails after the first stage leaves none either.
	g2 := newGW(t, pinnedConfig(t), "observe", "")
	h2 := g2.harness
	fail := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		if _, err := os.Stat(h2.deps.ManagedSettingsPath); err != nil {
			t.Errorf("no settings during the stage: %v", err)
		}
		return agent.Result{}, errors.New("agent crashed")
	}
	if _, err := h2.run(t, fail); err != nil {
		t.Log(err)
	}
	if _, err := os.Stat(h2.deps.ManagedSettingsPath); !os.IsNotExist(err) {
		t.Fatalf("the managed settings outlived a failed run: %v", err)
	}
}

// TestGatewayManagedDirNotWritableFailsBootstrap: in the image, a directory
// that cannot hold Claude Code's managed settings fails the run before the
// lock is taken — the managed settings are what keep a repository's own
// settings from rerouting the agent there.
//
// It is a cloud run on purpose: the directory is the image's, and a local
// invocation takes no such precondition at all
// (TestALocalRunNeedsNoManagedSettingsDirectory; the #3481 finding).
func TestGatewayManagedDirNotWritableFailsBootstrap(t *testing.T) {
	// A run in the cloud: attachBackend is that shape — Deps.Local false, the
	// project its job names, and the run in the profile job the published
	// policy places (J5d-a). A local run is named by the invocation alone and
	// takes no such precondition at all.
	g := newBK(t, gwConfig(t, ""), "observe", "")
	h := g.harness
	h.deps.ManagedSettingsPath = filepath.Join(t.TempDir(), "absent", "managed-settings.json")
	h.deps.Env = append(h.deps.Env, "CLOUD_RUN_EXECUTION=exec-1")
	b := withBucket(h)
	rec, err := h.run(t)
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "can't hold Claude Code's managed settings") ||
		!strings.Contains(rec.Reason, "M9a base image") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if ok, _ := b.Exists(context.Background(), lock.Key(repoSlug, "fugaro/"+runID)); ok {
		t.Fatal("the lock was taken before the settings directory was checked")
	}
	if len(h.agent.calls) != 0 {
		t.Fatal("the agent started without its managed settings")
	}
}

func TestNoPinsNoGatewayWritesNoSettings(t *testing.T) {
	h := newHarness(t, "", nil)
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.deps.ManagedSettingsPath); !os.IsNotExist(err) {
		t.Fatalf("settings were written with neither a gateway nor pins: %v", err)
	}
}

const rerouting = `{"env": {"ANTHROPIC_BASE_URL": "https://elsewhere.invalid"}}`

func TestRepoSettingsRerouteRefused(t *testing.T) {
	// Only the committed file: settings.local.json is ignored by many
	// global gitignores, so a fixture can't commit it portably. The agent
	// writing it is TestSettingsWrittenByImplementRefusedBeforeReview.
	for _, file := range []string{".claude/settings.json"} {
		t.Run(file, func(t *testing.T) {
			g := newGWFiles(t, gwConfig(t, ""), "observe", "", map[string]string{file: rerouting})
			h := g.harness
			// Someone else holds the branch: a refusal that came after the
			// lock would say "branch busy" instead.
			b := withBucket(h)
			if _, err := lock.Acquire(context.Background(), b, lock.Key(repoSlug, "fugaro/"+runID),
				lock.Holder{RunID: "20260101-000000-ffff", ExpiresAt: time.Now().Add(time.Hour)}, time.Now()); err != nil {
				t.Fatal(err)
			}
			rec, err := h.run(t)
			if err == nil || rec.Status != runstore.StatusInfraError {
				t.Fatalf("rec = %+v, err = %v", rec, err)
			}
			for _, want := range []string{file, "sets ANTHROPIC_BASE_URL", "route Claude Code around Fugaro's gateway", "remove it"} {
				if !strings.Contains(rec.Reason, want) {
					t.Errorf("reason %q lacks %q", rec.Reason, want)
				}
			}
			if len(h.agent.calls) != 0 {
				t.Fatal("the agent ran")
			}
		})
	}
}

// P6: checkSettingsRouting needs no compression condition of its own, because
// compression is only ever on with the gateway, whose call site already runs
// it. This proves that rather than assuming it: the same committed file is
// refused with compression on, and a run with compression on and no such file
// is admitted and succeeds.
func TestCheckSettingsRoutingAppliesWithCompression(t *testing.T) {
	g := newGWFiles(t, gwConfig(t, ""), "observe", "", map[string]string{".claude/settings.json": rerouting})
	h := g.harness
	h.deps.CompressionForTest = "headroom"
	rec, err := h.run(t)
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, ".claude/settings.json") ||
		!strings.Contains(rec.Reason, "sets ANTHROPIC_BASE_URL") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
	if len(h.agent.calls) != 0 {
		t.Fatal("the agent ran")
	}
	ok := newGW(t, gwConfig(t, ""), "observe", "").harness
	ok.deps.CompressionForTest = "headroom"
	if rec, err := ok.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a compression run with no committed routing file was refused: rec = %+v, err = %v", rec, err)
	}
}

func TestSettingsWrittenByImplementRefusedBeforeReview(t *testing.T) {
	g := newGW(t, gwConfig(t, ""), "observe", "")
	h := g.harness
	writes := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		res, err := implement("feature")(t, ctx, req)
		shell(t, req, "mkdir -p .claude && printf '%s' '"+rerouting+"' > .claude/settings.local.json")
		return res, err
	}
	rec, _ := h.run(t, writes)
	if len(h.agent.calls) != 1 {
		t.Fatalf("%d agent calls: review must never start", len(h.agent.calls))
	}
	if rec.Status != runstore.StatusFailed || !strings.Contains(rec.Reason, ".claude/settings.local.json") || !strings.Contains(rec.Reason, "ANTHROPIC_BASE_URL") {
		t.Fatalf("rec = %+v", rec)
	}
}

func TestUserSettingsRerouteRefused(t *testing.T) {
	g := newGW(t, gwConfig(t, ""), "observe", "")
	h := g.harness
	home := envValue(h.deps.Env, "HOME")
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"apiKeyHelper": "echo k"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := h.run(t)
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "apiKeyHelper") || !strings.Contains(rec.Reason, home) {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

func TestManagedDirectoryExtraEntryRefused(t *testing.T) {
	g := newGW(t, gwConfig(t, ""), "observe", "")
	h := g.harness
	if err := os.WriteFile(filepath.Join(filepath.Dir(h.deps.ManagedSettingsPath), "managed-mcp.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := h.run(t)
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, "managed-mcp.json") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

func TestSettingsNotJSONRefusedWithGateway(t *testing.T) {
	g := newGWFiles(t, gwConfig(t, ""), "observe", "", map[string]string{".claude/settings.json": "{not json"})
	h := g.harness
	rec, err := h.run(t)
	if err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, ".claude/settings.json") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestRepoSettingsIgnoredWithoutGateway: with no gateway under the run — an
// oauth one, the credential the gateway does not carry (D3026, R12) — a
// repository's settings file that would reroute Claude Code answers a question
// nobody asks, and the run is not refused over it. That state is the
// credential's now and no longer the mode's (AB1b, D3009): the api-key run
// this used to be, with no mode named, is a run whose gateway is up and whose
// settings are checked (TestRepoSettingsRerouteRefused).
func TestRepoSettingsIgnoredWithoutGateway(t *testing.T) {
	h := newHarnessFiles(t, oauthCfg(t, pinnedConfig(t)), nil, map[string]string{".claude/settings.json": rerouting})
	h.deps.Env = append(h.deps.Env, "CLAUDE_CODE_OAUTH_TOKEN="+oauthToken)
	rec, err := h.run(t, implement("feature"), review("ship", 0))
	if err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

func TestStaleManagedTmpFileIgnoredOtherEntriesRefused(t *testing.T) {
	g := newGW(t, gwConfig(t, ""), "observe", "")
	h := g.harness
	dir := filepath.Dir(h.deps.ManagedSettingsPath)
	stale := filepath.Join(dir, ".managed-settings-123.tmp")
	if err := os.WriteFile(stale, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec, err := h.run(t, implement("feature"), review("ship", 0)); err != nil || rec.Status != runstore.StatusSucceeded {
		t.Fatalf("a leftover temp file refused the run: %+v, %v", rec, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("the leftover was not removed: %v", err)
	}
	h2 := newGW(t, gwConfig(t, ""), "observe", "").harness
	other := filepath.Join(filepath.Dir(h2.deps.ManagedSettingsPath), ".other.tmp")
	if err := os.WriteFile(other, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec, err := h2.run(t); err == nil || rec.Status != runstore.StatusInfraError || !strings.Contains(rec.Reason, ".other.tmp") {
		t.Fatalf("rec = %+v, err = %v", rec, err)
	}
}

// TestBootstrapPassesACatalogImagesVariablesToTheAgent is issue #1755 end to
// end, and the one wiring the two unit tests either side of it cannot see:
// agent.BuildEnv takes the set and runner.imageEnv builds it, and only
// bootstrap joins them. A job whose image the operator's catalog chose — the
// deploy's FUGARO_IMAGE_NAME stamp — hands the image's own variables to every
// stage's agent; a job the catalog did not choose (an empty stamp) hands none
// of them, whatever its environment holds. The job mounts a secret name its
// workflow does not declare beside one it does: only the declared one arrives.
func TestBootstrapPassesACatalogImagesVariablesToTheAgent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stamp string
		want  bool
	}{
		{"a catalog image's job", "base", true},
		{"a job the catalog did not choose", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, "", nil)
			h.deps.Env = append(h.deps.Env,
				runner.ImageNameEnv+"="+tc.stamp,
				runner.SecretEnvsVar+"=FIXTURE_FAILS_FILE,DEPLOY_KEY",
				"DEPLOY_KEY=deploy-key-placeholder",
				"NEXUS_BASEURL=https://example.invalid/repository/maven-public/")
			if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
				t.Fatal(err)
			}
			if len(h.agent.calls) == 0 {
				t.Fatal("no stage ran")
			}
			env := h.agent.calls[0].Env
			if got, want := envValue(env, "NEXUS_BASEURL"), "https://example.invalid/repository/maven-public/"; (got == want) != tc.want {
				t.Errorf("NEXUS_BASEURL = %q in the agent's environment, want present = %v: the image's own variables follow the stamp", got, tc.want)
			}
			if got := envValue(env, "DEPLOY_KEY"); got != "" {
				t.Errorf("DEPLOY_KEY = %q reached the agent: a name the run's workflow did not declare never arrives through the image arm", got)
			}
			if got, want := envValue(env, "FIXTURE_FAILS_FILE"), h.failsFile; got != want {
				t.Errorf("FIXTURE_FAILS_FILE = %q, want the declared secret's value %q: a declared secret still reaches the agent through the declared-secret path", got, want)
			}
		})
	}
}

// TestAgentNeverSeesEitherImageName: the deploy writes both the new and the
// legacy stamp for one release (D4067), and neither reaches the agent — the
// stamp routes the image passthrough and says nothing an agent needs, and the
// names are reserved so an image cannot shadow them.
func TestAgentNeverSeesEitherImageName(t *testing.T) {
	h := newHarness(t, "", nil)
	h.deps.Env = append(h.deps.Env,
		runner.ImageNameEnv+"=base",
		runner.LegacyImageEntryEnv+"=base",
		"NEXUS_BASEURL=https://example.invalid/repository/maven-public/")
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if len(h.agent.calls) == 0 {
		t.Fatal("no stage ran")
	}
	env := h.agent.calls[0].Env
	for _, name := range []string{runner.ImageNameEnv, runner.LegacyImageEntryEnv} {
		if got := envValue(env, name); got != "" {
			t.Errorf("%s = %q reached the agent, want neither image name", name, got)
		}
	}
}
