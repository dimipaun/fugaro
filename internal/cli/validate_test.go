package cli

//fugaro:labels validate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing/catalog"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/tier"
)

const cliMinimalYAML = `version: 1
project: aurora
git: { provider: github }
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
`

// cliPinnedYAML is cliMinimalYAML with the three role models named, for the
// tests that validate the file with a project config in reach: the price rules
// hold in every mode now (AB3, D3020), so a file that names no model is refused
// there before the warning the test is about.
var cliPinnedYAML = strings.Replace(cliMinimalYAML, "workflows:", "agent:\n"+pinnedAgent+"\nworkflows:", 1)

// writeConfig writes body as the fixture's fugaro.yaml, qualifying it first
// (pinnedBody): the file keeps every line it wrote and gains the anchor a
// project layer is matched against, and the keys a repository may no longer
// decide — the ones config.LiftedKeys lists — are published as aurora's project
// layer, which is where a run reads them (S1, D3237). A body that names none of
// them is written exactly as it came.
func writeConfig(t *testing.T, body string) string {
	t.Helper()
	return writeRawConfig(t, pinnedBody(t, body))
}

// writeRawConfig is writeConfig with the body written exactly as given: for a
// fixture about the file's own bytes — a golden, a parse refusal, a file whose
// keys are already in their final place.
func writeRawConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fugaro.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidateValid(t *testing.T) {
	out, _, err := execute(t, "validate", writeConfig(t, cliMinimalYAML))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "is valid") {
		t.Fatalf("output = %q", out)
	}
}

func TestValidateJSONProblems(t *testing.T) {
	path := writeConfig(t, strings.Replace(cliMinimalYAML, "github", "gitlab", 1))
	out, _, err := execute(t, "validate", "--json", path)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit code = %d, want %d (err %v)", ExitCode(err), ExitUserError, err)
	}
	var got validateOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if got.Valid || len(got.Problems) != 1 || got.Problems[0].Path != "git.provider" {
		t.Fatalf("got %+v", got)
	}
}

func TestValidateChecksFiles(t *testing.T) {
	path := writeConfig(t, strings.Replace(cliMinimalYAML, "sh build.sh", "./build.sh", 1))
	out, _, err := execute(t, "validate", path)
	if err == nil || !strings.Contains(out, "workflows.app.commands.build: ./build.sh does not exist") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

// cliBaseYAML is cliMinimalYAML's workflow with no base: (the default
// Fugaro base), and no image.tools, dockerfile: or mise config: exactly
// what CheckWarnings' "installs no language runtime" warning is for.
const cliBaseYAML = `version: 1
project: aurora
git: { provider: github }
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
`

// TestValidateWarnsNoLanguageRuntime pins config.CheckWarnings' wiring into
// `fugaro validate` (internal/cli/validate.go's one call to it): a Fugaro-
// base workflow with no mise config and no image.tools is valid but prints
// the warning, in both the plain and --json forms.
func TestValidateWarnsNoLanguageRuntime(t *testing.T) {
	path := writeConfig(t, cliBaseYAML)
	out, errOut, err := execute(t, "validate", path)
	if err != nil {
		t.Fatalf("out=%q errOut=%q err=%v", out, errOut, err)
	}
	if !strings.Contains(errOut, "warning: workflows.app: no mise.toml, .tool-versions or image.tools") {
		t.Fatalf("errOut = %q", errOut)
	}
	out, _, err = execute(t, "validate", "--json", path)
	if err != nil {
		t.Fatal(err)
	}
	var got validateOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	// The warnings about the project layer are the fixture's own and not what
	// this test counts: a file that names a project and no gcp_project: is one
	// no layer applies to (L9), which carries a warning of its own, and one
	// whose layer is published carries the line naming it.
	if rest := aside(got.Warnings); !got.Valid || len(rest) != 1 || rest[0].Path != "workflows.app" {
		t.Fatalf("got %+v", got)
	}
}

// aside drops the project layer's own warnings, which every validate over a
// fixture whose file is anchored carries: what is left is what the test counts.
func aside(ps []config.Problem) []config.Problem {
	out := make([]config.Problem, 0, len(ps))
	for _, p := range ps {
		if p.Path != "project layer" {
			out = append(out, p)
		}
	}
	return out
}

// cliImageKeysYAML is cliBaseYAML with the three baked-only keys a shared job
// goes past — dockerfile: on one workflow, image.apt and rebuild: on another,
// because image: and dockerfile: are mutually exclusive — which `fugaro
// validate` names the way `fugaro update` does (R3, AS7).
const cliImageKeysYAML = `version: 1
project: aurora
git: { provider: github }
workflows:
  app: { dockerfile: .fugaro/app.Dockerfile, commands: { build: sh build.sh, test: sh test.sh } }
  api: { image: { apt: [jq] }, checkout: shared, resources: { cpu: 4, memory: 8Gi }, rebuild: { paths: [go.mod] }, commands: { build: sh build.sh, test: sh test.sh } }
`

// TestValidatePrintsIgnoredKeys pins R3's second half (AS7): a file that keeps
// the image keys a shared job ignores is told, and told valid — the keys warn
// and are never refused — in the plain and --json forms alike.
func TestValidatePrintsIgnoredKeys(t *testing.T) {
	path := writeConfig(t, cliImageKeysYAML)
	if err := os.MkdirAll(filepath.Join(filepath.Dir(path), ".fugaro"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".fugaro", "app.Dockerfile"), []byte("ARG FUGARO_BASE\nFROM ${FUGARO_BASE}\nRUN git clone \"$REPO_URL\" /work/repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// key -> the workflow that writes it, so each line is read at its own path.
	// checkout: and resources: are two the resolution drops off the workflow, and
	// the one warning names them anyway (IM1), which is what docs/checkout.md
	// promises of this command.
	keys := map[string]string{
		"image:": "workflows.api", "checkout:": "workflows.api", "resources:": "workflows.api",
		"rebuild:": "workflows.api", "dockerfile:": "workflows.app",
	}
	out, errOut, err := execute(t, "validate", path)
	if err != nil {
		t.Fatalf("out=%q errOut=%q err=%v, want the keys warned about and never refused", out, errOut, err)
	}
	if !strings.Contains(out, "is valid") {
		t.Fatalf("out = %q, want valid", out)
	}
	for key, wf := range keys {
		var line string
		for _, l := range strings.Split(errOut, "\n") {
			if strings.Contains(l, "warning: "+wf+":") {
				line = l
			}
		}
		if line == "" || !strings.Contains(line, key) || !strings.Contains(line, "fugaro image add") {
			t.Errorf("errOut = %q, want one warning for %s naming %s and `fugaro image add`", errOut, wf, key)
		}
	}
	out, _, err = execute(t, "validate", "--json", path)
	if err != nil {
		t.Fatal(err)
	}
	var got validateOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	for key, wf := range keys {
		if !slices.ContainsFunc(got.Warnings, func(p config.Problem) bool {
			return p.Path == wf && strings.Contains(p.Message, key) && strings.Contains(p.Message, "fugaro image add")
		}) {
			t.Errorf("--json warnings = %+v, want one naming %s at %s and `fugaro image add`", got.Warnings, key, wf)
		}
	}
}

// TestValidateRefusesLeftoverAllowForks (owner ruling 2026-10-12):
// review.allow_forks is removed outright, not merely undocumented — a
// fugaro.yaml still setting it is invalid, refused by the strict parser
// the same as any other unknown key, not a warning.
//
// Mutation (restore the Config.Review field): this test fails, finding
// the leftover key accepted instead of refused.
func TestValidateRefusesLeftoverAllowForks(t *testing.T) {
	path := writeConfig(t, cliMinimalYAML+"review:\n  allow_forks: true\n")
	_, _, err := execute(t, "validate", path)
	if err == nil {
		t.Fatal("want an error for the removed review.allow_forks key, got none")
	}
}

// TestValidateSkipsNoLanguageRuntimeWarning covers CheckWarnings' three skip
// conditions through the CLI: image.tools set, dockerfile: set, or a catalog
// entry named — each silences the warning that a plain Fugaro-base workflow
// gets. The last is issue 1661 item 1's report: a workflow whose runtime
// comes from the catalog image has no per-repository image for the warning to
// be about.
func TestValidateSkipsNoLanguageRuntimeWarning(t *testing.T) {
	for name, body := range map[string]string{
		"image.tools set": strings.Replace(cliBaseYAML, "{ commands:", "{ image: { tools: { node: \"24\" } }, commands:", 1),
		"dockerfile set":  strings.Replace(cliBaseYAML, "{ commands:", "{ dockerfile: .fugaro/app.Dockerfile, commands:", 1),
		"catalog entry":   strings.Replace(cliBaseYAML, "{ commands:", "{ image_name: minimal, commands:", 1),
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, body)
			if name == "dockerfile set" {
				if err := os.MkdirAll(filepath.Join(filepath.Dir(path), ".fugaro"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(path), ".fugaro", "app.Dockerfile"), []byte("FROM x\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, errOut, _ := execute(t, "validate", path)
			if strings.Contains(errOut, "installs no language runtime") {
				t.Fatalf("%s: unexpected warning: %q", name, errOut)
			}
		})
	}
}

// TestValidateDoesNotWarnCheckoutClone (0.7.0 safety fix, review finding,
// inverted by the cloneShipped flip): a checkout: clone workflow is valid
// config, and since 0.9.0 it is config that runs too — a clone job can be
// deployed and a clone launch passes the launch gate on a current base
// image. `fugaro validate` must therefore say nothing about it: the warning
// it used to print ("clone runs are refused at launch until fugaro 0.7.5;
// checkout: baked runs today") would send a reader away from an option that
// works.
//
// Mutation (run, restore): set cloneShipped back to false in
// recipes_skew.go — cloneWorkflowWarnings reports the workflow again, the
// errOut assertions fail, and the JSON's warnings carry
// workflows.app.checkout.
func TestValidateDoesNotWarnCheckoutClone(t *testing.T) {
	path := writeConfig(t, strings.Replace(cliMinimalYAML, "{ commands:", "{ checkout: clone, commands:", 1))
	out, errOut, err := execute(t, "validate", path)
	if err != nil {
		t.Fatalf("out=%q errOut=%q err=%v", out, errOut, err)
	}
	if !strings.Contains(out, "is valid") {
		t.Fatalf("out = %q, want valid", out)
	}
	for _, not := range []string{"workflows.app.checkout", "has not shipped yet", "checkout: baked runs today"} {
		if strings.Contains(errOut, not) {
			t.Errorf("a shipped checkout: clone is still warned about with %q: %q", not, errOut)
		}
	}
	out, _, err = execute(t, "validate", "--json", path)
	if err != nil {
		t.Fatal(err)
	}
	var got validateOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("invalid JSON %q: %v", out, err)
	}
	if !got.Valid || slices.ContainsFunc(got.Warnings, func(p config.Problem) bool { return p.Path == "workflows.app.checkout" }) {
		t.Fatalf("got %+v", got)
	}
}

func TestConfigExample(t *testing.T) {
	isolateProjects(t, t.TempDir())
	t.Chdir(t.TempDir())
	out, _, err := execute(t, "config", "example")
	if err != nil {
		t.Fatal(err)
	}
	if out != string(config.Example) {
		t.Fatal("config example does not print the embedded example")
	}
}

// TestValidateReportsCloudRunLimits: the sizing a run is held to is the
// template's — a repository's workflows.*.resources is read and ignored (D3421)
// — and Cloud Run's own sizes are checked on it, at the workflow that starts
// from the template stating them.
func TestValidateReportsCloudRunLimits(t *testing.T) {
	attachLayer(t, "aurora", strings.Replace(testProjectLayer,
		"  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\n",
		"  svc:\n    commands: { build: sh build.sh, test: sh test.sh }\n    resources: { cpu: 3, memory: 4Gi }\n", 1))
	cfg := strings.Replace(cliMinimalYAML, "  app: { commands:", "  app: { template: svc, commands:", 1)
	out, _, err := execute(t, "validate", "--json", writeRawConfig(t, anchoredText(cfg)))
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d (%v), output %s", ExitCode(err), err, out)
	}
	var got validateOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Problems) != 1 || got.Problems[0].Path != "workflows.app.resources.cpu" || !strings.Contains(got.Problems[0].Message, "Cloud Run") {
		t.Fatalf("problems = %+v", got.Problems)
	}
}

// With no project to select, the example carries the placeholder and says
// where the real name comes from.
func TestConfigExampleWithoutProject(t *testing.T) {
	isolateProjects(t, t.TempDir())
	t.Chdir(t.TempDir())
	out, _, err := execute(t, "config", "example")
	if err != nil || !strings.Contains(out, "# the Fugaro project; fugaro update --config-only writes your project config\nproject: example\n") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestConfigExampleUsesSelectedProject(t *testing.T) {
	isolateProjects(t, t.TempDir())
	writeProject(t, "aurora", "proj-1234")
	t.Chdir(t.TempDir())
	t.Setenv("FUGARO_PROJECT", "aurora")
	out, _, err := execute(t, "config", "example")
	if err != nil || !strings.Contains(out, "\nproject: aurora\n") || strings.Contains(out, "project: example") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if _, ps := config.Parse([]byte(out)); len(ps) > 0 {
		t.Fatalf("the example is invalid: %v", ps)
	}
	// Inside a checkout, the checkout's project selects.
	isolateProjects(t, t.TempDir())
	writeProject(t, "borealis", "proj-5678")
	root := gitCheckout(t, filepath.Join(t.TempDir(), "app"), "version: 1\nproject: borealis\n")
	t.Chdir(root)
	if out, _, err = execute(t, "config", "example"); err != nil || !strings.Contains(out, "\nproject: borealis\n") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestValidateHintNamesProject(t *testing.T) {
	isolateProjects(t, t.TempDir())
	t.Chdir(t.TempDir())
	noProject := writeConfig(t, strings.Replace(cliMinimalYAML, "project: aurora\n", "", 1))
	out, _, err := execute(t, "validate", noProject)
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "project: is required") || !strings.Contains(out, "fugaro config example") {
		t.Fatalf("generic hint: out = %q, err = %v", out, err)
	}
	writeProject(t, "aurora", "proj-1234")
	t.Setenv("FUGARO_PROJECT", "aurora")
	out, _, err = execute(t, "validate", noProject)
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "project: is required") || !strings.Contains(out, "add `project: aurora`") {
		t.Fatalf("named hint: out = %q, err = %v", out, err)
	}
	if out, _, err = execute(t, "validate", "--json", noProject); !strings.Contains(out, "add `project: aurora`") {
		t.Fatalf("json: out = %q, err = %v", out, err)
	}
}

// budgetProject makes aurora's project config with the given budget block
// and returns a fugaro.yaml with agent as its agent block.
//
// The agent block's lifted keys do not stay in the file: they become aurora's
// project layer, in a runs bucket this project config then points at.
// testutil.TakeFilePins is the move the runner harnesses make, so a fixture
// here and one there write the same layer — and they have to, because since S1
// (D3237) config.Resolve drops every key config.LiftedKeys lists before the
// merge: a fixture that left them in the file would be asking about a run that
// names no model at all. What the caller wrote that is not lifted stays where
// it was written, its auth above all, which is still a repository's to decide.
func budgetProject(t *testing.T, budget, agent string) string {
	t.Helper()
	isolateProjects(t, t.TempDir())
	path := writeProject(t, "aurora", "proj-1234")
	appendProjectConfig(t, path, budget)
	return pinnedFile(t, strings.Replace(cliMinimalYAML, "workflows:", "agent:\n"+agent+"\nworkflows:", 1))
}

// pinnedFile is writeConfig under the name the S1 sweep gave it: the same
// qualification, kept so a fixture reads as what it is — a file whose model
// lines are the project layer's.
func pinnedFile(t *testing.T, body string) string {
	t.Helper()
	return writeConfig(t, body)
}

// pinnedBody is writeConfig's own half, for a fixture that writes its file
// somewhere of its own (a checkout, a refused path): the body comes back
// anchored, with the lifted keys it wrote published as aurora's project layer.
//
// The file is not rewritten: validate judges the file as its author wrote it —
// release A refuses nothing a repository wrote, and a test about a pin the rules
// refuse needs the pin still there — so what changes is only that the resolved
// configuration has the values the file's own lines no longer decide.
//
// A file that names none of the lifted keys is returned as written: there is
// nothing to publish, and a test of the pins rule is a test about a
// configuration that names no model at all.
func pinnedBody(t *testing.T, body string) string {
	t.Helper()
	layer := pinsLayer(body)
	if layer == "" {
		return body
	}
	attachLayer(t, projectNamed(body), layer)
	return anchoredText(body)
}

func validateProblems(t *testing.T, path string) (string, error) {
	t.Helper()
	out, _, err := execute(t, "validate", path)
	return out, err
}

func TestValidateAppliesPinsWhenBudgetOn(t *testing.T) {
	for _, mode := range []string{"observe", "enforce"} {
		path := budgetProject(t, "budget: { mode: "+mode+", per_run_usd: 5 }\n", "  model: sonnet")
		out, err := validateProblems(t, path)
		if ExitCode(err) != ExitUserError || !strings.Contains(out, "agent.models.coder") || !strings.Contains(out, "agent.models.background") {
			t.Fatalf("%s: exit %d, out %q", mode, ExitCode(err), out)
		}
	}
	path := budgetProject(t, "budget: { mode: enforce, per_run_usd: 5 }\n", "  model: claude-sonnet-5-5\n  models: { background: claude-haiku-4-5 }")
	if out, err := validateProblems(t, path); err != nil {
		t.Fatalf("pinned config refused: %v %s", err, out)
	}
	// An ID only the project's model_prices know passes.
	path = budgetProject(t, "budget: { mode: enforce, per_run_usd: 5 }\nmodel_prices:\n  claude-acme-1: { input_per_m: 1, output_per_m: 5 }\n",
		"  model: claude-acme-1\n  models: { background: claude-haiku-4-5 }")
	if out, err := validateProblems(t, path); err != nil {
		t.Fatalf("override ID refused: %v %s", err, out)
	}
}

// TestValidateNamesTheUnappliedProjectLayer: a file that names a project but no
// gcp_project: resolves with no project layer (decision L9), so every role the
// layer pinned reads as unset. The line said "set it, or agent.model" — a pin
// the project layer was to supply, sent back to the repository to write — and
// nothing named the layer that did not apply. The cause is said once, first, in
// the words `fugaro config repos` uses, and the finding it explains says so
// instead.
func TestValidateNamesTheUnappliedProjectLayer(t *testing.T) {
	path := budgetProject(t, "budget: { mode: enforce, per_run_usd: 5 }\n", "  model: sonnet")
	anchored := readFileString(t, path)
	// budgetProject's file carries the anchor its layer is matched by; taking it
	// back out is the state this test is about.
	body := strings.Replace(anchored, "gcp_project: "+testutil.PinsGCPProject+"\n", "", 1)
	if body == anchored {
		t.Fatal("the fixture's file carries no anchor to remove")
	}
	out, err := validateProblems(t, writeRawConfig(t, body))
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, want %d (err %v)\n%s", ExitCode(err), ExitUserError, err, out)
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	if !strings.Contains(first, "project layer: no project layer applies to this checkout (its fugaro.yaml needs gcp_project:") {
		t.Errorf("the first line does not name the unapplied layer and the key the file lacks: %q\n%s", first, out)
	}
	if !strings.Contains(out, "agent.models.coder: is required with a budget: no project layer applies") {
		t.Errorf("the missing-model finding does not point at the cause:\n%s", out)
	}
	if strings.Contains(out, "set it, or agent.model") {
		t.Errorf("a finding the layer explains still sends the operator to a pin:\n%s", out)
	}
}

// TestValidateWarnsWhenTheProjectLayerDoesNotApply: a file naming the project
// with no gcp_project:, pinned and with no budget, so nothing is missing and
// nothing else is reported. The layer still does not apply — its governance,
// its rigor, its model pins — and a valid file that said nothing about that
// would read as the layer applying. It is a warning, not a problem: the file
// itself is complete, and what the anchor costs is the layer's other keys.
func TestValidateWarnsWhenTheProjectLayerDoesNotApply(t *testing.T) {
	isolateProjects(t, t.TempDir())
	out, errOut, err := execute(t, "validate", writeRawConfig(t, cliPinnedYAML))
	if err != nil {
		t.Fatalf("a file with its own pins was refused: %v\n%s%s", err, out, errOut)
	}
	if !strings.Contains(errOut, "warning: project layer: no project layer applies to this checkout (its fugaro.yaml needs gcp_project:") {
		t.Errorf("the warning does not name the unapplied layer and the key the file lacks:\n%s", errOut)
	}
}

// TestValidateDoesNotClampTheProjectLayersGovernance: the ceiling a run's
// governance keys are merged under still carries the project layer's block
// (resolvePolicy puts it in the runner's first layer), but a build that links
// no ee/ features applies none of it, so `validate` has nothing to warn about:
// the merge records no dropped value, and a warning naming one would be about
// a clamp this build does not perform (D522).
//
// What this test has to have for the assertion to mean anything is a block
// that a tagged build *would* have clamped, which is how the file below is
// written (5m in the file against the layer's 200ms): the tagged arm is the
// merge ee/governance's TestTheGovernanceWarningsSourceIsTheMergesRecord pins —
// it asserts the Ignored entry the warning is rendered from — and the
// rendering itself is TestClampWarningRendersEachKeysWords below, which does
// not need a merge at all.
func TestValidateDoesNotClampTheProjectLayersGovernance(t *testing.T) {
	layer := func(d time.Duration) *config.Governance {
		return &config.Governance{StageTimeout: config.StageTimeout{Implement: config.Duration{Duration: d}}}
	}
	lc := &localcfg.Config{Name: "aurora"}
	cfg := &config.Config{Project: "aurora", Governance: layer(5 * time.Minute),
		Layer: &config.ProjectRepos{Governance: layer(200 * time.Millisecond)}}
	_, ws, _ := budgetProblems(context.Background(), cfg, lc, lc.Providers)
	for _, w := range ws {
		if strings.HasPrefix(w.Path, "governance.") {
			t.Errorf("an untagged build warned about governance key %q: %q", w.Path, w.Message)
		}
	}
}

// TestClampWarningRendersEachKeysWords: the sentence a dropped value is
// reported in, key by key, and the path it is reported under (D16, T6.1).
//
// Every governance key takes clampWarning's default branch, which is why this
// test is in the core and not in ee/governance: the rule that *finds* a looser
// governance value moved with the policy, but the words it is reported in are
// this package's, they are rendered from a policy.Ignored and nothing else, and
// untagged there is no merge to produce one — so the entries are built by hand
// here rather than driven through a command. The governance case is the one the
// CLI's ceiling notes used to render end to end
// (TestValidateDoesNotClampTheProjectLayersGovernance says why they no longer
// do).
func TestClampWarningRendersEachKeysWords(t *testing.T) {
	for _, tc := range []struct {
		name string
		ig   policy.Ignored
		path string
		want string
	}{
		{"a looser governance value", policy.Ignored{Key: policy.KeyStageTimeoutImplement,
			Value: "5m0s", Effective: "200ms", Source: policy.SourceCeiling},
			"governance.stage_timeout.implement",
			"5m0s is looser than 200ms; the runner will use 200ms"},
		{"a looser tier expectation", policy.Ignored{Key: policy.TierKey(tier.Small, policy.KeyExpectedUSD),
			Value: "2", Effective: "1", Source: policy.SourceCeiling},
			"governance.tiers.small.expected_usd",
			"2 is looser than 1; the runner will use 1"},
		{"a value above the per-run ceiling", policy.Ignored{Key: policy.KeyPerRunUSD,
			Value: "9", Effective: "5", Source: policy.SourceCeiling},
			"budget.per_run_usd",
			"9 is above the project's ceiling of 5; the runner will use 5, or less: a run's rigor mode only lowers the ceiling"},
		{"a value above the token ceiling", policy.Ignored{Key: policy.KeyMaxRunTokens,
			Value: "900000", Effective: "500000", Source: policy.SourceCeiling},
			"agent.max_run_tokens",
			"900000 is above the project's ceiling of 500000; the runner will use 500000"},
		{"a looser mode", policy.Ignored{Key: policy.KeyMode,
			Value: "observe", Effective: "enforce", Source: policy.SourceCeiling},
			"budget.mode",
			"observe is looser than the project's enforce; the runner will use enforce"},
		{"models outside the allow-list", policy.Ignored{Key: policy.KeyAllowedModels,
			Value: "sonnet,opus", Effective: "sonnet", Source: policy.SourceCeiling},
			"budget.allowed_models",
			"[sonnet, opus] names models outside the project's allow-list; the runner will use [sonnet]"},
		{"a credential a repository may not introduce", policy.Ignored{Key: policy.CraftCredentialKey("repo-key"),
			Value: "repo-key", Source: policy.SourceCeiling},
			"agent.crafts.credentials.repo-key",
			"repo-key names nothing the project makes available: a repository selects among the credentials and the pools the project creates and never adds one, so the runner ignores this key"},
		{"a member list that is not a narrowing", policy.Ignored{Key: policy.CraftPoolMembersKey("claude"),
			Value: "c1,c2,c3", Effective: "c1,c2", Source: policy.SourceCeiling},
			"agent.crafts.pools.claude.members",
			"c1,c2,c3 is looser than c1,c2; the runner will use c1,c2"},
		{"a pool strategy that is not tighter", policy.Ignored{Key: policy.CraftPoolStrategyKey("claude"),
			Value: policy.PoolStrategyRoundRobin, Effective: policy.PoolStrategyFailover, Source: policy.SourceCeiling},
			"agent.crafts.pools.claude.strategy",
			"round-robin is looser than failover; the runner will use failover"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := clampWarning(tc.ig)
			if got.Path != tc.path || got.Message != tc.want {
				t.Errorf("clampWarning(%+v) = %q %q, want %q %q", tc.ig, got.Path, got.Message, tc.path, tc.want)
			}
		})
	}
}

// With unreadable model_prices the one problem is reported; models are not
// also called unpriced against a table that was never the file's.
func TestBudgetProblemsSkipPinsWhenPricesAreUnreadable(t *testing.T) {
	one := func(v float64) *float64 { return &v }
	lc := &localcfg.Config{
		Name:        "aurora",
		Budget:      &localcfg.Budget{Mode: localcfg.BudgetObserve},
		ModelPrices: map[string]localcfg.ModelPrice{"sonnet": {InputPerM: one(1), OutputPerM: one(5)}},
	}
	cfg := &config.Config{Project: "aurora", Agent: config.Agent{Model: "claude-acme-1", Models: config.ModelRoles{Background: "claude-haiku-4-5"}}}
	ps, _, _ := budgetProblems(context.Background(), cfg, lc, lc.Providers)
	if len(ps) != 1 || ps[0].Path != "model_prices" {
		t.Fatalf("problems = %v, want only the model_prices one", ps)
	}
}

// fileWithBudget is budgetProject with a committed fugaro.yaml block (YAML
// at top level, e.g. "budget: {...}\n") added to the file.
func fileWithBudget(t *testing.T, projectBudget, fileBlock, agent string) string {
	t.Helper()
	path := budgetProject(t, projectBudget, agent)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, fileBlock...), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const pinnedAgent = "  model: claude-sonnet-5-5\n  models: { background: claude-haiku-4-5 }"

func TestValidateModelOutsideAllowListIsProblem(t *testing.T) {
	// Even with the budget off: the allow-list bounds the models.
	path := fileWithBudget(t, "budget: { allowed_models: [claude-haiku-4-5] }\n", "", pinnedAgent)
	out, errOut, err := execute(t, "validate", "--json", path)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d: %s", ExitCode(err), out)
	}
	var got validateOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Valid || len(got.Problems) != 2 || got.Problems[0].Path != "agent.models.coder" ||
		!strings.Contains(got.Problems[0].Message, "claude-sonnet-5-5") || !strings.Contains(got.Problems[0].Message, "ceiling") {
		t.Fatalf("got %+v (stderr %q)", got, errOut)
	}
	// The file's own list narrows the ceiling's; the model it drops is a problem.
	path = fileWithBudget(t, "budget: { allowed_models: [claude-sonnet-5-5, claude-haiku-4-5] }\n",
		"budget: { allowed_models: [claude-haiku-4-5] }\n", pinnedAgent)
	if out, _, err = execute(t, "validate", path); ExitCode(err) != ExitUserError || !strings.Contains(out, "agent.models.coder") {
		t.Fatalf("exit %d: %s", ExitCode(err), out)
	}
	// A file that tries to add a model gets a warning, and still fails if it uses it.
	path = fileWithBudget(t, "budget: { allowed_models: [claude-haiku-4-5] }\n",
		"budget: { allowed_models: [claude-haiku-4-5, claude-sonnet-5-5] }\n", pinnedAgent)
	out, errOut, err = execute(t, "validate", path)
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "agent.models.coder") || !strings.Contains(errOut, "budget.allowed_models") {
		t.Fatalf("exit %d: %s / %s", ExitCode(err), out, errOut)
	}
}

func TestValidateNotOnDefaultBranchSaysSo(t *testing.T) {
	isolateProjects(t, t.TempDir())
	writeProject(t, "aurora", "proj-1234")
	// The file names its three role models: with the project's config in reach
	// the price rules hold in every mode (AB3, D3020), so a file that names no
	// model at all is refused before the note this test is about.
	pinned := pinnedBody(t, strings.Replace(cliMinimalYAML, "workflows:",
		"agent:\n"+pinnedAgent+"\n  levels: { l2: { model: claude-opus-5-5 } }\nworkflows:", 1))
	root := gitCheckout(t, filepath.Join(t.TempDir(), "app"), pinned)
	testutil.Git(t, root, "add", ".")
	testutil.Git(t, root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "init")
	testutil.Git(t, root, "branch", "-M", "main")
	testutil.Git(t, root, "update-ref", "refs/remotes/origin/main", "HEAD")
	testutil.Git(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	file := filepath.Join(root, "fugaro.yaml")
	// On the default branch the file's own lifted keys are refused (XB6, XB1):
	// release B takes the note release A printed and refuses the file for it, so
	// what this test reads here is the refusal, and never the branch note -- a
	// note about another branch is no note the default branch's own file earns.
	model, _ := liftedKeyAt("agent.model")
	if out, errOut, err := execute(t, "validate", file); ExitCode(err) != ExitUserError ||
		!strings.Contains(out, model.Why) || strings.Contains(errOut, "default branch") {
		t.Fatalf("on the default branch: exit %d, out %q, stderr %q, want the refusal carrying %q", ExitCode(err), out, errOut, model.Why)
	}
	testutil.Git(t, root, "checkout", "-q", "-b", "feature")
	// A file with no budget or token key has no policy to bound: no branch
	// note. The one warning present (no mise config) is unrelated to it.
	out, errOut, err := execute(t, "validate", "--json", file)
	var noPolicy validateOutput
	if err != nil || strings.Contains(errOut, "default branch") || json.Unmarshal([]byte(out), &noPolicy) != nil {
		t.Fatalf("no policy keys: %v out %q stderr %q", err, out, errOut)
	}
	if rest := aside(noPolicy.Warnings); len(rest) != 1 || rest[0].Path != "workflows.app" {
		t.Fatalf("no policy keys: warnings %+v, want the mise one alone", noPolicy.Warnings)
	}
	withBudget := strings.Replace(pinned, "workflows:", "budget: { per_run_usd: 1 }\nworkflows:", 1)
	if err := os.WriteFile(file, []byte(withBudget), 0o644); err != nil {
		t.Fatal(err)
	}
	out, errOut, err = execute(t, "validate", file)
	if err != nil || !strings.Contains(out, "is valid") ||
		!strings.Contains(errOut, "branch feature, not the default branch (main)") || !strings.Contains(errOut, "can only tighten") {
		t.Fatalf("%v out %q stderr %q", err, out, errOut)
	}
	// The JSON warning names where it is about (alongside the unrelated
	// no-mise-config one every cliMinimalYAML-based fixture here gets).
	out, _, err = execute(t, "validate", "--json", file)
	var got validateOutput
	if err != nil || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("%v %s", err, out)
	}
	if rest := aside(got.Warnings); len(rest) != 2 || rest[1].Path != "branch" {
		t.Fatalf("%v %s", err, out)
	}
	// A detached HEAD (a CI checkout) is not a branch: no note.
	testutil.Git(t, root, "checkout", "-q", "--detach")
	if _, errOut, err := execute(t, "validate", file); err != nil || strings.Contains(errOut, "default branch") {
		t.Fatalf("detached HEAD: %v %q", err, errOut)
	}
}

func TestValidateAllowListProblemLabelsLayers(t *testing.T) {
	// Disjoint lists: the message blames the file and names the ceiling's list.
	path := fileWithBudget(t, "budget: { allowed_models: [claude-sonnet-5-5, claude-haiku-4-5] }\n",
		"budget: { allowed_models: [claude-opus-5-5] }\n", pinnedAgent)
	out, _, err := execute(t, "validate", path)
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "allowed_models from this file: none") ||
		!strings.Contains(out, "the project's allow-list: claude-sonnet-5-5, claude-haiku-4-5") || strings.Contains(out, "from default-branch") {
		t.Fatalf("exit %d: %s", ExitCode(err), out)
	}
	// A role with no model is one problem, not two.
	noBg := "  model: claude-sonnet-5-5"
	path = fileWithBudget(t, "budget: { mode: observe, allowed_models: [claude-sonnet-5-5] }\n", "", noBg)
	out, _, _ = execute(t, "validate", path)
	if n := strings.Count(out, "agent.models.background"); n != 1 {
		t.Fatalf("%d problems for the background model:\n%s", n, out)
	}
}

// The committed day cap is client-enforced: validate says so, and that an
// RTDB cap lower than it wins. A file without one says nothing about it.
func TestValidateWarnsPerDayIsClientEnforced(t *testing.T) {
	const want = "warning: budget.per_day_usd: per_day_usd is enforced by the runner against this repository's day counter only while the project has the shared budget (update --firebase-project, mode observe or enforce); on a project without it nothing enforces it. A lower RTDB cap wins"
	path := fileWithBudget(t, "budget: { mode: observe }\n", "budget: { per_day_usd: 10 }\n", pinnedAgent)
	out, errOut, err := execute(t, "validate", path)
	if err != nil || !strings.Contains(out, "is valid") || !strings.Contains(errOut, want) {
		t.Fatalf("err %v out %q stderr %q", err, out, errOut)
	}
	// With no project config the warning stays.
	cfg := &config.Config{Project: "aurora", Agent: config.Agent{}, Budget: &config.Budget{PerDayUSD: 10}}
	if _, ws, _ := budgetProblems(context.Background(), cfg, nil, nil); len(ws) != 1 || ws[0].Path != "budget.per_day_usd" {
		t.Fatalf("warnings = %v", ws)
	}
	path = fileWithBudget(t, "budget: { mode: observe }\n", "budget: { per_run_usd: 1 }\n", pinnedAgent)
	if _, errOut, err = execute(t, "validate", path); err != nil || strings.Contains(errOut, "per_day_usd") {
		t.Fatalf("no day cap, but %v %q", err, errOut)
	}
}

const validateProviderBlock = `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["deepseek/*"]
    allow_data_to: ["acme/sandbox"]
`

// inCheckoutOf makes the working directory a checkout whose origin is repo.
func inCheckoutOf(t *testing.T, repo string) {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/" + repo + ".git"}} {
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	t.Chdir(dir)
}

// inCheckoutWithNoOrigin makes the working directory a checkout git can read
// whose origin remote is not there: the state originRepo refuses and
// providerProblems reads as "the repository is unknown here".
func inCheckoutWithNoOrigin(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	c := exec.Command("git", "-C", dir, "init", "-q")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(dir)
}

// TestValidateReportsACatalogItCannotPrice pins the CLI half of the one
// builder's contract: a catalog row the compile refuses is reported where the
// model is pinned, naming what is missing, rather than the model quietly
// having no price. The row is reachable — the loader checks that a tier prices
// *something*, not that it prices input and output — and the shipped file is
// valid, so the seam stands in for a regenerated one whose row lost a
// dimension.
func TestValidateReportsACatalogItCannotPrice(t *testing.T) {
	const id = "deepseek/deepseek-v4.1-flash"
	const budget = "budget: { mode: enforce, per_run_usd: 2 }\n" + validateProviderBlock
	const coder = "  models: { coder: " + id + ", reviewer: claude-sonnet-5-5 }"
	cat := shippedCatalog(t)
	// The shipped row with its input price taken out of both tiers: the
	// route prices the zdr tier (require_zdr is on unless it is set false),
	// and a tier the file prices nothing but a cache dimension for is what
	// Load accepts and the compile refuses.
	e := cat.Models[id]
	delete(e.All, "input_per_m")
	delete(e.ZDR, "input_per_m")
	cat.Models[id] = e
	old := loadCatalog
	loadCatalog = func() (*catalog.File, error) { return cat, nil }
	t.Cleanup(func() { loadCatalog = old })

	path := budgetProject(t, budget, coder)
	inCheckoutOf(t, "acme/sandbox")
	out, errOut, err := execute(t, "validate", path)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d: %s%s", ExitCode(err), out, errOut)
	}
	for _, want := range []string{id, "prices no input_per_m"} {
		if !strings.Contains(out, want) {
			t.Errorf("validate does not report %q:\n%s", want, out)
		}
	}
}

// TestValidateReportsACatalogThatWillNotLoad is the other half: a file the
// loader refuses is reported by the surface, never read as "no catalog" —
// which would price every model from the embedded table alone and let the
// run go unpriced.
func TestValidateReportsACatalogThatWillNotLoad(t *testing.T) {
	const budget = "budget: { mode: enforce, per_run_usd: 2 }\n" + validateProviderBlock
	const coder = "  models: { coder: deepseek/deepseek-v4-flash, reviewer: claude-sonnet-5-5 }"
	old := loadCatalog
	loadCatalog = func() (*catalog.File, error) {
		return nil, errors.New("the built-in price catalog is malformed: version is 2: this build reads version 1")
	}
	t.Cleanup(func() { loadCatalog = old })

	path := budgetProject(t, budget, coder)
	inCheckoutOf(t, "acme/sandbox")
	out, errOut, err := execute(t, "validate", path)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d: %s%s", ExitCode(err), out, errOut)
	}
	if !strings.Contains(out, "malformed") || !strings.Contains(out, "version is 2") {
		t.Errorf("validate does not report the file it could not load:\n%s", out)
	}
}

// routedProjectBlock is a project config whose one route claims a Claude
// model, with allow_data_to written: D1b's safeguard as the owner writes it.
// The switch itself is what a test adds or leaves out — an absent switch is
// direct (D1b).
//
// model_prices prices the route's own ID, and the block is not valid without
// it: a pin the switch routes names that ID, the embedded catalog
// prices the canonical ID only, and a run halts on the unpriced route
// ("`anthropic/claude-sonnet-5.5` has no price" — the runner's own
// TestRoutedClaudeIsPricedFromTheRouteRowNotTheDirectRate). A test that wants
// the unpriced state writes its own block: that is the false OK validate
// printed until the routed pins were judged by the run's own checks.
const routedProjectBlock = `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["anthropic/claude-sonnet-5.5"]
    allow_data_to: ["acme/sandbox"]
model_prices:
  anthropic/claude-sonnet-5.5: { input_per_m: 3, output_per_m: 15 }
`

// routedSwitchBlock is the switch that opt-in writes: the explicit list of
// canonical Claude IDs (D1a), never a pattern.
const routedSwitchBlock = `routing:
  claude:
    via: openrouter
    models: [claude-sonnet-5-5]
`

// projectRouting appends body to the isolated project config writeProject
// wrote: validate reads the operator's own file, the one `fugaro project
// policy publish` seeds the node from.
func projectRouting(t *testing.T, body string) {
	t.Helper()
	path := writeProject(t, "aurora", "proj-1234")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
}

// TestValidateReportsAProjectConfigItCouldNotRead is the review finding on
// validate's project config and the unresolved-offline line: selectedProjectConfig
// answers nil both for a machine where nothing selects a project config and for
// one whose config is there and was refused at load, and the routing line read
// the second as the first — "the switch is the operator's project config for
// aurora and this command has none selected" for a config that is selected and
// unreadable — and validate exited 0, so a CI job saw a green run of a config
// nobody could read.
//
// A config that is there and refused is a real problem with the operator's
// config: validate says which it is, in the words of the error the loader
// itself gave, and fails. A machine with no config selected at all is the state
// that line was written for, and it stays a note with exit 0.
func TestValidateReportsAProjectConfigItCouldNotRead(t *testing.T) {
	const claude = "agent:\n  model: claude-sonnet-5-5\nworkflows:"
	// The switch names a Claude model no provider entry claims, which is a
	// refusal at load (localcfg's own CheckRouting): the config exists, and
	// nothing can read it.
	//
	// The config directory is deliberately deep: the loader's reason is printed
	// first and the file last (unreadableProjectConfig), so a long path is what
	// exercises the order — the place is shortened to its last elements
	// (shortPath) and still has to come out after the reason, whole. Nothing is
	// capped any more (the reason is printed through pluginwire.PrintableN with
	// its rune cap lifted, since a cap anywhere near the old 200 took the half
	// the line exists for: TestValidateKeepsTheFixOfALongLoaderReason below is
	// that finding). The depth is written here rather than left to t.TempDir()
	// because TMPDIR is not the test's to choose: the reviewed form of this test
	// passed under /tmp and failed under macOS's own per-user TMPDIR, and a path
	// that is long on every machine is what makes this one say the same thing
	// wherever it runs.
	isolateProjects(t, filepath.Join(t.TempDir(), strings.Repeat("deep-config-directory/", 8)))
	projectRouting(t, routedSwitchBlock)
	path := pinnedFile(t, strings.Replace(cliMinimalYAML, "workflows:", claude, 1))
	out, errOut, err := execute(t, "validate", path)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit code = %d, want %d (err %v)\n%s", ExitCode(err), ExitUserError, err, out)
	}
	if !strings.Contains(out, "could not be read") {
		t.Fatalf("a project config that could not be read is not reported:\n%s\n%s", out, errOut)
	}
	// The reason leads, with the key and the model the loader named, and the
	// file it refused is still there to be read at the end.
	if !strings.Contains(out, "routing.claude.models[0]: claude-sonnet-5-5") {
		t.Errorf("the line does not lead with the loader's own reason:\n%s", out)
	}
	if !strings.Contains(out, "aurora.yaml") {
		t.Errorf("the line does not end with the file it could not read:\n%s", out)
	}
	if strings.Contains(errOut, "none selected") {
		t.Errorf("a config that is there is reported as none selected:\n%s", errOut)
	}
	// The state that line is for: no project config at all is a note, and
	// validate still passes the file (nothing here is wrong with it).
	isolateProjects(t, t.TempDir())
	path = pinnedFile(t, strings.Replace(cliMinimalYAML, "workflows:", claude, 1))
	out, errOut, err = execute(t, "validate", path)
	if err != nil {
		t.Fatalf("validate with no project config at all: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, "none selected") {
		t.Fatalf("no project config at all no longer says so:\n%s", errOut)
	}
	if strings.Contains(out, "could not be read") {
		t.Errorf("a machine with no project config reports one that could not be read:\n%s", out)
	}
}

// TestValidateKeepsTheFixOfALongLoaderReason is the second half of that
// finding, one layer down: the reason led and the place followed, but the
// reason was padded into pluginwire.MaxPrintable, and the loader's own reasons
// are longer than what is left of that cap once the place has its room — and
// they end in the instruction. So the line named the key, the model and the
// defect and then cut the fix off mid-word: "…whose allow_data_to is not
// written: name the repositories whose code may b… (truncated)" for a switch
// naming a model the entry claims as anthropic/claude-haiku-4.5, and "…name the
// IDs this switch carries, one explici… (truncated)" for a switch whose models
// list is empty. Both send the operator to a sentence they cannot read.
//
// Mutation that makes this fail: cap the reason into MaxPrintable (the previous
// PrintableN(reason, MaxPrintable-len(where)-truncLead)), with a config
// directory deep enough for the place to have its say — the shape the test
// above uses, and long TMPDIRs, where the reviewed test's own failure was first
// seen.
func TestValidateKeepsTheFixOfALongLoaderReason(t *testing.T) {
	const claude = "agent:\n  model: claude-sonnet-5-5\nworkflows:"
	const route = `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["anthropic/claude-sonnet-5.5"]
    allow_data_to: ["acme/app"]
`
	for _, tc := range []struct{ name, project, want string }{
		{
			// The entry claims anthropic/claude-haiku-4.5, which is not the
			// canonical map's route ID for claude-haiku-4-5 (anthropic/
			// claude-haiku-4.5 is a spelling the map does not carry).
			name: "a switch naming an ID the entry claims its own way",
			project: `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["anthropic/claude-haiku-4.5"]
    allow_data_to: ["acme/app"]
` + "routing:\n  claude:\n    via: openrouter\n    models: [claude-haiku-4-5]\n",
			want: "with the route's ID measured",
		},
		{
			name:    "a switch whose list is empty",
			project: route + "routing:\n  claude:\n    via: openrouter\n    models: []\n",
			want:    "one explicit Claude ID per entry",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A long TMPDIR and a deep config directory both: the place is the
			// half that is cut, and this is the machine shape it was cut on.
			isolateProjects(t, filepath.Join(t.TempDir(),
				strings.Repeat("a-fairly-long-tempdir-name/", 4), strings.Repeat("deep-config-directory/", 8)))
			projectRouting(t, tc.project)
			out, errOut, err := execute(t, "validate", writeConfig(t, strings.Replace(cliMinimalYAML, "workflows:", claude, 1)))
			if ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d, want %d\n%s%s", ExitCode(err), ExitUserError, out, errOut)
			}
			line := ""
			for _, l := range strings.Split(out, "\n") {
				if strings.Contains(l, "could not be read") {
					line = l
				}
			}
			if line == "" {
				t.Fatalf("the loader's refusal is not reported:\n%s%s", out, errOut)
			}
			if !strings.Contains(line, tc.want) {
				t.Errorf("the reason's instruction is gone, so the operator cannot read the fix: %q", tc.want)
			}
			if strings.Contains(line, "(truncated)") {
				t.Errorf("the line is still cut: %s", line)
			}
			// The place is still last, and still the one thing that is short:
			// the operator can find the file the reason is about.
			if !strings.HasSuffix(line, "aurora.yaml)") || !strings.Contains(line, "…/fugaro/projects/aurora.yaml") {
				t.Errorf("the place is no longer the shortened tail of the line: %s", line)
			}
		})
	}
}

// TestValidateDoesNotPrintARouteNoVertexRunTakes is the other direction of the
// same finding: the switch here *does* resolve — routedProjectBlock's entry
// claims the model and admits this checkout — and the run is a Vertex one, so
// auto leaves its pins at Claude's own IDs and the run takes no route at all.
// validate printed `-> openrouter, sent as …` for it, which is a resolution no
// run of that configuration takes: the credentials decide via: auto and this
// command reads the file's credential, so there is nothing conditional left to
// say here (internal/runner's own log line for the same skip says the pins keep
// Claude's own IDs).
func TestValidateDoesNotPrintARouteNoVertexRunTakes(t *testing.T) {
	isolateProjects(t, t.TempDir())
	// observe: an enforcing Vertex budget is refused on its own (auth),
	// and this test is about the switch, not about that refusal.
	projectRouting(t, "budget: { mode: observe }\n"+routedProjectBlock+"routing:\n  claude:\n    via: auto\n    models: [claude-sonnet-5-5]\n")
	inCheckoutOf(t, "acme/sandbox")
	claude := "agent:\n  auth: vertex\n  model: claude-sonnet-5-5\n  models: { background: claude-haiku-4-5 }\nworkflows:"
	path := pinnedFile(t, strings.Replace(cliMinimalYAML, "workflows:", claude, 1))
	out, errOut, err := execute(t, "validate", path)
	if err != nil {
		t.Fatalf("validate refused a Vertex run's configuration: %v\n%s%s", err, out, errOut)
	}
	if strings.Contains(out+errOut, "-> openrouter") {
		t.Fatalf("validate printed a route no Vertex run takes (via: auto never routes one):\n%s%s", out, errOut)
	}
	if !strings.Contains(errOut, "routing.claude: claude-sonnet-5-5 -> direct") || !strings.Contains(errOut, "via: auto does not route a Vertex run") {
		t.Fatalf("want the line to say the pins stay direct and why:\n%s", errOut)
	}
}

// cascadeProviderCLI is cascadeCLI with the pin the live run of 2026-11-28
// carried: a coder a provider claims, under the cascade. What the cascade is
// for stays the operator's answer (O2) and lives in the project policy.
const cascadeProviderCLI = `version: 1
project: aurora
git: { provider: github }
agent:
  auth: cascade
  model: claude-sonnet-5-5
  models: { background: claude-haiku-4-5, coder: deepseek/deepseek-v4-flash }
workflows:
  app: { commands: { build: sh build.sh, test: sh test.sh } }
`

// A layer is judged against its own project's config, never against whichever
// project config happens to be selected: with another project's config
// selected, its routes are that installation's, and a claim naming a route of
// the file's own installation would be refused here as "names provider X,
// which the project config does not define" — while the run, which reads the
// layer with its own FUGARO_MODEL_PROVIDERS, serves it. Mutation that makes
// this fail: append layerRoutes' problems unconditionally in validate.go
// (drop the `lc.Name == cfg.Project` guard around it).
func TestValidateJudgesALayerOnlyAgainstItsOwnProjectConfig(t *testing.T) {
	isolateProjects(t, t.TempDir())
	// The selected config is another project's, with a route of its own and
	// no openrouter at all.
	other := writeProject(t, "other", "proj-9999")
	f, err := os.OpenFile(other, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("providers:\n  vendorx:\n    kind: anthropic-compat\n    base_url: https://vendorx.example\n    auth: bearer\n    secret: vendorx-key\n    models: [\"qwen/*\"]\n    allow_data_to: [\"acme/app\"]\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUGARO_CONFIG", other)

	path := writeConfig(t, strings.Replace(cliMinimalYAML, "project: aurora\n", "project: aurora\ngcp_project: proj-1234\n", 1))
	layer := filepath.Join(t.TempDir(), "layer.yaml")
	if err := os.WriteFile(layer, []byte(minimalAnchored+"claude_models:\n  openrouter: [\"anthropic/claude-sonnet-5.5\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, err := execute(t, "validate", "--project-layer", layer, path)
	if err != nil || !strings.Contains(out, "is valid") {
		t.Fatalf("a valid layer with another project's config selected: exit %d\nout: %s\nerr: %s", ExitCode(err), out, errOut)
	}
}

// The claim reaches the *routing* rules and never the price table (P4): the
// run's table is built from the job's FUGARO_MODEL_PROVIDERS, which never
// carries a claim, so a claimed ID has only the price the operator wrote under
// model_prices — the built-in catalog cannot price one, because it materializes
// a row only for a model some *route* matches (CatalogRoutes) and the claim is
// not in any route the environment carries. validate must judge with that same
// pair, or it would accept a pin the run then refuses as unpriced: with the
// merged providers in its table (what this test was written against) the
// catalog row below would price the pin and validate would say the file is
// valid. Mutation that makes this fail: build validate's table from the merged
// map (`priceTableFor(claimed, ...)` in validate.go) — with the catalog row the
// pin is priced and the file comes out valid.
func TestValidateDoesNotPriceAClaimedIDFromTheCatalog(t *testing.T) {
	const id = "anthropic/claude-sonnet-5.5"
	cat := shippedCatalog(t)
	// An `anthropic/<id>` row the way P11's catalog rows land: the shipped
	// row of another model, under this ID.
	row := cat.Models["deepseek/deepseek-v4.1-flash"]
	cat.Models[id] = row
	old := loadCatalog
	loadCatalog = func() (*catalog.File, error) { return cat, nil }
	t.Cleanup(func() { loadCatalog = old })

	f := newCloudFixture(t)
	isolateCache(t)
	// No model_prices for the claimed ID: that is the whole point.
	f.appendConfig(t, "providers:\n  openrouter:\n    kind: anthropic-compat\n    base_url: https://openrouter.ai/api\n    auth: bearer\n    secret: openrouter-api-key\n    models: [\"deepseek/*\"]\n    allow_data_to: [\"acme/other\"]\n")
	repo := "version: 1\nproject: aurora\ngcp_project: proj-1234\nbudget: { mode: enforce, per_run_usd: 2 }\n" +
		"agent:\n  model: claude-sonnet-5-5\n  models: { reviewer: " + id + ", background: claude-haiku-4-5 }\n" +
		"workflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	layerCheckout(t, f, repo)
	publishedLayer(t, f, layerPins(repo)+"claude_models:\n  openrouter: [\""+id+"\"]\n")
	out, errOut, err := execute(t, "validate")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("a claimed ID the catalog alone could price: exit %d\n%s%s", ExitCode(err), out, errOut)
	}
	if !strings.Contains(out, "has no price") || !strings.Contains(out, "model_prices") {
		t.Errorf("the refusal must send the operator to model_prices:\n%s", out)
	}
	// The run's own table, built from the environment the job gets, agrees:
	// the claim is not in it, so the same catalog row does not price the ID.
	p := cliRoute()["openrouter"]
	p.AllowDataTo = []string{"acme/other"}
	env, err := runner.ProvidersEnv(map[string]config.ModelProvider{"openrouter": p}, "acme/other")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(env, "anthropic/") {
		t.Errorf("the job's environment carries the claim: %s", env)
	}
	s, err := runner.SpendFromEnv(func(k string) (string, bool) {
		switch k {
		case runner.BudgetModeEnv:
			return "observe", true
		case runner.ModelProvidersEnv:
			return env, true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := s.Prices.Lookup(id); ok {
		t.Errorf("the run's table prices the claimed ID (%+v), so validate must have accepted it", m)
	}
}

// init asks for the Anthropic key from needsAnthropicKey, the one rule
// validate notes and the runner's gateway applies. Its answer is the vertex
// arm's now (R1): every run reaches Anthropic as the job's own service account,
// so no run needs the key and neither the pins nor a claim the checkout's layer
// holds can change that. The layer-claim row this test opened with belonged to
// the arm that is gone, and the answer is false in both states.
//
// Mutation that makes this fail: give AnthropicKeyNeeded back a body that reads
// the pins (the enforcing half below turns true for the file's own pins).
func TestNeedsAnthropicKeyAnswersTheVertexArm(t *testing.T) {
	const id = "anthropic/claude-sonnet-5.5"
	layer, ps := config.ParseProjectRepos([]byte(testProjectLayer+"claude_models:\n  openrouter: [\""+id+"\"]\n"),
		config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if len(ps) > 0 {
		t.Fatalf("the fixture layer is invalid: %v", ps)
	}
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Providers: map[string]config.ModelProvider{
		"openrouter": {Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api", Auth: "bearer",
			Secret: "openrouter-api-key", Models: []string{"deepseek/*"}, AllowDataTo: []string{"acme/other"}},
	}}
	cfg := &config.Config{Project: "aurora", Budget: &config.Budget{Mode: "enforce", PerRunUSD: 2},
		Agent: config.Agent{Model: "claude-sonnet-5-5",
			Models: config.ModelRoles{Coder: id, Reviewer: id}}}
	if needsAnthropicKey(lc, cfg, "acme/other") {
		t.Error("no layer: needsAnthropicKey = true for a Claude pin, and every run reaches Anthropic as the job's own service account")
	}
	cfg.Layer = layer
	if needsAnthropicKey(lc, cfg, "acme/other") {
		t.Error("the layer claims every pin: needsAnthropicKey = true, and the claim cannot change the vertex arm's answer")
	}
}

// claudeRouteYAML is a project config that routes one Claude model through an
// OpenRouter entry: the allow-list names the canonical ID (claude-sonnet-5-5),
// the route claims the route's own IDs, and the route's row is priced under
// model_prices (the shipped catalog has no Claude row).
const claudeRouteYAML = `providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models: ["anthropic/claude-sonnet-5.5", "anthropic/claude-opus-5.5"]
    allow_data_to: ["acme/app"]
model_prices:
  "anthropic/claude-sonnet-5.5": { input_per_m: 1, output_per_m: 2 }
  "anthropic/claude-opus-5.5": { input_per_m: 1, output_per_m: 2 }
`

// TestValidateResolvesARouteIDTheSameWayARunDoes (review finding on this
// change): a repository's pin written as the route's own ID
// (anthropic/claude-sonnet-5.5) is admitted by the owner's allow-list only when
// the routing switch actually routes that canonical ID. The allow-list names
// claude-sonnet-5-5, so admitting the route's spelling on its own would let a
// repository pin a model the owner never routed — past both the list and the
// switch — and charge the direct Anthropic table for it.
//
// validate resolves the route exactly as the run does (config.CheckAllowed
// takes the switch and the routes), which is the wiring this asserts: the
// switch is the operator's own local config, read offline.
//
// Hand mutation this fails on: dropping the switch argument at the validate
// call site (passing nil), which admits every anthropic/<id> pin.
func TestValidateResolvesARouteIDTheSameWayARunDoes(t *testing.T) {
	const canonical, routed = "claude-sonnet-5-5", "anthropic/claude-sonnet-5.5"
	agent := "  model: " + routed
	for _, tc := range []struct {
		name    string
		routing string
		ok      bool
	}{
		{"the switch routes the canonical ID", "routing: { claude: { via: openrouter, models: [" + canonical + "] } }\n", true},
		{"the switch routes another model", "routing: { claude: { via: openrouter, models: [claude-opus-5-5] } }\n", false},
		{"no switch at all", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := budgetProject(t, "budget: { mode: enforce, per_run_usd: 5, allowed_models: ["+canonical+"] }\n"+claudeRouteYAML+tc.routing, agent)
			// A checkout the route admits: claudeRouteYAML's allow_data_to is
			// acme/app, and without one this test ran in whatever repository the
			// test binary sits in — a checkout whose run carries no route at
			// all, which the switch rule now reports for the switch's own list
			// (the switch names claude-sonnet-5-5) as well as for a pin.
			inCheckoutOf(t, "acme/app")
			out, err := validateProblems(t, path)
			if tc.ok {
				if err != nil {
					t.Fatalf("a routed Claude pin was refused: %v\n%s", err, out)
				}
				return
			}
			if ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d (%v), want %d: a route ID the switch does not route was admitted\n%s", ExitCode(err), err, ExitUserError, out)
			}
			if !strings.Contains(out, "agent.models.coder") || !strings.Contains(out, routed) {
				t.Fatalf("the refusal does not name the pin the switch did not route:\n%s", out)
			}
		})
	}
}

// TestValidateTellsAViaDirectSwitchFromAnUnnamedModel is the review of this
// task's resolution line. `routing.claude` with `via: direct` and a model in
// its list is a legal spelling of the switch — "this ID stays direct while the
// ones I route go through a provider" — and the resolver answers RouteDirect
// for it exactly as it does for a model the list does not name (D1b's default).
// validate printed "no switch names it: D1b's default" for both, which is
// untrue of the first: the switch does name it, and it says so. doctor already
// tells the two apart ("-> direct (via: ...)"), and both commands read one
// switch, so the two lines cannot say different things about it.
//
// The pin here is claude-sonnet-5-5 with a claude-haiku-4-5 background pin, so
// one run of validate carries both states at once and each line is asserted
// against the model it is about.
func TestValidateTellsAViaDirectSwitchFromAnUnnamedModel(t *testing.T) {
	const claudePin = "agent:\n  model: claude-sonnet-5-5\n  models: { background: claude-haiku-4-5 }\nworkflows:"
	pinned := func() string {
		return pinnedFile(t, strings.Replace(cliMinimalYAML, "workflows:", claudePin, 1))
	}
	// The switch names the coder pin and says it stays direct.
	isolateProjects(t, t.TempDir())
	projectRouting(t, "routing:\n  claude:\n    via: direct\n    models: [claude-sonnet-5-5]\n")
	_, errOut, err := execute(t, "validate", pinned())
	if err != nil {
		t.Fatalf("validate: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, "routing.claude: claude-sonnet-5-5 -> direct (via: direct)") {
		t.Errorf("a switch naming the pin with via: direct is not printed as the switch's own line:\n%s", errOut)
	}
	if strings.Contains(errOut, "claude-sonnet-5-5 -> direct (no switch names it") {
		t.Errorf("the switch names claude-sonnet-5-5, and the line says it does not:\n%s", errOut)
	}
	// The switch names one pin and not the other: each line is about its own
	// model, and the state each one is in.
	isolateProjects(t, t.TempDir())
	projectRouting(t, "routing:\n  claude:\n    via: direct\n    models: [claude-haiku-4-5]\n")
	_, errOut, err = execute(t, "validate", pinned())
	if err != nil {
		t.Fatalf("validate: %v\n%s", err, errOut)
	}
	if !strings.Contains(errOut, "routing.claude: claude-haiku-4-5 -> direct (via: direct)") {
		t.Errorf("the named pin's line is missing or wrong:\n%s", errOut)
	}
	if !strings.Contains(errOut, "routing.claude: claude-sonnet-5-5 -> direct (no switch names it: D1b's default)") {
		t.Errorf("the unnamed pin's line is missing or wrong:\n%s", errOut)
	}
}

// TestValidateLevelsSameModel pins the review-level resolver (L3.1) wired into
// `fugaro validate` (L3.2, G2): a file whose first-line review and senior
// review would run the same exact model is refused here, naming both settings,
// before a launch is paid for. The run's bootstrap refuses the same task
// (config.ResolveLevels is L4.2's check too), and a repository that only finds
// out there has already spent a job.
//
// Mutation (drop the review_levels check from the checks newValidateCmd runs):
// this test fails, finding the same-model configuration valid.
func TestValidateLevelsSameModel(t *testing.T) {
	path := pinnedFile(t, strings.Replace(cliMinimalYAML, "workflows:",
		"agent: { first_line_review: on, models: { coder: deepseek/deepseek-v4-flash, reviewer: deepseek/deepseek-v4-flash } }\nworkflows:", 1))
	out, _, err := execute(t, "validate", path)
	if ExitCode(err) != ExitUserError || !strings.Contains(out, "l2.model and l1.model are both deepseek/deepseek-v4-flash") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	// --json carries the refusal as a problem, at the key the operator fixes.
	out, _, err = execute(t, "validate", "--json", path)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("--json: err = %v (out %q)", err, out)
	}
	var got validateOutput
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Valid || len(got.Problems) != 1 || got.Problems[0].Path != "agent.levels" || !strings.Contains(got.Problems[0].Message, "D721") {
		t.Fatalf("got %+v", got)
	}
}

// TestValidateLevelsRefusalIsSanitised: the resolver's refusal names the model
// the run will take, and no other validate check echoes that value, so this
// path is the one that would carry a terminal escape from a hand-written model
// id to the operator's screen. The launch path cleans it (ErrorText); validate
// prints the problem itself, so the problem's text is cleaned where it is built.
//
// The resolver is called with the configuration directly rather than through a
// file: a model id is a lifted key since S1 (D3237), so the value can only reach
// a run from the project layer — and a layer refuses a control or invisible
// character outright (config's layerProblems), so no fixture can carry one to
// this message. The value a run takes is what the sanitiser is for, whichever
// document wrote it.
//
// Mutation (drop oneLine from the two messages in reviewLevelProblems): this
// test fails, finding the escape byte in the problem's text.
func TestValidateLevelsRefusalIsSanitised(t *testing.T) {
	const esc = "a\x1b[31mb"
	cfg := &config.Config{Project: "aurora"}
	cfg.Agent.FirstLineReview = "on"
	cfg.Agent.Models = config.ModelRoles{Coder: esc, Reviewer: esc}
	ps, _ := reviewLevelProblems("", cfg, nil, nil, nil, nil)
	var found bool
	for _, p := range ps {
		if !strings.Contains(p.Message, "l2.model and l1.model are both") {
			continue
		}
		found = true
		if strings.ContainsRune(p.Message, 0x1b) {
			t.Errorf("the problem text carries an escape byte: %q", p.Message)
		}
	}
	if !found {
		t.Fatalf("the resolver did not refuse one model for both levels: %+v", ps)
	}
}

// TestReviewFloorUnpublishableWarns: the owner's review-level floor lives in
// the owner-only policy node, and `fugaro project policy publish` is the only
// thing that puts it there — a publish that needs a budget.mode for the node's
// budget block and the project's Realtime Database to write it into (L1.4).
// An installation without them can publish no floor at all, and its runs then
// resolve their levels from the rigor defaults alone, which is less review
// than the operator wrote: validate warns, naming the half that is missing and
// the command that publishes, and the file stays valid.
//
// Mutation (drop reviewFloorUnpublishable from newValidateCmd's warnings):
// this test fails, finding no warning for a floor nothing can publish.
func TestReviewFloorUnpublishableWarns(t *testing.T) {
	isolateProjects(t, t.TempDir())
	projectRouting(t, "review_floor: {pro: [l2]}\n")
	floorWarnings := func(errOut string) []string {
		t.Helper()
		var got []string
		for _, line := range strings.Split(errOut, "\n") {
			if rest, ok := strings.CutPrefix(line, "warning: review_floor: "); ok {
				got = append(got, rest)
			}
		}
		return got
	}
	_, errOut, err := execute(t, "validate", writeConfig(t, cliPinnedYAML))
	if err != nil {
		t.Fatalf("a floor nothing can publish is valid: %v (%q)", err, errOut)
	}
	got := floorWarnings(errOut)
	if len(got) != 1 || !strings.Contains(got[0], "no database") || !strings.Contains(got[0], "fugaro project policy publish") {
		t.Fatalf("floor warnings = %q (stderr %q)", got, errOut)
	}
	// --json carries it as a warning, never a problem.
	out, _, err := execute(t, "validate", "--json", writeConfig(t, cliPinnedYAML))
	if err != nil {
		t.Fatal(err)
	}
	var js validateOutput
	if err := json.Unmarshal([]byte(out), &js); err != nil {
		t.Fatal(err)
	}
	if !js.Valid {
		t.Fatalf("json = %+v", js)
	}
	var named bool
	for _, w := range js.Warnings {
		if w.Path == "review_floor" {
			named = true
		}
	}
	if !named {
		t.Fatalf("json warnings = %+v, want one at review_floor", js.Warnings)
	}
	// A config with a database publishes the floor, and validate says nothing
	// about it: the database is the one fugaro update --firebase-project writes.
	isolateProjects(t, t.TempDir())
	projectRouting(t, "budget: { mode: observe, rtdb_url: https://proj-1234-default-rtdb.firebaseio.com }\nreview_floor: {pro: [l2]}\n")
	pinned := writeConfig(t, strings.Replace(cliMinimalYAML, "workflows:", "agent:\n"+pinnedAgent+"\nworkflows:", 1))
	_, errOut, err = execute(t, "validate", pinned)
	if err != nil {
		t.Fatalf("a publishable floor is valid: %v (%q)", err, errOut)
	}
	if got := floorWarnings(errOut); len(got) != 0 {
		t.Fatalf("floor warnings = %q, want none for a floor this installation can publish (stderr %q)", got, errOut)
	}
}

// TestValidateReportsACatalogEntryItsProviderCannotFetch: the catalog is this
// installation's, and a dockerfile source on a provider with no reader is a
// build that fails after the operator has confirmed a billable one, so it is
// reported here instead — while the entry can still be changed. A repository
// the config does not name has no kind on this machine and is not judged.
func TestValidateReportsACatalogEntryItsProviderCannotFetch(t *testing.T) {
	lc := &localcfg.Config{
		Repos: map[string]localcfg.Repo{
			"acme/old": {Provider: "gitlab"},
			"acme/app": {Provider: "bitbucket"},
		},
		ImageCatalog: &config.Catalog{Entries: []config.Entry{
			{Name: "tools", Source: config.Source{Kind: config.SourceDockerfile, Repo: "acme/old", Path: "docker/tools.Dockerfile"}},
			{Name: "app", Source: config.Source{Kind: config.SourceDockerfile, Repo: "acme/app", Path: "docker/app.Dockerfile"}},
			{Name: "unlisted", Source: config.Source{Kind: config.SourceDockerfile, Repo: "acme/other", Path: "docker/other.Dockerfile"}},
			{Name: "inline", Source: config.Source{Kind: config.SourceInline, Inline: "FROM scratch\n"}},
		}},
	}
	ps := catalogSourceProblems(lc)
	if len(ps) != 1 {
		t.Fatalf("catalogSourceProblems = %+v, want one problem", ps)
	}
	if ps[0].Path != "image_catalog.entries[0].source.repo" || !strings.Contains(ps[0].Message, "cannot read a file out of acme/old") {
		t.Errorf("the problem = %+v, want the entry's repo and the build's own refusal", ps[0])
	}
	if ps := catalogSourceProblems(nil); len(ps) != 0 {
		t.Errorf("catalogSourceProblems with no config = %+v, want none", ps)
	}
}

// reviewInstallation writes the fugaro.yaml of a repository whose installation
// has named a Claude account — the state the independent cloud review was built
// for (D888: the first slice is `fugaro accounts add` plus the review job) and
// the state CSR6's notes speak in. naming is false for the installation that
// has named none, which is the state every one of those notes is silent in.
func reviewInstallation(t *testing.T, naming bool, local, agent, fileBlock string) string {
	t.Helper()
	isolateProjects(t, t.TempDir())
	if naming {
		local += "claude_accounts:\n  team-a:\n    allow_data_to:\n      - acme/sandbox\n"
	}
	projectRouting(t, local)
	// The three role pins are always written, whatever the caller's own agent
	// lines are: a file that names none is refused once the price rules hold in
	// every mode (AB3, D3020), and the notes below are about a file a run would
	// start.
	lines := pinnedAgent + "\n"
	if agent != "" {
		lines = agent + "\n" + lines
	}
	body := strings.Replace(cliMinimalYAML, "workflows:", "agent:\n"+lines+"workflows:", 1)
	return writeConfig(t, body+fileBlock)
}

// TestValidateNotesTheArtifactOutputCap (CSR6, D886): the reviewer's per-call
// output limit is what the review job's verdict artifact is written under, and
// a figure sized for a conversational reply clips it — a truncated artifact is
// a failed review and never a shorter ship — so validate says how the artifact
// needs it set. The figure is a policy key, so the note names the installation
// ceiling too.
//
// It is a note and never a refusal: whether a review is ever launched is not a
// fact this file decides, and a repository that wants a tighter cap for its
// other stages keeps it. An installation that has named no Claude account gets
// no note, and neither does a file that leaves the key unset.
func TestValidateNotesTheArtifactOutputCap(t *testing.T) {
	capNote := func(errOut string) []string {
		t.Helper()
		var got []string
		for _, line := range strings.Split(errOut, "\n") {
			if rest, ok := strings.CutPrefix(line, "note: agent.max_output_tokens.reviewer: "); ok {
				got = append(got, rest)
			}
		}
		return got
	}
	for _, tc := range []struct {
		name     string
		accounts bool
		agent    string
		want     bool
	}{
		{name: "below the artifact", accounts: true, agent: "  max_output_tokens: { reviewer: 8192 }", want: true},
		{name: "at the artifact", accounts: true, agent: "  max_output_tokens: { reviewer: 32000 }"},
		{name: "no cap", accounts: true, agent: "  max_output_tokens: { coder: 8192 }"},
		{name: "no named account", agent: "  max_output_tokens: { reviewer: 8192 }"},
	} {
		path := reviewInstallation(t, tc.accounts, "", tc.agent, "")
		out, errOut, err := execute(t, "validate", path)
		if err != nil || !strings.Contains(out, "is valid") {
			t.Fatalf("%s: validate must not refuse a tight cap: %v\nout: %s\nerr: %s", tc.name, err, out, errOut)
		}
		got := capNote(errOut)
		if !tc.want {
			if len(got) != 0 {
				t.Fatalf("%s: noted though no review job's artifact is at stake: %q", tc.name, got)
			}
			continue
		}
		if len(got) != 1 {
			t.Fatalf("%s: cap notes = %q (stderr %q)", tc.name, got, errOut)
		}
		for _, want := range []string{"8192", "D886", "a policy key"} {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: the note does not say %q: %q", tc.name, want, got[0])
			}
		}
	}
}

// TestValidateNotesTheSubscriptionStageBound (CSR6, F10): a review job runs on
// a Claude account, so its model calls never reach the gateway and
// budget.per_run_usd — the cap the gateway enforces — bounds none of them. The
// one ceiling over such a stage is agent.max_budget_usd, which is Claude Code's
// own estimate of the stage's cost: accurate for a Claude model, and about
// twenty-five times too high for a provider model, where it is therefore the
// figure an owner would be trusting by mistake.
//
// The note says so where the file sets a per-run cap, because that is the key
// whose promise a reader would take as covering the whole installation, and it
// is a note: the cap is a real bound on every other run and nothing here
// refuses it.
func TestValidateNotesTheSubscriptionStageBound(t *testing.T) {
	boundNote := func(errOut string) []string {
		t.Helper()
		var got []string
		for _, line := range strings.Split(errOut, "\n") {
			if rest, ok := strings.CutPrefix(line, "note: budget.per_run_usd: "); ok {
				got = append(got, rest)
			}
		}
		return got
	}
	for _, tc := range []struct {
		name     string
		accounts bool
		budget   string
		want     bool
	}{
		{name: "a cap beside a named account", accounts: true, budget: "budget: { per_run_usd: 5 }\n", want: true},
		{name: "no cap", accounts: true},
		{name: "no named account", budget: "budget: { per_run_usd: 5 }\n"},
	} {
		path := reviewInstallation(t, tc.accounts, "", "", tc.budget)
		out, errOut, err := execute(t, "validate", path)
		if err != nil || !strings.Contains(out, "is valid") {
			t.Fatalf("%s: validate must not refuse a cap it cannot enforce: %v\nout: %s\nerr: %s", tc.name, err, out, errOut)
		}
		got := boundNote(errOut)
		if !tc.want {
			if len(got) != 0 {
				t.Fatalf("%s: noted though no subscription stage is at stake: %q", tc.name, got)
			}
			continue
		}
		if len(got) != 1 {
			t.Fatalf("%s: bound notes = %q (stderr %q)", tc.name, got, errOut)
		}
		for _, want := range []string{"agent.max_budget_usd", "twenty-five times too high", "(F10)"} {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: the note does not say %q: %q", tc.name, want, got[0])
			}
		}
	}
}

// TestValidateNoteNamesTheAxisAndNotAClaudeAccount is AK9's (SEC) other half:
// the note about a per-run cap names the ACCOUNT AXIS and never "a Claude
// account", and it is still the note that is written where the cap is set and a
// profile lists an account.
//
// The note is the one of AK9's sentences an operator reads rather than a
// comment, and the distinction it has to keep is the same one the service's own
// refusals keep: a review job's calls are served by the value the axis names —
// an account, or the project's own Anthropic key (config.AnthropicKeyAccount),
// which is not an account — and a note that said "a Claude account" would tell
// an owner whose review runs on the key that the ceiling it describes does not
// apply to them.
func TestValidateNoteNamesTheAxisAndNotAClaudeAccount(t *testing.T) {
	path := reviewInstallation(t, true, "", "", "budget: { per_run_usd: 5 }\n")
	out, errOut, err := execute(t, "validate", path)
	if err != nil || !strings.Contains(out, "is valid") {
		t.Fatalf("validate refused an installation whose cap it only notes: %v\nout: %s\nerr: %s", err, out, errOut)
	}
	var note string
	for _, line := range strings.Split(errOut, "\n") {
		if rest, ok := strings.CutPrefix(line, "note: budget.per_run_usd: "); ok {
			note = rest
		}
	}
	if note == "" {
		t.Fatalf("the cap was not noted at all: %s", errOut)
	}
	if !strings.Contains(note, "account axis") {
		t.Errorf("the note does not name the axis: %q", note)
	}
	if strings.Contains(note, "Claude account") {
		t.Errorf("the note says a review job runs on a Claude account: %q", note)
	}
	// The facts the note is worth reading for are still in it (the prefix
	// above is the key whose promise it qualifies): the half of the run it is
	// about, the one ceiling there is, and the figure an owner would otherwise
	// be trusting by mistake.
	for _, want := range []string{"gateway", "agent.max_budget_usd", "twenty-five times too high"} {
		if !strings.Contains(note, want) {
			t.Errorf("the note no longer says %q: %q", want, note)
		}
	}
}

// TestValidateNotesTheCredentialsServicePrecondition (CSR6, E7): a review job
// mounts no credential of its own, so its read-only installation token and its
// account's model calls both come from the installation's credentials service
// — and the installation must be able to see, before anything is launched,
// which half of that precondition it is missing. Validate says it as a note,
// never a refusal: nothing in a fugaro.yaml is what is missing.
//
// The two halves are named separately because they are supplied by different
// things: the first is the installation's, and `fugaro update` is its remedy;
// the second is the BINARY's — the launcher carries the admission of a
// project-scoped caller as a constant (reviewJobAdmitted, true since 0.21.0) —
// so the note names upgrading Fugaro for it rather than a command against the
// installation that would change nothing, and it is the seam alone that puts a
// reader back in front of a binary that predates the flip. A note that stayed
// silent about the second would read as "the review will work once the service
// is deployed", which is false for such a binary.
func TestValidateNotesTheCredentialsServicePrecondition(t *testing.T) {
	const service = "credentials_service: { url: https://fugaro-credentials-abcde-uc.a.run.app }\n"
	preconditionNote := func(errOut string) []string {
		t.Helper()
		var got []string
		for _, line := range strings.Split(errOut, "\n") {
			if rest, ok := strings.CutPrefix(line, "note: credentials_service: "); ok {
				got = append(got, rest)
			}
		}
		return got
	}
	// Back to the tree's own value: the seam is a package variable, and a row
	// that left it false would judge whichever test ran next against a binary
	// that no longer exists.
	t.Cleanup(func() { reviewJobAdmitted = true })
	for _, tc := range []struct {
		name     string
		local    string
		accounts bool
		admitted bool
		want     []string
		avoid    []string
	}{
		{
			name: "both halves are missing", accounts: true,
			want: []string{"both halves of its precondition are missing", "fugaro update --firebase-project",
				"fugaro creds set github-app-key", "the service's admission of the review job's own caller",
				"brew upgrade dimipaun/tap/fugaro"},
		},
		{
			name: "the admission is the missing half", accounts: true, local: service, admitted: false,
			want: []string{"the half that is missing is the binary's own", "predates the release",
				"brew upgrade dimipaun/tap/fugaro", "no configuration here moves it"},
			avoid: []string{"--provision-credentials"},
		},
		{
			name: "the service is off, and the admission is built", accounts: true, admitted: true,
			want:  []string{"fugaro update --firebase-project", "fugaro creds set github-app-key"},
			avoid: []string{"predates the release", "the binary's own"},
		},
		{
			name: "both halves hold", accounts: true, local: service, admitted: true,
		},
		{
			// The same row as "the admission is the missing half", behind a
			// case whose own admission held. It is here because E7's second
			// half is a package variable: a row that read the one before it
			// instead of its own would find both halves holding and print
			// nothing at all.
			name: "the admission is the missing half, after one that held", accounts: true, local: service, admitted: false,
			want: []string{"the half that is missing is the binary's own", "predates the release",
				"brew upgrade dimipaun/tap/fugaro"},
			avoid: []string{"--provision-credentials"},
		},
		{
			name: "no named account", local: service,
		},
	} {
		// Decided by the row on every row: E7's second half is a package
		// variable, and one carried over from an earlier case would be a
		// state this row never asked for.
		reviewJobAdmitted = tc.admitted
		path := reviewInstallation(t, tc.accounts, tc.local, "", "")
		out, errOut, err := execute(t, "validate", path)
		if err != nil || !strings.Contains(out, "is valid") {
			t.Fatalf("%s: validate must not refuse the installation's own state: %v\nout: %s\nerr: %s", tc.name, err, out, errOut)
		}
		got := preconditionNote(errOut)
		if len(tc.want) == 0 {
			if len(got) != 0 {
				t.Fatalf("%s: noted though the cloud reviewer is not at stake: %q", tc.name, got)
			}
			continue
		}
		if len(got) != 1 {
			t.Fatalf("%s: precondition notes = %q (stderr %q)", tc.name, got, errOut)
		}
		for _, want := range tc.want {
			if !strings.Contains(got[0], want) {
				t.Errorf("%s: the note does not say %q: %q", tc.name, want, got[0])
			}
		}
		for _, avoid := range tc.avoid {
			if strings.Contains(got[0], avoid) {
				t.Errorf("%s: the note says %q, which is not the half that is missing: %q", tc.name, avoid, got[0])
			}
		}
		// No half's note may read as "deploy the service and the review works":
		// the command that cannot run yet is named in every one of them.
		if !strings.Contains(got[0], "fugaro review --pr N refuses") {
			t.Errorf("%s: the note does not name the launch that refuses: %q", tc.name, got[0])
		}
	}
}

// TestValidatePrintsNoAuth: `fugaro validate` reports no verdict on the auth a
// run has (R3, RA6). A repository's file may no longer choose one — release 2
// drops `auth` and gives every run the vertex path — so nothing validate
// prints may read as a line about a mode: the cascade-gateway rule is out of
// this command, and the only line left
// for a file that writes the key is the retirement note (`config.Resolution`'s,
// D3761), which says there is no auth setting rather than naming one.
//
// The plan's red step — this test failing on the cascade-gateway line before the
// change — was unsatisfiable, and is recorded here rather than shown. That rule
// was already unreachable on main: `cascadeProblems` guards on the run's
// auth not being `cascade`, and `config.Resolve` already dropped
// the retired key while `applyDefaults` gave the run `vertex`, so validate
// printed no cascade-gateway line on main either. This test therefore passes
// before and after the deletion, which is what makes the deletion safe; what it
// pins is the result, not a red step that cannot be produced.
//
// The fixture's file writes `auth: cascade`, the strongest case there is:
// it names a mode, so a reader that still judged one would have something to
// say here. The note is asserted to be the *only* mention of the key, so a
// cascade-gateway line (or any other mode-reporting line) reintroduced into
// this command fails this test.
func TestValidatePrintsNoAuth(t *testing.T) {
	f := newLaunchBudget(t, "observe")
	publishPolicy(t, f, cascadePolicyAllowList("observe"))
	out, errOut, err := execute(t, "validate", pinnedFile(t, cascadeCLI))
	if err != nil {
		t.Fatalf("a cascade file was refused: %v\nstdout:\n%s\nstderr:\n%s", err, out, errOut)
	}
	all := out + "\n" + errOut
	for _, banned := range []string{"agent.auth is ", "needs the budget gateway", "auth: cascade"} {
		if strings.Contains(all, banned) {
			t.Errorf("validate printed a line about the run's auth (%q):\n%s", banned, all)
		}
	}
	// The one line that may name the key is the retirement note, and nothing
	// else: it says the repository has no auth setting, which is the opposite of a
	// verdict on one.
	var mentions []string
	for _, line := range strings.Split(all, "\n") {
		if strings.Contains(line, "agent.auth") {
			mentions = append(mentions, line)
		}
	}
	if len(mentions) != 1 || !strings.Contains(mentions[0], "no auth mode any more") {
		t.Errorf("validate's only line about agent.auth is not the retirement note: %q", mentions)
	}
}

func TestValidateNoBuildNote(t *testing.T) {
	path := writeConfig(t, strings.Replace(cliMinimalYAML, "build: sh build.sh, ", "", 1))
	out, errOut, err := execute(t, "validate", path)
	if err != nil || !strings.Contains(out, "is valid") {
		t.Fatalf("a workflow with no build is refused: %v\nout: %s\nerr: %s", err, out, errOut)
	}
	if !strings.Contains(errOut, "note: app: no build; verify runs test only") {
		t.Errorf("no note for the missing build: %q", errOut)
	}
	_, errOut, _ = execute(t, "validate", writeConfig(t, cliMinimalYAML))
	if strings.Contains(errOut, "no build") {
		t.Errorf("a workflow with a build is noted: %q", errOut)
	}
}

// The review job runs the review stage, so its craft's limit (senior-review)
// is what clips the artifact, not the role's.
func TestReviewJobNotesUsesTheCraftLimit(t *testing.T) {
	for _, tc := range []struct {
		name, craft, role, want string
	}{
		{"craft below", "8192", "64000", "note: crafts.senior-review.max_output_tokens: is 8192"},
		{"craft above a low role", "64000", "8192", ""},
	} {
		path := reviewInstallation(t, true, "crafts:\n  senior-review:\n    max_output_tokens: "+tc.craft+"\n",
			"  max_output_tokens: { reviewer: "+tc.role+" }", "")
		_, errOut, err := execute(t, "validate", path)
		if err != nil {
			t.Fatalf("%s: %v\n%s", tc.name, err, errOut)
		}
		if strings.Contains(errOut, "verdict") != (tc.want != "") || !strings.Contains(errOut, tc.want) {
			t.Errorf("%s: stderr = %q, want %q", tc.name, errOut, tc.want)
		}
	}
}

func TestValidateNotesAnOverriddenRoleLimit(t *testing.T) {
	const crafts = "crafts:\n  coder:\n    max_output_tokens: 50000\n"
	for _, tc := range []struct {
		name, local, agent, want string
	}{
		{"overridden", crafts, "  max_output_tokens: { coder: 4096 }",
			"note: agent.max_output_tokens.coder: is overridden by the local config's craft limit: coder 50000, review 50000, merge-judge 50000"},
		{"same figure", crafts, "  max_output_tokens: { coder: 50000 }", ""},
		{"no role limit", crafts, "", ""},
		{"no craft limit", "", "  max_output_tokens: { coder: 4096 }", ""},
	} {
		path := reviewInstallation(t, false, tc.local, tc.agent, "")
		_, errOut, err := execute(t, "validate", path)
		if err != nil {
			t.Fatalf("%s: %v\n%s", tc.name, err, errOut)
		}
		if strings.Contains(errOut, "is overridden by") != (tc.want != "") || !strings.Contains(errOut, tc.want) {
			t.Errorf("%s: stderr = %q, want %q", tc.name, errOut, tc.want)
		}
	}
}
