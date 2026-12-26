package cli

//fugaro:labels unplaced

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// listCraft is a craft as the loader fills it: the list, and its first as model.
func listCraft(ids ...string) config.Craft {
	return config.Craft{Model: ids[0], Models: config.NewModelList(ids...)}
}

func publishCoder(hold string, local, node config.Craft) config.Craft {
	lc := &localcfg.Config{Crafts: config.Crafts{Coder: local}}
	lc.SetEffortHold(hold)
	got := publishedCrafts(lc, &projectpolicy.Policy{Crafts: &config.Crafts{Coder: node}})
	if got == nil {
		return config.Craft{}
	}
	return got.Coder
}

func TestPublishedCraftsHoldAList(t *testing.T) {
	ab, one := listCraft("a", "b"), config.Craft{Model: "a"}
	for name, c := range map[string]struct{ local, node, held, open config.Craft }{
		"none to list":        {local: ab, held: one, open: ab},
		"model to list":       {local: ab, node: one, held: one, open: ab},
		"unchanged":           {local: ab, node: ab, held: ab, open: ab},
		"reordered":           {local: listCraft("b", "a"), node: ab, held: config.Craft{Model: "b"}, open: listCraft("b", "a")},
		"key deleted":         {node: ab, held: ab, open: ab},
		"another half stated": {local: config.Craft{Access: "x"}, node: ab, held: config.Craft{Model: "a", Models: ab.Models, Access: "x"}, open: config.Craft{Model: "a", Models: ab.Models, Access: "x"}},
	} {
		for hold, want := range map[string]config.Craft{"old images": c.held, "": c.open} {
			got := publishCoder(hold, c.local, c.node)
			if got != want {
				t.Errorf("%s, hold %q: %+v, want %+v", name, hold, got, want)
			}
			if again := publishCoder(hold, c.local, got); again != got {
				t.Errorf("%s, hold %q: a second publish writes %+v over %+v", name, hold, again, got)
			}
		}
	}
}

func TestPublishedCraftModelClearsTheNodesList(t *testing.T) {
	for _, model := range []string{"a", "c"} {
		for _, hold := range []string{"", "old images"} {
			if got := publishCoder(hold, config.Craft{Model: model}, listCraft("a", "b")); got != (config.Craft{Model: model}) {
				t.Errorf("model %s, hold %q: %+v", model, hold, got)
			}
		}
	}
}

func TestHeldPublishDropsAChangedList(t *testing.T) {
	if got := publishCoder("old images", listCraft("x", "z"), listCraft("x", "y")); got != (config.Craft{Model: "x"}) {
		t.Errorf("held: %+v", got)
	}
	// A node with a test selector takes its model like any craft's (#6957).
	node := &projectpolicy.Policy{Crafts: &config.Crafts{TestSelector: listCraft("x", "y")}}
	for name, c := range map[string]struct{ local, want config.Craft }{
		"changed": {listCraft("x", "z"), config.Craft{Model: "x"}},
		"one":     {config.Craft{Model: "z"}, config.Craft{Model: "z"}},
		"swapped": {config.Craft{Model: "z", Models: config.NewModelList("z", "y"), Effort: "low", MaxOutputTokens: 9}, config.Craft{Model: "z"}},
		"same":    {listCraft("x", "y"), listCraft("x", "y")},
		"silent":  {config.Craft{Effort: "low"}, listCraft("x", "y")},
	} {
		lc := &localcfg.Config{Crafts: config.Crafts{TestSelector: c.local}}
		lc.SetEffortHold("old images")
		if got := publishedCrafts(lc, node); got == nil || got.TestSelector != c.want {
			t.Errorf("test selector, %s: %+v, want %+v", name, got, c.want)
		}
		// A node without the craft may have a reader that refuses it.
		if got := publishedCrafts(lc, &projectpolicy.Policy{Crafts: &config.Crafts{Coder: config.Craft{Model: "x"}}}); got == nil || got.TestSelector != (config.Craft{}) {
			t.Errorf("no test selector on the node, %s: %+v", name, got)
		}
	}
}

func TestPublishedEngineCarriesItsList(t *testing.T) {
	lc := &localcfg.Config{Engines: config.Engines{"deep": {Crafts: map[string]config.Craft{
		config.CraftCoder: {Model: "a", Models: config.NewModelList("a", "b"), Effort: "low", MaxOutputTokens: 9},
	}}}}
	node := &projectpolicy.Policy{Engines: config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "a"}}}}}
	lc.SetEffortHold("old images")
	cat, _ := publishedEngines(lc, node)
	if got := cat["deep"].Crafts[config.CraftCoder]; got != listCraft("a", "b") {
		t.Fatalf("held: %+v", got)
	}
	node.Engines = cat
	if again, _ := publishedEngines(lc, node); !sameEncoding(again, cat) {
		t.Errorf("a second publish differs: %+v", again)
	}
	lc.Engines = config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftCoder: {Model: "a"}}}}
	cat, _ = publishedEngines(lc, node)
	if got := cat["deep"].Crafts[config.CraftCoder]; got != (config.Craft{Model: "a"}) {
		t.Errorf("a list replaced by its first model stays: %+v", got)
	}
}

func (rg *effortRig) crafts(t *testing.T) config.Crafts {
	t.Helper()
	raw, _ := rg.nodeRaw(t, rg.e)
	node, err := decodedNode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if node.Crafts == nil {
		return config.Crafts{}
	}
	return *node.Crafts
}

func TestEffortStagePublishesTheList(t *testing.T) {
	rg := newEffortRig(t)
	rg.e.lc.Crafts = config.Crafts{Coder: listCraft("claude-opus-5", "claude-sonnet-5-5"), Review: listCraft("claude-opus-5", "claude-haiku-4-5")}
	rg.node(t, map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": []any{"github/acme/app"},
		"crafts": map[string]any{
			"coder":  map[string]any{"model": "claude-opus-5"},
			"review": map[string]any{"model": "claude-haiku-4-5"},
		},
	})
	seedInstallationTfvars(t, rg.e, credentialsImageAt("0.1.0"))
	rg.run(t)
	if got := rg.crafts(t).Coder; got.Models != "" || rg.nodeWrites() != 0 {
		t.Fatalf("held: the node carries %+v", got)
	}
	seedInstallationTfvars(t, rg.e, credentialsImageAt(releaseVersion()))
	rg.run(t)
	got := rg.crafts(t)
	if got.Coder != rg.e.lc.Crafts.Coder {
		t.Errorf("coder = %+v, want the list", got.Coder)
	}
	if got.Review != (config.Craft{Model: "claude-haiku-4-5"}) {
		t.Errorf("review = %+v: a list landed beside another model", got.Review)
	}
	writes := rg.nodeWrites()
	rg.run(t)
	if rg.nodeWrites() != writes {
		t.Error("a second run wrote the node again")
	}
	// The next update's policy stage runs held, and must leave the list be.
	rg.e.lc.Crafts.Review = config.Craft{}
	rg.e.lc.SetEffortHold(effortHeldInUpdate)
	raw, _ := rg.nodeRaw(t, rg.e)
	node, err := decodedNode(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range policyConfigDrift(rg.e.lc, node, nil) {
		if d.Member == "crafts" {
			t.Errorf("a converged node shows drift: %+v", d)
		}
	}
}

func TestEffortStageSkipsAnUnroutedCraft(t *testing.T) {
	rg := newEffortRig(t)
	rg.e.lc.Crafts = config.Crafts{TestSelector: config.Craft{Model: "vendor/model-x"}}
	rg.node(t, map[string]any{
		"version":     projectpolicy.Version,
		"allow_repos": []any{"github/acme/app"},
		"providers":   map[string]any{"openrouter": map[string]any{"kind": "anthropic-compat", "auth": "bearer", "secret": "openrouter-key", "base_url": "https://openrouter.ai/api", "models": []any{"vendor/*", "deepseek/*"}}},
		"model_routing": map[string]any{"entries": []any{
			map[string]any{"match": "deepseek/*", "chain": []any{map[string]any{"kind": "provider", "provider": "openrouter"}}},
		}},
	})
	rg.crafts(t) // the fixture decodes
	st, err := newEffortPublishStage(rg.e).Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// With no terminal the routes this machine holds are not published yet.
	if st.State != initflow.Skipped || !strings.Contains(st.Detail, "needs a terminal") {
		t.Errorf("status = %+v, want a skip naming the terminal", st)
	}
	atTerminal(t, rg.e, "")
	if st, err = newEffortPublishStage(rg.e).Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Skipped || !st.Undone || !strings.Contains(st.Detail, "vendor/model-x") || !strings.HasSuffix(st.Detail, "fugaro routing") || len(st.Detail) > 140 {
		t.Errorf("status = %+v, want a skip naming the model", st)
	}
	rg.run(t)
	if rg.nodeWrites() != 0 {
		t.Errorf("the unrouted craft was written: %+v", rg.crafts(t))
	}
}

func TestEngineMoveKeepsTheListWithItsModel(t *testing.T) {
	const coder = config.CraftCoder
	engine := func(c config.Craft) config.Engines {
		return config.Engines{"deep": {Crafts: map[string]config.Craft{coder: c}}}
	}
	routed := func(string) bool { return false }
	for name, c := range map[string]struct{ local, pub, repos, want config.Craft }{
		"local list":                   {local: listCraft("a", "b"), pub: listCraft("c", "d"), repos: config.Craft{Model: "e"}, want: listCraft("a", "b")},
		"local model, published list":  {local: config.Craft{Model: "a"}, pub: listCraft("a", "b"), want: config.Craft{Model: "a"}},
		"local effort, published list": {local: config.Craft{Effort: "low"}, pub: listCraft("a", "b"), want: config.Craft{Model: "a", Models: config.NewModelList("a", "b"), Effort: "low"}},
		"published list":               {pub: listCraft("a", "b"), repos: config.Craft{Model: "e"}, want: listCraft("a", "b")},
		"a list in the repos file":     {repos: config.Craft{Model: "e", Models: config.NewModelList("e", "f")}, want: config.Craft{Model: "e"}},
	} {
		mv := mergeReposEngines(&localcfg.Config{Engines: engine(c.local)}, &localcfg.Config{Engines: engine(c.pub)},
			reposEngines{hasEngines: true, engines: engine(c.repos)}, routed)
		if c.local == (config.Craft{}) {
			mv = mergeReposEngines(&localcfg.Config{}, &localcfg.Config{Engines: engine(c.pub)}, reposEngines{hasEngines: true, engines: engine(c.repos)}, routed)
		}
		if got := mv.engines["deep"].Crafts[coder]; got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
		n := 0
		for _, l := range mv.named {
			if strings.Contains(l, "coder.models in the repos file is not moved") {
				n++
			}
		}
		if want := map[bool]int{true: 1}[c.repos.Models != ""]; n != want {
			t.Errorf("%s: %d lines name the list, want %d: %q", name, n, want, mv.named)
		}
	}
}

func TestProjectMergeKeepsModelAndListTogether(t *testing.T) {
	const model, list, other = "{model: a}", "{models: [a, b]}", "{model: c}"
	ours, theirs := configmerge.Resolution{All: configmerge.SideOurs}, configmerge.Resolution{All: configmerge.SideTheirs}
	key := func(k string, s configmerge.Side) configmerge.Resolution {
		return configmerge.Resolution{Keys: map[string]configmerge.Side{k: s}}
	}
	for _, at := range []struct{ doc, key string }{
		{"crafts:\n  coder: %s\n", "crafts.coder."},
		{"engines:\n  deep:\n    crafts:\n      coder: %s\n", "engines.deep.crafts.coder."},
	} {
		for name, c := range map[string]struct {
			base, ours, theirs string
			resolve            configmerge.Resolution
			want               string
		}{
			"no base, published model":        {"", list, model, theirs, model},
			"no base, published list":         {"", model, list, theirs, list},
			"no base, this machine's":         {"", list, model, ours, list},
			"both added":                      {"{effort: low}", list, model, configmerge.Resolution{}, list},
			"conflict on model, published":    {model, list, other, theirs, other},
			"conflict on model, ours":         {model, list, other, ours, list},
			"conflict on the list, published": {list, other, "{models: [a, d]}", theirs, "{models: [a, d]}"},
			"conflict on the list, ours":      {list, other, "{models: [a, d]}", ours, other},
			"one key, published":              {model, list, other, key(at.key+"model", configmerge.SideTheirs), other},
			"one key, ours":                   {list, other, "{models: [a, d]}", key(at.key+"models", configmerge.SideOurs), other},
			"one side changed":                {model, model, list, configmerge.Resolution{}, list},
		} {
			doc := func(craft string) []byte {
				if craft == "" {
					return []byte("{}\n")
				}
				return fmt.Appendf(nil, at.doc, craft)
			}
			var out bytes.Buffer
			got, err := mergeProject(doc(c.base), doc(c.ours), doc(c.theirs), c.resolve, &out, false, nil, false)
			if err != nil {
				t.Errorf("%s%s: %v", at.key, name, err)
				continue
			}
			want := doc(c.want)
			if ds, err := configmerge.Diff(want, got); err != nil || len(ds) != 0 {
				t.Errorf("%s%s: got\n%swant\n%s", at.key, name, got, want)
			}
			for _, l := range strings.Split(out.String(), "\n") {
				if len(l) > 140 {
					t.Errorf("a line is over 140 characters: %s", l)
				}
			}
		}
	}
	// A block a converge read from the cloud keeps this machine's form.
	const engine = "engines:\n  deep:\n    crafts:\n      coder: %s\n"
	mine := fmt.Appendf(nil, engine, list)
	kept, err := oneModelForm(fmt.Appendf(nil, engine, "{model: c, models: [a, b]}"), mine, fmt.Appendf(nil, engine, other), theirs, nil, map[string]bool{"engines": true})
	if err != nil {
		t.Fatal(err)
	}
	if ds, err := configmerge.Diff(mine, kept); err != nil || len(ds) != 0 {
		t.Errorf("a read block: got\n%swant\n%s", kept, mine)
	}
	// An empty list is none: the model beside it stays.
	got, err := mergeProject([]byte("{}\n"), []byte("crafts:\n  coder: {models: []}\n"), []byte("crafts:\n  coder: {model: a}\n"), theirs, nil, false, nil, false)
	var doc struct{ Crafts config.Crafts }
	if err != nil || yaml.Unmarshal(got, &doc) != nil || doc.Crafts.Coder != (config.Craft{Model: "a"}) {
		t.Errorf("an empty list took the model: %v\n%s", err, got)
	}
}

func TestPublishDiffShowsAList(t *testing.T) {
	old := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: config.Craft{Model: "a"}}}
	now := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: listCraft("a", "b")}}
	var out bytes.Buffer
	printPolicyDiff(&out, old, now, nil, &localcfg.Config{Crafts: *now.Crafts})
	if !strings.Contains(out.String(), "models a,b") {
		t.Errorf("the diff does not show the list:\n%s", out.String())
	}
}

func TestAddingAListedModelIsALoosening(t *testing.T) {
	node := func(c config.Craft) *projectpolicy.Policy {
		return &projectpolicy.Policy{Crafts: &config.Crafts{Coder: c}}
	}
	if got := policyLooseningBetween(node(listCraft("a", "b")), node(listCraft("a", "b", "c")), nil); len(got) == 0 {
		t.Error("a model added to a list is not a loosening")
	}
}

func TestPreviousReleaseReadsAnEngineList(t *testing.T) {
	lc := &localcfg.Config{Engines: config.Engines{"deep": {Crafts: map[string]config.Craft{config.CraftCoder: listCraft("a", "b")}}}}
	lc.SetEffortHold("old images")
	cat, _ := publishedEngines(lc, nil)
	raw, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	var old map[string]struct {
		Crafts map[string]struct {
			Model string `json:"model"`
		} `json:"crafts"`
	}
	if err := json.Unmarshal(raw, &old); err != nil || old["deep"].Crafts["coder"].Model != "a" {
		t.Errorf("the release behind reads %+v (%v) from %s", old, err, raw)
	}
}

// A machine's file can be older than the node, and its update must not drop a
// list a teammate published on an engine.
func TestStaleMachineKeepsTheNodesList(t *testing.T) {
	r := newEnginesMoveRig(t, enginesStaleLocalYAML)
	r.staleMachine(t, func(node map[string]any) {
		node["engines"].(map[string]any)["deep"] = map[string]any{"crafts": map[string]any{
			"coder": map[string]any{"model": "deepseek/deepseek-v4.1-flash", "models": []any{"deepseek/deepseek-v4.1-flash", "deepseek/deepseek-v4-flash"}},
		}}
	})
	want := listCraft("deepseek/deepseek-v4.1-flash", "deepseek/deepseek-v4-flash")
	for _, step := range []string{"first", "second"} {
		all := r.update(t)
		for where, engines := range map[string]config.Engines{"the node": convergeNode(t, r.conv).Engines, "this machine's file": r.local(t).Engines} {
			if got := engines["deep"].Crafts[config.CraftCoder]; got != want {
				t.Errorf("%s update: %s has deep's coder %+v, want the published list:\n%s", step, where, got, all)
			}
		}
	}
}
