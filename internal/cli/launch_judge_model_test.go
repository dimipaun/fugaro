package cli

//fugaro:labels validate

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const launchJudgeYAML = `version: 1
project: aurora
git: { provider: github, base_branch: develop }
budget: { allowed_models: [%s] }
agent:
  model: claude-opus-4-1
  crafts:
    merge-judge: { %s }
workflows:
  svc: { commands: { build: sh build.sh, test: sh test.sh } }
`

const launchJudgeRoute = "providers:\n" +
	"  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n    auth: bearer\n" +
	"    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n"

const launchJudgePrice = "model_prices:\n  \"deepseek/deepseek-v4.1-flash\": { input_per_m: 1, output_per_m: 2 }\n"

func launchJudge(t *testing.T, allowed, model, lc string, args ...string) (error, int) {
	t.Helper()
	noAgentSession(t)
	f := newCloudFixture(t)
	if lc != "" {
		f.appendConfig(t, lc)
	}
	y := fmt.Sprintf(launchJudgeYAML, allowed, modelKey(model))
	configSkewCheckout(t, f, y)
	publishedLayer(t, f, layerPins(y))
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releasePolicy)
	_, _, err := execute(t, append([]string{"run", "--run-id", "20261008-100000-abcd"}, append(args, "A task")...)...)
	return err, len(f.run.Executions())
}

// TestLaunchJudgesTheJudgeModel: the merge judge's own model gets the checks
// the run's bootstrap gives it, so a launch the run would refuse is refused
// before any execution exists. A recipe that never judges leaves the craft
// unread.
func TestLaunchJudgesTheJudgeModel(t *testing.T) {
	const dm = "deepseek/deepseek-v4.1-flash"
	refused := func(t *testing.T, err error, n int, want string) {
		t.Helper()
		if ExitCode(err) != ExitUserError {
			t.Fatalf("err = %v (exit %d), want the judge refused", err, ExitCode(err))
		}
		for _, w := range []string{"the crafts this run would resolve cannot be served", "agent.crafts.merge-judge.model", want} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("the refusal does not say %q: %v", w, err)
			}
		}
		if n != 0 {
			t.Errorf("%d executions for a refused launch", n)
		}
	}
	t.Run("off the allow-list", func(t *testing.T) {
		err, n := launchJudge(t, "claude-opus-4-1", dm, launchJudgeRoute+launchJudgePrice, "--recipe", "merge-judge")
		refused(t, err, n, "is not an allowed model")
	})
	t.Run("no route", func(t *testing.T) {
		err, n := launchJudge(t, "claude-opus-4-1, "+dm, dm, launchJudgePrice, "--recipe", "merge-judge")
		refused(t, err, n, dm)
	})
	t.Run("no price", func(t *testing.T) {
		const um = "deepseek/unpriced-model"
		err, n := launchJudge(t, "claude-opus-4-1, "+um, um, launchJudgeRoute+launchJudgePrice, "--recipe", "merge-judge")
		refused(t, err, n, "price")
	})
	t.Run("a recipe without a judge reads no judge craft", func(t *testing.T) {
		err, n := launchJudge(t, "claude-opus-4-1", dm, "")
		if err != nil || n != 1 {
			t.Fatalf("the launch of a recipe that never judges: err = %v, %d executions", err, n)
		}
	})
	t.Run("a judge with no model of its own runs the coder's and launches", func(t *testing.T) {
		err, n := launchJudge(t, "claude-opus-4-1", "", "", "--recipe", "merge-judge")
		if err != nil || n != 1 {
			t.Fatalf("a judge naming no model: err = %v, %d executions", err, n)
		}
	})
	t.Run("a judge that is served launches", func(t *testing.T) {
		err, n := launchJudge(t, "claude-opus-4-1, "+dm, dm, launchJudgeRoute+launchJudgePrice, "--recipe", "merge-judge")
		if err != nil || n != 1 {
			t.Fatalf("a served judge: err = %v, %d executions", err, n)
		}
	})
}

func modelKey(m string) string {
	if m == "" {
		return ""
	}
	return "model: " + m
}

const launchJudgeAccessYAML = `version: 1
project: aurora
git: { provider: github, base_branch: develop }
budget: { allowed_models: [claude-opus-4-1, vendor/model-a] }
agent:
  model: claude-opus-4-1
  crafts:
    merge-judge: { model: vendor/model-a }
workflows:
  svc: { commands: { build: sh build.sh, test: sh test.sh } }
`

// launchJudgeAccess launches a merge-judge run whose published node gives the
// judge the openrouter credential or-main, with a provider entry named
// provider claiming vendor/*: the credential is served only where the entry
// carries its name.
func launchJudgeAccess(t *testing.T, provider string) (error, int) {
	t.Helper()
	noAgentSession(t)
	f := newCloudFixture(t)
	f.appendConfig(t, "credentials:\n  - { name: or-main, type: openrouter }\n"+
		"providers:\n  "+provider+":\n    kind: anthropic-compat\n    base_url: https://example.invalid/api\n    auth: bearer\n"+
		"    secret: or-api-key\n    models: [\"vendor/*\"]\n"+
		"model_prices:\n  \"vendor/model-a\": { input_per_m: 1, output_per_m: 2 }\n")
	f.ledgerDB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.ledgerDB.Set(projectpolicy.PathShared(), json.RawMessage(withLaunchJob(
		fmt.Sprintf(`{"version":%d,"budget":{"mode":"observe","per_run_usd":5},"allow_repos":["github/acme/other"],`+
			`"craft_credentials":[{"name":"or-main","type":"openrouter"}],`+
			`"crafts":{"merge-judge":{"access":"or-main"}}}`, projectpolicy.Version))))
	configSkewCheckout(t, f, launchJudgeAccessYAML)
	publishedLayer(t, f, layerPins(launchJudgeAccessYAML))
	writeBuildRecord(t, f, mustSlug("github", "acme/other"), "svc", releasePolicy)
	_, _, err := execute(t, "run", "--run-id", "20261008-100000-abcd", "--recipe", "merge-judge", "A task")
	return err, len(f.run.Executions())
}

// TestLaunchJudgesTheJudgeAccess: the judge's access is its own craft's, and
// an openrouter credential the repository has no provider entry for serves it
// nothing, so the launch refuses it with the sentence the model half's check
// gives every craft, before any execution exists.
func TestLaunchJudgesTheJudgeAccess(t *testing.T) {
	err, n := launchJudgeAccess(t, "other-route")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("err = %v (exit %d), want the judge's access refused", err, ExitCode(err))
	}
	for _, want := range []string{
		"the crafts this run would resolve cannot be served",
		"agent.crafts.merge-judge.model",
		"cannot be served by this craft's access: the credential `or-main` is not one `acme/other` may use",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if n != 0 {
		t.Errorf("%d executions for a refused launch", n)
	}
	if err, n := launchJudgeAccess(t, "or-main"); err != nil || n != 1 {
		t.Errorf("a credential its provider entry names: err = %v, %d executions, want a launch", err, n)
	}
}
