package cli

//fugaro:labels project,update

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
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
		line, err := mergedEngineProblems(&projectpolicy.Policy{Engines: tc.merged}, &projectpolicy.Policy{Engines: tc.node}, nil)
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
// second sentence. The node lacks b, so the patch still writes: a b the node
// held with another value would stand there on this rig (D5158).
func TestUpdateBehindNamesATieTheNodeAlreadyHolds(t *testing.T) {
	r := newEnginesMoveRig(t, enginesBehindLocalYAML)
	r.staleMachine(t, func(node map[string]any) {
		node["engines"] = map[string]any{"a": tieEngine(3), "c": tieEngine(3)}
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
		_, err := mergedEngineProblems(&projectpolicy.Policy{Engines: cat, Engine: pick}, node, nil)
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

const enginesTeammateLocalYAML = "\nengines:\n  b:\n    strength: 1\n    crafts:\n      coder: {model: claude-opus-5, effort: low}\n"

// newEnginesTeammateRig is a converge rig whose project file really merges:
// the config names the database a published document may carry, and the
// requests are carried to the fake (carryToFake). Its update has run twice.
func newEnginesTeammateRig(t *testing.T) *enginesMoveRig {
	t.Helper()
	r := newEnginesMoveRig(t, enginesTeammateLocalYAML)
	base, err := url.Parse(r.conv.db.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	was := "rtdb_url: " + r.conv.db.URL
	cfg := string(readJoined(t, r.cfg))
	if !strings.Contains(cfg, was) {
		t.Fatalf("the rig's config does not name its database as %q:\n%s", was, cfg)
	}
	cfg = strings.Replace(cfg, was, "rtdb_url: \"https://"+initProject+"-default-rtdb.firebaseio.com\", token_signer: \"fugaro-token-signer@"+initProject+".iam.gserviceaccount.com\"", 1)
	if err := localcfg.WriteConfigFile(r.cfg, []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	r.update(t)
	r.update(t)
	if _, _, err := r.bucket.Read(context.Background(), infra.ProjectConfigObject); err != nil {
		t.Fatalf("the rig's update published no project file, so nothing here would merge: %v", err)
	}
	return r
}

// teammate publishes engines from another machine: the bucket's project file
// and the node both hold them, and this machine's file does not.
func (r *enginesMoveRig) teammate(t *testing.T, engines map[string]any) {
	t.Helper()
	var cat config.Engines
	if err := json.Unmarshal([]byte(jsonText(engines)), &cat); err != nil {
		t.Fatal(err)
	}
	r.publishProjectWith(t, func(lc *localcfg.Config) { lc.Engines = cat }, "")
	var node map[string]any
	if err := json.Unmarshal([]byte(nodeJSONOf(t, r.conv)), &node); err != nil {
		t.Fatal(err)
	}
	node["engines"] = engines
	r.conv.db.Set(projectpolicy.PathShared(), node)
}

func teammateB(effort string) map[string]any {
	return map[string]any{"strength": 2, "crafts": map[string]any{"coder": map[string]any{"model": "claude-opus-5", "effort": effort}}}
}

// wantTeammateB: the node and this machine's file both hold the teammate's b.
func (r *enginesMoveRig) wantTeammateB(t *testing.T, effort, all string) {
	t.Helper()
	for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
		b := engines["b"]
		if b.Strength == nil || *b.Strength != 2 || b.Crafts["coder"].Effort != effort {
			t.Errorf("%s holds b as %s after the update, want strength 2 and effort %s:\n%s", where, jsonText(b), effort, all)
		}
	}
}

// TestUpdateTakesATeammatesRenumbering: the teammate added a at 1 and moved b
// to 2 while this machine still holds b at 1. Planned on this machine's own
// engines the update would refuse a tie nobody published (D5170).
func TestUpdateTakesATeammatesRenumbering(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.teammate(t, map[string]any{"a": tieEngine(1), "b": teammateB("low")})

	all := r.update(t)

	r.wantTeammateB(t, "low", all)
	for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
		if a := engines["a"]; a.Strength == nil || *a.Strength != 1 {
			t.Errorf("%s holds a as %s after the update, want the teammate's strength 1", where, jsonText(a))
		}
	}
}

// TestUpdateKeepsATeammatesEffortItPlannedOn: the plan made on the merged
// engines finds the node as it should be, and this machine's file is still the
// old one. The stage must still take the merge, or the effort stage publishes
// this machine's old effort over the teammate's.
func TestUpdateKeepsATeammatesEffortItPlannedOn(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.teammate(t, map[string]any{"a": tieEngine(1), "b": teammateB("high")})
	lc := r.local(t)
	_, db, err := budgetDBFor(context.Background(), lc)
	if err != nil {
		t.Fatal(err)
	}
	etag, _, _, err := readPolicyNode(context.Background(), db, lc)
	if err != nil {
		t.Fatal(err)
	}
	// The node's generation recorded, so only the engines say the file is old.
	if err := localcfg.WriteConfigFile(r.cfg, []byte(strings.Replace(string(readJoined(t, r.cfg)), lc.PolicyGeneration, etag, 1))); err != nil {
		t.Fatal(err)
	}

	all := r.update(t)

	r.wantTeammateB(t, "high", all)
	if again := r.update(t); strings.Contains(again, "the project config has changes to publish or take") {
		t.Errorf("the merge is still owed after the update that took it:\n%s", again)
	}
}

// TestUpdatePastATeammatesEngineOnlyInTheProjectFile: the bucket's project
// file is ahead of the node by an engine and the routing entry it needs. This
// machine's own config is a plan the node takes, so the teammate's engine is
// never judged against this machine's routing table, which has no entry for it.
func TestUpdatePastATeammatesEngineOnlyInTheProjectFile(t *testing.T) {
	r := newEnginesTeammateRig(t)
	five := 5
	r.publishProjectWith(t, func(lc *localcfg.Config) {
		lc.Engines["n"] = config.Engine{Strength: &five, Crafts: map[string]config.Craft{"coder": {Model: "qwen/model-q"}}}
		p := lc.Providers["openrouter"]
		p.Models = append(slices.Clone(p.Models), "qwen/*")
		lc.Providers["openrouter"] = p
		lc.ModelRouting = append(slices.Clone(lc.ModelRouting),
			routing.Entry{Match: "qwen/*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter"}}})
	}, "")

	r.update(t)
	r.update(t)
}

// TestUpdateRefusesATieTheMergeDoesNotCure: this machine's b at 1 meets the
// teammate's a on the node, and the project file that moved b away brings x at
// 1. Both plans are refused, and the tie named is the merged one: the apply
// takes the merge before it writes, so b is no longer the engine to change.
func TestUpdateRefusesATieTheMergeDoesNotCure(t *testing.T) {
	r := newEnginesTeammateRig(t)
	r.teammate(t, map[string]any{"a": tieEngine(1), "b": teammateB("low")})
	var theirs config.Engines
	if err := json.Unmarshal([]byte(jsonText(map[string]any{"x": tieEngine(1), "b": tieEngine(3)})), &theirs); err != nil {
		t.Fatal(err)
	}
	r.publishProjectWith(t, func(lc *localcfg.Config) { lc.Engines = theirs }, "")
	before := nodeJSONOf(t, r.conv)

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	if err == nil {
		t.Fatalf("the update went past a tie in both its own engines and the merged ones:\n%s", out+errOut)
	}
	for _, want := range []string{"engines a and x share strength 1", "fugaro engines set x", "nothing written"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if after := nodeJSONOf(t, r.conv); after != before {
		t.Errorf("the refused update changed the node:\n%s\nwas\n%s", after, before)
	}
}

// TestUpdateKeepsATeammatesEffortWithAHeldPool: a held pool leaves the first
// plan nothing to write, and the policy stage must still read the merged
// engines (#6913).
func TestUpdateKeepsATeammatesEffortWithAHeldPool(t *testing.T) {
	r := newEnginesTeammateRig(t)
	cfg := string(readJoined(t, r.cfg)) + "\npools:\n  - { name: fresh, owner: o@example.com }\n"
	if err := localcfg.WriteConfigFile(r.cfg, []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	r.update(t)
	r.teammate(t, map[string]any{"a": tieEngine(1), "b": teammateB("high")})
	// The update published the pool: off the node again, it is held.
	var node map[string]any
	if err := json.Unmarshal([]byte(nodeJSONOf(t, r.conv)), &node); err != nil {
		t.Fatal(err)
	}
	delete(node, "craft_pools")
	r.conv.db.Set(projectpolicy.PathShared(), node)
	lc := r.local(t)
	_, db, err := budgetDBFor(context.Background(), lc)
	if err != nil {
		t.Fatal(err)
	}
	etag, _, _, err := readPolicyNode(context.Background(), db, lc)
	if err != nil {
		t.Fatal(err)
	}
	if err := localcfg.WriteConfigFile(r.cfg, []byte(strings.Replace(string(readJoined(t, r.cfg)), lc.PolicyGeneration, etag, 1))); err != nil {
		t.Fatal(err)
	}

	lc = r.local(t)
	cmd := NewRootCmd()
	cmd.SetOut(&syncBuf{})
	cmd.SetErr(&syncBuf{})
	run := newInitRun(cmd, &initOptions{door: updateDoor.name})
	run.setProject(lc)
	s := newPolicyMigrateStage(&initEngine{r: run, lc: lc, path: r.cfg})
	if _, err := s.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !s.plannedOnMerge {
		t.Error("the plan did not read the merged engines")
	}
}

// TestMergedTieNamesTheRemovalOfAnEngineTheFileLacks: a rename made by hand
// records no removal, so the old name on the node ties the new one, and
// changing a strength is not what the person meant (#6911). The removal is a
// condition in words: the engine may be a teammate's.
func TestMergedTieNamesTheRemovalOfAnEngineTheFileLacks(t *testing.T) {
	useSelf(t)
	one := 1
	at := config.Engine{Strength: &one}
	long, other := strings.Repeat("n", 32), strings.Repeat("o", 32)
	mid, mid2 := strings.Repeat("n", 28), strings.Repeat("o", 28)
	const plain = "engines new and old share strength 1: change one with fugaro engines set new (nothing written)"
	for name, tc := range map[string]struct {
		merged, node config.Engines
		lc           *localcfg.Config
		want         string
	}{
		"the file lacks the node's engine": {
			config.Engines{"new": at, "old": at}, config.Engines{"old": at}, &localcfg.Config{Engines: config.Engines{"new": at}},
			"engines new and old share strength 1: change one with fugaro engines set new; if renamed, fugaro engines rm old (nothing written)"},
		"two names the full line cannot hold": {
			config.Engines{mid: at, mid2: at}, config.Engines{mid2: at}, &localcfg.Config{Engines: config.Engines{mid: at}},
			"strength tie: fugaro engines set " + mid + "; if renamed, fugaro engines rm " + mid2 + " (nothing written)"},
		"two names of 32 characters": {
			config.Engines{long: at, other: at}, config.Engines{other: at}, &localcfg.Config{Engines: config.Engines{long: at}},
			"strength tie: fugaro engines set " + long + "; if renamed, engines rm " + other + " (nothing written)"},
		// `engines rm` would answer "already" and the tie would stay.
		"the file already lists it as removed": {
			config.Engines{"new": at, "old": at}, config.Engines{"old": at},
			&localcfg.Config{Engines: config.Engines{"new": at}, EnginesRemoved: map[string]bool{"old": true}}, plain},
		"the file states both": {
			config.Engines{"new": at, "old": at}, config.Engines{"old": at}, &localcfg.Config{Engines: config.Engines{"new": at, "old": at}}, plain},
		"no file": {config.Engines{"new": at, "old": at}, config.Engines{"old": at}, nil, plain},
	} {
		_, err := mergedEngineProblems(&projectpolicy.Policy{Engines: tc.merged}, &projectpolicy.Policy{Engines: tc.node}, tc.lc)
		if err == nil || err.Error() != tc.want || len(tc.want) > 140 {
			t.Errorf("%s: the refusal is %v, want within 140 characters:\n%s", name, err, tc.want)
		}
	}
}

// TestUpdateTieWithATeammatesEngineSaysIfRenamed: the engine this file lacks
// is a teammate's live one here, so its removal is offered only for a rename.
func TestUpdateTieWithATeammatesEngineSaysIfRenamed(t *testing.T) {
	r := newEnginesTeammateRig(t)
	noAgentSession(t)
	r.teammate(t, map[string]any{"a": tieEngine(2), "b": map[string]any{"strength": 1, "crafts": map[string]any{"coder": map[string]any{"model": "claude-opus-5", "effort": "low"}}}})
	if out, _, err := execute(t, "engines", "set", "c", "--craft", "coder=claude-opus-5", "--strength", "2"); err != nil {
		t.Fatalf("engines set c: %v\n%s", err, out)
	}

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	const want = "engines a and c share strength 2: change one with fugaro engines set c; if renamed, fugaro engines rm a (nothing written)"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the update beside a teammate's engine at the same strength: %v, want %q\n%s", err, want, out+errOut)
	}
}

// TestUpdateTieOfAHandRenameIsClearedByEnginesRm: the refusal's own advice is
// followed, and the update then completes without the old name.
func TestUpdateTieOfAHandRenameIsClearedByEnginesRm(t *testing.T) {
	r := newEnginesMoveRig(t, "\nengines:\n  old:\n    strength: 5\n    crafts:\n      coder: {model: deepseek/model-a}\n")
	noAgentSession(t)
	r.update(t)
	r.update(t)
	cfg := string(readJoined(t, r.cfg))
	if strings.Count(cfg, "  old:\n") != 1 {
		t.Fatalf("the config does not state old once:\n%s", cfg)
	}
	if err := localcfg.WriteConfigFile(r.cfg, []byte(strings.Replace(cfg, "  old:\n", "  new:\n", 1))); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := executeStdin(t, "aurora\n", "update")
	const want = "engines new and old share strength 5: change one with fugaro engines set new; if renamed, fugaro engines rm old (nothing written)"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the update after a rename by hand: %v, want %q\n%s", err, want, out+errOut)
	}

	r.enginesRm(t, "old")
	all := r.update(t)
	got := convergeNode(t, r.conv).Engines
	if _, held := got["old"]; held || got["new"].Strength == nil || *got["new"].Strength != 5 {
		t.Errorf("the node holds %s after engines rm old, want new at 5 alone:\n%s", jsonText(got), all)
	}
}
