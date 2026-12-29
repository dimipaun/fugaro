package cli

//fugaro:labels run

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// The tests here pin T4 of docs/engines/implementation-plan.md: `fugaro run
// --engine` writes task.Spec.Engine (a name, never a model, D4130), a name the
// published node's catalog does not hold is refused before anything is written,
// the launch's own checks judge the models the run will use — the engine's
// lineup, each craft's access included (D4136) — and a --pr follow-up carries
// the engine its pull request's latest run recorded unless --engine replaces it
// (D4129, D4137).

// publishEngines writes body as the published policy node the launch reads, on
// top of the launch job mapping every fixture needs. It is the engines half of
// what a publish carries (projectpolicy.Policy.Engines/Engine): a test writing
// them here is the project layer the owner published.
func publishEngines(t *testing.T, f *cloudFixture, body string) {
	t.Helper()
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(withLaunchJob(
		`{"version":16,"allow_repos":["*"],`+body+`}`)))
}

// runEngineRepoYAML is the file the engine launch tests check out: a
// repository of aurora whose own models are the project layer's, so a launch
// resolves a run it can serve and the engine is the only thing that moves.
const runEngineRepoYAML = `version: 1
project: aurora
git: { provider: github, base_branch: develop }
agent:
  model: claude-sonnet-5-5
  models: { reviewer: claude-opus-5 }
workflows:
  svc: { commands: { build: sh build.sh, test: sh test.sh } }
`

// engineCatalog is the catalog the launch tests publish: one engine whose two
// required crafts name two priced models, so a launch of it is served.
const engineCatalog = `"engines":{"fast":{"crafts":{"coder":{"model":"claude-opus-5"},"senior-review":{"model":"claude-sonnet-5-5"}}}},"engine":{"default":"fast"}`

// engineCheckout is the world an engine launch test starts from: a checkout of
// acme/other with its pins published as the project layer, and the job image
// its workflow runs.
func engineCheckout(t *testing.T, f *cloudFixture, repoYAML string) {
	t.Helper()
	configSkewCheckout(t, f, repoYAML)
	publishedLayer(t, f, layerPins(repoYAML))
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releasePolicy)
}

// TestRunEngineWritesTheName: --engine writes task.Spec.Engine, a name and
// never a model (D4130), and a launch that asks for none writes no such field
// at all — its task stays byte-identical to what the previous release wrote.
func TestRunEngineWritesTheName(t *testing.T) {
	f := newCloudFixture(t)
	publishEngines(t, f, engineCatalog)

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261213-100000-abcd", "--engine", "fast", "A task"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, "20261213-100000-abcd").Engine; got != "fast" {
		t.Fatalf("engine = %q, want the flag's", got)
	}
	if wire := taskJSON(t, f, "20261213-100000-abcd"); !strings.Contains(wire, `"engine": "fast"`) {
		t.Fatalf("task.json carries no engine: %s", wire)
	}

	f2 := newCloudFixture(t)
	publishEngines(t, f2, engineCatalog)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261213-100100-abcd", "A task"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f2, "20261213-100100-abcd").Engine; got != "" {
		t.Fatalf("a launch with no --engine carries engine %q, want none", got)
	}
}

// TestRunEngineUnknownIsRefusedNamingTheList: a name the catalog does not hold
// is a launcher's mistake refused before anything is written, in one line
// listing the names the catalog does hold — the resolver reports a request's
// name whether the catalog has it or not (D4130), so the launch is where it is
// judged.
func TestRunEngineUnknownIsRefusedNamingTheList(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, `"engines":{"fast":{"crafts":{"coder":{"model":"claude-opus-5"},"senior-review":{"model":"claude-sonnet-5-5"}}},"slow":{"crafts":{"coder":{"model":"claude-opus-5"},"senior-review":{"model":"claude-sonnet-5-5"}}}},"engine":{"default":"fast"}`)

	_, _, err := execute(t, "run", "--run-id", "20261213-100200-abcd", "--engine", "nope", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("the launch: err = %v (exit %d), want the unknown engine refused", err, ExitCode(err))
	}
	for _, want := range []string{"--engine nope", "fast", "slow"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if e := unknownEngineErr("nope", nil, true).Error(); !strings.Contains(e, "fugaro engines set") || strings.Contains(e, "project layer") {
		t.Errorf("with no engine published, the refusal does not name the command that defines one: %s", e)
	}
	if n := len(f.run.Executions()); n != 0 {
		t.Errorf("%d executions were created for a refused launch", n)
	}
	if storedTask(t, f) {
		t.Error("the refused launch stored its task")
	}
}

// TestEngineModelPassesTheLaunchChecks: the launch judges the models the run
// will use, and with no --engine that is the project's own engine — the answer
// the runner reaches (engine.Resolve) — so a project whose default engine names
// a model the checks refuse is refused at the launch, naming the engine's own
// key. The engine is the only document that names these models, so a launcher
// that did not resolve it would serve the launch and the run would die at
// bootstrap.
func TestEngineModelPassesTheLaunchChecks(t *testing.T) {
	noAgentSession(t)
	t.Run("an engine the checks serve launches", func(t *testing.T) {
		f := newCloudFixture(t)
		engineCheckout(t, f, runEngineRepoYAML)
		publishEngines(t, f, engineCatalog)
		if _, _, err := execute(t, "run", "--run-id", "20261213-100300-abcd", "--engine", "fast", "A task"); err != nil {
			t.Fatalf("the launch refused an engine it can serve: %v", err)
		}
		if n := len(f.run.Executions()); n != 1 {
			t.Errorf("%d executions were created, want one: the launch was served", n)
		}
	})
	t.Run("the project's own engine is judged with no --engine", func(t *testing.T) {
		f := newCloudFixture(t)
		engineCheckout(t, f, runEngineRepoYAML)
		publishEngines(t, f, `"engines":{"bad":{"crafts":{"coder":{"model":"claude-opus-9-9"},"senior-review":{"model":"claude-sonnet-5-5"}}}},"engine":{"default":"bad"}`)
		_, _, err := execute(t, "run", "--run-id", "20261213-100400-abcd", "A task")
		if ExitCode(err) != ExitUserError {
			t.Fatalf("the launch: err = %v (exit %d), want the project's engine judged", err, ExitCode(err))
		}
		for _, want := range []string{"engines.bad.crafts.coder.model", "has no price"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not say %q: %v", want, err)
			}
		}
		if strings.Contains(err.Error(), "defaults.engines") {
			t.Errorf("the refusal names the repos file's key, and the model is read from the local config: %v", err)
		}
		if storedTask(t, f) {
			t.Error("the refused launch stored its task")
		}
	})
}

// enginePoolConfig is the installation config the pool test appends: a provider
// that serves one model family, the credential that reaches it, and a pool of
// that one member — a pool whose member cannot serve a Claude model.
const enginePoolConfig = `providers:
  orx:
    kind: anthropic-compat
    base_url: https://openrouter.example/api
    auth: bearer
    secret: orx-api-key
    models: ["deepseek/*"]
credentials:
  - name: orx
    type: openrouter
pools:
  - name: cheap-pool
    members: [orx]
`

// TestEngineModelOnAPoolThatCannotServeItIsRefused: a craft whose access names
// a pool is admitted only if every member serves the model it runs (D1637), and
// the model is the engine's (D4136) — so a pool whose member serves another
// family and not the engine's model is refused at the launch, naming the
// craft's access key. A launcher that judged the craft's own model, or skipped
// the pool rule until the run, would pay for a job whose bootstrap refuses the
// task.
func TestEngineModelOnAPoolThatCannotServeItIsRefused(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	f.appendConfig(t, enginePoolConfig)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, `"engines":{"fast":{"crafts":{"coder":{"model":"claude-opus-5"},"senior-review":{"model":"claude-sonnet-5-5"}}}},"engine":{"default":"fast"},"crafts":{"coder":{"access":"cheap-pool"}}`)

	_, _, err := execute(t, "run", "--run-id", "20261213-100500-abcd", "--engine", "fast", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("the launch: err = %v (exit %d), want the pool refused", err, ExitCode(err))
	}
	for _, want := range []string{"crafts.coder.access", "does not serve claude-opus-5"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if storedTask(t, f) {
		t.Error("the refused launch stored its task")
	}
}

// TestLaunchMirrorsTheEngineWrite: D4136's write puts the engine's level crafts
// into the running levels and overwrites a level's own model, so the launch's
// checks judge the engine's level craft — not the level's slot, which the write
// passes over. The layer here writes level 1's own model, and the engine names
// the first-line review craft a model the allow-list leaves out: a launch that
// did not mirror the engine's level write would read the level's own model and
// serve a run whose bootstrap refuses the craft the engine named.
func TestLaunchMirrorsTheEngineWrite(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	engineCheckout(t, f, `version: 1
project: aurora
git: { provider: github, base_branch: develop }
budget: { allowed_models: [claude-sonnet-5-5, claude-opus-5] }
agent:
  model: claude-sonnet-5-5
  models: { reviewer: claude-opus-5 }
  first_line_review: on
  levels: { l1: { model: claude-opus-5 } }
workflows:
  svc: { commands: { build: sh build.sh, test: sh test.sh } }
`)
	publishEngines(t, f, `"engines":{"fast":{"crafts":{"coder":{"model":"claude-opus-5"},"review":{"model":"claude-fable-5-1"},"senior-review":{"model":"claude-sonnet-5-5"}}}},"engine":{"default":"fast"}`)

	_, _, err := execute(t, "run", "--run-id", "20261213-100600-abcd", "--engine", "fast", "A task")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("the launch: err = %v (exit %d), want the engine's level craft refused", err, ExitCode(err))
	}
	for _, want := range []string{"engines.fast.crafts.review.model", "claude-fable-5-1", "is not an allowed model"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "defaults.engines") {
		t.Errorf("the refusal names the repos file's key, and the model is read from the local config: %v", err)
	}
	if storedTask(t, f) {
		t.Error("the refused launch stored its task")
	}
}

// seedRootEngine gives the fixture a first run on PR 7 whose record names
// engine, which is what a --pr follow-up carries (D4129).
func seedRootEngine(t *testing.T, f *cloudFixture, engine string) {
	t.Helper()
	seedRoot(t, f, rootID, time.Now().Add(-72*time.Hour))
	rec := prRecord(rootID, "", 7, 1)
	if engine != "" {
		rec.Engine = &runstore.EngineRecord{Name: engine, From: "request"}
	}
	writeRecord(t, f, rootID, rec)
}

// TestFollowUpCarriesTheRecordedEngine: a --pr follow-up keeps the engine its
// pull request's latest run recorded, as it keeps the recipe and the tier
// (D4129) — without it a chain that started under an engine would silently drop
// it on the next round.
func TestFollowUpCarriesTheRecordedEngine(t *testing.T) {
	f := newCloudFixture(t)
	seedRootEngine(t, f, "fast")
	publishEngines(t, f, engineCatalog)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).Engine; got != "fast" {
		t.Fatalf("the follow-up carries engine %q, want the one its run recorded", got)
	}
}

// TestFollowUpEngineFlagReplacesIt: --engine is the narrower rank (D4124), so a
// follow-up that names one runs under the flag's engine rather than the one its
// pull request recorded.
func TestFollowUpEngineFlagReplacesIt(t *testing.T) {
	f := newCloudFixture(t)
	seedRootEngine(t, f, "fast")
	publishEngines(t, f, `"engines":{"fast":{"crafts":{"coder":{"model":"claude-opus-5"},"senior-review":{"model":"claude-sonnet-5-5"}}},"slow":{"crafts":{"coder":{"model":"claude-sonnet-5-5"},"senior-review":{"model":"claude-opus-5"}}}},"engine":{"default":"fast"}`)
	if _, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "--engine", "slow", "also rename x"); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f, fuID).Engine; got != "slow" {
		t.Fatalf("the follow-up carries engine %q, want the flag's", got)
	}
}

// TestFollowUpRemovedEngineIsRefused: a carried engine the catalog no longer
// holds is refused at the launch, naming the record it came from and the
// catalog's own names, and offering --engine as the way to another (D4137).
// The refusal names the cause it has: no --engine was passed, so it must not
// tell its reader to drop a flag that is not there, nor read as though the
// launcher had mistyped a name the pull request's own runs recorded.
func TestFollowUpRemovedEngineIsRefused(t *testing.T) {
	f := newCloudFixture(t)
	seedRootEngine(t, f, "gone")
	publishEngines(t, f, engineCatalog)
	_, _, err := execute(t, "run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID, "also rename x")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("the follow-up: err = %v (exit %d), want the carried engine refused", err, ExitCode(err))
	}
	for _, want := range []string{`the pull request's engine "gone" is gone`, "pass --engine as one of fast"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "drop --engine") {
		t.Errorf("the refusal tells the reader to drop a flag this launch never passed: %v", err)
	}
	if e := unknownEngineErr("gone", nil, false).Error(); !strings.Contains(e, "fugaro engines set") || strings.Contains(e, "project layer") {
		t.Errorf("with no engine published, the refusal does not name the command that defines one: %s", e)
	}
	if storedTask(t, f) {
		t.Error("the refused follow-up stored its task")
	}
}

// TestLaunchRunModelsCarryTheEnginesModels: the grant, the routing gate and the
// pool gate read launchRunModels, so an engine's coder model and a level craft
// model it writes over a level's own must be in it: a grant without the source
// of one is refused by the credentials service mid-run, after the job is paid.
func TestLaunchRunModelsCarryTheEnginesModels(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	env := fileEnv(t, f)
	env.policy = policyReadOnce{done: true, found: true, p: &projectpolicy.Policy{
		Engines: config.Engines{"fast": {Crafts: map[string]config.Craft{
			config.CraftCoder:        {Model: "claude-fable-5-1"},
			config.CraftSeniorReview: {Model: "claude-opus-5"},
		}}},
	}}
	spec := &task.Spec{Version: 1, Repo: "acme/app", Engine: "fast"}
	models := launchRunModels(context.Background(), env, spec)
	for _, want := range []string{"claude-fable-5-1", "claude-opus-5"} {
		if !slices.Contains(models, want) {
			t.Errorf("launchRunModels = %v, want the engine's %s in it", models, want)
		}
	}
}

// TestUnknownEngineErrFitsTheLine: each of the four refusals is one line of at
// most 140 characters at the longest engine name, with twelve engines of that
// length published, and still ends in its fix. The two that list the catalog
// cut the list and count the rest; no name is cut in half.
func TestUnknownEngineErrFitsTheLine(t *testing.T) {
	long := strings.Repeat("e", 32)
	cat := config.Engines{}
	for i := 0; i < 12; i++ {
		cat[strings.Repeat(string(rune('a'+i)), 32)] = config.Engine{}
	}
	first := strings.Repeat("a", 32)
	for _, tt := range []struct {
		name  string
		cat   config.Engines
		asked bool
		want  []string
	}{
		{"asked, none published", nil, true, []string{"--engine " + long, "`fugaro engines set`", "`fugaro update`", ", or drop --engine"}},
		{"asked, a catalog", cat, true, []string{"--engine " + long, first + ", and 11 more", ", or drop --engine"}},
		{"carried, none published", nil, false, []string{`the pull request's engine "` + long + `"`, "`fugaro engines set`", "`fugaro update`"}},
		{"carried, a catalog", cat, false, []string{`the pull request's engine "` + long + `"`, "pass --engine as one of " + first + ", and 11 more"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := unknownEngineErr(long, tt.cat, tt.asked).Error()
			if len(e) > 140 || strings.Contains(e, "\n") {
				t.Errorf("the refusal is %d characters, want one line of at most 140: %s", len(e), e)
			}
			for _, want := range tt.want {
				if !strings.Contains(e, want) {
					t.Errorf("the refusal does not say %q: %s", want, e)
				}
			}
			if !tt.asked && strings.Contains(e, "drop --engine") {
				t.Errorf("the refusal tells the reader to drop a flag the launch never passed: %s", e)
			}
		})
	}
}

// TestRunEngineNamesAFailedPolicyRead: an engine launch whose policy read
// fails names that read, not a catalog it never saw (#6897).
func TestRunEngineNamesAFailedPolicyRead(t *testing.T) {
	noAgentSession(t)
	f := newCloudFixture(t)
	engineCheckout(t, f, runEngineRepoYAML)
	publishEngines(t, f, engineCatalog)
	f.budget.DB.DenyRead(projectpolicy.PathShared())

	_, _, err := execute(t, "run", "--run-id", "20261213-100700-abcd", "--engine", "fast", "A task")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "read its own policy") {
		t.Fatalf("the launch: err = %v (exit %d), want the failed read named", err, ExitCode(err))
	}
	if strings.Contains(err.Error(), "published") {
		t.Errorf("the refusal blames the catalog: %v", err)
	}
	if storedTask(t, f) {
		t.Error("the refused launch stored its task")
	}
}
