package runner_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// TestAProviderStageCarriesNoClaudeCodeCap is the live failure of 2026-11-28:
// a coder on the DeepSeek route (deepseek/deepseek-v4.1-flash through
// OpenRouter) ran its implement stages to error_max_budget_usd at $0.77 to
// $2.30 of real spend and no test run at all. `--max-budget-usd`
// (agent.max_budget_usd) is Claude Code's own accounting, computed from
// Anthropic's price list, which prices a non-Anthropic model at Sonnet-like
// rates — some twenty-five times the gateway's DeepSeek price — so the figure
// the stage was really given was a fraction of what the flag said. A stage the
// gateway prices itself (a provider route) therefore carries no figure at all:
// what bounds it is the gateway's own cap, which refuses the call that would
// pass it. A Claude stage keeps the flag exactly as it was, since for a Claude
// model that figure is accurate.
func TestAProviderStageCarriesNoClaudeCodeCap(t *testing.T) {
	t.Run("a provider coder's stage carries none, a Claude stage keeps it", func(t *testing.T) {
		g := providerRun(t, providerPinned(t), "enforce", "50", nil, "acme/app")
		var coder, reviewer float64
		rec, err := g.run(t,
			capSeen(&coder, implement("feature")),
			capSeen(&reviewer, review("ship", 0)),
		)
		if err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		if coder != 0 {
			t.Errorf("the provider coder stage ran with --max-budget-usd %v, want no figure: Claude Code prices this model about 25 times too high, and the gateway's cap is what bounds it", coder)
		}
		if reviewer != 25 {
			t.Errorf("the Claude review stage ran with --max-budget-usd %v, want the configured 25: a Claude model's own figure is accurate", reviewer)
		}
	})

	// The mixed run, with no stage-scoped account: the coder is the provider's
	// and the background resolves to it (config.EffectiveBackground, no
	// models.background pin), so the run is a provider's on the coder's side and
	// Claude's on the reviewer's. The reviewer's own model is what its calls run
	// on, so the figure stays accurate there and the stage keeps it.
	t.Run("a Claude reviewer of a mixed run keeps the figure", func(t *testing.T) {
		cfg := strings.Replace(providerPinned(t), ", background: "+haiku, "", 1)
		if cfg == providerPinned(t) {
			t.Fatal("the fixture pins no background model")
		}
		g := providerRun(t, cfg, "enforce", "50", nil, "acme/app")
		var coder, reviewer float64
		rec, err := g.run(t,
			capSeen(&coder, implement("feature")),
			capSeen(&reviewer, review("ship", 0)),
		)
		if err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		if coder != 0 {
			t.Errorf("the provider coder stage ran with --max-budget-usd %v, want no figure", coder)
		}
		if reviewer != 25 {
			t.Errorf("the Claude review stage of a mixed run ran with --max-budget-usd %v, want the configured 25: its own calls are Anthropic's, whatever the run's background pin says", reviewer)
		}
	})

	t.Run("a Claude coder keeps the figure", func(t *testing.T) {
		g := newGW(t, gwConfig(t, ""), "enforce", "50")
		var coder, reviewer float64
		rec, err := g.run(t,
			capSeen(&coder, implement("feature")),
			capSeen(&reviewer, review("ship", 0)),
		)
		if err != nil || rec.Status != runstore.StatusSucceeded {
			t.Fatalf("rec = %+v, err = %v", rec, err)
		}
		if coder != 25 || reviewer != 25 {
			t.Errorf("a run on Claude's own models ran its stages with --max-budget-usd %v and %v, want the configured 25 each", coder, reviewer)
		}
	})

	t.Run("the gateway's cap still stops it", func(t *testing.T) {
		// A cap no call can fit: the gateway refuses the coder's one call and
		// halts the run, which is the whole of what bounds a stage without a
		// figure of its own.
		g := providerRun(t, providerPinned(t), "enforce", "0.00001", nil, "acme/app")
		var coder float64
		var status int
		posted := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			coder = req.MaxBudgetUSD
			status, _ = post(t, req, deepseek, 4000)
			return implement("feature")(t, ctx, req)
		}
		rec, err := g.run(t, posted)
		if err != nil {
			t.Fatal(err)
		}
		if coder != 0 {
			t.Errorf("the coder stage ran with --max-budget-usd %v, want none", coder)
		}
		if status != 403 {
			t.Fatalf("the call past the run's cap was answered %d, want the gateway's 403", status)
		}
		if rec.Status != runstore.StatusHalted || rec.Halt == nil || rec.Halt.Reason != runstore.HaltRunCap {
			t.Fatalf("rec = %+v, want the run halted on its per-run cap", rec)
		}
		if g.compat.Count() != 0 {
			t.Errorf("the provider's upstream saw %d calls: a refused call is never forwarded", g.compat.Count())
		}
	})
}

// TestAProviderStageResumesPastItsOwnFigure (rule 2, yieldBudgetFloor): the
// figure a stage the gateway prices carries is not one Claude Code ever sees
// (stageFlagUSD), so it cannot be what ends the stage when a message stops it.
// The run has spent more than the file's own agent.max_budget_usd in real
// dollars and the stage goes on: the gateway's cap, not that figure, is what
// bounds every segment of it.
func TestAProviderStageResumesPastItsOwnFigure(t *testing.T) {
	const fig = 0.00005 // the stage's own figure, in real dollars
	cfg := strings.Replace(providerPinned(t), "  review_rounds: 2\n", "  review_rounds: 2\n  max_budget_usd: 0.00005\n", 1)
	if cfg == providerPinned(t) {
		t.Fatal("the fixture has no review_rounds line")
	}
	g := providerRun(t, cfg, "enforce", "50", []anthropicfake.Reply{
		anthropicfake.MessageOK(deepseek, pricing.Usage{Output: 4096}),
	}, "acme/app")
	g.messagesOn()
	var first, resumed float64
	stop := func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		first = req.MaxBudgetUSD
		// The segment's real dollars, off the gateway's own ledger: one call
		// on the provider's route costs more than the file's figure, which is
		// what the floor below would have read.
		if status, body := post(t, req, deepseek, 4096); status != 200 {
			t.Fatalf("the coder's call on the provider's route was answered %d: %s", status, body)
		}
		g.tellFlag(t, runID, "use the helper", runmsg.FlagNow)
		if req.Yield == nil {
			t.Fatal("the coder stage was given no yield request")
		}
		select {
		case <-req.Yield.Ask:
		case <-ctx.Done():
			t.Fatal("the stage ended before a message stopped it")
		case <-time.After(10 * time.Second):
			t.Fatal("the message never stopped the stage")
		}
		return agent.Result{Yielded: true, YieldReason: agent.YieldAtQuietPoint, SessionID: req.SessionID}, nil
	}
	rec, err := g.run(t,
		stop,
		func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
			resumed = req.MaxBudgetUSD
			return implement("feature")(t, ctx, req)
		},
		review("ship", 0),
	)
	if err != nil {
		t.Fatal(err)
	}
	if first != 0 || resumed != 0 {
		t.Errorf("the stopped segment ran with --max-budget-usd %v and the resumed one with %v, want no figure on either", first, resumed)
	}
	if rec.CostUSD <= fig {
		t.Fatalf("the segment spent %v, and the case is about a stage past the file's own figure of %v", rec.CostUSD, fig)
	}
	if got := stageNames(rec); !eq(got, "implement", "implement", "review") {
		t.Fatalf("the run's stages are %v, want the stopped stage, the segment resumed past its figure, and the review", got)
	}
}

// capSeen is a step that records the figure the stage was launched with, then
// answers as wrap does.
func capSeen(into *float64, wrap step) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		*into = req.MaxBudgetUSD
		return wrap(t, ctx, req)
	}
}
