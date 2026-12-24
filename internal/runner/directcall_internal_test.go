package runner

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestDirectCallSideStage: the selector's call runs beside a live stage with
// its own credential, adds its money to the run's totals, and leaves the live
// stage's report alone.
func TestDirectCallSideStage(t *testing.T) {
	const model = "claude-haiku-4-5"
	_, up := anthropicfake.New(t, anthropicfake.MessageOK(model, pricing.Usage{Input: 1000, Output: 40}))
	gw, err := gateway.Start(context.Background(), gateway.Options{
		Upstream: gateway.Upstream{Kind: "anthropic", BaseURL: up.URL, APIKey: "k"},
		Prices:   pricing.Embedded(),
		Mode:     gateway.Observe,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close(context.Background()) })
	gw.BeginStage(gateway.Stage{Name: "implement", Model: "claude-sonnet-5-5"})
	live := &gateway.StageReport{}
	r := &run{cfg: &config.Config{}, rawAuth: "api-key", d: Deps{Local: true, Log: slog.New(slog.DiscardHandler)},
		gw: gw, gwAgent: &agent.Gateway{BaseURL: gw.URL(), Token: gw.Token()},
		modelBy: map[string]pricing.Micros{}, routeBy: map[string]pricing.Micros{}, lastStage: live}

	answer, err := r.DirectCall(context.Background(), selectorStage, StepCall{Model: model, Prompt: "pick", MaxTokens: 64})
	if err != nil || answer.Text == "" {
		t.Fatalf("answer = %+v, err = %v", answer, err)
	}
	if r.lastStage != live {
		t.Fatal("the side call replaced the live stage's report")
	}
	if r.gwUsed <= 0 || r.gwUsed != gw.Ledger().Used || r.modelBy[model] != r.gwUsed {
		t.Fatalf("run totals %d, by model %v, ledger %d", r.gwUsed, r.modelBy, gw.Ledger().Used)
	}
	if rep := gw.EndStage(); rep.Calls != 0 {
		t.Fatalf("the live stage counted the side call: %+v", rep)
	}
}

// TestDirectCallSelectorCraft: the selector's craft sets the call's output
// limit and effort.
func TestDirectCallSelectorCraft(t *testing.T) {
	const model = "claude-sonnet-5-5"
	fake, up := anthropicfake.New(t, anthropicfake.MessageOK(model, pricing.Usage{Input: 1000, Output: 40}))
	gw, err := gateway.Start(context.Background(), gateway.Options{
		Upstream: gateway.Upstream{Kind: "anthropic", BaseURL: up.URL, APIKey: "k"},
		Prices:   pricing.Embedded(),
		Mode:     gateway.Observe,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close(context.Background()) })
	r := &run{cfg: &config.Config{}, spec: &task.Spec{}, rawAuth: "api-key", d: Deps{Local: true, Log: slog.New(slog.DiscardHandler)},
		gw: gw, gwAgent: &agent.Gateway{BaseURL: gw.URL(), Token: gw.Token()},
		modelBy: map[string]pricing.Micros{}, routeBy: map[string]pricing.Micros{}}
	r.pools.crafts = map[string]craft.Effective{config.CraftTestSelector: {MaxOutput: 1234, Effort: "low"}}

	answer, err := r.DirectCall(context.Background(), selectorStage, StepCall{Model: model, Prompt: "pick", MaxTokens: 64})
	if err != nil || answer.USD <= 0 {
		t.Fatalf("answer = %+v, err = %v", answer, err)
	}
	var body struct {
		MaxTokens    int64 `json:"max_tokens"`
		OutputConfig struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
	}
	if err := json.Unmarshal(fake.Body(0), &body); err != nil || body.MaxTokens != 1234 || body.OutputConfig.Effort != "low" {
		t.Fatalf("request = %s (%v)", fake.Body(0), err)
	}
}
