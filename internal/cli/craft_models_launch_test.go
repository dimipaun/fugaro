package cli

//fugaro:labels craft,routing,run,validate

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/task"
)

// grantPools are the pools a launch of spec asks for, over a table that gives
// each vendor of the tests below a pool of its own name.
func grantPools(t *testing.T, env *cloudEnv, spec *task.Spec) []string {
	t.Helper()
	var table routing.Table
	for _, vendor := range []string{"a", "b", "c", "d"} {
		table = append(table, routing.Entry{Match: vendor + "/*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: vendor}}})
	}
	var pools []string
	for _, s := range chainGrantSources(table, launchRunModels(context.Background(), env, spec), spec.Repo) {
		pools = append(pools, s.Pool)
	}
	slices.Sort(pools)
	return pools
}

func TestLaunchGrantCoversEveryListedModel(t *testing.T) {
	noAgentSession(t)
	env := fileEnv(t, newCloudFixture(t))
	env.policy = policyReadOnce{done: true}
	spec := &task.Spec{Version: 1, Repo: "acme/app"}
	for _, tc := range []struct {
		coder config.Craft
		want  []string
	}{
		{config.Craft{Model: "a/one"}, []string{"a"}},
		{listCraft("a/one", "b/two"), []string{"a", "b"}},
	} {
		env.lc.Crafts.Coder = tc.coder
		if got := grantPools(t, env, spec); !slices.Equal(got, tc.want) {
			t.Errorf("coder %+v: the grant asks for %v, want %v", tc.coder, got, tc.want)
		}
	}
}

// A node's craft counts for its list alone, as nothing asked for its single
// model before, and only where the picked engine leaves the craft to it; an
// engine's counts either way, and only the picked engine's.
func TestLaunchGrantCoversTheNodesList(t *testing.T) {
	noAgentSession(t)
	env := fileEnv(t, newCloudFixture(t))
	spec := &task.Spec{Version: 1, Repo: "acme/app"}
	other := config.Engine{Crafts: map[string]config.Craft{config.CraftCoder: listCraft("d/one", "d/two")}}
	for name, tc := range map[string]struct {
		judge, coder, senior config.Craft
		want                 []string
	}{
		"no list":           {config.Craft{Model: "c/one"}, config.Craft{Model: "a/one"}, config.Craft{}, []string{"a"}},
		"the craft's list":  {config.Craft{}, config.Craft{Model: "a/one"}, listCraft("c/one", "b/two"), []string{"a", "b", "c"}},
		"the judge's list":  {listCraft("c/one", "b/two"), config.Craft{Model: "a/one"}, config.Craft{}, []string{"a"}}, // the engine's judge follows its coder
		"the engine's list": {config.Craft{Model: "c/one"}, listCraft("a/one", "b/two"), config.Craft{}, []string{"a", "b"}},
		"the lists of both": {listCraft("c/one", "c/two"), listCraft("a/one", "b/two"), config.Craft{}, []string{"a", "b"}},
	} {
		env.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
			Crafts:  &config.Crafts{MergeJudge: tc.judge, SeniorReview: tc.senior},
			Engines: config.Engines{"fast": {Crafts: map[string]config.Craft{config.CraftCoder: tc.coder}}, "other": other},
			Engine:  &config.LayerEngine{Default: "fast"},
		}}
		if got := grantPools(t, env, spec); !slices.Equal(got, tc.want) {
			t.Errorf("%s: the grant asks for %v, want %v", name, got, tc.want)
		}
	}
}

// The launch skips the first-line review's model in the senior review's list
// (D5345); the grant still covers the whole of both lists, wherever written.
func TestLaunchGrantCoversTheSeniorReviewsWholeList(t *testing.T) {
	noAgentSession(t)
	env := fileEnv(t, newCloudFixture(t))
	cfg := &config.Config{Agent: config.Agent{FirstLineReview: config.FirstLineOn}}
	coder, senior := listCraft("a/one", "b/two"), listCraft("a/one", "c/one", "d/two")
	fast := func(crafts map[string]config.Craft) *projectpolicy.Policy {
		return &projectpolicy.Policy{Engines: config.Engines{"fast": {Crafts: crafts}}, Engine: &config.LayerEngine{Default: "fast"}}
	}
	mixed := fast(map[string]config.Craft{config.CraftCoder: coder})
	mixed.Crafts = &config.Crafts{SeniorReview: senior}
	for name, node := range map[string]*projectpolicy.Policy{
		"node":   {Crafts: &config.Crafts{Coder: coder, SeniorReview: senior}},
		"engine": fast(map[string]config.Craft{config.CraftCoder: coder, config.CraftSeniorReview: senior}),
		"both":   mixed,
	} {
		env.policy = policyReadOnce{done: true, found: true, p: node}
		r := launchResolve(context.Background(), env, &task.Spec{Version: 1, Repo: "acme/app"}, cfg, nil, io.Discard, false)
		if r.err != nil || r.levels.L2.Model != "c/one" {
			t.Errorf("%s: level 2 runs %q (%v), want c/one", name, r.levels.L2.Model, r.err)
		}
		for _, model := range append(coder.Models.IDs(), senior.Models.IDs()...) {
			if !slices.Contains(r.listed, model) {
				t.Errorf("%s: the grant leaves out %s: %v", name, model, r.listed)
			}
		}
	}
}

func TestLaunchEngineReplacesAListedModelsLayer(t *testing.T) {
	node := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: listCraft("a/one", "b/two")}}
	cat := config.Engines{
		"one":  {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "c/one"}}},
		"many": {Crafts: map[string]config.Craft{config.CraftCoder: listCraft("c/one", "d/two")}},
	}
	for name, want := range map[string][]string{
		"":     {"a/one crafts.coder.models", "b/two crafts.coder.models"},
		"one":  {"c/one engines.one.crafts.coder.model"},
		"many": {"c/one engines.many.crafts.coder.models", "d/two engines.many.crafts.coder.models"},
	} {
		cr := craftsOf(launchCraftLayers(&config.Config{}, node, true))
		_, lineup, err := launchEngine(&projectpolicy.Policy{Engines: cat}, true, &task.Spec{Engine: name}, true)
		if err != nil {
			t.Fatal(err)
		}
		launchEngineCrafts(&cr, name, lineup, cat)
		if got := cr.eff[config.CraftCoder].Models; name != "" && got != lineup.Coder.Models {
			t.Errorf("%s: the coder keeps the list %q", name, got)
		}
		var got []string
		for _, c := range cr.crafts {
			if c.Craft == config.CraftCoder {
				got = append(got, c.Model+" "+c.Path)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: entries = %q, want %q", name, got, want)
		}
	}
}

func TestLaunchRefusesAListedModel(t *testing.T) {
	noAgentSession(t)
	const engine = `"engines":{"fast":{"crafts":{"coder":{"model":"claude-opus-5","models":["claude-opus-5","MODEL"]},"senior-review":{"model":"claude-sonnet-5-5"}}}},"engine":{"default":"fast"}`
	const crafts = `"crafts":{"coder":{"model":"claude-opus-5","models":["claude-opus-5","MODEL"]}}`
	allowed := strings.Replace(runEngineRepoYAML, "agent:", "budget: { allowed_models: [claude-sonnet-5-5, claude-opus-5] }\nagent:", 1)
	table := "model_routing:\n"
	for _, m := range []string{"claude-opus-5", "claude-sonnet-5-5"} {
		table += "  - {match: " + m + ", chain: [{kind: launcher-pool}]}\n"
	}
	for _, tc := range []struct {
		name, node, model, repo, local string
		want                           []string
	}{
		{"not priced, engine", engine, "claude-opus-9-9", runEngineRepoYAML, "", []string{"engines.fast.crafts.coder.models", "claude-opus-9-9 has no price"}},
		{"not priced, craft", crafts, "claude-opus-9-9", runEngineRepoYAML, "", []string{"crafts.coder.models", "claude-opus-9-9 has no price"}},
		{"not allowed", engine, "claude-fable-5-1", allowed, "", []string{"engines.fast.crafts.coder.models", "`claude-fable-5-1` is not an allowed model"}},
		{"not routed", engine, "claude-fable-5-1", runEngineRepoYAML, table, []string{"no model_routing entry matches claude-fable-5-1"}},
		{"not served by the pool", engine + `,"crafts":{"coder":{"access":"cheap-pool"}}`, "claude-fable-5-1", runEngineRepoYAML, enginePoolConfig, []string{"does not serve claude-fable-5-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			if tc.local != "" {
				f.appendConfig(t, tc.local)
			}
			engineCheckout(t, f, tc.repo)
			publishEngines(t, f, strings.ReplaceAll(tc.node, "MODEL", tc.model))
			_, _, err := execute(t, "run", "--run-id", "20261213-100700-abcd", "A task")
			if ExitCode(err) != ExitUserError {
				t.Fatalf("the launch: err = %v (exit %d), want the listed model refused", err, ExitCode(err))
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			if storedTask(t, f) {
				t.Error("the refused launch stored its task")
			}
		})
	}
}

func TestValidateIgnoresARepositorysList(t *testing.T) {
	const doc = "agent:\n  crafts:\n    coder: {model: a/one, models: [a/one, b/two]}\n"
	rf := resolvedFile{}
	rf.Layer.Layer = &config.ProjectRepos{}
	rf.Layer.Layer.Defaults.Agent.Crafts.MergeJudge = listCraft("c/one", "d/two")
	repo := &config.Config{}
	repo.Agent.Crafts.Coder = listCraft("a/one", "b/two")
	for name, layers := range map[string][]craft.Layer{
		"validate":       validateCraftLayers([]byte(doc), rf),
		"launch":         launchCraftLayers(repo, nil, false),
		"launch's grant": launchCraftModelLayers(&cloudEnv{}, repo),
	} {
		cr := craftsOf(layers)
		// A repository's own crafts are dropped before validate reads them.
		if name != "validate" && cr.models[config.CraftCoder] != "a/one" {
			t.Errorf("%s: the coder runs %q", name, cr.models[config.CraftCoder])
		}
		for _, c := range cr.crafts {
			if strings.HasSuffix(c.Path, ".models") || c.Model == "b/two" || c.Model == "d/two" {
				t.Errorf("%s judges a list no run reads: %+v", name, c)
			}
		}
	}

	l := listCraft("a/one", "b/two")
	cleared := craftNoEffort(config.Crafts{Coder: l, Review: l, SeniorReview: l, SecurityReview: l, MergeJudge: l, TestSelector: l})
	for _, name := range config.CraftNames {
		if got := cleared.Of(name); got != (config.Craft{Model: "a/one"}) {
			t.Errorf("craftNoEffort leaves %s %+v", name, got)
		}
	}
}

func TestRoutingRmKeepsAListedModelsEntry(t *testing.T) {
	path, _ := routingFixture(t)
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.NewReplacer(
		"coder: {model: deepseek/deepseek-v4.1-flash}", "coder: {models: [deepseek/deepseek-v4.1-flash, mistralai/mistral-5-flash]}",
		"models: [deepseek/*]", "models: [deepseek/*, mistralai/*]",
	).Replace(string(doc)) + "  - match: \"mistralai/*\"\n    chain:\n      - {kind: provider, provider: openrouter-main}\n"
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = execute(t, "routing", "rm", "mistralai/*")
	if err == nil || !strings.Contains(err.Error(), "mistralai/mistral-5-flash") {
		t.Fatalf("routing rm: err = %v, want the listed model's entry kept", err)
	}
	if after, _ := os.ReadFile(path); string(after) != s {
		t.Error("the refused removal wrote the config")
	}
}

func TestRoutingEditsJudgeAnEnginesModels(t *testing.T) {
	path, _ := routingFixture(t)
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(doc), "models: [deepseek/*]", "models:\n      - deepseek/*\n      - mistralai/*\n      - qwen/qwen4\n      - moonshot/k3", 1) + `  - match: "mistralai/*"
    chain:
      - {kind: provider, provider: openrouter-main}
engines:
  single: {crafts: {coder: {model: mistralai/mistral-5-flash}}}
  listed: {crafts: {coder: {models: [deepseek/deepseek-v4.1-flash, mistralai/mistral-5-large]}}}
  unrouted: {crafts: {coder: {model: qwen/qwen4}, senior-review: {model: moonshot/k3}}}
`
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = execute(t, "routing", "rm", "mistralai/*")
	for _, want := range []string{"mistralai/mistral-5-flash", "mistralai/mistral-5-large"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("routing rm: err = %v, want %s's entry kept", err, want)
		}
	}
	if after, _ := os.ReadFile(path); string(after) != s {
		t.Error("the refused removal wrote the config")
	}
	// Two unrouted models are routed one at a time.
	for _, model := range []string{"qwen/qwen4", "moonshot/k3"} {
		if _, _, err := execute(t, "routing", "set", model, "provider:openrouter-main"); err != nil {
			t.Errorf("routing set %s: %v", model, err)
		}
	}
	out := mustExecute(t, "models", "rm", "qwen/qwen4")
	if !strings.Contains(out, "an engine or a pin still runs the model") {
		t.Errorf("models rm does not keep the engine's entry:\n%s", out)
	}
}

func TestClaudeGateNamesAListedModel(t *testing.T) {
	layer := claudeGateLayer("coder: " + gatePinOtherModel)
	list := listCraft(gatePinOtherModel, gatePinModel)
	lc := claudeGateLC(claudeGateRoute("acme/app"))
	lc.Crafts.SeniorReview = list
	lines := gateLinesFor(t, lc, layer)
	if len(lines) != 1 || !strings.Contains(lines[0].Detail, "crafts.senior-review.models: "+gatePinModel) {
		t.Errorf("lines = %+v, want the craft's listed model", lines)
	}
	lc = claudeGateLC(claudeGateRoute("acme/app"))
	lc.Engines = config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftSecurityReview: list}}}
	lines = gateLinesFor(t, lc, layer)
	if len(lines) != 1 || !strings.Contains(lines[0].Detail, "engines.deep.crafts.security-review.models: "+gatePinModel) {
		t.Errorf("lines = %+v, want the engine's listed model", lines)
	}
}

const listUpdateYAML = catalogStaleYAML + `providers:
  openrouter: { kind: anthropic-compat, base_url: "https://openrouter.ai/api", auth: bearer, secret: openrouter-api-key, models: ["deepseek/*", "mistralai/*"] }
crafts:
  coder: { models: [deepseek/deepseek-v4.1-flash, mistralai/mistral-5-flash] }
model_routing:
  - { match: "deepseek/*", chain: [{ kind: provider, provider: openrouter }] }
`

// The first update leaves the list off the node, saying why, so the second can
// still read it; the list lands once its models are all routed.
func TestUpdateTwiceWithAnUnroutedList(t *testing.T) {
	r, _, _ := catalogStaleRigYAML(t, listUpdateYAML, thisReleaseBuild(), thisReleaseBuild())
	fakeTerminal(t)
	update := func(step string) (string, config.Craft) {
		t.Helper()
		out, errOut, err := executeStdin(t, "", "update")
		if err != nil {
			t.Fatalf("%s: %v\n%s%s", step, err, out, errOut)
		}
		raw, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
		if err != nil {
			t.Fatal(err)
		}
		node, _, err := projectpolicy.DecodeStrict(raw)
		if err != nil || node.Crafts == nil {
			t.Fatalf("%s: the next update cannot read the node: %v\n%s", step, err, raw)
		}
		return out + errOut + newestLog(t, "update"), node.Crafts.Coder
	}
	for _, step := range []string{"first", "second"} {
		said, coder := update(step)
		if coder != (config.Craft{Model: "deepseek/deepseek-v4.1-flash"}) {
			t.Errorf("%s: the node's coder = %+v, want the first model alone", step, coder)
		}
		if !strings.Contains(said, "mistralai/mistral-5-flash") {
			t.Errorf("%s: the update does not name the unrouted model:\n%s", step, said)
		}
	}
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	routed := regexp.MustCompile(`model_routing:\n( *)- `).ReplaceAll(doc,
		[]byte("model_routing:\n${1}- { match: \"mistralai/*\", chain: [{ kind: provider, provider: openrouter }] }\n${1}- "))
	if string(routed) == string(doc) {
		t.Fatalf("no table in\n%s", doc)
	}
	if err := os.WriteFile(path, routed, 0o600); err != nil {
		t.Fatal(err)
	}
	want := listCraft("deepseek/deepseek-v4.1-flash", "mistralai/mistral-5-flash")
	for _, step := range []string{"routed", "routed again"} {
		if _, coder := update(step); coder != want {
			t.Errorf("%s: the node's coder = %+v, want the list", step, coder)
		}
	}
}

// The launch judges the senior review by its first model the first-line review
// does not run, as the run chooses it, and refuses only when none is left.
func TestLaunchSeniorReviewSkipsTheFirstLineModel(t *testing.T) {
	noAgentSession(t)
	coder := listCraft("claude-opus-5", "claude-sonnet-5-5")
	cfg := &config.Config{Agent: config.Agent{FirstLineReview: config.FirstLineOn}}
	for name, tc := range map[string]struct {
		senior config.Craft
		want   string // "" for a refusal
	}{
		"overlapping":   {listCraft("claude-opus-5", "claude-haiku-4-5"), "claude-haiku-4-5"},
		"the same list": {coder, "claude-sonnet-5-5"},
		"no overlap":    {listCraft("claude-haiku-4-5", "claude-opus-5"), "claude-haiku-4-5"},
		"nothing left":  {config.Craft{Model: "claude-opus-5"}, ""},
	} {
		for _, engine := range []bool{false, true} {
			env := fileEnv(t, newCloudFixture(t))
			node := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: coder, SeniorReview: tc.senior}}
			if engine {
				node = &projectpolicy.Policy{
					Engines: config.Engines{"fast": {Crafts: map[string]config.Craft{config.CraftCoder: coder, config.CraftSeniorReview: tc.senior}}},
					Engine:  &config.LayerEngine{Default: "fast"},
				}
			}
			env.policy = policyReadOnce{done: true, found: true, p: node}
			r := launchResolve(context.Background(), env, &task.Spec{Version: 1, Repo: "acme/app"}, cfg, nil, io.Discard, false)
			if tc.want == "" {
				if r.err == nil || !strings.Contains(r.err.Error(), "may not run the same model as level 1") {
					t.Errorf("%s, engine %v: err = %v, want the level guard's refusal", name, engine, r.err)
				}
				continue
			}
			if r.err != nil || r.craftErr != nil || r.levels.L1.Model != "claude-opus-5" || r.levels.L2.Model != tc.want {
				t.Errorf("%s, engine %v: levels %+v, errors %v, %v; want level 2 on %s", name, engine, r.levels, r.err, r.craftErr, tc.want)
			}
		}
	}
}
