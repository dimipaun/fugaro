package cli

//fugaro:labels run

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/task"
)

// chainLevelModel is the model a level of the task's own block names in the
// tests below: one no other rung of the fixture's run names, so a grant that
// covers it is a grant that read the level.
const chainLevelModel = "gpt-5"

// chainLaunchYAML is projectJobRepoYAML's checkout with the run's model written
// down: the gate is judged on the models the rungs can choose, and a fixture
// that leaves agent.model to the installation's default names a model this test
// cannot spell. It is a repository the credentials service does not serve (an
// api-key one, the fixture's own policy), so nothing but the table's own gate
// is asked about it.
//
// agent.model is a lifted key (R1, D3237): a repository's file still writes it,
// the job image's runner is what honours it (a file this launcher reads is
// dropped — S1, config.Resolve), and a job image older than release A — l8Since,
// which is where the runner stops honouring it — is what L8's own gate refuses
// (l8LiftedKeyLaunch); release B's gate refuses the same file below
// liftRefusalSince, where the reader refuses the key rather than dropping it
// (XB1, XB4). The arms below therefore move the fixture's base image past both,
// so a refusal they read is the table's and not an image's; and the model the
// launch prices the run by is published as the project layer (chainCheckout),
// which is where a launch reads a repository's model now.
const chainLaunchYAML = `version: 1
project: aurora
git:
  provider: github
  base_branch: main
agent:
  model: claude-sonnet-5-5
  review_rounds: 2
workflows:
  web:
    checkout: clone
    commands:
      build: sh build.sh
      test: sh test.sh
    timeouts: { total: 5m, stage: 2m, verify: 1m, finalize_reserve: 30s }
`

// chainCheckout puts the fixture's checkout of acme/app in the working
// directory, with the file's own lifted keys published as the project layer it
// resolves over: a repository's file may no longer decide its own models (S1,
// D3237), so agent.model is the layer's and the file is anchored to it
// (publishFilePins). The file comes back without them (XB2 refuses a default
// branch that writes one), and the model the run is priced by is the layer's.
func chainCheckout(t *testing.T, f *cloudFixture, yaml string) {
	t.Helper()
	projectJobCheckoutYAML(t, publishFilePins(t, f, yaml))
}

// chainLayer is the task's own copy of the layer chainCheckout publishes: a
// launch resolves the file at the run's ref over the layer the task carries
// (cascadeRefConfig, embedProjectLayer), and the layer is where a run reads a
// repository's models from since S1 (D3237) — a spec a rig built directly,
// without going through a launch, carries none unless it is set.
func chainLayer(yaml string) *task.ProjectLayer {
	text := layerPins(yaml)
	return &task.ProjectLayer{YAML: text, SHA256: config.LayerSum([]byte(text))}
}

// chainTableYAML is a project's first table, written the way `fugaro routing
// set` writes one: one entry for the model the cascade fixture's run calls,
// over three sources of which the first names another repository in its admit
// list. The list is ignored (D4209): the grant asks for all three.
const chainTableYAML = `model_routing:
    - match: claude-*
      chain:
        - kind: vertex
          admit:
            - other/repo
        - kind: pool
          pool: team
        - kind: launcher-pool
`

// chainUnroutedYAML routes a model no run of the fixture's repository calls,
// which is the state the launch has to refuse: the table is published, so the
// repository's models are the table's to route, and this one is routed nowhere.
const chainUnroutedYAML = `model_routing:
    - match: gpt-*
      chain:
        - kind: pool
          pool: team
`

// TestRunGrantsByTheTable: a launch on a project that publishes a routing table
// asks the credentials service for the sources this run's models can reach by
// it — the entries its models resolve to, each chain reduced to the sources
// that may serve this repository (C2's GrantSource, R4, D3171) — and hands the
// job the service's address beside the slip.
//
// A source's own admit list is ignored (D4209): the project's allow_repos gates
// the repository, so the grant asks for every source of the entry's chain.
//
// Mutation: a launcher filter that reads Admit again drops the vertex source
// and fails this test.
func TestRunGrantsByTheTable(t *testing.T) {
	r := newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		chainCheckout(t, f.cloudFixture, chainLaunchYAML)
		f.appendConfig(t, chainTableYAML)
	})
	r.spec.ProjectLayer = chainLayer(chainLaunchYAML)
	plain := r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	want := []creds.GrantSource{
		{Kind: string(routing.KindVertex)},
		{Kind: string(routing.KindPool), Pool: "team"},
		{Kind: string(routing.KindLauncherPool)},
	}
	if got := r.req.Sources; !slices.Equal(got, want) {
		t.Errorf("the grant asked for %+v, want %+v: every source the run's models reach by the table, admit lists ignored", got, want)
	}
	if want := []string{envCredentialsServiceURL + "=" + launchCredsURL, config.ProviderKeysServedEnv + "=" + config.ServedValue, envSlip + "=" + fakeSlipID}; !slices.Equal(plain, want) {
		t.Errorf("the launch handed the job %v, want %v: a run the table serves is told about the service and carries its slip", plain, want)
	}
	if r.warned.Len() != 0 {
		t.Errorf("the launch warned about a grant it was given: %s", r.warned)
	}
}

// chainLevelYAML routes the model a level of the task's own block names beside
// the one the fixture's run calls by its file: the two entries are one per rung
// the launch has to read, and the second is the one a launch reading the
// configuration's level blocks alone would leave out.
const chainLevelYAML = `model_routing:
    - match: claude-*
      chain:
        - kind: pool
          pool: team
    - match: ` + chainLevelModel + `
      chain:
        - kind: launcher-pool
`

// TestRunGrantsTheTasksLevelModel: a level of the task's own review_levels
// block — what `fugaro run --review-levels` writes — is a rung of the run
// (craft.ModelRungs, agent.levels.<level>.model), and the launch reads it the
// way the run itself resolves it: the grant covers the sources that model
// resolves to by the table, and the gate below refuses a level model no entry
// matches.
//
// The configuration's own level blocks are not that answer: a task's block is
// the layer that writes a level's model last (config.ResolveLevels), so a
// launch reading the file's levels would route a model the run never calls and
// leave the one it does call to fail at its first review.
//
// Mutation (verified, run and restored): reading cfg.Agent.Levels directly
// (launchRunModels' loop before this arm) leaves the launcher-pool source out of
// the grant, and the gate arm below launches a run whose level has no source.
func TestRunGrantsTheTasksLevelModel(t *testing.T) {
	r := newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		chainCheckout(t, f.cloudFixture, chainLaunchYAML)
		f.appendConfig(t, chainLevelYAML)
	})
	r.spec.ProjectLayer = chainLayer(chainLaunchYAML)
	r.spec.ReviewLevels = &config.ReviewLevels{L2: &config.LevelSetting{Model: chainLevelModel}}
	r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	// The level's model first: the rungs are read in the order craft.ModelRungs
	// names, and the levels come before the crafts and agent.model, which are
	// the models the pool-kind source below is asked for.
	want := []creds.GrantSource{
		{Kind: string(routing.KindLauncherPool)},
		{Kind: string(routing.KindPool), Pool: "team"},
	}
	if got := r.req.Sources; !slices.Equal(got, want) {
		t.Errorf("the grant asked for %+v, want %+v: the sources the level's own model reaches by the table, beside the run's other rungs", got, want)
	}
}

// TestRunGrantsNothingWithoutATable: an installation that publishes no table is
// the release-1 one, and its grant is the one it always was — the credentials
// the run's configuration selects, and no sources member at all (omitempty,
// which is what an empty list would fail to be). The table is read from the
// local config and a project that publishes none reaches the same answer twice
// over: the launch asks for no source, and what it sends carries no member for
// a service one release behind to refuse.
func TestRunGrantsNothingWithoutATable(t *testing.T) {
	r := newSlipLaunchRig(t)
	r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if got := r.req.Sources; len(got) != 0 {
		t.Errorf("an installation with no table had the grant ask for %+v, want no sources member at all", got)
	}
	// The wire shape and not only the field: a launcher that sent an empty list
	// would put `"sources":[]` on a service one release behind, which reads the
	// member as a grant naming no source of the new kinds.
	b, err := json.Marshal(r.req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "sources") {
		t.Errorf("the grant this launch sent carries %s, want no sources member at all", b)
	}
}

// emptyPoolLocal declares the pool team with no account and the pool spare with
// one, and a key for a route to go on to.
const emptyPoolLocal = `credentials:
    - {name: spare-token, type: claude-oauth}
pools:
    - name: team
    - name: other
    - name: spare
      members: [spare-token]
`

func emptyPoolLaunch(t *testing.T, config string, node *projectpolicy.Policy) (*launchBudgetFixture, error) {
	t.Helper()
	noAgentSession(t)
	f := newLaunchBudget(t, "off")
	chainCheckout(t, f.cloudFixture, chainLaunchYAML)
	f.appendConfig(t, emptyPoolLocal+config)
	publishEmptyPoolNode(t, f, node)
	_, _, err := runBudget(t)
	return f, err
}

// emptyPoolNode publishes emptyPoolLocal's pools with crafts: a run reads the
// published crafts, never the local file's.
func emptyPoolNode(crafts config.Crafts) *projectpolicy.Policy {
	return &projectpolicy.Policy{
		Version:          projectpolicy.Version,
		Budget:           projectpolicy.Budget{Mode: "observe"},
		AllowRepos:       []string{"github/acme/app"},
		CraftCredentials: []config.Credential{{Name: "spare-token", Type: config.CredentialTypeClaudeOAuth}},
		CraftPools:       []config.Pool{{Name: "team", LegacyOpen: true}, {Name: "spare", Members: []string{"spare-token"}, LegacyOpen: true}},
		Crafts:           &crafts,
	}
}

func publishEmptyPoolNode(t *testing.T, f *launchBudgetFixture, node *projectpolicy.Policy) {
	t.Helper()
	if node == nil {
		return
	}
	b, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	publishPolicy(t, f, string(b))
}

func emptyPoolRoute(sources string) string {
	return "model_routing:\n    - match: claude-*\n      chain: [" + sources + "]\n"
}

// TestALaunchOnAnEmptyPoolIsRefused: a launch with nowhere but an empty pool to
// go is refused before anything is written (D5127).
func TestALaunchOnAnEmptyPoolIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		local  string
		crafts config.Crafts
	}{
		"the route's only pool":      {emptyPoolRoute("{kind: pool, pool: team}"), config.Crafts{}},
		"two empty pools":            {emptyPoolRoute("{kind: pool, pool: team}, {kind: pool, pool: other}"), config.Crafts{}},
		"a craft's access, no table": {"", config.Crafts{Coder: config.Craft{Access: "team"}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := emptyPoolLaunch(t, tc.local, emptyPoolNode(tc.crafts))
			if err == nil || ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "pool team is empty: add an account") {
				t.Fatalf("err = %v, want the empty pool refusal", err)
			}
			if n := len(f.run.Executions()); n != 0 {
				t.Errorf("%d executions were created for a refused launch", n)
			}
			if storedTask(t, f.cloudFixture) {
				t.Error("the refused launch stored its task")
			}
		})
	}
}

// TestALaunchWithASourceAfterAnEmptyPoolGoesOn: a chain that also names the
// launcher's pool, a key or a pool with members is not refused (D5127).
func TestALaunchWithASourceAfterAnEmptyPoolGoesOn(t *testing.T) {
	for name, next := range map[string]string{
		"a key":               "{kind: anthropic}",
		"the launcher's pool": "{kind: launcher-pool}",
		"a pool with members": "{kind: pool, pool: spare}",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := emptyPoolLaunch(t, emptyPoolRoute("{kind: pool, pool: team}, "+next), nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestARetiredAccessToAnEmptyPoolStopsNoRun: where the table serves the run, a
// craft's retired access decides nothing (U3).
func TestARetiredAccessToAnEmptyPoolStopsNoRun(t *testing.T) {
	if _, err := emptyPoolLaunch(t, emptyPoolRoute("{kind: pool, pool: spare}"), emptyPoolNode(config.Crafts{Coder: config.Craft{Access: "team"}})); err != nil {
		t.Fatal(err)
	}
}

// emptyPoolGate asks the launch's gate about spec over a checkout of yaml and
// the local config, with node published where it is not nil.
func emptyPoolGate(t *testing.T, yaml, config string, node *projectpolicy.Policy, spec task.Spec) error {
	t.Helper()
	noAgentSession(t)
	f := newLaunchBudget(t, "off")
	chainCheckout(t, f.cloudFixture, yaml)
	f.appendConfig(t, emptyPoolLocal+config)
	publishEmptyPoolNode(t, f, node)
	spec.Version, spec.Repo, spec.Ref, spec.Workflow, spec.Task = 1, "acme/app", "main", "web", "x"
	spec.ProjectLayer = chainLayer(yaml)
	return fileEnv(t, f.cloudFixture).chainRoutingGate(context.Background(), &spec)
}

const emptyPoolCoderRoutes = `model_routing:
    - match: gpt-*
      chain: [{kind: pool, pool: team}]
    - match: claude-*
      chain: [{kind: pool, pool: spare}]
`

// TestALaunchJudgesOnlyTheCraftsItOpens: D5127 refuses for a model the run can
// call, so a review run is not refused for the coder's.
func TestALaunchJudgesOnlyTheCraftsItOpens(t *testing.T) {
	coder := emptyPoolCoderRoutes + "crafts:\n    coder: {model: gpt-5}\n"
	background := strings.Replace(chainLaunchYAML, "agent:\n", "agent:\n  models: {background: gpt-5}\n", 1)
	for name, tc := range map[string]struct {
		yaml, config string
		spec         task.Spec
		refused      bool
		published    string
	}{
		"a review run, the coder's model": {chainLaunchYAML, coder, task.Spec{Mode: recipe.ModeReview}, false, "gpt-5"},
		"an implement run":                {chainLaunchYAML, coder, task.Spec{}, true, "gpt-5"},
		"the task's model override":       {chainLaunchYAML, emptyPoolCoderRoutes, task.Spec{Overrides: task.Overrides{Model: "gpt-5"}}, true, ""},
		"the background pin":              {background, emptyPoolCoderRoutes, task.Spec{}, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if err := emptyPoolGate(t, tc.yaml, tc.config, emptyPoolNode(config.Crafts{Coder: config.Craft{Model: tc.published}}), tc.spec); (err != nil) != tc.refused {
				t.Errorf("err = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

// TestALaunchIsNotRefusedForAModelItsRunNeverCalls: each of these runs calls
// no model that routes to the empty pool.
func TestALaunchIsNotRefusedForAModelItsRunNeverCalls(t *testing.T) {
	catalog := func(name string) *task.Recipe {
		text, ok := recipe.CatalogText(name)
		if !ok {
			t.Fatalf("no catalog recipe %s", name)
		}
		return &task.Recipe{Name: name, Source: string(recipe.SourceCatalog), SHA256: recipe.Sum(text), YAML: string(text)}
	}
	gpt := config.Craft{Model: "gpt-5"}
	coder := config.Crafts{Coder: gpt}
	both := config.Crafts{Coder: gpt, SeniorReview: gpt}
	const catchAll = `model_routing:
    - match: claude-*
      chain: [{kind: pool, pool: spare}]
    - match: "*"
      chain: [{kind: pool, pool: team}]
`
	selection := strings.Replace(chainLaunchYAML, "    timeouts:", "    test_selection: { loop_budget: 1m, final_budget: 2m }\n    timeouts:", 1)
	premium := strings.Replace(chainLaunchYAML, "agent:\n", "agent:\n  models: {coder: gpt-5, reviewer: claude-sonnet-5-5}\n", 1)
	for name, tc := range map[string]struct {
		yaml, routes string
		crafts       config.Crafts
		spec         task.Spec
	}{
		"a catch-all route and no background": {chainLaunchYAML, catchAll, config.Crafts{}, task.Spec{}},
		"--pr with a review recipe":           {chainLaunchYAML, emptyPoolCoderRoutes, coder, task.Spec{ReviewPRs: []int{7}, Recipe: catalog("review-only")}},
		"a review with test selection": {selection, emptyPoolCoderRoutes, config.Crafts{TestSelector: gpt},
			task.Spec{Mode: recipe.ModeReview, ReviewPRs: []int{7}, Recipe: catalog("review-only")}},
		"premium ignores the coder slot": {premium, emptyPoolCoderRoutes, config.Crafts{}, task.Spec{Recipe: catalog("premium")}},
		"merge-judge": {chainLaunchYAML, emptyPoolCoderRoutes, config.Crafts{Coder: gpt, SeniorReview: gpt, MergeJudge: config.Craft{Model: "claude-sonnet-5-5"}},
			task.Spec{Recipe: catalog("merge-judge")}},
		"troubleshoot":   {chainLaunchYAML, emptyPoolCoderRoutes, both, task.Spec{Recipe: catalog("troubleshoot")}},
		"commit-reports": {chainLaunchYAML, emptyPoolCoderRoutes, coder, task.Spec{Recipe: catalog("commit-reports")}},
		"run-digest":     {chainLaunchYAML, emptyPoolCoderRoutes, coder, task.Spec{Recipe: catalog("run-digest")}},
		"rebase":         {chainLaunchYAML, emptyPoolCoderRoutes, config.Crafts{SeniorReview: gpt}, task.Spec{Recipe: catalog("rebase")}},
		"a stale local craft model": {chainLaunchYAML, emptyPoolCoderRoutes + "crafts:\n    coder: {model: gpt-5}\n",
			config.Crafts{Coder: config.Craft{Model: "claude-sonnet-5-5"}}, task.Spec{}},
	} {
		t.Run(name, func(t *testing.T) {
			// The local file holds what was published, unless the case wrote its own.
			routes := tc.routes
			if !strings.Contains(routes, "crafts:") {
				b, err := json.Marshal(tc.crafts)
				if err != nil {
					t.Fatal(err)
				}
				routes += "crafts: " + string(b) + "\n"
			}
			err := emptyPoolGate(t, tc.yaml, routes, emptyPoolNode(tc.crafts), tc.spec)
			if err != nil {
				t.Error(err)
			}
		})
	}
}

// TestALaunchAsksThePublishedPoolFirst: the service serves from the published
// policy, so a stale local file decides nothing it states.
func TestALaunchAsksThePublishedPoolFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		pool    string
		members []string
		refused bool
	}{
		"published with an account, local empty": {"team", []string{"spare-token"}, false},
		"published empty, local with an account": {"spare", nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			node := &projectpolicy.Policy{
				Version:          projectpolicy.Version,
				Budget:           projectpolicy.Budget{Mode: "observe"},
				CraftCredentials: []config.Credential{{Name: "spare-token", Type: config.CredentialTypeClaudeOAuth}},
				CraftPools:       []config.Pool{{Name: tc.pool, Members: tc.members, LegacyOpen: true}},
			}
			err := emptyPoolGate(t, chainLaunchYAML, emptyPoolRoute("{kind: pool, pool: "+tc.pool+"}"), node, task.Spec{})
			if (err != nil) != tc.refused {
				t.Errorf("err = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

// TestACredentialWinsOverAnEmptyPoolOfItsName: an emptied pool may keep the
// name of a credential (D5125), and the access then means the credential.
func TestACredentialWinsOverAnEmptyPoolOfItsName(t *testing.T) {
	named := config.Credential{Name: "team", Type: config.CredentialTypeClaudeOAuth}
	access := config.Crafts{Coder: config.Craft{Access: "team"}}
	local := strings.Replace(emptyPoolLocal, "credentials:\n", "credentials:\n    - {name: team, type: claude-oauth}\n", 1)
	noAgentSession(t)
	f := newLaunchBudget(t, "off")
	chainCheckout(t, f.cloudFixture, chainLaunchYAML)
	f.appendConfig(t, local+"crafts:\n    coder: {access: team}\n")
	node := emptyPoolNode(access)
	node.CraftCredentials = append(node.CraftCredentials, named)
	publishEmptyPoolNode(t, f, node)
	if _, _, err := runBudget(t); err != nil {
		t.Fatal(err)
	}
}

// TestRunRefusesAnUnroutedModel: a launch of a project that publishes a table —
// and whose table serves this repository — is refused, with the fix and before
// the claim, where no entry matches every model the run can call (R22): the
// task's grade, a level's own model, a craft's model, a pinned role of
// agent.models, agent.model (craft.ModelRungs) and the model override a task
// carries (task.Overrides.Model, the lowest rung of the override family, which
// no launcher in this build writes and a task's own bytes may). A model the
// table does not route is a run with no source to be served from at all, and a
// run that started anyway would stop at its first call with nothing to fix.
//
// The override is the rung no file reaches: a table that routes the
// repository's own model and not the task's override is a run whose every stage
// but the override's would be served. Nothing on the command line writes that
// field, so that arm asks the gate the launch asks, with the spec a launch is
// handed.
//
// Mutation (verified, run and restored): dropping the gate from
// freshLaunchGates launches both arms — a run with no source to be served from
// is started, execution and all.
