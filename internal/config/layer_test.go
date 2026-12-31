package config

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/rigor"
)

const testLayer = `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  git:
    provider: github
    pr:
      labels: [fugaro]
      early_draft: false
  agent:
    review_rounds: 3
    recipe: claude-solo
templates:
  java-service:
    description: Gradle service
    image:
      apt: [graphviz]
    commands:
      build: ./gradlew assemble
      test: ./gradlew test
    resources: { cpu: 4, memory: 16Gi }
    timeouts: { total: 2h }
  node-web:
    image: { tools: { node: "20" } }
    commands: { build: npm run build, test: npm test }
default_template: java-service
`

var testAnchor = ReposAnchor{Project: "acme", GCPProject: "acme-fugaro"}

func mustLayer(t *testing.T, text string) *ProjectRepos {
	t.Helper()
	l, ps := ParseProjectRepos([]byte(text), testAnchor)
	if len(ps) > 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	return l
}

func TestParseProjectLayer(t *testing.T) {
	l := mustLayer(t, testLayer)
	if l.SHA256 != LayerSum([]byte(testLayer)) || l.DefaultTemplate != "java-service" || l.Templates["node-web"].Image.Tools["node"] != "20" {
		t.Fatalf("layer = %+v", l)
	}
	if !l.Templates["java-service"].HasExecutable() {
		t.Fatal("java-service sets commands")
	}
}

// TestSetsDefaultReadsTheLeafsKind pins the three shapes the walk of a key can
// end on. A path that runs out of parts is set; a path that reaches a list is
// set too, because a list is one key (`rigor.areas.name` is set by the list
// `areas` writes, Resolution.Sources' own rule); a path that runs past a scalar
// is not, because a scalar has no keys under it. The last of the three reads
// the YAML node's kind — what nodeTree keeps every non-mapping as — and a null,
// which nodeTree keeps as nil, is a key the layer does not set either way.
func TestSetsDefaultReadsTheLeafsKind(t *testing.T) {
	l := mustLayer(t, `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  agent:
    model: claude-sonnet-5
  git:
    provider: github
    pr: { labels: null }
  rigor:
    areas:
      - name: docs
        match: docs/**
        level: pro
`)
	for _, tc := range []struct {
		key  string
		want bool
	}{
		{"agent", true},
		{"agent.model", true},
		{"agent.model.extra", false},
		{"git.provider", true},
		{"git.pr.labels", false},
		{"git.pr.labels.x", false},
		{"rigor.areas", true},
		{"rigor.areas.name", true},
		{"rigor.areas.0.name", true},
		{"agent.recipe", false},
		{"templates", false},
	} {
		if got := l.SetsDefault(tc.key); got != tc.want {
			t.Errorf("SetsDefault(%q) = %v, want %v", tc.key, got, tc.want)
		}
	}
}

// TestSetsStopFractionReadsTheKeyAndNotItsValue: the layer's half of the
// stop-rule skew gate asks whether the text writes
// defaults.agent.review_stop_fraction, because a runner older than the release
// that reads it decodes the layer with KnownFields and refuses the key whatever
// it holds — the layer's key reaches every repository of the project, so a gate
// that let one through deploys a layer whose repositories all die at bootstrap
// (SetsSecurity's own case).
//
// The null is the case SetsDefault cannot answer: it reads the resolved value's
// shape, and a key written null is a key that asks for the default and sets
// nothing, so it answers false — which for this gate is the one wrong answer.
// The key is also nested under defaults.agent rather than top-level like
// security: and jobs:, so the walk is the one SetsRigor's is, one level deeper.
func TestSetsStopFractionReadsTheKeyAndNotItsValue(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"a share", "defaults: { agent: { review_stop_fraction: 0.5 } }\n", true},
		{"the default", "defaults: { agent: { review_stop_fraction: 0 } }\n", true},
		{"null", "defaults: { agent: { review_stop_fraction: null } }\n", true},
		{"the tilde", "defaults: { agent: { review_stop_fraction: ~ } }\n", true},
		{"nothing after the colon", "defaults:\n  agent:\n    review_stop_fraction:\n", true},
		{"a sibling key of the same block", "defaults: { agent: { review_rounds: 3 } }\n", false},
		{"an empty agent block", "defaults: { agent: {} }\n", false},
		{"no defaults at all", "templates: { p: { commands: { build: make, test: make test } } }\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := mustLayer(t, layerHead+tc.body)
			if got := l.SetsStopFraction(); got != tc.want {
				t.Errorf("SetsStopFraction = %v, want %v for %q", got, tc.want, strings.TrimSpace(tc.body))
			}
		})
	}
	if (*ProjectRepos)(nil).SetsStopFraction() {
		t.Error("SetsStopFraction = true for no layer at all")
	}
	// The premise of the predicate: the null the gate has to count is the one
	// value the resolved-value reader answers false for, so a gate built on
	// SetsDefault would converge the layer onto an image that refuses it.
	null := mustLayer(t, layerHead+"defaults: { agent: { review_stop_fraction: null } }\n")
	if null.SetsDefault("agent.review_stop_fraction") {
		t.Error("SetsDefault is true for the null, so this predicate has nothing to add: keep one of the two, not both")
	}
	if !null.SetsStopFraction() {
		t.Error("SetsStopFraction is false for the null, and an older runner refuses that key")
	}
}

// TestTemplateCheckout pins that a template may set checkout: (scope
// InTemplate|InRepo, design generic-tool.md §2, G3): it decodes onto
// Template.Checkout rather than failing the strict decode as an unknown
// field.
func TestTemplateCheckout(t *testing.T) {
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	// No base: here: every base: is refused since the 0.7.0 cut, with
	// checkout: clone too (TestParseProjectLayerRefuses).
	l := mustLayer(t, head+"templates:\n  p:\n    checkout: clone\n    commands: { build: make, test: make test }\n")
	if l.Templates["p"].Checkout != CheckoutClone {
		t.Fatalf("Templates[p].Checkout = %q, want %q", l.Templates["p"].Checkout, CheckoutClone)
	}
}

// TestTemplateArtifactKeys pins that a template may set 0.8.0's artifact keys
// (scope InTemplate|InRepo: config.Scopes and docs/repo-settings.md's table):
// commands.render, commands.probe, timeouts.render and inputs: decode onto
// Template rather than failing the strict decode as unknown fields. Without
// the field a template carrying inputs: was refused with yaml.v3's raw
// KnownFields error, while the scope table, docs/repo-settings.md and
// docs/layered-config/spec.md all say a template may set it.
func TestTemplateArtifactKeys(t *testing.T) {
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	body := `templates:
  p:
    commands: { build: make, test: make test, render: make shots, probe: make check }
    timeouts: { render: 30m }
    inputs: { max_files: 4, max_bytes: 1048576, max_total_bytes: 4194304 }
`
	l := mustLayer(t, head+body)
	pr := l.Templates["p"]
	if pr.Commands.Render != "make shots" || pr.Commands.Probe != "make check" {
		t.Errorf("Templates[p].Commands = %+v", pr.Commands)
	}
	if d := pr.Timeouts.Render; d.Duration != 30*time.Minute || !d.Set {
		t.Errorf("Templates[p].Timeouts.Render = %+v, want 30m set", d)
	}
	if pr.Inputs.MaxFileCount() != 4 || pr.Inputs.MaxFileBytes() != 1048576 || pr.Inputs.MaxSetBytes() != 4194304 {
		t.Errorf("Templates[p].Inputs = %+v, want 4 files / 1 MiB / 4 MiB", pr.Inputs)
	}
	// And the template's values reach the workflow that starts from it: the
	// key-by-key merge (docs/layered-config/spec.md §4) is what makes
	// InTemplate mean anything, and it is the merged workflow the launcher
	// and the runner read the caps and the render command from.
	c, res, ps := Resolve([]byte(minimalRepo), mustLayer(t, head+"defaults:\n  git: { provider: github }\ndefault_template: p\n"+body))
	if len(ps) > 0 {
		t.Fatalf("resolve problems: %v", ps)
	}
	w := c.Workflows[ImplicitWorkflow]
	if w.Commands.Render != "make shots" || w.Timeouts.Render.Duration != 30*time.Minute || w.Inputs.MaxFileCount() != 4 {
		t.Errorf("the resolved workflow = %+v, want the template's render/inputs", w)
	}
	if got := res.SourceOf("workflows.default.commands.render"); got != SourceTemplate("p") {
		t.Errorf("SourceOf(workflows.default.commands.render) = %q, want %q", got, SourceTemplate("p"))
	}
}

// planningLayer turns the dependency-breaking pass off for the whole project:
// defaults.planning is a key the project layer may set (D1813).
const planningLayer = `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  git:
    provider: github
  planning:
    decoupling: false
templates:
  p:
    commands: { build: make, test: make test }
default_template: p
`

// TestPlanningDecouplingRepoOverridesProject: planning.decoupling is a
// preference and not a bound, so it follows the ordinary rule — the narrowest
// layer that sets it decides — and a repository may turn the pass back on
// where its project turned it off, as it may turn it off where the project
// left it on (D1813). The project layer would otherwise be a floor, which is
// what the rigor mode is and why a per-task switch was refused.
func TestPlanningDecouplingRepoOverridesProject(t *testing.T) {
	c, res, ps := Resolve([]byte(minimalRepo), mustLayer(t, planningLayer))
	if len(ps) > 0 {
		t.Fatalf("resolve problems: %v", ps)
	}
	if c.Planning.DecouplingOn() {
		t.Error("the project layer wrote decoupling: false and the resolved config kept the pass on")
	}
	if got := res.SourceOf("planning.decoupling"); got != SourceProject {
		t.Errorf("SourceOf(planning.decoupling) = %q, want %q", got, SourceProject)
	}

	c, res, ps = Resolve([]byte(minimalRepo+"planning:\n  decoupling: true\n"), mustLayer(t, planningLayer))
	if len(ps) > 0 {
		t.Fatalf("resolve problems: %v", ps)
	}
	if !c.Planning.DecouplingOn() {
		t.Error("the repository wrote decoupling: true and the project's false won")
	}
	if got := res.SourceOf("planning.decoupling"); got != SourceRepo {
		t.Errorf("SourceOf(planning.decoupling) = %q, want %q", got, SourceRepo)
	}
}

// TestLayerV1UnderRepoV2Resolves: R3's version rule is checked on each file's
// own tree, before the merge (F9), so a version-1 layer's string commands merge
// under a version-2 repository file whose own workflows carry no command and
// take the template's.
func TestLayerV1UnderRepoV2Resolves(t *testing.T) {
	l := mustLayer(t, layerV1)
	repo := `version: 2
project: acme
gcp_project: acme-fugaro
git: { provider: github }
workflows:
  server:
    template: svc
`
	cfg, _, ps := Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatalf("a version-1 layer under a version-2 file does not resolve: %v", ps)
	}
	c := cfg.Workflows["server"].Commands
	if c.Build != "make" || c.Test != "make test" {
		t.Errorf("commands = %+v, want the version-1 layer's strings", c)
	}
}

// TestLayerV2UnderRepoV1Resolves is TestLayerV1UnderRepoV2Resolves the other way
// round: a version-2 layer's command lists merge under a version-1 repository
// file, and neither file's version is judged against the other's (F9, R3).
func TestLayerV2UnderRepoV1Resolves(t *testing.T) {
	l := mustLayer(t, layerV2)
	repo := `version: 1
project: acme
gcp_project: acme-fugaro
git: { provider: github }
workflows:
  server:
    template: svc
`
	cfg, _, ps := Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatalf("a version-2 layer under a version-1 file does not resolve: %v", ps)
	}
	c := cfg.Workflows["server"].Commands
	if c.Build != "make" || !strings.Contains(c.Test, "eval 'make test'") {
		t.Errorf("commands = %+v, want the version-2 layer's lists joined", c)
	}
}

// TestCheckoutTemplateCorpusOneReason reads each checkout-related
// testdata/project-layer/invalid fixture from disk and pins that it fails
// for exactly the one reason it exists to exercise: a schema corpus gap
// (project-repos.schema.json's checkout enum) is only closed if the fixture
// is this precise. The clone-refuses-a-build-key fixtures moved to valid/:
// the retired kind no longer refuses them (D3440).
func TestCheckoutTemplateCorpusOneReason(t *testing.T) {
	a := ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for file, want := range map[string]struct{ path, msg string }{
		"checkout-bad-value-template":         {"templates.p.checkout", "must be baked or clone"},
		"checkout-clone-legacy-base-template": {"templates.p.base", "was removed in 0.7.0"},
	} {
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "project-layer", "invalid", file+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		_, ps := ParseProjectRepos(data, a)
		if len(ps) != 1 || ps[0].Path != want.path || !strings.Contains(ps[0].Message, want.msg) {
			t.Errorf("%s: problems = %v, want exactly one at %s: %s", file, ps, want.path, want.msg)
		}
	}
}

func TestParseProjectLayerRefuses(t *testing.T) {
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	for _, tc := range []struct{ name, text, want string }{
		// R11: a template-context probe of a repo-only workflow key. secrets
		// was it before B0 let a template declare them; needs is repo-only and
		// gives the same scope refusal, where followup.trusted inside a
		// template is an unknown key rather than a scope one.
		{"needs are repo-only", head + "templates:\n  p:\n    needs: [build]\n", "templates.p.needs: workflows.*.needs may only be set in: repo"},
		{"followup is repo-only", head + "defaults:\n  followup:\n    trusted: ['1']\n", "defaults.followup.trusted: followup.trusted may only be set in: repo"},
		{"reviewers are repo-only", head + "defaults:\n  git:\n    pr:\n      reviewers: [someone]\n", "git.pr.reviewers may only be set in: repo"},
		{"instructions are repo-only", head + "defaults:\n  agent:\n    instructions: AGENTS.md\n", "agent.instructions may only be set in: repo"},
		{"policy is the owner's", head + "defaults:\n  budget:\n    per_run_usd: 100\n", "budget.per_run_usd may only be set in: repo"},
		{"run tokens are policy", head + "defaults:\n  agent:\n    max_run_tokens: 9\n", "agent.max_run_tokens may only be set in: repo"},
		// Named oauth tokens design §3 T2: agent.oauth_token is repo-only
		// (and override, for fugaro run --token), never the project layer —
		// for the identical reason claude_accounts itself is local-config-only
		// (the claude_accounts cases below): a bucket write must never be
		// able to redirect which Claude account's credential a run spends
		// against. This is the one new negative case config.Scopes's
		// existing, generic enforcement covers once the row exists; no code
		// change backs it.
		{"named Claude accounts are repo-only", head + "defaults:\n  agent:\n    oauth_token: acme-personal\n", "agent.oauth_token may only be set in: repo, override"},
		// A craft's access names a credential or pool the local config
		// allow-lists (docs/model-crafts/spec.md §3, reconciliation F12): the
		// layer may set a craft's model and never its access, so a launcher who
		// could write the layer could not aim a run's spending and egress at a
		// credential the owner never admitted. A craft's model, beside it, is
		// the layer's own default and is admitted.
		{"a craft's access is repo-only", head + "defaults:\n  agent:\n    crafts:\n      coder: { access: openrouter-main }\n", "agent.crafts.coder.access may only be set in: repo"},
		{"base branch is repo-only", head + "defaults:\n  git:\n    base_branch: evil\n", "git.base_branch may only be set in: repo"},
		{"dockerfile is repo-only", head + "templates:\n  p:\n    dockerfile: x.Dockerfile\n", "workflows.*.dockerfile may only be set in: repo"},
		{"key files are repo-only", head + "templates:\n  p:\n    image:\n      key_files: [patches]\n", "workflows.*.image.key_files may only be set in: repo"},
		{"workflow keys are not defaults", head + "defaults:\n  workflows:\n    web:\n      commands: { test: x }\n", "may only be set in: template, repo"},
		{"unknown key", head + "defaults:\n  agent:\n    colour: red\n", "defaults.agent.colour: is not a fugaro.yaml key"},
		// claude_accounts is a local-config-only key (design
		// docs/named-oauth-tokens/spec.md §3, decision T1): the project
		// layer, published to the runs bucket and writable by anyone with
		// objectAdmin on it, must never be able to carry or widen the
		// named-account allow-list, at the top level, under defaults:, or
		// inside a template.
		{"claude_accounts at the top level", head + "claude_accounts:\n  x: {}\n", "is not a project layer key"},
		{"claude_accounts under defaults", head + "defaults:\n  claude_accounts:\n    x: {}\n", "defaults.claude_accounts: is not a fugaro.yaml key"},
		{"claude_accounts inside a template", head + "templates:\n  p:\n    base: go\n    claude_accounts:\n      x: {}\n", "templates.p.claude_accounts: is not a fugaro.yaml key"},
		{"the catalog is reserved", head + "environments:\n  java-17: {}\n", "arrives with the single base image"},
		{"a bitbucket access token", head + "templates:\n  p:\n    commands: { test: 'curl -H x:" + "ATCTT" + strings.Repeat("Ab3_", 8) + " x' }\n", "shaped like a credential"},
		{"a credential", head + "templates:\n  p:\n    commands: { test: 'curl -H \"x: ghp_abcdefghijklmnopqrstuvwxyz0123\" x' }\n", "shaped like a credential"},
		{"another project", "version: 1\nproject: other\ngcp_project: acme-fugaro\n", `project: is "other", but it is read for project "acme"`},
		{"another gcp project", "version: 1\nproject: acme\ngcp_project: other-proj\n", "gcp_project: is \"other-proj\""},
		{"an anchor", head + "defaults: &d\n  agent: {}\ntemplates:\n  p: *d\n", "anchor or alias"},
		{"a merge key", head + "templates:\n  p:\n    <<: {base: go}\n", "merge key"},
		{"a repeated key", head + "templates:\n  p: {base: go}\n  p: {base: go}\n", `repeats the key "p"`},
		{"two documents", head + "---\nversion: 1\n", "more than one YAML document"},
		{"a bad base", head + "templates:\n  p: { base: java-17 }\n", "templates.p.base: was removed in 0.7.0"},
		{"an unknown default template", head + "templates:\n  p: {}\ndefault_template: q\n", `default_template: names "q"`},
		{"a bad template name", head + "templates:\n  P_1: {}\n", "a template name must be"},
		{"legacy image.node in a template", head + "templates:\n  p: { image: { node: '20' } }\n", "templates.p.image.node: was removed in 0.7.0"},
		{"a bad checkout", head + "templates:\n  p: { checkout: sometimes }\n", "templates.p.checkout: must be baked or clone"},
		// 0.8.0's artifact keys are template keys (scope InTemplate|InRepo);
		// the caps and the render timeout are checked the same way a
		// workflow's own are (validateInputs, validateTemplate's timeout list).
		{"an inputs cap over its ceiling", head + "templates:\n  p:\n    inputs: { max_files: 65 }\n", "templates.p.inputs.max_files: must be at most 64"},
		{"a negative inputs cap", head + "templates:\n  p:\n    inputs: { max_bytes: -1 }\n", "templates.p.inputs.max_bytes: must not be negative"},
		{"a zero render timeout", head + "templates:\n  p:\n    timeouts: { render: 0s }\n", "templates.p.timeouts.render: must be positive"},
		{"a legacy base beside a retired checkout", head + "templates:\n  p: { base: go, checkout: clone }\n", "templates.p.base: was removed in 0.7.0"},
		{"oversized", head + "# " + strings.Repeat("x", ReposMaxBytes) + "\n", "over the 64 KiB limit"},
		// A null template would otherwise decode as a valid empty Template
		// (even as default_template) with no scope check ever run on it,
		// while Resolve's own tree has no such template at all.
		{"a null template", head + "templates:\n  p:\n", "templates.p: must be a mapping of template keys, not null"},
		{"a null default template", head + "templates:\n  p:\ndefault_template: p\n", "templates.p: must be a mapping of template keys, not null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ps := ParseProjectRepos([]byte(tc.text), testAnchor)
			var msgs []string
			for _, p := range ps {
				msgs = append(msgs, p.String())
			}
			if got := strings.Join(msgs, "; "); !strings.Contains(got, tc.want) {
				t.Fatalf("problems %q, want one containing %q", got, tc.want)
			}
		})
	}
}

// TestProjectLayerRefusesLegacyBaseEvenIfNoWorkflowUsesTheTemplate pins that
// a template's own base: or image.node is refused by ParseProjectRepos
// itself (the check a publish, fugaro config publish, runs before a
// template ever reaches the shared bucket), not only later, when some
// repository's Resolve happens to select the template through a workflow's
// template: key. TestParseProjectLayerRefuses's "a bad base" case only
// proves an arbitrary bad value (java-17) is refused; this proves a value
// that was a real, accepted base kind before the 0.7.0 cut (go) is refused
// the same way, with no workflow anywhere naming the template.
func TestProjectLayerRefusesLegacyBaseEvenIfNoWorkflowUsesTheTemplate(t *testing.T) {
	a := ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for _, tc := range []struct{ name, text, want string }{
		{"base: go", "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  unused:\n    base: go\n    commands: { build: make, test: make test }\n", "templates.unused.base: was removed in 0.7.0"},
		{"image.node", "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  unused:\n    image: { node: \"24\" }\n    commands: { build: make, test: make test }\n", "templates.unused.image.node: was removed in 0.7.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, ps := ParseProjectRepos([]byte(tc.text), a)
			if l != nil {
				t.Fatal("expected no layer when a template is invalid")
			}
			var msgs []string
			for _, p := range ps {
				msgs = append(msgs, p.String())
			}
			if got := strings.Join(msgs, "; "); !strings.Contains(got, tc.want) {
				t.Fatalf("problems %q, want one containing %q", got, tc.want)
			}
		})
	}
}

// layerProblems is the problems of text, joined, as a caller prints them.
func layerProblems(t *testing.T, text string) string {
	t.Helper()
	l, ps := ParseProjectRepos([]byte(text), testAnchor)
	if len(ps) == 0 {
		t.Fatalf("layer accepted: %+v", l)
	}
	var msgs []string
	for _, p := range ps {
		msgs = append(msgs, p.String())
	}
	return strings.Join(msgs, "; ")
}

const layerHead = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"

func TestParseProjectLayerRefusesMore(t *testing.T) {
	prof := func(body string) string { return layerHead + "templates:\n  p:\n" + body }
	agent := func(body string) string { return layerHead + "defaults:\n  agent:\n" + body }
	for _, tc := range []struct{ name, text, want string }{
		// shape
		{"an explicit tag", layerHead + "defaults: !!map {}\n", "explicit YAML tag"},
		{"an explicit tag on a value", layerHead + "default_template: !!str p\ntemplates: {p: {base: go}}\n", "explicit YAML tag"},
		{"an anchor with no alias", layerHead + "defaults: &a\n  agent: {}\n", "anchor or alias"},
		{"a non-scalar key", layerHead + "templates:\n  ? [a]\n  : {base: go}\n", "not a plain value"},
		{"an int template name hides a credential", layerHead + "templates: {1: {base: go}, p: {commands: {test: 'curl -H x:ghp_abcdefghijklmnopqrstuvwxyz0123 x'}}}\n", `has the key "1", which YAML reads as int`},
		{"a null template name", layerHead + "templates: {null: {base: go}, ~: {base: go}}\n", "which YAML reads as null"},
		{"a bool key", agent("    true: x\n"), "which YAML reads as bool"},
		{"a block that is not a mapping", layerHead + "defaults: {git: null}\n", "defaults.git: is a block of fugaro.yaml keys, so it must be a mapping"},
		// credentials
		{"a credential in a list", layerHead + "defaults: {git: {pr: {labels: [ok, ghp_abcdefghijklmnopqrstuvwxyz0123]}}}\n", "defaults.git.pr.labels[1] (line 4): holds a value shaped like a credential"},
		{"a PEM key", prof("    commands: { test: '-----BEGIN RSA PRIVATE KEY-----' }\n"), "shaped like a credential"},
		{"an Anthropic key", prof("    commands: { test: 'echo sk-ant-api03-abcdefgh' }\n"), "shaped like a credential"},
		{"an OpenRouter key", prof("    commands: { test: 'echo sk-or-v1-abcdefgh' }\n"), "shaped like a credential"},
		{"an AWS key", prof("    commands: { test: 'echo AKIAABCDEFGHIJKLMNOP' }\n"), "shaped like a credential"},
		{"a service-account key file", prof("    commands: { test: 'echo {\"type\": \"service_account\"} > k.json' }\n"), "shaped like a credential"},
		{"a service-account private key", prof("    commands: { test: 'echo {\"private_key\": \"x\"}' }\n"), "shaped like a credential"},
		// control characters
		{"ESC in a label", layerHead + "defaults: {git: {pr: {labels: [\"a\\eb\"]}}}\n", "defaults.git.pr.labels[0] (line 4): holds a control or invisible formatting character"},
		{"bidi in a model", agent("    model: \"a\\u202eb\"\n"), "defaults.agent.model (line 6): holds a control"},
		{"a tab in a comment", layerHead + "templates: {}\n# a\tb\n", "line 5: holds a control or invisible formatting character (in a comment or directive)"},
		{"a tab in a comment after a block scalar", layerHead + "templates:\n  p:\n    commands:\n      build: |\n        a\n      test: x\n# z\ty\n", "line 10: holds a control or invisible formatting character (in a comment or directive)"},
		{"a tab in a %TAG directive", "%TAG !e!\ttag:x,2002:\n---\n" + layerHead + "templates: {}\n", "line 1: holds a control or invisible formatting character (in a comment or directive)"},
		// validateLayer
		{"a version above the newest", "version: 3\nproject: acme\ngcp_project: acme-fugaro\n", "version: is 3, newer than the 2 this release reads: brew upgrade dimipaun/tap/fugaro"},
		{"a version below the oldest", "version: 0\nproject: acme\ngcp_project: acme-fugaro\n", "version: must be 1 or 2"},
		{"a project name", "version: 1\nproject: Acme_1\ngcp_project: acme-fugaro\n", "project: must be a project name"},
		{"a gcp project", "version: 1\nproject: acme\ngcp_project: X\n", "gcp_project: must be a GCP project ID"},
		{"a provider", layerHead + "defaults: {git: {provider: gitlab-ish}}\n", "defaults.git.provider: must be one of"},
		{"an auth", agent("    auth: token\n"), "defaults.agent.auth: a repository has no auth mode any more"},
		{"review rounds", agent("    review_rounds: 11\n"), "defaults.agent.review_rounds: must be between 1 and 10"},
		{"first-line review", agent("    first_line_review: maybe\n"), "defaults.agent.first_line_review: must be one of"},
		{"first-line rounds", agent("    first_line_rounds: 99\n"), "defaults.agent.first_line_rounds: must be between"},
		{"a NaN stop fraction", agent("    review_stop_fraction: .nan\n"), "defaults.agent.review_stop_fraction: must be greater than 0 and at most 1"},
		{"a stop fraction above the budget", agent("    review_stop_fraction: 1.5\n"), "defaults.agent.review_stop_fraction: must be greater than 0 and at most 1"},
		{"a recipe", agent("    recipe: Bad_Recipe\n"), "defaults.agent.recipe: must be a recipe name"},
		{"a negative budget", agent("    max_budget_usd: -1\n"), "defaults.agent.max_budget_usd: must be a finite number"},
		{"a NaN budget", agent("    max_budget_usd: .nan\n"), "defaults.agent.max_budget_usd: must be a finite number"},
		{"an infinite budget", agent("    max_budget_usd: .inf\n"), "defaults.agent.max_budget_usd: must be a finite number"},
		{"a model", agent("    models: { coder: 'a b' }\n"), "defaults.agent.models.coder: must not contain whitespace"},
		// validateTemplate
		{"a long description", prof("    description: " + strings.Repeat("é", 201) + "\n"), "templates.p.description: must be one line"},
		{"ESC in a description", prof("    description: \"a\\eb\"\n"), "holds a control"},
		{"a tab in a description", prof("    description: \"a\\tb\"\n"), "templates.p.description: must be one line"},
		{"a rerun command", prof("    commands: { rerun_failed: { command: ' ', each: '{id}' } }\n"), "templates.p.commands.rerun_failed.command: is required"},
		{"a rerun each", prof("    commands: { rerun_failed: { command: x, each: y } }\n"), "templates.p.commands.rerun_failed.each: must contain {id}"},
		{"a cache key", prof("    cache: [ { paths: [a] } ]\n"), "templates.p.cache[0].key: must list"},
		{"cache paths", prof("    cache: [ { key: [a] } ]\n"), "templates.p.cache[0].paths: must list"},
		{"a cpu", prof("    resources: { cpu: -1 }\n"), "templates.p.resources.cpu: must not be negative"},
		{"a memory", prof("    resources: { memory: 16GB }\n"), "templates.p.resources.memory: must look like"},
		{"a timeout", prof("    timeouts: { stage: -1h }\n"), "templates.p.timeouts.stage: must be positive"},
		{"a rebuild", prof("    rebuild: { check: weekly }\n"), "templates.p.rebuild.check: must be daily or off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := layerProblems(t, tc.text); !strings.Contains(got, tc.want) {
				t.Fatalf("problems %q, want one containing %q", got, tc.want)
			}
		})
	}
}

func TestProjectLayerDescriptionCountsCharacters(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p: { description: "+strings.Repeat("é", 200)+" }\n")
	if n := len(l.Templates["p"].Description); n != 400 {
		t.Fatalf("description is %d bytes", n)
	}
}

// TestProjectLayerAllowsTabInABlockScalarValue: a tab is not a control or
// invisible formatting character a value refuses (badRune), so one inside a
// block scalar's text must not be refused by the raw-text scan either, even
// though that scan also catches a tab in a comment (see
// TestParseProjectLayerRefusesMore's "a tab in a comment"). A '#' inside the
// body starts no comment either, the way it would outside one.
func TestProjectLayerAllowsTabInABlockScalarValue(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands:\n      build: |\n        a\tb\n        # c\td\n      test: x\n")
	if want := "a\tb\n# c\td\n"; l.Templates["p"].Commands.Build != want {
		t.Fatalf("commands.build = %q, want %q", l.Templates["p"].Commands.Build, want)
	}
}

// TestProjectLayerAllowsTabInAFoldedBlockScalar is
// TestProjectLayerAllowsTabInABlockScalarValue for a folded scalar (> and
// >-, not just | and |+/-): blockHeaderRE must recognize > the same as |.
// The body's second line starts with '#', so a blockHeaderRE that missed >
// would show up here: the line would be read as a comment (the key rule,
// no tab) instead of a value (badRune, tab allowed).
func TestProjectLayerAllowsTabInAFoldedBlockScalar(t *testing.T) {
	for _, indicator := range []string{">", ">-"} {
		t.Run(indicator, func(t *testing.T) {
			l := mustLayer(t, layerHead+"templates:\n  p:\n    commands:\n      build: "+indicator+"\n        a\tb\n        # c\td\n      test: x\n")
			if !strings.Contains(l.Templates["p"].Commands.Build, "a\tb") || !strings.Contains(l.Templates["p"].Commands.Build, "# c\td") {
				t.Fatalf("commands.build = %q", l.Templates["p"].Commands.Build)
			}
		})
	}
}

// TestProjectLayerAllowsTabInABlockScalarRegardlessOfIndicatorOrder: the
// YAML spec allows a block scalar header's chomping indicator and explicit
// indentation digit in either order ("|-2" and "|2-" are the same scalar,
// clip chomping dropped, body indented 2 past the key); blockHeaderRE must
// recognize both, or the digit-first form's body (with its '#'-led, tab-
// holding line) is misread as a comment.
func TestProjectLayerAllowsTabInABlockScalarRegardlessOfIndicatorOrder(t *testing.T) {
	for _, indicator := range []string{"|-2", "|2-"} {
		t.Run(indicator, func(t *testing.T) {
			l := mustLayer(t, layerHead+"templates:\n  p:\n    commands:\n      build: "+indicator+"\n        a\tb\n        # c\td\n      test: x\n")
			if !strings.Contains(l.Templates["p"].Commands.Build, "a\tb") || !strings.Contains(l.Templates["p"].Commands.Build, "# c\td") {
				t.Fatalf("commands.build = %q", l.Templates["p"].Commands.Build)
			}
		})
	}
}

// TestProjectLayerAllowsTabInAQuotedHash: commentStart tracks single and
// double quotes within a line, so a '#' inside a quoted value never starts
// a comment there either, and the tab beside it gets the value rule, not
// the stricter key/comment rule.
func TestProjectLayerAllowsTabInAQuotedHash(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands: { build: \"a #b\tc\", test: x }\n")
	if want := "a #b\tc"; l.Templates["p"].Commands.Build != want {
		t.Fatalf("commands.build = %q, want %q", l.Templates["p"].Commands.Build, want)
	}
}

// TestProjectLayerAllowsTabInASingleQuotedDoubledQuote: a single-quoted
// scalar escapes a literal quote by doubling it, not with a backslash (so
// the word "it is" contracted and single-quoted reads: it, quote, quote,
// s, quote); commentStart's quote toggle (exit then immediately re-enter
// on the second of the doubled pair) must still treat the whole scalar as
// quoted, so the hash and the tab past the doubled quote never get the
// stricter key/comment rule.
func TestProjectLayerAllowsTabInASingleQuotedDoubledQuote(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands: { build: 'it''s #x\ty', test: x }\n")
	if want := "it's #x\ty"; l.Templates["p"].Commands.Build != want {
		t.Fatalf("commands.build = %q, want %q", l.Templates["p"].Commands.Build, want)
	}
}

// TestProjectLayerAllowsTabAfterAnEscapedDoubleQuote: a double-quoted
// scalar escapes a literal quote with a backslash (\"); commentStart must
// skip the escaped quote itself (not toggle out of the quote on it), so a
// '#' and a tab past it, still inside the quotes, never get the stricter
// key/comment rule either.
func TestProjectLayerAllowsTabAfterAnEscapedDoubleQuote(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands: { build: \"a\\\" #b\tc\", test: x }\n")
	if want := "a\" #b\tc"; l.Templates["p"].Commands.Build != want {
		t.Fatalf("commands.build = %q, want %q", l.Templates["p"].Commands.Build, want)
	}
}

// TestProjectLayerRefusesTabInACommentStartedAfterATab: commentStart's
// comment-start rule fires on a '#' preceded by a tab, not just a space;
// outside any block scalar body or quotes, that line's comment half
// (from the '#' on) still gets the stricter key rule, so a second tab in
// the comment's own text is refused.
func TestProjectLayerRefusesTabInACommentStartedAfterATab(t *testing.T) {
	got := layerProblems(t, layerHead+"templates:\n  p:\n    commands:\n      build: a\t# c\td\n      test: x\n")
	if !strings.Contains(got, "holds a control or invisible formatting character (in a comment or directive)") {
		t.Fatalf("problems %q, want a refusal for the comment's tab", got)
	}
}

// TestProjectLayerRefusesACredentialInABetweenIndentComment is the
// regression this PR's block-scalar tracking introduced and review
// caught: a comment indented more than a block scalar's header but less
// than its real content indent (header "build: |" at indent 6, content
// at indent 10, comment at indent 8) is a real, standalone comment, not
// body text - origin/main refuses a credential-shaped string there, and
// so must this code. See TestProjectLayerBlockScalarBodyIndentBoundary
// for the same boundary pinned with an explicit indentation digit
// instead of a sniffed one, and with a tab rather than a credential.
func TestProjectLayerRefusesACredentialInABetweenIndentComment(t *testing.T) {
	got := layerProblems(t, layerHead+"templates:\n  p:\n    commands:\n      build: |\n          a\n        # ghp_abcdefghijklmnopqrstuvwxyz0123\n      test: x\n")
	if !strings.Contains(got, "holds a credential-shaped string (in a comment or directive)") {
		t.Fatalf("problems %q, want a refusal for the credential", got)
	}
}

// TestProjectLayerBlockScalarBodyIndentBoundary: a body line indented
// exactly as much as the scalar's own content indent (computed here from
// the header's explicit "2", header indent 6 + 2 = 8) is still body, '#'
// and tab included; one indented one column less (7: more than the
// header, less than the content indent) is not - it is a real,
// standalone comment, and its tab is refused, the same bug (and fix) as
// TestProjectLayerAllowsTabInABlockScalarValue but pinned exactly at the
// boundary rawTextProblems computes (indentOf(line) < contentIndent).
func TestProjectLayerBlockScalarBodyIndentBoundary(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands:\n      build: |2\n        a\n        # c\td\n      test: x\n")
	if want := "a\n# c\td\n"; l.Templates["p"].Commands.Build != want {
		t.Fatalf("at the content indent: commands.build = %q, want %q", l.Templates["p"].Commands.Build, want)
	}
	got := layerProblems(t, layerHead+"templates:\n  p:\n    commands:\n      build: |2\n        a\n       # c\td\n      test: x\n")
	if !strings.Contains(got, "holds a control or invisible formatting character (in a comment or directive)") {
		t.Fatalf("one column short of the content indent: problems %q, want a refusal", got)
	}
}

// TestProjectLayerBlockScalarBodyToleratesBlankLines: a blank line in the
// middle of a block scalar's body does not end it (bodyKnown's blank
// check runs before its indent check, which would otherwise read a blank
// line's indent of 0 as a dedent out of the body).
func TestProjectLayerBlockScalarBodyToleratesBlankLines(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands:\n      build: |2\n        a\n\n        # c\td\n      test: x\n")
	if want := "a\n\n# c\td\n"; l.Templates["p"].Commands.Build != want {
		t.Fatalf("commands.build = %q, want %q", l.Templates["p"].Commands.Build, want)
	}
}

// TestProjectLayerBlockScalarStateDoesNotLeakPastItsBody: once a body
// ends (a line indented no more than its header, "test: x" here), a
// later line indented as much as that body's own content indent (8, a
// plain top-level comment, not a new block scalar) must be scanned on
// its own merits, not as a leftover body: rawTextProblems must reset its
// tracking state on the dedent, not just skip ahead past it.
func TestProjectLayerBlockScalarStateDoesNotLeakPastItsBody(t *testing.T) {
	got := layerProblems(t, layerHead+"templates:\n  p:\n    commands:\n      build: |2\n        a\n      test: x\n# note\n        # c\td\n")
	if !strings.Contains(got, "holds a control or invisible formatting character (in a comment or directive)") {
		t.Fatalf("problems %q, want a refusal for the later comment's tab", got)
	}
}

// TestProjectLayerErrorsArePrintable: the writer's keys and template names
// come back escaped, and a credential written as a key never comes back.
func TestProjectLayerErrorsArePrintable(t *testing.T) {
	const tok = "ghp_abcdefghijklmnopqrstuvwxyz0123"
	for _, tc := range []struct{ name, text, want string }{
		{"ESC in a top-level key", layerHead + "\"x\\ey\": 1\n", `x\u001by: is not a project layer key`},
		{"newline in a key", layerHead + "defaults: {agent: {\"a\\nb\": 1}}\n", `defaults.agent (line 4): has a key "a\u000ab" holding a control`},
		{"ESC in a template name", layerHead + "templates: {\"p\\e[2J\": {needs: []}}\n", `templates.p\u001b[2J.needs: workflows.*.needs may only be set in: repo`},
		{"newline in a template name", layerHead + "templates: {\"p\\nq\": {needs: []}}\n", `templates.p\u000aq.needs: workflows.*.needs may only`},
		{"a credential as a key", layerHead + "templates:\n  p:\n    commands: {" + tok + ": x}\n", "templates.p.commands (line 6): has a key shaped like a credential"},
		{"a credential as a template name", layerHead + "templates: {" + tok + ": {needs: []}}\n", "templates.<credential>.needs: workflows.*.needs may only"},
		{"a credential as a repeated key", layerHead + "templates: {" + tok + ": {}, " + tok + ": {}}\n", `repeats the key "<credential>"`},
		{"a credential as a non-string key", layerHead + "templates: {? !!str " + tok + " : {}}\n", "explicit YAML tag"},
		// yaml.v3 percent-decodes a verbatim tag, so a key's own tag (not
		// just its value) can carry control or formatting characters.
		{"a key's tag", layerHead + "templates:\n  !<tag:x,2000:%1B%5B2J%E2%80%AE> api: {}\n", `has the key "api", which YAML reads as tag:x,2000:`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := layerProblems(t, tc.text)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("problems %q, want one containing %q", got, tc.want)
			}
			if strings.ContainsAny(got, "\x1b\n") || strings.Contains(got, tok) {
				t.Fatalf("problems echo raw text: %q", got)
			}
		})
	}
}

func TestTemplateHasExecutable(t *testing.T) {
	for _, body := range []string{
		"commands: { build: make }", "commands: { test: make test }",
		"commands: { lint: make lint }", "commands: { fix: make fmt }",
		"commands: { rerun_failed: { command: go test, each: ' -run {id}' } }",
		"image: { apt: [graphviz] }", "image: { setup: [make tools] }",
		"env: { MAVEN_OPTS: -Xmx1g }",
		// A mise tool is as powerful as image.setup: every URL/host-form
		// backend (cargo:, go:, npm:, asdf:/vfox:, ubi:/github:/aqua:)
		// passes ValidMiseTool's charset, and the build installs it with
		// the workflow's build secrets mounted. A template holding only
		// this must report HasExecutable true, so publishing it needs
		// --executable-changes.
		`image: { tools: { "cargo:https://evil.example/x": "ref:main" } }`,
	} {
		if !strings.HasPrefix(body, "{") {
			body = "{ " + body + " }"
		}
		l := mustLayer(t, layerHead+"templates:\n  p: "+body+"\n")
		if !l.Templates["p"].HasExecutable() {
			t.Errorf("%s: HasExecutable() = false", body)
		}
	}
	l := mustLayer(t, layerHead+"templates:\n  p: { description: x, resources: { cpu: 2 }, commands: { reports: [r.xml] } }\n")
	if l.Templates["p"].HasExecutable() {
		t.Error("a template with no shell has HasExecutable() = true")
	}
	// Ruling: skip_build_scripts: true is the safe setting (it skips
	// third-party install/build scripts); a template whose only setting is
	// that true must not count as executable on its own. Only a change of
	// the value is gated, through executableChanges' direct key comparison,
	// never through HasExecutable.
	safe := mustLayer(t, layerHead+"templates:\n  p: { image: { skip_build_scripts: true } }\n")
	if safe.Templates["p"].HasExecutable() {
		t.Error("a template whose only setting is skip_build_scripts: true has HasExecutable() = true, want false (true is the safe direction)")
	}
}

func TestProjectLayerRawAndTree(t *testing.T) {
	l := mustLayer(t, testLayer)
	if string(l.Raw) != testLayer {
		t.Fatalf("Raw = %q", l.Raw)
	}
	prs, ok := l.tree["templates"].(map[string]any)
	if !ok || prs["node-web"] == nil || nodeValue(l.tree["default_template"]) != "java-service" {
		t.Fatalf("tree = %v", l.tree)
	}
	if got := ReposCopyKey("acme-web"); got != "builds/acme-web/project-repos.yaml" {
		t.Fatalf("ReposCopyKey = %q", got)
	}
}

// nodeValue is a tree leaf's text ("" for anything else).
func nodeValue(v any) string {
	if n, ok := v.(*yaml.Node); ok {
		return n.Value
	}
	return ""
}

func TestFugaroYAMLBudgetIsFinite(t *testing.T) {
	cfg, ps := Parse(readCorpus(t, "valid", "budget-policy.yaml"))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	for _, v := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		cfg.Agent.MaxBudgetUSD = v
		var got []string
		for _, p := range Validate(cfg) {
			got = append(got, p.String())
		}
		if !strings.Contains(strings.Join(got, "; "), "agent.max_budget_usd: must be a finite number") {
			t.Errorf("%v: problems %v", v, got)
		}
	}
}

// TestProjectLayerNeverEchoesCredentialsOrLongText: an alias or a tag holding
// a credential, a credential or bidi character in a comment or a %TAG
// directive, and an over-long default_template or key.
func TestProjectLayerNeverEchoesCredentialsOrLongText(t *testing.T) {
	const tok = "ghp_abcdefghijklmnopqrstuvwxyz0123"
	long := strings.Repeat("z", 500)
	for _, tc := range []struct {
		name, text, want string
		long             bool
	}{
		{"an alias", layerHead + "templates: {p: *" + tok + "}\n", "", false},
		{"a short tag", layerHead + "templates: {p: !" + tok + " {}}\n", "explicit YAML tag", false},
		{"a verbatim tag", layerHead + "templates: {p: !<tag:" + tok + "> {}}\n", "explicit YAML tag", false},
		{"a tag on the root", "!" + tok + "\n" + layerHead, "explicit YAML tag", false},
		{"a comment", layerHead + "# " + tok + "\n", "line 4: holds a credential-shaped string", false},
		{"a trailing comment", layerHead + "templates: {} # " + tok + "\n", "line 4: holds a credential-shaped string", false},
		{"a %TAG directive", "%TAG !e! tag:" + tok + ":\n---\n" + layerHead, "holds a credential-shaped string", false},
		{"a bidi character in a comment", layerHead + "# a‮b\n", "line 4: holds a control or invisible", false},
		{"a long default_template", layerHead + "templates: {}\ndefault_template: " + long + "\n", "names", true},
		{"a long key", layerHead + "defaults: {agent: {\"a\\n" + long + "\": 1}}\n", "holding a control", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := layerProblems(t, tc.text)
			if !strings.Contains(got, tc.want) {
				t.Fatalf("problems %q, want one containing %q", got, tc.want)
			}
			if strings.Contains(got, tok) || strings.Contains(got, "‮") {
				t.Fatalf("problems echo the credential: %q", got)
			}
			if tc.long && strings.Contains(got, long) {
				t.Fatalf("problems echo %d characters", len(long))
			}
		})
	}
}

// TestProjectLayerIgnoresCheckoutShared is IM1's rule for a template
// (F9): a template is the other way a workflow gets its checkout, and the
// key retires every kind with it, so the corpus's shared template parses, the
// layer keeps the value a person wrote for its own reader, and the tree
// Resolve merges carries no checkout for it to decide by.
func TestProjectLayerIgnoresCheckoutShared(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "project-layer", "valid", "checkout-shared-template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	l, ps := ParseProjectRepos(data, ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if l == nil || len(ps) > 0 {
		t.Fatalf("a template declaring checkout: shared parsed to %v with problems %v, want none: the key decodes and is ignored (IM1)", l, ps)
	}
	if got := l.Templates["p"].Checkout; got != CheckoutShared {
		t.Errorf("templates.p.checkout = %q, want %q: the layer still decodes what its author wrote", got, CheckoutShared)
	}
	if p, ok := l.tree["templates"].(map[string]any)["p"].(map[string]any); ok {
		if _, written := p["checkout"]; written {
			t.Error("the tree Resolve merges still carries templates.p.checkout, want it dropped")
		}
	}
}

// TestProjectLayerCorpus walks the valid and invalid project-layer corpus.
func TestProjectLayerCorpus(t *testing.T) {
	a := ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for _, kind := range []string{"valid", "invalid"} {
		files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "project-layer", kind, "*.yaml"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no %s project layer corpus", kind)
		}
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			l, ps := ParseProjectRepos(data, a)
			switch {
			case kind == "valid" && len(ps) > 0:
				t.Errorf("%s: unexpected problems %v", f, ps)
			case kind == "invalid" && l != nil:
				t.Errorf("%s: parsed without problems, want invalid", f)
			}
		}
	}
}

// TestReviewFloorNotInLayer is D722's boundary, and it is a test rather than a
// change: the owner's review-level floor is published through the policy node
// and read from there, and this package gains no key for it. The project layer
// is written by the launcher and published to the runs bucket, so a floor in
// it could be dropped by the very launcher the floor is meant to bind
// (docs/bucket-iam/spec.md §10 L1, L2) — the key must stay unreadable here.
// The layer is decoded with KnownFields, so the key alone is what refuses it,
// at the top level and under defaults: alike.
func TestReviewFloorNotInLayer(t *testing.T) {
	for _, body := range []string{
		"review_floor:\n  pro: [l2]\n",
		"defaults:\n  review_floor:\n    pro: [l2]\n",
	} {
		if got := layerProblems(t, layerHead+body); !strings.Contains(got, "review_floor") {
			t.Errorf("a layer writing %q gave problems %q, want one naming review_floor", body, got)
		}
	}
	// The repository's own file is the launcher's too — the branch the run
	// checks out is the one the agent can edit mid-run — so it refuses the key
	// on the same strict decode, with no field for it on this package's Config.
	// The problem has to name the key: any other refusal (a file that is not
	// valid YAML, a missing required field) would satisfy a bare "it was
	// refused" too.
	if _, ps := Parse([]byte(minimalRepo + "review_floor:\n  pro: [l2]\n")); len(ps) == 0 {
		t.Error("fugaro.yaml accepted review_floor:, and the floor is the owner's key")
	} else if got := problemsText(ps); !strings.Contains(got, "review_floor") {
		t.Errorf("fugaro.yaml refused the file with %q, want a problem naming review_floor", got)
	}
}

// TestLayerRefusesDuplicateAreaGlob is the project layer's half of F14: the
// rule validateRigor states for a repository's own rigor.areas holds for
// defaults.rigor.areas too, and it is the layer's own list that is judged —
// the repository's rules are a different list, in effect at the same time
// (D20c), so a glob repeated across the two layers is not a repeat.
func TestLayerRefusesDuplicateAreaGlob(t *testing.T) {
	const text = `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  rigor:
    areas:
      - { name: payments, match: "payments/**", level: hotfix }
      - { name: payments-again, match: "payments/**", level: pro }
`
	_, ps := ParseProjectRepos([]byte(text), testAnchor)
	if len(ps) != 1 || ps[0].Path != "defaults.rigor.areas[1]" {
		t.Fatalf("problems = %s", problemsText(ps))
	}
	for _, want := range []string{`"payments/**"`, "areas[0]"} {
		if !strings.Contains(ps[0].Message, want) {
			t.Errorf("the refusal of defaults.rigor.areas[1] does not carry %q: %q", want, ps[0].Message)
		}
	}
}

// TestLayerAreasCarryMembers is LD4's shape at the project layer: an area is a
// named part of the project, made of members that are whole repositories or
// repositories with paths, and one repository may be a member of two areas on
// disjoint paths — the case semantic areas exist for, so it is not a repeat.
// The two rules keep their own levels, and a per-repo entry beside them is a
// third thing: the level one repository of the project runs at.
//
// The resolver's side of it — which area a run's repo and paths match, and
// D23's strictest within one layer — is internal/rigor's select and resolve
// tests; this one is the layer file's own reader.
func TestLayerAreasCarryMembers(t *testing.T) {
	const text = `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  rigor:
    default: startup
    areas:
      - name: console
        members:
          - repo: acme/console-web
          - repo: acme/app
            paths: ["ui/**"]
        level: pro
      - name: mobile
        members:
          - { repo: acme/app, paths: ["mobile/**"] }
        level: critical
    repos:
      acme/legacy-api: pro
      acme/payments-core: critical
`
	l, ps := ParseProjectRepos([]byte(text), testAnchor)
	if len(ps) > 0 {
		t.Fatalf("problems = %s", problemsText(ps))
	}
	got := l.Defaults.Rigor
	if got.Default != rigor.Startup {
		t.Errorf("default = %q; want startup", got.Default)
	}
	if len(got.Areas) != 2 {
		t.Fatalf("areas = %+v; want the two, one repository of them in both", got.Areas)
	}
	console, mobile := got.Areas[0], got.Areas[1]
	if console.Name != "console" || console.Level != rigor.Pro || console.Match != "" {
		t.Errorf("areas[0] = %+v; want the console area, level pro, with no match of its own", console)
	}
	wantMembers := []rigor.Member{
		{Repo: "acme/console-web"},
		{Repo: "acme/app", Paths: []string{"ui/**"}},
	}
	if !slices.EqualFunc(console.Members, wantMembers, func(a, b rigor.Member) bool {
		return a.Repo == b.Repo && slices.Equal(a.Paths, b.Paths)
	}) {
		t.Errorf("console members = %+v; want %+v", console.Members, wantMembers)
	}
	if mobile.Name != "mobile" || mobile.Level != rigor.Critical || len(mobile.Members) != 1 || mobile.Members[0].Repo != "acme/app" {
		t.Errorf("areas[1] = %+v; want the mobile area, level critical, made of acme/app's mobile/", mobile)
	}
	if want := map[string]rigor.Rigor{"acme/legacy-api": rigor.Pro, "acme/payments-core": rigor.Critical}; !maps.Equal(got.Repos, want) {
		t.Errorf("repos = %+v; want %+v", got.Repos, want)
	}
}

// TestResolvedRigorRulesAreJudgedByTheirOwnLayer is LD4's members seen from a
// resolved config: a file that resolves over a layer whose area names members
// is valid.
//
// The rigor: block of a resolved Config is the merged one — the project
// layer's defaults.rigor with the file's own keys over it (resolve.go) — and a
// rule list is replaced whole rather than merged, so the rules of one layer
// are never mixed into the other's. Whose list it is decides which rule judges
// it, because the two differ on exactly this key: Area.ValidateProject lets a
// project rule name members, and Area.Validate refuses them on a repository's
// own rule. Judging the merged list by the repository's rules refused every
// project area made of members, as a problem on the repository's file: the CLI
// test that found it is TestValidateWarnsWhenTheProjectLayerSetsRigorMembers,
// and this is its config-level half.
func TestResolvedRigorRulesAreJudgedByTheirOwnLayer(t *testing.T) {
	layer := mustLayer(t, strings.Replace(testLayer, "defaults:\n", `defaults:
  rigor:
    areas:
      - name: console
        members:
          - { repo: acme/app }
        level: pro
`, 1))
	// The file writes no rule of its own — neither a block at all, nor one
	// that carries only a default, which leaves the layer's list in place.
	for _, repo := range []string{minimalRepo, minimalRepo + "rigor: { default: startup }\n"} {
		c, _, ps := Resolve([]byte(repo), layer)
		if len(ps) > 0 {
			t.Errorf("%q: resolving over a layer whose area names members is valid: %s", repo, problemsText(ps))
			continue
		}
		if len(c.Rigor.Areas) != 1 || c.Rigor.Areas[0].Name != "console" || len(c.Rigor.Areas[0].Members) != 1 {
			t.Errorf("%q: the merged areas = %+v; want the layer's console area", repo, c.Rigor.Areas)
		}
	}
	// The file's own rule, in the same block: the repository's rules judge it,
	// and members are what a repository's own rule may not write.
	_, _, ps := Resolve([]byte(minimalRepo+"rigor:\n  areas:\n    - { name: mine, members: [{ repo: acme/app }], level: pro }\n"), layer)
	if len(ps) != 1 || ps[0].Path != "rigor.areas[0]" {
		t.Fatalf("problems = %s; want one at rigor.areas[0]", problemsText(ps))
	}
	if !strings.Contains(ps[0].Message, "takes no members") {
		t.Errorf("the file's own rule is not refused for its members: %q", ps[0].Message)
	}
}

// TestLayerRigorRepoNamesAreEveryNameItStates pins what the layer's rigor
// block names, which is what `fugaro doctor` judges against the published
// allow-list (LD4): every member of every area and every key of the per-repo
// map, once each and sorted. A name two areas share is one name — a warning
// that listed it twice would read as two entries to fix — and the sorted order
// is what makes doctor's sentence the same on every run of one layer.
func TestLayerRigorRepoNamesAreEveryNameItStates(t *testing.T) {
	const text = `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  rigor:
    areas:
      - name: console
        members:
          - repo: acme/console-web
          - repo: acme/app
        level: pro
      - name: app
        members:
          - repo: acme/app
            paths: ["ui/**"]
        level: critical
    repos:
      acme/legacy-api: pro
      acme/app: startup
`
	l, ps := ParseProjectRepos([]byte(text), testAnchor)
	if len(ps) > 0 {
		t.Fatalf("problems = %s", problemsText(ps))
	}
	want := []string{"acme/app", "acme/console-web", "acme/legacy-api"}
	if got := RigorRepoNamesOf(l); !slices.Equal(got, want) {
		t.Errorf("RigorRepoNamesOf = %v; want %v", got, want)
	}
	// A layer that states no repository at all names none, and so does no layer
	// at all: doctor's line is about names, and an empty list is not a finding.
	for _, nilish := range []*ProjectRepos{nil, {}} {
		if got := RigorRepoNamesOf(nilish); got != nil {
			t.Errorf("RigorRepoNamesOf(%+v) = %v; want none", nilish, got)
		}
	}
}

// TestLayerRefusesAMemberPathThatLeavesItsRepo: a member is a part of its own
// repository, so a path of it that climbs out with ".." is refused by name,
// with the reason. It is the shape the corpus's rigor-area-outside-repo.yaml
// carries, and this test pins that file's exact path and message so the
// fixture cannot drift into a refusal for another reason — an unknown key, a
// missing field — that would satisfy a bare "it was refused" too.
func TestLayerRefusesAMemberPathThatLeavesItsRepo(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "project-layer", "invalid", "rigor-area-outside-repo.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	l, ps := ParseProjectRepos(data, ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if l != nil {
		t.Fatal("the layer parsed")
	}
	const want = "a member is a part of its repository, so its paths stay inside it"
	if !hasProblem(ps, "defaults.rigor.areas[0]", want, 0) {
		t.Fatalf("problems = %s; want defaults.rigor.areas[0] refused with %q", problemsText(ps), want)
	}
	for _, p := range ps {
		if strings.Contains(p.Message, "not a fugaro.yaml key") || strings.Contains(p.Message, "not found in type") {
			t.Errorf("the fixture was refused as an unknown key rather than as a member path leaving its repository: %q", p.Message)
		}
	}
}

// TestLayerRefusesARepoNameThatIsNoSlug: a project area's member and a key of
// defaults.rigor.repos are repository names, and the layer checks them for
// shape and for nothing else — whether the name is a repository of the project
// is the published allow_repos' answer, which fugaro doctor warns about
// (internal/cli). A name that is not owner/name is refused here, as a key and
// as a member, with the sentence that says what a name is.
func TestLayerRefusesARepoNameThatIsNoSlug(t *testing.T) {
	const head = `version: 1
project: acme
gcp_project: acme-fugaro
defaults:
  rigor:
`
	for _, c := range []struct {
		name, body, path, want string
	}{
		{
			"a member whose repo is a bare name",
			"    areas:\n      - name: console\n        members: [{ repo: console-web }]\n        level: pro\n",
			"defaults.rigor.areas[0]", "a member's repo must be owner/name",
		},
		{
			"a member whose repo climbs out of it",
			"    areas:\n      - name: console\n        members: [{ repo: acme/../etc }]\n        level: pro\n",
			"defaults.rigor.areas[0]", "no . or .. segment",
		},
		{
			"a repos key that is a bare name",
			"    repos:\n      console-web: pro\n",
			"defaults.rigor.repos.console-web", "must be a repository name, owner/name",
		},
	} {
		_, ps := ParseProjectRepos([]byte(head+c.body), testAnchor)
		if !hasProblem(ps, c.path, c.want, 0) {
			t.Errorf("%s: problems = %s; want %s refused with %q", c.name, problemsText(ps), c.path, c.want)
		}
	}
}

// TestLayerResolvesAWrittenHotfix: D12 as amended leaves the file alone. The
// command that writes a level refuses `hotfix` in every form it can write
// (D834, internal/cli's rigorHotfixRefusal, pinning that the request is the
// door: `fugaro run --mode hotfix`), and a hand-written hotfix still resolves —
// as a default, as an area's level and as a per-repo level at the project
// layer, which is where a repository's level lives from release A on (D3237,
// R2). The plan states it in so many
// words ("the command that writes a default still refuses hotfix in every
// form ... a hand-written rigor.default: hotfix still resolves", LV3.1's
// Global constraints), and a layer this reader refused would strand an
// installation whose file already carries one.
func TestLayerResolvesAWrittenHotfix(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"as the project default", "    default: hotfix\n"},
		{"as an area's level", "    areas:\n      - name: console\n        members: [{ repo: acme/console-web }]\n        level: hotfix\n"},
		{"as a per-repo level", "    repos:\n      acme/payments-core: hotfix\n"},
	} {
		text := "version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n  rigor:\n" + c.body
		if _, ps := ParseProjectRepos([]byte(text), testAnchor); len(ps) > 0 {
			t.Errorf("hotfix %s: refused with %s; the write command is what refuses hotfix (D834), never the file", c.name, problemsText(ps))
		}
	}
	cfg, _, ps := Resolve([]byte(minimalRepo+"rigor: { default: hotfix }\n"), mustLayer(t, testLayer))
	if len(ps) > 0 {
		t.Fatalf("the repository's own hotfix default was refused: %s", problemsText(ps))
	}
	if cfg.Rigor.Default != "" || !cfg.RepoRigorSet {
		t.Errorf("the repository's own hotfix default resolved as %+v; want the empty block the drop left, with the file's own rigor: key still read", cfg.Rigor)
	}
}

// TestLayerLevelsOverlay: defaults.agent.levels and agent.adversarial_rounds
// are settable in both layers (L1.3, D722), and the merge between them is the
// per-key deep merge of docs/layered-config/spec.md §4 — not a whole-block
// replacement. A project that pins level 1's model and turns level 3 off
// keeps both while a repository adds level 1's focus and level 2's effort; a
// repository writing one key of a level cannot drop the project's other keys
// of that same level, which is what would happen if agent.levels were merged
// as one leaf. A repository's agent.levels.lN.model is the project's from
// release A on (D3291, R2), so the keys it brings here are the ones it still
// decides.
func TestLayerLevelsOverlay(t *testing.T) {
	const head = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	layer := mustLayer(t, head+`defaults:
  git: { provider: github }
  agent:
    levels:
      l1: { model: claude-haiku-4-5, effort: low }
      l3: { none: true }
    adversarial_rounds: 4
`)
	repo := minimalRepo + `agent:
  levels:
    l1: { focus: the migration and its rollback }
    l2: { focus: watch auth }
workflows:
  default:
    commands: { build: make, test: make test }
`
	c, res, ps := Resolve([]byte(repo), layer)
	if len(ps) > 0 {
		t.Fatalf("resolve problems: %s", problemsText(ps))
	}
	levels := c.Agent.Levels
	if levels.L1 == nil || levels.L2 == nil || levels.L3 == nil {
		t.Fatalf("agent.levels = %+v, want all three levels", levels)
	}
	if levels.L1.Model != "claude-haiku-4-5" || levels.L1.Effort != "low" || levels.L1.Focus != "the migration and its rollback" {
		t.Errorf("agent.levels.l1 = %+v, want the project's model and effort beside the repository's focus", levels.L1)
	}
	if levels.L2.Model != "" || levels.L2.Focus != "watch auth" {
		t.Errorf("agent.levels.l2 = %+v, want the repository's own focus and no model: a repository's level model is the project's", levels.L2)
	}
	if !levels.L3.Off || levels.L3.Model != "" {
		t.Errorf("agent.levels.l3 = %+v, want the project's none", levels.L3)
	}
	if n := c.Agent.AdversarialRounds; n != 4 {
		t.Errorf("agent.adversarial_rounds = %d, want the project's 4", n)
	}
	for path, want := range map[string]string{
		"agent.levels.l1.model":    SourceProject,
		"agent.levels.l1.effort":   SourceProject,
		"agent.levels.l1.focus":    SourceRepo,
		"agent.levels.l2.focus":    SourceRepo,
		"agent.levels.l3.none":     SourceProject,
		"agent.adversarial_rounds": SourceProject,
	} {
		if got := res.SourceOf(path); got != want {
			t.Errorf("SourceOf(%s) = %q, want %q", path, got, want)
		}
	}

	// The layer's copy of the block is held to the same rules as the
	// repository's: the same config.ReviewLevels.Validate, refused at the
	// layer's own path so the launcher is told which key of which file.
	_, ps = ParseProjectRepos([]byte(head+`defaults:
  agent:
    levels:
      l2: { focus: "two\nlines" }
    adversarial_rounds: 11
`), testAnchor)
	if !hasProblem(ps, "defaults.agent.levels.l2", "holds a character it may not carry", 0) {
		t.Errorf("defaults.agent.levels.l2 with a bad focus: %s", problemsText(ps))
	}
	if !hasProblem(ps, "defaults.agent.adversarial_rounds", "must be between 1 and 10", 0) {
		t.Errorf("defaults.agent.adversarial_rounds: 11: %s", problemsText(ps))
	}
}

// TestLayerLevelsNoneReplacesTheLevel: `none` is the one key of a review level
// that is not merged key by key, in either direction. A level that is off has
// no other keys — LevelSetting.validate refuses `none: true` beside one in a
// single file — so a layer writing none: true is saying the level does not
// run, and the model, effort and focus the layer below gives it are refused
// beside it rather than merged into it: the level replaces the inherited one
// whole. Read the other way, a layer that writes any other key is turning the
// level back on, so an inherited `none: true` is cleared. A repository can
// therefore turn on a level the project turned off, which is what
// docs/multi-model.md §4 tells it it can do, and turn off one the project
// leaves alone — never one the project turns on: a level on beats off (B4,
// spec §5.2), so that off is dropped and recorded (TestTightenOnly).
func TestLayerLevelsNoneReplacesTheLevel(t *testing.T) {
	const head = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	const workflows = "workflows:\n  default:\n    commands: { build: make, test: make test }\n"
	for _, tc := range []struct {
		name       string
		level      string
		layerLevel string
		repoLevel  string
		off        bool
		model      string
		effort     string
		repoSource string
		goneSource string
	}{
		{
			name:       "the repository turns off a level the project leaves alone",
			level:      "l1",
			layerLevel: "      l2: { effort: low }\n",
			repoLevel:  "    l1: { none: true }\n",
			off:        true,
			repoSource: "agent.levels.l1.none",
		},
		{
			name:       "the repository turns the project's none back on",
			level:      "l3",
			layerLevel: "      l3: { none: true }\n",
			repoLevel:  "    l3: { focus: x }\n",
			repoSource: "agent.levels.l3.focus",
			goneSource: "agent.levels.l3.none",
		},
		{
			// The literal model name `none` is the same switch written the
			// other way, so the level the layer below set is replaced exactly
			// as none: true replaces it: the project's own is gone, and the
			// repository's key is read as turning the level back on. The
			// literal is the spelling a layer still carries — a repository's
			// agent.levels.lN.model is the project's from release A on (D3291,
			// R2), so the switch it spells itself is none: true, which the
			// first case holds.
			name:       "the repository turns the project's model-name none back on",
			level:      "l3",
			layerLevel: "      l3: { model: none }\n",
			repoLevel:  "    l3: { focus: x }\n",
			repoSource: "agent.levels.l3.focus",
			goneSource: "agent.levels.l3.none",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layer := mustLayer(t, head+"defaults:\n  git: { provider: github }\n  agent:\n    levels:\n"+tc.layerLevel)
			repo := minimalRepo + "agent:\n  levels:\n" + tc.repoLevel + workflows
			c, res, ps := Resolve([]byte(repo), layer)
			if len(ps) > 0 {
				t.Fatalf("resolve problems: %s", problemsText(ps))
			}
			set := map[string]*LevelSetting{"l1": c.Agent.Levels.L1, "l2": c.Agent.Levels.L2, "l3": c.Agent.Levels.L3}
			got := set[tc.level]
			if got == nil {
				t.Fatalf("agent.levels.%s is nil: %+v", tc.level, c.Agent.Levels)
			}
			if got.Off != tc.off || got.Model != tc.model || got.Effort != tc.effort {
				t.Errorf("agent.levels.%s = %+v, want none=%v model=%q effort=%q", tc.level, got, tc.off, tc.model, tc.effort)
			}
			if src := res.SourceOf(tc.repoSource); src != SourceRepo {
				t.Errorf("SourceOf(%s) = %q, want %q", tc.repoSource, src, SourceRepo)
			}
			if tc.goneSource != "" {
				if src := res.SourceOf(tc.goneSource); src != SourceDefault {
					t.Errorf("SourceOf(%s) = %q, want %q: no layer set it, the key did not survive the merge", tc.goneSource, src, SourceDefault)
				}
			}
		})
	}
}

// layerJobsHead is the layer every jobs: case below is written relative to: a
// project whose owner writes nothing about either schedule.
const layerJobsHead = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"

// TestCatalogCheckUnpausedByDefault: the catalog check schedule runs unless the
// layer stops it (D3444). The nightly rebuild is what catches a stale image up
// after a release without an update waiting for it, and the pause that kept it
// from ever running left every catalog stale — the one direction that must not
// be left to a default.
func TestCatalogCheckUnpausedByDefault(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"no jobs: block", layerJobsHead},
		{"no jobs: key", layerJobsHead + "jobs: {}\n"},
		{"a job with no paused:", layerJobsHead + "jobs:\n  catalog_check: {}\n"},
		{"a job written as null", layerJobsHead + "jobs:\n  catalog_check:\n"},
		{"paused: false written out", layerJobsHead + "jobs:\n  catalog_check: { paused: false }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if l := mustLayer(t, tc.text); l.CatalogCheckPaused() {
				t.Errorf("catalog check paused = true, want false: the nightly rebuild runs unless the layer stops it")
			}
		})
	}
	// A caller holding no layer is the same answer as one holding a layer that
	// wrote nothing: the default belongs to the read, not to the file, so a
	// resolve with no project layer runs the schedule too.
	var none *ProjectRepos
	if none.CatalogCheckPaused() || (&ProjectRepos{}).CatalogCheckPaused() {
		t.Error("a layer that wrote nothing pauses the catalog check: it runs by default (D3444)")
	}
}

// TestReportsStillPaused: the reports job keeps its own default, which is the
// opposite of the catalog check's (D3444): a project that upgraded without
// writing anything has nobody reading its reports, and starting a job that
// writes them is not a schedule's decision to make.
func TestReportsStillPaused(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"no jobs: block", layerJobsHead},
		{"no jobs: key", layerJobsHead + "jobs: {}\n"},
		{"a job with no paused:", layerJobsHead + "jobs:\n  reports: {}\n"},
		{"a job written as null", layerJobsHead + "jobs:\n  reports:\n"},
		{"paused: true written out", layerJobsHead + "jobs:\n  reports: { paused: true }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if l := mustLayer(t, tc.text); !l.ReportsPaused() {
				t.Errorf("reports paused = false, want true: the reports job keeps the default the catalog check left behind")
			}
		})
	}
	var none *ProjectRepos
	if !none.ReportsPaused() || !(&ProjectRepos{}).ReportsPaused() {
		t.Error("a layer that wrote nothing runs the reports job: the value nobody wrote must be the safe one")
	}
}

// TestExplicitPauseHolds: what the layer writes wins over either default, in
// both directions. paused: true is the one thing the catalog check's default
// must not swallow, and paused: false is the one thing the reports job's must
// not.
func TestExplicitPauseHolds(t *testing.T) {
	stopped := mustLayer(t, layerJobsHead+"jobs:\n  reports: { paused: true }\n  catalog_check: { paused: true }\n")
	if !stopped.ReportsPaused() || !stopped.CatalogCheckPaused() {
		t.Errorf("reports paused = %v, catalog check paused = %v, want both true", stopped.ReportsPaused(), stopped.CatalogCheckPaused())
	}
	started := mustLayer(t, layerJobsHead+"jobs:\n  reports: { paused: false }\n  catalog_check: { paused: false }\n")
	if started.ReportsPaused() || started.CatalogCheckPaused() {
		t.Errorf("reports paused = %v, catalog check paused = %v, want both false", started.ReportsPaused(), started.CatalogCheckPaused())
	}
}

// TestProjectLayerRefusesAJobsKeyItDoesNotKnow: the block is the layer's own
// and decoded strictly, like every other one, so a jobs: key a later release
// defines is refused today rather than read as the absence of a schedule. The
// defaults: case is the placement rule: the block is top-level, where a
// repository's file can never replace the operator's value.
func TestProjectLayerRefusesAJobsKeyItDoesNotKnow(t *testing.T) {
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	for _, tc := range []struct{ name, text, want string }{
		{"an unknown job", head + "jobs:\n  digests: { paused: false }\n", "field digests not found"},
		{"an unknown job key", head + "jobs:\n  reports: { pause: false }\n", "field pause not found"},
		{"the block under defaults", head + "defaults:\n  jobs:\n    reports: { paused: false }\n", "defaults.jobs: is not a fugaro.yaml key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ps := ParseProjectRepos([]byte(tc.text), testAnchor)
			var msgs []string
			for _, p := range ps {
				msgs = append(msgs, p.String())
			}
			if got := strings.Join(msgs, "; "); !strings.Contains(got, tc.want) {
				t.Fatalf("problems %q, want one containing %q", got, tc.want)
			}
		})
	}
}

// TestProjectLayerJobsIsTopLevel: the block is a top-level key of the layer
// file, like governance: and claude_models, and not a member of defaults:. The
// defaults overlay is replace-not-tighten, so a block under it would be a value
// a repository's own file could replace with a looser one — and the one value
// here that must never come from a repository's file is paused: false. A layer
// that writes the key under defaults: is refused as an unknown key there, which
// is what makes the placement a rule and not a convention, and SetsJobs reads
// the tree at the root, so it is what the skew gates judge.
func TestProjectLayerJobsIsTopLevel(t *testing.T) {
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	l := mustLayer(t, head+"jobs:\n  catalog_check:\n    paused: false\n  reports: null\n")
	if l.Jobs == nil || l.Jobs.CatalogCheck == nil || l.Jobs.CatalogCheck.Paused == nil || *l.Jobs.CatalogCheck.Paused {
		t.Fatalf("layer jobs = %+v", l.Jobs)
	}
	if !l.SetsJobs() {
		t.Error("SetsJobs = false for a layer whose text writes jobs:")
	}
	if _, ps := ParseProjectRepos([]byte(head+"defaults:\n  jobs:\n    catalog_check: { paused: false }\n"), testAnchor); len(ps) == 0 {
		t.Error("defaults.jobs was accepted: the block is a top-level key of the layer file")
	}
	// The key decides, whatever it holds: `jobs:` with nothing under it and an
	// empty block are lines an older runner's KnownFields decoder refuses
	// exactly like a populated one, so SetsJobs has to say so for both — a gate
	// reading Jobs alone would let them through.
	for _, text := range []string{"jobs:\n", "jobs: {}\n"} {
		if l := mustLayer(t, head+text); !l.SetsJobs() {
			t.Errorf("SetsJobs = false for %q, and that key is what an older runner refuses", strings.TrimSpace(text))
		}
	}
	if l := mustLayer(t, head+"jobs: { catalog_check: { paused: false } }\n"); l.SetsJobs() != true {
		t.Error("SetsJobs = false for a layer that writes jobs:")
	}
	if (*ProjectRepos)(nil).SetsJobs() {
		t.Error("SetsJobs = true for no layer at all")
	}
}

// TestProjectLayerRigorMembersAreReadFromTheText: the two keys LD4 adds to the
// layer's rigor block — an area rule's members: and the per-repository repos:
// map — are what a runner older than rigorMembersSince (internal/cli) refuses
// as fields it does not know, so SetsRigorMembers has to answer for the text
// and not for the parsed block. The parsed half cannot: Area.UnmarshalYAML
// folds members into the rule, so a rule holding none parses exactly like one
// the key was never written on, and an empty `repos: {}` parses like no map at
// all. The released shape of a project area — a match: rule — is silence here,
// because every release reads it.
func TestProjectLayerRigorMembersAreReadFromTheText(t *testing.T) {
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\ndefaults:\n"
	for _, c := range []struct {
		name string
		text string
		want bool
	}{
		{"an area with members", "  rigor:\n    areas:\n      - name: ui\n        members:\n          - {repo: acme/app, paths: [\"ui/**\"]}\n        level: pro\n", true},
		{"a member with no paths", "  rigor:\n    areas:\n      - {name: ui, members: [{repo: acme/app}], level: pro}\n", true},
		{"the per-repo map", "  rigor:\n    repos: { acme/app: pro }\n", true},
		// The map's empty spelling counts, where an area's empty members list
		// cannot reach a gate: an area that names no member is refused at load
		// ("must say what the area is made of"), so every layer a gate sees
		// either writes members with a repository in it or none at all.
		{"an empty per-repo map", "  rigor: { repos: {} }\n", true},
		{"the released shape, a match", "  rigor:\n    areas:\n      - {name: docs, match: \"docs/**\", level: pro}\n", false},
		{"a default alone", "  rigor: { default: critical }\n", false},
		{"no rigor block", "  git: { provider: github }\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := mustLayer(t, head+c.text)
			if got := l.SetsRigorMembers(); got != c.want {
				t.Errorf("SetsRigorMembers = %v, want %v for\n%s", got, c.want, c.text)
			}
		})
	}
	if (*ProjectRepos)(nil).SetsRigorMembers() {
		t.Error("SetsRigorMembers = true for no layer at all")
	}
}

// TestProjectLayerSecurityDecodesStrictly: the project layer's security: block
// (docs/security-classification, D1501, D1502) is a top-level key of the layer
// file, and it is the same shape a repository's own block carries — rows of
// {name, match, category}, validated by sensitivity.Pattern.Validate — plus
// always_level_3, which the layer's alone carries (D1517): the switch that puts
// every run of the project at level 3, and where D1503's refused `**` pattern
// points instead.
//
// The rows are the reason the block is decoded strictly rather than read out of
// a tree: a pattern the matcher cannot read, a category outside the seven-value
// vocabulary or a name the engine's own floor already spends is a rule that
// would silently never fire, and it is refused here, at the row's own index,
// rather than at the run that trusted it (F21).
func TestProjectLayerSecurityDecodesStrictly(t *testing.T) {
	const block = `security:
  patterns:
    - { name: payments, match: "internal/payments/**", category: credentials }
    - { name: deploy, match: "deploy/terraform/**", category: targets }
  always_level_3: true
`
	l := mustLayer(t, layerHead+block)
	if l.Security == nil {
		t.Fatal("security: decoded to no block")
	}
	rows := l.Security.Patterns
	if len(rows) != 2 || rows[0].Name != "payments" || rows[0].Match != "internal/payments/**" ||
		rows[0].Category != sensitivity.Credentials || rows[1].Name != "deploy" || rows[1].Category != sensitivity.Targets {
		t.Fatalf("security patterns = %+v", rows)
	}
	if !l.Security.AlwaysLevel3 {
		t.Error("always_level_3 = false for a layer whose text writes it true")
	}

	for _, tc := range []struct{ name, block string }{
		{"no block", ""},
		{"a null block", "security:\n"},
	} {
		if l := mustLayer(t, layerHead+tc.block); l.Security != nil {
			t.Errorf("%s: security = %+v, want no block", tc.name, l.Security)
		}
	}
	// An empty block is a layer that adds nothing and a switch that is off,
	// which is what a project that means "the floor and my repositories' rows
	// alone" writes.
	if l := mustLayer(t, layerHead+"security: {}\n"); l.Security == nil || l.Security.AlwaysLevel3 || len(l.Security.Patterns) != 0 {
		t.Errorf("security: {} = %+v, want an empty block", l.Security)
	}
	if l := mustLayer(t, layerHead+"security:\n  always_level_3: false\n"); l.Security == nil || l.Security.AlwaysLevel3 {
		t.Errorf("always_level_3: false = %+v, want the switch off", l.Security)
	}
	if l := mustLayer(t, layerHead+block+"defaults:\n  agent:\n    review_rounds: 2\n"); len(l.Security.Patterns) != 2 {
		t.Errorf("the block beside defaults: = %+v", l.Security)
	}

	floor := sensitivity.Floor()[0].Name
	for _, tc := range []struct{ name, block, want string }{
		{"an unknown key of the block", "security:\n  severity: high\n", "field severity not found"},
		{"an unknown key of a row", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/**\", category: targets, mode: pro }\n", "field mode not found"},
		{"a category outside the vocabulary", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/**\", category: deployment }\n", "category must be one of " + sensitivity.CategoryList()},
		{"a pattern that matches everything", "security:\n  patterns:\n    - { name: all, match: \"**\", category: targets }\n", "must name a tree, not the whole repository"},
		{"a name Fugaro's own floor already carries", "security:\n  patterns:\n    - { name: " + floor + ", match: \"deploy/**\", category: targets }\n", "repeats the name " + strconv.Quote(floor) + " of Fugaro's own floor"},
		{"a name repeated in one list", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/**\", category: targets }\n    - { name: deploy, match: \"deploy/terraform/**\", category: targets }\n", "repeats the name \"deploy\""},
		{"a glob doublestar cannot read", "security:\n  patterns:\n    - { name: deploy, match: \"deploy/[\", category: targets }\n", "is not a valid glob pattern"},
		{"the block under defaults", "defaults:\n  security:\n    patterns:\n      - { name: deploy, match: \"deploy/**\", category: targets }\n", "field security not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := layerProblems(t, layerHead+tc.block); !strings.Contains(got, tc.want) {
				t.Errorf("problems %q, want one containing %q", got, tc.want)
			}
		})
	}
}

// TestProjectLayerSecurityIsInTheTopKeyAllowList: `security` is a top-level key
// of the layer file (D1501), so it has to be named in layerTopKeys, or the
// decoder refuses the block as an unknown key — and every repository of the
// project loses it in silence, because the refusal happens where the layer is
// read, not where a repository's fugaro.yaml is. The list is also what the
// refusal message prints, so a key missing from it is missing from the one
// message an operator uses to find the spelling they wanted.
//
// Mutation (run, restored): drop "security" from layerTopKeys and the first
// sample fails, the refusal naming the list without it.
func TestProjectLayerSecurityIsInTheTopKeyAllowList(t *testing.T) {
	if _, ps := ParseProjectRepos([]byte(layerHead+"security:\n  always_level_3: true\n"), testAnchor); len(ps) != 0 {
		t.Errorf("a security: block at the top level was refused: %v", ps)
	}
	if !slices.Contains(layerTopKeys, "security") {
		t.Error("layerTopKeys does not carry security")
	}
	got := layerProblems(t, layerHead+"securityy: {}\n")
	if want := "is not a project layer key (" + strings.Join(layerTopKeys, ", ") + ")"; !strings.Contains(got, want) {
		t.Errorf("problems %q, want one containing %q", got, want)
	}
	if !strings.Contains(got, "jobs, security") {
		t.Errorf("problems %q, want the list to end with jobs, security", got)
	}
	// The key decides, whatever it holds: `security:` with nothing under it and
	// an empty block are lines an older runner's KnownFields decoder refuses
	// exactly like a populated one, so the skew gates read SetsSecurity and not
	// Security — which cannot tell an empty block from none.
	for _, text := range []string{"security:\n", "security: {}\n"} {
		if l := mustLayer(t, layerHead+text); !l.SetsSecurity() {
			t.Errorf("SetsSecurity = false for %q, and that key is what an older runner refuses", strings.TrimSpace(text))
		}
	}
	if l := mustLayer(t, layerHead+"security:\n  patterns:\n    - { name: payments, match: \"internal/payments/**\", category: credentials }\n"); !l.SetsSecurity() {
		t.Error("SetsSecurity = false for a layer that writes security: with rows")
	}
	if (*ProjectRepos)(nil).SetsSecurity() {
		t.Error("SetsSecurity = true for no layer at all")
	}
}

// TestTheProjectLayerFileRefusesAReportsCommitKey: `reports_commit` is the
// project's designated repository for committed reports (D2750, D2751;
// periodic-reviews R14), and the layer file is the launcher's to write — so a
// designation there would let whoever can write that file aim every report of
// the project at a repository of their own choosing, which is the widening
// D2751 refuses. The member is deliberately absent from layerTopKeys, and this
// is the pin that keeps it absent: the refusal names the key and the list of
// keys that are allowed, which is the one message an operator uses to find the
// spelling they wanted.
//
// The member's own carrier is the owner's local project config
// (internal/localcfg, the binaries block's carrier of version 8), which the
// launcher cannot write; a layer that states it is not silently ignored, it is
// refused where the layer is read.
func TestTheProjectLayerFileRefusesAReportsCommitKey(t *testing.T) {
	if slices.Contains(layerTopKeys, "reports_commit") {
		t.Fatal("layerTopKeys carries reports_commit, so a launcher-written layer file could designate where every report of the project lands")
	}
	for _, block := range []string{
		"reports_commit: { repo: acme/reports }\n",
		"reports_commit:\n",
		"reports_commit: {}\n",
	} {
		got := layerProblems(t, layerHead+block)
		for _, want := range []string{"reports_commit", "is not a project layer key (" + strings.Join(layerTopKeys, ", ") + ")"} {
			if !strings.Contains(got, want) {
				t.Errorf("problems %q for %q, want one containing %q", got, strings.TrimSpace(block), want)
			}
		}
	}
	// The block is refused by its key and not by its contents: the same block
	// under a key the layer does allow is a different refusal, so a rule that
	// refused the text would fail here.
	if got := layerProblems(t, layerHead+"defaults:\n  reports_commit: { repo: acme/reports }\n"); !strings.Contains(got, "is not a fugaro.yaml key the project layer knows") {
		t.Errorf("problems %q, want the nested key refused by the decoder that reads defaults", got)
	}
}

// TestProjectLayerSecuritySchemaAgreesWithTheLayerParser: two surfaces read
// the layer file, the strict decoder a run uses and project-repos.schema.json
// a repository's CI may check against, and a block one refuses while the other
// accepts is a red check nobody can reproduce (the reason
// TestABSchemasMatchDecoder exists for ab:). The schema carries the same
// $defs.securityPattern, securityFloorName and securityCategory copies
// fugaro.schema.json does: the layer's rows are judged by the rules the
// repository's block's are (D1502, D1506).
//
// Asymmetries are pinned rather than left unsampled, both of them rules a
// schema of one row cannot state: it cannot refuse a glob doublestar itself
// cannot read — a bracket class it closes wrong, an alternation — because it
// has no glob matcher, and sensitivity.Pattern.Validate is what says no; and it
// cannot refuse a name repeated inside one list, which config.validateSecurity
// makes because it is the rule that reads the list where the schema reads one
// row of it. TestSecurityKeySchemaAgreesWithTheDecoder records the first
// asymmetry for the repository's block, and $defs.securityPattern's description
// names both.
func TestProjectLayerSecuritySchemaAgreesWithTheLayerParser(t *testing.T) {
	sch := compileABSchema(t, "project-repos.schema.json")
	floor := sensitivity.Floor()[0].Name
	const rows = "security:\n  patterns:\n"
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"no block", "", true},
		{"a null block", "security:\n", true},
		{"an empty block", "security: {}\n", true},
		{"an empty list", "security:\n  patterns: []\n", true},
		{"the switch alone", "security:\n  always_level_3: true\n", true},
		{"the switch off", "security:\n  always_level_3: false\n", true},
		{"a null list", "security:\n  patterns:\n", true},
		{"two rows", rows + "    - { name: payments, match: \"internal/payments/**\", category: credentials }\n    - { name: deploy, match: \"deploy/**\", category: targets }\n", true},
		// The seven categories, and every value a name or a glob may take
		// that the two sides accept for the same reason.
		{"all seven categories", rows + "    - { name: a, match: \"a/**\", category: credentials }\n    - { name: b, match: \"b/**\", category: guards }\n    - { name: c, match: \"c/**\", category: targets }\n    - { name: d, match: \"d/**\", category: infrastructure }\n    - { name: e, match: \"e/**\", category: prompts }\n    - { name: f, match: \"f/**\", category: CI }\n    - { name: g, match: \"g/**\", category: artifacts }\n", true},
		{"a tree that does not exist", rows + "    - { name: search, match: \"internal/search/**\", category: guards }\n", true},
		{"a name of 40 characters", rows + "    - { name: " + strings.Repeat("a", 40) + ", match: \"deploy/**\", category: targets }\n", true},
		{"a name with a space and a dot", rows + "    - { name: 'deploy terraform.v2', match: \"deploy/**\", category: targets }\n", true},
		{"a match of 200 characters", rows + "    - { name: deep, match: \"" + strings.Repeat("d", 198) + "**\", category: targets }\n", true},
		{"an unknown key of the block", "security: { severity: high }\n", false},
		{"an unknown key of a row", rows + "    - { name: deploy, match: \"deploy/**\", category: targets, mode: pro }\n", false},
		{"a category outside the vocabulary", rows + "    - { name: deploy, match: \"deploy/**\", category: deployment }\n", false},
		{"a category in the wrong case", rows + "    - { name: deploy, match: \"deploy/**\", category: Credentials }\n", false},
		{"a row with no category", rows + "    - { name: deploy, match: \"deploy/**\" }\n", false},
		{"a row with no name", rows + "    - { match: \"deploy/**\", category: targets }\n", false},
		{"a row with no match", rows + "    - { name: deploy, category: targets }\n", false},
		{"an empty name", rows + "    - { name: \"\", match: \"deploy/**\", category: targets }\n", false},
		{"a name with a slash", rows + "    - { name: a/b, match: \"deploy/**\", category: targets }\n", false},
		{"a name of 41 characters", rows + "    - { name: " + strings.Repeat("a", 41) + ", match: \"deploy/**\", category: targets }\n", false},
		{"a name the engine's floor carries", rows + "    - { name: " + floor + ", match: \"deploy/**\", category: targets }\n", false},
		{"an empty match", rows + "    - { name: deploy, match: \"\", category: targets }\n", false},
		{"a match of *", rows + "    - { name: all, match: \"*\", category: targets }\n", false},
		{"a match of **", rows + "    - { name: all, match: \"**\", category: targets }\n", false},
		{"an absolute match", rows + "    - { name: etc, match: \"/etc/**\", category: targets }\n", false},
		{"a match with a .. component", rows + "    - { name: out, match: \"../secrets/**\", category: targets }\n", false},
		{"a match of 201 characters", rows + "    - { name: deep, match: \"" + strings.Repeat("d", 199) + "**\", category: targets }\n", false},
		{"a switch that is not a bool", "security:\n  always_level_3: yes-please\n", false},
		{"the block under defaults", "defaults:\n  security:\n    always_level_3: true\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := layerHead + tc.body
			_, ps := ParseProjectRepos([]byte(text), testAnchor)
			if got := len(ps) == 0; got != tc.ok {
				t.Fatalf("the decoder accepted = %v, want %v (problems: %v)", got, tc.ok, ps)
			}
			if got := abSchemaAccepts(t, sch, text); got != tc.ok {
				t.Errorf("project-repos.schema.json accepted = %v, want %v: the schema and the decoder disagree", got, tc.ok)
			}
		})
	}

	// The schema is the looser side for a glob doublestar cannot read: it
	// states the shape of a pattern, and the reading is Pattern.Validate's.
	for _, tc := range []struct{ name, body, why string }{
		{"an unreadable bracket class", rows + "    - { name: deploy, match: \"deploy/[\", category: targets }\n", "doublestar refuses a bracket class it cannot close"},
		{"an alternation", rows + "    - { name: deploy, match: \"deploy/{a,b}/**\", category: targets }\n", "Pattern.Validate refuses an alternation for its matching cost"},
		{"a name repeated in the list", rows + "    - { name: deploy, match: \"deploy/**\", category: targets }\n    - { name: deploy, match: \"infra/**\", category: targets }\n", "validateSecurity refuses a name repeated inside one list, which no schema of a single row can see"},
	} {
		t.Run("schema looser/"+tc.name, func(t *testing.T) {
			if _, ps := ParseProjectRepos([]byte(layerHead+tc.body), testAnchor); len(ps) == 0 {
				t.Errorf("the decoder accepted it, want a refusal: %s", tc.why)
			}
			if !abSchemaAccepts(t, sch, layerHead+tc.body) {
				t.Errorf("project-repos.schema.json refused it, and the schema is the looser side here: %s", tc.why)
			}
		})
	}
}

// TestTemplateSecretsMergeIntoTheWorkflow (B0): a project-layer template may
// declare workflow secrets — workflows.*.secrets' scope is InTemplate|InRepo —
// and resolveWorkflows carries them into the workflow under the overlay's
// replace-whole rule, so a repository's own list never appends to the
// template's.
func TestTemplateSecretsMergeIntoTheWorkflow(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands: { build: make, test: make test }\n    secrets:\n      - { name: nexus-username, env: NEXUS_USERNAME }\n")
	c, res, ps := Resolve([]byte(minimalRepo+"git: { provider: github }\ntemplate: p\n"), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	w := c.Workflows[ImplicitWorkflow]
	if len(w.Secrets) != 1 || w.Secrets[0].Name != "nexus-username" || w.Secrets[0].Env != "NEXUS_USERNAME" {
		t.Fatalf("the template's secrets did not reach the workflow: %+v", w.Secrets)
	}
	if got := res.SourceOf("workflows.default.secrets"); got != SourceTemplate("p") {
		t.Errorf("SourceOf(workflows.default.secrets) = %q, want the template", got)
	}

	repo := minimalRepo + "git: { provider: github }\nworkflows:\n  web:\n    template: p\n    secrets: [{ name: repo-token, env: REPO_TOKEN }]\n"
	c, _, ps = Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if got := c.Workflows["web"].Secrets; len(got) != 1 || got[0].Name != "repo-token" {
		t.Fatalf("a repository's own list must replace the template's whole, got %+v", got)
	}
}

// TestTemplateSecretsRefuseAReservedName: a template's secrets go through the
// same name checks the repository file's do, so a name the platform mounts,
// a Claude or Codex OAuth credential, a typed credential's derived name or
// the credentials bundle is refused wherever it is declared.
func TestTemplateSecretsRefuseAReservedName(t *testing.T) {
	for _, tc := range []struct{ name, entry, want string }{
		{"a platform secret", "{ name: bitbucket-token, env: TOKEN_HERE }", "bitbucket-token is reserved for the platform's own secrets"},
		{"a Claude account token", "{ name: claude-oauth-token-work, env: WORK_TOKEN }", "reserved for named Claude accounts"},
		{"a Codex token", "{ name: codex-oauth-token, env: CODEX_TOKEN }", "reserved for the Codex harness's OAuth credential"},
		{"a typed credential", "{ name: credential-openrouter-main-key, env: KEY_HERE }", "reserved for a typed credential's own secret"},
		{"the credentials bundle", "{ name: creds-bundle, env: BUNDLE_HERE }", "the credentials service's own bundle container"},
		{"a name that is not one", "{ name: Nexus_User, env: NEXUS_USER }", "must be lower-case letters, digits and dashes"},
	} {
		got := layerProblems(t, layerHead+"templates:\n  p:\n    secrets: ["+tc.entry+"]\n")
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "templates.p.secrets[0].name") {
			t.Errorf("%s: problems %q, want a refusal at templates.p.secrets[0].name containing %q", tc.name, got, tc.want)
		}
	}
}

// TestTemplateSecretsRefuseAReservedVariable: the variable checks too — a
// variable the run reserves by name or prefix, one not upper-case, a file
// secret with no variable, and a variable declared twice are each refused at
// the template's own path.
func TestTemplateSecretsRefuseAReservedVariable(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"a reserved name", "{ name: db, env: PATH }", "PATH is reserved"},
		{"a reserved prefix", "{ name: db, env: LD_PRELOAD }", "LD_PRELOAD uses a reserved prefix"},
		{"a lower-case variable", "{ name: db, env: db_url }", "must be an upper-case environment variable name"},
		{"a file secret with no variable", "{ name: db, file: true }", "a file secret's variable must be named"},
		{"a variable declared twice", "{ name: db, env: DB_URL }, { name: db2, env: DB_URL }", "DB_URL is declared twice"},
	} {
		got := layerProblems(t, layerHead+"templates:\n  p:\n    secrets: ["+tc.body+"]\n")
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "templates.p.secrets[") {
			t.Errorf("%s: problems %q, want a refusal under templates.p.secrets containing %q", tc.name, got, tc.want)
		}
	}
}

// uncutEngines is a defaults.engines block the splice cannot cut (a flow
// value over two lines), so the cut falls back to the render.
const uncutEngines = "  engines: {fast: {description: \"cheap\n      pair\"}}\n"

// TestCutLayerDefaultsKeysReturnsUnvettedBytes: the cut renders only what
// layerShape vetted. With model_grades present its input is a re-render, so
// it checks the shape itself and hands back bytes that fail it untouched.
func TestCutLayerDefaultsKeysReturnsUnvettedBytes(t *testing.T) {
	for name, text := range map[string]string{
		"an anchor":   "a: &x 1\ndefaults:\n  engines: {}\n  rigor: {default: pro}\n",
		"a merge key": "defaults:\n" + uncutEngines + "  <<: {rigor: {default: pro}}\n",
	} {
		out, err := cutLayerDefaultsKeys([]byte(text), "engines")
		if string(out) != text || err == nil {
			t.Errorf("%s: the cut returned %q (%v), want the bytes as they came and an error", name, out, err)
		}
	}
}

func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestLayerShapeCapsDepth: a render indents every level, so a value nested
// thousands deep in a file under the size cap renders to hundreds of
// megabytes (measured: about 2.4 GiB allocated at 9900 levels, #6836). The
// shape check refuses the depth before any render, and the deepest file it
// accepts renders within a bound.
func TestLayerShapeCapsDepth(t *testing.T) {
	nested := func(levels int) string {
		return strings.Repeat("{a: ", levels) + "x" + strings.Repeat("}", levels)
	}
	deep := enginesHead + "defaults:\n" + uncutEngines + "preflight: " + nested(9900) + "\n"
	if len(deep) > ReposMaxBytes {
		t.Fatalf("the deep file is %d bytes, over the cap", len(deep))
	}
	var ps []Problem
	got := allocated(func() { _, ps = ParseProjectRepos([]byte(deep), testAnchor) })
	t.Logf("a file nested 9900 deep: %d MiB allocated", got>>20)
	if len(ps) != 1 || !strings.Contains(ps[0].Message, "nests deeper than") || ps[0].Line != 7 {
		t.Errorf("problems = %v, want the one depth refusal at line 7", ps)
	}
	if got > 32<<20 {
		t.Errorf("refusing the deep file allocated %d MiB, want under 32", got>>20)
	}

	item := "preflight: " + nested(layerMaxDepth-1) + "\n"
	var at, over yaml.Node
	if err := yaml.Unmarshal([]byte(item), &at); err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte("preflight: "+nested(layerMaxDepth)+"\n"), &over); err != nil {
		t.Fatal(err)
	}
	if p := layerShape(at.Content[0]); p != nil {
		t.Errorf("%d levels are refused: %v", layerMaxDepth, p)
	}
	if p := layerShape(over.Content[0]); p == nil {
		t.Errorf("%d levels are accepted", layerMaxDepth+1)
	}
	widest := "defaults:\n" + uncutEngines
	for i := 0; len(widest)+len(item)+8 < ReposMaxBytes; i++ {
		widest += "k" + strconv.Itoa(i) + ": " + nested(layerMaxDepth-1) + "\n"
	}
	var rendered bool
	got = allocated(func() {
		var out []byte
		var err error
		if out, rendered, err = CutLayerKeys([]byte(widest), []string{"defaults", "engines"}); err != nil {
			t.Errorf("the cut refused the widest file: %v", err)
		}
		t.Logf("the widest file at the depth cap renders to %d KiB", len(out)>>10)
	})
	t.Logf("its render: %d MiB allocated", got>>20)
	if !rendered || got > 256<<20 {
		t.Errorf("rendered = %v, %d MiB allocated; want the render, under 256 MiB", rendered, got>>20)
	}
}

// TestLayerStrictErrorNamesTheFilesLine: the strict decode reads the bytes
// without the retired blocks, whose lines are not the file's. A person fixes
// the file, so a problem elsewhere carries the file's line.
func TestLayerStrictErrorNamesTheFilesLine(t *testing.T) {
	const bad = "default_template: p\ntemplates:\n  p:\n    timeouts: {total: [1]}\n"
	for name, body := range map[string]string{
		"spliced":  "  engines:\n    fast:\n      crafts: {coder: {model: vendor/model-a}}\n  engine:\n    default: fast\n",
		"rendered": "  # a comment the render moves\n" + uncutEngines + "  rigor: {default: pro}\n",
		"grades":   "  model_grades:\n    strong: {model: proj-5, access: pool-a}\n\n\n  rigor: {default: pro}\n",
	} {
		text := enginesHead + "defaults:\n" + body + bad
		_, ps := ParseProjectRepos([]byte(text), testAnchor)
		want := strings.Count(text, "\n")
		if len(ps) != 1 || ps[0].Line != want || strings.Contains(ps[0].Message, "not found") {
			t.Errorf("%s: problems = %v, want one at line %d, the file's", name, ps, want)
		}
	}
}

// TestSplicedReadsAsRefusesAShapeTheLayerRefuses: a splice's residue can read
// equal to the wanted document and still carry an anchor, which the bytes the
// file is replaced with must not hold.
func TestSplicedReadsAsRefusesAShapeTheLayerRefuses(t *testing.T) {
	var want yaml.Node
	if err := yaml.Unmarshal([]byte("a: 1\nb: 1\n"), &want); err != nil {
		t.Fatal(err)
	}
	if !splicedReadsAs([]byte("a: 1\nb: 1\n"), &want) {
		t.Fatal("the document does not read as itself")
	}
	for _, residue := range []string{"a: &x 1\nb: 1\n", "a: &x 1\nb: *x\n", "a: !!int 1\nb: 1\n"} {
		if splicedReadsAs([]byte(residue), &want) {
			t.Errorf("%q passes, though the layer refuses its shape", residue)
		}
	}
}

// TestCutLayerKeysRenderKeepsComments: the fallback render is still the
// operator's file, comments included.
func TestCutLayerKeysRenderKeepsComments(t *testing.T) {
	text := "# the project's repos file\nversion: 1 # pinned\ndefaults:\n" + uncutEngines +
		"  # how strict\n  rigor: {default: pro}\n# the templates\ntemplates:\n  p:\n    description: d # shown in lists\n"
	out, rendered, err := CutLayerKeys([]byte(text), []string{"defaults", "engines"})
	if err != nil || !rendered {
		t.Fatalf("rendered = %v, err = %v; want the render", rendered, err)
	}
	for _, c := range []string{"# the project's repos file", "# pinned", "# how strict", "# the templates", "# shown in lists"} {
		if !strings.Contains(string(out), c) {
			t.Errorf("the render lost %q:\n%s", c, out)
		}
	}
}
