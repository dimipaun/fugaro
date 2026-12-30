package cli

//fugaro:labels craft,routing,run,validate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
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

// A node's list counts whether or not the run judges, a single model only where
// the run calls it; an engine's counts either way, and only the picked engine's.
func TestLaunchGrantCoversTheNodesList(t *testing.T) {
	noAgentSession(t)
	env := fileEnv(t, newCloudFixture(t))
	spec := &task.Spec{Version: 1, Repo: "acme/app"}
	other := config.Engine{Crafts: map[string]config.Craft{config.CraftCoder: listCraft("d/one", "d/two")}}
	for name, tc := range map[string]struct {
		judge, coder config.Craft
		want         []string
	}{
		"no list":           {config.Craft{Model: "c/one"}, config.Craft{Model: "a/one"}, []string{"a"}},
		"the craft's list":  {listCraft("c/one", "b/two"), config.Craft{Model: "a/one"}, []string{"a", "b", "c"}},
		"the engine's list": {config.Craft{Model: "c/one"}, listCraft("a/one", "b/two"), []string{"a", "b"}},
		"the lists of both": {listCraft("c/one", "c/two"), listCraft("a/one", "b/two"), []string{"a", "b", "c"}},
	} {
		env.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
			Crafts:  &config.Crafts{MergeJudge: tc.judge},
			Engines: config.Engines{"fast": {Crafts: map[string]config.Craft{config.CraftCoder: tc.coder}}, "other": other},
			Engine:  &config.LayerEngine{Default: "fast"},
		}}
		if got := grantPools(t, env, spec); !slices.Equal(got, tc.want) {
			t.Errorf("%s: the grant asks for %v, want %v", name, got, tc.want)
		}
	}
}

// No model of its own: the crafts under test are the node's.
const nodeCraftsYAML = `version: 1
project: aurora
git: { provider: github, base_branch: develop }
workflows:
  svc: { commands: { build: sh build.sh, test: sh test.sh }, test_selection: { loop_budget: 5m } }
  plain: { commands: { build: sh build.sh, test: sh test.sh } }
`

// The run reads the crafts of the published node, so a launch asks for the
// sources of those it calls even where this machine's files are silent (#7030).
func TestLaunchGrantCoversTheNodesOwnCrafts(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	configSkewCheckout(t, f, nodeCraftsYAML)
	a, b, c, d := config.Craft{Model: "a/one"}, config.Craft{Model: "b/one"}, config.Craft{Model: "c/one"}, config.Craft{Model: "d/one"}
	all := config.Crafts{Coder: a, SeniorReview: b, MergeJudge: c, TestSelector: d}
	engine := config.Engines{"fast": {Crafts: map[string]config.Craft{config.CraftCoder: c, config.CraftSeniorReview: b}}}
	provider := map[string]config.ModelProvider{"or": {Models: []string{"a/*"}}}
	for name, tc := range map[string]struct {
		node             config.Crafts
		engines          config.Engines
		local            config.Crafts
		providers        map[string]config.ModelProvider
		workflow, recipe string
		repo, layer      string
		unread, noTable  bool
		want             []string
	}{
		"a coder, no selector":            {node: all, workflow: "svc", want: []string{"a", "b"}},
		"no test selection":               {node: all, workflow: "plain", want: []string{"a", "b"}},
		"a judge":                         {node: all, workflow: "plain", recipe: "merge-judge", want: []string{"b", "c"}},
		"a judge beside test selection":   {node: all, workflow: "svc", recipe: "merge-judge", want: []string{"b", "c"}},
		"a review beside test selection":  {node: all, workflow: "svc", recipe: "review-only", want: []string{"b"}},
		"a diagnosis":                     {node: config.Crafts{Coder: a}, workflow: "plain", recipe: "troubleshoot"},
		"a node with no table":            {node: config.Crafts{Coder: a, MergeJudge: c, TestSelector: d}, workflow: "svc", noTable: true},
		"a judge that follows the coder":  {node: config.Crafts{Coder: a}, workflow: "plain", recipe: "merge-judge", want: []string{"a"}},
		"a review":                        {node: all, workflow: "plain", recipe: "review-only", want: []string{"b"}},
		"a review beside a provider's":    {node: all, providers: provider, workflow: "plain", recipe: "review-only", want: []string{"a", "b"}},
		"an engine over the coder":        {node: all, engines: engine, workflow: "plain", want: []string{"b", "c"}},
		"the project layer's coder":       {node: all, layer: "{ coder: { model: c/one } }", workflow: "plain", want: []string{"b", "c"}},
		"a local coder no run reads":      {node: all, local: config.Crafts{Coder: d}, workflow: "plain", want: []string{"a", "b", "d"}},
		"no file read, some models known": {node: all, repo: "acme/app", want: []string{"a", "b"}},
		"no file read, none known":        {node: config.Crafts{Coder: a}, repo: "acme/app"},
		"an unreadable node":              {node: all, workflow: "svc", unread: true},
	} {
		t.Run(name, func(t *testing.T) {
			env := fileEnv(t, f)
			env.lc.Crafts, env.lc.Providers = tc.local, tc.providers
			env.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
				Crafts: &tc.node, Engines: tc.engines, Engine: &config.LayerEngine{Default: "fast"},
				ModelRouting: &projectpolicy.ModelRouting{},
			}}
			if tc.noTable {
				env.policy.p.ModelRouting = nil
			}
			if tc.unread {
				env.policy = policyReadOnce{done: true, err: errors.New("the node did not answer")}
			}
			spec := &task.Spec{Version: 1, Repo: "acme/other", Workflow: tc.workflow}
			if tc.repo != "" {
				spec.Repo = tc.repo
			}
			if tc.layer != "" {
				layer := "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults: { agent: { crafts: " + tc.layer + " } }\n"
				spec.Ref, spec.BaseBranch = "develop", "develop"
				spec.ProjectLayer = &task.ProjectLayer{YAML: layer, SHA256: config.LayerSum([]byte(layer))}
			}
			if tc.recipe != "" {
				text, _ := recipe.CatalogText(tc.recipe)
				spec.Recipe = &task.Recipe{Name: tc.recipe, Source: string(recipe.SourceCatalog), YAML: string(text)}
			}
			if got := grantPools(t, env, spec); !slices.Equal(got, tc.want) {
				t.Errorf("the grant asks for %v, want %v", got, tc.want)
			}
		})
	}
}

// The run goes on without its test selector, so the launch asks for the
// selector's source and nothing refuses the launch for want of it.
func TestANodesSelectorNeverStopsALaunch(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	configSkewCheckout(t, f, nodeCraftsYAML)
	prevGrant, prevWarn := slipGrant, launchWarn
	t.Cleanup(func() { slipGrant, launchWarn = prevGrant, prevWarn })
	var warned strings.Builder
	launchWarn = &warned
	coder := creds.GrantSource{Kind: string(routing.KindPool), Pool: "a"}
	own := creds.GrantSource{Kind: string(routing.KindLauncherPool)}
	for name, tc := range map[string]struct {
		recipe   string
		selector string
		review   bool
		any      bool
		away     bool  // no checkout, as the daemon launches
		refuse   error // the service's answer to an ask for the launcher's pool
		want     []creds.GrantSource
	}{
		"a coding run":                  {selector: "d/one", want: []creds.GrantSource{coder, own}},
		"no checkout":                   {selector: "d/one", away: true, want: []creds.GrantSource{coder, own}},
		"a launcher with two pools":     {selector: "d/one", refuse: &multiplePoolsError{}, want: []creds.GrantSource{coder}},
		"no selector, any model routed": {any: true, want: []creds.GrantSource{coder}},
		"a selector no table routes":    {selector: "x/one", want: []creds.GrantSource{coder}},
		"a judge":                       {selector: "d/one", recipe: "merge-judge", want: []creds.GrantSource{coder}},
		"a review":                      {selector: "d/one", recipe: "review-only"},
		"a diagnosis":                   {selector: "d/one", recipe: "troubleshoot"},
		"a review on a review-only job": {selector: "d/one", recipe: "review-only", review: true},
	} {
		t.Run(name, func(t *testing.T) {
			env := fileEnv(t, f)
			env.lc.ModelRouting = routing.Table{
				{Match: "a/*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "a"}}},
				{Match: "d/*", Chain: []routing.Source{{Kind: routing.KindLauncherPool}}},
			}
			if tc.any {
				env.lc.ModelRouting[1].Match = "*"
			}
			env.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
				Crafts:       &config.Crafts{Coder: config.Craft{Model: "a/one"}, TestSelector: config.Craft{Model: tc.selector}},
				ModelRouting: &projectpolicy.ModelRouting{Entries: env.lc.ModelRouting},
			}}
			spec := &task.Spec{Version: 1, Repo: "acme/other", Ref: "develop", BaseBranch: "develop", Workflow: "svc"}
			if tc.away {
				serveRepoFile(t, nodeCraftsYAML, nil)
				t.Chdir(t.TempDir())
			}
			if tc.recipe != "" {
				text, _ := recipe.CatalogText(tc.recipe)
				spec.Recipe = &task.Recipe{Name: tc.recipe, Source: string(recipe.SourceCatalog), YAML: string(text)}
			}
			if err := env.chainRoutingGate(t.Context(), spec); err != nil {
				t.Errorf("the routing gate: %v", err)
			}
			var got credsvc.SlipGrantRequest
			slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
				got = req
				if tc.refuse != nil && slices.Contains(req.Sources, own) {
					return credsvc.SlipGrantResponse{}, tc.refuse
				}
				return grantSlip(req)
			}
			slip, err := launchSlipEnv(t.Context(), env, spec, appSlug, "a@p.iam.gserviceaccount.com", []string{envCredentialsServiceURL + "=" + launchCredsURL}, tc.review)
			if err != nil || !tc.review && len(slip) == 0 {
				t.Fatalf("slip = %v, err = %v, want the launch to go on with its slip; warned %q", slip, err, warned.String())
			}
			if got.PoolRequired || !slices.Equal(got.Sources, tc.want) {
				t.Errorf("asked for %+v, pool required %v, want %+v", got.Sources, got.PoolRequired, tc.want)
			}
		})
	}
}

// A launch is refused over the models its recipe calls: a review calls no coder
// but a provider's, as its background model, and only a judge calls the judge's.
// The grant still covers every one of them.
func TestALaunchIsJudgedOnTheModelsItsRecipeCalls(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	configSkewCheckout(t, f, nodeCraftsYAML)
	pool := func(vendor string, kind routing.Kind) routing.Entry {
		return routing.Entry{Match: vendor + "/*", Chain: []routing.Source{{Kind: kind}}}
	}
	a, b, c := config.Craft{Model: "a/one"}, config.Craft{Model: "b/one"}, config.Craft{Model: "c/one"}
	provider := map[string]config.ModelProvider{"or": {Models: []string{"a/*"}}}
	for name, tc := range map[string]struct {
		crafts    config.Crafts
		engines   config.Engines
		providers map[string]config.ModelProvider
		recipe    string
		unread    bool
		every     bool // every model is judged; only the local crafts name the refused one
		table     routing.Table
		refused   string // the model the routing gate names
		pool      bool   // the launch needs the launcher's own pool
	}{
		"a review beside a pool-only coder": {crafts: config.Crafts{Coder: a, SeniorReview: b}, recipe: "review-only",
			table: routing.Table{pool("a", routing.KindLauncherPool), pool("b", routing.KindAnthropic)}},
		"a review beside a coder with no route": {crafts: config.Crafts{Coder: a, SeniorReview: b}, recipe: "review-only",
			table: routing.Table{pool("b", routing.KindAnthropic)}},
		"a coding run of the same": {crafts: config.Crafts{Coder: a, SeniorReview: b},
			table: routing.Table{pool("a", routing.KindLauncherPool), pool("b", routing.KindAnthropic)}, pool: true},
		"a review on the launcher's pool": {crafts: config.Crafts{Coder: a, SeniorReview: b}, recipe: "review-only",
			table: routing.Table{pool("a", routing.KindAnthropic), pool("b", routing.KindLauncherPool)}, pool: true},
		"a review whose reviewer has no route": {crafts: config.Crafts{Coder: a, SeniorReview: b}, recipe: "review-only",
			table: routing.Table{pool("a", routing.KindAnthropic)}, refused: "b/one"},
		"a review's second listed model": {crafts: config.Crafts{Coder: a, SeniorReview: listCraft("b/one", "c/two")}, recipe: "review-only",
			table: routing.Table{pool("a", routing.KindAnthropic), pool("b", routing.KindAnthropic)}, refused: "c/two"},
		"a review beside a provider's coder": {crafts: config.Crafts{Coder: a, SeniorReview: b}, providers: provider, recipe: "review-only",
			table: routing.Table{pool("b", routing.KindAnthropic)}, refused: "a/one"},
		"a review whose own model is not known": {crafts: config.Crafts{Coder: a}, recipe: "review-only", every: true,
			table: routing.Table{pool("b", routing.KindAnthropic)}, refused: "a/one"},
		"a judge's craft in a coding run": {crafts: config.Crafts{Coder: a, SeniorReview: b, MergeJudge: listCraft("c/one", "c/two")},
			table: routing.Table{pool("a", routing.KindAnthropic), pool("b", routing.KindAnthropic)}},
		"an engine's judge in a coding run": {crafts: config.Crafts{Coder: a, SeniorReview: b},
			engines: config.Engines{"fast": {Crafts: map[string]config.Craft{config.CraftMergeJudge: c}}},
			table:   routing.Table{pool("a", routing.KindAnthropic), pool("b", routing.KindAnthropic)}},
		"a judge": {crafts: config.Crafts{Coder: a, SeniorReview: b, MergeJudge: c}, recipe: "merge-judge",
			table: routing.Table{pool("a", routing.KindAnthropic), pool("b", routing.KindAnthropic)}, refused: "c/one"},
		"a recipe nobody can read": {crafts: config.Crafts{Coder: a, SeniorReview: b, MergeJudge: c}, unread: true, every: true,
			table: routing.Table{pool("a", routing.KindAnthropic), pool("b", routing.KindAnthropic)}, refused: "c/one"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, local := range []bool{false, true} {
				env := fileEnv(t, f)
				env.lc.ModelRouting, env.lc.Providers = tc.table, tc.providers
				node := &projectpolicy.Policy{Crafts: &tc.crafts, Engines: tc.engines, ModelRouting: &projectpolicy.ModelRouting{Entries: tc.table}}
				if tc.engines != nil {
					node.Engine = &config.LayerEngine{Default: "fast"}
				}
				if local {
					env.lc.Crafts = tc.crafts
				}
				env.policy = policyReadOnce{done: true, found: true, p: node}
				spec := &task.Spec{Version: 1, Repo: "acme/other", Workflow: "plain"}
				if tc.recipe != "" {
					text, _ := recipe.CatalogText(tc.recipe)
					spec.Recipe = &task.Recipe{Name: tc.recipe, Source: string(recipe.SourceCatalog), YAML: string(text)}
				}
				if tc.unread {
					spec.Recipe = &task.Recipe{Name: "ours", Source: string(recipe.SourceRepo)}
				}
				err := env.chainRoutingGate(t.Context(), spec)
				if refused := tc.refused != "" && (local || !tc.every); (err != nil) != refused || err != nil && !strings.Contains(err.Error(), tc.refused) {
					t.Errorf("local crafts %v: the routing gate: %v, want a refusal naming %q", local, err, tc.refused)
				}
				if got := env.requiresPool(t.Context(), spec); got != tc.pool {
					t.Errorf("local crafts %v: requires a pool: %v, want %v", local, got, tc.pool)
				}
				all := launchRunModels(t.Context(), env, spec)
				called := launchCalledModels(t.Context(), env, spec)
				if tc.every && !slices.Equal(called, all) {
					t.Errorf("local crafts %v: judged on %v, want every model %v", local, called, all)
				}
				for _, m := range called {
					if !slices.Contains(all, m) {
						t.Errorf("local crafts %v: %s is judged and not granted: %v", local, m, all)
					}
				}
			}
		})
	}
}

// The role models name a provider coder too, so only this asks the clause alone.
func TestAReviewCallsAProviderCoder(t *testing.T) {
	providers := map[string]config.ModelProvider{"or": {Models: []string{"a/*"}}}
	c := &calledBy{&recipe.Recipe{Mode: recipe.ModeReview}}
	for model, want := range map[string]bool{"a/one": true, "c/one": false} {
		if got := c.craft(&config.Config{}, providers, config.CraftCoder, model); got != want {
			t.Errorf("a review calls the coder %s: %v, want %v", model, got, want)
		}
	}
}

// A second ask in a spent context fails for a reason of its own and hides the
// real one, and a resume's grant takes a once-only mark.
func TestTheGrantIsAskedOnceAfterATimeoutOrForAResume(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	configSkewCheckout(t, f, nodeCraftsYAML)
	publishPools(t, f.budget.DB, "a", "d")
	prevGrant, prevWarn := slipGrant, launchWarn
	t.Cleanup(func() { slipGrant, launchWarn = prevGrant, prevWarn })
	for name, tc := range map[string]struct {
		resumes string
		spent   bool
		asks    int
	}{
		"a refusal":       {asks: 2},
		"a spent context": {spent: true, asks: 1},
		"a resume":        {resumes: "20260101-000000-abcd", asks: 1},
	} {
		t.Run(name, func(t *testing.T) {
			var warned strings.Builder
			launchWarn = &warned
			env := fileEnv(t, f)
			env.lc.ModelRouting = routing.Table{
				{Match: "a/*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "a"}}},
				{Match: "d/*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "d"}}},
			}
			env.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
				Crafts:       &config.Crafts{Coder: config.Craft{Model: "a/one"}, TestSelector: config.Craft{Model: "d/one"}},
				ModelRouting: &projectpolicy.ModelRouting{Entries: env.lc.ModelRouting},
				CraftPools:   []config.Pool{{Name: "a"}, {Name: "d"}},
			}}
			spec := &task.Spec{Version: 1, Repo: "acme/other", Ref: "develop", BaseBranch: "develop", Workflow: "svc", Resumes: tc.resumes}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			asks := 0
			slipGrant = func(context.Context, string, credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
				asks++
				if tc.spent {
					cancel()
				}
				return credsvc.SlipGrantResponse{}, fmt.Errorf("answer %d", asks)
			}
			_, err := runSlipEnv(ctx, env, spec, appSlug, "a@p.iam.gserviceaccount.com", launchCredsURL)
			said := warned.String()
			if err != nil {
				said += err.Error()
			}
			if want := fmt.Sprintf("answer %d", tc.asks); asks != tc.asks || !strings.Contains(said, want) {
				t.Errorf("asked %d times and said %q, want %d and %q", asks, said, tc.asks, want)
			}
		})
	}
}

// A run is served by the published table, so a published craft this machine's
// unpublished edit replaced and unrouted is no reason to refuse its launch.
func TestLaunchRoutesTheNodesCraftByTheNodesTable(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	configSkewCheckout(t, f, nodeCraftsYAML)
	env := fileEnv(t, f)
	route := func(vendor string) routing.Entry {
		return routing.Entry{Match: vendor + "/*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: vendor}}}
	}
	env.lc.ModelRouting = routing.Table{route("a")}
	env.lc.Crafts.Coder = config.Craft{Model: "a/one"}
	node := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: config.Craft{Model: "c/one"}},
		ModelRouting: &projectpolicy.ModelRouting{Entries: routing.Table{route("c")}}}
	env.policy = policyReadOnce{done: true, found: true, p: node}
	spec := &task.Spec{Version: 1, Repo: "acme/other", Workflow: "plain"}
	if err := env.chainRoutingGate(t.Context(), spec); err != nil {
		t.Errorf("the launch is refused: %v", err)
	}
	want := []creds.GrantSource{{Kind: string(routing.KindPool), Pool: "a"}, {Kind: string(routing.KindPool), Pool: "c"}}
	if got := chainGrantSources(env.routes(t.Context()), launchRunModels(t.Context(), env, spec), spec.Repo); !slices.Equal(got, want) {
		t.Errorf("the grant asks for %v, want %v", got, want)
	}
	node.ModelRouting.Entries = routing.Table{route("b")}
	if err := env.chainRoutingGate(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "c/one") {
		t.Errorf("err = %v, want the craft no table routes refused", err)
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
	sonnet, haiku := config.Craft{Model: "claude-sonnet-5-5"}, config.Craft{Model: "claude-haiku-4-5"}
	for name, tc := range map[string]struct {
		senior config.Craft
		want   string // "" for a refusal
		review config.Craft
	}{
		"overlapping":                  {listCraft("claude-opus-5", "claude-haiku-4-5"), "claude-haiku-4-5", config.Craft{}},
		"the same list":                {coder, "claude-sonnet-5-5", config.Craft{}},
		"no overlap":                   {listCraft("claude-haiku-4-5", "claude-opus-5"), "claude-haiku-4-5", config.Craft{}},
		"nothing left":                 {config.Craft{Model: "claude-opus-5"}, "", config.Craft{}},
		"the review craft's own model": {listCraft("claude-opus-5", "claude-sonnet-5-5", "claude-haiku-4-5"), "claude-opus-5", sonnet},
		"the review craft's own model, two listed": {listCraft("claude-opus-5", "claude-sonnet-5-5"), "claude-opus-5", sonnet},
		"the review craft's own model first":       {listCraft("claude-haiku-4-5", "claude-opus-5"), "claude-opus-5", haiku},
	} {
		for _, engine := range []bool{false, true} {
			env := fileEnv(t, newCloudFixture(t))
			node := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: coder, Review: tc.review, SeniorReview: tc.senior}}
			first := "claude-opus-5"
			crafts := map[string]config.Craft{config.CraftCoder: coder, config.CraftSeniorReview: tc.senior}
			if tc.review.Model != "" {
				first, crafts[config.CraftReview] = tc.review.Model, tc.review
			}
			if engine {
				node = &projectpolicy.Policy{
					Engines: config.Engines{"fast": {Crafts: crafts}},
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
			if r.err != nil || r.craftErr != nil || r.levels.L1.Model != first || r.levels.L2.Model != tc.want {
				t.Errorf("%s, engine %v: levels %+v, errors %v, %v; want level 2 on %s", name, engine, r.levels, r.err, r.craftErr, tc.want)
			}
		}
	}
}
