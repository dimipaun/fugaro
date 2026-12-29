package cli

//fugaro:labels run

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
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

// emptyPoolLocal declares the pools team and other with no account and the pool
// spare with one.
const emptyPoolLocal = `credentials:
    - {name: spare-token, type: claude-oauth}
pools:
    - name: team
    - name: other
    - name: spare
      members: [spare-token]
`

func emptyPoolRoute(sources string) string {
	return "model_routing:\n    - match: claude-*\n      chain: [" + sources + "]\n"
}

// emptyPoolLaunch launches over local appended to emptyPoolLocal, with a
// published pool where one is given, and returns the lines that say a pool is
// empty.
func emptyPoolLaunch(t *testing.T, yaml, local string, published ...config.Pool) []string {
	t.Helper()
	noAgentSession(t)
	f := newLaunchBudget(t, "off")
	chainCheckout(t, f.cloudFixture, yaml)
	f.appendConfig(t, local)
	if len(published) > 0 {
		b, err := json.Marshal(&projectpolicy.Policy{
			Version:          projectpolicy.Version,
			Budget:           projectpolicy.Budget{Mode: "observe"},
			AllowRepos:       []string{"github/acme/app"},
			CraftCredentials: []config.Credential{{Name: "spare-token", Type: config.CredentialTypeClaudeOAuth}},
			CraftPools:       published,
		})
		if err != nil {
			t.Fatal(err)
		}
		publishPolicy(t, f, string(b))
	}
	_, stderr, err := runBudget(t)
	if err != nil {
		t.Fatalf("the launch did not go on: %v", err)
	}
	if n := len(f.run.Executions()); n != 1 {
		t.Fatalf("%d executions, want 1", n)
	}
	var lines []string
	for line := range strings.Lines(stderr) {
		if strings.Contains(line, "is empty") {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return lines
}

const teamIsEmpty = "warning: pool team is empty: add an account"

// TestALaunchOnAnEmptyPoolWarns: a launch with only empty pools to go to goes
// on and says so, one line per pool (D5127).
func TestALaunchOnAnEmptyPoolWarns(t *testing.T) {
	for name, tc := range map[string]struct {
		local string
		want  []string
	}{
		"the route's only pool": {emptyPoolRoute("{kind: pool, pool: team}"), []string{teamIsEmpty}},
		"two empty pools": {emptyPoolRoute("{kind: pool, pool: team}, {kind: pool, pool: other}"),
			[]string{"warning: pool other is empty: add an account", teamIsEmpty}},
		"a craft's access, no table": {"crafts:\n    coder: {access: team}\n", []string{teamIsEmpty}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := emptyPoolLaunch(t, chainLaunchYAML, emptyPoolLocal+tc.local); !slices.Equal(got, tc.want) {
				t.Errorf("warned %q, want %q", got, tc.want)
			}
		})
	}
}

// TestALaunchNamingNoModelStillWarnsOfAnEmptyPool: the run takes its model at
// run time, so the routes themselves are judged.
func TestALaunchNamingNoModelStillWarnsOfAnEmptyPool(t *testing.T) {
	yaml := strings.Replace(chainLaunchYAML, "  model: claude-sonnet-5-5\n", "", 1)
	got := emptyPoolLaunch(t, yaml, emptyPoolLocal+emptyPoolRoute("{kind: pool, pool: team}"))
	if !slices.Equal(got, []string{teamIsEmpty}) {
		t.Errorf("warned %q, want %q", got, teamIsEmpty)
	}
}

// TestALaunchRoutedToTheLaunchersPoolFirst is the chain `fugaro update`
// publishes: the warning is for a launcher known to have no pool of their own.
func TestALaunchRoutedToTheLaunchersPoolFirst(t *testing.T) {
	local := emptyPoolLocal + proxiedBlock + emptyPoolRoute("{kind: launcher-pool}, {kind: pool, pool: team}")
	noModel := strings.Replace(chainLaunchYAML, "  model: claude-sonnet-5-5\n", "", 1)
	for name, tc := range map[string]struct {
		yaml string
		mine []credsvc.PersonalPoolRecord
		err  error
		want []string
	}{
		"no pool of their own":          {chainLaunchYAML, nil, nil, []string{teamIsEmpty}},
		"no pool, and no model named":   {noModel, nil, nil, []string{teamIsEmpty}},
		"their own pool":                {chainLaunchYAML, []credsvc.PersonalPoolRecord{{Pool: "mine", Members: []string{"a"}}}, nil, nil},
		"their pools could not be read": {chainLaunchYAML, nil, errors.New("unavailable"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			prev := accountsPoolPersonalListDo
			accountsPoolPersonalListDo = func(context.Context, string) ([]credsvc.PersonalPoolRecord, error) { return tc.mine, tc.err }
			t.Cleanup(func() { accountsPoolPersonalListDo = prev })
			if got := emptyPoolLaunch(t, tc.yaml, local); !slices.Equal(got, tc.want) {
				t.Errorf("warned %q, want %q", got, tc.want)
			}
		})
	}
}

// TestALaunchWithAnotherSourceDoesNotWarnOfAnEmptyPool: another source with an
// account, a retired access the table overrides (U3), a credential of the
// pool's name, and a catch-all route no unset model goes to.
func TestALaunchWithAnotherSourceDoesNotWarnOfAnEmptyPool(t *testing.T) {
	named := strings.Replace(emptyPoolLocal, "credentials:\n", "credentials:\n    - {name: team, type: claude-oauth}\n", 1)
	for name, local := range map[string]string{
		"a key":               emptyPoolLocal + emptyPoolRoute("{kind: pool, pool: team}, {kind: anthropic}"),
		"the launcher's pool": emptyPoolLocal + emptyPoolRoute("{kind: pool, pool: team}, {kind: launcher-pool}"),
		"a pool with members": emptyPoolLocal + emptyPoolRoute("{kind: pool, pool: team}, {kind: pool, pool: spare}"),
		"a retired access":    emptyPoolLocal + emptyPoolRoute("{kind: pool, pool: spare}") + "crafts:\n    coder: {access: team}\n",
		"a credential's name": named + "crafts:\n    coder: {access: team}\n",
		"a catch-all route": emptyPoolLocal + emptyPoolRoute("{kind: pool, pool: spare}") +
			"    - match: \"*\"\n      chain: [{kind: pool, pool: team}]\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got := emptyPoolLaunch(t, chainLaunchYAML, local); got != nil {
				t.Errorf("warned %q", got)
			}
		})
	}
}

// TestALaunchAsksThePublishedPoolFirst: the service serves from the published
// policy, so a stale local file decides nothing it states.
func TestALaunchAsksThePublishedPoolFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		pool config.Pool
		want []string
	}{
		"published with an account, local empty": {config.Pool{Name: "team", Members: []string{"spare-token"}, LegacyOpen: true}, nil},
		"published empty, local with an account": {config.Pool{Name: "spare", LegacyOpen: true},
			[]string{"warning: pool spare is empty: add an account"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := emptyPoolLaunch(t, chainLaunchYAML, emptyPoolLocal+emptyPoolRoute("{kind: pool, pool: "+tc.pool.Name+"}"), tc.pool)
			if !slices.Equal(got, tc.want) {
				t.Errorf("warned %q, want %q", got, tc.want)
			}
		})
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
