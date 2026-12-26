package cli

//fugaro:labels project,update

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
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
		"a tie the merge adds":    {tie, config.Engines{a: tie[a]}, b},
		"a tie the node holds":    {tie, tie, b},
		"a chain the child adds":  {chained, config.Engines{a: {Extends: c}, c: {}}, b},
		"a chain the parent adds": {chained, config.Engines{a: {}, b: {Extends: a}, c: {}}, a},
		"a chain the node holds":  {chained, chained, a},
		"a chain the node holds, its base moved": {
			config.Engines{a: {Extends: c}, b: {Extends: a}, c: {}},
			config.Engines{a: {Extends: "d"}, b: {Extends: a}, "d": {}}, a},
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
// The rig's project file never merges (its loopback database is no URL a
// published document may carry), so this is also the machine with no merge to
// plan on: its stale b is still refused.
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

// TestPolicyPlanTakesATeammatesStrengths: the teammate added a at 1 and moved
// b to 2 while this machine still holds b at 1. The plan made before the
// project file's merge is written reads the merged engines, so the stale b
// meets no tie, and the run's own config is not edited by a check.
func TestPolicyPlanTakesATeammatesStrengths(t *testing.T) {
	engines := func(strengths map[string]int) config.Engines {
		out := config.Engines{}
		for name, s := range strengths {
			out[name] = config.Engine{Strength: &s, Crafts: map[string]config.Craft{"coder": {Model: "claude-opus-5"}}}
		}
		return out
	}
	lc := parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\n"))
	lc.Engines = engines(map[string]int{"b": 1})
	theirs := *lc
	theirs.Engines = engines(map[string]int{"a": 1, "b": 2})
	if theirs.RegistryHost == "" {
		var err error
		if theirs.RegistryHost, err = infra.RegistryHost(&theirs); err != nil {
			t.Fatal(err)
		}
	}
	node := &projectpolicy.Policy{Engines: theirs.Engines}
	judge := func(from *localcfg.Config) (config.Engines, error) {
		cat, pick := publishedEngines(from, node)
		_, err := mergedEngineProblems(&projectpolicy.Policy{Engines: cat, Engine: pick}, node)
		return cat, err
	}

	if _, err := judge(withMergedEngines(lc, nil)); err == nil {
		t.Error("with no merge to plan on, the stale b at 1 beside a at 1 is not refused")
	}
	plan := withMergedEngines(lc, projectDocOf(t, &theirs))
	cat, err := judge(plan)
	if err != nil {
		t.Fatalf("the plan on the merged engines is refused: %v", err)
	}
	if jsonText(cat) != jsonText(node.Engines) {
		t.Errorf("the plan would publish %s, want the node's engines left as they are", jsonText(cat))
	}
	if plan == lc || len(lc.Engines) != 1 || *lc.Engines["b"].Strength != 1 {
		t.Errorf("the plan edited the run's own config: %s", jsonText(lc.Engines))
	}
}

// TestPolicyPlanTakesNoMergeInAnAgentSession: an agent's session publishes no
// project file, so it has no merge to plan on and plans as it always did.
func TestPolicyPlanTakesNoMergeInAnAgentSession(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	lc := parseLocalConfigBytes(t, []byte("version: 1\nname: aurora\ngcp_project: proj-1234\nregion: us-east5\nruns_bucket: fugaro-runs-proj-1234\n"))
	s := &policyMigrateStage{e: &initEngine{lc: lc, r: &initRun{o: &initOptions{}}}}
	if merged := s.mergedBeforePublish(context.Background()); merged != nil {
		t.Errorf("an agent's session took a merge to plan on:\n%s", merged)
	}
}
