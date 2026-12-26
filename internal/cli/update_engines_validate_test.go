package cli

//fugaro:labels project,update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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
	for _, want := range []string{"engines a and b share strength 1", "fugaro engines set b", "nothing written"} {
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
	if n := strings.Count(out, "engines a and b share strength 1"); n != 1 {
		t.Errorf("the tie the node holds is named %d times, want once:\n%s", n, out)
	}
}

// TestMergedEngineProblemsKeepTheFixWithinTheCap: two 32-character names fill
// the sentence, and the fix is what must survive the cut.
func TestMergedEngineProblemsKeepTheFixWithinTheCap(t *testing.T) {
	useSelf(t)
	a, b, c := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	big := 1000000
	tie := config.Engines{a: {Strength: &big}, b: {Strength: &big}}
	chain := config.Engines{a: {}, b: {Extends: a}, c: {Extends: b}}
	chained := config.Engines{a: {Extends: c}, b: {Extends: a}, c: {}}
	for name, tc := range map[string]struct {
		merged, node config.Engines
		fix          string
	}{
		"a tie the merge adds":     {tie, config.Engines{a: tie[a]}, b},
		"a tie the node holds":     {tie, tie, b},
		"a chain the child adds":   {chained, config.Engines{a: {Extends: c}, c: {}}, b},
		"a chain the parent adds":  {chained, config.Engines{a: {}, b: {Extends: a}, c: {}}, a},
		"a chain the node holds":   {chained, chained, a},
		"a chain a new child adds": {chain, config.Engines{a: {}, b: {Extends: a}}, c},
	} {
		line, err := mergedEngineProblems(&projectpolicy.Policy{Engines: tc.merged}, &projectpolicy.Policy{Engines: tc.node})
		if err != nil {
			line = err.Error()
		}
		if added := strings.Contains(name, "adds"); added != (err != nil) {
			t.Errorf("%s: refused = %v, want %v: %s", name, err != nil, added, line)
		}
		if len(line) > 140 || !strings.Contains(line, "fugaro engines set "+tc.fix) {
			t.Errorf("%s: %d characters, want the fix for %.1s within 140: %s", name, len(line), tc.fix, line)
		}
	}
}

// TestUpdatePublishesAPickBeforeItsEffortOnlyEngine: under the effort hold the
// policy stage publishes a pick or an extends before the effort stage adds the
// engine it names (D5095), so a name the catalog lacks is not this check's.
func TestUpdatePublishesAPickBeforeItsEffortOnlyEngine(t *testing.T) {
	for name, yaml := range map[string]string{
		"a default": "\nengines:\n  deep:\n    crafts:\n      coder: {effort: high}\nengine:\n  default: deep\n",
		"an extends": "\nengines:\n  deep:\n    crafts:\n      coder: {effort: high}\n" +
			"  wide:\n    extends: deep\n    crafts:\n      coder: {model: deepseek/model-a}\n" + enginesTieRoutingYAML,
	} {
		t.Run(name, func(t *testing.T) {
			r := newConvergeRig(t, v3Node(nil))
			r.appendConfig(t, enginesConvergeProvidersYAML)
			r.appendConfig(t, yaml)
			registerInstallation(t, r.initRig)

			convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

			if _, ok := convergeNode(t, r).Engines["deep"]; !ok {
				t.Errorf("the update did not publish deep:\n%s", nodeJSONOf(t, r))
			}
		})
	}
}

// TestUpdatePastADanglingPickOnTheNode: a pick the node holds for an engine it
// lacks was never refused here, and adding an unrelated engine must not start.
func TestUpdatePastADanglingPickOnTheNode(t *testing.T) {
	r := newConvergeRig(t, v3Node(map[string]any{"engine": map[string]any{"default": "gone"}}))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, "\nengines:\n  c:\n    crafts:\n      coder: {model: deepseek/model-a}\n"+enginesTieRoutingYAML)
	registerInstallation(t, r.initRig)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if _, ok := convergeNode(t, r).Engines["c"]; !ok {
		t.Errorf("the update did not publish c:\n%s", out)
	}
	if strings.Contains(out, enginesAlreadyPublished) {
		t.Errorf("the dangling pick is named as a held problem:\n%s", out)
	}
}

// TestUpdateKeepsAThreeWayTieTheNodeHolds: changing one engine of a tie the
// node already holds adds no tie.
func TestUpdateKeepsAThreeWayTieTheNodeHolds(t *testing.T) {
	r := newConvergeRig(t, v3Node(map[string]any{"engines": map[string]any{"a": tieEngine(1), "b": tieEngine(1), "c": tieEngine(1)}}))
	r.appendConfig(t, enginesConvergeProvidersYAML)
	r.appendConfig(t, "\nengines:\n  b:\n    description: changed\n    strength: 1\n    crafts:\n      coder: {model: deepseek/model-a}\n"+enginesTieRoutingYAML)
	registerInstallation(t, r.initRig)

	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if got := convergeNode(t, r).Engines["b"].Description; got != "changed" {
		t.Errorf("b's description is %q after the update, want the file's", got)
	}
}

const enginesBehindLocalYAML = "\nengines:\n  b:\n    strength: 1\n    crafts:\n      coder: {model: deepseek/model-a}\n"

// TestUpdateBehindRefusesAStrengthTieTheMergeAdds: a file behind the node
// lands its engines by a patch, which is a second place the merge is written.
func TestUpdateBehindRefusesAStrengthTieTheMergeAdds(t *testing.T) {
	r := newEnginesMoveRig(t, enginesBehindLocalYAML)
	r.staleMachine(t, func(node map[string]any) {
		node["engines"] = map[string]any{"a": tieEngine(1), "b": tieEngine(2)}
	})
	before := nodeJSONOf(t, r.conv)

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("the update patched a strength tie onto the node:\n%s", out+errOut)
	}
	for _, want := range []string{"engines a and b share strength 1", "fugaro engines set b", "nothing written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if after := nodeJSONOf(t, r.conv); after != before {
		t.Errorf("the refused update changed the node:\n%s\nwas\n%s", after, before)
	}
}

// TestUpdateBehindNamesATieTheNodeAlreadyHolds: the patch's half of D5170's
// second sentence.
func TestUpdateBehindNamesATieTheNodeAlreadyHolds(t *testing.T) {
	r := newEnginesMoveRig(t, enginesBehindLocalYAML)
	r.staleMachine(t, func(node map[string]any) {
		node["engines"] = map[string]any{"a": tieEngine(3), "c": tieEngine(3), "b": tieEngine(2)}
	})

	all := r.update(t)

	if n := strings.Count(all, "engines a and c share strength 3"); n != 1 {
		t.Errorf("the tie the node holds is named %d times, want once:\n%s", n, all)
	}
	if got := convergeNode(t, r.conv).Engines["b"].Strength; got == nil || *got != 1 {
		t.Errorf("b's strength on the node is %v, want the file's 1", got)
	}
}
