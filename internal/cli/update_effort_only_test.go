package cli

//fugaro:labels update

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func effortOnly(effort string) config.Engine {
	return config.Engine{Crafts: map[string]config.Craft{config.CraftCoder: {Effort: effort}}}
}

// TestUpdateEffortOnlyEngineSaysModelsKept: the file cannot say whether an
// engine of efforts alone is an edit or another machine's model, so the node's
// models stay and the update names the engine (D5160).
func TestUpdateEffortOnlyEngineSaysModelsKept(t *testing.T) {
	long := strings.Repeat("n", 32)
	held := map[string]any{"crafts": map[string]any{"coder": map[string]any{"model": "claude-opus-5"}}}
	rg := newEffortRig(t)
	rg.node(t, map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": []any{"github/acme/app"},
		"engines": map[string]any{"deep": held, long: held, "whole": held, "capped": held,
			"child": map[string]any{"extends": "whole"},
			// No model to keep: efforts and a strength only.
			"ranked": map[string]any{"strength": 5, "crafts": map[string]any{"coder": map[string]any{"effort": "high"}}},
		},
	})
	rg.e.lc.Engines = config.Engines{
		"deep": effortOnly("high"),
		long:   effortOnly("high"),
		"solo": effortOnly("high"),
		// The publish leaves the engine's output limit out, so it is effort-only.
		"capped": {Crafts: map[string]config.Craft{config.CraftCoder: {Effort: "high", MaxOutputTokens: 1000}}},
		"child":  effortOnly("high"),
		"ranked": effortOnly("high"),
		"whole":  {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "claude-opus-5", Effort: "high"}}},
	}

	out := atTerminal(t, rg.e, "")
	if _, err := initflow.Run(t.Context(), []initflow.Stage{newEffortPublishStage(rg.e)}, rg.e.options()); err != nil {
		t.Fatal(err)
	}

	// The stage reads the node in the preview's Check, then Check, then Apply:
	// the line is drawn once, with no counted repeat after it.
	rg.e.flushWarnRepeats()
	for _, name := range []string{"deep", long, "capped", "child"} {
		line := "engine " + name + " keeps its published models; replace them with `fugaro engines set`"
		if n := strings.Count(out.String(), line); n != 1 || len(line) > 140 {
			t.Errorf("%d lines of %d characters for %s, want one of at most 140:\n%s", n, len(line), name, out.String())
		}
	}
	if n := strings.Count(out.String(), "keeps its published models"); n != 4 {
		t.Errorf("%d engines named, want those with models only:\n%s", n, out.String())
	}
	if strings.Contains(out.String(), "(×") {
		t.Errorf("a repeat was counted:\n%s", out.String())
	}
	raw, _ := rg.nodeRaw(t, rg.e)
	node, ok, err := projectpolicy.Decode(raw)
	if err != nil || !ok {
		t.Fatalf("node does not decode: %v", err)
	}
	if c := node.Engines["deep"].Crafts[config.CraftCoder]; c.Model != "claude-opus-5" || c.Effort != "high" {
		t.Errorf("the node's deep runs coder as %+v, want its model at high", c)
	}
	if _, onNode := node.Engines["solo"]; !onNode {
		t.Fatalf("the stage did not add solo: %s", raw)
	}

	// solo is on the node now with efforts alone: it has no models to keep.
	again := atTerminal(t, rg.e, "")
	if _, err := initflow.Run(t.Context(), []initflow.Stage{newEffortPublishStage(rg.e)}, rg.e.options()); err != nil {
		t.Fatal(err)
	}
	rg.e.flushWarnRepeats()
	if strings.Contains(again.String(), "engine solo") {
		t.Errorf("a second update names solo:\n%s", again.String())
	}
}

// TestEffortStageSkipsAnAddedEngineUnderJSON: an engine the stage would add is
// a new engine, which --json has nobody to confirm (#6835).
func TestEffortStageSkipsAnAddedEngineUnderJSON(t *testing.T) {
	rg := newEffortRig(t)
	rg.e.lc.Crafts.Coder.Effort = ""
	rg.e.lc.Engines = config.Engines{"solo": effortOnly("high")}
	atTerminal(t, rg.e, "")
	if rg.e.r.cmd.Flags().Lookup("json") == nil {
		rg.e.r.cmd.Flags().Bool("json", false, "")
	}
	if err := rg.e.r.cmd.Flags().Set("json", "true"); err != nil {
		t.Fatal(err)
	}

	res, err := initflow.Run(t.Context(), []initflow.Stage{newEffortPublishStage(rg.e)}, rg.e.options())
	if err != nil {
		t.Fatal(err)
	}
	if rg.nodeWrites() != 0 {
		t.Fatalf("%d node writes under --json, want none", rg.nodeWrites())
	}
	if said := fmt.Sprintf("%+v", res.Stages); !strings.Contains(said, "a new engine") || !strings.Contains(said, "needs a terminal") {
		t.Errorf("the skip does not name the new engine: %s", said)
	}

	if err := rg.e.r.cmd.Flags().Set("json", "false"); err != nil {
		t.Fatal(err)
	}
	rg.run(t)
	raw, _ := rg.nodeRaw(t, rg.e)
	if node, ok, err := projectpolicy.Decode(raw); err != nil || !ok || node.Engines["solo"].Crafts[config.CraftCoder].Effort != "high" {
		t.Errorf("at a terminal the engine is not added (%v): %s", err, raw)
	}
}
