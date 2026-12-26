package cli

//fugaro:labels project,update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

const enginesTieRoutingYAML = `
model_routing:
  - match: deepseek/*
    chain:
      - {kind: provider, provider: openrouter}
`

func tieEngine(strength int) map[string]any {
	return map[string]any{"strength": strength, "crafts": map[string]any{"coder": map[string]any{"model": "deepseek/model-a"}}}
}

// TestUpdateRefusesAStrengthTieTheMergeAdds: the file is valid alone and so is
// the node, so only the merge can see the tie, and a tie leaves the ladder no
// order to pick by (D5170).
func TestUpdateRefusesAStrengthTieTheMergeAdds(t *testing.T) {
	r := newConvergeRig(t, v3Node(map[string]any{"engines": map[string]any{"a": tieEngine(1)}}))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, "\nengines:\n  b:\n    strength: 1\n    crafts:\n      coder: {model: deepseek/model-a}\n"+enginesTieRoutingYAML)
	registerInstallation(t, r.initRig)

	out, err := convergeUpdateErr(t, r)
	if err == nil {
		t.Fatalf("the update published a catalog with a strength tie:\n%s", out)
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("the refusal exits %d, want a user error: %v", ExitCode(err), err)
	}
	for _, want := range []string{"engines.b.strength", "fugaro engines set b", "nothing written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if got := convergeNode(t, r).Engines; len(got) != 1 || got["b"].Strength != nil {
		t.Errorf("the refused update wrote engines onto the node: %+v", got)
	}
}

// TestUpdateNamesATieTheNodeAlreadyHolds: a tie this file did not make is not
// this update's to refuse, or one teammate's mistake would stop every machine.
func TestUpdateNamesATieTheNodeAlreadyHolds(t *testing.T) {
	r := newConvergeRig(t, v3Node(map[string]any{"engines": map[string]any{"a": tieEngine(1), "b": tieEngine(1)}}))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, "\nengines:\n  c:\n    strength: 2\n    crafts:\n      coder: {model: deepseek/model-a}\n"+enginesTieRoutingYAML)
	registerInstallation(t, r.initRig)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Engines; len(got) != 3 {
		t.Errorf("the update did not publish the rest of the catalog: %+v", got)
	}
	if n := strings.Count(out, "engines.b.strength"); n != 1 {
		t.Errorf("the tie the node holds is named %d times, want once:\n%s", n, out)
	}
}

// TestEngineProblemLineKeepsTheFixWithinTheCap: two 32-character names fill
// the validator's own sentence, and the fix is what must survive the cut.
func TestEngineProblemLineKeepsTheFixWithinTheCap(t *testing.T) {
	useSelf(t)
	long := strings.Repeat("n", 32)
	for _, tail := range []string{enginesNothingWritten, enginesAlreadyPublished} {
		line := engineProblemLine(config.Problem{
			Path:    "engines." + long + ".strength",
			Message: "engines " + long + " and " + long + " share strength 10: give one another strength",
		}, tail)
		if len(line) > 140 || !strings.Contains(line, "fugaro engines set "+long) || !strings.HasSuffix(line, tail) {
			t.Errorf("%d characters, want the engine and the fix within 140: %s", len(line), line)
		}
	}
}
