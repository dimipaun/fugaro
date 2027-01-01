package schemas_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/digest"
	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/imagesurvey"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/tier"
	"github.com/dimipaun/fugaro/internal/triage"
	"github.com/dimipaun/fugaro/internal/verify"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// compile loads a schema file and compiles it under its $id.
func compile(t *testing.T, file string) *jsonschema.Schema {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	id := doc.(map[string]any)["$id"].(string)
	c := jsonschema.NewCompiler()
	if err := c.AddResource(id, doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile(id)
	if err != nil {
		t.Fatal(err)
	}
	return sch
}

// yamlInstance converts YAML to the JSON value model the validator expects.
func yamlInstance(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	if err := yaml.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func globAll(t *testing.T, pattern string) []string {
	t.Helper()
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) == 0 {
		t.Fatalf("no files match %s: %v", pattern, err)
	}
	return files
}

// fencedYAML are a markdown document's ```yaml blocks, in order.
func fencedYAML(doc string) []string {
	var out []string
	lines := strings.Split(doc, "\n")
	for i := 0; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "```yaml" {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "```" {
				out = append(out, strings.Join(lines[i+1:j], "\n")+"\n")
				i = j
				break
			}
		}
	}
	return out
}

// TestProjectLayerDocsExample: the §6 example in docs/repo-settings.md is a
// repo settings the authoring schema accepts *and* config.ParseProjectRepos
// parses. It is the shape a reader copies, so a key the docs show can never be
// one the schema (additionalProperties: false) or the parser refuses — which
// is exactly the gap this closes: claude_models shipped in the parser, the CLI
// and the docs example, and project-repos.schema.json had no property for it,
// so every layer carrying a claim — the documented example included — was
// rejected by the schema an editor validates against.
func TestProjectLayerDocsExample(t *testing.T) {
	data, err := os.ReadFile("../docs/repo-settings.md")
	if err != nil {
		t.Fatal(err)
	}
	var example string
	for _, b := range fencedYAML(string(data)) {
		if strings.Contains(b, "claude_models:") {
			example = b
			break
		}
	}
	if example == "" {
		t.Fatal("docs/repo-settings.md has no ```yaml example carrying claude_models:")
	}
	if err := compile(t, "project-repos.schema.json").Validate(yamlInstance(t, []byte(example))); err != nil {
		t.Errorf("project-repos.schema.json rejects docs/repo-settings.md's own example: %v", err)
	}
	project, err := config.ProjectOf([]byte(example))
	if err != nil {
		t.Fatal(err)
	}
	gcp, err := config.GCPProjectOf([]byte(example))
	if err != nil {
		t.Fatal(err)
	}
	if _, ps := config.ParseProjectRepos([]byte(example), config.ReposAnchor{Project: project, GCPProject: gcp}); len(ps) > 0 {
		t.Errorf("config.ParseProjectRepos rejects docs/repo-settings.md's own example: %v", ps)
	}
}

// TestProjectLayerSchemaClaudeModels ties the schema's claude_models to the Go
// rules it mirrors (config.providerNameRE for the name, config.CheckClaudeClaim
// for the entry — the same rule a route entry is judged by): both are separate
// copies, and the schema's additionalProperties: false means a schema stricter
// than the parser refuses a layer the parser accepts. Every text below must
// come out the same way in both, which a change to either Go rule breaks here.
func TestProjectLayerSchemaClaudeModels(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	const head = "version: 1\nproject: aurora\ngcp_project: proj-1234\n"
	anchor := config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for _, entry := range []string{
		"claude_models:\n  openrouter: [\"anthropic/claude-sonnet-5.5\"]\n",
		"claude_models:\n  openrouter: [\"anthropic/claude-sonnet-5.5\", \"anthropic/claude-opus-5.5\"]\n",
		"claude_models:\n  openrouter: [\"anthropic/a\"]\n",
		"claude_models:\n  openrouter: [\"anthropic/claude-3.5-sonnet\"]\n",
		"claude_models:\n  openrouter: []\n",
		"claude_models:\n  openrouter: \"anthropic/claude-sonnet-5.5\"\n",
		"claude_models:\n  openrouter: [\"anthropic/*\"]\n",
		"claude_models:\n  openrouter: [\"anthropic/\"]\n",
		"claude_models:\n  openrouter: [\"claude-sonnet-5-5\"]\n",
		"claude_models:\n  openrouter: [\"openai/gpt-5\"]\n",
		"claude_models:\n  openrouter: [\"anthropic/Claude-Sonnet\"]\n",
		"claude_models:\n  openrouter: [\"anthropic/claude-sonnet[1m]\"]\n",
		"claude_models:\n  OpenRouter: [\"anthropic/claude-sonnet-5.5\"]\n",
		"claude_models:\n  openrouter:\n    - anthropic/claude-sonnet-5.5\n",
		"claude_models: []\n",
		"claude_models: openrouter\n",
		// 101 characters: the parser's route-entry rule (CheckModelPattern)
		// bound, which the schema mirrors as the item's maxLength.
		"claude_models:\n  openrouter: [\"anthropic/" + strings.Repeat("c", 91) + "\"]\n",
		// 100 exactly: inside the bound in both.
		"claude_models:\n  openrouter: [\"anthropic/" + strings.Repeat("c", 90) + "\"]\n",
	} {
		text := head + entry
		schemaOK := sch.Validate(yamlInstance(t, []byte(text))) == nil
		_, ps := config.ParseProjectRepos([]byte(text), anchor)
		if schemaOK != (len(ps) == 0) {
			t.Errorf("claude_models: %s: schema ok = %v, config.ParseProjectRepos problems = %v", entry, schemaOK, ps)
		}
	}
}

// TestSchemasDropTheRetiredAuthKey is X2's reading of the two schemas' auth
// node: release 2 retires auth and defaults.auth (R3), so the
// schemas lose the property and refuse a document that still writes it — the
// file an editor or a repository's CI validates, and the layer an operator
// publishes — while config.ParseProjectRepos refuses the same layer. A
// repository's file is still read by Parse on an older ref (the drop), so the
// schema's refusal is the authoring half and the surfaces are the runtime
// half.
//
// Mutation (run, restored): put the property back on either schema — this test
// fails naming the file that admits the retired key again.
func TestSchemasDropTheRetiredAuthKey(t *testing.T) {
	const file = "version: 1\nproject: aurora\ngit: { provider: github }\nagent: { auth: api-key }\n" +
		"workflows: { server: { commands: { build: b, test: t } } }\n"
	if err := compile(t, "fugaro.schema.json").Validate(yamlInstance(t, []byte(file))); err == nil {
		t.Error("fugaro.schema.json accepts a repository's agent.auth, which release 2 retires (X2)")
	}
	const layer = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  agent:\n    auth: cascade\n"
	if err := compile(t, "project-repos.schema.json").Validate(yamlInstance(t, []byte(layer))); err == nil {
		t.Error("project-repos.schema.json accepts a layer's defaults.agent.auth, which release 2 retires (X2)")
	}
	anchor := config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	if _, ps := config.ParseProjectRepos([]byte(layer), anchor); len(ps) == 0 {
		t.Error("config.ParseProjectRepos accepts the same layer, want the refusal")
	}
}

// sameStrings reports whether two string lists hold the same values, order
// aside (an enum's order is the schema's business, not the Go list's).
func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	as, bs := slices.Clone(a), slices.Clone(b)
	slices.Sort(as)
	slices.Sort(bs)
	return slices.Equal(as, bs)
}

func TestFugaroSchemaCorpus(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	for _, f := range globAll(t, "../testdata/config/valid/*.yaml") {
		data, _ := os.ReadFile(f)
		if err := sch.Validate(yamlInstance(t, data)); err != nil {
			t.Errorf("%s: schema rejects a valid config: %v", f, err)
		}
	}
	for _, f := range globAll(t, "../testdata/config/invalid/*.yaml") {
		data, _ := os.ReadFile(f)
		if err := sch.Validate(yamlInstance(t, data)); err == nil {
			t.Errorf("%s: schema accepts an invalid config", f)
		}
	}
	if err := sch.Validate(yamlInstance(t, config.Example)); err != nil {
		t.Errorf("schema rejects the embedded example: %v", err)
	}
}

// TestFugaroSchemaCacheEntry pins the cache entry's two new keys in both
// schemas: rollover (week, month or none) and warm (a string, empty means
// unset, as the loader reads it). A cache item is additionalProperties: false,
// so an editor and a repository's CI accept the shape a repository writes and
// refuse a bad rollover value or an unknown key (T2, docs/cache-fallback-warm).
func TestFugaroSchemaCacheEntry(t *testing.T) {
	const repoHead = "version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"workflows:\n  default:\n    commands: { build: make, test: make test }\n    cache:\n"
	const layerHead = "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n    cache:\n"
	entry := func(fields string) string {
		return "      - { key: [\"go.sum\"], paths: [\"~/go/pkg/mod\"]" + fields + " }\n"
	}
	for _, tc := range []struct {
		name, fields string
		ok           bool
	}{
		{"absent", "", true},
		{"rollover week", ", rollover: week", true},
		{"rollover month", ", rollover: month", true},
		{"rollover none", ", rollover: none", true},
		{"warm", ", warm: \"make deps\"", true},
		{"warm empty", ", warm: \"\"", true},
		{"warm list", ", warm: [\"make deps\"]", true},
		{"warm list empty item", ", warm: [\"\"]", false},
		{"both", ", rollover: week, warm: \"make deps\"", true},
		{"rollover daily", ", rollover: daily", false},
		{"rollover year", ", rollover: year", false},
		{"unknown key", ", warmup: x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range []struct{ file, head string }{
				{"fugaro.schema.json", repoHead},
				{"project-repos.schema.json", layerHead},
			} {
				err := compile(t, s.file).Validate(yamlInstance(t, []byte(s.head+entry(tc.fields))))
				if (err == nil) != tc.ok {
					t.Errorf("%s: fields %q: accepted = %v, want %v: %v", s.file, tc.fields, err == nil, tc.ok, err)
				}
			}
		})
	}
}

// TestFugaroSchemaCacheShards pins a cache entry's shards in both schemas: a
// non-empty array of unique strings, and still no other key (T2, docs/cache-shards).
func TestFugaroSchemaCacheShards(t *testing.T) {
	const repoHead = "version: 1\nproject: aurora\ngit: { provider: github }\n" +
		"workflows:\n  default:\n    commands: { build: make, test: make test }\n    cache:\n"
	const layerHead = "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n    cache:\n"
	entry := func(fields string) string {
		return "      - { key: [\"go.sum\"], paths: [\"~/go/pkg/mod\"]" + fields + " }\n"
	}
	for _, tc := range []struct {
		name, fields string
		ok           bool
	}{
		{"one", ", shards: [app-a]", true},
		{"two", ", shards: [app-a, app-b]", true},
		{"with warm", ", warm: make, shards: [app-a]", true},
		{"empty", ", shards: []", false},
		{"duplicate", ", shards: [app-a, app-a]", false},
		{"not a string", ", shards: [1]", false},
		{"not a list", ", shards: app-a", false},
		{"unknown key", ", shard: [app-a]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, s := range []struct{ file, head string }{
				{"fugaro.schema.json", repoHead},
				{"project-repos.schema.json", layerHead},
			} {
				err := compile(t, s.file).Validate(yamlInstance(t, []byte(s.head+entry(tc.fields))))
				if (err == nil) != tc.ok {
					t.Errorf("%s: fields %q: accepted = %v, want %v: %v", s.file, tc.fields, err == nil, tc.ok, err)
				}
			}
		})
	}
}

// TestFugaroSchemaRefusesALiftedKey: the repository schema takes none of the
// nineteen keys the owner's ruling D3237 moves into the project (lift L8,
// release B, XB3). The document a repository's file is validated against is
// the half an editor and a repository's CI check, and release B is the release
// that stops a repository from writing one, so a key the schema still admitted
// would hand its author a green check on a file the launch refuses.
//
// Every key of config.LiftedKeys is written here, with the same document
// without it beside it: the pair is what says the refusal is about the key and
// not about the block around it, and the coverage check at the end fails on a
// key added to the list with no row rather than leaving it unpinned. What the
// schema refuses, the decoder this release ships still reads and the
// resolution drops (release A, XB1), which is the other half of the asymmetry
// and is pinned in internal/config.
func TestFugaroSchemaRefusesALiftedKey(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	const repoHead = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  default:\n    commands: { build: make, test: make test }\n"
	const m = "anthropic/claude-sonnet-5.5"
	const craft = "agent:\n  crafts:\n    %s: { model: " + m + " }\n"
	const craftNoModel = "agent:\n  crafts:\n    %s: {}\n"
	const level = "agent:\n  levels:\n    %s: { model: " + m + ", effort: high }\n"
	const levelNoModel = "agent:\n  levels:\n    %s: { effort: high }\n"
	const slot = "agent:\n  models:\n    %s: " + m + "\n"
	const grade = "model_grades:\n  %s: { model: " + m + " }\n"
	// The five agent.models slots carry no `without`: the block itself is
	// lifted, so no document states a sibling slot and the document alone is
	// the pair.
	rows := []struct{ key, with, without string }{
		{"ab.rate", "ab: { rate: 0 }\n", "ab: {}\n"},
		{"agent.crafts.coder.model", fmt.Sprintf(craft, "coder"), fmt.Sprintf(craftNoModel, "coder")},
		{"agent.crafts.merge-judge.model", fmt.Sprintf(craft, "merge-judge"), fmt.Sprintf(craftNoModel, "merge-judge")},
		{"agent.crafts.review.model", fmt.Sprintf(craft, "review"), fmt.Sprintf(craftNoModel, "review")},
		{"agent.crafts.security-review.model", fmt.Sprintf(craft, "security-review"), fmt.Sprintf(craftNoModel, "security-review")},
		{"agent.crafts.senior-review.model", fmt.Sprintf(craft, "senior-review"), fmt.Sprintf(craftNoModel, "senior-review")},
		{"agent.crafts.test-selector.model", fmt.Sprintf(craft, "test-selector"), fmt.Sprintf(craftNoModel, "test-selector")},
		{"agent.levels.l1.model", fmt.Sprintf(level, "l1"), fmt.Sprintf(levelNoModel, "l1")},
		{"agent.levels.l2.model", fmt.Sprintf(level, "l2"), fmt.Sprintf(levelNoModel, "l2")},
		{"agent.levels.l3.model", fmt.Sprintf(level, "l3"), fmt.Sprintf(levelNoModel, "l3")},
		{"agent.model", "agent: { model: " + m + " }\n", "agent: {}\n"},
		{"agent.models.background", fmt.Sprintf(slot, "background"), ""},
		{"agent.models.coder", fmt.Sprintf(slot, "coder"), ""},
		{"agent.models.diagnose", fmt.Sprintf(slot, "diagnose"), ""},
		{"agent.models.reviewer", fmt.Sprintf(slot, "reviewer"), ""},
		{"agent.models.vision", fmt.Sprintf(slot, "vision"), ""},
		{"model_grades.strong.model", fmt.Sprintf(grade, "strong"), ""},
		{"model_grades.strongest.model", fmt.Sprintf(grade, "strongest"), ""},
		{"rigor.areas", "rigor:\n  areas:\n    - { name: docs, match: \"docs/**\", level: pro }\n", "rigor: {}\n"},
		{"rigor.default", "rigor: { default: pro }\n", "rigor: {}\n"},
	}
	pinned := make(map[string]bool, len(rows))
	for _, tc := range rows {
		pinned[tc.key] = true
	}
	for _, tc := range rows {
		t.Run(tc.key, func(t *testing.T) {
			if err := sch.Validate(yamlInstance(t, []byte(repoHead+tc.with))); err == nil {
				t.Errorf("fugaro.schema.json accepts a repository's %s, and the project owns it from release B on (D3237)", tc.key)
			}
			if tc.without == "" {
				return
			}
			if err := sch.Validate(yamlInstance(t, []byte(repoHead+tc.without))); err != nil {
				t.Errorf("fugaro.schema.json refuses the same document without %s: %v", tc.key, err)
			}
		})
	}
	for _, k := range config.LiftedKeys {
		if !pinned[k.Key] {
			t.Errorf("%s: config.LiftedKeys names it and this test writes no document for it, so nothing pins the schema's refusal", k.Key)
		}
	}
}

// TestRigorScalarShorthandIsBothASchemaAndALoaderForm: the repository's rigor
// block may be written as the level alone beside the mapping (the owner's
// ruling of 2026-11-18 on item 8's shorthand half), so the two spellings have
// to agree in both
// places a document is judged: a schema that took only the mapping would fail a
// `rigor: critical` a run accepted, and one that took any string would pass a
// level the loader refuses. The project layer's own defaults.rigor is not here:
// it takes the mapping alone, every key of that layer being a fugaro.yaml key
// its own command writes.
func TestRigorScalarShorthandIsBothASchemaAndALoaderForm(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	const scalar = "version: 1\nproject: aurora\ngit: { provider: github }\nrigor: critical\n" +
		"workflows: { server: { commands: { build: make, test: make test } } }\n"
	if err := sch.Validate(yamlInstance(t, []byte(scalar))); err != nil {
		t.Errorf("fugaro.schema.json rejects the scalar rigor shorthand: %v", err)
	}
	if _, ps := config.Parse([]byte(scalar)); len(ps) > 0 {
		t.Errorf("config.Parse rejects the scalar rigor shorthand: %v", ps)
	}
	bad := strings.Replace(scalar, "rigor: critical", "rigor: paranoid", 1)
	if err := sch.Validate(yamlInstance(t, []byte(bad))); err == nil {
		t.Error("fugaro.schema.json accepts a rigor level outside the vocabulary")
	}
	if _, ps := config.Parse([]byte(bad)); len(ps) == 0 {
		t.Error("config.Parse accepts a rigor level outside the vocabulary")
	}
}

// schemaDescriptionAt walks file's raw JSON (not through the jsonschema
// compiler, which drops "description") down path and returns the
// "description" string at the end of it.
func schemaDescriptionAt(t *testing.T, file string, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var node any = doc
	for _, key := range path {
		m, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("%s: %v: not an object at %q", file, path, key)
		}
		node, ok = m[key]
		if !ok {
			t.Fatalf("%s: %v: missing %q", file, path, key)
		}
	}
	m, ok := node.(map[string]any)
	if !ok {
		t.Fatalf("%s: %v: not an object", file, path)
	}
	desc, _ := m["description"].(string)
	return desc
}

// TestSchemaDescriptionsNameMigrationDoc pins that every removed-key
// description in both schemas (base, image.node and image.jdk, in
// fugaro.schema.json and in project-repos.schema.json) names
// config.MigrationDoc, the same doc every Go-side refusal message names
// (internal/config/validate.go, image.go, layer.go, dockerfile.go): a later
// change to the constant, or an edit to only one of the two schema files,
// is caught here instead of quietly drifting into a stale doc link. It also
// pins that the doc itself exists, so the constant can never name a dead
// file again.
func TestSchemaDescriptionsNameMigrationDoc(t *testing.T) {
	if _, err := os.Stat("../" + config.MigrationDoc); err != nil {
		t.Fatalf("config.MigrationDoc names %s, which does not exist: %v", config.MigrationDoc, err)
	}
	for _, tc := range []struct {
		file string
		path []string
	}{
		{"fugaro.schema.json", []string{"$defs", "workflow", "properties", "base"}},
		{"fugaro.schema.json", []string{"$defs", "workflow", "properties", "image", "properties", "node"}},
		{"fugaro.schema.json", []string{"$defs", "workflow", "properties", "image", "properties", "jdk"}},
		{"project-repos.schema.json", []string{"$defs", "template", "properties", "base"}},
		{"project-repos.schema.json", []string{"$defs", "template", "properties", "image", "properties", "node"}},
		{"project-repos.schema.json", []string{"$defs", "template", "properties", "image", "properties", "jdk"}},
	} {
		desc := schemaDescriptionAt(t, tc.file, tc.path...)
		if !strings.Contains(desc, config.MigrationDoc) {
			t.Errorf("%s %v: description %q does not name config.MigrationDoc (%s)", tc.file, tc.path, desc, config.MigrationDoc)
		}
	}
}

func TestSchemaBudgetBlock(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	base := "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  s: { commands: { build: make, test: make } }\n"
	for _, c := range []struct {
		budget string
		ok     bool
	}{
		{"budget: { mode: enforce, per_run_usd: 2.5, allowed_models: [claude-opus-5-5] }", true},
		{"budget: { mode: strict }", false},
		{"budget: { per_run_usd: -1 }", false},
		{"budget: { per_day_usd: 5 }", true},
		{"budget: { per_day_usd: -1 }", false},
		{"budget: { per_day_usd: 100001 }", false},
		{"budget: { per_day_usd: 0.0000001 }", false},
		{"budget: { per_day_usd: 0 }", true},
		{"budget: { per_day_usd: lots }", false},
		{"budget: { allowed_models: [] }", false},
		{"budget: { allowed_models: [\"a b\"] }", false},
		{"budget: { allowed_models: [sonnet] }", false},
		{"budget: { allowed_models: [claude-sonnet-latest] }", false},
		{"budget: { model_prices: {} }", false},
		// Where Go and the schema once differed: both agree now.
		{"budget:", true},
		{"budget: { mode: }", true},
		{"budget: { per_run_usd: }", true},
		{"budget: { allowed_models: }", true},
		{"budget: { per_day_usd: }", true},
		{"budget: { per_run_usd: 0 }", true},
		{"budget: { per_run_usd: 0.000001 }", true},
		{"budget: { per_run_usd: 0.0000001 }", false},
		{"budget: { per_run_usd: 100001 }", false},
		{"budget: { allowed_models: [claude-sonnet-5-5, claude-sonnet-5-5] }", false},
	} {
		err := sch.Validate(yamlInstance(t, []byte(base+c.budget+"\n")))
		if (err == nil) != c.ok {
			t.Errorf("%s: schema err = %v, want ok=%v", c.budget, err, c.ok)
		}
	}
}

func TestTaskSchemaCorpus(t *testing.T) {
	sch := compile(t, "task.schema.json")
	jsonInstance := func(f string) any {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return inst
	}
	for _, f := range globAll(t, "../testdata/task/valid/*.json") {
		if err := sch.Validate(jsonInstance(f)); err != nil {
			t.Errorf("%s: schema rejects a valid task: %v", f, err)
		}
	}
	for _, f := range globAll(t, "../testdata/task/invalid/*.json") {
		if err := sch.Validate(jsonInstance(f)); err == nil {
			t.Errorf("%s: schema accepts an invalid task", f)
		}
	}
}

// TestTaskSchemaRigorRequestMatchesTheGoRules ties the task schema's `rigor`
// and `paths` properties to the Go rules they mirror (rigor.Rigors,
// task.MaxDeclaredPaths, task.MaxDeclaredPathBytes): the schema's enum and
// bounds are separate copies of both, so without this a mode added to the
// vocabulary, or a bound moved, would drift from the published schema with
// only the corpus fixtures noticing — and a task.json the launcher writes is
// exactly what this schema is for.
//
// The paths bounds are what the schema can express and the decoder also
// applies: Spec.Validate refuses a blank path with strings.TrimSpace, so the
// pattern below asks for at least one non-whitespace character, as the
// inputs' name property does for the same reason.
func TestTaskSchemaRigorRequestMatchesTheGoRules(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var mode struct {
		Enum []string `json:"enum"`
	}
	if raw, ok := doc.Properties["rigor"]; !ok {
		t.Fatal("task.schema.json has no rigor property")
	} else if err := json.Unmarshal(raw, &mode); err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, len(rigor.Rigors))
	for _, m := range rigor.Rigors {
		want = append(want, string(m))
	}
	if !slices.Equal(mode.Enum, want) {
		t.Errorf("schema rigor enum %v != rigor.Rigors %v", mode.Enum, want)
	}
	var paths struct {
		MaxItems int `json:"maxItems"`
		Items    struct {
			Pattern   string `json:"pattern"`
			MaxLength int    `json:"maxLength"`
		} `json:"items"`
	}
	if raw, ok := doc.Properties["paths"]; !ok {
		t.Fatal("task.schema.json has no paths property")
	} else if err := json.Unmarshal(raw, &paths); err != nil {
		t.Fatal(err)
	}
	if paths.MaxItems != task.MaxDeclaredPaths {
		t.Errorf("schema paths maxItems %d != task.MaxDeclaredPaths %d", paths.MaxItems, task.MaxDeclaredPaths)
	}
	if paths.Items.MaxLength != task.MaxDeclaredPathBytes {
		t.Errorf("schema paths items maxLength %d != task.MaxDeclaredPathBytes %d", paths.Items.MaxLength, task.MaxDeclaredPathBytes)
	}
	if paths.Items.Pattern != `\S` {
		t.Errorf("schema paths items pattern %q does not refuse a blank path, which Spec.Validate does", paths.Items.Pattern)
	}
}

// TestTaskSchemaTierMatchesTheGoRules is the same tie for T8.1's two fields:
// `tier`'s enum is tier.Tiers, and `expected_scope` is bounded exactly as the
// `paths` list above is (task.MaxDeclaredPaths, task.MaxDeclaredPathBytes, a
// blank entry refused). A tier added to the vocabulary, or one of those bounds
// moved, would otherwise leave the published schema — the surface a
// repository's CI checks a task.json against — describing a field the decoder
// refuses, or refusing one it reads.
func TestTaskSchemaTierMatchesTheGoRules(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var tiers struct {
		Enum []string `json:"enum"`
	}
	if raw, ok := doc.Properties["tier"]; !ok {
		t.Fatal("task.schema.json has no tier property")
	} else if err := json.Unmarshal(raw, &tiers); err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, len(tier.Tiers))
	for _, tt := range tier.Tiers {
		want = append(want, string(tt))
	}
	if !slices.Equal(tiers.Enum, want) {
		t.Errorf("schema tier enum %v != tier.Tiers %v", tiers.Enum, want)
	}
	var scope struct {
		MaxItems int `json:"maxItems"`
		Items    struct {
			Pattern   string `json:"pattern"`
			MaxLength int    `json:"maxLength"`
		} `json:"items"`
	}
	if raw, ok := doc.Properties["expected_scope"]; !ok {
		t.Fatal("task.schema.json has no expected_scope property")
	} else if err := json.Unmarshal(raw, &scope); err != nil {
		t.Fatal(err)
	}
	if scope.MaxItems != task.MaxDeclaredPaths {
		t.Errorf("schema expected_scope maxItems %d != task.MaxDeclaredPaths %d", scope.MaxItems, task.MaxDeclaredPaths)
	}
	if scope.Items.MaxLength != task.MaxDeclaredPathBytes {
		t.Errorf("schema expected_scope items maxLength %d != task.MaxDeclaredPathBytes %d", scope.Items.MaxLength, task.MaxDeclaredPathBytes)
	}
	if scope.Items.Pattern != `\S` {
		t.Errorf("schema expected_scope items pattern %q does not refuse a blank entry, which Spec.Validate does", scope.Items.Pattern)
	}
}

// TestTaskSchemaPromoteMatchesTheGoRules: the promote block a launcher writes
// (fugaro run --promote, LV7.1) is a closed object of the area's name and the
// paths, and the two bounds are task.Promote's own — the name's byte bound and
// the declared-paths pair. The block is what the run reads to find the area's
// code in the diff, so a schema that admitted a nameless or unbounded area
// would describe a run the runner refuses.
func TestTaskSchemaPromoteMatchesTheGoRules(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var block struct {
		Type                 string                     `json:"type"`
		AdditionalProperties bool                       `json:"additionalProperties"`
		Required             []string                   `json:"required"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	if raw, ok := doc.Properties["promote"]; !ok {
		t.Fatal("task.schema.json has no promote property")
	} else if err := json.Unmarshal(raw, &block); err != nil {
		t.Fatal(err)
	}
	if block.Type != "object" || block.AdditionalProperties {
		t.Errorf("promote is %s with additionalProperties %v: task.Promote is a closed object", block.Type, block.AdditionalProperties)
	}
	if !slices.Equal(block.Required, []string{"area"}) {
		t.Errorf("promote requires %v, and the block that names no area is the one task.Promote refuses first", block.Required)
	}
	var area struct {
		MinLength int `json:"minLength"`
		MaxLength int `json:"maxLength"`
	}
	if err := json.Unmarshal(block.Properties["area"], &area); err != nil {
		t.Fatal(err)
	}
	if area.MaxLength != task.MaxPromoteAreaBytes {
		t.Errorf("schema promote area maxLength %d != task.MaxPromoteAreaBytes %d", area.MaxLength, task.MaxPromoteAreaBytes)
	}
	if area.MinLength != 1 {
		t.Errorf("schema promote area minLength %d: an empty area is what task.Promote.Problem refuses first", area.MinLength)
	}
	var paths struct {
		MaxItems int `json:"maxItems"`
		Items    struct {
			Pattern   string `json:"pattern"`
			MaxLength int    `json:"maxLength"`
		} `json:"items"`
	}
	if err := json.Unmarshal(block.Properties["paths"], &paths); err != nil {
		t.Fatal(err)
	}
	if paths.MaxItems != task.MaxDeclaredPaths || paths.Items.MaxLength != task.MaxDeclaredPathBytes || paths.Items.Pattern != `\S` {
		t.Errorf("schema promote paths %+v != task.MaxDeclaredPaths %d / task.MaxDeclaredPathBytes %d and Spec.Validate's blank refusal", paths, task.MaxDeclaredPaths, task.MaxDeclaredPathBytes)
	}
}

// TestRecipeNamePatternsMatchTheGoRule is the same tie for R19's name rule,
// which three schemas carry: the recipe schema's own `name`, and the
// `recipe.name` a task and a run record hold. The rule is recipe.IsNameOrCopy —
// a recipe name, or the project's copy of one (PR0's grammar, D3302) — and the
// two records' schemas are the surface a repository's CI and every external
// reader check a run against, so a copy the launcher embeds in a task.json and
// the runner writes into a run record has to be a name they accept; a schema
// left on the flat name would refuse a migrated repository's own records. The
// three are the same grammar as schemas/recipe.schema.json, held to it name by
// name so they cannot drift apart.
//
// Mutation (put any of the three patterns back to the flat name): the copy
// names below are refused by that schema and this test fails.
func TestRecipeNamePatternsMatchTheGoRule(t *testing.T) {
	patternOf := func(file string, path ...string) string {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		raw, ok := doc.Properties[path[0]]
		if !ok {
			t.Fatalf("%s has no %s property", file, path[0])
		}
		for _, key := range path[1:] {
			var step struct {
				Properties map[string]json.RawMessage `json:"properties"`
			}
			if err := json.Unmarshal(raw, &step); err != nil {
				t.Fatal(err)
			}
			if raw, ok = step.Properties[key]; !ok {
				t.Fatalf("%s's %s has no %s property", file, strings.Join(path[:len(path)-1], "."), key)
			}
		}
		var prop struct {
			Pattern string `json:"pattern"`
		}
		if err := json.Unmarshal(raw, &prop); err != nil {
			t.Fatal(err)
		}
		if prop.Pattern == "" {
			t.Fatalf("%s's %s property carries no pattern", file, strings.Join(path, "."))
		}
		return prop.Pattern
	}
	maxCopy := recipe.CopyName(strings.Repeat("n", 40), "github", "acme/"+strings.Repeat("m", 60))
	bounds := []struct {
		name string
		ok   bool
	}{
		{"solo", true},
		{recipe.CopyName("review", "github", "acme/app-web"), true},
		{maxCopy, true},
		{"Review.acme-app-web-12345678", false},
		{"review.acme-app-web", false},
		{"review..acme-app-web-12345678", false},
		{"solo.acme-app-web-12345678.yaml", false},
		{strings.Repeat("n", 41) + ".acme-app-web-12345678", false},
		{maxCopy + "m", false},
	}
	want := patternOf("recipe.schema.json", "name")
	for _, h := range []struct {
		file string
		path []string
	}{
		{"recipe.schema.json", []string{"name"}},
		{"task.schema.json", []string{"recipe", "name"}},
		{"result.schema.json", []string{"recipe", "name"}},
	} {
		got := patternOf(h.file, h.path...)
		if got != want {
			t.Errorf("%s's %s pattern %q is not the recipe schema's name pattern %q", h.file, strings.Join(h.path, "."), got, want)
			continue
		}
		pattern := regexp.MustCompile(got)
		for _, b := range bounds {
			if recipe.IsNameOrCopy(b.name) != b.ok || pattern.MatchString(b.name) != b.ok {
				t.Errorf("%s's %s pattern says %v of %q, want %v (recipe.IsNameOrCopy says %v)",
					h.file, strings.Join(h.path, "."), pattern.MatchString(b.name), b.name, b.ok, recipe.IsNameOrCopy(b.name))
			}
		}
	}
}

// TestTaskSchemaInputs: the attached-files list a launcher writes (design
// artifact-runs.md §4, plan Task 6) is an array of closed {name, bytes,
// sha256} objects, and an absent list stays absent. The name's own shape
// (no ".." element, no NUL, a length limit) is deliberately not a schema
// rule: the launcher and the runner are where a name becomes a path, and
// they refuse it there (design §8.2).
//
// The ONE exception is emptiness, which the schema can express and which the
// decoder refuses anyway (Spec.Validate's required-name check): minLength 1
// does not catch a name of nothing but whitespace, so the pattern below asks
// for at least one non-whitespace character — the same rule as
// task.InputNameBlank, which the launcher applies before it uploads.
//
// Mutation (drop the inputs property from schemas/task.schema.json): the
// valid instance below is rejected as an unknown key and this test fails.
func TestTaskSchemaInputs(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(lit))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	head := `{"version":1,"run_id":"20261015-100000-abcd","repo":"acme/app","ref":"main","task":"x","mode":"artifact"`
	ok := head + `,"inputs":[{"name":"shot.png","bytes":1024,"sha256":"` + strings.Repeat("a", 64) + `"}]` + `}`
	if err := validate(ok); err != nil {
		t.Fatalf("schema rejects a task carrying inputs: %v", err)
	}
	if err := validate(head + `}`); err != nil {
		t.Fatalf("schema rejects a task carrying none: %v", err)
	}
	for _, tc := range []struct{ name, lit string }{
		{"not an array", `,"inputs":{}`},
		{"empty name", `,"inputs":[{"name":"","bytes":1,"sha256":"` + strings.Repeat("a", 64) + `"}]`},
		{"whitespace-only name", `,"inputs":[{"name":"   ","bytes":1,"sha256":"` + strings.Repeat("a", 64) + `"}]`},
		{"negative bytes", `,"inputs":[{"name":"a.png","bytes":-1,"sha256":"` + strings.Repeat("a", 64) + `"}]`},
		{"short sha256", `,"inputs":[{"name":"a.png","bytes":1,"sha256":"abc"}]`},
		{"upper-case sha256", `,"inputs":[{"name":"a.png","bytes":1,"sha256":"` + strings.Repeat("A", 64) + `"}]`},
		{"unknown key", `,"inputs":[{"name":"a.png","bytes":1,"sha256":"` + strings.Repeat("a", 64) + `","content_type":"image/png"}]`},
		{"missing sha256", `,"inputs":[{"name":"a.png","bytes":1}]`},
	} {
		if err := validate(head + tc.lit + `}`); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.lit)
		}
	}
}

// TestTaskSchemaReports pins the task schema's `reports` property (plan task
// R16, D2754): the project's stored reports a `fugaro run --commit-reports`
// launch hands its run, as the commit_reports step reads them. The schema is
// additionalProperties: false, so without this property every commit run
// writes a task.json the published schema rejects — and the schema is what
// every other reader of a task (the console, the history, anything that never
// links this binary) checks that task against.
//
// The shape is `inputs`'s, one member per report, and the two are deliberately
// not one property: an input is a file the launcher attached for a mode:
// artifact run to download into inputs/, and a report is an object the launcher
// read from the project's store for the commit step to commit. What the members
// carry is the same rule each, and Spec.Validate states it for both.
//
// The ONE rule this test does not ask the schema for is the name's shape: what
// a report name may be is the mirror's (digest.ParseMirrorPath), applied where
// the name becomes a path in the repository, and refusing the mirror's shape
// here would make that check unreachable, since the decoder runs first
// (Spec.Validate's own note).
//
// Mutation (drop the reports property from schemas/task.schema.json, or rename
// the Go field's json tag): the marshalled task below is rejected as an unknown
// key.
func TestTaskSchemaReports(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(lit))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	head := `{"version":1,"run_id":"20261119-100000-c4a1","repo":"acme/app","ref":"main","task":"commit the stored reports"`
	sha := strings.Repeat("a", 64)
	// The name below is a real mirror name, the repository's day report, and
	// the aggregate's shape is accepted beside it: neither level of the mirror
	// is a schema rule, so both must pass here.
	ok := head + `,"reports":[{"name":"acme-app-dc4d4e59e884fc44/2026/2026-10-20.md","bytes":1024,"sha256":"` + sha + `"},{"name":"2026/2026-W43.md","bytes":2048,"sha256":"` + sha + `"}]` + `}`
	if err := validate(ok); err != nil {
		t.Fatalf("schema rejects a task carrying reports: %v", err)
	}
	if err := validate(head + `}`); err != nil {
		t.Fatalf("schema rejects a task carrying none: %v", err)
	}
	for _, tc := range []struct{ name, lit string }{
		{"not an array", `,"reports":{}`},
		{"empty name", `,"reports":[{"name":"","bytes":1,"sha256":"` + sha + `"}]`},
		{"whitespace-only name", `,"reports":[{"name":"   ","bytes":1,"sha256":"` + sha + `"}]`},
		{"negative bytes", `,"reports":[{"name":"2026/2026-10-20.md","bytes":-1,"sha256":"` + sha + `"}]`},
		{"short sha256", `,"reports":[{"name":"2026/2026-10-20.md","bytes":1,"sha256":"abc"}]`},
		{"upper-case sha256", `,"reports":[{"name":"2026/2026-10-20.md","bytes":1,"sha256":"` + strings.Repeat("A", 64) + `"}]`},
		{"unknown key", `,"reports":[{"name":"2026/2026-10-20.md","bytes":1,"sha256":"` + sha + `","content_type":"text/markdown"}]`},
		{"missing sha256", `,"reports":[{"name":"2026/2026-10-20.md","bytes":1}]`},
	} {
		if err := validate(head + tc.lit + `}`); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.lit)
		}
	}
	// The property's name is the Go field's own json tag, so the two cannot
	// drift silently: the launcher writes this member and nothing else reads
	// this document.
	data, err := json.Marshal(task.Spec{
		Version: 1, RunID: "20261119-100000-c4a1", Repo: "acme/app", Ref: "main", Task: "commit the stored reports",
		Reports: []task.InputFile{{Name: "2026/2026-10-20.md", Bytes: 1, SHA256: sha}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"reports":`) {
		t.Fatalf("task.Spec marshals its reports as %s, and schemas/task.schema.json calls the member \"reports\"", data)
	}
}

// TestTaskSchemaDigestRuns pins the task schema's `digest_runs` property
// (task-governance plan T3.6): the report run's manifest, the run IDs the
// launching CLI listed for the digest step to read. task.schema.json is
// additionalProperties: false, so without this property every digest launch
// writes a task.json the published schema rejects.
//
// The two rules the schema carries are the decoder's own (Spec.Validate): a
// run ID of the one shape, and at most task.MaxDigestRuns of them, which the
// schema copies and TestTaskSchemaDigestRunsBound ties back to the constant.
//
// The task carrying the manifest is marshalled from task.Spec rather than
// written out, so it reads the Go field's own json tag, the way
// TestTaskSchemaCompressionOffMatchesTheGoField does: renaming the tag or the
// schema property stops the two agreeing, and the drift would otherwise be
// silent, since no Go test reads this document and the launcher's own tests
// never consult it.
//
// Mutation (drop the digest_runs property from schemas/task.schema.json, or
// rename the Go tag): the marshalled task is rejected as an unknown key and
// this test fails.
func TestTaskSchemaDigestRuns(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(s task.Spec) error {
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	// The negative cases below are literals: they carry values task.Spec
	// itself would not marshal.
	validateLit := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(lit))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	head := `{"version":1,"run_id":"20261027-093000-abcd","repo":"acme/app","ref":"main","task":"x"`
	spec := task.Spec{Version: 1, RunID: "20261027-093000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
	if err := validate(spec); err != nil {
		t.Fatalf("schema rejects a task carrying no manifest: %v", err)
	}
	spec.DigestRuns = []string{"20261026-090000-1234", "20261025-080000-abcd"}
	if err := validate(spec); err != nil {
		t.Fatalf("schema rejects a task carrying a manifest, which fugaro run --recipe run-digest writes: %v", err)
	}
	for _, tc := range []struct{ name, lit string }{
		{"not an array", `,"digest_runs":"20261026-090000-1234"`},
		{"an empty list", `,"digest_runs":[]`},
		{"not a run ID", `,"digest_runs":["yesterday"]`},
		{"an empty ID", `,"digest_runs":[""]`},
		{"a run ID without its four hex digits", `,"digest_runs":["20261026-090000"]`},
		{"an upper-case run ID", `,"digest_runs":["20261026-090000-ABCD"]`},
		{"a null element", `,"digest_runs":[null]`},
	} {
		if err := validateLit(head + tc.lit + `}`); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.lit)
		}
	}
}

// TestTaskSchemaDigestRunsBound ties the schema's own bound on the manifest to
// task.MaxDigestRuns: the two are separate copies, and a bound moved in one
// without the other would publish a schema that admits a list the decoder
// refuses (or the reverse).
func TestTaskSchemaDigestRunsBound(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]struct {
			MaxItems int `json:"maxItems"`
			MinItems int `json:"minItems"`
			Items    struct {
				Pattern string `json:"pattern"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	p, ok := doc.Properties["digest_runs"]
	if !ok {
		t.Fatal("task.schema.json has no digest_runs property")
	}
	if p.MaxItems != task.MaxDigestRuns {
		t.Errorf("schema digest_runs maxItems %d != task.MaxDigestRuns %d", p.MaxItems, task.MaxDigestRuns)
	}
	// A manifest that is present names at least one run: an empty one is
	// omitted by the launcher (omitempty), so the schema refuses what the
	// decoder never sees.
	if p.MinItems != 1 {
		t.Errorf("schema digest_runs minItems %d, want 1", p.MinItems)
	}
	// The pattern is task.ValidRunID's own shape, which the decoder applies.
	if !regexp.MustCompile(p.Items.Pattern).MatchString("20261026-090000-abcd") {
		t.Errorf("schema digest_runs items pattern %q does not match a run ID", p.Items.Pattern)
	}
}

// TestTaskSchemaAcceptsFollowUp pins the task schema's `follow_up_of` and
// `debt` properties (docs/post-review-triage, plan T-TR4): the parent run a
// triage follow-up was filed from with the deferred finding keys it carries,
// and the mark that says the task is one of those. task.schema.json is
// additionalProperties: false, so without the first property every follow-up
// the CLI files (T-TR10) writes a task.json the published schema rejects.
//
// The accepted case is marshalled from task.Spec rather than written out, so
// it reads the Go field's own json tag the way TestTaskSchemaDigestRuns does:
// renaming the tag or the schema property stops the two agreeing, and the
// drift would otherwise be silent, since no Go test reads this document.
//
// Mutation (drop the follow_up_of property, or rename the Go tag): the
// marshalled follow-up is rejected as an unknown key and this test fails.
func TestTaskSchemaAcceptsFollowUp(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(s task.Spec) error {
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	validateLit := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(lit))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	head := `{"version":1,"run_id":"20261108-120000-abcd","repo":"acme/app","ref":"main","task":"x"`
	spec := task.Spec{Version: 1, RunID: "20261108-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
	if err := validate(spec); err != nil {
		t.Fatalf("schema rejects a task carrying no follow_up_of: %v", err)
	}
	spec.FollowUpOf = &task.FollowUpOf{Run: "20261107-090000-3c4d", Keys: []string{"9f2a1c", "3b7e05"}}
	spec.Debt = true
	if err := validate(spec); err != nil {
		t.Fatalf("schema rejects the follow-up fugaro followups writes: %v", err)
	}
	for _, tc := range []struct{ name, lit string }{
		{"not an object", `,"follow_up_of":"20261107-090000-3c4d"`},
		{"no run", `,"follow_up_of":{"keys":["9f2a1c"]}`},
		{"an empty run", `,"follow_up_of":{"run":""}`},
		{"a blank run", `,"follow_up_of":{"run":"   "}`},
		{"a run that is not a run ID", `,"follow_up_of":{"run":"yesterday"}`},
		{"an upper-case run ID", `,"follow_up_of":{"run":"20261107-090000-3C4D"}`},
		{"an unknown key beside the run", `,"follow_up_of":{"run":"20261107-090000-3c4d","group":"g"}`},
		{"a key that is not a string", `,"follow_up_of":{"run":"20261107-090000-3c4d","keys":[1]}`},
		{"debt is not a boolean", `,"debt":"true"`},
	} {
		if err := validateLit(head + tc.lit + `}`); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.lit)
		}
	}
}

func TestResultSchemaAcceptsRunnerRecords(t *testing.T) {
	peak := int64(8 << 30)
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 9, 27, 10, 0, 0, 0, time.UTC)
	deadline, finished := at.Add(time.Hour), at.Add(10*time.Minute)
	// The commit a test verify measured its change from, and the chain the
	// commit's verification is read from (D3503, docs/in-run-targeted-verify).
	verifyBase := "abcdef1234567"
	calls, agents, choiceUSD := 12, 2, 0.12
	cost := runstore.NewCost(4.12, 0.38, runstore.BasisAPIList).WithNotional(0.42)
	// A VM-backed run's estimate carries the price table it was priced from,
	// which a record has to be able to store (design compute-backend.md
	// §5.2, C17).
	cost.ComputeSource = "Compute Engine VM list price, e2-standard family, us-central1 (2026-10-15, UNVERIFIED); boot disk and Cloud NAT are not in this figure (design C17)"
	// And the spend-accuracy fields (SA1.0): the provider's own figure by
	// serving model, the table's band under the calls that carried one, and
	// the calls that carried none. They ride the fully-populated record for
	// the reason the artifact fields do, cost's additionalProperties being
	// false: a field the runner writes and the schema does not name is a
	// record the schema rejects.
	cost.ReportedBy = map[string]float64{"deepseek/deepseek-v4.1-flash": 4.04, "deepseek/deepseek-v4-pro": 0.02}
	cost.FallbackUSD = 0.9
	cost.TableLoUSD, cost.TableHiUSD, cost.UnreportedCalls = 3.6, 5.1, 2
	rec := runstore.Record{
		Version: 1, RunID: "20260927-100000-abcd", Repo: "acme/app", Workflow: "web",
		Execution: "projects/p/locations/r/jobs/j/executions/e",
		Status:    runstore.StatusFailed, Stage: "writeback", Outcome: runstore.OutcomeDraft,
		Reason: "tests failing on the final commit", Branch: "fugaro/add-a-feature", BaseBranch: "main", HeadSHA: "abcdef1234567",
		// And the run that stopped on a question its own agent asked (LV5.2,
		// LD8): a flag beside the draft, additive like the flags around it, so
		// a schema that did not name it would refuse the runner's own record.
		NeedsGuidance: true,
		// The closed cause beside the free text, which is the pair the record
		// carries from the failure classes on (docs/failure-classes/design.md
		// §3): the reason stays the sentence a person reads and the class is
		// what the report counts.
		FailureClass: failure.TestsFailed,
		// D876's additive per-stage accounts (docs/accounts-add spec §11.5):
		// the account that served each stage, beside the scalar oauth_account
		// that names the account the run used last.
		OAuthAccount:   "team-a",
		StageAccounts:  map[string]string{"implement": "team-b", "review": "team-a"},
		StageEfforts:   map[string]string{"implement": "high", "adversarial": "max", "merge_judge": "medium"},
		StageMaxOutput: map[string]int64{"implement": 64000, "adversarial": 128000, "merge_judge": 32000},
		// And the owner of the token the run was served with (F16,
		// docs/secrets-brokering/dynamic-delivery): a launcher's account id
		// beside the credential's name and the per-stage accounts, which keep
		// their meanings. It rides the fully-populated record so a schema that
		// did not name it would reject a record the runner writes.
		CredentialOwner: "104329501182774832335",
		// The commit the run was cut from, which its guards compare against
		// (design v1.md §4.6).
		StartSHA: strings.Repeat("c", 40),
		PR:       &runstore.PRRef{Number: 7, URL: "https://example.com/pr/7"},
		// The bounce is on the first-line review that followed a senior
		// rejection, which is the only shape that carries one (a recipe with
		// review: {bounce: first_line}, docs/recipes.md section 1), and the
		// entry is closed: without the field the schema refused the record of
		// a bounced run, catalog recipes included.
		Reviews: []runstore.ReviewSummary{{Round: 1, Tier: runstore.TierFirst, Verdict: "changes", Findings: 2}, {Round: 1, Tier: runstore.TierSenior, Verdict: "ship"}, {Round: 2, Tier: runstore.TierFirst, Verdict: "ship", Bounce: 1}},
		Verify: []verify.Record{{
			N: 1, Kind: verify.KindTest, Rerun: true, Scope: verify.ScopeRetry, HeadSHA: "abcdef1234567",
			CleanTree: true, ExitCode: 1, TimedOut: true, Tests: 3, Failures: 1, Skipped: 1,
			Failed: []string{"pkg.A"}, Flaky: []string{"pkg.B"}, Retried: []string{"pkg.A"},
			Selection: "the tests that failed", Warning: "w", StartedAt: at, DurationS: 1.5,
			// The launch's verify scope (docs/test-level-selection S3), which
			// a scoped launch's record carries: a field the runner writes and
			// the schema does not name is a record the schema rejects.
			ScopeFilter: "-run ^TestDoctor on ./internal/cli",
			// A sharded workflow's record (test-shards R5): each shard with
			// whether it ran and why, and the launch's variables. A field the
			// runner writes and the schema does not name is a record the schema
			// rejects, so Shards, Picked, Incomplete, ShardEnv and Runner ride along too.
			Picked: true, Incomplete: "a package did not finish", ShardEnv: []string{"RUN_E2E=1"}, Runner: true,
			Shards: []verify.ShardResult{
				{Name: "cli", Ran: true, Why: "changed", ExitCode: 0, Passed: true, Tests: 3, DurationS: 1.5},
				{Name: "e2e", Ran: false},
			},
		}, {
			// The selection an in-between verify measured from (D3501):
			// every test verify that is not a rerun carries a scope, so a
			// schema that did not name it would reject the runner's own
			// records. base_sha rides along for the same reason (D3503, TV6):
			// it is the commit FUGARO_VERIFY_BASE named, empty when the verify
			// measured the whole change, and absent only on a record written
			// before the field existed.
			N: 2, Kind: verify.KindTest, Scope: verify.ScopeSince, HeadSHA: "abcdef1234567", CleanTree: true,
			BaseSHA: &verifyBase, Passed: true, Tests: 3, StartedAt: at, DurationS: 1.5,
			// The files a selection was handed, and how many had passed before.
			TestSelection: &verify.RecordSelection{Selected: 1, Total: 4, End: true, Covered: true, Files: []string{"a_test.go"}, PassedBefore: 2},
		}, {
			// The failed-only scope between fix rounds (S5, D3860): a fix
			// round's record re-runs only the tests that failed, so the enum
			// and the record shape have to name it too.
			N: 3, Kind: verify.KindTest, Scope: verify.ScopeFailed, HeadSHA: "abcdef1234567", CleanTree: true,
			Passed: true, Tests: 3, Retried: []string{"pkg.A"}, StartedAt: at, DurationS: 1.5,
		}, {
			// The check gate's lint record (D4338) and a build with shards
			// (all: the gate built every one): the schema's kind enum and
			// shards cover both.
			N: 4, Kind: verify.KindLint, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true, StartedAt: at, DurationS: 1.5,
		}, {
			N: 5, Kind: verify.KindBuild, HeadSHA: "abcdef1234567", CleanTree: true, Passed: true, StartedAt: at, DurationS: 1.5,
			Shards: []verify.ShardResult{{Name: "web", Ran: true, Why: "all", Passed: true, DurationS: 1.5}},
		}},
		CostUSD: 4.12, Cost: &cost,
		// The chain members ride along for the same reason the artifact ones
		// do: a member the runner writes and the schema does not name is a
		// record the schema rejects (C1, CS8).
		Stages: []runstore.StageTiming{{Name: "implement", StartedAt: at, DurationS: 61, ModelUSD: 0.42, ModelNotionalUSD: 0.12, Model: "claude-sonnet-5-5", Calls: &calls, Agents: &agents,
			Source: &routing.SourceName{Kind: routing.KindProvider, Name: "openrouter"}, Fallback: true, PeakMemoryBytes: &peak}},
		MemoryLimitBytes: &peak,
		// The switch log (C1.16, D140): the service's record of a credential
		// change beside the cache-miss estimate only the gateway can compute,
		// including the one a tier's unmeasured cache behaviour leaves
		// unknown rather than free (F24).
		Switches: []runstore.Switch{
			{To: "repo-shared-b", Reason: "exhausted", CacheMissUSD: 0.00054},
			{From: "repo-shared-b", To: "api-key", Reason: "not_admitted", CacheMissUnmeasured: true},
		},
		StartedAt: at, Deadline: &deadline, FinishedAt: &finished,
		FinalVerifyReused: 3,
		InheritedVerify: &runstore.InheritedVerify{RunID: "20260926-080000-ab12", N: 2, HeadSHA: "abcdef1234567", Tests: 3,
			Flaky: []string{"pkg.A"}, Selected: 1, Total: 4},
		FinalizeReserveS: 90,
		// The artifact fields ride along on the fully-populated record so a
		// new one that is not in the schema fails this test: that is what
		// keeps runstore.Record and result.schema.json in step.
		Render: &runstore.RenderRecord{Command: "sh render.sh", CommandSHA256: strings.Repeat("a", 64),
			Tree: "working", ExitCode: 0, DurationS: 12.5, StartedAt: at.Format(time.RFC3339)},
		Artifacts: []runstore.ArtifactFile{{Name: "sizzle.mp4", Bytes: 4096, SHA256: strings.Repeat("b", 64),
			ContentType: "video/mp4", Probe: &runstore.ProbeResult{Ran: true, ExitCode: 1, Warning: "w"}}},
		// And the rigor block (docs/rigor-modes/implementation-plan.md T1.2):
		// the mode the run resolved, the layer that won, the areas that
		// matched with the moment each was applied, and the revision it read.
		Rigor: &runstore.RigorRecord{Level: rigor.Critical, From: rigor.FromArea,
			Areas: []runstore.RigorArea{
				{Name: "payments", Level: rigor.Critical, At: runstore.RigorAtBootstrap},
				{Name: "docs", Level: rigor.POC, At: runstore.RigorAtRound},
			},
			At:       runstore.RigorAtFinalize,
			Revision: "origin/main"},
		// And the plan (docs/review-levels-ab-jobmax V1.3): one entry per
		// step of the loop after implement, each the rounds resolved for it
		// -- the figures the Run screen draws a level's bar against. It
		// rides the fully-populated record so a schema that did not name it
		// would reject a record the runner writes.
		Plan: &runstore.PlanRecord{Steps: []runstore.PlanStepRecord{
			{Kind: "first_line", Rounds: 3},
			{Kind: "review", Rounds: 2},
			{Kind: "adversarial", Rounds: 2},
		}},
		// And the escalation (docs/security-classification SC6, D1509): the
		// row of the list in force whose match turned review level 3 on for
		// the run, and the seam it was decided at.
		Security: runstore.NewSecurityEscalation(runstore.SecurityAtImplement,
			sensitivity.Pattern{Name: "credentials", Match: "internal/creds/**", Category: sensitivity.Credentials}),
		// And the expectation tier the run was dispatched at and the figures
		// the run's governance resolved for it (docs/task-governance T8.1,
		// D330): a block a run launched with --tier writes, so a schema that
		// refused it would refuse the runner's own record.
		Tier: &runstore.TierRecord{Tier: tier.Small, ExpectedUSD: 1, ExpectedMinutes: 30},
		// And the engine the run ran under (docs/engines/implementation-plan.md
		// B3, D4126): the named block of crafts the runner resolved against the
		// published policy node, the rank that chose it and the area it came
		// from. It rides the fully-populated record so a schema that did not
		// name it would reject a record the runner writes.
		Engine: &runstore.EngineRecord{Name: "V8", From: "repo"},
		ModelChoices: map[string]runstore.ModelChoice{"coder": {Model: "a", Reason: runstore.ChoiceCheapest,
			Candidates: []runstore.ModelCandidate{{Model: "a", USD: &choiceUSD}, {Model: "b"}}}},
		// And the items the run filed (docs/rigor-modes T4.5, D9): ids of
		// the files a reviewer finds under docs/backlog/ on the branch.
		Backlog: []string{"20261024-01", "20261024-02"},
		// And the items it closed as the follow-up that fixed them (D31).
		BacklogClosed: []string{"20261023-01"},
		// And what the mode let through (docs/rigor-modes T3.4, D9, F19):
		// the findings themselves, each with the score the table read, the
		// mode that tolerated it and the reviewer's own words for it.
		Tolerated: runstore.NewTolerated([]runstore.ToleratedFinding{
			{Title: "the retry loop has no backoff", Mode: rigor.Startup, Likelihood: 1, Impact: 3, FixCost: 2, Class: rigor.Correctness},
			{Title: "a long comment restates the function", Mode: rigor.Startup, Likelihood: 2, Impact: 2, FixCost: 1, Class: rigor.Cosmetic},
		}),
		// And what the post-review triage decided (docs/post-review-triage
		// T-TR3, D1850): one round's placements, a second round whose call
		// failed, and the deferrals that took effect — a block of its own
		// beside `tolerated`, which keeps its meaning.
		Triage: runstore.NewTriage([]runstore.TriageRound{
			{Round: 1, Mode: rigor.Startup, Level: policy.LevelL2, Account: "team-a", Model: "claude-opus-5-5",
				Entries: []runstore.TriageEntry{
					{Index: 0, Key: "9f2a1c", Verdict: runstore.VerdictDefer, Reason: "doc drift, not the main path", Group: "docs", Source: runstore.TriageSourceAgent},
					{Index: 1, Key: "3b7e05", Verdict: runstore.VerdictBlock, Reason: "the build breaks on the new import", Source: runstore.TriageSourceAgent},
				}},
			{Round: 2, Mode: rigor.Pro, Level: policy.LevelL3, Failed: true,
				Entries: []runstore.TriageEntry{
					{Index: 0, Key: "3b7e05", Verdict: runstore.VerdictBlock, Reason: "the triage call failed, so this one blocks", Source: runstore.TriageSourceFailSafe},
				}},
		}),
		Deferred: runstore.NewDeferred([]runstore.DeferredFinding{
			{Key: "9f2a1c", Summary: "a long comment restates the function", Reason: "doc drift, not the main path", Group: "docs", Source: runstore.TriageSourceAgent},
			{Key: "5c1d20", Summary: "the retry loop has no backoff", Reason: "the mode's table tolerates this finding", Source: runstore.TriageSourceTable},
		}),
		// And the review-scope comparison (docs/task-governance T5.2, F2,
		// D332): the paths implement changed, the paths the review range
		// covers, and what of the two is outside, with the range kept wide by
		// design recorded as not applicable rather than as a mismatch.
		ReviewScope: runstore.NewReviewScope(false, runstore.ReviewScopeNoNarrowerRange,
			[]string{"internal/runner/diffbase.go"},
			[]string{"internal/runner/diffbase.go", "internal/runner/reviewinput.go"}),
		// And the raises a launcher made on the chain this run began
		// (docs/run-limit-carry-over L9, D1061): who, when, why, and each
		// dimension's figure before and after, in the dimension's own unit.
		ChainRaises: []runstore.ChainRaise{{
			By: "someone@example.com", At: at, Reason: "the senior review round needs one more pass",
			Limits: []runstore.ChainRaiseLimit{
				{Dimension: runstore.USD, From: 4_000_000, To: 6_000_000},
				{Dimension: runstore.Time, From: 2700, To: 5400},
			},
		}},
		// And the message channel's block (docs/run-messages, F13, F24, F25):
		// whether the run reads messages, the format and flags its runner
		// knows, and one entry per message it saw — every state, so a record
		// with any of them is one the schema accepts.
		Messages: &runmsg.Record{
			Accepting: true, Format: runmsg.Format, Flags: []string{runmsg.FlagNow, runmsg.FlagWrapUp},
			Messages: []runmsg.Delivery{
				{Seq: 1, SentAt: &at, SentBy: "someone@example.com", Flags: []string{runmsg.FlagNow},
					State: runmsg.StateDelivered, Stage: "implement", DeliveredAt: &finished},
				{Seq: 2, SentAt: &at, SentBy: "someone@example.com", State: runmsg.StateUndelivered,
					Reason: "the run reached finalize before a coder stage"},
				{Seq: 3, State: runmsg.StateMissing},
				{Seq: 4, State: runmsg.StateRefused, Reason: "the text is 5000 bytes and the cap is 4096"},
			},
		},
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a runner record: %v\n%s", err, data)
	}
	bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"status":"failed"`), []byte(`"status":"done"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Fatal(`schema accepts "status": "done"`)
	}
	// stage_accounts is closed in both of the directions its own key and its
	// own value have (D876): the key is the stage vocabulary the record's
	// stage list uses, so a stage no reader can place is refused, and the value
	// is bounded like the account name beside it, so a name the record never
	// holds is refused too.
	for _, tc := range []struct{ name, old, new string }{
		{"a key outside the stage vocabulary", `"implement":"team-b"`, `"deploy":"team-b"`},
		{"a value longer than the bound", `"review":"team-a"`, `"review":"` + strings.Repeat("a", 65) + `"`},
		{"a value that is not text", `"implement":"team-b"`, `"implement":5`},
		{"an effort outside the set", `"adversarial":"max"`, `"adversarial":"banana"`},
		{"an effort stage outside the vocabulary", `"adversarial":"max"`, `"deploy":"max"`},
	} {
		if !bytes.Contains(data, []byte(tc.old)) {
			t.Fatalf("fixture lacks the literal this test replaces (%s): %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(tc.old), []byte(tc.new), 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.new)
		}
	}
	// triage is a stage key a run records beside the others (the runner's
	// stageTriage), and the fixture's own substring checks keep it out of the
	// record itself.
	triage, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"adversarial":"max"`), []byte(`"triage":"max"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(triage); err != nil {
		t.Errorf("schema rejects a triage stage effort: %v", err)
	}
	// The bound's other side, so the refusal above is the bound and not a rule
	// that refuses any long name: 64 runes are what the field holds.
	atBound, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"review":"team-a"`), []byte(`"review":"`+strings.Repeat("a", 64)+`"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(atBound); err != nil {
		t.Errorf("schema rejects a stage account name of 64 runes: %v", err)
	}
	// credential_owner is the launcher's account id and nothing else: digits
	// only and at most 21 of them (F16, maxLauncherSubDigits). A name, a
	// credential value or a 22-digit number is a record no reader should have
	// to render, and each is refused rather than stored.
	for _, tc := range []struct{ name, new string }{
		{"a value that is not an account id", `"credential_owner":"launcher@example.invalid"`},
		{"an id longer than the bound", `"credential_owner":"` + strings.Repeat("1", 22) + `"`},
		{"an id that is not text", `"credential_owner":104329501182774832335`},
	} {
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"credential_owner":"104329501182774832335"`), []byte(tc.new), 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.new)
		}
	}
	// The cost object is closed, so a compute_source that is not a string
	// (what a hand-edited result.json could carry) is rejected rather than
	// stored.
	lit := []byte(`"compute_source":"` + cost.ComputeSource + `"`)
	if !bytes.Contains(data, lit) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	bad, err = jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, lit, []byte(`"compute_source":5`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Fatal("schema accepts a numeric compute_source")
	}
	// A switch log entry is closed too, and its estimate and its "unmeasured"
	// fact are different things: a record that carries a string where the
	// estimate goes, or drops the reason, is refused rather than stored.
	miss := []byte(`"cache_miss_usd":0.00054`)
	if !bytes.Contains(data, miss) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	bad, err = jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, miss, []byte(`"cache_miss_usd":"unknown"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Error("schema accepts a switch whose cache-miss estimate is not a number")
	}
	bad, err = jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"reason":"exhausted"`), []byte(`"why":"exhausted"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Error("schema accepts a switch with no reason")
	}
	// The rigor block is closed as well (docs/rigor-modes T1.2, D22, D24,
	// D25): the vocabulary, the layer names, D22's three moments and the
	// block's own keys are each a set the runner writes and a reader may rely
	// on, so a value outside one of them is a record no reader should have to
	// render. Each area carries its own mode, because D23's order is by it:
	// without the field a reader could not tell the strictest rule from the
	// first one written.
	for _, tc := range []struct{ name, old, new string }{
		{"a mode outside the vocabulary", `"mode":"critical"`, `"mode":"paranoid"`},
		{"a layer that is not one", `"from":"area"`, `"from":"floor"`},
		{"the layer only a resolution names", `"from":"area"`, `"from":"reached"`},
		{"the block's moment outside D22's three", `"at":"finalize"`, `"at":"sometime"`},
		{"an area's moment outside D22's three", `"at":"round"`, `"at":"lunchtime"`},
		{"a revision that is not text", `"revision":"origin/main"`, `"revision":5`},
		{"an area with no name", `"name":"payments"`, `"match":"internal/payments/**"`},
		{"an area with no mode", `{"name":"payments","mode":"critical","level":"critical","at":"bootstrap"}`, `{"name":"payments","level":"critical","at":"bootstrap"}`},
		{"an area's mode outside the vocabulary", `"name":"payments","mode":"critical"`, `"name":"payments","mode":"paranoid"`},
		{"an area's level outside the vocabulary", `"name":"payments","mode":"critical","level":"critical"`, `"name":"payments","mode":"critical","level":"paranoid"`},
		{"a name that is not one", `"name":"payments"`, `"name":"../../etc/passwd"`},
		{"the block with no mode", `"mode":"critical",`, ``},
		{"the block's level outside the vocabulary", `"mode":"critical","level":"critical"`, `"mode":"critical","level":"paranoid"`},
		{"the block with no layer", `"from":"area",`, ``},
		{"the block with no moment", `,"at":"finalize"`, ``},
		{"a key the block does not carry", `"revision":"origin/main"`, `"score":9`},
	} {
		old, repl := []byte(tc.old), []byte(tc.new)
		if !bytes.Contains(data, old) {
			t.Fatalf("fixture lacks the literal this test replaces (%s): %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, old, repl, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, repl)
		}
	}
	// The level is carried under two keys (LD2): `mode`, which the block has
	// always had, and `level` beside it. The key is additive, so a record a
	// runner before the rename wrote — `mode` alone, block and areas alike —
	// is still a document this schema accepts, and one written since carries
	// both and reads the same way.
	legacy := bytes.ReplaceAll(data, []byte(`,"level":"critical"`), nil)
	legacy = bytes.ReplaceAll(legacy, []byte(`,"level":"poc"`), nil)
	const withoutLevel = `"rigor":{"mode":"critical","from":"area",` +
		`"areas":[{"name":"payments","mode":"critical","at":"bootstrap"},` +
		`{"name":"docs","mode":"poc","at":"round"}]`
	if !bytes.Contains(legacy, []byte(withoutLevel)) {
		t.Fatalf("the legacy fixture is not a block written before the rename: %s", legacy)
	}
	old2, err := jsonschema.UnmarshalJSON(bytes.NewReader(legacy))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(old2); err != nil {
		t.Errorf("schema rejects a record written before the rename: %v", err)
	}

	// The filed items (docs/rigor-modes T4.5, D9): an id is the day and the
	// day's sequence, so a record carrying anything else names no file. The
	// field is additive — a record from before it existed, which is most of
	// them, decodes exactly as it did — which is what D9's note about the
	// version staying 1 means.
	for _, tc := range []struct{ name, old, new string }{
		{"an id that is not one", `["20261024-01","20261024-02"]`, `["20261024-1"]`},
		{"an id with no day", `"20261024-01"`, `"not-an-id"`},
		{"an id that is not text", `"20261024-01"`, `20261024`},
		{"a filing the record cannot name", `["20261024-01","20261024-02"]`, `{"20261024-01":1}`},
	} {
		old, repl := []byte(tc.old), []byte(tc.new)
		if !bytes.Contains(data, old) {
			t.Fatalf("fixture lacks the literal this test replaces (%s): %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, old, repl, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, repl)
		}
	}
	// The closed items (D31) are the same ids, held to the same shape, and
	// bounded: a run closes what the runs of one pull request filed, which
	// runstore.MaxBacklogClosed is the ceiling of.
	for _, tc := range []struct{ name, old, new string }{
		{"a closed id that is not one", `"backlog_closed":["20261023-01"]`, `"backlog_closed":["20261023-1"]`},
		{"a closed id that is not text", `"backlog_closed":["20261023-01"]`, `"backlog_closed":[20261023]`},
		{"a close the record cannot name", `"backlog_closed":["20261023-01"]`, `"backlog_closed":{"20261023-01":1}`},
		{"more closes than the bound", `"backlog_closed":["20261023-01"]`, `"backlog_closed":[` + strings.TrimSuffix(strings.Repeat(`"20261023-01",`, runstore.MaxBacklogClosed+1), ",") + `]`},
	} {
		old, repl := []byte(tc.old), []byte(tc.new)
		if !bytes.Contains(data, old) {
			t.Fatalf("fixture lacks the literal this test replaces (%s): %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, old, repl, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, repl)
		}
	}
	// What the mode let through (docs/rigor-modes T3.4, D9, F19) is closed
	// too: an entry is the score the table read, the mode that tolerated it
	// and the word for the score, so a value outside one of those vocabularies
	// is a finding no reader should have to render — and the list is bounded
	// the way the record's other bounded lists are.
	for _, tc := range []struct{ name, old, new string }{
		{"a label that is not one", `"label":"low"`, `"label":"minor"`},
		{"a mode outside the vocabulary", `"mode":"startup","likelihood":1`, `"mode":"paranoid","likelihood":1`},
		{"a class outside the vocabulary", `"class":"cosmetic"`, `"class":"style"`},
		{"an axis outside the scale", `"likelihood":1`, `"likelihood":0`},
		{"a finding with no title", `"title":"the retry loop has no backoff",`, ``},
		{"a finding with no score", `"likelihood":1,"impact":3,"fix_cost":2,"class":"correctness"`, `"class":"correctness"`},
		{"a key the finding does not carry", `"fix_cost":2`, `"severity":"minor"`},
		{"a title longer than the bound", `"title":"the retry loop has no backoff"`, `"title":"` + strings.Repeat("x", runstore.MaxToleratedTitle+1) + `"`},
		{"more findings than the bound", `"findings":[`, `"findings":[` + strings.Repeat(`{"title":"t","label":"nit","mode":"startup","likelihood":1,"impact":3,"fix_cost":2,"class":"correctness"},`, runstore.MaxTolerated)},
	} {
		old, repl := []byte(tc.old), []byte(tc.new)
		if !bytes.Contains(data, old) {
			t.Fatalf("fixture lacks the literal this test replaces (%s): %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, old, repl, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, repl)
		}
	}
	// The review-scope comparison (docs/task-governance T5.2) is closed as
	// well: its reason is one of a set the runner writes and a reader may
	// render, the paths are bounded the way the record's other bounded lists
	// are, and the block carries no key beyond those — so a record with a
	// reason a digest cannot render, or a path at a length the record never
	// holds, is refused rather than stored.
	for _, tc := range []struct{ name, old, new string }{
		{"a reason outside the set", `"why_not":"no-narrower-range"`, `"why_not":"because"`},
		{"a reason that is not text", `"why_not":"no-narrower-range"`, `"why_not":5`},
		{"the block with no applicable", `"applicable":false,`, ``},
		{"an applicable that is not a boolean", `"applicable":false`, `"applicable":"no"`},
		{"a key the block does not carry", `"outside":[`, `"mismatch":[`},
		{"a path that is not text", `"internal/runner/diffbase.go"`, `5`},
		{"a path longer than the bound", `"internal/runner/diffbase.go"`, `"` + strings.Repeat("x", runstore.MaxReviewScopePath+1) + `"`},
		{"more paths than the bound", `"implement_files":[`, `"implement_files":[` + strings.Repeat(`"a",`, runstore.MaxReviewScopeFiles)},
	} {
		old, repl := []byte(tc.old), []byte(tc.new)
		if !bytes.Contains(data, old) {
			t.Fatalf("fixture lacks the literal this test replaces (%s): %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, old, repl, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, repl)
		}
	}
	// The message channel's block (docs/run-messages, F13, F24, F25) is closed
	// the same way: whether the run accepts messages and the format it reads
	// are what a sender decides from, the flags and the stage are sets the
	// runner writes and a reader may render, and the block's own keys are the
	// ones a sender and `diagnose` read — so a value outside one of those
	// vocabularies, a number past the cap or a key the block does not carry is
	// a record no reader should have to render.
	for _, tc := range []struct{ name, old, new string }{
		{"a state outside the vocabulary", `"state":"missing"`, `"state":"lost"`},
		{"a stage rule 1 does not allow", `"stage":"implement"`, `"stage":"review"`},
		{"a number past the cap", `"seq":3,"state":"missing"`, `"seq":30,"state":"missing"`},
		{"a flag outside the set", `"flags":["now","wrap_up"]`, `"flags":["now","someday"]`},
		{"the block with no accepting", `"accepting":true,`, ``},
		{"the block with no format", `"accepting":true,"format":1,`, `"accepting":true,`},
		{"a key the entry does not carry", `"reason":"the text is 5000 bytes and the cap is 4096"`, `"urgency":"high"`},
	} {
		old, repl := []byte(tc.old), []byte(tc.new)
		if !bytes.Contains(data, old) {
			t.Fatalf("fixture lacks the literal this test replaces (%s): %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, old, repl, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, repl)
		}
	}
	without := rec
	without.Backlog = nil
	without.BacklogClosed = nil
	without.Tolerated = nil
	without.ReviewScope = nil
	without.Triage = nil
	without.Deferred = nil
	without.Messages = nil
	bare, err := json.Marshal(without)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bare, []byte(`"backlog"`)) || bytes.Contains(bare, []byte(`"backlog_closed"`)) ||
		bytes.Contains(bare, []byte(`"tolerated"`)) || bytes.Contains(bare, []byte(`"review_scope"`)) ||
		bytes.Contains(bare, []byte(`"triage"`)) || bytes.Contains(bare, []byte(`"deferred"`)) ||
		bytes.Contains(bare, []byte(`"messages"`)) {
		t.Fatalf("a run that filed, closed and tolerated nothing still writes the fields: %s", bare)
	}
	inst, err = jsonschema.UnmarshalJSON(bytes.NewReader(bare))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a record that filed, closed and tolerated nothing: %v\n%s", err, bare)
	}
}

// TestResultSchemaAcceptsTriage pins the result schema's `triage` and
// `deferred` properties (docs/post-review-triage, plan T-TR3, D1850): what the
// post-review triage decided, round by round, and the deferrals that took
// effect. result.schema.json is additionalProperties: false, so without the
// two properties every record the runner writes once the stage lands is one
// its own published schema rejects.
//
// The accepted case is marshalled from runstore.Record rather than written
// out, so it reads the Go fields' own json tags the way
// TestTaskSchemaAcceptsFollowUp does: renaming a tag or a schema property stops
// the two agreeing, and the drift would otherwise be silent, since no Go test
// reads this document.
//
// Mutation (drop the triage property, or rename the Go tag): the marshalled
// record is rejected as an unknown key and this test fails.
func TestResultSchemaAcceptsTriage(t *testing.T) {
	sch := compile(t, "result.schema.json")
	validate := func(r runstore.Record) error {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	validateLit := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(lit))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	head := `{"version":1,"run_id":"20261108-120000-abcd","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1,"started_at":"2026-11-08T12:00:00Z"`
	at := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	rec := runstore.Record{Version: 1, RunID: "20261108-120000-abcd", Status: runstore.StatusSucceeded,
		Stage: "writeback", Outcome: runstore.OutcomeReady, StartedAt: at}
	if err := validate(rec); err != nil {
		t.Fatalf("schema rejects a record carrying no triage block: %v", err)
	}
	// The constructors' nil answer for an empty input is what keeps the
	// fields omitted: a run that triaged nothing writes the record it always
	// wrote (F21), so the schema's version stays 1.
	rec.Triage = runstore.NewTriage(nil)
	rec.Deferred = runstore.NewDeferred(nil)
	if err := validate(rec); err != nil {
		t.Fatalf("schema rejects a record whose triage blocks are nil: %v", err)
	}
	rec.Triage = runstore.NewTriage([]runstore.TriageRound{
		{Ordinal: 1, Round: 1, Mode: rigor.Startup, Level: policy.LevelL2, Account: "team-a", Model: "claude-opus-5-5",
			Entries: []runstore.TriageEntry{
				{Index: 0, Key: "9f2a1c", Verdict: runstore.VerdictDefer, Reason: "doc drift, not the main path", Group: "docs", Source: runstore.TriageSourceAgent},
				{Index: 1, Key: "3b7e05", Verdict: runstore.VerdictBlock, Reason: "the build breaks on the new import", Source: runstore.TriageSourceAgent},
			}},
		// A round whose call failed keeps its round, its mode and its level,
		// carries no entries at all and says why the call bought no verdict
		// (D1846): the block is the run's log, so the failure is a fact in it
		// rather than a round that vanished, and the cause is the one line a
		// reader tells an expired credential from an answer that was refused
		// by. It is marshalled from the record and not written out here, so a
		// `cause` the schema does not carry is an unknown key this test
		// rejects.
		{Ordinal: 2, Round: 2, Mode: rigor.Pro, Level: policy.LevelL3, Failed: true, Cause: "Invalid API key · Fix external API key",
			Entries: []runstore.TriageEntry{}},
		// And the round the run did not ask at all, whose call the gateway would
		// have refused for the key the run does not hold: it carries a cause the
		// same way and stays out of `failed`, because nothing failed — the run
		// chose not to ask. Marshalled from the record like the failure above,
		// so a `skipped` the schema does not carry is an unknown key this test
		// rejects.
		{Ordinal: 3, Round: 3, Mode: rigor.Pro, Level: policy.LevelL2, Skipped: true, Cause: runstore.TriageCauseNoAccount,
			Entries: []runstore.TriageEntry{}},
	})
	rec.Deferred = runstore.NewDeferred([]runstore.DeferredFinding{
		{Key: "9f2a1c", Summary: "a long comment restates the function", Reason: "doc drift, not the main path", Group: "docs", Source: runstore.TriageSourceAgent},
		{Key: "5c1d20", Summary: "the retry loop has no backoff", Reason: "the mode's table tolerates this finding", Source: runstore.TriageSourceTable},
		{Key: "7d4e11", Summary: "the cache is never warmed", Reason: "the triage cap was reached", Source: runstore.TriageSourceCap},
		{Key: "1a9b3c", Summary: "the task did not ask for this file", Reason: "a person's commit", Source: runstore.TriageSourcePerson},
	})
	if err := validate(rec); err != nil {
		t.Fatalf("schema rejects the triage block the runner writes: %v", err)
	}
	// The two blocks are closed on the vocabularies runstore writes and on the
	// bounds its constructors apply, so a value outside one of them, a member
	// the block does not carry and a length the record never holds are all
	// refused rather than stored.
	for _, tc := range []struct{ name, lit string }{
		{"triage is not an object", `,"triage":[]`},
		{"triage with no rounds", `,"triage":{}`},
		{"an empty rounds list", `,"triage":{"rounds":[]}`},
		{"a round the run never numbered", `,"triage":{"rounds":[{"round":0,"mode":"pro","level":"l2","total":0,"entries":[]}]}`},
		{"a mode outside the vocabulary", `,"triage":{"rounds":[{"round":1,"mode":"paranoid","level":"l2","total":0,"entries":[]}]}`},
		{"a level outside the vocabulary", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l4","total":0,"entries":[]}]}`},
		{"an ordinal the run never counted", `,"triage":{"rounds":[{"ordinal":0,"round":1,"mode":"pro","level":"l2","total":0,"entries":[]}]}`},
		{"an ordinal that is not a number", `,"triage":{"rounds":[{"ordinal":"1","round":1,"mode":"pro","level":"l2","total":0,"entries":[]}]}`},
		{"a round with no entries list", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":0}]}`},
		{"a round with no total", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","entries":[]}]}`},
		{"a failed that is not a boolean", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","failed":"yes","total":0,"entries":[]}]}`},
		{"a skipped that is not a boolean", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","skipped":"yes","total":0,"entries":[]}]}`},
		{"an empty cause", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","failed":true,"cause":"","total":0,"entries":[]}]}`},
		{"a skip with an empty cause", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","skipped":true,"cause":"","total":0,"entries":[]}]}`},
		{"a cause longer than the bound", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","failed":true,"cause":"` + strings.Repeat("x", runstore.MaxTriageLine+1) + `","total":0,"entries":[]}]}`},
		{"a member the round does not carry", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","verdict":"defer","total":0,"entries":[]}]}`},
		{"more rounds than the bound", `,"triage":{"rounds":[` + strings.TrimSuffix(strings.Repeat(`{"round":1,"mode":"pro","level":"l2","total":0,"entries":[]},`, runstore.MaxTriageRounds+1), ",") + `]}`},
		{"an entry with no key", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"verdict":"defer","reason":"why","source":"agent"}]}]}`},
		{"an empty key", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"","verdict":"defer","reason":"why","source":"agent"}]}]}`},
		{"a verdict outside the two", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"k","verdict":"maybe","reason":"why","source":"agent"}]}]}`},
		{"a source outside the four", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"k","verdict":"defer","reason":"why","source":"judge"}]}]}`},
		{"an entry with no source", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"k","verdict":"defer","reason":"why"}]}]}`},
		{"an entry with no reason", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"k","verdict":"defer","source":"agent"}]}]}`},
		{"an empty reason", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"k","verdict":"defer","reason":"","source":"agent"}]}]}`},
		{"a reason longer than the bound", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"k","verdict":"defer","reason":"` + strings.Repeat("x", runstore.MaxTriageLine+1) + `","source":"agent"}]}]}`},
		{"a negative index", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":-1,"key":"k","verdict":"defer","reason":"why","source":"agent"}]}]}`},
		{"a member the entry does not carry", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":1,"entries":[{"index":0,"key":"k","verdict":"defer","reason":"why","source":"agent","file":"a.go"}]}]}`},
		{"more entries than the bound", `,"triage":{"rounds":[{"round":1,"mode":"pro","level":"l2","total":` + strconv.Itoa(runstore.MaxTriageEntries+1) + `,"entries":[` + strings.TrimSuffix(strings.Repeat(`{"index":0,"key":"k","verdict":"defer","reason":"why","source":"agent"},`, runstore.MaxTriageEntries+1), ",") + `]}]}`},
		{"deferred is not an object", `,"deferred":[]`},
		{"deferred with no findings", `,"deferred":{}`},
		{"an empty findings list", `,"deferred":{"findings":[],"total":0}`},
		{"a finding with no key", `,"deferred":{"findings":[{"summary":"s","reason":"why","source":"table"}],"total":1}`},
		{"a finding with no summary", `,"deferred":{"findings":[{"key":"k","reason":"why","source":"table"}],"total":1}`},
		{"a finding with no reason", `,"deferred":{"findings":[{"key":"k","summary":"s","source":"table"}],"total":1}`},
		{"a deferred source outside the four", `,"deferred":{"findings":[{"key":"k","summary":"s","reason":"why","source":"judge"}],"total":1}`},
		{"a summary longer than the bound", `,"deferred":{"findings":[{"key":"k","summary":"` + strings.Repeat("x", runstore.MaxToleratedTitle+1) + `","reason":"why","source":"table"}],"total":1}`},
		{"a total that is not a number", `,"deferred":{"findings":[{"key":"k","summary":"s","reason":"why","source":"table"}],"total":"1"}`},
		{"more findings than the bound", `,"deferred":{"findings":[` + strings.TrimSuffix(strings.Repeat(`{"key":"k","summary":"s","reason":"why","source":"table"},`, runstore.MaxDeferred+1), ",") + `],"total":1}`},
	} {
		if err := validateLit(head + tc.lit + `}`); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.lit)
		}
	}
	// The positive control: the same literal shape the refusals are built from
	// is accepted when every member is one the block may carry.
	good := head + `,"triage":{"rounds":[{"ordinal":1,"round":1,"mode":"pro","level":"l2","account":"team-a","model":"claude-opus-5-5","total":1,"entries":[{"index":0,"key":"9f2a1c","verdict":"defer","reason":"doc drift","group":"docs","source":"agent"}]}]}` +
		`,"deferred":{"findings":[{"key":"9f2a1c","summary":"a long comment","reason":"doc drift","group":"docs","source":"agent"}],"total":1}}`
	if err := validateLit(good); err != nil {
		t.Fatalf("schema rejects a well-formed triage block: %v\n%s", err, good)
	}
}

// TestTierAdversarialInSchema: the review entry's tier enum is the vocabulary
// internal/runstore writes — level 3's adversarial review included
// (docs/review-levels-ab-jobmax L4.1, D727) and the independent cloud review
// job's own display-only tier (docs/cloud-senior-review O4, D884) — and the
// entry carries the head the review read, bounded like the schema's other
// commit fields. A tier added to runstore and not here is a record the runner
// legally wrote and its own published schema refuses.
func TestTierAdversarialInSchema(t *testing.T) {
	sch := compile(t, "result.schema.json")
	head := strings.Repeat("a", 40)
	// The reviewer's model, in the shape the runner pins one: an ID a provider
	// or Anthropic serves, never a name a person reads (CLI 0.16.0).
	reviewModel := "claude-opus-5-5"
	rec := runstore.Record{
		Version: 1, RunID: "20261030-120000-abcd", Status: runstore.StatusSucceeded,
		Stage: "review",
		Reviews: []runstore.ReviewSummary{
			{Round: 3, Tier: runstore.TierFirst, Verdict: "ship", Bounce: 1},
			{Round: 3, Tier: runstore.TierSenior, Verdict: "ship", Head: head, Model: reviewModel, Effort: "high"},
			{Round: 3, Tier: runstore.TierAdversarial, Verdict: "ship", Head: head},
			{Round: 1, Tier: runstore.TierIndependent, Verdict: "changes", Head: head},
		},
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a record naming the adversarial or independent tier and its head: %v\n%s", err, data)
	}

	raw, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var reviews struct {
		Items struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"items"`
	}
	if err := json.Unmarshal(doc.Properties["reviews"], &reviews); err != nil {
		t.Fatal(err)
	}
	var tier struct {
		Enum []string `json:"enum"`
	}
	if err := json.Unmarshal(reviews.Items.Properties["tier"], &tier); err != nil {
		t.Fatal(err)
	}
	want := []string{runstore.TierFirst, runstore.TierSenior, runstore.TierAdversarial, runstore.TierIndependent}
	if !slices.Equal(tier.Enum, want) {
		t.Errorf("result.schema.json reviews tier enum %v != runstore's tiers %v", tier.Enum, want)
	}
	var headField struct {
		Type      string `json:"type"`
		MinLength int    `json:"minLength"`
	}
	if err := json.Unmarshal(reviews.Items.Properties["head"], &headField); err != nil {
		t.Fatal(err)
	}
	if headField.Type != "string" || headField.MinLength != 1 {
		t.Errorf("result.schema.json reviews head = %+v, want a string bounded at minLength 1 like the schema's other commit fields", headField)
	}
	// The reviewer's own two fields (CLI 0.16.0) are strings bounded like the
	// head beside them: an empty one would be a review that named no model or
	// no effort, which is the absent field, not an empty string.
	for _, name := range []string{"model", "effort"} {
		var field struct {
			Type      string `json:"type"`
			MinLength int    `json:"minLength"`
		}
		if err := json.Unmarshal(reviews.Items.Properties[name], &field); err != nil {
			t.Fatalf("result.schema.json reviews %s: %v", name, err)
		}
		if field.Type != "string" || field.MinLength != 1 {
			t.Errorf("result.schema.json reviews %s = %+v, want a string bounded at minLength 1 like the head beside it", name, field)
		}
	}
	modelLit := []byte(`"model":"` + reviewModel + `"`)
	if !bytes.Contains(data, modelLit) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, modelLit, []byte(`"model":""`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Error("schema accepts an empty review model")
	}
	lit := []byte(`"head":"` + head + `"`)
	if !bytes.Contains(data, lit) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	bad, err = jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, lit, []byte(`"head":""`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Error("schema accepts an empty review head")
	}
	bounce := []byte(`"bounce":1`)
	if !bytes.Contains(data, bounce) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	bad, err = jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, bounce, []byte(`"bounce":-1`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Error("schema accepts a review that followed a negative number of cheap loops")
	}
}

// TestSecurityEscalationInSchema: the record's security block is the
// escalation's own account of why a run's review got harder
// (docs/security-classification SC6, D1507, D1509), and its vocabulary is
// internal/runstore's and internal/orchestrator/sensitivity's: a moment the
// runner can write and the enum lacks is a result.json its own published
// schema refuses, and a value only the enum knows is a moment no run reaches.
// The three moments are the escalation's two seams and finalize's own reading
// of the run's whole diff, which is the one of them that can only leave a
// refusal (runstore.SecurityAtFinalize).
// The row's name is bounded exactly as the classifier bounds one, in both
// directions, so a name the runner legally recorded is never one its own
// schema calls too long.
func TestSecurityEscalationInSchema(t *testing.T) {
	sch := compile(t, "result.schema.json")
	// The longest name the classifier accepts, in the last category of its
	// vocabulary: the far end of the block's own bounds in one record.
	rec := runstore.Record{
		Version: 1, RunID: "20261108-000000-abcd", Status: runstore.StatusSucceeded, Stage: "finalize",
		Security: runstore.NewSecurityEscalation(runstore.SecurityAtFix,
			sensitivity.Pattern{Name: strings.Repeat("a", sensitivity.MaxPatternName), Match: "docs/**", Category: sensitivity.Artifacts}),
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a record carrying the escalation: %v\n%s", err, data)
	}
	raw, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties struct {
			Security struct {
				Properties struct {
					At       struct{ Enum []string } `json:"at"`
					Category struct{ Enum []string } `json:"category"`
					Pattern  struct {
						Type      string `json:"type"`
						MinLength int    `json:"minLength"`
						MaxLength int    `json:"maxLength"`
					} `json:"pattern"`
				} `json:"properties"`
			} `json:"security"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	sec := doc.Properties.Security.Properties
	if want := []string{runstore.SecurityAtImplement, runstore.SecurityAtFix, runstore.SecurityAtFinalize}; !slices.Equal(sec.At.Enum, want) {
		t.Errorf("result.schema.json security.at enum = %v, runstore's moments are %v", sec.At.Enum, want)
	}
	cats := make([]string, len(sensitivity.Categories))
	for i, c := range sensitivity.Categories {
		cats[i] = string(c)
	}
	if !slices.Equal(sec.Category.Enum, cats) {
		t.Errorf("result.schema.json security.category enum = %v, sensitivity.Categories = %v", sec.Category.Enum, cats)
	}
	if sec.Pattern.Type != "string" || sec.Pattern.MinLength != 1 || sec.Pattern.MaxLength != sensitivity.MaxPatternName {
		t.Errorf("result.schema.json security.pattern = %+v, want a string of 1 to sensitivity.MaxPatternName (%d)", sec.Pattern, sensitivity.MaxPatternName)
	}
	// The bound the comparison above copies has to be the one the schema
	// applies: a name one rune past it is a row the classifier refused and no
	// run can carry.
	long := []byte(`"pattern":"` + strings.Repeat("a", sensitivity.MaxPatternName) + `"`)
	if !bytes.Contains(data, long) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, long, []byte(`"pattern":"`+strings.Repeat("a", sensitivity.MaxPatternName+1)+`"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(bad); err == nil {
		t.Errorf("schema accepts a row name of %d runes, one past sensitivity.MaxPatternName", sensitivity.MaxPatternName+1)
	}
}

// TestResultSchemaAcceptsAnArtifactRunRecord: a mode: artifact run's record
// validates in both of its shapes — the success (outcome artifacts, stage
// render, a render object) and the failed render (outcome none, timed_out
// true) — and the schema rejects a render object that is not one (a
// command_sha256 that is not a hash, an unknown tree), and an outcome or a
// stage the artifact mode never writes.
//
// Mutation (drop "artifacts" from the outcome enum, or the render property, or
// the artifacts property's minItems, in schemas/result.schema.json): this test
// fails — the first two on the success record it marshals, the last on the
// present-but-empty array it builds.
func TestResultSchemaAcceptsAnArtifactRunRecord(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC)
	render := &runstore.RenderRecord{
		Command: "sh render.sh", CommandSHA256: strings.Repeat("a", 64), Tree: "working",
		ExitCode: 0, DurationS: 12.5, StartedAt: at.Format(time.RFC3339),
	}
	rec := runstore.Record{
		Version: 1, RunID: "20261015-100000-abcd", Repo: "acme/app", Workflow: "app",
		Status: runstore.StatusSucceeded, Stage: "render", Outcome: runstore.OutcomeArtifacts,
		StartedAt: at, Render: render,
		Inputs: []runstore.InputFile{{Name: "shot.png", Bytes: 2048, SHA256: strings.Repeat("b", 64)}},
		Artifacts: []runstore.ArtifactFile{{Name: "sizzle.png", Bytes: 6, SHA256: strings.Repeat("b", 64),
			ContentType: "image/png", Probe: &runstore.ProbeResult{Ran: true, ExitCode: 0}}},
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a succeeded artifact run: %v\n%s", err, data)
	}
	// A present-but-empty artifacts array is refused: the field is ABSENT when
	// a run delivered none (it is omitempty on the record, and a run whose
	// globs matched nothing fails before it stages anything), so a reader that
	// finds the key knows there is at least one entry to read and does not
	// have to fold "no artifacts" and "an empty list of them" together.
	empty := map[string]any{}
	if err := json.Unmarshal(data, &empty); err != nil {
		t.Fatal(err)
	}
	empty["artifacts"] = []any{}
	raw, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw)); err != nil {
		t.Fatal(err)
	} else if err := sch.Validate(inst); err == nil {
		t.Fatalf("schema accepts an empty artifacts array; the field is absent when there are none: %s", raw)
	}
	timedOut := *render
	timedOut.TimedOut, timedOut.ExitCode = true, -1
	rec.Status, rec.Outcome, rec.Stage = runstore.StatusFailed, runstore.OutcomeNone, "render"
	rec.Render = &timedOut
	data, err = json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if inst, err = jsonschema.UnmarshalJSON(bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a timed-out artifact run: %v\n%s", err, data)
	}
	// The render object is closed and its hash is a hash: a hand-edited
	// result.json cannot smuggle a free-form command_sha256 into the one
	// field a reviewer is meant to be able to recompute. The artifact
	// entries and their probes are closed the same way, and an entry
	// without a name, a size or a hash is not an artifact a reader could
	// verify what it downloads against.
	for _, tc := range []struct{ name, old, new string }{
		{"bad hash", strings.Repeat("a", 64), "not-a-hash"},
		{"bad tree", `"tree":"working"`, `"tree":"head"`},
		{"unknown key", `"exit_code":-1`, `"exit_code":-1,"extra":1`},
		{"negative input size", `"bytes":2048`, `"bytes":-1`},
		{"input without a hash", `"sha256":"` + strings.Repeat("b", 64) + `"`, `"sha256":"abc"`},
		{"artifact without a name", `"name":"sizzle.png"`, `"nope":"sizzle.png"`},
		{"artifact unknown key", `"bytes":6`, `"bytes":6,"extra":1`},
		{"artifact bad content type", `"content_type":"image/png"`, `"content_type":7`},
		{"probe with no exit code", `"probe":{"ran":true,"exit_code":0}`, `"probe":{"ran":true}`},
		{"probe that is not a probe", `"exit_code":0`, `"exit_code":"zero"`},
	} {
		raw := strings.Replace(string(data), tc.old, tc.new, 1)
		if raw == string(data) {
			t.Fatalf("%s: fixture lacks %s", tc.name, tc.old)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(raw)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, raw)
		}
	}
}

// TestResultSchemaStatesTheNoProbeVerdict is Review Focus 6's schema half for
// the probe: a record this runner writes carries a probe verdict for every
// artifact it uploaded, and a recipe that asked for no probe records
// {ran: false, exit_code: -1} rather than leaving the key out — "no probe
// ran" is stated in the record, not inferred from a field that is not there
// (plan Task 5). The schema says the same thing in the one place it can
// enforce it: a verdict that did not run must carry the -1 that marks it, so
// a record — hand-edited, or written by something that got this wrong — can
// never read as a probe that ran and passed with exit code 0.
//
// The key itself stays out of the item's required list, and the description
// says why: a record written before the probe step existed carries none, the
// same reason the artifacts array is optional at the record level. What is
// required is the shape of a verdict that IS there.
//
// Mutation (drop the allOf from the schema's probe object, or set its const
// to 0): this test fails on the {ran: false, exit_code: 0} document it
// builds, which the schema then accepts.
func TestResultSchemaStatesTheNoProbeVerdict(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 16, 10, 0, 0, 0, time.UTC)
	rec := runstore.Record{
		Version: 1, RunID: "20261016-100000-abcd", Repo: "acme/app", Workflow: "app",
		Status: runstore.StatusSucceeded, Stage: "writeback", Outcome: runstore.OutcomeArtifacts,
		StartedAt: at,
		Artifacts: []runstore.ArtifactFile{{
			Name: "sizzle.png", Bytes: 6, SHA256: strings.Repeat("b", 64), ContentType: "image/png",
			Probe: &runstore.ProbeResult{Ran: false, ExitCode: -1},
		}},
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"probe":{"ran":false,"exit_code":-1}`) {
		t.Fatalf("the record does not carry the no-probe verdict this test is about: %s", data)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a no-probe verdict: %v\n%s", err, data)
	}
	// The same artifact with the exit code a PASSING probe would have: the
	// schema must refuse it, because a reader cannot tell the two apart
	// otherwise and the whole point of the -1 is that it is not 0.
	raw := strings.Replace(string(data), `"exit_code":-1`, `"exit_code":0`, 1)
	inst, err = jsonschema.UnmarshalJSON(bytes.NewReader([]byte(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err == nil {
		t.Fatalf("the schema accepts a probe that did not run with a passing exit code: %s", raw)
	}
	// A verdict that ran is unconstrained on the far side: a probe killed by
	// its deadline is {ran: true, exit_code: -1}, which is also what
	// procgroup reports for a signalled process.
	raw = strings.Replace(string(data), `"ran":false,"exit_code":-1`, `"ran":true,"exit_code":-1`, 1)
	inst, err = jsonschema.UnmarshalJSON(bytes.NewReader([]byte(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a probe that ran and was killed: %v\n%s", err, raw)
	}
}

// TestResultSchemaAcceptsARecordWithoutArtifacts is Review Focus 8's schema
// half: a result.json written before this change validates without an
// artifacts key at all, so an old record is never refused for a field that
// did not exist when it was written, and the new field is not in the
// schema's required list.
//
// Mutation (add artifacts to the schema's required list): this test fails,
// the schema refusing the pre-change record.
func TestResultSchemaAcceptsARecordWithoutArtifacts(t *testing.T) {
	sch := compile(t, "result.schema.json")
	const pre = `{
	  "version": 1,
	  "run_id": "20260926-221530-abcd",
	  "repo": "acme/app",
	  "workflow": "app",
	  "status": "succeeded",
	  "stage": "writeback",
	  "outcome": "ready",
	  "branch": "fugaro/add-a-feature",
	  "head_sha": "abcdef1234567",
	  "cost_usd": 4.12,
	  "started_at": "2026-09-26T22:15:30Z"
	}`
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(pre))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a pre-change record: %v", err)
	}
	var rec runstore.Record
	if err := json.Unmarshal([]byte(pre), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Artifacts != nil || rec.Render != nil {
		t.Fatalf("a pre-change record gained fields: %+v", rec)
	}
}

// TestResultSchemaOAuthAccount: a record naming a Claude OAuth account
// (docs/named-oauth-tokens/spec.md) validates; a non-string value (what a
// hand-edited or corrupt result.json could carry) does not. config.
// ClaudeAccount's name regex (plan Task 1) has not landed on this branch, so
// the schema only bounds the length, not the charset; this test (and the
// property itself) is the thing to tighten once Task 1's
// ClaudeAccountNameRE exists.
func TestResultSchemaOAuthAccount(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 9, 10, 0, 0, 0, time.UTC)
	rec := runstore.Record{Version: 1, RunID: "20261009-100000-abcd", Repo: "acme/app",
		Status: runstore.StatusRunning, Stage: "implement", StartedAt: at, OAuthAccount: "acme-personal"}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a record with a named oauth_account: %v\n%s", err, data)
	}
	bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"oauth_account":"acme-personal"`), []byte(`"oauth_account":5`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"oauth_account":"acme-personal"`)) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	if err := sch.Validate(bad); err == nil {
		t.Fatal("schema accepts a non-string oauth_account")
	}
	// The bound: a record's account name is data the runner wrote and the
	// display sanitises it, so the schema is lenient (a string) but bounded:
	// 64 runes are accepted, 65 are refused.
	for _, tc := range []struct {
		n    int
		want bool
	}{{64, true}, {65, false}} {
		long, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"oauth_account":"acme-personal"`), []byte(`"oauth_account":"`+strings.Repeat("a", tc.n)+`"`), 1)))
		if err != nil {
			t.Fatal(err)
		}
		if got := sch.Validate(long) == nil; got != tc.want {
			t.Errorf("oauth_account of %d runes: schema accepts = %v, want %v", tc.n, got, tc.want)
		}
	}
}

// TestResultSchemaStageCallsAndAgents pins the schema half of the record's
// two stage counters (docs/task-governance constraint G5): both are optional
// non-negative integers, and absent stays distinct from zero.
func TestResultSchemaStageCallsAndAgents(t *testing.T) {
	sch := compile(t, "result.schema.json")
	validate := func(stage string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(
			`{"version":1,"run_id":"20261026-100000-abcd","status":"running","stage":"implement",` +
				`"outcome":"none","cost_usd":0,"started_at":"2026-10-26T10:00:00Z","stages":[` + stage + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	const head = `{"name":"implement","started_at":"2026-10-26T10:00:00Z","duration_s":61`
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"both counts", head + `,"calls":12,"agents":2}`},
		{"neither count", head + `}`},
		{"zero is a count", head + `,"calls":0,"agents":0}`},
		{"a repeats count", head + `,"repeats":5}`},
		{"zero repeats", head + `,"repeats":0}`},
		{"listed skills alone", head + `,"skills":{"listed":["go-style"]}}`},
		{"loaded and missing skills", head + `,"skills":{"listed":["a","p:b"],"loaded":["a"],"missing":["p:b"]}}`},
	} {
		if err := validate(tc.stage); err != nil {
			t.Errorf("schema rejects a stage with %s: %v", tc.name, err)
		}
	}
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"negative calls", head + `,"calls":-1}`},
		{"negative agents", head + `,"agents":-1}`},
		{"fractional calls", head + `,"calls":1.5}`},
		{"string agents", head + `,"agents":"2"}`},
		{"negative repeats", head + `,"repeats":-1}`},
		{"fractional repeats", head + `,"repeats":4.5}`},
		{"skills with no list", head + `,"skills":{"loaded":["a"]}}`},
		{"an unknown skills member", head + `,"skills":{"listed":["a"],"extra":[]}}`},
		// The count is all a stage keeps of a repeated command (task-governance
		// T1.4): a command can carry a token or a path, so there is no field a
		// command string could be written into.
		{"a command string", head + `,"command":"go test ./..."}`},
	} {
		if err := validate(tc.stage); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.stage)
		}
	}
}

// TestResultSchemaStageCredential pins the schema half of the record's one
// per-stage credential (docs/mixed-credentials/spec.md §5, P12): the value
// is the closed set the design's contract names — "oauth" for a stage a
// stage-scoped Claude OAuth account served — and the field is optional, so a
// record whose stages all ran on the run's own credential carries none.
func TestResultSchemaStageCredential(t *testing.T) {
	sch := compile(t, "result.schema.json")
	validate := func(stage string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(
			`{"version":1,"run_id":"20261105-100000-abcd","status":"running","stage":"review",` +
				`"outcome":"none","cost_usd":0,"started_at":"2026-11-05T10:00:00Z","stages":[` + stage + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	const head = `{"name":"review","started_at":"2026-11-05T10:00:00Z","duration_s":42`
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"the account's stage", head + `,"credential":"oauth","model_usd":0.42,"model_notional_usd":0.42}`},
		{"no credential", head + `,"model_usd":0.04}`},
	} {
		if err := validate(tc.stage); err != nil {
			t.Errorf("schema rejects a stage with %s: %v", tc.name, err)
		}
	}
	// A value outside the closed set is refused rather than kept: the field
	// says which credential served the stage, and a word nobody defined would
	// be a reader's guess.
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"a credential nobody defined", head + `,"credential":"api-key"}`},
		{"an empty credential", head + `,"credential":""}`},
		{"a non-string credential", head + `,"credential":5}`},
	} {
		if err := validate(tc.stage); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.stage)
		}
	}
}

// TestResultSchemaStageRound pins the schema half of the round a per-round
// stage's attempt served, of the level that round belongs to and of the
// triage round's own ordinal (docs/triage.md, D1846, D1847, D727): every
// member is optional — every stage but the triage judge's, and every record
// written before they existed, carries none of them — and where they are there
// they are values the triage block's own `round`, `level` and `ordinal` could
// carry, so the report can pair a row with its round's failure by a key
// instead of by position. The ordinal is the key: the round and the level
// beside it are a description, because both halves repeat — two levels of one
// run both number a round 1, and a bounce numbers a level's rounds from 1
// again.
func TestResultSchemaStageRound(t *testing.T) {
	sch := compile(t, "result.schema.json")
	validate := func(stage string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(
			`{"version":1,"run_id":"20261116-100000-abcd","status":"running","stage":"review",` +
				`"outcome":"none","cost_usd":0,"started_at":"2026-11-16T10:00:00Z","stages":[` + stage + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	const head = `{"name":"triage","started_at":"2026-11-16T10:00:00Z","duration_s":1`
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"the round the judge weighed", head + `,"round":2}`},
		{"the first round", head + `,"round":1}`},
		{"no round at all", head + `}`},
		{"the pair of a level 2 round 1", head + `,"round":1,"level":"l2"}`},
		{"the pair of a level 1 round 1", head + `,"round":1,"level":"l1"}`},
		{"the level alone", head + `,"level":"l3"}`},
		{"the ordinal of a row", head + `,"ordinal":3}`},
		{"the ordinal with the round and level it describes", head + `,"ordinal":3,"round":1,"level":"l1"}`},
	} {
		if err := validate(tc.stage); err != nil {
			t.Errorf("schema rejects a stage with %s: %v", tc.name, err)
		}
	}
	for _, tc := range []struct {
		name  string
		stage string
	}{
		{"round zero", head + `,"round":0}`},
		{"a negative round", head + `,"round":-1}`},
		{"a fractional round", head + `,"round":1.5}`},
		{"a round as a string", head + `,"round":"2"}`},
		{"a level nobody defined", head + `,"round":1,"level":"l4"}`},
		{"a level in another spelling", head + `,"round":1,"level":"level 2"}`},
		{"a level as a number", head + `,"round":1,"level":2}`},
		{"an empty level", head + `,"round":1,"level":""}`},
		{"ordinal zero", head + `,"ordinal":0}`},
		{"a negative ordinal", head + `,"ordinal":-1}`},
		{"a fractional ordinal", head + `,"ordinal":1.5}`},
		{"an ordinal as a string", head + `,"ordinal":"2"}`},
	} {
		if err := validate(tc.stage); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.stage)
		}
	}
}

func TestResultSchemaImageBlock(t *testing.T) {
	sch := compile(t, "result.schema.json")
	base := `{"version":1,"run_id":"20260927-100000-abcd","status":"running","stage":"bootstrap","outcome":"none","cost_usd":0,"started_at":"2026-09-27T10:00:00Z"`
	check := func(image string, ok bool) {
		t.Helper()
		doc := base
		if image != "" {
			doc += `,"image":` + image
		}
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(doc + "}"))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); (err == nil) != ok {
			t.Errorf("image %s: valid = %v, want %v (%v)", image, err == nil, ok, err)
		}
	}
	check(``, true)
	check(`{"baked_commit":"abc123"}`, true)
	check(`{"baked_commit":"abc123","built_at":"2026-09-28T10:00:00Z"}`, true)
	check(`{"built_at":"2026-09-28T10:00:00Z"}`, false)
	check(`{"baked_commit":""}`, false)
	check(`{"baked_commit":"abc123","built_at":5}`, false)
	check(`{"baked_commit":"abc123","commits_behind":3}`, false)

	// What the runner writes validates.
	at := time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)
	data, err := json.Marshal(runstore.Record{Version: 1, RunID: "20260927-100000-abcd", Status: runstore.StatusRunning, Stage: "bootstrap",
		Outcome: runstore.OutcomeNone, StartedAt: at, Image: &runstore.ImageInfo{BuiltAt: &at, BakedCommit: "abc123"}})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a runner record with an image block: %v\n%s", err, data)
	}
}

// TestFugaroSchemaReservesTheSameEnv keeps the schema's reserved secret
// variables in step with config.ReservedEnv.
func TestFugaroSchemaReservesTheSameEnv(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	doc := func(env string) []byte {
		return []byte("version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  server:\n" +
			"    commands: { build: make, test: make test }\n    secrets: [{ name: tok, env: " + env + " }]\n")
	}
	if err := sch.Validate(yamlInstance(t, doc("NPM_TOKEN"))); err != nil {
		t.Fatalf("schema rejects an ordinary secret variable: %v", err)
	}
	var envs []string
	envs = append(envs, config.ReservedEnvNames...)
	for _, p := range config.ReservedEnvPrefixes {
		envs = append(envs, p+"X")
	}
	for _, env := range envs {
		if !config.ReservedEnv(env) {
			t.Fatalf("config.ReservedEnv(%q) = false", env)
		}
		if err := sch.Validate(yamlInstance(t, doc(env))); err == nil {
			t.Errorf("schema accepts the reserved secret variable %s", env)
		}
	}
}

// TestProjectLayerSchemaReservesTheSameEnv keeps the project layer's copy of
// the reserved secret variables in step with config.ReservedEnv, as
// TestFugaroSchemaReservesTheSameEnv keeps fugaro.schema.json's.
func TestProjectLayerSchemaReservesTheSameEnv(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	doc := func(env string) []byte {
		return []byte("version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n" +
			"    commands: { build: make, test: make test }\n    secrets: [{ name: tok, env: " + env + " }]\n")
	}
	if err := sch.Validate(yamlInstance(t, doc("NPM_TOKEN"))); err != nil {
		t.Fatalf("schema rejects an ordinary secret variable: %v", err)
	}
	envs := slices.Clone(config.ReservedEnvNames)
	for _, p := range config.ReservedEnvPrefixes {
		envs = append(envs, p+"X")
	}
	for _, env := range envs {
		if err := sch.Validate(yamlInstance(t, doc(env))); err == nil {
			t.Errorf("schema accepts the reserved secret variable %s", env)
		}
	}
}

// TestFugaroSchemaReservesTheSameSecretNames keeps the schema's reserved
// secret names equal to config.ReservedSecrets, and its providers equal to
// config.Providers.
func TestFugaroSchemaReservesTheSameSecretNames(t *testing.T) {
	data, err := os.ReadFile("fugaro.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	at := func(v any, path ...string) any {
		for _, k := range path {
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("schema has no %v", path)
			}
			v = m[k]
		}
		return v
	}
	strs := func(v any) []string {
		var out []string
		for _, x := range v.([]any) {
			out = append(out, x.(string))
		}
		slices.Sort(out)
		return out
	}
	wf := at(doc, "$defs", "workflow")
	// secrets[].name's "not" clause now reserves two shapes: the platform's
	// fixed names (an enum, unchanged) and the whole claude-oauth-token-
	// prefix, config.ClaudeOAuthTokenPrefix's namespace (a pattern, added
	// alongside config.Validate's own refusal of it as a workflow secret —
	// a schema/parser pair, kept aligned the same way the enum already is).
	notClause, ok := at(wf, "properties", "secrets", "items", "properties", "name", "not").(map[string]any)
	if !ok {
		t.Fatalf("schema's secrets[].name.not is not an object: %v", at(wf, "properties", "secrets", "items", "properties", "name", "not"))
	}
	anyOf, ok := notClause["anyOf"].([]any)
	if !ok {
		t.Fatalf("schema's secrets[].name.not has no anyOf: %v", notClause)
	}
	var names []string
	var prefix string
	for _, c := range anyOf {
		m, ok := c.(map[string]any)
		if !ok {
			t.Fatalf("anyOf entry is not an object: %v", c)
		}
		if e, ok := m["enum"]; ok {
			names = strs(e)
		}
		if p, ok := m["pattern"].(string); ok {
			prefix = p
		}
	}
	if want := slices.Sorted(maps.Keys(config.ReservedSecrets)); !slices.Equal(names, want) {
		t.Errorf("schema reserves secret names %v, config.ReservedSecrets has %v", names, want)
	}
	if want := "^" + config.ClaudeOAuthTokenPrefix; prefix != want {
		t.Errorf("schema reserves the claude-oauth-token- prefix as %q, want %q (config.ClaudeOAuthTokenPrefix)", prefix, want)
	}
	providers := strs(at(doc, "properties", "git", "properties", "provider", "enum"))
	if want := slices.Sorted(slices.Values(config.Providers)); !slices.Equal(providers, want) {
		t.Errorf("schema providers %v, config.Providers %v", providers, want)
	}
}

// The schema judges max_age as fugaro does for 0 in its every form (the
// string "0" included, which turns the age trigger off) and for malformed
// values. Other Go durations fugaro reads, such as 90m or 1.5h, are left
// out: the schema asks for days or hours first, and the 1h to 90d bounds
// are fugaro's to check.
func TestFugaroSchemaMaxAgeAgreesWithGo(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	const base = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  web:\n    commands: { build: npm run build, test: npm test }\n    rebuild: { max_age: "
	for _, v := range []string{`0`, `"0"`, `0d`, `0s`, `0m`, `0h`, `0h0m`, `"00"`, `1h`, `14d`, `1d12h`, `90d`,
		`soon`, `""`, `-1h`, `2d-5h`, `"0x"`, `1`, `0d-0h`} {
		doc := []byte(base + v + " }\n")
		_, problems := config.Parse(doc)
		goOK := len(problems) == 0
		schemaOK := sch.Validate(yamlInstance(t, doc)) == nil
		if goOK != schemaOK {
			t.Errorf("max_age: %s: fugaro accepts it: %v, the schema: %v (%v)", v, goOK, schemaOK, problems)
		}
	}
}

// TestResultSchemaFollowUp: a follow-up's record, and every run's
// pushed_head, validate; a session that is neither resumed nor fresh doesn't.
func TestResultSchemaFollowUp(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	rec := runstore.Record{
		Version: 1, RunID: "20260930-100000-abcd", Status: runstore.StatusRunning, Stage: "bootstrap", Outcome: runstore.OutcomeNone,
		Branch: "fugaro/20260929-100000-0a1b", PR: &runstore.PRRef{Number: 12, URL: "https://example.invalid/pr/12"},
		PushedHead: "0123456789abcdef0123456789abcdef01234567", StartedAt: at,
		FollowUp: &runstore.FollowUp{
			PR: 12, PreviousRun: "20260929-100000-0a1b", StartSHA: "0123456789abcdef0123456789abcdef01234567",
			Session: "resumed", SessionNote: "resumed", Comments: 2,
			Authors: map[string]int{"Ada": 2}, UntrustedAuthors: []string{"mallory"}, UntrustedAuthorCount: 1, Omitted: map[string]int{"self": 1},
			AuthorReasons: map[string][]string{"Ada": {"listed", "fugaro_role", "write_access", "default_reviewer"}},
			AuthorLinks:   map[string]string{"Ada": runstore.LinkNotLinked}, TrustNotes: []string{"a note"},
			PersonCommits: []string{}, PersonCommitsUnsure: true,
		},
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a follow-up record: %v\n%s", err, data)
	}
	// A minimal follow_up (what bootstrap saves first) validates too.
	first := rec
	first.PushedHead, first.FollowUp = "", &runstore.FollowUp{PR: 12, PreviousRun: "20260929-100000-0a1b"}
	minimal, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if inst, err = jsonschema.UnmarshalJSON(bytes.NewReader(minimal)); err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a minimal follow_up: %v\n%s", err, minimal)
	}
	// An empty list is written, since an absent one means unknown.
	if !bytes.Contains(data, []byte(`"person_commits":[]`)) || bytes.Contains(minimal, []byte("person_commits")) {
		t.Fatalf("person_commits: empty and absent are not told apart:\n%s\n%s", data, minimal)
	}
	for list, ok := range map[string]bool{`["0123456789abcdef0123456789abcdef01234567"]`: true, `["0123456"]`: false} {
		named := bytes.Replace(data, []byte(`"person_commits":[]`), []byte(`"person_commits":`+list), 1)
		if inst, err = jsonschema.UnmarshalJSON(bytes.NewReader(named)); err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); (err == nil) != ok {
			t.Fatalf("person_commits %s: %v, want accepted %v", list, err, ok)
		}
	}
	bad := bytes.Replace(data, []byte(`"session":"resumed"`), []byte(`"session":"maybe"`), 1)
	if bytes.Equal(bad, data) {
		t.Fatalf("no session in %s", data)
	}
	if inst, err = jsonschema.UnmarshalJSON(bytes.NewReader(bad)); err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err == nil {
		t.Fatal(`schema accepts "session": "maybe"`)
	}
}

// TestFugaroSchemaTrustedAgreesWithGo: the schema and fugaro agree on
// followup.trusted, except for the cases listed in looser, which JSON
// Schema can't check: it sees the YAML-resolved value, not its text, so a
// number written with leading zeros, in hex or as a float, and a number
// and a string of the same digits in one list, look valid to it. fugaro
// (config.Parse) is the authority and refuses them.
func TestFugaroSchemaTrustedAgreesWithGo(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	doc := func(provider, trusted string) []byte {
		return []byte("version: 1\nproject: aurora\ngit: { provider: " + provider + " }\nworkflows:\n  web:\n    commands: { build: npm run build, test: npm test }\nfollowup:\n  trusted: " + trusted + "\n")
	}
	looser := map[string]bool{
		"github " + `[01234567]`:           true,
		"github " + `[0x10]`:               true,
		"github " + `[1e3]`:                true,
		"github " + `[1.0]`:                true,
		"github " + `[1234567, "1234567"]`: true,
		// 10^20 has 21 digits; the schema's bound is 10^20 so that 20
		// nines, which decode to 10^20 as a float, pass.
		"github " + `[100000000000000000000]`: true,
	}
	cases := []struct{ provider, trusted string }{
		{"github", `[]`}, {"github", `null`}, {"github", `[1234567]`}, {"github", `["1234567"]`},
		{"github", `[99999999999999999999]`}, {"github", `[100000000000000000000]`}, {"github", `["99999999999999999999"]`}, {"github", `["123456789012345678901"]`},
		{"github", `["01234567"]`}, {"github", `[01234567]`}, {"github", `[0]`}, {"github", `[-1]`}, {"github", `[0x10]`},
		{"github", `[1e3]`}, {"github", `[1.0]`}, {"github", `["octocat"]`}, {"github", `[""]`},
		{"github", `["1234567", "1234567"]`}, {"github", `[1234567, "1234567"]`},
		{"bitbucket", `["557058:00000000-0000-0000-0000-000000000001"]`}, {"bitbucket", `["0123456789abcdef01234567"]`},
		{"bitbucket", `["{00000000-0000-0000-0000-000000000001}"]`}, {"bitbucket", `["0123456789ABCDEF01234567"]`},
		{"bitbucket", `["someone"]`}, {"bitbucket", `[1234567]`},
	}
	for _, c := range cases {
		d := doc(c.provider, c.trusted)
		_, problems := config.Parse(d)
		goOK := len(problems) == 0
		schemaOK := sch.Validate(yamlInstance(t, d)) == nil
		key := c.provider + " " + c.trusted
		switch {
		case looser[key] && (goOK || !schemaOK):
			t.Errorf("%s: a known difference changed: fugaro accepts it: %v, the schema: %v", key, goOK, schemaOK)
		case !looser[key] && goOK != schemaOK:
			t.Errorf("%s: fugaro accepts it: %v, the schema: %v (%v)", key, goOK, schemaOK, problems)
		}
	}
}

func TestResultSchemaHalted(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	cost := runstore.NewCost(4.12, 0.38, runstore.BasisAPIList)
	cost.ModelSource, cost.ModelBy, cost.Unreconciled, cost.UsageUnparsed = "gateway", map[string]float64{"claude-a": 4.12}, 0.5, 1
	cost.RouteBy, cost.ReportedUSD = map[string]float64{"openrouter": 1.5}, 1.4
	check := func(reason runstore.HaltReason) error {
		rec := runstore.Record{
			Version: 1, RunID: "20260930-100000-abcd", Status: runstore.StatusHalted, Stage: "implement", Outcome: runstore.OutcomeDraft,
			Reason: "halted: " + string(reason), CostUSD: 4.12, Cost: &cost, StartedAt: at,
			Halt: &runstore.Halt{Reason: reason, Scope: "run", At: at, Detail: "d"},
		}
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	for _, r := range []runstore.HaltReason{
		runstore.HaltKillSwitch, runstore.HaltRunCap, runstore.HaltRepoDailyCap, runstore.HaltGlobalDailyCap,
		runstore.HaltNoCap, runstore.HaltTokenCap, runstore.HaltBudgetUnavailable, runstore.HaltBudgetTokenExpired,
		runstore.HaltNoCredential, runstore.HaltCredsRulesDenied,
		runstore.HaltStageBudget, runstore.HaltReviewRatio, runstore.HaltFanout,
		runstore.HaltReviewScope, runstore.HaltExpectedExceeded, runstore.HaltOwnerDecision,
	} {
		if err := check(r); err != nil {
			t.Errorf("schema rejects halt reason %q: %v", r, err)
		}
	}
	if err := check("other"); err == nil {
		t.Error(`schema accepts halt reason "other"`)
	}
}

// TestResultSchemaOwnerDecisions: the pair a run that stopped waiting on its
// owner leaves (OD1) validates — the decisions the run left (`owner_decisions`)
// with their total, the ruling a follow-up works from (`owner_ruled`), and the
// decisions that ruling answered (`owner_ruled_decisions`, which is what carries
// it on from follow-up to follow-up) — and the schema refuses the shapes that
// would let a reader render something the runner did not write: an unknown key
// inside a decision, a decision with no sentence, a sentence past
// runstore.MaxOwnerDecisionText, more decisions than the cap, and a total that
// is not a count. A record with nothing pending writes no key at all, and the
// empty block is refused too: absent is the fact "this run is not waiting on
// anything", which an empty block would blur.
func TestResultSchemaOwnerDecisions(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 11, 7, 10, 0, 0, 0, time.UTC)
	rec := func(od, answered *runstore.OwnerDecisions, ruled string) runstore.Record {
		return runstore.Record{
			Version: 1, RunID: "20261107-100000-abcd", Status: runstore.StatusHalted, Stage: "review", Outcome: runstore.OutcomeDraft,
			Reason: "review is waiting on 1 owner decision", CostUSD: 1, StartedAt: at,
			Halt:                &runstore.Halt{Reason: runstore.HaltOwnerDecision, Scope: "run", At: at, Detail: "review is waiting on 1 owner decision"},
			OwnerDecisions:      od,
			OwnerRuled:          ruled,
			OwnerRuledDecisions: answered,
		}
	}
	validate := func(t *testing.T, r runstore.Record) error {
		t.Helper()
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	good := runstore.NewOwnerDecisions([]runstore.OwnerDecision{
		{File: "LICENSE.md", Summary: "the licence text needs counsel's clearance"},
		{Summary: "the approval flow is a product decision"},
	})
	// A ruled follow-up whose reviewers accepted the ruling left no decisions of
	// its own: the ruling and what it answered are the record's whole account of
	// the owner's answer, and the run after it reads them from here.
	if err := validate(t, rec(nil, good, "Counsel cleared it.")); err != nil {
		t.Errorf("schema rejects the pair a ruled run works from: %v", err)
	}
	// A ruled run may leave new decisions of its own beside the pair.
	if err := validate(t, rec(good, good, "Counsel cleared it.")); err != nil {
		t.Errorf("schema rejects a ruled run that left decisions of its own: %v", err)
	}
	if err := validate(t, rec(good, nil, "")); err != nil {
		t.Errorf("schema rejects the run's own block: %v", err)
	}
	bad := map[string]*runstore.OwnerDecisions{
		"no sentence":   {Decisions: []runstore.OwnerDecision{{File: "a.go"}}, Total: 1},
		"no decisions":  {Decisions: []runstore.OwnerDecision{}, Total: 1},
		"over the cap":  {Decisions: good.Decisions, Total: 1},
		"long sentence": {Decisions: []runstore.OwnerDecision{{Summary: strings.Repeat("x", runstore.MaxOwnerDecisionText+1)}}, Total: 1},
	}
	bad["over the cap"].Decisions = make([]runstore.OwnerDecision, runstore.MaxOwnerDecisions+1)
	for i := range bad["over the cap"].Decisions {
		bad["over the cap"].Decisions[i] = runstore.OwnerDecision{Summary: "s"}
	}
	for name, od := range bad {
		if err := validate(t, rec(od, nil, "")); err == nil {
			t.Errorf("schema accepts %s", name)
		}
		if err := validate(t, rec(nil, od, "Counsel cleared it.")); err == nil {
			t.Errorf("schema accepts %s as the decisions a ruling answered", name)
		}
	}
	// A ruling with no block beside it is a follow-up that answered a run this
	// record does not describe as waiting: legal on its own, and the field is
	// the text only.
	if err := validate(t, rec(nil, nil, "Counsel cleared it.")); err != nil {
		t.Errorf("schema rejects a ruling with no decisions: %v", err)
	}
	// The rulings behind the newest one, each with the decisions it answered
	// (owner_ruled_earlier): what a follow-up carrying a new ruling keeps, so
	// that a question the owner settled two rulings ago is not raised and halted
	// on again. An entry is the pair above under the same rules, and the schema
	// refuses what a reader could render from it that the runner never wrote.
	withChain := func(rs []runstore.OwnerRuling) runstore.Record {
		r := rec(nil, good, "Counsel cleared it.")
		r.OwnerRuledEarlier = rs
		return r
	}
	if err := validate(t, withChain([]runstore.OwnerRuling{{Ruling: "Keep the MIT text.", Decisions: good}})); err != nil {
		t.Errorf("schema rejects the rulings behind the newest one: %v", err)
	}
	over := make([]runstore.OwnerRuling, runstore.MaxOwnerRulings+1)
	for i := range over {
		over[i] = runstore.OwnerRuling{Ruling: "Keep the MIT text.", Decisions: good}
	}
	// A ruling of blanks, or one carrying a control character, is refused the way
	// a launcher's own ruling is (task.ValidateOwnerRuled), and that is a rule
	// about text: no JSON Schema keyword states it, which is why
	// task.schema.json's owner_ruled is held to minLength and maxLength and no
	// more. Here the schema refuses an entry with no text at all, one past the
	// bound, and one with nothing listed under it.
	for name, rs := range map[string][]runstore.OwnerRuling{
		"no ruling text":                 {{Decisions: good}},
		"a ruling past the bound":        {{Ruling: strings.Repeat("r", task.MaxOwnerRuledBytes+1), Decisions: good}},
		"a ruling with no decisions":     {{Ruling: "Keep the MIT text."}},
		"a block with no decision in it": {{Ruling: "Keep the MIT text.", Decisions: &runstore.OwnerDecisions{Decisions: []runstore.OwnerDecision{}, Total: 1}}},
		"over the cap":                   over,
	} {
		if err := validate(t, withChain(rs)); err == nil {
			t.Errorf("schema accepts %s behind the newest ruling", name)
		}
	}
}

// TestResultSchemaCheckpoint: the checkpoint block a governance halt leaves
// validates, and the schema refuses the shapes that would let a reader render
// something the runner did not write — a trigger outside the governance set
// (the enum is what makes the value safe to render, so a cap's reason is not
// a checkpoint's trigger), an unknown key, a text field past
// runstore.MaxCheckpointText, a negative figure and a trigger that is not a
// string. A record with no checkpoint writes no key at all: absent is the
// fact "this run did not take a governance halt", which an empty block would
// blur.
func TestResultSchemaCheckpoint(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC)
	rec := runstore.Record{
		Version: 1, RunID: "20260930-100000-abcd", Status: runstore.StatusHalted, Stage: "review", Outcome: runstore.OutcomeDraft,
		Reason: "halted: " + string(runstore.HaltFanout), CostUSD: 1, StartedAt: at,
		Halt: &runstore.Halt{Reason: runstore.HaltFanout, Scope: "run", At: at, Detail: "2 sub-agents"},
		Checkpoint: runstore.NewCheckpoint(runstore.Checkpoint{
			Trigger: string(runstore.HaltFanout), WhyOver: "more sub-agents than the maximum", EstimateUSD: 1,
		}),
	}
	validate := func(t *testing.T, data []byte) error {
		t.Helper()
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	marshal := func(t *testing.T, rec runstore.Record) []byte {
		t.Helper()
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}

	data := marshal(t, rec)
	if err := validate(t, data); err != nil {
		t.Fatalf("schema rejects a checkpoint record: %v\n%s", err, data)
	}

	// The checkpoint a halt writes before the checkpoint stage exists (T7.3)
	// carries the trigger alone, and that is the whole block.
	first := rec
	first.Checkpoint = runstore.NewCheckpoint(runstore.Checkpoint{Trigger: string(runstore.HaltStageBudget)})
	firstData := marshal(t, first)
	if err := validate(t, firstData); err != nil {
		t.Fatalf("schema rejects a checkpoint of the trigger alone: %v\n%s", err, firstData)
	}
	if !bytes.Contains(firstData, []byte(`"checkpoint":{"trigger":"stage_budget"}`)) {
		t.Errorf("a checkpoint of the trigger alone marshals %s", firstData)
	}

	// No checkpoint is an absent key, not an empty block.
	none := rec
	none.Checkpoint = nil
	noneData := marshal(t, none)
	if bytes.Contains(noneData, []byte("checkpoint")) {
		t.Errorf("a record with no checkpoint writes one: %s", noneData)
	}
	if err := validate(t, noneData); err != nil {
		t.Fatalf("schema rejects a governance halt with no checkpoint: %v\n%s", err, noneData)
	}

	for _, tc := range []struct {
		name string
		rec  runstore.Record
		from string
		to   string
		why  string
	}{
		{name: "trigger outside the governance set", from: `"trigger":"fanout"`, to: `"trigger":"kill_switch"`, why: "a cap's reason is not a checkpoint's trigger"},
		{name: "an unknown key", from: `"trigger":"fanout"`, to: `"who":"x","trigger":"fanout"`, why: "the block is closed"},
		{name: "a trigger that is not a string", from: `"trigger":"fanout"`, to: `"trigger":1`, why: "the enum is what makes the value safe to render"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := bytes.Replace(data, []byte(tc.from), []byte(tc.to), 1)
			if bytes.Equal(bad, data) {
				t.Fatalf("no %s in %s", tc.from, data)
			}
			if err := validate(t, bad); err == nil {
				t.Errorf("schema accepts %s (%s): %s", tc.name, tc.why, bad)
			}
		})
	}

	for _, tc := range []struct {
		name string
		cp   *runstore.Checkpoint
	}{
		{"a text field past the bound", &runstore.Checkpoint{Trigger: string(runstore.HaltFanout), Next: strings.Repeat("n", runstore.MaxCheckpointText+1)}},
		{"a negative figure", &runstore.Checkpoint{Trigger: string(runstore.HaltFanout), EstimateUSD: -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := rec
			bad.Checkpoint = tc.cp
			badData := marshal(t, bad)
			if err := validate(t, badData); err == nil {
				t.Errorf("schema accepts %s: %s", tc.name, badData)
			}
		})
	}
}

// TestResultSchemaCheckpointAgreeWithGo pins result.schema.json's checkpoint
// block to internal/runstore's own vocabulary and bound, in both directions.
// The trigger enum and the text bound are hand-written copies of
// runstore.GovernanceHaltReasons and runstore.MaxCheckpointText, and the
// runner writes a checkpoint for every reason the former names: a reason the
// enum lacks is a result.json a consumer validating against the published
// schema refuses, a value only the enum knows is a trigger no run can write,
// and a bound that is not the one NewCheckpoint clips to is a wire that either
// accepts what the runner never writes or refuses what it did.
//
// The Go side is read from runstore rather than listed here, so a reason added
// to it without the schema fails this test instead of silently widening the
// gap the next time someone reads the enum above.
func TestResultSchemaCheckpointAgreeWithGo(t *testing.T) {
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	props, _ := doc["properties"].(map[string]any)
	cp, ok := props["checkpoint"].(map[string]any)
	if !ok {
		t.Fatal("result.schema.json: no checkpoint property")
	}
	fields, ok := cp["properties"].(map[string]any)
	if !ok {
		t.Fatal("result.schema.json: checkpoint has no properties")
	}

	trigger, _ := fields["trigger"].(map[string]any)
	raw, ok := trigger["enum"].([]any)
	if !ok {
		t.Fatal("result.schema.json: checkpoint.trigger has no enum")
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("result.schema.json: checkpoint.trigger enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	var want []string
	for _, reason := range runstore.GovernanceHaltReasons() {
		want = append(want, string(reason))
	}
	if len(want) == 0 {
		t.Fatal("runstore names no governance halt reason: this test proves nothing")
	}
	if !sameStrings(got, want) {
		t.Errorf("result.schema.json checkpoint.trigger = %v, runstore.GovernanceHaltReasons() = %v", got, want)
	}

	for _, name := range []string{"done", "why_over", "next", "hard_instructions"} {
		field, ok := fields[name].(map[string]any)
		if !ok {
			t.Fatalf("result.schema.json: checkpoint.%s is missing", name)
		}
		if got := field["maxLength"]; got != float64(runstore.MaxCheckpointText) {
			t.Errorf("result.schema.json checkpoint.%s maxLength = %v, want runstore.MaxCheckpointText (%d)",
				name, got, runstore.MaxCheckpointText)
		}
	}
}

// TestResultSchemaStatusesAgreeWithGo pins result.schema.json's status enum to
// runstore.Statuses, in both directions: a status the runner can write but the
// enum lacks is a result.json every consumer validating against the published
// schema refuses — and the enum was a hand-written copy, exactly the shape
// no_credential had before the halt-reason pin above was written — while a
// value only the enum knows is a status no run can produce.
//
// The Go side is runstore's own slice and not a list written here: a second
// list is a second place to forget, and the drift stays invisible until a
// record renders as a word its writer never meant. Mutation (run, restored):
// drop a value from the enum, or add a Status constant without the enum, and
// this names the side that has it.
func TestResultSchemaStatusesAgreeWithGo(t *testing.T) {
	want := make([]string, len(runstore.Statuses))
	for i, s := range runstore.Statuses {
		want[i] = string(s)
	}
	if len(want) == 0 {
		t.Fatal("runstore.Statuses is empty: this test proves nothing")
	}
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	node, _ := doc["properties"].(map[string]any)
	node, _ = node["status"].(map[string]any)
	raw, ok := node["enum"].([]any)
	if !ok {
		t.Fatal(`result.schema.json: status has no enum`)
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("result.schema.json: status enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	if !sameStrings(got, want) {
		t.Errorf("result.schema.json status = %v, internal/runstore's Statuses = %v", got, want)
	}
}

// TestResultSchemaHaltReasonsAgreeWithGo pins result.schema.json's halt.reason
// enum to the HaltReason constants in internal/runstore, in both directions:
// a reason the Go side can write but the enum lacks is a result.json a
// consumer validating against the published schema refuses (the cascade's
// no_credential and creds_rules_denied were exactly that — the enum was a
// hand-written copy that no test compared to the constants), and a value only
// the enum knows is a reason no run can produce.
//
// The Go constants are read from the source rather than listed here, so a
// reason added to runstore.go without the schema fails this test instead of
// silently widening the gap the next time someone reads the list above.
// Mutation (run, restored): drop a value from the enum, or add one to
// runstore.go, and this names the side that has it.
func TestResultSchemaHaltReasonsAgreeWithGo(t *testing.T) {
	want := runstoreConstValues(t, haltReasonSpec)
	if len(want) == 0 {
		t.Fatal("no HaltReason constants found in ../internal/runstore/runstore.go: this test proves nothing")
	}
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	node, _ := doc["properties"].(map[string]any)
	node, _ = node["halt"].(map[string]any)
	node, _ = node["properties"].(map[string]any)
	node, _ = node["reason"].(map[string]any)
	raw, ok := node["enum"].([]any)
	if !ok {
		t.Fatal(`result.schema.json: halt.reason has no enum`)
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("result.schema.json: halt.reason enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	if !sameStrings(got, want) {
		t.Errorf("result.schema.json halt.reason = %v, internal/runstore's HaltReason constants = %v", got, want)
	}
}

// TestResultSchemaWorkspaceRefusalsAgreeWithGo pins result.schema.json's
// halt.workspace_refusal enum to gateway.WorkspaceRefusals(), which is the one
// place the vocabulary is written: the marker a workspace's credentials service
// puts on a refusal, the value the gateway copies onto the halt and the enum a
// consumer validates the record against are the same three words, so a value
// one side spells differently is a result.json the consumer refuses — which is
// the whole failure this field exists to prevent, a record read by someone who
// cannot tell a workspace's refusal from an ordinary outage.
//
// The order is compared, like the failure-class pin's and unlike the halt
// reason's: the three are the order the design's sections name them, so a
// reader comparing the two renderings by eye sees the same list.
//
// The field is also held out of the schema's required list here, for the reason
// failure_class is: a run no workspace refused carries no marker, and a record
// without one is valid.
//
// Mutation (run, restored): drop a value from WorkspaceRefusals(), add one to
// the enum, or list the field as required, and this names the side that has it.
func TestResultSchemaWorkspaceRefusalsAgreeWithGo(t *testing.T) {
	want := gateway.WorkspaceRefusals()
	if len(want) == 0 {
		t.Fatal("gateway.WorkspaceRefusals() is empty: this test would pass against any enum, including no enum")
	}
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	props, _ := doc["properties"].(map[string]any)
	halt, _ := props["halt"].(map[string]any)
	haltProps, _ := halt["properties"].(map[string]any)
	node, ok := haltProps["workspace_refusal"].(map[string]any)
	if !ok {
		t.Fatal(`result.schema.json: halt.workspace_refusal is not a property`)
	}
	raw, ok := node["enum"].([]any)
	if !ok {
		t.Fatal(`result.schema.json: halt.workspace_refusal has no enum`)
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("result.schema.json: halt.workspace_refusal enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	if !slices.Equal(got, want) {
		t.Errorf("result.schema.json halt.workspace_refusal = %v, gateway.WorkspaceRefusals() = %v", got, want)
	}
	if req, _ := halt["required"].([]any); slices.Contains(req, "workspace_refusal") {
		t.Error("result.schema.json lists halt.workspace_refusal as required: a run no workspace refused carries no marker, and its record must validate")
	}
}

// TestResultSchemaFailureClassesAgreeWithGo pins result.schema.json's
// failure_class enum to failure.Classes(), which is the one place the
// vocabulary is written: the enum and the design's table are both read from it,
// so a class the runner can write but the enum lacks is a result.json every
// consumer validating against the published schema refuses, and a value only
// the enum knows is a class no run can produce.
//
// The order is compared too, unlike the halt-reason pin's order-free
// sameStrings: the vocabulary's printed order is the design's table's, and the
// report prints the classes in it, so a class inserted in the middle of one
// list alone is two renderings a reader compares by eye.
//
// The field is also held out of the schema's required list here, because that
// is the same claim from the other side: a run that succeeded has no cause to
// name, so a record carrying no failure_class is valid.
//
// Mutation (run, restored): drop a value from Classes(), add one to the enum,
// or list the field as required, and this names the side that has it.
func TestResultSchemaFailureClassesAgreeWithGo(t *testing.T) {
	classes := failure.Classes()
	if len(classes) == 0 {
		t.Fatal("failure.Classes() is empty: this test would pass against any enum, including no enum")
	}
	want := make([]string, len(classes))
	for i, c := range classes {
		want[i] = string(c)
	}
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	props, _ := doc["properties"].(map[string]any)
	node, _ := props["failure_class"].(map[string]any)
	raw, ok := node["enum"].([]any)
	if !ok {
		t.Fatal(`result.schema.json: failure_class has no enum`)
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("result.schema.json: failure_class enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	if !slices.Equal(got, want) {
		t.Errorf("result.schema.json failure_class = %v, internal/failure's Classes() = %v", got, want)
	}
	required, _ := doc["required"].([]any)
	for _, v := range required {
		if v == "failure_class" {
			t.Error("result.schema.json requires failure_class: a succeeded run has no cause to name, so a record carrying none is valid")
		}
	}
}

// TestSummarySchemaFailureClassesAgreeWithGo is the same pin for
// run-summary.schema.json, whose `$defs.record` is the record a summary
// projects: the enum of its `failure_class` is failure.Classes(), in the
// vocabulary's own order. The document a listing reads is the summary where
// one exists and the run's own objects where it does not, so a class the
// writer writes and this enum lacks is a summary no validator accepts -- and
// the round trip above carries no case that reaches it, because the run it
// builds ended succeeded and holds no class at all.
//
// Mutation (run, restored): drop a value from the enum, or add one to
// Classes(), and this names the side that has it.
func TestSummarySchemaFailureClassesAgreeWithGo(t *testing.T) {
	classes := failure.Classes()
	if len(classes) == 0 {
		t.Fatal("failure.Classes() is empty: this test would pass against any enum, including no enum")
	}
	want := make([]string, len(classes))
	for i, c := range classes {
		want[i] = string(c)
	}
	data, err := os.ReadFile("run-summary.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	defs, _ := doc["$defs"].(map[string]any)
	rec, _ := defs["record"].(map[string]any)
	props, _ := rec["properties"].(map[string]any)
	node, _ := props["failure_class"].(map[string]any)
	raw, ok := node["enum"].([]any)
	if !ok {
		t.Fatal(`run-summary.schema.json: $defs.record.properties.failure_class has no enum`)
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("run-summary.schema.json: failure_class enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	if !slices.Equal(got, want) {
		t.Errorf("run-summary.schema.json failure_class = %v, internal/failure's Classes() = %v", got, want)
	}
}

// TestResultSchemaReviewScopeReasonsAgreeWithGo pins result.schema.json's
// review_scope.why_not enum to the ReviewScope* constants in
// internal/runstore, in both directions: a reason the runner can write but
// the enum lacks is a result.json a consumer validating against the published
// schema refuses, and a value only the enum knows is a reason no run can
// produce. The enum is a hand-written copy of the constants, so nothing but
// this test keeps the two from drifting (TestResultSchemaHaltReasonsAgreeWithGo
// is the same pin for halt.reason).
//
// The Go constants are read from the source rather than listed here, so a
// reason added to runstore.go without the schema fails this test instead of
// silently widening the gap the next time someone reads the list above.
//
// Mutation (run, restored): drop a value from the enum, or add one to
// runstore.go, and this names the side that has it.
func TestResultSchemaReviewScopeReasonsAgreeWithGo(t *testing.T) {
	want := runstoreConstValues(t, reviewScopeSpec)
	if len(want) == 0 {
		t.Fatal("no ReviewScope* constants found in ../internal/runstore/runstore.go: this test proves nothing")
	}
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	node, _ := doc["properties"].(map[string]any)
	node, _ = node["review_scope"].(map[string]any)
	node, _ = node["properties"].(map[string]any)
	node, _ = node["why_not"].(map[string]any)
	raw, ok := node["enum"].([]any)
	if !ok {
		t.Fatal(`result.schema.json: review_scope.why_not has no enum`)
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("result.schema.json: review_scope.why_not enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	if !sameStrings(got, want) {
		t.Errorf("result.schema.json review_scope.why_not = %v, internal/runstore's ReviewScope* constants = %v", got, want)
	}
}

// reviewScopeSpec reports whether a const spec in runstore.go declares a
// ReviewScope* reason. The constants are untyped, so their names are the only
// handle on them.
func reviewScopeSpec(vs *ast.ValueSpec) bool {
	for _, name := range vs.Names {
		if strings.HasPrefix(name.Name, "ReviewScope") {
			return true
		}
	}
	return false
}

// haltReasonSpec reports whether a const spec in runstore.go declares a
// HaltReason.
func haltReasonSpec(vs *ast.ValueSpec) bool {
	id, ok := vs.Type.(*ast.Ident)
	return ok && id.Name == "HaltReason"
}

// runstoreConstValues returns the string value of every constant in
// runstore.go whose spec keep accepts, in source order. Both enum pins above
// read their Go side through it: one parse and one walk, so the two cannot
// drift apart, and a constant that is not a string literal fails either the
// same way.
func runstoreConstValues(t *testing.T, keep func(*ast.ValueSpec) bool) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "../internal/runstore/runstore.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || !keep(vs) {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					t.Fatalf("%s has no value in its spec: this test cannot read it", name.Name)
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("%s's value is not a string literal: %v", name.Name, vs.Values[i])
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, s)
			}
		}
	}
	return out
}

func TestPolicyRecordSchema(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	check := func(p *runstore.PolicyRecord) error {
		t.Helper()
		rec := runstore.Record{Version: 1, RunID: "20261001-100000-abcd", Status: runstore.StatusRunning, Stage: "bootstrap",
			Outcome: runstore.OutcomeNone, StartedAt: at, Policy: p}
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	full := &runstore.PolicyRecord{
		Effective: runstore.PolicyEffective{PerRunUSD: 5, Mode: "enforce", MaxRunTokens: 1000,
			MaxOutputTokens: &runstore.PolicyOutput{Coder: 4096}, AllowedModels: []string{"claude-sonnet-5-5"}},
		Sources: map[string]string{"per_run_usd": "ceiling", "mode": "default-branch", "max_run_tokens": "branch"},
		Ignored: []runstore.PolicyIgnored{{Key: "per_run_usd", Value: "500", Effective: "5", Source: "ceiling", From: "branch"}},
	}
	if err := check(full); err != nil {
		t.Errorf("schema rejects a policy record: %v", err)
	}
	if err := check(nil); err != nil {
		t.Errorf("schema rejects a record without policy: %v", err)
	}
	// An empty allow-list (forbid everything) is valid and is written.
	// PR #379's own layer: a key the project's published node set is written
	// with the source "policy" (internal/policy.SourcePolicy, set by the
	// runner's policySources), including the source of an ignored value the
	// node's ceiling replaced. A run of a project-centric installation
	// writes this, and internal/runner's TestHaltedRecordSchema validates a
	// stored record against this schema, so the enum has to have it.
	policied := &runstore.PolicyRecord{
		Effective: runstore.PolicyEffective{Mode: "enforce", PerRunUSD: 5},
		Sources:   map[string]string{"mode": policy.SourcePolicy, "per_run_usd": policy.SourcePolicy, "max_run_tokens": policy.SourceCeiling},
		Ignored: []runstore.PolicyIgnored{{Key: "per_run_usd", Value: "500", Effective: "5",
			Source: policy.SourcePolicy, From: policy.SourceBranch}},
	}
	if err := check(policied); err != nil {
		t.Errorf("schema rejects a record whose ceiling came from the project's policy: %v", err)
	}
	// A stage timeout the run's own timeouts.stage bounds at least as tightly
	// is one of policy.ignored too, and Clamped is what marks it: its key,
	// source and from can read exactly like a value a tighter layer capped
	// (T7.6, runner.noteStageTimeoutClamped). The ignored item admits no other
	// key, so a stored clamp entry needs the property here.
	clamped := &runstore.PolicyRecord{
		Effective: runstore.PolicyEffective{Mode: "enforce", PerRunUSD: 5},
		Sources:   map[string]string{"governance.stage_timeout.implement": policy.SourceCeiling},
		Ignored: []runstore.PolicyIgnored{{Key: "governance.stage_timeout.implement", Value: "1h", Effective: "40m",
			Source: policy.SourceCeiling, From: policy.SourceBranch, Clamped: true}},
	}
	if err := check(clamped); err != nil {
		t.Errorf("schema rejects a clamped stage timeout: %v", err)
	}
	empty := &runstore.PolicyRecord{Effective: runstore.PolicyEffective{AllowedModels: []string{}}}
	if err := check(empty); err != nil {
		t.Errorf("schema rejects an empty allow-list: %v", err)
	}
	if data, _ := json.Marshal(empty); !strings.Contains(string(data), `"allowed_models":[]`) {
		t.Errorf("an empty allow-list is not written: %s", data)
	}
	for name, mut := range map[string]func(p *runstore.PolicyRecord){
		"bad mode":     func(p *runstore.PolicyRecord) { p.Effective.Mode = "loose" },
		"bad source":   func(p *runstore.PolicyRecord) { p.Sources["mode"] = "repo" },
		"bad from":     func(p *runstore.PolicyRecord) { p.Ignored[0].From = "repo" },
		"negative cap": func(p *runstore.PolicyRecord) { p.Effective.PerRunUSD = -1 },
		"empty model":  func(p *runstore.PolicyRecord) { p.Effective.AllowedModels = []string{""} },
	} {
		p := *full
		p.Sources = maps.Clone(full.Sources)
		p.Ignored = slices.Clone(full.Ignored)
		mut(&p)
		if err := check(&p); err == nil {
			t.Errorf("schema accepts a policy record with %s", name)
		}
	}
	doc := `{"version":1,"run_id":"20261001-100000-abcd","status":"running","stage":"bootstrap","outcome":"none","cost_usd":0,"started_at":"2026-10-01T10:00:00Z","policy":{"effective":{},"extra":1}}`
	inst, _ := jsonschema.UnmarshalJSON(strings.NewReader(doc))
	if err := sch.Validate(inst); err == nil {
		t.Error("schema accepts an unknown key in policy")
	}
}

// The schema's layer names and internal/policy's are one list. The runner
// writes whichever the merge produced — "policy" for a key the project's
// published node named (PR #379), the rest for the ceiling, the default
// branch, the run's branch and the chain (a launch's own limits, merged last
// of all, F4) — so a Go constant the schema does not carry is a stored
// result.json the repository's own validator rejects. The chain layer is in
// all three lists for that reason: the merge names it as a key's source and as
// the layer a dropped value was asked for from. `from` stays
// without "policy" on purpose: the node is not a later layer that can ask for
// a looser value, it *is* the first layer, and its keys are replaced rather
// than loosened (plan task 1.3, H1). It carries "ceiling" for the one case a
// ceiling value is dropped — a stage timeout the run's own timeouts.stage
// bounds at least as tightly, which the runner records under the key the
// project layer's governance wrote (T7.6, runner.noteStageTimeoutClamped) —
// and the node carries no governance block, so "policy" is never that layer.
func TestPolicyRecordSchemaLayersAgreeWithGo(t *testing.T) {
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	at := func(v any, path ...string) any {
		for _, k := range path {
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("schema has no %v", path)
			}
			v = m[k]
		}
		return v
	}
	enum := func(v any) []string {
		var out []string
		for _, x := range v.([]any) {
			out = append(out, x.(string))
		}
		slices.Sort(out)
		return out
	}
	pol := at(doc, "properties", "policy", "properties")
	for _, where := range []struct {
		name string
		got  []string
		want []string
	}{
		{"policy.sources", enum(at(pol, "sources", "additionalProperties", "enum")),
			slices.Sorted(slices.Values([]string{policy.SourceCeiling, policy.SourceDefaultBranch, policy.SourceBranch, policy.SourceChain, policy.SourcePolicy}))},
		{"policy.ignored[].source", enum(at(pol, "ignored", "items", "properties", "source", "enum")),
			slices.Sorted(slices.Values([]string{policy.SourceCeiling, policy.SourceDefaultBranch, policy.SourceBranch, policy.SourceChain, policy.SourcePolicy}))},
		{"policy.ignored[].from", enum(at(pol, "ignored", "items", "properties", "from", "enum")),
			slices.Sorted(slices.Values([]string{policy.SourceCeiling, policy.SourceDefaultBranch, policy.SourceBranch, policy.SourceChain}))},
	} {
		if !slices.Equal(where.got, where.want) {
			t.Errorf("schema's %s = %v, internal/policy's layers are %v", where.name, where.got, where.want)
		}
	}
}

func TestBudgetRecordSchema(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)
	check := func(mut func(*runstore.Record)) error {
		t.Helper()
		rec := runstore.Record{Version: 1, RunID: "20261002-100000-abcd", Status: runstore.StatusRunning, Stage: "bootstrap",
			Outcome: runstore.OutcomeNone, StartedAt: at}
		mut(&rec)
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	good := runstore.BudgetRecord{Day: 20729, GrantedMicros: 2_000_000, ReleasedMicros: 750_000, Mode: "enforce", Backend: "rtdb"}
	if err := check(func(r *runstore.Record) { r.Budget = &good }); err != nil {
		t.Errorf("schema rejects a budget record: %v", err)
	}
	if err := check(func(r *runstore.Record) {}); err != nil {
		t.Errorf("schema rejects a record without a budget: %v", err)
	}
	// The committed day cap is part of the effective policy.
	if err := check(func(r *runstore.Record) {
		r.Policy = &runstore.PolicyRecord{Effective: runstore.PolicyEffective{PerRunUSD: 5, PerDayUSD: 20, Mode: "enforce"}}
	}); err != nil {
		t.Errorf("schema rejects per_day_usd in the effective policy: %v", err)
	}
	for name, mut := range map[string]func(*runstore.BudgetRecord){
		"bad mode":      func(b *runstore.BudgetRecord) { b.Mode = "loose" },
		"bad backend":   func(b *runstore.BudgetRecord) { b.Backend = "sql" },
		"negative":      func(b *runstore.BudgetRecord) { b.GrantedMicros = -1 },
		"negative rel.": func(b *runstore.BudgetRecord) { b.ReleasedMicros = -1 },
	} {
		b := good
		mut(&b)
		if err := check(func(r *runstore.Record) { r.Budget = &b }); err == nil {
			t.Errorf("schema accepts a budget record with %s", name)
		}
	}
	doc := `{"version":1,"run_id":"20261002-100000-abcd","status":"running","stage":"bootstrap","outcome":"none","cost_usd":0,"started_at":"2026-10-02T10:00:00Z","budget":{"day":1,"granted_micros":0,"released_micros":0,"mode":"observe","backend":"rtdb","extra":1}}`
	inst, _ := jsonschema.UnmarshalJSON(strings.NewReader(doc))
	if err := sch.Validate(inst); err == nil {
		t.Error("schema accepts an unknown key in budget")
	}
}

func TestSchemaAcceptsPRDesc(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)
	rec := runstore.Record{
		Version: 1, RunID: "20261003-100000-abcd", Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "review", Branch: "fugaro/x", StartedAt: at,
		PR:            &runstore.PRRef{Number: 7, URL: "https://example.com/pr/7", Desc: "0123abcd", TitleDigest: "4567cdef", StatusAt: &at},
		DraftFallback: true,
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects a record with pr.desc, pr.status_at, draft_fallback: %v\n%s", err, data)
	}
	bad, _ := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(`"status_at":"2026`), []byte(`"status_at_x":"2026`), 1)))
	if err := sch.Validate(bad); err == nil {
		t.Fatal("schema accepts an unknown pr key")
	}
}

func TestSchemaAcceptsReviewFirstStage(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)
	data, err := json.Marshal(runstore.Record{
		Version: 1, RunID: "20261003-100000-abcd", Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusRunning, Stage: "review_first", Branch: "fugaro/x", StartedAt: at,
	})
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("schema rejects stage review_first: %v\n%s", err, data)
	}
}

// The repository's own fugaro.yaml (Fugaro dogfooding itself) is on the one
// Fugaro base since 0.7.0 (Task 22 Step 4 removed its base: go): the schema
// and the Go parser must both accept it with no problem, so a schema or
// parser change that breaks the file Fugaro runs on itself is caught here.
func TestRepositoryFugaroYAML(t *testing.T) {
	data, err := os.ReadFile("../fugaro.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := compile(t, "fugaro.schema.json").Validate(yamlInstance(t, data)); err != nil {
		t.Errorf("schema rejects fugaro.yaml: %v", err)
	}
	if _, problems := config.Parse(data); len(problems) != 0 {
		t.Errorf("fugaro.yaml: problems = %v, want none", problems)
	}
}

// TestRecipeSchemaCorpus: the schema and the Go parser agree on the corpus
// and the catalog. Files named shape-*.yaml break YAML rules the JSON model
// cannot see (anchors, repeated keys); only the Go parser judges them.
func TestRecipeSchemaCorpus(t *testing.T) {
	sch := compile(t, "recipe.schema.json")
	for _, f := range globAll(t, "../testdata/recipe/valid/*.yaml") {
		data, _ := os.ReadFile(f)
		if err := sch.Validate(yamlInstance(t, data)); err != nil {
			t.Errorf("%s: schema rejects a valid recipe: %v", f, err)
		}
	}
	for _, f := range globAll(t, "../testdata/recipe/invalid/*.yaml") {
		if strings.HasPrefix(filepath.Base(f), "shape-") {
			continue
		}
		data, _ := os.ReadFile(f)
		if err := sch.Validate(yamlInstance(t, data)); err == nil {
			t.Errorf("%s: schema accepts an invalid recipe", f)
		}
	}
	for _, name := range recipe.CatalogNames() {
		text, _ := recipe.CatalogText(name)
		if err := sch.Validate(yamlInstance(t, text)); err != nil {
			t.Errorf("catalog %s: %v", name, err)
		}
	}
}

// TestRecipeSchemaByLevelMatchesGo: the by_level: block — the recipe's one
// conditional, the roles mapping a level runs with (LD9) — against
// recipe.Parse, construct by construct. Both directions are failures: a
// schema narrower than the parser refuses a recipe file the CLI would run,
// and one that is looser accepts a file the CLI refuses.
//
// The level names are pinned here too, and this is the only place they can
// be: three readers write them — the vocabulary itself (rigor.Rigors), the
// recipe format's own copy (recipe.LevelNames, which cannot import
// internal/rigor: rigor's tests import recipe) and this schema's enum — and
// a level the three disagree about is a recipe that parses at one place and
// not another.
func TestRecipeSchemaByLevelMatchesGo(t *testing.T) {
	sch := compile(t, "recipe.schema.json")
	const head = "version: 1\nname: a\n"
	const tail = "steps:\n  - first_line: {}\n  - review: {}\n"
	for _, tc := range []struct {
		name  string
		block string
		ok    bool
	}{
		{"the block", "by_level:\n  poc: { roles: { coder: reviewer } }\n  critical: { roles: {} }\n", true},
		{"no block", "", true},
		{"every level", "by_level:\n" +
			"  poc: { roles: { coder: reviewer } }\n  startup: { roles: { reviewer: coder } }\n" +
			"  pro: { roles: {} }\n  critical: { roles: { reviewer: coder } }\n  hotfix: { roles: {} }\n", true},
		{"a level that is not one", "by_level:\n  fast: { roles: { reviewer: coder } }\n", false},
		{"a level in another spelling", "by_level:\n  POC: { roles: { reviewer: coder } }\n", false},
		{"an entry with no roles", "by_level:\n  pro: {}\n", false},
		{"an entry that is not a mapping", "by_level:\n  pro: reviewer\n", false},
		{"the block that is not a mapping", "by_level: [pro]\n", false},
		{"a budget in an entry", "by_level:\n  pro: { roles: { reviewer: coder }, budget: 5 }\n", false},
		{"a round count in an entry", "by_level:\n  pro: { roles: { reviewer: coder }, max_rounds: 2 }\n", false},
		{"both roles in one entry", "by_level:\n  pro: { roles: { reviewer: coder, coder: reviewer } }\n", false},
		{"a role mapped to a model", "by_level:\n  pro: { roles: { reviewer: claude-opus-5-5 } }\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := head + tc.block + tail
			_, ps := recipe.Parse([]byte(text))
			if got := len(ps) == 0; got != tc.ok {
				t.Fatalf("recipe.Parse accepted = %v, want %v (problems: %v)", got, tc.ok, ps)
			}
			if got := sch.Validate(yamlInstance(t, []byte(text))) == nil; got != tc.ok {
				t.Errorf("the schema accepted = %v, want %v: the schema and the parser disagree", got, tc.ok)
			}
		})
	}
	want := levelNames()
	if !slices.Equal(recipe.LevelNames, want) {
		t.Errorf("recipe.LevelNames = %v, want rigor.Rigors = %v: the recipe format's copy of the vocabulary has drifted", recipe.LevelNames, want)
	}
	data, err := os.ReadFile("recipe.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Properties map[string]struct {
			PropertyNames struct {
				Enum []string `json:"enum"`
			} `json:"propertyNames"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if got := raw.Properties["by_level"].PropertyNames.Enum; !slices.Equal(got, want) {
		t.Errorf("the schema's by_level enum = %v, want %v: an enum narrower than the vocabulary refuses a recipe the parser runs, and a wider one accepts a level it refuses", got, want)
	}
}

// levelNames is the vocabulary as the level names are written in a file.
func levelNames() []string {
	out := make([]string, 0, len(rigor.Rigors))
	for _, r := range rigor.Rigors {
		out = append(out, string(r))
	}
	return out
}

func TestResultSchemaRecipe(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		rr *runstore.RecipeRecord
		ok bool
	}{
		{&runstore.RecipeRecord{Name: "claude-solo", Source: "catalog", SHA256: strings.Repeat("a", 64)}, true},
		{&runstore.RecipeRecord{Name: "claude-solo", Source: "bucket", SHA256: strings.Repeat("a", 64)}, false},
		{&runstore.RecipeRecord{Name: "claude-solo", Source: "repo", SHA256: "short"}, false},
	} {
		data, err := json.Marshal(runstore.Record{Version: 1, RunID: "20261007-100000-abcd", Repo: "acme/app",
			Status: runstore.StatusRunning, Stage: "review", StartedAt: at, Recipe: tc.rr})
		if err != nil {
			t.Fatal(err)
		}
		inst, _ := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err := sch.Validate(inst); (err == nil) != tc.ok {
			t.Errorf("%+v: err = %v, want ok %v", tc.rr, err, tc.ok)
		}
	}
}

func TestResultSchemaProjectLayer(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		pl  *runstore.ProjectLayerRecord
		sum string
		ok  bool
	}{
		{&runstore.ProjectLayerRecord{SHA256: strings.Repeat("a", 64), Generation: 3, Applied: true}, strings.Repeat("b", 64), true},
		{nil, strings.Repeat("b", 64), true},
		{&runstore.ProjectLayerRecord{SHA256: "short", Applied: true}, "", false},
		{nil, "short", false},
	} {
		data, err := json.Marshal(runstore.Record{Version: 1, RunID: "20261008-100000-abcd", Repo: "acme/app",
			Status: runstore.StatusRunning, Stage: "implement", StartedAt: at, ProjectLayer: tc.pl, ConfigSHA256: tc.sum})
		if err != nil {
			t.Fatal(err)
		}
		inst, _ := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err := sch.Validate(inst); (err == nil) != tc.ok {
			t.Errorf("%+v %q: err = %v, want ok %v", tc.pl, tc.sum, err, tc.ok)
		}
	}
}

func TestFugaroSchemaTemplateKeys(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	for text, valid := range map[string]bool{
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\n":                                                true,
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\ntemplate: node-web\n":                            true,
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\nworkflows:\n  api: { template: java-service }\n": true,
		"version: 1\nproject: acme\n": false,
		"version: 1\nproject: acme\ngit: { provider: github }\nworkflows:\n  api: { template: java-service }\n": true,
		"version: 1\nproject: acme\ngit: { provider: github }\nworkflows:\n  api: { commands: { build: a } }\n": false,
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\ntemplate: Bad_Name\n":                             false,
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\nworkflows:\n  api: { template: Bad_Name }\n":      false,
		// The job shape's selection: the same name rule, on its own key —
		// template is the project layer's template and job_shape the policy's
		// job, so a file may carry both and neither may be a bad name.
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\nworkflows:\n  api: { job_shape: standard-bitbucket, commands: { build: make, test: make } }\n":      true,
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\nworkflows:\n  api: { template: node-web, job_shape: big, commands: { build: make, test: make } }\n": true,
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\nworkflows:\n  api: { job_shape: Bad_Name, commands: { build: make, test: make } }\n":                false,
		"version: 1\nproject: acme\ngcp_project: acme-fugaro\nworkflows:\n  api: { job_profile: big, commands: { build: make, test: make } }\n":                   false,
	} {
		if err := sch.Validate(yamlInstance(t, []byte(text))); (err == nil) != valid {
			t.Errorf("%q: valid = %v, want %v (%v)", text, err == nil, valid, err)
		}
	}
}

func TestProjectLayerSchemaCorpus(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	for _, f := range globAll(t, "../testdata/project-layer/valid/*.yaml") {
		data, _ := os.ReadFile(f)
		if err := sch.Validate(yamlInstance(t, data)); err != nil {
			t.Errorf("%s: schema rejects a valid project layer: %v", f, err)
		}
	}
	for _, f := range globAll(t, "../testdata/project-layer/invalid/*.yaml") {
		data, _ := os.ReadFile(f)
		if err := sch.Validate(yamlInstance(t, data)); err == nil {
			t.Errorf("%s: schema accepts an invalid project layer", f)
		}
	}
}

// TestProjectLayerSchemaRigorMembers keeps the project layer's LD4 shapes in
// step with the Go reader, the way TestProjectLayerSchemaArtifactKeys keeps a
// template's: an area made of members and a per-repo map are keys the schema an
// editor validates against must accept, and a member's path that climbs out of
// its own repository must be refused by both. A corpus fixture can show the
// refusal and not the reason, so the last part of this test names it: the
// schema's complaint is about the member's path — its instance location is the
// one the Go reader's message names — and never an unknown key, which is what
// a `members` the schema did not know would produce.
func TestProjectLayerSchemaRigorMembers(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	const head = "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  rigor:\n"
	anchor := config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for _, c := range []struct {
		name string
		body string
		ok   bool
	}{
		{"a whole-repo member", "    areas:\n      - name: console\n        members: [{ repo: acme/console-web }]\n        level: pro\n", true},
		{"a member with paths", "    areas:\n      - name: console\n        members:\n          - { repo: acme/app, paths: [\"ui/**\"] }\n        level: pro\n", true},
		{"one repository in two areas", "    areas:\n      - name: console\n        members: [{ repo: acme/app, paths: [\"ui/**\"] }]\n        level: pro\n      - name: mobile\n        members: [{ repo: acme/app, paths: [\"mobile/**\"] }]\n        level: startup\n", true},
		{"the pre-LD4 match shape, still read", "    areas:\n      - { name: payments, match: \"internal/payments/**\", level: critical }\n", true},
		{"a per-repo map", "    repos:\n      acme/payments-core: critical\n      acme/legacy-api: pro\n", true},
		{"a member whose path leaves its repo", "    areas:\n      - name: console\n        members:\n          - { repo: acme/app, paths: [\"../secrets/**\"] }\n        level: pro\n", false},
		{"a member's absolute path", "    areas:\n      - name: console\n        members:\n          - { repo: acme/app, paths: [\"/etc/passwd\"] }\n        level: pro\n", false},
		{"an area with neither members nor a match", "    areas:\n      - { name: console, level: pro }\n", false},
		{"a member with no repo", "    areas:\n      - name: console\n        members: [{ paths: [\"ui/**\"] }]\n        level: pro\n", false},
		{"a member whose repo is a bare name", "    areas:\n      - name: console\n        members: [{ repo: console-web }]\n        level: pro\n", false},
		{"a repos key that is a bare name", "    repos:\n      console-web: pro\n", false},
		{"a repos value outside the vocabulary", "    repos:\n      acme/payments-core: paranoid\n", false},
	} {
		text := head + c.body
		schemaOK := sch.Validate(yamlInstance(t, []byte(text))) == nil
		_, ps := config.ParseProjectRepos([]byte(text), anchor)
		if schemaOK != (len(ps) == 0) {
			t.Errorf("%s: the schema says ok=%v and config.ParseProjectRepos gives %v", c.name, schemaOK, ps)
		}
		if schemaOK != c.ok {
			t.Errorf("%s: the schema says ok=%v; want %v", c.name, schemaOK, c.ok)
		}
	}
	// The reason, on the fixture the corpus carries and the Go test pins.
	data, err := os.ReadFile("../testdata/project-layer/invalid/rigor-area-outside-repo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	err = sch.Validate(yamlInstance(t, data))
	if err == nil {
		t.Fatal("the schema accepts a member path that leaves its repository")
	}
	msg := err.Error()
	if !strings.Contains(msg, "/defaults/rigor/areas/0/members/0/paths/0") {
		t.Errorf("the schema's refusal does not name the member path it is about: %s", msg)
	}
	for _, wrong := range []string{"additional propert", "unknown"} {
		if strings.Contains(msg, wrong) {
			t.Errorf("the schema refuses the fixture as %q rather than as a member path leaving its repository: %s", wrong, msg)
		}
	}
}

// TestProjectLayerSchemaABRepos keeps the layer's per-repository sampling rate
// (D3297) in step with the Go reader, the way TestProjectLayerSchemaRigorMembers
// keeps LD4's shapes: the schema an editor validates against must accept the
// map, refuse a key that is no repository name and a value over the block's
// ceiling, and the Go decoder must refuse the same three. The relational half of
// the rule is the one a schema of this shape cannot state — [0, ab.rate] needs
// the block's own rate — so a value over the block's rate but inside 0.1 is
// pinned below as the asymmetry it is, judged by the decoder alone.
func TestProjectLayerSchemaABRepos(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	const head = "version: 1\nproject: aurora\ngcp_project: proj-1234\nab:\n"
	anchor := config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for _, c := range []struct {
		name string
		body string
		ok   bool
	}{
		{"a rate per repository", "  rate: 0.05\n  repos:\n    acme/web: 0.02\n    acme/legacy: 0\n", true},
		{"an empty map", "  rate: 0.05\n  repos: {}\n", true},
		{"a map that is null", "  repos: null\n", true},
		{"a key that is a bare name", "  rate: 0.05\n  repos:\n    console-web: 0.01\n", false},
		{"a key with three segments", "  rate: 0.05\n  repos:\n    acme/web/api: 0.01\n", false},
		{"a negative value", "  rate: 0.05\n  repos:\n    acme/web: -0.01\n", false},
		{"a value over the ceiling", "  rate: 0.05\n  repos:\n    acme/web: 0.11\n", false},
	} {
		text := head + c.body
		schemaOK := sch.Validate(yamlInstance(t, []byte(text))) == nil
		_, ps := config.ParseProjectRepos([]byte(text), anchor)
		if schemaOK != (len(ps) == 0) {
			t.Errorf("%s: the schema says ok=%v and config.ParseProjectRepos gives %v", c.name, schemaOK, ps)
		}
		if schemaOK != c.ok {
			t.Errorf("%s: the schema says ok=%v; want %v", c.name, schemaOK, c.ok)
		}
	}
	// A key with three segments: the schema's propertyNames pattern and the
	// decoder's rigor.Member rule refuse it for the same reason, and the fixture
	// the corpus carries is the two-segment case beside it.
	bad := head + "  rate: 0.05\n  repos:\n    acme/web/api: 0.01\n"
	if err := sch.Validate(yamlInstance(t, []byte(bad))); err == nil {
		t.Fatal("the schema accepts a key that is no repository name")
	} else if !strings.Contains(err.Error(), "invalid propertyName 'acme/web/api'") {
		t.Errorf("the schema refuses the key as something other than a property name no repository pattern matches: %v", err)
	}
	// The decoder's bound is the block's own rate; the schema's is the shipped
	// ceiling. Both halves are asserted so the looseness is a pinned fact.
	over := head + "  rate: 0.02\n  repos:\n    acme/web: 0.05\n"
	if _, ps := config.ParseProjectRepos([]byte(over), anchor); len(ps) == 0 {
		t.Error("the decoder accepted a rate above the block's own ab.rate")
	}
	if err := sch.Validate(yamlInstance(t, []byte(over))); err != nil {
		t.Errorf("the schema refused it, and it is the looser side here: %v", err)
	}
}

// TestProjectLayerSchemaCommandsLintFix checks the template schema's
// commands.lint and commands.fix the same way TestSchemaBudgetBlock checks
// budget: inline snippets, not the shared testdata/project-layer corpus.
// They can't live in that corpus: TestProjectLayerCorpus (layer_test.go)
// requires every file there to agree with config.ParseProjectRepos too, and
// the Go parser deliberately leaves both rules to the merged config's
// Validate (validateTemplate's own comment: "what [a template] leaves out the
// repository may set, and Validate checks the merged workflow") — a template
// may ship commands.fix alone and let a repository supply commands.lint by
// its own key, which the key-by-key merge (docs/layered-config/spec.md
// §4) allows. The schema is intentionally stricter here, to catch the
// likely mistake at authoring time; that's a false positive in an editor at
// worst, never a false negative, so it doesn't need Go to agree.
func TestProjectLayerSchemaCommandsLintFix(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	const base = "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n    commands: "
	for _, c := range []struct {
		commands string
		ok       bool
	}{
		{"{ lint: make lint, fix: make fmt }", true},
		{"{ lint: make lint }", true},
		{"{ fix: make fmt }", false}, // dependentRequired: fix needs lint
		{"{ lint: '' }", false},      // minLength: 1
		{"{ lint: make lint, fix: '' }", false},
	} {
		err := sch.Validate(yamlInstance(t, []byte(base+c.commands+"\n")))
		if (err == nil) != c.ok {
			t.Errorf("commands: %s: schema err = %v, want ok=%v", c.commands, err, c.ok)
		}
	}
}

// TestSchemaCommandListsV2: at version 2 a workflow's six commands are lists of
// non-empty lines (spec §1, R2), in a repository's fugaro.yaml and in a project
// layer's template alike — the two schemas carry the rule separately, so both are
// judged. test needs at least one item and build may be empty; an empty list clears lint, fix,
// render and probe (D3954); a string is refused, and an item may span lines
// (D3952).
func TestSchemaCommandListsV2(t *testing.T) {
	for _, s := range []struct{ name, file, head string }{
		{"fugaro.yaml", "fugaro.schema.json", "version: 2\nproject: aurora\ngit: { provider: github }\nworkflows:\n  default:\n    "},
		{"project layer", "project-repos.schema.json", "version: 2\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n    "},
	} {
		sch := compile(t, s.file)
		for _, c := range []struct {
			name, commands string
			ok             bool
		}{
			{"one-item lists", "commands: { build: [make], test: [make test] }", true},
			{"a multi-item list", "commands:\n      build: [make]\n      test:\n        - python3 -m venv /tmp/venv\n        - /tmp/venv/bin/python -m pytest", true},
			{"an item spanning lines", "commands:\n      build: [make]\n      test:\n        - |\n          set -e\n          make check", true},
			{"an empty optional list clears", "commands: { build: [make], test: [make test], lint: [] }", true},
			{"an empty fix list clears", "commands: { build: [make], test: [make test], lint: [make lint], fix: [] }", true},
			{"an empty build list", "commands: { build: [], test: [make test] }", true},
			{"an empty test list", "commands: { build: [make], test: [] }", false},
			{"a string build", "commands: { build: make, test: [make test] }", false},
			{"a string lint", "commands: { build: [make], test: [make test], lint: make lint }", false},
			{"an empty item", "commands: { build: [''], test: [make test] }", false},
		} {
			err := sch.Validate(yamlInstance(t, []byte(s.head+c.commands+"\n")))
			if (err == nil) != c.ok {
				t.Errorf("%s: %s: schema err = %v, want ok=%v", s.name, c.name, err, c.ok)
			}
		}
	}
}

// TestSchemaCommandStringsV1: a version-1 file reads exactly as today (R3) —
// each of the six commands is one non-empty string, in a repository's
// fugaro.yaml and in a project layer's template, and a list is refused. This is
// the half that must not move when version 2 arrives.
func TestSchemaCommandStringsV1(t *testing.T) {
	for _, s := range []struct{ name, file, head string }{
		{"fugaro.yaml", "fugaro.schema.json", "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  default:\n    "},
		{"project layer", "project-repos.schema.json", "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n    "},
	} {
		sch := compile(t, s.file)
		for _, c := range []struct {
			name, commands string
			ok             bool
		}{
			{"string commands", "commands: { build: make, test: make test, lint: make lint, fix: make fmt }", true},
			{"a list build", "commands: { build: [make], test: make test }", false},
			{"an empty string build", "commands: { build: '', test: make test }", true},
		} {
			err := sch.Validate(yamlInstance(t, []byte(s.head+c.commands+"\n")))
			if (err == nil) != c.ok {
				t.Errorf("%s: %s: schema err = %v, want ok=%v", s.name, c.name, err, c.ok)
			}
		}
	}
}

// TestProjectLayerSchemaArtifactKeys keeps the template schema's 0.8.0 keys
// (commands.render, commands.probe, timeouts.render, inputs) in step with the
// Go parser the way TestProjectLayerSchemaClaudeModels keeps claude_models:
// each snippet must be accepted or refused by both. Without the properties a
// template carrying any of them was refused by the schema an editor validates
// against while config.ParseProjectRepos accepted it (additionalProperties:
// false), which is the gap that made the docs example carrying claude_models
// fail before that property existed. The bounds are deliberately narrower
// here too: the schema's minimum 0 / maximum ceilings are the ones
// config.validateInputs applies (config.MaxInputFiles and friends), pinned
// against the Go constants by TestInputCapCeilingsAgreeWithGo.
func TestProjectLayerSchemaArtifactKeys(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	head := "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n"
	anchor := config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for _, entry := range []string{
		"    commands: { render: make shots, probe: make check }\n",
		"    commands: { render: make shots }\n",
		"    commands: { shots: make shots }\n",
		"    timeouts: { render: 30m }\n",
		"    timeouts: { render: soon }\n",
		"    inputs: { max_files: 4, max_bytes: 1048576, max_total_bytes: 4194304 }\n",
		"    inputs: {}\n",
		"    inputs: { max_files: 65 }\n",
		"    inputs: { max_bytes: -1 }\n",
		"    inputs: { max_total_bytes: 4294967297 }\n",
		"    inputs: { globs: ['out/*.png'] }\n",
	} {
		text := head + entry
		schemaOK := sch.Validate(yamlInstance(t, []byte(text))) == nil
		_, ps := config.ParseProjectRepos([]byte(text), anchor)
		if schemaOK != (len(ps) == 0) {
			t.Errorf("%s: schema ok = %v, config.ParseProjectRepos problems = %v", entry, schemaOK, ps)
		}
	}
}

// TestSchemasReviewLevelsMatchDecoder is the corpus for L1.3's per-level review
// block and its round count, over both surfaces one file passes: the strict
// decoder a run uses and the published schema an editor or a repository's CI
// checks against. Every block below is written twice — under agent: in a
// repository's file and under defaults.agent: in a project layer — and each
// side must accept or refuse it exactly as the decoder does; a schema that has
// lost the `levels` property (its agent object is closed) or a decoder that has
// lost a rule is a file one surface takes and the other refuses, which is the
// gap TestProjectLayerSchemaArtifactKeys exists for on the keys this release
// adds. The whole-block sample is what catches `levels` deleted from
// fugaro.schema.json: without the property the schema refuses a file that
// carries the block, while the decoder takes it.
func TestSchemasReviewLevelsMatchDecoder(t *testing.T) {
	repoSchema := compile(t, "fugaro.schema.json")
	layerSchema := compile(t, "project-repos.schema.json")
	const head = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	const repoHead = head + "git: { provider: github }\nworkflows:\n  default:\n    commands: { build: make, test: make test }\n"
	anchor := config.ReposAnchor{Project: "acme", GCPProject: "acme-fugaro"}
	repoProblems := func(s string) []config.Problem { _, ps := config.Parse([]byte(s)); return ps }
	layerProblems := func(s string) []config.Problem { _, ps := config.ParseProjectRepos([]byte(s), anchor); return ps }
	check := func(t *testing.T, text string, ok bool, sch *jsonschema.Schema, decode func(string) []config.Problem) {
		t.Helper()
		ps := decode(text)
		if got := len(ps) == 0; got != ok {
			t.Fatalf("the decoder accepted = %v, want %v (problems: %v)", got, ok, ps)
		}
		if got := sch.Validate(yamlInstance(t, []byte(text))) == nil; got != ok {
			t.Errorf("the schema accepted = %v, want %v: the schema and the decoder disagree", got, ok)
		}
	}
	// The block is written under defaults.agent: in a project layer, so the
	// repository's own text is indented by the two spaces defaults: adds.
	atLayer := func(block string) string {
		var b strings.Builder
		for _, line := range strings.Split(strings.TrimSuffix(block, "\n"), "\n") {
			b.WriteString("  " + line + "\n")
		}
		return b.String()
	}
	for _, tc := range []struct {
		name, block string
		ok          bool
	}{
		{
			"the whole block",
			"agent:\n  levels:\n    l1: { effort: medium }\n    l2: { effort: high, focus: the public API and its callers }\n    l3: { effort: xhigh }\n  adversarial_rounds: 4\n",
			true,
		},
		{"no block", "", true},
		{"a level that is off", "agent:\n  levels:\n    l3: { none: true }\n", true},
		{"a level that is off beside a round count", "agent:\n  levels:\n    l3: { none: true }\n  adversarial_rounds: 5\n", true},
		{"a level that is not a mapping", "agent:\n  levels:\n    l1: claude-haiku-4-5\n", false},
		{"a fourth level", "agent:\n  levels:\n    l4: { effort: high }\n", false},
		{"an unknown key in a level", "agent:\n  levels:\n    l2: { rounds: 2 }\n", false},
		{"a focus over the bound", "agent:\n  levels:\n    l1: { focus: " + strings.Repeat("a", 501) + " }\n", false},
		{"a round count over the bound", "agent: { adversarial_rounds: 11 }\n", false},
		{"a negative round count", "agent: { adversarial_rounds: -1 }\n", false},
		{"a round count that is not a number", "agent: { adversarial_rounds: two }\n", false},
	} {
		t.Run("repo/"+tc.name, func(t *testing.T) {
			check(t, repoHead+tc.block, tc.ok, repoSchema, repoProblems)
		})
		t.Run("layer/"+tc.name, func(t *testing.T) {
			text := head
			if tc.block != "" {
				text += "defaults:\n" + atLayer(tc.block)
			}
			check(t, text, tc.ok, layerSchema, layerProblems)
		})
	}

	// A level's model is the project's from release B on (D3237, D3291; XB3):
	// `agent.levels.lN.model` is a lifted key, so a repository's file that
	// writes one is refused by the schema while the decoder this release ships
	// still reads it and the resolution drops it and names it (release A, XB1).
	// The layer path keeps the key — defaults.agent.levels.lN.model is where
	// the level's model lives now — which is why every row here is the
	// repository's own file, and why the tables above write no model at all.
	for _, tc := range []struct{ name, block string }{
		{"a level's model", "agent:\n  levels:\n    l1: { model: claude-haiku-4-5 }\n"},
		{"a level skipped by its model name", "agent:\n  levels:\n    l3: { model: none }\n"},
		{"a level's model beside another key", "agent:\n  levels:\n    l3: { model: claude-opus-5-5, effort: xhigh }\n"},
	} {
		t.Run("repo/schema stricter/"+tc.name, func(t *testing.T) {
			text := repoHead + tc.block
			if ps := repoProblems(text); len(ps) != 0 {
				t.Errorf("the decoder refused it, and release A still reads a repository's level model: %v", ps)
			}
			if err := repoSchema.Validate(yamlInstance(t, []byte(text))); err == nil {
				t.Error("fugaro.schema.json accepted a repository's agent.levels.lN.model, and the level's model is the project's from release B on (D3237)")
			}
		})
	}

	// Two asymmetries, pinned as the facts they are rather than left unsampled.
	//
	// The layer schema is the stricter side for a round count of 0, which the
	// layer's own decoder reads as unset (validateLayer's != 0 rule, the rule
	// defaults.agent.review_rounds has too): the schema's minimum of 1 mirrors
	// review_rounds', and a project layer writing the key as 0 says nothing a
	// project layer has to say.
	// A repository's own file admits 0, as its decoder does: 0 is unset, and a
	// written 0 is how a repository replaces a number the project layer set
	// (a layer's scalars replace whole).
	{
		check(t, repoHead+"agent: { adversarial_rounds: 0 }\n", true, repoSchema, repoProblems)
		text := head + "defaults:\n  agent: { adversarial_rounds: 0 }\n"
		if ps := layerProblems(text); len(ps) != 0 {
			t.Errorf("the decoder refused defaults.agent.adversarial_rounds: 0: %v", ps)
		}
		if err := layerSchema.Validate(yamlInstance(t, []byte(text))); err == nil {
			t.Error("the layer schema accepted defaults.agent.adversarial_rounds: 0, and it is the stricter side here")
		}
	}
	//
	// The schema is the looser side for `none: true` beside another key, which
	// config.ReviewLevels.Validate refuses at both paths — a level that is off
	// has no settings — and which $defs.level says in its own description that
	// it cannot express. The repository's row writes `focus` beside it,
	// because a repository's file writes no model at all from release B (the
	// section above); in the layer, which may write one, `model: none` is the
	// same switch written the other way with the same asymmetry: the schema
	// reads `model` as any model ID, and the decoder refuses the block.
	for _, tc := range []struct {
		name, text string
		sch        *jsonschema.Schema
		decode     func(string) []config.Problem
	}{
		{"repo", repoHead + "agent:\n  levels:\n    l2: { none: true, focus: x }\n", repoSchema, repoProblems},
		{"layer", head + "defaults:\n  agent:\n    levels:\n      l2: { none: true, model: claude-opus-5-5 }\n", layerSchema, layerProblems},
		{"layer, model: none beside another key", head + "defaults:\n  agent:\n    levels:\n      l2: { model: none, focus: x }\n", layerSchema, layerProblems},
	} {
		t.Run("schema looser/"+tc.name, func(t *testing.T) {
			if ps := tc.decode(tc.text); len(ps) == 0 {
				t.Error("the decoder accepted none: true beside another key")
			}
			if err := tc.sch.Validate(yamlInstance(t, []byte(tc.text))); err != nil {
				t.Errorf("the schema refused it, and it is the looser side here: %v", err)
			}
		})
	}
}

// TestInputCapCeilingsAgreeWithGo ties both schemas' inputs bounds to the Go
// ceilings they mirror (config.MaxInputFiles, MaxInputBytes and
// MaxInputTotalBytes, applied by validateInputs): the numbers are separate
// copies in each schema, so a raised ceiling in Go would otherwise leave the
// schema silently stricter — an editor refusing a cap fugaro accepts — with
// no test to notice.
func TestInputCapCeilingsAgreeWithGo(t *testing.T) {
	for _, tc := range []struct{ file, root string }{
		{"fugaro.schema.json", "workflow"},
		{"project-repos.schema.json", "template"},
	} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		at := func(v any, path ...string) any {
			for _, k := range path {
				m, ok := v.(map[string]any)
				if !ok {
					t.Fatalf("%s: no %v", tc.file, path)
				}
				v = m[k]
			}
			return v
		}
		in := at(doc, "$defs", tc.root, "properties", "inputs", "properties")
		for _, c := range []struct {
			name string
			want int64
		}{
			{"max_files", config.MaxInputFiles},
			{"max_bytes", config.MaxInputBytes},
			{"max_total_bytes", config.MaxInputTotalBytes},
		} {
			p, ok := in.(map[string]any)[c.name].(map[string]any)
			if !ok {
				t.Fatalf("%s: inputs.%s is not an object", tc.file, c.name)
			}
			if got, ok := p["maximum"].(float64); !ok || int64(got) != c.want {
				t.Errorf("%s: inputs.%s maximum = %v, config has %d", tc.file, c.name, p["maximum"], c.want)
			}
			if got, ok := p["minimum"].(float64); !ok || got != 0 {
				t.Errorf("%s: inputs.%s minimum = %v, want 0", tc.file, c.name, p["minimum"])
			}
		}
	}
}

// TestRecipeSchemaArtifactStepsMatchGo pins the schema's step shapes for the
// artifact steps against recipe.Parse for every mode: a plan or render step
// is mode: artifact's own, so [render] under mode: implement (or with no mode
// at all, which is implement) is refused by both. The steps oneOf has to
// list artifactSteps for an artifact recipe to have a shape at all, and the
// schema's own branch is what stops that alternative admitting the step in
// the other two modes; testdata/recipe/invalid/render-implement.yaml pins the
// same thing through the corpus instead, so it can never be relaxed to a
// shape- fixture the schema test skips.
func TestRecipeSchemaArtifactStepsMatchGo(t *testing.T) {
	sch := compile(t, "recipe.schema.json")
	const outs = "outputs:\n  globs: [\"out/*.png\"]\n"
	for _, tc := range []struct{ name, text string }{
		{"implement names render", "version: 1\nname: a\nmode: implement\nsteps:\n  - render: {}\n"},
		{"no mode names render", "version: 1\nname: a\nsteps:\n  - render: {}\n"},
		{"no mode names plan then render", "version: 1\nname: a\nsteps:\n  - plan: {}\n  - render: {}\n"},
		{"review names render", "version: 1\nname: a\nmode: review\nsteps:\n  - render: {}\n"},
		{"artifact renders", "version: 1\nname: a\nmode: artifact\n" + outs + "steps:\n  - render: {}\n"},
		{"artifact plans then renders", "version: 1\nname: a\nmode: artifact\n" + outs + "steps:\n  - plan: {}\n  - render: {}\n"},
		{"artifact renders twice", "version: 1\nname: a\nmode: artifact\n" + outs + "steps:\n  - render: {}\n  - render: {}\n"},
		{"artifact without outputs", "version: 1\nname: a\nmode: artifact\nsteps:\n  - render: {}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schemaOK := sch.Validate(yamlInstance(t, []byte(tc.text))) == nil
			_, ps := recipe.Parse([]byte(tc.text))
			if schemaOK != (len(ps) == 0) {
				t.Errorf("schema ok = %v, recipe.Parse problems = %v", schemaOK, ps)
			}
		})
	}
}

// TestRecipeSchemaDigestStepsMatchGo pins the schema's step shape for the
// digest step against recipe.Parse for every mode: the shape is exactly
// [digest, review] in a mode: implement recipe (the catalog's run-digest),
// and the two modes that already pin their own steps — mode: review to one
// review, mode: artifact to a render — are what refuse it elsewhere, so the
// steps oneOf's digest alternative needs no branch of its own.
func TestRecipeSchemaDigestStepsMatchGo(t *testing.T) {
	sch := compile(t, "recipe.schema.json")
	const outs = "outputs:\n  globs: [\"out/*.png\"]\n"
	for _, tc := range []struct{ name, text string }{
		{"no mode digests then reviews", "version: 1\nname: a\nsteps:\n  - digest: {}\n  - review: {}\n"},
		{"implement digests then reviews", "version: 1\nname: a\nmode: implement\nsteps:\n  - digest: {}\n  - review: {}\n"},
		{"review digests then reviews", "version: 1\nname: a\nmode: review\nsteps:\n  - digest: {}\n  - review: {}\n"},
		{"artifact digests then reviews", "version: 1\nname: a\nmode: artifact\n" + outs + "steps:\n  - digest: {}\n  - review: {}\n"},
		{"digest alone", "version: 1\nname: a\nsteps:\n  - digest: {}\n"},
		{"digest then first line then review", "version: 1\nname: a\nsteps:\n  - digest: {}\n  - first_line: {}\n  - review: {}\n"},
		{"check then digest then review", "version: 1\nname: a\nsteps:\n  - check: { command: test }\n  - digest: {}\n  - review: {}\n"},
		{"digest twice then review", "version: 1\nname: a\nsteps:\n  - digest: {}\n  - digest: {}\n  - review: {}\n"},
		{"digest with options", "version: 1\nname: a\nsteps:\n  - digest: { max_rounds: 2 }\n  - review: {}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schemaOK := sch.Validate(yamlInstance(t, []byte(tc.text))) == nil
			_, ps := recipe.Parse([]byte(tc.text))
			if schemaOK != (len(ps) == 0) {
				t.Errorf("schema ok = %v, recipe.Parse problems = %v", schemaOK, ps)
			}
		})
	}
}

// TestRecipeSchemaHandOverStepsMatchGo pins the schema's step shape for the
// hand_over review (the escalation's escalate recipe) against recipe.Parse,
// position by position: hand_over only removes the fix round after the
// review, so the review carrying it sits exactly where a review without a
// bounce sits, and every shape the key contradicts — a bounce, an adversarial
// step after it, mode: review — is refused by both. A schema wider than the
// parser accepts a recipe file the CLI would refuse, and one that is narrower
// refuses a recipe that runs.
func TestRecipeSchemaHandOverStepsMatchGo(t *testing.T) {
	sch := compile(t, "recipe.schema.json")
	const outs = "outputs:\n  globs: [\"out/*.png\"]\n"
	for _, tc := range []struct{ name, text string }{
		{"hand over alone", "version: 1\nname: a\nsteps:\n  - review: { hand_over: true }\n"},
		{"hand over with rounds", "version: 1\nname: a\nsteps:\n  - review: { max_rounds: 1, hand_over: true }\n"},
		{"check then hand over", "version: 1\nname: a\nsteps:\n  - check: { command: test }\n  - review: { hand_over: true }\n"},
		{"first line then hand over", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - review: { hand_over: true }\n"},
		{"check then first line then hand over", "version: 1\nname: a\nsteps:\n  - check: { command: test }\n  - first_line: {}\n  - review: { hand_over: true }\n"},
		{"digest then hand over", "version: 1\nname: a\nsteps:\n  - digest: {}\n  - review: { hand_over: true }\n"},
		{"hand over false", "version: 1\nname: a\nsteps:\n  - review: { hand_over: false }\n"},
		{"hand over with a bounce", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - review: { hand_over: true, bounce: first_line }\n"},
		{"a step after the hand over", "version: 1\nname: a\nsteps:\n  - review: { hand_over: true }\n  - adversarial: {}\n"},
		{"hand over with an unknown knob", "version: 1\nname: a\nsteps:\n  - review: { hand_over: true, rounds: 2 }\n"},
		{"hand over twice", "version: 1\nname: a\nsteps:\n  - review: { hand_over: true }\n  - review: { hand_over: true }\n"},
		{"hand over in mode review", "version: 1\nname: a\nmode: review\nsteps:\n  - review: { hand_over: true }\n"},
		{"hand over in mode artifact", "version: 1\nname: a\nmode: artifact\n" + outs + "steps:\n  - review: { hand_over: true }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schemaOK := sch.Validate(yamlInstance(t, []byte(tc.text))) == nil
			_, ps := recipe.Parse([]byte(tc.text))
			if schemaOK != (len(ps) == 0) {
				t.Errorf("schema ok = %v, recipe.Parse problems = %v", schemaOK, ps)
			}
		})
	}
}

// TestRecipeSchemaRebaseStepsMatchGo pins the schema's step shape for the
// rebase step (the escalation's rebase recipe) against recipe.Parse: the step
// is the whole run — [rebase] in a mode: implement recipe — so anything it is
// put beside, a second rebase, an option on it, the two modes that pin their
// own steps, is refused by both. A schema wider than the parser accepts a
// recipe file the CLI would refuse, and one that is narrower refuses a recipe
// that runs.
func TestRecipeSchemaRebaseStepsMatchGo(t *testing.T) {
	sch := compile(t, "recipe.schema.json")
	const outs = "outputs:\n  globs: [\"out/*.png\"]\n"
	for _, tc := range []struct{ name, text string }{
		{"rebase alone", "version: 1\nname: a\nsteps:\n  - rebase: {}\n"},
		{"rebase with a null body", "version: 1\nname: a\nsteps:\n  - rebase:\n"},
		{"implement rebases", "version: 1\nname: a\nmode: implement\nsteps:\n  - rebase: {}\n"},
		{"rebase then review", "version: 1\nname: a\nsteps:\n  - rebase: {}\n  - review: {}\n"},
		{"first line then rebase", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - rebase: {}\n"},
		{"rebase twice", "version: 1\nname: a\nsteps:\n  - rebase: {}\n  - rebase: {}\n"},
		{"rebase with an option", "version: 1\nname: a\nsteps:\n  - rebase: { max_rounds: 2 }\n"},
		{"rebase in mode review", "version: 1\nname: a\nmode: review\nsteps:\n  - rebase: {}\n"},
		{"rebase in mode artifact", "version: 1\nname: a\nmode: artifact\n" + outs + "steps:\n  - rebase: {}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schemaOK := sch.Validate(yamlInstance(t, []byte(tc.text))) == nil
			_, ps := recipe.Parse([]byte(tc.text))
			if schemaOK != (len(ps) == 0) {
				t.Errorf("schema ok = %v, recipe.Parse problems = %v", schemaOK, ps)
			}
		})
	}
}

// TestRecipeSchemaAdversarialStepsMatchGo pins the schema's step shape for
// the adversarial step (review level 3, D720) against recipe.Parse, shape by
// shape: the step comes after the review and last of all, so the schema has
// to accept it exactly where the parser does — with or without a first_line
// step before the pair, with or without the leading check, and with the
// bounce only where a first_line step exists to bounce to. A schema wider
// than the parser accepts a recipe file the CLI would refuse, and one that is
// narrower refuses a recipe that runs.
func TestRecipeSchemaAdversarialStepsMatchGo(t *testing.T) {
	sch := compile(t, "recipe.schema.json")
	for _, tc := range []struct{ name, text string }{
		{"review then adversarial", "version: 1\nname: a\nsteps:\n  - review: {}\n  - adversarial: {}\n"},
		{"first line then the pair", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - review: {}\n  - adversarial: {}\n"},
		{"check before the pair", "version: 1\nname: a\nsteps:\n  - check: { command: test }\n  - review: {}\n  - adversarial: {}\n"},
		{"check before all three", "version: 1\nname: a\nsteps:\n  - check: { command: test }\n  - first_line: {}\n  - review: {}\n  - adversarial: {}\n"},
		{"both bounce", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - review: { bounce: first_line }\n  - adversarial: { bounce: first_line }\n"},
		{"only the adversarial bounces", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - review: {}\n  - adversarial: { bounce: first_line }\n"},
		{"rounds on both", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - review: { max_rounds: 3 }\n  - adversarial: { max_rounds: 10 }\n"},
		{"adversarial before the review", "version: 1\nname: a\nsteps:\n  - adversarial: {}\n  - review: {}\n"},
		{"adversarial without a review", "version: 1\nname: a\nsteps:\n  - adversarial: {}\n"},
		{"adversarial twice", "version: 1\nname: a\nsteps:\n  - review: {}\n  - adversarial: {}\n  - adversarial: {}\n"},
		{"a step after the adversarial", "version: 1\nname: a\nsteps:\n  - review: {}\n  - adversarial: {}\n  - first_line: {}\n"},
		{"adversarial bounce with no first line", "version: 1\nname: a\nsteps:\n  - review: {}\n  - adversarial: { bounce: first_line }\n"},
		{"adversarial bounce on the wrong target", "version: 1\nname: a\nsteps:\n  - first_line: {}\n  - review: {}\n  - adversarial: { bounce: review }\n"},
		{"adversarial rounds over the maximum", "version: 1\nname: a\nsteps:\n  - review: {}\n  - adversarial: { max_rounds: 11 }\n"},
		{"adversarial with an unknown knob", "version: 1\nname: a\nsteps:\n  - review: {}\n  - adversarial: { rounds: 2 }\n"},
		{"adversarial in a mode review recipe", "version: 1\nname: a\nmode: review\nsteps:\n  - review: {}\n  - adversarial: {}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schemaOK := sch.Validate(yamlInstance(t, []byte(tc.text))) == nil
			_, ps := recipe.Parse([]byte(tc.text))
			if schemaOK != (len(ps) == 0) {
				t.Errorf("schema ok = %v, recipe.Parse problems = %v", schemaOK, ps)
			}
		})
	}
}

func TestFugaroSchemaLayeredCorpus(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	for _, f := range globAll(t, "../testdata/config/layered/valid/*.yaml") {
		data, _ := os.ReadFile(f)
		if err := sch.Validate(yamlInstance(t, data)); err != nil {
			t.Errorf("%s: schema rejects a valid layered config: %v", f, err)
		}
	}
}

// TestTaskSchemaPlanTaskMatchesTheGoRule ties the task schema's `plan_task`
// property to the Go rule it mirrors (task.PlanTaskProblem's own list: at
// least two "/"-separated elements, each matching task.PlanTaskElemRE, at
// most task.MaxPlanTaskBytes bytes). The schema is a second copy of that
// shape, and without this a change to the Go rule would drift from it with
// only the corpus fixtures noticing: a property that is too wide accepts a
// task.json the launcher would refuse to write, and one that is too narrow
// refuses a task.json it does write, which is the defect that made this
// property necessary -- task.schema.json is additionalProperties: false, so
// a launch with --plan-task wrote a document this schema rejected.
//
// Mutation (run, restored): widen the schema's pattern to `^[^/]+/[^/]+$`,
// or set maxLength to 256, and this fails naming the side that drifted.
func TestTaskSchemaPlanTaskMatchesTheGoRule(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]struct {
			Pattern   string `json:"pattern"`
			MaxLength int    `json:"maxLength"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	p, ok := doc.Properties["plan_task"]
	if !ok {
		t.Fatal("task.schema.json has no plan_task property: a launch with --plan-task writes a task.json this schema refuses (additionalProperties: false)")
	}
	// One element, as task.PlanTaskElemRE writes it (its anchors are the
	// whole pattern's here, so they come off), then the whole id: at least
	// two of them.
	elem := strings.TrimSuffix(strings.TrimPrefix(task.PlanTaskElemRE.String(), "^"), "$")
	if want := "^" + elem + "(/" + elem + ")+$"; p.Pattern != want {
		t.Errorf("schema pattern %q != task.PlanTaskProblem's own shape %q (task.PlanTaskElemRE)", p.Pattern, want)
	}
	if p.MaxLength != task.MaxPlanTaskBytes {
		t.Errorf("schema maxLength %d != task.MaxPlanTaskBytes %d", p.MaxLength, task.MaxPlanTaskBytes)
	}
}

// TestTaskSchemaOAuthTokenMatchesTheGoRules ties the task schema's
// `oauth_token` property to the Go rules it mirrors (config.ClaudeAccountNameRE,
// config.MaxClaudeAccountNameLen and the axis's non-account values,
// config.AnthropicKeyAccount and config.ProviderKeyAccount): the schema
// pattern and maxLength are separate copies, so without this a change to the Go
// rule would drift from the schema with only the corpus fixtures noticing. The
// pattern alone admits 61 characters (it counts repetition units of one or
// two), which is why the bound is a separate maxLength.
//
// The shape rule is one branch of the property's anyOf, the axis's non-account
// values being the others (both are outside the pattern by construction and
// admitting them must not widen the pattern), so the pattern is read out of the
// branches — and the branches that are consts are held to the Go constants
// here, which is what keeps the schema's literals from drifting.
func TestTaskSchemaOAuthTokenMatchesTheGoRules(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]struct {
			MaxLength int `json:"maxLength"`
			AnyOf     []struct {
				Pattern string `json:"pattern"`
				Const   string `json:"const"`
			} `json:"anyOf"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	p, ok := doc.Properties["oauth_token"]
	if !ok {
		t.Fatal("task.schema.json has no oauth_token property")
	}
	if p.MaxLength != config.MaxClaudeAccountNameLen {
		t.Errorf("schema maxLength %d != config.MaxClaudeAccountNameLen %d", p.MaxLength, config.MaxClaudeAccountNameLen)
	}
	var patterns, consts []string
	for _, b := range p.AnyOf {
		if b.Pattern != "" {
			patterns = append(patterns, b.Pattern)
		}
		if b.Const != "" {
			consts = append(consts, b.Const)
		}
	}
	if len(patterns) != 1 || patterns[0] != config.ClaudeAccountNameRE.String() {
		t.Errorf("the oauth_token anyOf's pattern branches = %q, want exactly config.ClaudeAccountNameRE %q: the shape rule is not loosened to admit the sentinel", patterns, config.ClaudeAccountNameRE.String())
	}
	wantConsts := []string{config.AnthropicKeyAccount, config.ProviderKeyAccount}
	if len(consts) != len(wantConsts) || consts[0] != wantConsts[0] || consts[1] != wantConsts[1] {
		t.Errorf("the oauth_token anyOf's const branches = %q, want exactly the axis's non-account values %q: the property admits the project's own key and the project's provider key only as the literals the Go rule admits", consts, wantConsts)
	}
}

// TestTaskSchemaRefusesReservedAccountName: a task's oauth_token may not name
// the account the credentials bundle reserves for the platform's own git
// credential, and — the other direction of the same cross-reader agreement —
// it does admit the axis's non-account values. The decoder is the authority
// (task.Spec.Validate, through config.ReservedClaudeAccountName and the
// non-account values' own case) and the schema is its published copy, so both
// are held to the same fixture here: a name that is legal everywhere else
// passes both, the reserved name and each non-account value's reference twin
// fail or pass both. The field is optional and the document is
// additionalProperties: false, so nothing else in either reader says anything
// about these names.
func TestTaskSchemaRefusesReservedAccountName(t *testing.T) {
	sch := compile(t, "task.schema.json")
	docFor := func(name string) string {
		s := task.Spec{Version: 1, RunID: "20261030-120000-abcd", Repo: "owner/repo-a", Ref: "main", Task: "do it", OAuthToken: name}
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for name, valid := range map[string]bool{
		"acme-personal":               true,
		config.AnthropicKeyAccount:    true,
		config.ProviderKeyAccount:     true,
		config.BitbucketSecret:        false,
		"anthropic-api-key--project2": false, // one character past the sentinel: the const branch is the literal, not a prefix rule
		"provider-key--project2":      false, // and neither is the provider key's branch
	} {
		raw := docFor(name)
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if schemaOK := sch.Validate(inst) == nil; schemaOK != valid {
			t.Errorf("oauth_token: %s: schema accepts = %v, want %v", name, schemaOK, valid)
		}
		if _, parseErr := task.Parse([]byte(raw)); (parseErr == nil) != valid {
			t.Errorf("oauth_token: %s: task.Parse accepts = %v, want %v (%v)", name, parseErr == nil, valid, parseErr)
		}
	}
}

// TestTaskSchemaCompressionOffMatchesTheGoField ties task.schema.json's
// `compression_off` property to the Go field it mirrors (task.Spec.
// CompressionOff, fugaro run --no-compression). The schema is
// additionalProperties: false, so a property missing here, or named
// differently from the Go field's own json tag, makes every task such a launch
// writes schema-invalid — and only the schema's consumers would notice: the
// corpus fixtures would not unless one carries the field (testdata/task/valid/
// compression-off.json now does), and no Go test reads this document. That is
// the defect that made the plan_task and oauth_token properties necessary, one
// field at a time.
//
// The document below is marshalled from task.Spec rather than written out, so
// it reads the Go field's own tag: renaming either side's spelling stops the
// two agreeing, which is the drift this catches.
//
// Mutation (rename the property to `compressionOff` in schemas/task.schema.json):
// the document carrying the field is rejected as an unknown key and this fails.
// TestTaskSchemaContextReposMatchesTheGoRule ties the task schema's
// `context_repos` property to the Go rules it mirrors (task.MaxContextRepos
// and task.ContextReposProblem): the bounds are separate copies, so without
// this a change to either would drift from the published schema with only the
// corpus fixtures noticing — and a task.json the launcher writes is exactly
// what this schema is for. The two are compared on instances rather than on
// the pattern's text: the rule is task.CanonicalRepo's, which the pattern
// cannot carry whole (a "." or ".." element is outside it, as the property's
// own description says), so what must agree is which lists each side lets
// through.
//
// There is no row for an empty list, and there cannot be one: Spec.ContextRepos
// is omitempty, so the writer this test marshals with drops the key and both
// sides see no context_repos at all. A hand-written `"context_repos": []` is
// refused by the schema's minItems and by Spec.Validate alike, and that half is
// pinned where the Go rule lives (internal/task's TestValidateContextRepos).
func TestTaskSchemaContextReposMatchesTheGoRule(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]struct {
			MinItems    int  `json:"minItems"`
			MaxItems    int  `json:"maxItems"`
			UniqueItems bool `json:"uniqueItems"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	p, ok := doc.Properties["context_repos"]
	if !ok {
		t.Fatal("task.schema.json has no context_repos property: a launch with --context writes a task.json this schema refuses (additionalProperties: false)")
	}
	if p.MaxItems != task.MaxContextRepos || p.MinItems != 1 || !p.UniqueItems {
		t.Errorf("context_repos carries minItems %d, maxItems %d, uniqueItems %v; want 1, task.MaxContextRepos (%d) and true",
			p.MinItems, p.MaxItems, p.UniqueItems, task.MaxContextRepos)
	}
	sch := compile(t, "task.schema.json")
	for _, tc := range []struct {
		name  string
		repos []string
	}{
		{"one", []string{"acme/lib"}},
		{"five", []string{"acme/1", "acme/2", "acme/3", "acme/4", "acme/5"}},
		{"six", []string{"acme/1", "acme/2", "acme/3", "acme/4", "acme/5", "acme/6"}},
		{"the same repository twice", []string{"acme/lib", "acme/lib"}},
		{"not a repository", []string{"acme"}},
		{"a trailing slash", []string{"acme/"}},
		{"a .git suffix", []string{"acme/lib.git"}},
		{"a pinned commit", []string{"acme/lib@0123456789abcdef0123456789abcdef01234567"}},
		{"a branch ref", []string{"acme/lib@main"}},
		{"a short commit", []string{"acme/lib@0123456"}},
		{"an upper-case commit", []string{"acme/lib@0123456789ABCDEF0123456789ABCDEF01234567"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := task.Spec{Version: 1, RunID: "20261116-093000-abcd", Repo: "acme/app", Ref: "main", Task: "x", ContextRepos: tc.repos}
			body, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			schemaErr := sch.Validate(inst)
			goErr := spec.Validate()
			if (schemaErr == nil) != (goErr == nil) {
				t.Errorf("schema and task.Validate disagree about %v:\n schema: %v\n go:     %v", tc.repos, schemaErr, goErr)
			}
		})
	}
}

// TestTaskSchemaChangeSetMatchesTheGoRule ties the task schema's `change_set`
// property to the Go rules it mirrors (task.MaxChangeSetMembers and the two
// patterns task.Spec.Validate applies): the bounds and patterns are separate
// copies, so without this a change to either would drift from the published
// schema with only the corpus fixtures noticing — and a task.json the launcher
// writes is exactly what this schema is for (plan task D1).
//
// The comparison is on instances rather than on the document, and it covers
// only what both sides can judge. Three of task.Validate's change-set rules
// are not here because a JSON Schema cannot carry them — no repository twice,
// the ID naming the first member's run, and this run's own repository in the
// list, each of which compares one item of the array against another or
// against a sibling property. They are pinned where the Go rule lives
// (internal/task's TestValidateChangeSet). uniqueItems is the schema's nearest
// reading of the first: it refuses two identical members, which is a subset of
// the repository rule, so it never refuses a list the Go rule accepts.
func TestTaskSchemaChangeSetMatchesTheGoRule(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]struct {
			MinItems    int  `json:"minItems"`
			MaxItems    int  `json:"maxItems"`
			UniqueItems bool `json:"uniqueItems"`
			Properties  map[string]struct {
				MinItems    int  `json:"minItems"`
				MaxItems    int  `json:"maxItems"`
				UniqueItems bool `json:"uniqueItems"`
			} `json:"properties"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	p, ok := doc.Properties["change_set"]
	if !ok {
		t.Fatal("task.schema.json has no change_set property: a launch with --change-set writes a task.json this schema refuses (additionalProperties: false)")
	}
	if _, ok := p.Properties["id"]; !ok {
		t.Error("change_set carries no id property")
	}
	members, ok := p.Properties["members"]
	if !ok {
		t.Fatal("change_set carries no members property")
	}
	if members.MinItems != 2 || members.MaxItems != task.MaxChangeSetMembers || !members.UniqueItems {
		t.Errorf("change_set.members carries minItems %d, maxItems %d, uniqueItems %v; want 2, task.MaxChangeSetMembers (%d) and true",
			members.MinItems, members.MaxItems, members.UniqueItems, task.MaxChangeSetMembers)
	}
	sch := compile(t, "task.schema.json")
	member := func(repo, run string) task.ChangeSetMember {
		return task.ChangeSetMember{Repo: repo, RunID: run}
	}
	for _, tc := range []struct {
		name string
		set  *task.ChangeSet
	}{
		{"two", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("acme/lib", "20261116-140001-beef")}}},
		{"five", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("a/1", "20261116-140001-beef"),
			member("b/2", "20261116-140002-beef"), member("c/3", "20261116-140003-beef"),
			member("d/4", "20261116-140004-beef")}}},
		{"one member", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd")}}},
		{"six members", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("a/1", "20261116-140001-beef"),
			member("b/2", "20261116-140002-beef"), member("c/3", "20261116-140003-beef"),
			member("d/4", "20261116-140004-beef"), member("e/5", "20261116-140005-beef")}}},
		{"an empty member list", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{}}},
		{"an id that is not a run id", &task.ChangeSet{ID: "cs-1", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("acme/lib", "20261116-140001-beef")}}},
		{"a member that is not a repository", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("acme", "20261116-140001-beef")}}},
		{"a member with a trailing slash", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("acme/", "20261116-140001-beef")}}},
		{"a member with a bad run id", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("acme/lib", "run-1")}}},
		{"the same member twice", &task.ChangeSet{ID: "20261116-140000-abcd", Members: []task.ChangeSetMember{
			member("acme/app", "20261116-140000-abcd"), member("acme/app", "20261116-140000-abcd")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := task.Spec{Version: 1, RunID: "20261116-140000-abcd", Repo: "acme/app", Ref: "main", Task: "x", ChangeSet: tc.set}
			body, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			schemaErr := sch.Validate(inst)
			goErr := spec.Validate()
			if (schemaErr == nil) != (goErr == nil) {
				t.Errorf("schema and task.Validate disagree about %+v:\n schema: %v\n go:     %v", tc.set, schemaErr, goErr)
			}
		})
	}
}

func TestTaskSchemaCompressionOffMatchesTheGoField(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(s task.Spec) error {
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	spec := task.Spec{Version: 1, RunID: "20261027-093000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
	if err := validate(spec); err != nil {
		t.Fatalf("schema rejects a task carrying no compression_off: %v", err)
	}
	spec.CompressionOff = true
	if err := validate(spec); err != nil {
		t.Fatalf("schema rejects a task carrying compression_off, which fugaro run --no-compression writes: %v", err)
	}
}

// TestFugaroSchemaAgentCompression is TestFugaroSchemaAgentOAuthToken's shape
// for agent.compression while the key is reserved (headroom-compression plan
// P11): the enum admits "" and nothing else, so the schema refuses the real
// value for the same reason config.Validate does, and the two move together
// when the lift admits "headroom".
func TestFugaroSchemaAgentCompression(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	for text, valid := range map[string]bool{
		head + "agent: { compression: \"\" }\n":     true,
		head + "agent: { review_rounds: 2 }\n":      true,
		head + "agent: { compression: headroom }\n": false,
		head + "agent: { compression: \"off\" }\n":  false,
	} {
		if err := sch.Validate(yamlInstance(t, []byte(text))); (err == nil) != valid {
			t.Errorf("%q: valid = %v, want %v (%v)", text, err == nil, valid, err)
		}
	}
}

// TestFugaroSchemaAgentOAuthToken is X2's reading of the retired account key:
// release 2 drops agent.oauth_token from fugaro.schema.json (R3), so a
// repository's file that writes it is refused at authoring time.
func TestFugaroSchemaAgentOAuthToken(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	for _, text := range []string{
		head + "agent: { oauth_token: acme-personal }\n",
		head + "agent: { oauth_token: default }\n",
	} {
		if err := sch.Validate(yamlInstance(t, []byte(text))); err == nil {
			t.Errorf("%q: accepted, want the retired key refused (X2)", text)
		}
	}
}

// TestSchemaDropsReservedOAuthTokenName is X2's reading of the reserved-name
// rule: agent.oauth_token is retired in release 2 (R3), so the schema refuses
// the key outright. The decoder judges the file as written and then drops the
// key, so a legal account name decides nothing and a reserved one is still
// refused at the path.
func TestSchemaDropsReservedOAuthTokenName(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	const head = "version: 1\nproject: aurora\ngit: { provider: github }\nagent: { oauth_token: "
	const tail = " }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n"
	for _, name := range []string{"acme-personal", config.BitbucketSecret, config.AnthropicKeyAccount, config.ProviderKeyAccount} {
		if err := sch.Validate(yamlInstance(t, []byte(head+name+tail))); err == nil {
			t.Errorf("agent.oauth_token: %s: schema accepts the retired key", name)
		}
	}
	if cfg, ps := config.Parse([]byte(head + "acme-personal" + tail)); len(ps) > 0 || cfg.Agent.OAuthToken != "" {
		t.Errorf("a legal account name: Parse = %v, %v, want the key dropped", cfg.Agent.OAuthToken, ps)
	}
	for _, name := range []string{config.BitbucketSecret, config.AnthropicKeyAccount, config.ProviderKeyAccount} {
		if _, ps := config.Parse([]byte(head + name + tail)); len(ps) == 0 {
			t.Errorf("agent.oauth_token: %s: Parse accepts a reserved name", name)
		}
	}
}

// TestResultSchemaAcceptsCacheFields (P12): the run's prompt-cache read and
// write token totals are part of the cost object. Pinned separately from
// TestResultSchemaAcceptsRunnerRecords so a later edit that tightens cost's
// additionalProperties fails here, naming the field, rather than only there.
func TestResultSchemaAcceptsCacheFields(t *testing.T) {
	sch := compile(t, "result.schema.json")
	head := `{"version":1,"run_id":"20261027-100000-abcd","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1.23,"started_at":"2026-10-27T10:00:00Z","cost":{"model_usd":1.23,"compute_usd":0,"compute_estimated":false,"total_usd":1.23,"estimate":true,"model_basis":"api-list"`
	validate := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(head + lit + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	for _, lit := range []string{``, `,"cache_read_tokens":400`, `,"cache_write_tokens":50`, `,"cache_read_tokens":400,"cache_write_tokens":50`} {
		if err := validate(lit); err != nil {
			t.Errorf("schema rejects cost%s: %v", lit, err)
		}
	}
	for _, lit := range []string{`,"cache_read_tokens":-1`, `,"cache_write_tokens":"50"`} {
		if err := validate(lit); err == nil {
			t.Errorf("schema accepts cost%s", lit)
		}
	}
}

// TestResultSchemaAcceptsModelTokens (G1.1, F8): the run's cost object carries
// the tokens per model a repricing of the run reads. The field is additive and
// optional -- a record written before it existed has none, and one whose run no
// path filled has none either -- and each model's entry carries the same five
// counts. Pinned here beside the cache totals for their reason: cost's
// additionalProperties is false, so a field the record writes and the schema
// does not name is a record the schema rejects.
func TestResultSchemaAcceptsModelTokens(t *testing.T) {
	sch := compile(t, "result.schema.json")
	head := `{"version":1,"run_id":"20261027-100000-abcd","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1.23,"started_at":"2026-10-27T10:00:00Z","cost":{"model_usd":1.23,"compute_usd":0,"compute_estimated":false,"total_usd":1.23,"estimate":true,"model_basis":"api-list"`
	validate := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(head + lit + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	entry := `{"input":1200,"output":340,"cache_read":40000,"cache_write_5m":900,"cache_write_1h":100}`
	for _, lit := range []string{
		``, // a record written before the field existed
		`,"model_tokens":{}`,
		`,"model_tokens":{"claude-opus-5-5":` + entry + `}`,
		// A model whose path could not split its cache writes, or that used
		// none: the counts are zeroes, not absent members.
		`,"model_tokens":{"claude-haiku-4-5":{"input":10,"output":5,"cache_read":0,"cache_write_5m":0,"cache_write_1h":0}}`,
		`,"model_tokens":{"claude-opus-5-5":` + entry + `,"claude-haiku-4-5":{"input":10,"output":5,"cache_read":0,"cache_write_5m":0,"cache_write_1h":0}}`,
	} {
		if err := validate(lit); err != nil {
			t.Errorf("schema rejects cost%s: %v", lit, err)
		}
	}
	for _, lit := range []string{
		// A short entry is a truncated write, not a model that used no
		// tokens: the writer always writes all five counts.
		`,"model_tokens":{"claude-opus-5-5":{"input":1200,"output":340,"cache_read":40000,"cache_write_5m":900}}`,
		`,"model_tokens":{"claude-opus-5-5":{"input":1200,"output":340,"cache_read":40000,"cache_write_5m":900,"cache_write_1h":100,"web_searches":3}}`,
		`,"model_tokens":{"claude-opus-5-5":{"input":-1,"output":340,"cache_read":40000,"cache_write_5m":900,"cache_write_1h":100}}`,
		`,"model_tokens":{"claude-opus-5-5":{"input":"1200","output":340,"cache_read":40000,"cache_write_5m":900,"cache_write_1h":100}}`,
		`,"model_tokens":{"claude-opus-5-5":3}`,
		`,"model_tokens":[` + entry + `]`,
	} {
		if err := validate(lit); err == nil {
			t.Errorf("schema accepts cost%s", lit)
		}
	}
}

// TestResultSchemaAcceptsServiceTiers: the run's cost object carries the
// service tiers its calls came back at that the price table has no
// multiplier for (design §6.1). Those calls were charged conservatively, so
// the names are what explains the figure the record holds -- on a provider
// route nothing else does. Pinned here for the same reason the cache totals
// are: cost's additionalProperties is false, so a field the record writes
// and the schema does not name is a record the schema rejects.
func TestResultSchemaAcceptsServiceTiers(t *testing.T) {
	sch := compile(t, "result.schema.json")
	head := `{"version":1,"run_id":"20261027-100000-abcd","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1.23,"started_at":"2026-10-27T10:00:00Z","cost":{"model_usd":1.23,"compute_usd":0,"compute_estimated":false,"total_usd":1.23,"estimate":true,"model_basis":"api-list"`
	validate := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(head + lit + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	for _, lit := range []string{``, `,"service_tiers":["usage.service_tier \"priority\""]`, `,"service_tiers":[]`,
		// The record bounds the names it carries: past eight distinct
		// tiers the last entry counts the rest instead of naming them,
		// and that entry is an ordinary non-empty string to the schema.
		`,"service_tiers":["usage.service_tier \"a\"","+12 more"]`} {
		if err := validate(lit); err != nil {
			t.Errorf("schema rejects cost%s: %v", lit, err)
		}
	}
	for _, lit := range []string{`,"service_tiers":"priority"`, `,"service_tiers":[7]`, `,"service_tiers":[""]`} {
		if err := validate(lit); err == nil {
			t.Errorf("schema accepts cost%s", lit)
		}
	}
}

// TestResultSchemaCostSpendFields (spend-accuracy SA1.0, F7, D2650): the run's
// cost object carries the provider's own figure by serving model, the price
// table's band under the calls that carried one, and the number of calls that
// carried none. They are additive and optional -- a record written before them
// has none, and so has a run whose calls reported no cost -- and pinned here,
// beside the cache totals, for their reason: cost's additionalProperties is
// false, so a field the runner writes and the schema does not name is a record
// the schema rejects, and the runner's own record is where SA1.5 writes them.
func TestResultSchemaCostSpendFields(t *testing.T) {
	sch := compile(t, "result.schema.json")
	head := `{"version":1,"run_id":"20261027-100000-abcd","status":"succeeded","stage":"writeback","outcome":"ready","cost_usd":1.23,"started_at":"2026-10-27T10:00:00Z","cost":{"model_usd":1.23,"compute_usd":0,"compute_estimated":false,"total_usd":1.23,"estimate":true,"model_basis":"api-list"`
	validate := func(lit string) error {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(head + lit + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	for _, lit := range []string{
		``, // a record written before the fields existed
		`,"reported_by":{"deepseek/deepseek-v4.1-flash":4.04}`,
		// A run whose calls reported nothing, and one model whose report is
		// zero: an empty map and a zero are figures, not absences.
		`,"reported_by":{}`,
		`,"reported_by":{"deepseek/deepseek-v4.1-flash":0}`,
		`,"table_lo_usd":3.6`,
		`,"table_hi_usd":5.1`,
		// A run whose every call carried a report, and one whose calls
		// carried none: 0 is a count, not an absent field.
		`,"unreported_calls":0`,
		`,"unreported_calls":2`,
		`,"reported_by":{"deepseek/deepseek-v4.1-flash":4.04,"deepseek/deepseek-v4-pro":0.02},"table_lo_usd":3.6,"table_hi_usd":5.1,"unreported_calls":2`,
		// The band's ends are equal for a model the catalog does not price,
		// which is what a record of one reports.
		`,"table_lo_usd":0.3,"table_hi_usd":0.3`,
	} {
		if err := validate(lit); err != nil {
			t.Errorf("schema rejects cost%s: %v", lit, err)
		}
	}
	for _, lit := range []string{
		`,"reported_by":{"deepseek/deepseek-v4.1-flash":-0.01}`,
		`,"reported_by":{"deepseek/deepseek-v4.1-flash":"4.04"}`,
		`,"reported_by":[4.04]`,
		`,"table_lo_usd":-1`,
		`,"table_hi_usd":"5.1"`,
		`,"unreported_calls":-1`,
		`,"unreported_calls":1.5`,
		`,"unreported_calls":"2"`,
	} {
		if err := validate(lit); err == nil {
			t.Errorf("schema accepts cost%s", lit)
		}
	}
}

// TestTaskSchemaBaseBranchMatchesTheGoRule ties the task schema's
// `base_branch` property to the Go rule it mirrors (config.ValidBranchName,
// the one validator fugaro.yaml's git.base_branch, the installation
// config's base_branch and the policy node's are all held to). The schema
// is a second copy of that shape, and task.schema.json is
// additionalProperties: false, so without this property a launch that
// carries a project default base branch writes a task.json this schema
// rejects -- and without the test, the two copies drift silently.
func TestTaskSchemaBaseBranchMatchesTheGoRule(t *testing.T) {
	sch := compile(t, "task.schema.json")
	doc := func(b string) any {
		return yamlInstance(t, []byte(`{"version":1,"run_id":"20260926-221530-a1b2","repo":"acme/app","ref":"main","task":"x","base_branch":`+strconv.Quote(b)+`}`))
	}
	for _, b := range []string{"main", "master", "release/1.2", "feature/JIRA-123_x.y", "_x", "develop"} {
		if !config.ValidBranchName(b) {
			t.Fatalf("fixture %q is not a valid branch name", b)
		}
		if err := sch.Validate(doc(b)); err != nil {
			t.Errorf("the schema rejects base_branch %q, which config.ValidBranchName accepts: %v", b, err)
		}
	}
	for _, b := range []string{"--upload-pack=x", "a..b", "$(id)", "x y", "/x", ".hidden", "main.lock", "x/", "x.", "a//b"} {
		if config.ValidBranchName(b) {
			t.Fatalf("fixture %q is a valid branch name", b)
		}
		if err := sch.Validate(doc(b)); err == nil {
			t.Errorf("the schema accepts base_branch %q, which config.ValidBranchName refuses", b)
		}
	}
}

// TestFugaroSchemaGovernance: the governance block's shape, inline snippets
// like TestSchemaBudgetBlock. Every bound is config.validateGovernance's too:
// a stage budget is a fraction of the per-run cap and never the cap itself
// (G6), and 0 (or null) is "unset" in both, so a file may say "no value" the
// way it says it everywhere else.
func TestFugaroSchemaGovernance(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	base := "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  s: { commands: { build: make, test: make } }\n"
	for _, c := range []struct {
		gov string
		ok  bool
	}{
		{"governance: { review_ratio: 3, review_floor_calls: 10, max_subagents: 2 }", true},
		{"governance: { stage_budget: { implement: 0.6, review: 0.4, fix: 0.25 } }", true},
		{"governance: { stage_tokens: { implement: 1000000, review: 500000, fix: 250000 } }", true},
		{"governance: { stage_timeout: { implement: 30m, review: 1h30m, fix: 10m } }", true},
		{"governance:", true},
		{"governance: {}", true},
		{"governance: { review_ratio: }", true},
		{"governance: { review_ratio: 0 }", true},
		{"governance: { max_subagents: 0 }", true},
		{"governance: { stage_budget: { implement: 0 } }", true},
		{"governance: { review_ratio: -1 }", false},
		{"governance: { review_ratio: 2.5 }", false},
		{"governance: { review_ratios: 3 }", false},
		{"governance: { stage_budget: { implement: 1 } }", false},
		{"governance: { stage_budget: { implement: 1.5 } }", false},
		{"governance: { stage_budget: { review: -0.5 } }", false},
		{"governance: { stage_budget: { verify: 0.5 } }", false},
		{"governance: { stage_tokens: { plan: 1000 } }", false},
		{"governance: { stage_tokens: { review: -1 } }", false},
		{"governance: { stage_timeout: { render: 5m } }", false},
		{"governance: { stage_timeout: { fix: 5x } }", false},
		{"governance: { tiers: { trivial: { max_subagents: 3 } } }", true},
		{"governance: { tiers: { trivial: { expected_usd: 0.25, expected_minutes: 10, max_subagents: 3 }, small: { expected_usd: 1, expected_minutes: 30, max_subagents: 3 }, medium: { expected_usd: 3, expected_minutes: 90 }, large: { expected_usd: 8, expected_minutes: 240 } } }", true},
		{"governance: { tiers: {} }", true},
		{"governance: { tiers: { enormous: { max_subagents: 3 } } }", false},
		{"governance: { tiers: { small: { expected_dollars: 1 } } }", false},
		{"governance: { tiers: { small: { expected_usd: -1 } } }", false},
		{"governance: { tiers: { small: { expected_minutes: -1 } } }", false},
		{"governance: { tiers: { small: { max_subagents: 101 } } }", false},
		{"governance: 0.7", false},
		{"governance: { stage_budget: 0.7 }", false},
	} {
		err := sch.Validate(yamlInstance(t, []byte(base+c.gov+"\n")))
		if (err == nil) != c.ok {
			t.Errorf("%s: schema err = %v, want ok=%v", c.gov, err, c.ok)
		}
	}
}

// TestProjectLayerSchemaGovernance: the layer's own top-level governance
// block, the same shape and the same bounds (project-repos.schema.json's
// copy, like rigor). The layer is where the guardrails are loosened, so a
// looser value than Fugaro's default is valid here and a repository's own
// file may only tighten it -- which is the merge's rule, not the schema's:
// the schema refuses what no run could use, and the merge refuses the
// loosening.
func TestProjectLayerSchemaGovernance(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	head := "version: 1\nproject: aurora\ngcp_project: proj-1234\n"
	for _, c := range []struct {
		gov string
		ok  bool
	}{
		{"governance: { review_ratio: 20, max_subagents: 12 }", true},
		{"governance: { stage_budget: { implement: 0.9 } }", true},
		{"governance: { stage_timeout: { review: 45m } }", true},
		{"governance: { tiers: { trivial: { expected_usd: 0.5, expected_minutes: 20, max_subagents: 3 } } }", true},
		{"governance: { review_ratio: -1 }", false},
		{"governance: { stage_budget: { implement: 1 } }", false},
		{"governance: { stage_timeout: { implement: 5x } }", false},
		{"governance: { review_ratio: 3, typo: 1 }", false},
		{"governance: { tiers: { enormous: { max_subagents: 3 } } }", false},
		{"governance: { tiers: { small: { expected_minutes: -1 } } }", false},
		{"defaults:\n  governance: { review_ratio: 3 }", false},
	} {
		err := sch.Validate(yamlInstance(t, []byte(head+c.gov+"\n")))
		if (err == nil) != c.ok {
			t.Errorf("%s: schema err = %v, want ok=%v", c.gov, err, c.ok)
		}
	}
}

// TestSchemaGovernanceTiersMatchTheGoVocabulary ties both governance blocks'
// `tiers` object to internal/tier and to policy: the tier names are the only
// properties and are tier.Tiers, and each tier's own three keys are the policy
// keys the merge records (KeyExpectedUSD, KeyExpectedMinutes, KeyMaxSubagents)
// with no fourth. A tier added to the vocabulary without the schemas — or a
// key added to a tier — would otherwise be a name the decoder refuses while
// the published schema, the surface a repository's CI checks against, still
// accepts it.
func TestSchemaGovernanceTiersMatchTheGoVocabulary(t *testing.T) {
	wantTiers := make([]string, 0, len(tier.Tiers))
	for _, tt := range tier.Tiers {
		wantTiers = append(wantTiers, string(tt))
	}
	wantKeys := []string{policy.KeyExpectedUSD, policy.KeyExpectedMinutes, policy.KeyMaxSubagents}
	slices.Sort(wantKeys)
	for _, file := range []string{"fugaro.schema.json", "project-repos.schema.json"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Properties map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"properties"`
			Defs map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"$defs"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		gov, ok := doc.Properties["governance"]
		if !ok {
			t.Fatalf("%s: no governance block", file)
		}
		var tiers struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if raw, ok := gov.Properties["tiers"]; !ok {
			t.Fatalf("%s: no governance.tiers property", file)
		} else if err := json.Unmarshal(raw, &tiers); err != nil {
			t.Fatal(err)
		}
		var gotTiers []string
		for name := range tiers.Properties {
			gotTiers = append(gotTiers, name)
		}
		slices.Sort(gotTiers)
		sorted := slices.Clone(wantTiers)
		slices.Sort(sorted)
		if !slices.Equal(gotTiers, sorted) {
			t.Errorf("%s: governance.tiers properties %v != tier.Tiers %v", file, gotTiers, sorted)
		}
		limits, ok := doc.Defs["tierLimits"]
		if !ok {
			t.Fatalf("%s: no tierLimits def", file)
		}
		var gotKeys []string
		for name := range limits.Properties {
			gotKeys = append(gotKeys, name)
		}
		slices.Sort(gotKeys)
		if !slices.Equal(gotKeys, wantKeys) {
			t.Errorf("%s: tierLimits properties %v != the policy keys %v", file, gotKeys, wantKeys)
		}
	}
}

// TestSchemaGovernanceBoundsMatchGo: the counting keys of the block carry an
// upper bound in both schemas and the same bound in config.validateGovernance,
// so the two surfaces a file meets — `fugaro validate`, which reads Go, and
// the published schema a repository's CI may check against — refuse the same
// numbers. A bound only one of them knows is a red check nobody can reproduce
// from the file, or a number a run reads that the schema called impossible.
// The stage budgets are excluded on purpose: a fraction is bounded by the
// stageFraction def (under 1), which validateGovernance checks directly, with
// no Go figure to hold equal.
//
// A tier's max_subagents is held to the same bound as the untiered
// governance.max_subagents: one stage fans out no further because a run
// declared a tier, so the schema and validateGovernance must refuse the same
// figures for both.
func TestSchemaGovernanceBoundsMatchGo(t *testing.T) {
	for _, tc := range []struct {
		file    string
		maximum map[string]int
	}{
		{"fugaro.schema.json", map[string]int{
			"review_ratio":       config.MaxReviewRatio,
			"review_floor_calls": config.MaxReviewFloorCalls,
			"max_subagents":      config.MaxGovernanceSubagents,
		}},
		{"project-repos.schema.json", map[string]int{
			"review_ratio":       config.MaxReviewRatio,
			"review_floor_calls": config.MaxReviewFloorCalls,
			"max_subagents":      config.MaxGovernanceSubagents,
		}},
	} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		gov, ok := doc["properties"].(map[string]any)["governance"].(map[string]any)
		if !ok {
			t.Fatalf("%s: no governance block", tc.file)
		}
		props, _ := gov["properties"].(map[string]any)
		for key, want := range tc.maximum {
			got, ok := props[key].(map[string]any)["maximum"].(float64)
			if !ok {
				t.Errorf("%s: governance.%s has no maximum", tc.file, key)
				continue
			}
			if int(got) != want {
				t.Errorf("%s: governance.%s maximum = %v, want %d (config's bound)", tc.file, key, got, want)
			}
		}
		tokens, ok := doc["$defs"].(map[string]any)["stageTokens"].(map[string]any)
		if !ok {
			t.Fatalf("%s: no stageTokens def", tc.file)
		}
		if got, _ := tokens["maximum"].(float64); int(got) != config.MaxStageTokens {
			t.Errorf("%s: stageTokens maximum = %v, want %d (config's bound)", tc.file, got, config.MaxStageTokens)
		}
		limits, ok := doc["$defs"].(map[string]any)["tierLimits"].(map[string]any)
		if !ok {
			t.Fatalf("%s: no tierLimits def", tc.file)
		}
		tierProps, _ := limits["properties"].(map[string]any)
		sub, _ := tierProps["max_subagents"].(map[string]any)
		got, ok := sub["maximum"].(float64)
		if !ok {
			t.Errorf("%s: tierLimits.max_subagents has no maximum", tc.file)
		} else if int(got) != config.MaxGovernanceSubagents {
			t.Errorf("%s: tierLimits.max_subagents maximum = %v, want %d (config's bound)", tc.file, got, config.MaxGovernanceSubagents)
		}
	}
}

// TestResultSchemaTierMatchesTheGoVocabulary pins result.schema.json's tier
// block to the Go side in both directions: the tier enum to tier.Tiers (the one
// closed vocabulary the task spec, the configuration and the CLI share), and
// the two figures' bound to the one the configuration side has, which is a
// floor and no ceiling. An enum narrower than the vocabulary is a result.json a
// consumer validating against the published schema refuses, while a value only
// the enum knows is a tier no run can carry; and a ceiling only the record's
// schema knows is a result.json the runner wrote and a repository's CI calls
// impossible, because the project layer may loosen a tier past any figure
// Fugaro ships.
//
// It is the same pin TestSchemaGovernanceTiersMatchTheGoVocabulary makes for
// the configuration's governance.tiers, on the record's own copy of the tier.
func TestResultSchemaTierMatchesTheGoVocabulary(t *testing.T) {
	want := make([]string, 0, len(tier.Tiers))
	for _, tt := range tier.Tiers {
		want = append(want, string(tt))
	}
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	block, ok := doc["properties"].(map[string]any)["tier"].(map[string]any)
	if !ok {
		t.Fatal("result.schema.json: no tier block")
	}
	props, _ := block["properties"].(map[string]any)
	raw, ok := props["tier"].(map[string]any)["enum"].([]any)
	if !ok {
		t.Fatal(`result.schema.json: tier.tier has no enum`)
	}
	var got []string
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("result.schema.json: tier.tier enum entry %v is not a string", v)
		}
		got = append(got, s)
	}
	if !sameStrings(got, want) {
		t.Errorf("result.schema.json tier.tier = %v, internal/tier's Tiers = %v", got, want)
	}
	// The two figures are bounded below and not above, which is the bound the
	// configuration side has: validateGovernance refuses a negative or
	// non-finite expectation and nothing else, on purpose, because the project
	// layer may loosen a tier and an expectation above the per-run cap is still
	// only an expectation (G6). A maximum here would be a record the runner can
	// legally write and its own published schema rejects — and a repository's
	// CI would report a result.json the run itself produced.
	for _, key := range []string{"expected_usd", "expected_minutes"} {
		spec, _ := props[key].(map[string]any)
		if _, ok := spec["maximum"]; ok {
			t.Errorf("result.schema.json: tier.%s carries a maximum, which the configuration side has none of", key)
		}
		if minimum, ok := spec["minimum"].(float64); !ok || minimum != 0 {
			t.Errorf("result.schema.json: tier.%s minimum = %v, want 0", key, spec["minimum"])
		}
	}
	// A figure the project layer may write and the run resolved is a record the
	// schema has to accept: the per-run cap, never the schema, is what stops a
	// run whose expectation is larger than it.
	lit := `{"version":1,"run_id":"20261028-170609-abcd","status":"succeeded","stage":"finalize","outcome":"ready","cost_usd":0,"started_at":"2026-10-28T17:06:09Z",` +
		`"tier":{"tier":"large","expected_usd":5000,"expected_minutes":20000}}`
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(lit))
	if err != nil {
		t.Fatal(err)
	}
	if err := compile(t, "result.schema.json").Validate(inst); err != nil {
		t.Errorf("a record carrying a tier expectation the configuration side permits does not validate: %v", err)
	}
}

// TestResultSchemaExpectedScopeMatchesTheGoRules (plan T8.3, spec §3): the
// record's expected_scope echoes the task's own field, and result.schema.json
// carries the same bounds and the same blank rule task.schema.json does. The
// schema is additionalProperties: false, so without the property every record a
// scoped run writes is schema-invalid for every consumer of the published
// document; and a bound that drifted between the two documents would let a
// reader of one accept what the writer of the other never wrote.
func TestResultSchemaExpectedScopeMatchesTheGoRules(t *testing.T) {
	data, err := os.ReadFile("result.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var scope struct {
		MaxItems int `json:"maxItems"`
		Items    struct {
			Pattern   string `json:"pattern"`
			MaxLength int    `json:"maxLength"`
		} `json:"items"`
	}
	if raw, ok := doc.Properties["expected_scope"]; !ok {
		t.Fatal("result.schema.json has no expected_scope property")
	} else if err := json.Unmarshal(raw, &scope); err != nil {
		t.Fatal(err)
	}
	if scope.MaxItems != task.MaxDeclaredPaths {
		t.Errorf("schema expected_scope maxItems %d != task.MaxDeclaredPaths %d", scope.MaxItems, task.MaxDeclaredPaths)
	}
	if scope.Items.MaxLength != task.MaxDeclaredPathBytes {
		t.Errorf("schema expected_scope items maxLength %d != task.MaxDeclaredPathBytes %d", scope.Items.MaxLength, task.MaxDeclaredPathBytes)
	}
	if scope.Items.Pattern != `\S` {
		t.Errorf("schema expected_scope items pattern %q does not refuse a blank entry, which Spec.Validate does", scope.Items.Pattern)
	}

	// The schema decides what a consumer accepts, so it is asked directly: the
	// scope a run's task declared is a record the document admits, and the
	// shapes the parser refuses — a blank entry, an entry past the byte bound,
	// a list past the count — are refused here too.
	sch := compile(t, "result.schema.json")
	record := func(scope string) string {
		return `{"version":1,"run_id":"20261028-170609-abcd","status":"succeeded","stage":"finalize","outcome":"ready",` +
			`"cost_usd":0,"started_at":"2026-10-28T17:06:09Z","expected_scope":` + scope + `}`
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(record(`["internal/digest/**","docs/*.md"]`)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Errorf("a record carrying the scope its task declared does not validate: %v", err)
	}
	for _, tc := range []struct {
		name  string
		scope string
	}{
		{"a blank entry", `["internal/digest/**","  "]`},
		{"an entry past the byte bound", `["` + strings.Repeat("a", task.MaxDeclaredPathBytes+1) + `"]`},
		{"a list past the count", `[` + strings.TrimSuffix(strings.Repeat(`"a.go",`, task.MaxDeclaredPaths+1), ",") + `]`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(record(tc.scope)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("the schema accepts %s, which the task parser refuses", tc.name)
		}
	}
}

// TestTaskSchemaABBlock: task.schema.json carries the pair block (model A/B
// A1.1) in both arms and refuses the shapes task.Spec.Validate refuses. The
// schema is additionalProperties: false, so without the property every task a
// sampled launch writes — the only tasks that carry `ab` — is schema-invalid
// for every consumer of the published document.
func TestTaskSchemaABBlock(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(t *testing.T, ab *task.AB) error {
		t.Helper()
		s := task.Spec{Version: 1, RunID: "20261029-120000-abcd", Repo: "owner/repo-a", Ref: "main", Task: "do it", AB: ab}
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	const pairID = "20261029-120000-abcd"
	const championRun = "20261028-090000-1a2b"
	challenger := &task.AB{PairID: pairID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
		Challenger: "invented-challenger-1", ChallengerSource: task.ABChallengerOwner}
	// The slot and the champion's run (D728, B1.1): a coder pair is the block
	// A1.1 wrote, spelled with the slot or without it, and a review pair is a
	// challenger naming the champion it replays (B1.2).
	coder := *challenger
	coder.Slot = task.ABSlotCoder
	reviewer := *challenger
	reviewer.Slot, reviewer.ChampionRun = task.ABSlotL2, championRun
	for _, tc := range []struct {
		name string
		ab   *task.AB
	}{
		{"no block", nil},
		{"a champion", &task.AB{PairID: pairID, Arm: task.ABArmChampion}},
		{"a champion of a review pair", &task.AB{PairID: pairID, Arm: task.ABArmChampion, Slot: task.ABSlotL2}},
		{"a challenger", challenger},
		{"a coder pair spelled out", &coder},
		{"a challenger at a review slot", &reviewer},
	} {
		if err := validate(t, tc.ab); err != nil {
			t.Errorf("schema rejects %s: %v", tc.name, err)
		}
	}
	noPublish := *challenger
	noPublish.Publish = ""
	noModel := *challenger
	noModel.Challenger = ""
	championPublishing := task.AB{PairID: pairID, Arm: task.ABArmChampion, Publish: task.ABPublishNone}
	championWithModel := task.AB{PairID: pairID, Arm: task.ABArmChampion, Challenger: "invented-challenger-1"}
	championWithSource := task.AB{PairID: pairID, Arm: task.ABArmChampion, ChallengerSource: task.ABChallengerOwner}
	unknownArm := *challenger
	unknownArm.Arm = "shadow"
	emptyPair := *challenger
	emptyPair.PairID = ""
	blankPair := *challenger
	blankPair.PairID = "   "
	blankModel := *challenger
	blankModel.Challenger = " "
	unknownSource := *challenger
	unknownSource.ChallengerSource = "repo"
	unknownSlot := *challenger
	unknownSlot.Slot = "l4"
	reviewerNoRun := reviewer
	reviewerNoRun.ChampionRun = ""
	reviewerBadRun := reviewer
	reviewerBadRun.ChampionRun = "not-a-run-id"
	coderWithRun := coder
	coderWithRun.ChampionRun = championRun
	championWithRun := task.AB{PairID: pairID, Arm: task.ABArmChampion, Slot: task.ABSlotL2, ChampionRun: championRun}
	for _, tc := range []struct {
		name string
		ab   *task.AB
	}{
		{"a challenger with no publish", &noPublish},
		{"a challenger with no model", &noModel},
		{"a champion that publishes", &championPublishing},
		{"a champion naming a model", &championWithModel},
		{"a champion naming a source", &championWithSource},
		{"an unknown arm", &unknownArm},
		{"an empty pair_id", &emptyPair},
		{"a blank pair_id", &blankPair},
		{"a blank challenger model", &blankModel},
		{"an unknown challenger_source", &unknownSource},
		{"an unknown slot", &unknownSlot},
		{"a reviewer-slot challenger with no champion run", &reviewerNoRun},
		{"a reviewer-slot challenger naming no run ID", &reviewerBadRun},
		{"a coder pair's challenger naming a champion run", &coderWithRun},
		{"a champion naming a champion run", &championWithRun},
	} {
		if err := validate(t, tc.ab); err == nil {
			t.Errorf("schema accepts %s", tc.name)
		}
	}
	// A key inside the block that is not one of its seven, and a block beside
	// the override the challenger may never travel as: the block is
	// additionalProperties: false like the document around it, and the
	// overrides exclusion is task.Spec.Validate's own rule (D555).
	for _, raw := range []string{
		`{"version":1,"run_id":"20261029-120000-abcd","repo":"owner/repo-a","ref":"main","task":"do it",` +
			`"overrides":{},"ab":{"pair_id":"20261029-120000-abcd","arm":"champion","publish_rate":0.05}}`,
		`{"version":1,"run_id":"20261029-120000-abcd","repo":"owner/repo-a","ref":"main","task":"do it",` +
			`"overrides":{"model":"invented-champion-1"},` +
			`"ab":{"pair_id":"20261029-120000-abcd","arm":"champion"}}`,
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("schema accepts %s", raw)
		}
	}
}

// TestResultSchemaABBlock: a record carrying the pair block and the patch
// object's own two facts validates, a record carrying none of them validates
// too (the fields are additive, so version stays 1), and the patch object is
// the key it is rather than free text.
func TestResultSchemaABBlock(t *testing.T) {
	sch := compile(t, "result.schema.json")
	at := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	validate := func(t *testing.T, rec runstore.Record) error {
		t.Helper()
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	base := runstore.Record{Version: 1, RunID: "20261029-120000-abcd", Repo: "owner/repo-a",
		Status: runstore.StatusSucceeded, Stage: "writeback", Outcome: runstore.OutcomeReady,
		CostUSD: 1.25, StartedAt: at}
	if err := validate(t, base); err != nil {
		t.Fatalf("schema rejects a record with no ab block: %v", err)
	}
	// A challenger records the shadow arm and the patch it uploaded; a
	// champion records its own arm and its patch. The slot and the champion's
	// run are the pair's own facts (D728, B1.1): a coder pair spells the slot
	// or omits it, and a reviewer pair's challenger names the run it replayed.
	for _, ab := range []*task.AB{
		{PairID: base.RunID, Arm: task.ABArmChampion},
		{PairID: base.RunID, Arm: task.ABArmChampion, Slot: task.ABSlotL2},
		{PairID: base.RunID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
			Challenger: "invented-challenger-1", ChallengerSource: task.ABChallengerOwner},
		{PairID: base.RunID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
			Challenger: "invented-challenger-1", ChallengerSource: task.ABChallengerOwner,
			Slot: task.ABSlotCoder},
		{PairID: base.RunID, Arm: task.ABArmChallenger, Publish: task.ABPublishNone,
			Challenger: "invented-challenger-1", ChallengerSource: task.ABChallengerOwner,
			Slot: task.ABSlotL3, ChampionRun: "20261028-090000-1a2b"},
	} {
		rec := base
		rec.AB = ab
		rec.PatchObject = "runs/owner-repo-a/" + base.RunID + "/ab/patch.diff"
		rec.PatchTruncated = true
		if err := validate(t, rec); err != nil {
			t.Fatalf("schema rejects a record carrying %+v: %v", ab, err)
		}
	}
	rec := base
	rec.AB = &task.AB{PairID: base.RunID, Arm: "shadow"}
	if err := validate(t, rec); err == nil {
		t.Error("schema accepts an unknown arm on a record")
	}
	// The patch object is the key it is, and the truncation flag means
	// nothing without one: a record that stored no patch cannot say the patch
	// it does not name was cut (patch_object's pattern and patch_truncated's
	// dependentRequired).
	rec = base
	rec.AB, rec.PatchTruncated = &task.AB{PairID: base.RunID, Arm: task.ABArmChampion}, true
	if err := validate(t, rec); err == nil {
		t.Error("schema accepts patch_truncated with no patch_object")
	}
	rec = base
	rec.AB, rec.PatchObject = &task.AB{PairID: base.RunID, Arm: task.ABArmChampion}, "patch.diff"
	if err := validate(t, rec); err == nil {
		t.Error("schema accepts a patch_object that is not the run's own key")
	}
}

// TestABSchemaEnumsMatchTheGoVocabulary ties both schemas' ab enums to the Go
// constants they mirror: the schema and internal/task are separate copies of
// one closed vocabulary, so without this a value added on one side would drift
// from the other with only the fixtures noticing — and the two documents must
// agree with each other, since a pair's task and its record carry the same
// block.
func TestABSchemaEnumsMatchTheGoVocabulary(t *testing.T) {
	read := func(file string) map[string][]string {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		raw, ok := doc.Properties["ab"]
		if !ok {
			t.Fatalf("%s has no ab property: a sampled task or record is schema-invalid (additionalProperties: false)", file)
		}
		var ab struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &ab); err != nil {
			t.Fatal(err)
		}
		out := map[string][]string{}
		for name, p := range ab.Properties {
			out[name] = p.Enum
		}
		return out
	}
	want := map[string][]string{
		"arm":               {string(task.ABArmChampion), string(task.ABArmChallenger)},
		"publish":           {string(task.ABPublishNone)},
		"challenger_source": {string(task.ABChallengerOwner)},
		// The slot (D728, B1.1) is a vocabulary like the other three: a slot
		// added to Go and not to the schemas would make every task and record
		// carrying it schema-invalid, which is the drift this test exists for.
		"slot": {string(task.ABSlotCoder), string(task.ABSlotL1), string(task.ABSlotL2), string(task.ABSlotL3)},
	}
	for _, file := range []string{"task.schema.json", "result.schema.json"} {
		got := read(file)
		for name, e := range want {
			if !slices.Equal(got[name], e) {
				t.Errorf("%s: ab.%s enum = %v, want %v (internal/task's own constants)", file, name, got[name], e)
			}
		}
	}
}

// TestSchemaCoversSpecAuthor: task.schema.json's `author` property and
// task.Spec.Author agree, on the shape and on which documents they accept.
// The schema is additionalProperties: false, so a property missing here
// makes every task that carries an author schema-invalid, and only the
// schema's consumers would notice — the defect that made the plan_task and
// oauth_token properties necessary, one field at a time (A2a).
//
// The bounds and the field names are read from internal/task's own constants
// and the marshalled struct rather than restated, so a cap moved on one side,
// or a field renamed, stops the two agreeing.
func TestSchemaCoversSpecAuthor(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	raw, ok := doc.Properties["author"]
	if !ok {
		t.Fatal("task.schema.json has no author property: a task carrying one is schema-invalid (additionalProperties: false)")
	}
	var author struct {
		AdditionalProperties *bool    `json:"additionalProperties"`
		Required             []string `json:"required"`
		Properties           map[string]struct {
			Pattern   string `json:"pattern"`
			MaxLength int    `json:"maxLength"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &author); err != nil {
		t.Fatal(err)
	}
	if author.AdditionalProperties == nil || *author.AdditionalProperties {
		t.Error("author does not carry additionalProperties: false: a field inside it would be read by nobody")
	}
	if want := []string{"name", "email"}; !slices.Equal(author.Required, want) {
		t.Errorf("author.required = %v, want %v (task.Person's own two fields)", author.Required, want)
	}
	if got := author.Properties["name"].MaxLength; got != task.MaxAuthorNameLen {
		t.Errorf("author.name maxLength = %d, want task.MaxAuthorNameLen %d", got, task.MaxAuthorNameLen)
	}
	if got := author.Properties["email"].MaxLength; got != task.MaxAuthorEmailLen {
		t.Errorf("author.email maxLength = %d, want task.MaxAuthorEmailLen %d", got, task.MaxAuthorEmailLen)
	}
	// The patterns are the schema's copy of AuthorProblem's own two rules, held
	// against the Go check over a corpus rather than compared as strings: the
	// Go rule is a loop over the fields (which is what lets it say which rule
	// was broken), not an expression, so the two are compared by what they
	// answer. Every case below is inside both caps, which maxLength carries
	// above, so the pattern is the only rule in question.
	nameRE := regexp.MustCompile(author.Properties["name"].Pattern)
	emailRE := regexp.MustCompile(author.Properties["email"].Pattern)
	for _, tc := range []struct {
		name string
		p    task.Person
	}{
		{"a plain pair", task.Person{Name: "person-1", Email: "person-1@example.invalid"}},
		{"a space inside the name", task.Person{Name: "person one", Email: "person.one@example.invalid"}},
		{"a name outside ASCII", task.Person{Name: "Jörg", Email: "jorg@example.invalid"}},
		{"the name and the address at both caps", task.Person{Name: strings.Repeat("a", task.MaxAuthorNameLen), Email: strings.Repeat("a", task.MaxAuthorEmailLen-6) + "@b.co"}},
		{"a blank name", task.Person{Name: "  ", Email: "person-1@example.invalid"}},
		{"a name of one tab", task.Person{Name: "\t", Email: "person-1@example.invalid"}},
		{"a newline in the name", task.Person{Name: "person-1\nperson-2", Email: "person-1@example.invalid"}},
		{"an angle bracket in the name", task.Person{Name: "person-1 <person-2>", Email: "person-1@example.invalid"}},
		{"a control character in the email", task.Person{Name: "person-1", Email: "person\x1b-1@example.invalid"}},
		{"an email with no @", task.Person{Name: "person-1", Email: "person-1.example.invalid"}},
		{"an email with two @", task.Person{Name: "person-1", Email: "person-1@example.invalid@x"}},
		{"an email with an empty local part", task.Person{Name: "person-1", Email: "@example.invalid"}},
		{"an email with an empty domain", task.Person{Name: "person-1", Email: "person-1@"}},
	} {
		byPattern := nameRE.MatchString(tc.p.Name) && emailRE.MatchString(tc.p.Email)
		byGoRule := task.AuthorProblem(tc.p) == ""
		if byPattern != byGoRule {
			t.Errorf("%s: schema pattern accepts = %v, task.AuthorProblem accepts = %v (%s)", tc.name, byPattern, byGoRule, task.AuthorProblem(tc.p))
		}
	}

	sch := compile(t, "task.schema.json")
	// Both readers see the same document: the schema validates the JSON, and
	// task.Parse is what the runner does with it. A fixture one refuses and
	// the other accepts is the drift this test exists for, so each case
	// asserts both.
	agree := func(t *testing.T, raw string) (schemaErr, parseErr error) {
		t.Helper()
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		_, parseErr = task.Parse([]byte(raw))
		return sch.Validate(inst), parseErr
	}
	docFor := func(a *task.Person) string {
		t.Helper()
		s := task.Spec{Version: 1, RunID: "20261030-120000-abcd", Repo: "owner/repo-a", Ref: "main", Task: "do it", Author: a}
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, tc := range []struct {
		name string
		doc  string
		ok   bool
	}{
		{"no author", docFor(nil), true},
		{"an author", docFor(&task.Person{Name: "person-1", Email: "person-1@example.invalid"}), true},
		{"a name over the cap", docFor(&task.Person{Name: strings.Repeat("a", task.MaxAuthorNameLen+1), Email: "person-1@example.invalid"}), false},
		{"an email over the cap", docFor(&task.Person{Name: "person-1", Email: strings.Repeat("a", task.MaxAuthorEmailLen) + "@example.invalid"}), false},
		{"a blank name", docFor(&task.Person{Name: "   ", Email: "person-1@example.invalid"}), false},
		{"a missing email", `{"version":1,"run_id":"20261030-120000-abcd","repo":"owner/repo-a","ref":"main","task":"do it","overrides":{},"author":{"name":"person-1"}}`, false},
		{"an email with two @", docFor(&task.Person{Name: "person-1", Email: "person-1@example.invalid@x"}), false},
		{"an email with no @", docFor(&task.Person{Name: "person-1", Email: "person-1.example.invalid"}), false},
		{"a newline in the name", docFor(&task.Person{Name: "person-1\nperson-2", Email: "person-1@example.invalid"}), false},
		{"an angle bracket in the name", docFor(&task.Person{Name: "person-1 <person-2>", Email: "person-1@example.invalid"}), false},
		{"a key the block does not have", `{"version":1,"run_id":"20261030-120000-abcd","repo":"owner/repo-a","ref":"main","task":"do it","overrides":{},"author":{"name":"person-1","email":"person-1@example.invalid","login":"person-1"}}`, false},
	} {
		schemaErr, parseErr := agree(t, tc.doc)
		if tc.ok {
			if schemaErr != nil {
				t.Errorf("%s: schema rejects it: %v", tc.name, schemaErr)
			}
			if parseErr != nil {
				t.Errorf("%s: task.Parse rejects it: %v", tc.name, parseErr)
			}
			continue
		}
		if schemaErr == nil {
			t.Errorf("%s: schema accepts it", tc.name)
		}
		if parseErr == nil {
			t.Errorf("%s: task.Parse accepts it", tc.name)
		}
	}
	// The golden bytes: every field of a Person is written when the block is
	// present, so a decoder reading it back cannot mistake a missing field
	// for an empty one.
	if got := docFor(&task.Person{Name: "person-1", Email: "person-1@example.invalid"}); !strings.Contains(got, `"author":{"name":"person-1","email":"person-1@example.invalid"}`) {
		t.Errorf("an author is not written as its two fields: %s", got)
	}
}

// TestSchemaCoversGitAuthor: fugaro.schema.json's git.author enum and
// config's own vocabulary are one list, and the schema and config.Parse
// agree on which files carry a legal value — the schema is what an editor
// validates fugaro.yaml against, the parser is what the launcher does.
//
// The enum carries the empty string as well as config.GitAuthors' two
// values: a file that spells out author: "" says what the key absent says
// (today's behaviour, the run's own identity), and the parser accepts both,
// so a schema that refused one of them would reject a file the CLI runs.
func TestSchemaCoversGitAuthor(t *testing.T) {
	data, err := os.ReadFile("fugaro.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	raw, ok := doc.Properties["git"]
	if !ok {
		t.Fatal("fugaro.schema.json has no git property")
	}
	var git struct {
		Properties map[string]struct {
			// []any, not []string: a JSON null in an enum of strings decodes
			// into "" and would hide the null this test exists to check.
			Enum []any `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &git); err != nil {
		t.Fatal(err)
	}
	got, ok := git.Properties["author"]
	if !ok {
		t.Fatal("fugaro.schema.json has no git.author property: a repository that opts in writes a file this schema rejects (additionalProperties: false)")
	}
	if want := []any{"", nil, config.GitAuthorFugaro, config.GitAuthorLauncher}; !slices.Equal(got.Enum, want) {
		t.Errorf("git.author enum = %v, want %v (config.GitAuthors, with the empty value and an explicit null — the spells budget.mode's enum carries)", got.Enum, want)
	}

	sch := compile(t, "fugaro.schema.json")
	const (
		base   = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { commands: { build: make, test: make } }\n"
		gitKey = "git: { provider: github }"
	)
	for _, tc := range []struct {
		name   string
		author string
		ok     bool
	}{
		{"the key absent", "", true},
		{"fugaro", "author: fugaro", true},
		{"launcher", "author: launcher", true},
		{"the empty value", `author: ""`, true},
		// The two null spells YAML invites and config.Parse reads as the
		// empty value: an empty scalar after the colon, and an explicit null.
		{"the empty scalar", "author:", true},
		{"an explicit null", "author: null", true},
		{"a near miss", "author: Fugaro", false},
		{"a value that is not one of the two", "author: them", false},
	} {
		body := base
		if tc.author != "" {
			body = strings.Replace(base, gitKey, "git: { provider: github, "+tc.author+" }", 1)
		}
		schemaErr := sch.Validate(yamlInstance(t, []byte(body)))
		_, ps := config.Parse([]byte(body))
		if tc.ok {
			if schemaErr != nil {
				t.Errorf("%s: schema rejects it: %v", tc.name, schemaErr)
			}
			if len(ps) > 0 {
				t.Errorf("%s: config.Parse rejects it: %v", tc.name, ps)
			}
			continue
		}
		if schemaErr == nil {
			t.Errorf("%s: schema accepts it", tc.name)
		}
		if len(ps) == 0 {
			t.Errorf("%s: config.Parse accepts it", tc.name)
		}
	}
}

// TestSchemaCoversImageKeyFiles: fugaro.schema.json carries image.key_files,
// with the bounds internal/config enforces, and the two agree — the schema is
// what an editor reads, config.Parse is what a build refuses — over the corpus
// below: the paths that escape the repository, the ones that are patterns
// rather than paths, the ones that are not clean, and the caps.
func TestSchemaCoversImageKeyFiles(t *testing.T) {
	data, err := os.ReadFile("fugaro.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var workflows struct {
		AdditionalProperties json.RawMessage `json:"additionalProperties"`
	}
	if err := json.Unmarshal(doc.Properties["workflows"], &workflows); err != nil {
		t.Fatal(err)
	}
	// The workflow schema is a $ref, so image: sits in $defs, not inline.
	var ref struct {
		Ref string `json:"$ref"`
	}
	if err := json.Unmarshal(workflows.AdditionalProperties, &ref); err != nil {
		t.Fatal(err)
	}
	defName, ok := strings.CutPrefix(ref.Ref, "#/$defs/")
	if !ok {
		t.Fatalf("workflows.additionalProperties = %s, want a $ref into $defs", workflows.AdditionalProperties)
	}
	var def struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(doc.Defs[defName], &def); err != nil {
		t.Fatal(err)
	}
	var image struct {
		Properties map[string]struct {
			Type        string `json:"type"`
			MaxItems    int    `json:"maxItems"`
			UniqueItems bool   `json:"uniqueItems"`
			Items       struct {
				Type      string `json:"type"`
				MaxLength int    `json:"maxLength"`
				Pattern   string `json:"pattern"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(def.Properties["image"], &image); err != nil {
		t.Fatal(err)
	}
	got, hasKey := image.Properties["key_files"]
	if !hasKey {
		t.Fatal("fugaro.schema.json has no image.key_files property: a repository that writes one gets a schema error (additionalProperties: false)")
	}
	if got.Type != "array" || got.Items.Type != "string" || got.MaxItems != 32 || !got.UniqueItems || got.Items.MaxLength != 200 || got.Items.Pattern == "" {
		t.Errorf("image.key_files = %+v, want an array of at most 32 unique strings of at most 200 characters matching a pattern (maxImageKeyFiles, maxImageKeyFilePath)", got)
	}

	sch := compile(t, "fugaro.schema.json")
	const (
		base = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { commands: { build: make, test: make } }\n"
		head = "commands: { build: make, test: make }"
	)
	caps := func(n int) string {
		out := make([]string, n)
		for i := range out {
			out[i] = strconv.Quote(strings.Replace("patches/00.patch", "00", string(rune('a'+i%26))+string(rune('a'+i/26)), 1))
		}
		return strings.Join(out, ", ")
	}
	for _, tc := range []struct {
		name    string
		entries string // the YAML flow sequence, or "" for no image block
		ok      bool
	}{
		{"the key absent", "", true},
		{"one directory", strconv.Quote("patches"), true},
		{"a file and a directory", strconv.Quote(".yarn/patches/left-pad.patch") + ", " + strconv.Quote("vendor"), true},
		{"a space", strconv.Quote("vendor/my tool"), true},
		{"a non-ASCII path", strconv.Quote(strings.Repeat("é", 150)), true},
		{"at the length cap", strconv.Quote(strings.Repeat("a", 200)), true},
		{"at the cap", caps(32), true},
		{"an absolute path", strconv.Quote("/etc/passwd"), false},
		{"a parent segment", strconv.Quote("../outside"), false},
		{"a parent segment in the middle", strconv.Quote("a/../../etc/passwd"), false},
		{"a bare parent", strconv.Quote(".."), false},
		{".git", strconv.Quote(".git/config"), false},
		{"the repository root", strconv.Quote("."), false},
		{"a trailing slash", strconv.Quote("patches/"), false},
		{"a doubled slash", strconv.Quote("a//b"), false},
		{"a dot segment", strconv.Quote("./patches"), false},
		{"a star", strconv.Quote("*.patch"), false},
		{"a doublestar", strconv.Quote("**/*.patch"), false},
		{"a question mark", strconv.Quote("patch?"), false},
		{"a character class", strconv.Quote("p[abc]"), false},
		{"a brace group", strconv.Quote("p{a,b}"), false},
		{"a backslash", strconv.Quote(`a\b`), false},
		{"a control character", strconv.Quote("a\x1bb"), false},
		{"empty", strconv.Quote(""), false},
		{"a duplicate", strconv.Quote("patches") + ", " + strconv.Quote("patches"), false},
		{"over the cap", caps(33), false},
		{"over the length cap", strconv.Quote(strings.Repeat("a", 201)), false},
	} {
		body := base
		if tc.entries != "" {
			body = strings.Replace(base, head, "image: { key_files: ["+tc.entries+"] }, "+head, 1)
		}
		schemaErr := sch.Validate(yamlInstance(t, []byte(body)))
		_, ps := config.Parse([]byte(body))
		if tc.ok {
			if schemaErr != nil {
				t.Errorf("%s: schema rejects it: %v", tc.name, schemaErr)
			}
			if len(ps) > 0 {
				t.Errorf("%s: config.Parse rejects it: %v", tc.name, ps)
			}
			continue
		}
		if schemaErr == nil {
			t.Errorf("%s: schema accepts it", tc.name)
		}
		if len(ps) == 0 {
			t.Errorf("%s: config.Parse accepts it", tc.name)
		}
	}

	// The retired checkout: clone no longer refuses a build key (D3440), so a
	// clone workflow takes image.key_files exactly as a baked one does, and
	// the schema and config.Parse agree again — the clone branch of the
	// schema is gone with the refusal it stood for.
	for _, entries := range []string{"", strconv.Quote("patches")} {
		body := strings.Replace(base, "  app: {", "  app: { checkout: clone,", 1)
		if entries != "" {
			body = strings.Replace(body, head, "image: { key_files: ["+entries+"] }, "+head, 1)
		}
		schemaErr := sch.Validate(yamlInstance(t, []byte(body)))
		_, ps := config.Parse([]byte(body))
		if schemaErr != nil {
			t.Errorf("a clone workflow with key files %s: schema rejects it: %v", entries, schemaErr)
		}
		if len(ps) > 0 {
			t.Errorf("a clone workflow with key files %s: config.Parse rejects it: %v", entries, ps)
		}
	}
}

// TestSchemaCoversCheckoutShared: checkout: shared is the third kind of a
// key IM1 retires (F9), so the schema keeps it in the enum — an editor still
// completes the key and an unmigrated branch still loads — and refuses none
// of the keys a file may write beside it: the dependency layer's setup
// included, since the job's image is its catalog entry's and the key decides
// nothing. The schema and config.Parse agree, key by key.
func TestSchemaCoversCheckoutShared(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	const base = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { checkout: shared, commands: { build: make, test: make } }\n"

	// The enum is the Go constants, so a fourth kind cannot land in one
	// place only.
	var doc struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	data, err := os.ReadFile("fugaro.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var def struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(doc.Defs["workflow"], &def); err != nil {
		t.Fatal(err)
	}
	want := []string{config.CheckoutBaked, config.CheckoutClone, config.CheckoutShared}
	if got := def.Properties["checkout"].Enum; !slices.Equal(got, want) {
		t.Errorf("fugaro.schema.json's checkout enum = %v, want the Go constants %v", got, want)
	}

	for _, tc := range []struct{ name, extra string }{
		{"dependency-layer keys", `image: { apt: [libvips-dev], tools: { node: "24.19.0" }, key_files: [patches], skip_build_scripts: true }, `},
		{"image.setup", `image: { setup: ["make deps"] }, `},
		{"dockerfile", "dockerfile: .fugaro/app.Dockerfile, "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(base, "commands:", tc.extra+"commands:", 1)
			if err := sch.Validate(yamlInstance(t, []byte(body))); err != nil {
				t.Errorf("the schema rejects checkout: shared with %s: %v", tc.name, err)
			}
			if _, ps := config.Parse([]byte(body)); len(ps) != 0 {
				t.Errorf("config.Parse problems = %v, want none: the key decodes and is ignored (IM1)", ps)
			}
		})
	}
}

// TestSchemaDescribesCheckoutSharedAsRetired: the enum keeps shared, so an
// editor still completes the key, and the description has to say what became
// of it — a user who types it is owed the reason, not just a silent pass
// (IM1, F9).
func TestSchemaDescribesCheckoutSharedAsRetired(t *testing.T) {
	desc := schemaDescriptionAt(t, "fugaro.schema.json", "$defs", "workflow", "properties", "checkout")
	for _, want := range []string{"Retired", "all decode and are ignored"} {
		if !strings.Contains(desc, want) {
			t.Errorf("fugaro.schema.json's checkout description does not say %q: %q", want, desc)
		}
	}
}

// TestProjectLayerSchemaCoversCheckoutShared: the same retired kind in the
// other layer. One validateCheckout serves both (config.ParseProjectRepos's
// validateTemplate calls it), so the project layer's template schema accepts
// the same three values, and the shared kind no longer carries rules of its
// own — image.setup included, which the layer may write under any kind. The
// schema and config.ParseProjectRepos agree, key by key (IM1, F9).
func TestProjectLayerSchemaCoversCheckoutShared(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	data, err := os.ReadFile("project-repos.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var def struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(doc.Defs["template"], &def); err != nil {
		t.Fatal(err)
	}
	want := []string{config.CheckoutBaked, config.CheckoutClone, config.CheckoutShared}
	if got := def.Properties["checkout"].Enum; !slices.Equal(got, want) {
		t.Errorf("project-repos.schema.json's template checkout enum = %v, want the Go constants %v", got, want)
	}

	a := config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	const base = "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n    checkout: shared\n    commands: { build: make, test: make }\n"

	for _, tc := range []struct{ name, image string }{
		{"the dependency-layer keys", "image: { apt: [libvips-dev], tools: { node: \"24.19.0\" }, skip_build_scripts: true }"},
		{"image.setup", "image: { setup: [\"./scripts/warm.sh\"] }"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(base, "    commands:", "    "+tc.image+"\n    commands:", 1)
			if err := sch.Validate(yamlInstance(t, []byte(body))); err != nil {
				t.Errorf("the schema rejects a checkout: shared template with %s: %v", tc.name, err)
			}
			if _, ps := config.ParseProjectRepos([]byte(body), a); len(ps) != 0 {
				t.Errorf("config.ParseProjectRepos problems = %v, want none: the key decodes and is ignored (IM1)", ps)
			}
		})
	}
}

// TestTaskSchemaReviewLevelsMatchesTheGoField ties task.schema.json's
// `review_levels` property to the Go type it mirrors (task.Spec.ReviewLevels,
// config.ReviewLevels): the schema is additionalProperties: false, so a
// property missing here, or one of the block's keys named differently from
// the Go field's own JSON tag, makes every task a launcher writes with levels
// schema-invalid — and only the schema's consumers would notice, since no Go
// test reads this document (the defect that made the plan_task, oauth_token
// and compression_off properties necessary, one field at a time).
//
// The enum and the cap are read from config's own constants rather than
// restated, and the documents below are marshalled from task.Spec, so
// renaming either side's spelling, moving the bound or dropping a value from
// the closed set stops the two agreeing.
//
// Mutation (rename the property to `reviewLevels` in schemas/task.schema.json,
// or drop one of the five effort values from its enum): the document carrying
// the block is rejected as an unknown key, or the level at that effort is,
// and this fails.
func TestTaskSchemaReviewLevelsMatchesTheGoField(t *testing.T) {
	data, err := os.ReadFile("task.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	raw, ok := doc.Properties["review_levels"]
	if !ok {
		t.Fatal("task.schema.json has no review_levels property: a task carrying one is schema-invalid (additionalProperties: false)")
	}
	var block struct {
		AdditionalProperties *bool                      `json:"additionalProperties"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &block); err != nil {
		t.Fatal(err)
	}
	if block.AdditionalProperties == nil || *block.AdditionalProperties {
		t.Error("review_levels does not carry additionalProperties: false: a key beside l1, l2 and l3 would be read by nobody")
	}
	if want := []string{"l1", "l2", "l3"}; !sameStrings(keysOf(t, block.Properties), want) {
		t.Errorf("review_levels properties = %v, want %v (config.ReviewLevels' own three levels)", keysOf(t, block.Properties), want)
	}
	// Every level is the one object, by $ref, so the three cannot drift
	// apart from each other.
	for _, level := range []string{"l1", "l2", "l3"} {
		var ref struct {
			Ref string `json:"$ref"`
		}
		if err := json.Unmarshal(block.Properties[level], &ref); err != nil {
			t.Fatal(err)
		}
		if ref.Ref != "#/$defs/level" {
			t.Errorf("review_levels.%s = %q, want a $ref to #/$defs/level, the one level object", level, ref.Ref)
		}
	}
	raw, ok = doc.Defs["level"]
	if !ok {
		t.Fatal("task.schema.json has no $defs.level: every review level's $ref points at nothing")
	}
	var level struct {
		AdditionalProperties *bool `json:"additionalProperties"`
		Properties           map[string]struct {
			Type      string   `json:"type"`
			Enum      []string `json:"enum"`
			MaxLength int      `json:"maxLength"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &level); err != nil {
		t.Fatal(err)
	}
	if level.AdditionalProperties == nil || *level.AdditionalProperties {
		t.Error("$defs.level does not carry additionalProperties: false: a key inside a level would be read by nobody")
	}
	if want := []string{"effort", "focus", "model", "none"}; !sameStrings(keysOf(t, level.Properties), want) {
		t.Errorf("$defs.level properties = %v, want %v (config.LevelSetting's own four keys, `none` being Off's tag)", keysOf(t, level.Properties), want)
	}
	if got := level.Properties["effort"].Enum; !slices.Equal(got, config.Efforts) {
		t.Errorf("$defs.level.effort enum = %v, want config.Efforts %v", got, config.Efforts)
	}
	if got := level.Properties["focus"].MaxLength; got != config.MaxLevelFocusBytes {
		t.Errorf("$defs.level.focus maxLength = %d, want config.MaxLevelFocusBytes %d", got, config.MaxLevelFocusBytes)
	}
	if got := level.Properties["none"].Type; got != "boolean" {
		t.Errorf("$defs.level.none type = %q, want boolean (config.LevelSetting.Off)", got)
	}

	// Both readers see the same document: the schema validates the JSON, and
	// task.Parse is what the runner does with it. The block's own rules are
	// the decoder's, so a document either reader refuses and the other
	// accepts is the drift this test exists for — each case asserts both.
	sch := compile(t, "task.schema.json")
	agree := func(t *testing.T, s task.Spec) (schemaErr, parseErr error) {
		t.Helper()
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		_, parseErr = task.Parse(data)
		return sch.Validate(inst), parseErr
	}
	base := task.Spec{Version: 1, RunID: "20261031-120000-abcd", Repo: "owner/repo-a", Ref: "main", Task: "do it"}
	spec := func(r *config.ReviewLevels) task.Spec {
		s := base
		s.ReviewLevels = r
		return s
	}
	for _, tc := range []struct {
		name string
		s    task.Spec
		ok   bool
	}{
		{"no levels", spec(nil), true},
		{"all three levels", spec(&config.ReviewLevels{
			L1: &config.LevelSetting{Model: "claude-haiku-4-5"},
			L2: &config.LevelSetting{Off: true},
			L3: &config.LevelSetting{Model: "claude-opus-5-5", Effort: "xhigh", Focus: "the migration and its rollback"},
		}), true},
		{"the lowest and the highest effort", spec(&config.ReviewLevels{
			L1: &config.LevelSetting{Effort: config.Efforts[0]},
			L3: &config.LevelSetting{Effort: config.Efforts[len(config.Efforts)-1]},
		}), true},
		{"a focus at the cap in ASCII", spec(&config.ReviewLevels{
			L3: &config.LevelSetting{Focus: strings.Repeat("a", config.MaxLevelFocusBytes)},
		}), true},
		{"an effort outside the closed set", spec(&config.ReviewLevels{
			L3: &config.LevelSetting{Effort: "auto"},
		}), false},
		{"a focus over the cap in ASCII", spec(&config.ReviewLevels{
			L3: &config.LevelSetting{Focus: strings.Repeat("a", config.MaxLevelFocusBytes+1)},
		}), false},
		{"none: true beside a model", spec(&config.ReviewLevels{
			L2: &config.LevelSetting{Off: true, Model: "claude-opus-5-5"},
		}), false},
	} {
		schemaErr, parseErr := agree(t, tc.s)
		if tc.ok && (schemaErr != nil || parseErr != nil) {
			t.Errorf("%s: schema = %v, task.Parse = %v, want both to accept", tc.name, schemaErr, parseErr)
		}
		if !tc.ok && schemaErr == nil && parseErr == nil {
			t.Errorf("%s: both readers accepted the document", tc.name)
		}
	}
}

// keysOf returns m's keys, sorted, for a comparison that does not depend on
// the order a JSON object was written in.
func keysOf[V any](t *testing.T, m map[string]V) []string {
	t.Helper()
	if m == nil {
		t.Fatal("the object has no properties")
	}
	return slices.Sorted(maps.Keys(m))
}

// TestSettingsSchema holds schemas/settings.schema.json to the registry and to
// the command that writes the document. The document's rows are dynamic — one
// per key and scope — so the schema cannot pin them by name; what it can pin,
// and what this test checks, is that the schema loads, that its layer
// vocabulary is settings.Layers (the same list --layer takes) and that its
// $defs.keyDefaults carries every registry key with the default the registry
// gives it. That is the DEFAULT column's contract written down where a
// consumer of the JSON document can read it, and D841's "pinned by a test
// rather than generated": the values are written out here, and this test is
// what makes a row that moves without them red.
//
// The document itself is validated against this schema by
// TestSettingsJSONMatchesSchema in internal/cli, which is where the command
// that writes it lives.
func TestSettingsSchema(t *testing.T) {
	data, err := os.ReadFile("settings.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	defs, ok := doc["$defs"].(map[string]any)
	if !ok {
		t.Fatal("no $defs")
	}
	// A schema that does not compile is a schema nobody can use, and the
	// $refs between $defs are exactly where a hand edit breaks.
	compile(t, "settings.schema.json")

	wantLayers := settings.Layers
	if got := stringsOf(t, defs, "source", "properties", "layer", "enum"); !slices.Equal(got, wantLayers) {
		t.Errorf("$defs.source: the layer enum is %v, and settings.Layers is %v", got, wantLayers)
	}
	// WINS and --why's level name where a value came from, which is a layer of
	// settings.Layers — or `template <name>` when one of the project layer's
	// templates decided it, the spelling config.SourceTemplate holds and spec
	// §2.2 says is config show's own. The two nodes share one definition, so a
	// consumer reads one vocabulary and WINS cannot accept what a level does
	// not.
	dec, ok := defs["decider"].(map[string]any)
	if !ok {
		t.Fatal("no $defs.decider")
	}
	branches, ok := dec["anyOf"].([]any)
	if !ok || len(branches) != 2 {
		t.Fatalf("$defs.decider: want an anyOf of two branches — the layer names and the template form — got %v", dec["anyOf"])
	}
	first, ok := branches[0].(map[string]any)
	if !ok {
		t.Fatalf("$defs.decider: the first branch is %v, not the layer list", branches[0])
	}
	if got := stringsOf(t, first, "enum"); !slices.Equal(got, wantLayers) {
		t.Errorf("$defs.decider: the layer enum is %v, and settings.Layers is %v", got, wantLayers)
	}
	second, ok := branches[1].(map[string]any)
	if !ok {
		t.Fatalf("$defs.decider: the second branch is %v, not the template form", branches[1])
	}
	pattern, _ := second["pattern"].(string)
	re, err := regexp.Compile(pattern)
	if err != nil {
		t.Fatalf("$defs.decider: the template pattern %q does not compile: %v", pattern, err)
	}
	for _, want := range []string{config.SourceTemplate("svc"), config.SourceTemplate("node-web-2")} {
		if !re.MatchString(want) {
			t.Errorf("$defs.decider: the pattern %q refuses %q, which a template source is", pattern, want)
		}
	}
	// A bare `template` is the layer, and the enum's member: the pattern must
	// not be the thing that admits it, or the list would stop being the pin.
	if re.MatchString(settings.LayerTemplate) {
		t.Errorf("$defs.decider: the pattern %q matches %q, so a bare layer name comes in through the template branch", pattern, settings.LayerTemplate)
	}
	for _, tc := range []struct{ def, path string }{
		{"row", "row.properties.wins"},
		{"level", "level.properties.layer"},
	} {
		node := nodeOf(t, defs, strings.Split(tc.path, ".")...)
		if got, _ := node["$ref"].(string); got != "#/$defs/decider" {
			t.Errorf("$defs.%s: %s is %v, and it is the decider vocabulary", tc.def, tc.path, node)
		}
	}

	kd, ok := defs["keyDefaults"].(map[string]any)
	if !ok {
		t.Fatal("no $defs.keyDefaults")
	}
	props, ok := kd["properties"].(map[string]any)
	if !ok {
		t.Fatal("$defs.keyDefaults has no properties")
	}
	rows := settings.Rows()
	if len(props) != len(rows) {
		t.Errorf("$defs.keyDefaults carries %d keys, and the registry has %d rows", len(props), len(rows))
	}
	for _, r := range rows {
		entry, ok := props[r.Key].(map[string]any)
		if !ok {
			t.Errorf("%s: no $defs.keyDefaults entry", r.Key)
			continue
		}
		want := r.Default.Value
		if want == "" {
			want = r.Default.Unset
		}
		if got, _ := entry["default"].(string); got != want {
			t.Errorf("%s: the schema's default is %q, and the registry says %q", r.Key, got, want)
		}
		if got, _ := entry["$comment"].(string); got != r.Default.Const {
			t.Errorf("%s: the schema's $comment is %q, and the registry's constant is %q", r.Key, got, r.Default.Const)
		}
		// The retirement half of an entry (MG5 of
		// docs/model-credentials-routing/implementation-plan.md): a key this
		// release still reads and no longer honours says so, with the sentence
		// the registry carries, and a live key carries no such member. Absent
		// is the live answer, so a consumer that reads a document an older CLI
		// wrote sees the same thing it always did.
		if got, _ := entry["retired"].(string); got != r.RetiredWhy {
			t.Errorf("%s: the schema's retired is %q, and the registry says %q", r.Key, got, r.RetiredWhy)
		}
		delete(props, r.Key)
	}
	for key := range props {
		t.Errorf("$defs.keyDefaults carries %s, and the registry has no such row", key)
	}

	// The writability half of a row (D1102): `writable`, `owner` and
	// `target_layer` are what a consumer draws an edit from, and they are
	// members of the document rather than a list in the consumer because a
	// copy of the CLI's own allowlist is the copy that drifts. Each of the
	// three is a member **added within version 1** (D848), so it is a typed
	// member and deliberately not one `required` names: an older CLI's
	// document, written before they existed, must still validate, which the
	// instance below is.
	rowDef, ok := defs["row"].(map[string]any)
	if !ok {
		t.Fatal("no $defs.row")
	}
	rowRequired := stringsOf(t, rowDef, "required")
	for _, tc := range []struct{ member, typ string }{
		{"writable", "boolean"},
		{"owner", "string"},
		{"target_layer", "string"},
	} {
		node := nodeOf(t, rowDef, "properties", tc.member)
		if got, _ := node["type"].(string); got != tc.typ {
			t.Errorf("$defs.row.%s: type = %v, want %s", tc.member, node["type"], tc.typ)
		}
		if got, _ := node["description"].(string); strings.TrimSpace(got) == "" {
			t.Errorf("$defs.row.%s: no description, and it is the member a consumer reads an edit from", tc.member)
		}
		if slices.Contains(rowRequired, tc.member) {
			t.Errorf("$defs.row.required names %s, and a member added within the version is left out of it so a document an older CLI wrote still validates (D848)", tc.member)
		}
	}
	const olderDoc = `
version: 1
project: aurora
generated_at: "2026-11-01T00:00:00Z"
sources:
  - layer: default
    duration_ms: 0
    status: ok
settings:
  - key: commit_name
    scope: project
    value: Fugaro
    wins: default
    default: {value: Fugaro, source: config.CommitName}
    state: ok
`
	if err := compile(t, "settings.schema.json").Validate(yamlInstance(t, []byte(olderDoc))); err != nil {
		t.Errorf("a document written before writable, owner and target_layer existed does not validate: %v", err)
	}
}

// TestSettingsSchemaCoversPlanningKey: planning.decoupling is the switch the
// parallelism skill reads before it runs the dependency-breaking pass at all
// (docs/contract-first-decoupling, D1813), and it is one key in three schemas
// — a repository's planning: block, the project layer's defaults.planning, and
// the DEFAULT column $defs.keyDefaults is. TestSettingsSchema holds every
// registry key to the third of them; what is checked here is the key itself in
// all three, so a block added to the Go types and to the registry but not to
// the documents is red rather than a corpus gap.
func TestSettingsSchemaCoversPlanningKey(t *testing.T) {
	repo := compile(t, "fugaro.schema.json")
	const repoHead = "version: 1\nproject: acme\ngit: { provider: github }\nworkflows:\n  default:\n    commands: { build: make, test: make test }\n"
	if err := repo.Validate(yamlInstance(t, []byte(repoHead+"planning:\n  decoupling: false\n"))); err != nil {
		t.Errorf("fugaro.schema.json refuses a repository's planning.decoupling: %v", err)
	}
	// The block is closed and the value is a boolean: a misspelt key or a
	// string is what an operator writes by accident, and the decoder's
	// KnownFields would be the only thing left refusing it.
	for _, bad := range []string{
		repoHead + "planning:\n  decoupling: \"false\"\n",
		repoHead + "planning:\n  decouplng: false\n",
	} {
		if err := repo.Validate(yamlInstance(t, []byte(bad))); err == nil {
			t.Errorf("fugaro.schema.json accepts %q", bad)
		}
	}
	for _, tc := range []struct {
		file string
		path []string
	}{
		{"fugaro.schema.json", []string{"properties", "planning", "properties", "decoupling"}},
		{"project-repos.schema.json", []string{"properties", "defaults", "properties", "planning", "properties", "decoupling"}},
	} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		if got, _ := nodeOf(t, doc, tc.path...)["type"].(string); got != "boolean" {
			t.Errorf("%s %v: type = %q, want boolean", tc.file, tc.path, got)
		}
	}
	data, err := os.ReadFile("settings.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	entry := nodeOf(t, doc, "$defs", "keyDefaults", "properties", "planning.decoupling")
	if got, _ := entry["default"].(string); got != "true" {
		t.Errorf("settings.schema.json: the default is %q, and a repository that writes no planning: block has the pass on", got)
	}
	if got, _ := entry["$comment"].(string); got != "config.DefaultPlanningDecoupling" {
		t.Errorf("settings.schema.json: the $comment is %q, and the registry's constant is %q", got, "config.DefaultPlanningDecoupling")
	}
}

// TestSchemasDecodeTheVisionKey (V1, D2003): the fourth model slot is one key
// in three schemas — the project layer's defaults.agent.models, the DEFAULT
// column $defs.keyDefaults is, and, until release B (XB3), a repository's
// agent.models. A consumer of the settings read checks against the documents,
// so a key the Go types carry and a document does not is a configuration the
// CLI accepts and a checker refuses; the value is held to the other three
// slots' shape in each of them, and to nothing more. The repository's file is
// the one of the three that does not carry it: every slot of agent.models is
// lifted (D3237, V1), so the schema refuses it there and the decoder drops it
// on an older ref.
func TestSchemasDecodeTheVisionKey(t *testing.T) {
	const vision = "deepseek/deepseek-v4.1-flash"
	const repoHead = "version: 1\nproject: acme\ngit: { provider: github }\nworkflows:\n  default:\n    commands: { build: make, test: make test }\n"
	const layerHead = "version: 1\nproject: acme\ngcp_project: acme-1a2b3c\n"
	for _, tc := range []struct {
		file string
		sch  *jsonschema.Schema
		head string
		ok   string
		bad  []string
		// lifted is the repository's own spellings of the slot, which release B
		// (XB3) refuses: the project layer states the model and the repository's
		// file writes none, so every one of them is a document this schema
		// turns away whatever the value says.
		lifted []string
	}{
		{
			file: "fugaro.schema.json", sch: compile(t, "fugaro.schema.json"), head: repoHead,
			lifted: []string{
				"agent:\n  models: { vision: " + vision + " }\n",
				"agent:\n  models: { vision: \"two words\" }\n",
				"agent:\n  models: { visions: " + vision + " }\n",
			},
		},
		{
			file: "project-repos.schema.json", sch: compile(t, "project-repos.schema.json"), head: layerHead,
			ok: "defaults:\n  agent:\n    models: { vision: " + vision + " }\n",
			bad: []string{
				"defaults:\n  agent:\n    models: { vision: \"two words\" }\n",
				"defaults:\n  agent:\n    models: { visions: " + vision + " }\n",
			},
		},
	} {
		if err := tc.sch.Validate(yamlInstance(t, []byte(tc.head+tc.ok))); err != nil {
			t.Errorf("%s refuses the vision key: %v", tc.file, err)
		}
		for _, bad := range tc.bad {
			if err := tc.sch.Validate(yamlInstance(t, []byte(tc.head+bad))); err == nil {
				t.Errorf("%s accepts %q", tc.file, bad)
			}
		}
		for _, lifted := range tc.lifted {
			if err := tc.sch.Validate(yamlInstance(t, []byte(tc.head+lifted))); err == nil {
				t.Errorf("%s accepts %q, and a repository's file writes no agent.models slot from release B on (D3237, XB3)", tc.file, lifted)
			}
		}
	}

	data, err := os.ReadFile("settings.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	// Both rows the registry carries: the repository's key and the layer's, each
	// with the default the registry gives it — the one slot whose unset answer
	// is not a model, so the read says so in words rather than naming one.
	for _, key := range []string{"agent.models.vision", "layer.defaults.agent.models.vision"} {
		got, _ := nodeOf(t, doc, "$defs", "keyDefaults", "properties", key)["default"].(string)
		if !strings.HasPrefix(got, "unset = ") || !strings.Contains(got, "cannot read an image") {
			t.Errorf("settings.schema.json %s: the default is %q, want the registry's unset sentence", key, got)
		}
	}
}

// TestSchemasRefuseTheRetiredGrades (docs/grade-engines D4577): the grades
// are gone from both schemas, so a checker refuses a model_grades block in a
// repository's file and in the project layer — the loaders fold one away, and
// fugaro update turns it into engines — while the settings document keeps the
// two lifted model rows the registry still carries.
func TestSchemasRefuseTheRetiredGrades(t *testing.T) {
	const head = "version: 1\nproject: acme\ngit: { provider: github }\nworkflows:\n  default:\n    commands: { build: make, test: make test }\n"
	const layerHead = "version: 1\nproject: acme\ngcp_project: acme-1a2b3c\n"
	const grade = "anthropic/claude-sonnet-5.5"
	for _, tc := range []struct {
		file, head string
		bad        []string
	}{
		{"fugaro.schema.json", head, []string{
			"model_grades: {}\n",
			"model_grades:\n  strong: { access: ai-gateway-main }\n",
			"model_grades:\n  strongest: { model: " + grade + " }\n",
		}},
		{"project-repos.schema.json", layerHead, []string{
			"defaults:\n  model_grades: {}\n",
			"defaults:\n  model_grades:\n    strong: { model: " + grade + ", access: ai-gateway-main }\n",
		}},
	} {
		sch := compile(t, tc.file)
		if err := sch.Validate(yamlInstance(t, []byte(tc.head))); err != nil {
			t.Fatalf("%s refuses the head alone: %v", tc.file, err)
		}
		for _, bad := range tc.bad {
			if err := sch.Validate(yamlInstance(t, []byte(tc.head+bad))); err == nil {
				t.Errorf("%s accepts %q, and the grades are retired", tc.file, bad)
			}
		}
	}

	data, err := os.ReadFile("settings.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	// The two lifted grade models stay registry rows, retired (D4577); the
	// layer's grade rows and the access rows are gone with the grades.
	for _, key := range []string{"model_grades.strong.model", "model_grades.strongest.model"} {
		got, _ := nodeOf(t, doc, "$defs", "keyDefaults", "properties", key)["default"].(string)
		if !strings.HasPrefix(got, "unset = ") || !strings.Contains(got, "retired") {
			t.Errorf("settings.schema.json %s: the default is %q, want the registry's unset sentence", key, got)
		}
	}
	props := nodeOf(t, doc, "$defs", "keyDefaults", "properties")
	for _, key := range []string{
		"model_grades.strong.access", "model_grades.strongest.access",
		"layer.defaults.model_grades.strong.model", "layer.defaults.model_grades.strongest.access",
	} {
		if _, ok := props[key]; ok {
			t.Errorf("settings.schema.json still carries %s", key)
		}
	}
}

// TestSettingsConsoleFixture: console/test/fixtures/settings.json is the answer
// the console's hermetic CLI stub gives `fugaro settings --json`, and the e2e
// spec that drives a setting's edit draws it as the CLI's own read (the
// settings-edit plan's C4, D1118). A fixture that is not a document this CLI can
// print would make that spec prove the window draws an impossible read, and the
// goldens recorded from the same screen would carry its invented words, so the
// fixture is validated against the schema that documents the document -- the
// schema the command's own output is held to by TestSettingsJSONMatchesSchema in
// internal/cli, which is where the command lives.
//
// Two facts the schema states in prose are asserted here instead, because a
// validator cannot read a description: every row's `default` is the registry's
// own string ($defs.keyDefaults, which TestSettingsSchema above pins to
// settings.Rows(), and whose unset sentences are the ones `unset()` writes with
// the `unset = ` prefix, internal/settings/registry.go), and the answer is the
// one the console's row asks for -- `settings --json` and the two project flags,
// with no `--repo` (contract §6.19) -- so every row is project-scoped, and the
// built-in layer is the one every read lists first (a layer that was not read is
// not listed, and the registry in memory is not a read: settingsRead.sources).
//
// Three more are rules one member of the document keeps about another, which the
// schema can only hold one member at a time to: a row the read had to resolve
// carries **the one level that decided it** and a row of the built-in default
// carries none (settingsRead.projectRow appends the winning layer's own, and
// only when a layer won); the layer a row won is **a layer this document's own
// `sources` list read**, because a layer that was not read is not listed and a
// row cannot win one that answered nothing; and the project layer is **the cache**
// in this read -- readLayerCache is its one writer and settingsCloudLayers, the
// read's one cloud call, is empty until S2 fills it -- so a document listing it
// says `cached <age> ago` and every row it decided carries that age in its state
// (staleState). Each of the three was wrong in the fixture this test was added
// for, and the schema validated it anyway.
//
// Four more are the members a consumer draws the edit from (D1102), and they
// are the CLI's answer rather than the fixture's: `target_layer` is the layer a
// write with no --layer lands in -- a Tighten key is a ceiling and lands in the
// project layer when it has one, else the local config, and every other key
// lands in the narrowest of repo, project and local it may be set in (D2605) --
// which is what settingsDefaultLayer answers for `settings set` and what the
// read prints, so a row whose write lands in a different layer than the one it
// names is a row the console would spawn `--layer` from wrongly; `sensitive` is
// the registry's own flag and the member is written **only when it is true**; and
// writability follows from the two refusals that come before the generic path's
// allowlist
// (settingsWriteRowHinted) -- a sensitive key is never written by it and neither
// is a key a family owns -- so a row that says `writable` while the registry
// marks it sensitive is a row no write produces. Every row also names an owner,
// which is the read's answer rather than this package's (D1178). The fixture
// this branch corrected spelled `target_layer` "project" on the row whose write
// lands in `repo` and `""` on two rows that each name a layer, and it said
// `writable` on two rows that carry an owner word -- the drift this half exists
// for. **The rule this half restates is the read's own, and its guard is in the
// package that holds it**: `target_layer` is settingsDefaultLayer's answer, and
// `owner` and `writable` are settingsOwnerCommands' and settingsWriteRow's, all three set by projectRow
// in internal/cli, so TestSettingsConsoleFixtureOwnerAndWritable
// (internal/cli/settings_console_fixture_test.go) holds the fixture to the read
// that answers with them -- it runs `settings --json` and compares the row it
// prints, which is the three together -- and a change to one of them is red
// there even where the restatements here stay green.
func TestSettingsConsoleFixture(t *testing.T) {
	const file = "../console/test/fixtures/settings.json"
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := compile(t, "settings.schema.json").Validate(inst); err != nil {
		t.Errorf("%s is not a document `settings --json` prints:\n%v", file, err)
	}

	var fixture struct {
		Sources []struct {
			Layer string `json:"layer"`
			Note  string `json:"note"`
		} `json:"sources"`
		Settings []struct {
			Key         string  `json:"key"`
			Scope       string  `json:"scope"`
			Value       *string `json:"value"`
			Wins        string  `json:"wins"`
			State       string  `json:"state"`
			Sensitive   *bool   `json:"sensitive"`
			Writable    bool    `json:"writable"`
			Owner       string  `json:"owner"`
			TargetLayer string  `json:"target_layer"`
			Default     struct {
				Value string `json:"value"`
				Unset string `json:"unset"`
			} `json:"default"`
			Levels []struct {
				Layer   string `json:"layer"`
				Value   string `json:"value"`
				Outcome string `json:"outcome"`
			} `json:"levels"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("settings.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	defaults := nodeOf(t, schema, "$defs", "keyDefaults", "properties")
	for _, row := range fixture.Settings {
		entry, ok := defaults[row.Key].(map[string]any)
		if !ok {
			t.Errorf("%s: the fixture carries a row $defs.keyDefaults has no key for, and no read prints such a row", row.Key)
			continue
		}
		want, _ := entry["default"].(string)
		got := row.Default.Value
		if strings.HasPrefix(want, "unset = ") {
			got = row.Default.Unset
		}
		if got != want {
			t.Errorf("%s: the fixture's default is %q, and the registry's is %q", row.Key, got, want)
		}
		if row.Scope != "project" {
			t.Errorf("%s: scope = %q, and the read the console runs names no --repo, so every row of it is project-scoped", row.Key, row.Scope)
		}
		// The four members a consumer draws the edit from (D1102): the layer a
		// write with no --layer lands in, whether the generic path writes the
		// key, the family that writes one it does not, and whether the row is
		// sensitive. The registry answers the last three, and the layer rule is
		// restated because settingsDefaultLayer is internal/cli's and this
		// guard is the schema package's: the read prints its answer, so the
		// fixture is held to the same rule -- a Tighten key is a ceiling and
		// lands in the project layer when it has one, else in the local config,
		// and every other key lands in the narrowest of the three it may be set
		// in (D2605).
		reg, known := settings.Lookup(row.Key)
		if !known {
			t.Errorf("%s: the registry has no such key, and every row of the read is one of its rows", row.Key)
			continue
		}
		wantLayer := ""
		if reg.Merge == settings.Tighten {
			for _, l := range []string{settings.LayerProject, settings.LayerLocal} {
				if slices.Contains(reg.Layers, l) {
					wantLayer = l
					break
				}
			}
		}
		if wantLayer == "" {
			for _, l := range []string{settings.LayerRepo, settings.LayerProject, settings.LayerLocal} {
				if slices.Contains(reg.Layers, l) {
					wantLayer = l
					break
				}
			}
		}
		if row.TargetLayer != wantLayer {
			t.Errorf("%s: target_layer = %q, and the layer a write with no --layer lands in is %q, which is what the read prints (settingsDefaultLayer: a Tighten key lands in the project layer when it has one, else the local config, and every other key in the narrowest layer it may be set in, D2605)", row.Key, row.TargetLayer, wantLayer)
		}
		// `owner` is the word for the command that writes the row (D1178): the
		// generic writer's name on a key the allowlist carries, a family's on a
		// key it refuses, and, on a key no command edits, the sentence naming
		// the command that carries its file -- `fugaro setup` and `fugaro
		// update` for the installation's own, `fugaro config publish`,
		// `fugaro config init` and `fugaro update` for a file's. The registry
		// answers the token and this package cannot map it -- the table that
		// maps it is settingsOwnerCommands, internal/cli's, and so is the
		// blanking rule beside it for a row the write refuses -- so the one
		// fact about the word this half can restate is that every row of this
		// fixture names one. Which word, and the pair it keeps with `writable`,
		// is the guard's own (settings_console_fixture_test.go, which asks the
		// read for all three members): a word compared here alone would accept
		// the generic writer's name on a row the write refuses, which is a row
		// the read prints none for.
		if row.Owner == "" {
			t.Errorf("%s: the fixture names no owner, and every row of the read names the command that writes it (settingsOwnerCommands, D1178)", row.Key)
		}
		if row.Writable && reg.Sensitive {
			t.Errorf("%s: the fixture says writable, and a sensitive key is refused before the allowlist is asked (settingsWriteRowHinted): the generic path never writes one", row.Key)
		}
		switch {
		case reg.Sensitive && row.Sensitive == nil:
			t.Errorf("%s: the fixture carries no sensitive member, and the registry marks the key sensitive: the member is written whenever it is true, and this is the row whose value is never printed", row.Key)
		case !reg.Sensitive && row.Sensitive != nil:
			t.Errorf("%s: the fixture spells sensitive %v, and the registry's row for it is not sensitive: the member is written only when it is true (settingsJSON's omitempty, and the schema's own \"Absent when false\")", row.Key, *row.Sensitive)
		}
		if reg.Sensitive && row.Value != nil {
			t.Errorf("%s: the fixture carries the value %q, and a sensitive row carries the set/unset fact and never the value: the read writes no value member for it at all", row.Key, *row.Value)
		}
		switch {
		case row.Wins == "default" && len(row.Levels) != 0:
			t.Errorf("%s: wins = default and the fixture carries %d levels, and the read appends one only for a layer that decided the row (settingsRead.projectRow)", row.Key, len(row.Levels))
		case row.Wins != "default":
			if len(row.Levels) != 1 {
				t.Errorf("%s: wins = %q and the fixture carries %d levels, and the read writes the winning layer's own and nothing else", row.Key, row.Wins, len(row.Levels))
				continue
			}
			l := row.Levels[0]
			if l.Layer != row.Wins || l.Outcome != "wins" {
				t.Errorf("%s: its one level is %s/%s, and the read writes the layer that won with the outcome \"wins\"", row.Key, l.Layer, l.Outcome)
			}
			if row.Value != nil && l.Value != *row.Value {
				t.Errorf("%s: the row's value is %q and its level's is %q, and the read writes the row's own value into the level it appended", row.Key, *row.Value, l.Value)
			}
		}
	}
	if len(fixture.Sources) == 0 || fixture.Sources[0].Layer != "default" {
		t.Errorf("the fixture's sources begin with %v, and every read lists the built-in layer first (settingsRead.sources)", fixture.Sources)
	}
	read := map[string]bool{}
	for _, src := range fixture.Sources {
		read[src.Layer] = true
	}
	for _, row := range fixture.Settings {
		if row.Wins != "default" && !read[row.Wins] {
			t.Errorf("%s: wins = %q, and this document's sources list no such layer: a layer that was not read is not listed, so no row of it can have won one (settingsRead.sources)", row.Key, row.Wins)
		}
	}
	// The project layer reaches this read one way only: readLayerCache, so the
	// source listing it is the cached copy and says how old it is. A row that
	// layer decided is stamped with the same age, and the two members are read
	// off each other here because a fixture that spells them differently is a
	// table whose STATE column contradicts the stamp above it.
	for _, src := range fixture.Sources {
		if src.Layer != "project" {
			continue
		}
		age, okNote := strings.CutPrefix(src.Note, "cached ")
		age, okAgo := strings.CutSuffix(age, " ago")
		if !okNote || !okAgo {
			t.Errorf("the fixture's project source is noted %q, and the read spells a cached layer's note \"cached <age> ago\" (settingsRead.sources)", src.Note)
			continue
		}
		for _, row := range fixture.Settings {
			if row.Wins != "project" {
				continue
			}
			if want := "stale " + age; row.State != want {
				t.Errorf("%s: wins = project and state = %q, and the layer that decided it is the cache this document's own project source calls %q: every row that layer decided carries staleState's age", row.Key, row.State, src.Note)
			}
		}
	}
}

// TestSettingsWriteSchema holds schemas/settings-write.schema.json to the
// document `fugaro settings set|unset … --dry-run --json` prints. That document
// is what the console's confirmation window is drawn from (D1106), so its
// members are the contract: this test reads them off the Go struct that writes
// them and holds the schema's required list to them, in order, so a member
// added on one side alone is red here rather than at a consumer that silently
// reads nothing.
//
// The struct's members split in two, and the split is the version 1 contract
// D1164 leaves alone: a member every document carries is required, and a member
// a json tag marks omitempty is one an entry write produces and a scalar write
// leaves out, so it is declared and not required. The two lists are read off
// the struct and are the whole of the schema's properties.
//
// The document itself is validated against this schema by
// TestSettingsSetDryRunJSONMatchesSchema in internal/cli, which is where the
// command that writes it lives.
func TestSettingsWriteSchema(t *testing.T) {
	raw, err := os.ReadFile("settings-write.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// A schema that does not compile is a schema nobody can use.
	sch := compile(t, "settings-write.schema.json")

	want, optional := settingsWriteDocMembers(t)
	if got := stringsOf(t, doc, "required"); !slices.Equal(got, want) {
		t.Errorf("settings-write.schema.json requires %v, and internal/cli's settingsWriteDoc writes %v: a consumer reads the document by these names", got, want)
	}
	props := nodeOf(t, doc, "properties")
	for _, member := range append(slices.Clone(want), optional...) {
		node, ok := props[member].(map[string]any)
		if !ok {
			t.Errorf("%s: no properties entry, and the struct writes it", member)
			continue
		}
		if got, _ := node["description"].(string); strings.TrimSpace(got) == "" {
			t.Errorf("%s: no description, and it is a member a consumer draws an edit from", member)
		}
	}
	for member := range props {
		if !slices.Contains(want, member) && !slices.Contains(optional, member) {
			t.Errorf("properties carries %s, and internal/cli's settingsWriteDoc writes no such member", member)
		}
	}

	// The layer a write lands in is the write path's closed vocabulary and not
	// a copy of it: `default` is a level a read names and never a target, so
	// the enum is these three and nothing else (D845).
	wantLayers := []string{settings.LayerLocal, settings.LayerProject, settings.LayerRepo}
	if got := stringsOf(t, doc, "properties", "layer", "enum"); !slices.Equal(got, wantLayers) {
		t.Errorf("properties.layer.enum = %v, and a write lands in %v", got, wantLayers)
	}

	// The version is the document's own, and its $comment names the constant
	// that writes it, so a bump on one side alone is red here.
	version := nodeOf(t, doc, "properties", "version")
	if got, _ := version["const"].(float64); got != 1 {
		t.Errorf("properties.version.const = %v, want 1", version["const"])
	}
	if got, _ := version["$comment"].(string); !strings.Contains(got, "settingsWriteDocVersion") {
		t.Errorf("properties.version.$comment = %q, and it names the constant that writes the version", got)
	}

	// Every shape the command prints validates: a widening, a removal and an
	// edit that changes nothing, which is a classification like any other.
	for _, tc := range []struct{ name, instance string }{
		{"widening", `{"version":1,"key":"budget.per_run_usd","layer":"repo","path":"/checkout/fugaro.yaml","changed":true,"widening":true,"why":"this raises a limit","old":"10","new":"50","refusal":""}`},
		{"removal", `{"version":1,"key":"budget.per_run_usd","layer":"repo","path":"/checkout/fugaro.yaml","changed":true,"widening":true,"why":"removing a ceiling hands the decision back to a looser layer","old":"10","new":"","refusal":""}`},
		{"no change", `{"version":1,"key":"budget.per_run_usd","layer":"repo","path":"/checkout/fugaro.yaml","changed":false,"widening":false,"why":"","old":"10","new":"10","refusal":""}`},
		// A run of several records (S1): the one document that names no key,
		// because the keys are the records' own. It is here because the records
		// member is a reference to this schema itself, and a reference nothing
		// validates is a member no reader has a shape for.
		{"run", `{"version":1,"layer":"local","path":"/home/x/.config/fugaro/projects/aurora.yaml","changed":true,"widening":false,"why":"","old":"","new":"","refusal":"","records":[{"version":1,"key":"secret_rotation_days","layer":"local","path":"/home/x/.config/fugaro/projects/aurora.yaml","changed":true,"widening":false,"why":"","old":"","new":"30","refusal":""},{"version":1,"key":"bitbucket_api_roots","layer":"local","path":"/home/x/.config/fugaro/projects/aurora.yaml","changed":true,"widening":false,"why":"","old":"","new":"https://bitbucket.example.com","refusal":""}]}`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.instance))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err != nil {
			t.Errorf("the %s document does not validate: %v", tc.name, err)
		}
	}
	// And the required list bites: a document that lost a member is refused
	// rather than read as a zero value.
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(`{"version":1,"key":"k","layer":"repo","path":"p","changed":true,"why":"","old":"","new":"","refusal":""}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err == nil {
		t.Error("a document with no widening member validates, and a consumer would read it as a narrowing")
	}
}

// settingsWriteDocMembers returns the JSON member names of internal/cli's
// settingsWriteDoc, split into the members every document carries and the ones
// only some do: the first list in the order the struct writes them, the second
// in the order of the fields a json tag marks omitempty. The dry run's document
// is the contract a consumer reads, so the schema's required list is that
// contract only while it is the same members in the same order — and the struct
// is where they are written, which is why this reads the Go source rather than
// a second list. optional is read the same way, off the tags, so a member added
// as an optional one is one the schema must declare and must not require
// (D1164).
func settingsWriteDocMembers(t *testing.T) (required, optional []string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "../internal/cli/settings_set.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || ts.Name.Name != "settingsWriteDoc" {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				t.Fatalf("settingsWriteDoc is %T, not a struct", ts.Type)
			}
			for _, field := range st.Fields.List {
				if len(field.Names) == 0 || field.Tag == nil {
					t.Fatalf("settingsWriteDoc has a field without a name or a tag: %v", field)
				}
				raw, err := strconv.Unquote(field.Tag.Value)
				if err != nil {
					t.Fatal(err)
				}
				name, opts, _ := strings.Cut(reflect.StructTag(raw).Get("json"), ",")
				if name == "" || name == "-" {
					t.Fatalf("settingsWriteDoc.%s carries no JSON member name: %s", field.Names[0].Name, raw)
				}
				if slices.Contains(strings.Split(opts, ","), "omitempty") {
					optional = append(optional, name)
					continue
				}
				required = append(required, name)
			}
		}
	}
	if len(required) == 0 {
		t.Fatal("internal/cli/settings_set.go has no settingsWriteDoc struct, so this test would check nothing")
	}
	return required, optional
}

// TestModelsLsSchema holds schemas/models-ls.schema.json to the document
// `fugaro models ls --json` prints and to the Go constants that document's
// closed vocabulary is written as. The models, routes and repositories are
// dynamic — one per line of the owner's config — so the schema cannot pin them
// by name; what it can pin, and what this test checks, is that the schema
// loads (a broken $ref between $defs is exactly where a hand edit breaks),
// that version is modelsLsDocVersion, and that the SOURCE column's four words
// are the constants the command writes them from. A fifth source, or a
// renamed one, is red here rather than in a consumer that branches on the
// column.
//
// The document itself is validated against this schema by
// TestModelsLsJSONMatchesSchema in internal/cli, which is where the command
// that writes it lives.
func TestModelsLsSchema(t *testing.T) {
	raw, err := os.ReadFile("models-ls.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	compile(t, "models-ls.schema.json")

	consts := goConstValues(t, "../internal/cli/models_ls.go")
	version := nodeOf(t, doc, "properties", "version")
	if version["const"] != float64(1) {
		t.Errorf("version: const = %v, and the document's first version is 1 (D784)", version["const"])
	}
	// The $comment is the pointer from the contract to the code: it must name
	// a constant this file's own parse found, or it points at nothing.
	if got, _ := version["$comment"].(string); !strings.Contains(got, "modelsLsDocVersion") || consts["modelsLsDocVersion"] != "1" {
		t.Errorf("version: $comment = %q, and modelsLsDocVersion in internal/cli/models_ls.go is %q", got, consts["modelsLsDocVersion"])
	}
	want := make([]string, 0, 4)
	for _, name := range []string{"modelsSourceEmbedded", "modelsSourceCatalog", "modelsSourceLocal", "modelsSourceNone"} {
		if consts[name] == "" {
			t.Errorf("internal/cli/models_ls.go declares no %s", name)
			continue
		}
		want = append(want, consts[name])
	}
	if got := stringsOf(t, doc, "$defs", "model", "properties", "source", "enum"); !slices.Equal(got, want) {
		t.Errorf("$defs.model.source: the enum is %v, and the command writes %v", got, want)
	}
	// Every top-level member the document always carries is required, so a
	// consumer may read one without a nil check: the three arrays are written
	// on every run, empty included.
	req := stringsOf(t, doc, "required")
	for _, key := range []string{"version", "routes", "models", "repositories"} {
		if !slices.Contains(req, key) {
			t.Errorf("required is %v, and the document always carries %q", req, key)
		}
	}
}

// TestImageSurveySchema holds schemas/image-survey.schema.json to the document
// `fugaro image survey --json` prints and to the Go constants that document's
// closed vocabulary is written as. The repositories, signals and catalog
// entries are dynamic — one per line of the project's configuration — so the
// schema cannot pin them by name; what it can pin, and what this test checks,
// is that the schema loads (a broken $ref between $defs is exactly where a
// hand edit breaks), that version is imageSurveyDocVersion, that a signal's
// six kinds are the imagesurvey constants and that the four members a consumer
// reads without a nil check are required. A seventh kind, or a renamed one, is
// red here rather than in a consumer that branches on it.
//
// The document itself is validated against this schema by
// TestSurveyJSONMatchesSchema in internal/cli, which is where the command that
// writes it lives.
func TestImageSurveySchema(t *testing.T) {
	raw, err := os.ReadFile("image-survey.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	compile(t, "image-survey.schema.json")

	consts := goConstValues(t, "../internal/cli/image_survey.go")
	version := nodeOf(t, doc, "properties", "version")
	if version["const"] != float64(2) {
		t.Errorf("version: const = %v, and setup.repo_images made the document version 2 (R4)", version["const"])
	}
	if got, _ := version["$comment"].(string); !strings.Contains(got, "imageSurveyDocVersion") || consts["imageSurveyDocVersion"] != "2" {
		t.Errorf("version: $comment = %q, and imageSurveyDocVersion in internal/cli/image_survey.go is %q", got, consts["imageSurveyDocVersion"])
	}
	kinds := goConstValues(t, "../internal/imagesurvey/signals.go")
	want := make([]string, 0, 6)
	for _, name := range []string{
		"KindLockfile", "KindVersion", "KindDockerfile", "KindCI", "KindCompose", "KindTestcontainers",
	} {
		if kinds[name] == "" {
			t.Errorf("internal/imagesurvey/signals.go declares no %s", name)
			continue
		}
		if !slices.Contains(imagesurveyKinds(t), kinds[name]) {
			t.Errorf("%s = %q, and the package answers no signal with it", name, kinds[name])
		}
		want = append(want, kinds[name])
	}
	if got := stringsOf(t, doc, "$defs", "finding", "properties", "kind", "enum"); !slices.Equal(got, want) {
		t.Errorf("$defs.finding.kind: the enum is %v, and the command writes %v", got, want)
	}
	// The providers a row can name are gitprov's own kinds, and the two the
	// survey can read are the ones catalog.Readable admits; a third would have
	// to be added to both.
	if got := stringsOf(t, doc, "$defs", "repo", "properties", "provider", "enum"); !slices.Equal(got, []string{gitprov.KindGitHub, gitprov.KindBitbucket}) {
		t.Errorf("$defs.repo.provider: the enum is %v, want the two readable kinds", got)
	}
	req := stringsOf(t, doc, "required")
	for _, key := range []string{"version", "project", "repos", "setup"} {
		if !slices.Contains(req, key) {
			t.Errorf("required is %v, and the document always carries %q", req, key)
		}
	}
}

// imagesurveyKinds is every kind the survey's own rules answer with: the enum
// above is checked against what the package does, not only against the
// constants' names.
func imagesurveyKinds(t *testing.T) []string {
	t.Helper()
	out := make([]string, 0, len(imagesurvey.Signals()))
	for _, s := range imagesurvey.Signals() {
		if !slices.Contains(out, s.Kind) {
			out = append(out, s.Kind)
		}
	}
	return out
}

// TestModelsSearchSchema holds schemas/models-search.schema.json to the
// document `fugaro models search <text> --json` prints and to the Go constants
// that document's closed vocabulary is written as. The hits are dynamic — one
// per row of the built-in catalog, the embedded Claude table and the owner's
// model_prices — so the schema cannot pin them by name; what it can pin, and
// what this test checks, is that the schema loads (a broken $ref between $defs
// is exactly where a hand edit breaks), that v is modelsSearchDocVersion, and
// that the SOURCE column's three words are the constants the command writes
// them from. A fourth source, or a renamed one, is red here rather than in a
// consumer that branches on the column: `none` is deliberately not one of
// them, because a model with no price is a miss and never a hit.
//
// The document itself is validated against this schema by
// TestModelsSearchJSONMatchesSchema in internal/cli, which is where the command
// that writes it lives.
func TestModelsSearchSchema(t *testing.T) {
	raw, err := os.ReadFile("models-search.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	compile(t, "models-search.schema.json")

	consts := goConstValues(t, "../internal/cli/models_search.go")
	v := nodeOf(t, doc, "properties", "v")
	if v["const"] != float64(1) {
		t.Errorf("v: const = %v, and the document's first version is 1 (D784)", v["const"])
	}
	// The $comment is the pointer from the contract to the code: it must name
	// a constant this file's own parse found, or it points at nothing.
	if got, _ := v["$comment"].(string); !strings.Contains(got, "modelsSearchDocVersion") || consts["modelsSearchDocVersion"] != "1" {
		t.Errorf("v: $comment = %q, and modelsSearchDocVersion in internal/cli/models_search.go is %q", got, consts["modelsSearchDocVersion"])
	}
	// The sources the command writes its rows from are declared beside the
	// `models ls` document's own, which is the one place that vocabulary
	// lives.
	sourceConsts := goConstValues(t, "../internal/cli/models_ls.go")
	want := make([]string, 0, 3)
	for _, name := range []string{"modelsSourceEmbedded", "modelsSourceCatalog", "modelsSourceLocal"} {
		if sourceConsts[name] == "" {
			t.Errorf("internal/cli/models_ls.go declares no %s", name)
			continue
		}
		want = append(want, sourceConsts[name])
	}
	if got := stringsOf(t, doc, "$defs", "hit", "properties", "source", "enum"); !slices.Equal(got, want) {
		t.Errorf("$defs.hit.source: the enum is %v, and the command writes %v", got, want)
	}
	// Every top-level member the document always carries is required, so a
	// consumer may read one without a nil check: models is written on every
	// run, empty on a miss included.
	req := stringsOf(t, doc, "required")
	for _, key := range []string{"v", "query", "models"} {
		if !slices.Contains(req, key) {
			t.Errorf("required is %v, and the document always carries %q", req, key)
		}
	}
	// A price is a range and both ends are always there: a consumer adds up a
	// hit without a nil check per end.
	price := stringsOf(t, doc, "$defs", "price", "required")
	for _, key := range []string{"min", "max"} {
		if !slices.Contains(price, key) {
			t.Errorf("$defs.price: required is %v, and a range always carries %q", price, key)
		}
	}
	// Every hit names the row it is and the route a run would send it down;
	// route is empty for a model no route serves, so it is required rather
	// than absent.
	hitReq := stringsOf(t, doc, "$defs", "hit", "required")
	for _, key := range []string{"id", "source", "route"} {
		if !slices.Contains(hitReq, key) {
			t.Errorf("$defs.hit: required is %v, and a hit always carries %q", hitReq, key)
		}
	}
	// The two endpoint counts are the catalog's own, so they are optional here
	// and 0 is a figure: a model whose endpoints are none of them ZDR-eligible
	// carries a real 0, and a consumer must be able to tell that from a row the
	// catalog does not price, which carries neither member.
	zdr := nodeOf(t, doc, "$defs", "hit", "properties", "zdr_endpoints")
	if zdr["minimum"] != float64(0) {
		t.Errorf("$defs.hit.zdr_endpoints: minimum = %v, and 0 ZDR endpoints is a count a model may carry", zdr["minimum"])
	}
	for _, key := range []string{"endpoints", "zdr_endpoints"} {
		if slices.Contains(hitReq, key) {
			t.Errorf("$defs.hit: required is %v, and %q is a catalog row's own member", hitReq, key)
		}
	}
	// The count is the column the read prints it in: a consumer told to look at
	// another one would read the wrong figure off the table.
	if got, _ := zdr["description"].(string); !strings.Contains(got, "ENDPOINTS") || strings.Contains(got, "TIER") {
		t.Errorf("$defs.hit.zdr_endpoints: the description is %q, and the count is the read's ENDPOINTS column", got)
	}
}

// TestSummarySchema pins schemas/summary.schema.json against the command that
// writes the document: the version constant its $comment names, the state keys
// a consumer reads a count by, and the members that are always carried.
func TestSummarySchema(t *testing.T) {
	raw, err := os.ReadFile("summary.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	compile(t, "summary.schema.json")

	consts := goConstValues(t, "../internal/cli/runs_summary.go")
	v := nodeOf(t, doc, "properties", "v")
	if v["const"] != float64(1) {
		t.Errorf("v: const = %v, and the document's first version is 1 (D784)", v["const"])
	}
	// The $comment is the pointer from the contract to the code: it must name
	// a constant this file's own parse found, or it points at nothing.
	if got, _ := v["$comment"].(string); !strings.Contains(got, "summaryDocVersion") || consts["summaryDocVersion"] != "1" {
		t.Errorf("v: $comment = %q, and summaryDocVersion in internal/cli/runs_summary.go is %q", got, consts["summaryDocVersion"])
	}
	// Every top-level member the document always carries is required, so a
	// consumer may read one without a nil check: the three arrays are written
	// on every run, empty included.
	req := stringsOf(t, doc, "required")
	for _, key := range []string{"v", "project", "since", "until", "repositories", "totals", "days_unknown", "notes"} {
		if !slices.Contains(req, key) {
			t.Errorf("required is %v, and the document always carries %q", req, key)
		}
	}
	// The counts are keyed by runstore's statuses, spelled as the wire names
	// the run record and the outcome nodes use, plus the bucket a status from
	// another release lands in, a paused run included (its count is the bucket's,
	// not a key of its own: internal/budget's day records name six states). All
	// six are required: a consumer adding them up reads a key whether or not the
	// window had such a run.
	states := stringsOf(t, doc, "$defs", "states", "required")
	for _, key := range []string{"succeeded", "failed", "halted", "cancelled", "infra_error", "other"} {
		if !slices.Contains(states, key) {
			t.Errorf("$defs.states: required is %v, and the command counts %q", states, key)
		}
	}
	for _, status := range []runstore.Status{runstore.StatusSucceeded, runstore.StatusFailed, runstore.StatusHalted,
		runstore.StatusCancelled, runstore.StatusInfraError} {
		if !slices.Contains(states, string(status)) {
			t.Errorf("$defs.states: required is %v, and runstore's %q has no key", states, status)
		}
	}
	// A figure covering fewer runs than the window holds is a lower bound, and
	// "not estimated" is not "free": the schema allows null and no consumer may
	// read a missing compute as zero.
	compute := stringsOf(t, doc, "$defs", "figures", "properties", "compute_micros", "type")
	if !slices.Contains(compute, "null") {
		t.Errorf("$defs.figures.compute_micros: type is %v, and an unpriced run reads as null rather than 0", compute)
	}
}

// TestRunsDigestDueSchema holds schemas/runs-digest-due.schema.json to the
// document `fugaro runs digest --due --json` prints and to the Go constants
// its closed vocabulary is written as. The due list is a read of a folder and
// a clock, so it is not pinned by value; what it can pin, and what this test
// checks, is that the schema loads (a broken $ref between $defs is exactly
// where a hand edit breaks), that version is digestDueDocVersion, and that the
// DIM of a due row is one of internal/digest's four period dimensions -- the
// four a report is written for -- and not one of the four other dimensions
// ParseDim also names: `repo`, `model`, `person` and `mode` group a listing,
// and no period is due for them.
//
// The document itself is validated against this schema by
// TestRunsDigestDueJSONMatchesSchema in internal/cli, which is where the
// command that writes it lives; the fixtures below are the two shapes a
// consumer branches on, and neither is a document the command could not write.
func TestRunsDigestDueSchema(t *testing.T) {
	raw, err := os.ReadFile("runs-digest-due.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	sch := compile(t, "runs-digest-due.schema.json")

	consts := goConstValues(t, "../internal/cli/runs_digest.go")
	version := nodeOf(t, doc, "properties", "version")
	if version["const"] != float64(1) {
		t.Errorf("version: const = %v, and the document's first version is 1 (D784)", version["const"])
	}
	// The $comment is the pointer from the contract to the code: it must name
	// a constant this file's own parse found, or it points at nothing.
	if got, _ := version["$comment"].(string); !strings.Contains(got, "digestDueDocVersion") || consts["digestDueDocVersion"] != "1" {
		t.Errorf("version: $comment = %q, and digestDueDocVersion in internal/cli/runs_digest.go is %q", got, consts["digestDueDocVersion"])
	}
	// Every top-level member is required, empty included: a consumer reads
	// `due` and `newest` on every document, and an empty folder is a `[]` and a
	// `null` rather than a document that is missing them.
	req := stringsOf(t, doc, "required")
	for _, key := range []string{"version", "dir", "due", "newest"} {
		if !slices.Contains(req, key) {
			t.Errorf("required is %v, and the document always carries %q", req, key)
		}
	}
	want := []string{string(digest.ByDay), string(digest.ByWeek), string(digest.ByMonth), string(digest.ByYear)}
	for _, path := range [][]string{
		{"$defs", "period", "properties", "dim", "enum"},
		{"$defs", "report", "properties", "dim", "enum"},
	} {
		if got := stringsOf(t, doc, path...); !slices.Equal(got, want) {
			t.Errorf("%v: the enum is %v, and digest's period dimensions are %v", path, got, want)
		}
	}
	// newest is null or a report, and both branches are named: a member the
	// schema leaves out would be a shape a consumer meets with no key to read.
	branches, _ := nodeOf(t, doc, "properties", "newest")["oneOf"].([]any)
	var null, report bool
	for _, b := range branches {
		m, _ := b.(map[string]any)
		if m["type"] == "null" {
			null = true
		}
		if m["$ref"] == "#/$defs/report" {
			report = true
		}
	}
	if !null || !report {
		t.Errorf("newest: oneOf is %v, and the member is either null or a report", branches)
	}
	// An age is a whole count that never goes backwards: the command clamps a
	// hand-written report of a period that has not ended to 0, and a schema
	// that admitted a negative age would let a consumer render one.
	days := nodeOf(t, doc, "$defs", "report", "properties", "days_ago")
	if days["type"] != "integer" || days["minimum"] != float64(0) {
		t.Errorf("$defs.report.days_ago: type = %v, minimum = %v, want a whole count of days at or above 0", days["type"], days["minimum"])
	}

	for _, tc := range []struct {
		name string
		doc  string
	}{
		{"an empty folder", `{"version": 1, "dir": "docs/fugaro-reviews", "due": [{"dim": "day", "key": "2026-10-26"}], "newest": null}`},
		{"a report", `{"version": 1, "dir": "docs/fugaro-reviews", "due": [], "newest": {"key": "2026-10-25", "dim": "day", "days_ago": 2}}`},
		{"a week and a month at once", `{"version": 1, "dir": "x", "due": [{"dim": "week", "key": "2026-W43"}, {"dim": "month", "key": "2026-09"}, {"dim": "year", "key": "2025"}], "newest": {"key": "2026-10", "dim": "month", "days_ago": 0}}`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err != nil {
			t.Errorf("%s: the schema refuses a document the command writes: %v", tc.name, err)
		}
	}
	// And the enum bites: a dimension no period is due for is refused, which is
	// what keeps a listing's own grouping out of the due document.
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(`{"version": 1, "dir": "x", "due": [{"dim": "model", "key": "2026-10-25"}], "newest": null}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err == nil {
		t.Error("the schema accepts a due period of dimension `model`, which no report is written for")
	}
}

// TestRunsShowSchema holds schemas/runs-show.schema.json to the document
// `fugaro runs show --json` prints (docs/run-limit-carry-over spec §7, D1055,
// D1056) and to the Go vocabulary its members are written as. The figures
// themselves are a chain read — a bucket and a budget database — and are pinned
// by value in internal/cli (TestRunsShowJSONMatchesTheSchema, which validates
// the command's own output against this file); what is checked here is the
// contract a consumer reads them by: that the schema loads (a broken $ref
// between $defs is exactly where a hand edit breaks), that version is
// runsShowDocVersion, that a limit's dimension is one of runstore's four, that
// an unmeasured dimension is null on both figures rather than a zero, and that
// the source is a layer's own name rather than an enum — a record's merge may
// name a layer this schema has never heard of, and a consumer that refused one
// would refuse a newer CLI's document.
func TestRunsShowSchema(t *testing.T) {
	raw, err := os.ReadFile("runs-show.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	sch := compile(t, "runs-show.schema.json")

	consts := goConstValues(t, "../internal/cli/runs_show.go")
	version := nodeOf(t, doc, "properties", "version")
	if version["const"] != float64(1) {
		t.Errorf("version: const = %v, and the document's first version is 1 (D1056)", version["const"])
	}
	// The $comment is the pointer from the contract to the code: it must name a
	// constant this file's own parse found, or it points at nothing.
	if got, _ := version["$comment"].(string); !strings.Contains(got, "runsShowDocVersion") || consts["runsShowDocVersion"] != "1" {
		t.Errorf("version: $comment = %q, and runsShowDocVersion in internal/cli/runs_show.go is %q", got, consts["runsShowDocVersion"])
	}
	// Every top-level member is required, the empty ones included: a chain of
	// one is run_count 1, a chain nothing bounds is a [] rather than a document
	// missing it, and limits_read is what says whether that [] means "bounds
	// none" or "not read".
	req := stringsOf(t, doc, "required")
	for _, key := range []string{"version", "repo", "run", "chain", "run_count", "enforced", "limits_read", "limits"} {
		if !slices.Contains(req, key) {
			t.Errorf("required is %v, and the document always carries %q", req, key)
		}
	}
	// limits_read is a boolean and not a string or a count: it is the flag a
	// consumer branches on to tell an empty limits from a chain that bounds
	// nothing, and a member that could be either would be branched on wrongly.
	if kind := nodeOf(t, doc, "properties", "limits_read")["type"]; kind != "boolean" {
		t.Errorf("limits_read: type = %v, want a boolean", kind)
	}
	want := []string{string(runstore.USD), string(runstore.Tokens), string(runstore.Time), string(runstore.ReviewRounds)}
	if got := stringsOf(t, doc, "$defs", "limit", "properties", "dimension", "enum"); !slices.Equal(got, want) {
		t.Errorf("$defs.limit.dimension: the enum is %v, and runstore's dimensions are %v", got, want)
	}
	// The two figures of a dimension the chain does not measure are null and
	// never a zero, which is the one thing D1049 and D1051 forbid: a missing
	// figure read as free restores the whole chain's budget (F14), and a
	// budget-off chain has no token figure at all (T10).
	limitReq := stringsOf(t, doc, "$defs", "limit", "required")
	for _, key := range []string{"dimension", "limit", "used", "remaining", "source"} {
		if !slices.Contains(limitReq, key) {
			t.Errorf("$defs.limit.required is %v, and every row carries %q", limitReq, key)
		}
	}
	for _, key := range []string{"used", "remaining"} {
		branches, _ := nodeOf(t, doc, "$defs", "limit", "properties", key)["oneOf"].([]any)
		var number, nul bool
		for _, b := range branches {
			m, _ := b.(map[string]any)
			number = number || m["type"] == "number"
			nul = nul || m["type"] == "null"
		}
		if !number || !nul {
			t.Errorf("$defs.limit.%s: oneOf is %v, and the member is either a figure or null", key, branches)
		}
	}
	// The limit itself is never null: a row exists only for a dimension the
	// chain bounds, and a row without a figure would be an unread one.
	if kind := nodeOf(t, doc, "$defs", "limit", "properties", "limit")["type"]; kind != "number" {
		t.Errorf("$defs.limit.limit: type = %v, want a number", kind)
	}
	if kind := nodeOf(t, doc, "$defs", "limit", "properties", "source")["type"]; kind != "string" {
		t.Errorf("$defs.limit.source: type = %v, want the layer's own name as a string", kind)
	}

	for _, tc := range []struct {
		name string
		doc  string
	}{
		{"an enforced chain", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "20261101-090000-a1a1", "run_count": 3, "enforced": true, "limits_read": true, "limits": [` +
			`{"dimension": "usd", "limit": 4000000, "used": 2250000, "remaining": 1750000, "source": "chain"},` +
			`{"dimension": "tokens", "limit": 800000, "used": 550000, "remaining": 250000, "source": "chain"},` +
			`{"dimension": "time", "limit": 2700, "used": 900, "remaining": 1800, "source": "chain"},` +
			`{"dimension": "review_rounds", "limit": 4, "used": 2, "remaining": 2, "source": "chain"}]}`},
		{"a budget-off chain", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "20261101-090000-a1a1", "run_count": 3, "enforced": false, "limits_read": true, "limits": [` +
			`{"dimension": "usd", "limit": 4000000, "used": 2250000, "remaining": 1750000, "source": "chain"},` +
			`{"dimension": "tokens", "limit": 800000, "used": null, "remaining": null, "source": "chain"}]}`},
		{"a chain that bounds nothing", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "20261101-150000-c3c3", "run_count": 1, "enforced": true, "limits_read": true, "limits": []}`},
		{"a chain whose records stop at a gap", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "", "run_count": 2, "enforced": true, "limits_read": false, "limits": []}`},
		// The chain was read whole and its limit was not: the run that began it
		// has no stored task left, so the empty limits here is "unknown" and the
		// member that says so is the only thing telling it from the case above it
		// (D1051 one level up).
		{"a chain whose limit could not be read", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "20261101-090000-a1a1", "run_count": 3, "enforced": true, "limits_read": false, "limits": []}`},
		{"a halted run", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "20261101-090000-a1a1", "run_count": 3, "enforced": true, "limits_read": true, "limits": [], ` +
			`"halt": {"reason": "run_cap", "scope": "run", "at": "2026-11-01T15:05:00Z", "detail": "run spent $5.00 of $5.00"}}`},
		{"an inherited selection", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "20261101-150000-c3c3", "run_count": 1, "enforced": true, "limits_read": true, "limits": [], ` +
			`"inherited_verify": {"run_id": "20261101-090000-a1a1", "n": 2, "head_sha": "abcdef1", "tests": 3, "flaky": ["pkg.A"], "selected": 1, "total": 4}}`},
		// A member this schema does not know is not refused: a consumer reading
		// a newer CLI's document must not fall over (D1056's addition rule).
		{"a member from a newer CLI", `{"version": 1, "repo": "acme/app", "run": "github-acme-app-4f2a/20261101-150000-c3c3", "chain": "20261101-150000-c3c3", "run_count": 1, "enforced": true, "limits_read": true, "limits": [], "spent_days": 3}`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err != nil {
			t.Errorf("%s: the schema refuses a document the command writes: %v", tc.name, err)
		}
	}
	for _, tc := range []struct{ name, doc string }{
		{"a dimension no chain has", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "run_count": 1, "enforced": true, "limits_read": true, "limits": [{"dimension": "memory", "limit": 1, "used": 1, "remaining": 0, "source": "chain"}]}`},
		{"a figure read as text", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "run_count": 1, "enforced": true, "limits_read": true, "limits": [{"dimension": "usd", "limit": 4, "used": "2.25", "remaining": 1.75, "source": "chain"}]}`},
		{"a row with no source", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "run_count": 1, "enforced": true, "limits_read": true, "limits": [{"dimension": "usd", "limit": 4, "used": 2.25, "remaining": 1.75}]}`},
		{"a chain with no run count", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "enforced": true, "limits_read": true, "limits": []}`},
		{"a document with no enforced member", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "run_count": 1, "limits_read": true, "limits": []}`},
		// limits_read is the member that tells an empty limits from a chain that
		// bounds nothing, so a document without it leaves that question open —
		// and a consumer that defaulted it to one of the two answers would read
		// half of the documents backwards.
		{"a document with no limits_read member", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "run_count": 1, "enforced": true, "limits": []}`},
		{"limits_read read as text", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "run_count": 1, "enforced": true, "limits_read": "yes", "limits": []}`},
		{"a halt of a scope no limit is set at", `{"version": 1, "repo": "r", "run": "s/x", "chain": "x", "run_count": 1, "enforced": true, "limits_read": true, "limits": [], "halt": {"reason": "run_cap", "scope": "project", "at": "2026-11-01T15:05:00Z"}}`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("%s: the schema accepts a document the command cannot write", tc.name)
		}
	}
}

// TestOrchestratorIDSchemaAgreesWithGo: the id rule C-ORCH fixed (D3207,
// internal/orchestrator/naming.go) is the rule the published documents carry, so
// every field that is an orchestrator id admits exactly what
// orchestrator.ValidOrchestratorID admits and refuses the rest. A named
// orchestrator's `<project>~<name>` is an id a state document, an `orchestrator
// ls` entry and an escalation listing all carry (CG1a), and a string the rule
// refuses is carried by none of them — a schema still holding the agent rule
// would refuse a document this release writes.
//
// A work item's id is deliberately not this rule (F36): the item ids beside
// these fields keep idRE, which admits no `~`.
//
// Mutation (narrow one of these patterns back to the agent rule, or widen one to
// idRE): this test fails naming the schema, the field and the id.
func TestOrchestratorIDSchemaAgreesWithGo(t *testing.T) {
	for _, tc := range []struct {
		file string
		path []string
	}{
		{"orchestrator-state.schema.json", []string{"properties", "agent_id", "pattern"}},
		{"orchestrator-output.schema.json", []string{"$defs", "id", "pattern"}},
		{"orchestrator-output.schema.json", []string{"$defs", "ls", "properties", "orchestrators", "items", "properties", "project", "pattern"}},
		{"escalation.schema.json", []string{"$defs", "ls", "properties", "project", "pattern"}},
		{"escalation.schema.json", []string{"$defs", "show", "properties", "project", "pattern"}},
	} {
		pattern, ok := schemaAt(t, tc.file, tc.path...).(string)
		if !ok {
			t.Fatalf("%s: %v: not a string", tc.file, tc.path)
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			t.Fatalf("%s: %v: %q does not compile: %v", tc.file, tc.path, pattern, err)
		}
		for _, id := range []string{
			// The ids the rule admits: a project's default orchestrator, a named
			// one, and one at the longest id the rule takes (a project at its own
			// 40-character cap, the separator, a name).
			"fugaro", "my-project", "a1", "fugaro~night", "my-project~night-shift-2",
			strings.Repeat("o", 40) + "~night",
			// And the ids it refuses, the claim key and a work item's shape among
			// them: the two that would otherwise be mistaken for an orchestrator.
			"", "Fugaro", "fugaro_night", "fugaro~Night", "fugaro~night~x", "fugaro-",
			"-fugaro", "fugaro night", "fugaro/night", "fugaro.night",
			orchestrator.ClaimsKey, strings.Repeat("n", 41),
			strings.Repeat("o", 40) + "~" + strings.Repeat("n", 41),
		} {
			if got, want := re.MatchString(id), orchestrator.ValidOrchestratorID(id); got != want {
				t.Errorf("%s: %v: the pattern matches %q = %v, and orchestrator.ValidOrchestratorID says %v", tc.file, tc.path, id, got, want)
			}
		}
	}
}

// TestEscalationSchemaAgreesWithGo: the escalation documents' contract, and the
// code that contract is for. `fugaro escalation ls|show --json` prints the
// ladder's ledger (docs/outer-loop-escalation, E13), and every member of it is
// a value this release already names: the rung and the reason are
// escalation.Rungs and escalation.Reasons, the ladder-run bound is
// orchestrator.MaxOuterAttempts and the transition bound
// orchestrator.MaxEscalationTransitions, and the version is the constant the
// command itself writes under (escalationDocVersion, read out of the file by
// name rather than guessed at).
//
// The two figures the ledger does not hold — the age and the cost, which come
// from the item's own run records (D2038, F7) — are each a figure or null and
// never a bare zero: a command that could not read one of those records has an
// unknown figure, and a zero there is the one wrong answer a person would act
// on (D1049, D1051).
//
// Mutation (add a rung to escalation.Rungs, or a reason to escalation.Reasons,
// without the schema; drop either null branch; or move MaxOuterAttempts): this
// test fails naming the side that has it.
func TestEscalationSchemaAgreesWithGo(t *testing.T) {
	raw, err := os.ReadFile("escalation.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	sch := compile(t, "escalation.schema.json")

	consts := goConstValues(t, "../internal/cli/escalation.go")
	version := nodeOf(t, doc, "$defs", "version")
	if version["const"] != float64(1) {
		t.Errorf("$defs.version: const = %v, and the documents' first version is 1", version["const"])
	}
	if got, _ := version["$comment"].(string); !strings.Contains(got, "escalationDocVersion") || consts["escalationDocVersion"] != "1" {
		t.Errorf("$defs.version: $comment = %q, and escalationDocVersion in internal/cli/escalation.go is %q", got, consts["escalationDocVersion"])
	}

	rungs := make([]string, 0, len(escalation.Rungs))
	for _, r := range escalation.Rungs {
		rungs = append(rungs, string(r))
	}
	if got := stringsOf(t, doc, "$defs", "rung", "enum"); !slices.Equal(got, rungs) {
		t.Errorf("$defs.rung: the enum is %v, and escalation.Rungs is %v", got, rungs)
	}
	reasons := make([]string, 0, len(escalation.Reasons))
	for _, r := range escalation.Reasons {
		reasons = append(reasons, string(r))
	}
	if got := stringsOf(t, doc, "$defs", "reason", "enum"); !slices.Equal(got, reasons) {
		t.Errorf("$defs.reason: the enum is %v, and escalation.Reasons is %v", got, reasons)
	}

	// Every member of an item is required: the two figures are null rather than
	// absent when they are unknown, so a document that left one out would leave
	// a consumer unable to tell an unknown figure from an older document.
	itemReq := stringsOf(t, doc, "$defs", "item", "required")
	for _, key := range []string{"id", "repo", "rung", "reason", "entered_at", "age_seconds", "outer_attempts", "cost_usd", "transitions"} {
		if !slices.Contains(itemReq, key) {
			t.Errorf("$defs.item.required is %v, and every item carries %q", itemReq, key)
		}
	}
	for _, key := range []string{"age_seconds", "cost_usd"} {
		branches, _ := nodeOf(t, doc, "$defs", "item", "properties", key)["oneOf"].([]any)
		var figure, nul bool
		for _, b := range branches {
			m, _ := b.(map[string]any)
			figure = figure || m["type"] == "integer" || m["type"] == "number"
			nul = nul || m["type"] == "null"
		}
		if !figure || !nul {
			t.Errorf("$defs.item.%s: oneOf is %v, and the member is either its own figure or null", key, branches)
		}
	}
	attempts := nodeOf(t, doc, "$defs", "item", "properties", "outer_attempts")
	if attempts["maximum"] != float64(orchestrator.MaxOuterAttempts) {
		t.Errorf("$defs.item.outer_attempts: maximum = %v, and orchestrator.MaxOuterAttempts is %d", attempts["maximum"], orchestrator.MaxOuterAttempts)
	}
	transitions := nodeOf(t, doc, "$defs", "item", "properties", "transitions")
	if transitions["maxItems"] != float64(orchestrator.MaxEscalationTransitions) {
		t.Errorf("$defs.item.transitions: maxItems = %v, and orchestrator.MaxEscalationTransitions is %d", transitions["maxItems"], orchestrator.MaxEscalationTransitions)
	}
	// A ledger carries at least one transition: an item no rung has touched has
	// no ledger at all, and `show` refuses it rather than printing an empty one.
	if transitions["minItems"] != float64(1) {
		t.Errorf("$defs.item.transitions: minItems = %v, want 1", transitions["minItems"])
	}
	// The first transition leaves the rung no rung is: the zero Rung is how the
	// ledger spells an item that had entered none, and it is why `from` is not
	// required.
	if from := stringsOf(t, doc, "$defs", "transition", "required"); slices.Contains(from, "from") {
		t.Errorf("$defs.transition.required is %v, and the first transition carries no `from`", from)
	}

	// The two documents' own members, and what each is about.
	lsReq := stringsOf(t, doc, "$defs", "ls", "required")
	for _, key := range []string{"version", "kind", "project", "now", "items"} {
		if !slices.Contains(lsReq, key) {
			t.Errorf("$defs.ls.required is %v, and the listing carries %q", lsReq, key)
		}
	}
	showReq := stringsOf(t, doc, "$defs", "show", "required")
	for _, key := range []string{"version", "kind", "project", "now", "item"} {
		if !slices.Contains(showReq, key) {
			t.Errorf("$defs.show.required is %v, and the single item's document carries %q", showReq, key)
		}
	}
	if kind := nodeOf(t, doc, "$defs", "ls", "properties", "kind")["const"]; kind != "ls" {
		t.Errorf("$defs.ls.kind: const = %v, want \"ls\"", kind)
	}
	if kind := nodeOf(t, doc, "$defs", "show", "properties", "kind")["const"]; kind != "show" {
		t.Errorf("$defs.show.kind: const = %v, want \"show\"", kind)
	}

	// A document the command writes validates, in both of its shapes.
	for _, tc := range []struct{ name, doc string }{
		{"a listing with a readable item and an unreadable one", `{"version": 1, "kind": "ls", "project": "aurora", "now": "2026-11-08T12:00:00Z", "items": [` +
			`{"id": "wi-1", "repo": "acme/repo", "rung": "R2", "reason": "attempts", "entered_at": "2026-11-08T11:00:00Z", "age_seconds": 7200, "outer_attempts": 2, "cost_usd": 1.25, "transitions": [` +
			`{"to": "R0", "reason": "rebase", "at": "2026-11-08T09:00:00Z", "head_sha": "0f1e2d3"},` +
			`{"from": "R0", "to": "R2", "reason": "attempts", "at": "2026-11-08T11:00:00Z"}]},` +
			`{"id": "wi-2", "repo": "acme/repo", "rung": "R1", "reason": "age", "entered_at": "2026-11-08T11:30:00Z", "age_seconds": null, "outer_attempts": 1, "cost_usd": null, "transitions": [` +
			`{"to": "R1", "reason": "age", "at": "2026-11-08T11:30:00Z"}]}]}`},
		{"a listing the ladder has acted on nobody in", `{"version": 1, "kind": "ls", "project": "aurora", "now": "2026-11-08T12:00:00Z", "items": []}`},
		{"one item in full", `{"version": 1, "kind": "show", "project": "aurora", "now": "2026-11-08T12:00:00Z", "item": ` +
			`{"id": "wi-1", "repo": "acme/repo", "rung": "R3", "reason": "r2_findings", "entered_at": "2026-11-08T10:00:00Z", "age_seconds": 0, "outer_attempts": 3, "cost_usd": 0, "transitions": [` +
			`{"to": "R0", "reason": "rebase", "at": "2026-11-08T08:00:00Z", "head_sha": "0f1e2d3"},` +
			`{"from": "R0", "to": "R2", "reason": "attempts", "at": "2026-11-08T09:00:00Z"},` +
			`{"from": "R2", "to": "R3", "reason": "r2_findings", "at": "2026-11-08T10:00:00Z"}]}}`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err != nil {
			t.Errorf("%s: the schema refuses a document the command writes: %v", tc.name, err)
		}
	}

	// And the documents it cannot write are refused: a rung the ladder has no
	// word for, a reason that is not a code, a figure the ledger could not have
	// read, a transition that enters nothing, and a version this release must
	// not read as its own.
	item := `"id": "wi-1", "repo": "acme/repo", "rung": "R2", "reason": "attempts", "entered_at": "2026-11-08T11:00:00Z", "age_seconds": 7200, "outer_attempts": 2, "cost_usd": 1.25, ` +
		`"transitions": [{"to": "R0", "reason": "rebase", "at": "2026-11-08T09:00:00Z"}]`
	for _, tc := range []struct{ name, doc string }{
		{"a rung this release has no word for", `{"version": 1, "kind": "show", "project": "aurora", "now": "2026-11-08T12:00:00Z", "item": {` + strings.Replace(item, `"rung": "R2"`, `"rung": "R5"`, 1) + `}}`},
		{"a reason that is not a code", `{"version": 1, "kind": "show", "project": "aurora", "now": "2026-11-08T12:00:00Z", "item": {` + strings.Replace(item, `"reason": "attempts"`, `"reason": "the reviewer keeps finding new things"`, 1) + `}}`},
		{"an age nobody measured", `{"version": 1, "kind": "show", "project": "aurora", "now": "2026-11-08T12:00:00Z", "item": {` + strings.Replace(item, `"age_seconds": 7200`, `"age_seconds": -1`, 1) + `}}`},
		{"a cost below nothing", `{"version": 1, "kind": "show", "project": "aurora", "now": "2026-11-08T12:00:00Z", "item": {` + strings.Replace(item, `"cost_usd": 1.25`, `"cost_usd": -0.5`, 1) + `}}`},
		{"an item with no transition", `{"version": 1, "kind": "show", "project": "aurora", "now": "2026-11-08T12:00:00Z", "item": {` + strings.Replace(item, `"transitions": [{"to": "R0", "reason": "rebase", "at": "2026-11-08T09:00:00Z"}]`, `"transitions": []`, 1) + `}}`},
		{"a version this release does not write", `{"version": 2, "kind": "show", "project": "aurora", "now": "2026-11-08T12:00:00Z", "item": {` + item + `}}`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("%s: the schema accepts a document the command cannot write", tc.name)
		}
	}
}

// goConstValues is every constant declared in a Go file, by name, as the text
// of its own literal: a string constant's value without its quotes, a number's
// digits. A constant built from an expression is left out rather than guessed
// at, which is what the pins above fail on.
func goConstValues(t *testing.T, path string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		gd, ok := n.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			return true
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				if lit, ok := vs.Values[i].(*ast.BasicLit); ok {
					out[name.Name] = strings.Trim(lit.Value, `"`)
				}
			}
		}
		return true
	})
	return out
}

// nodeOf is one schema node, walked by property names.
func nodeOf(t *testing.T, node map[string]any, path ...string) map[string]any {
	t.Helper()
	cur := node
	for _, key := range path {
		next, ok := cur[key].(map[string]any)
		if !ok {
			t.Fatalf("%v: no object at %q", path, key)
		}
		cur = next
	}
	return cur
}

// stringsOf is a schema node's string array, walked by property names.
func stringsOf(t *testing.T, node map[string]any, path ...string) []string {
	t.Helper()
	var cur any = node
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("%v: not an object at %q", path, key)
		}
		if cur, ok = m[key]; !ok {
			t.Fatalf("%v: missing %q", path, key)
		}
	}
	raw, ok := cur.([]any)
	if !ok {
		t.Fatalf("%v: not an array", path)
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("%v: %v is not a string", path, v)
		}
		out = append(out, s)
	}
	return out
}

// TestReviewArtifactSchemaMatchesStruct: schemas/review.schema.json is the
// published contract for the independent review job's artifact
// (docs/cloud-senior-review spec §2, D884), and the reviewer's own call
// carries runner.ReviewArtifactSchema for the seven fields it writes. The two
// are one shape in two places, and this holds them together: a rule in the
// document and not in the call is a reviewer answering to a shape its own
// reader refuses, and the other way round is a field the runner can write into
// a document its published schema rejects.
//
// The document's own fields are pinned against the Go struct too: every key
// the struct marshals must be required, since an optional one is a field a
// reader may assume is there and find missing.
func TestReviewArtifactSchemaMatchesStruct(t *testing.T) {
	sch := compile(t, "review.schema.json")
	artifact := runner.ReviewArtifact{
		SchemaVersion: runner.ReviewArtifactVersion,
		ReviewRun:     "20261102-093000-abcd",
		CreatedAt:     time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC),
		Repository:    "owner/repo-a",
		PR:            1470,
		HeadSHA:       strings.Repeat("a", 40),
		Base:          "main",
		Reviewer:      runner.ReviewReviewer{Account: "person-1", Model: "claude-opus-5-5", Effort: "high"},
		Against:       &runstore.Against{Source: runstore.AgainstSourceRun, Run: "20261102-093000-abcd", SHA256: strings.Repeat("b", 64)},
		Verdict:       "fix first",
		Overview:      "the change does what the task asked",
		Strengths:     []string{"the new reader is strict"},
		Issues: []runner.ReviewIssue{{
			Severity: "major", Class: "correctness", File: "internal/runner/reviewartifact.go",
			Line: 1, Summary: "the writer trusts the answer", Fix: "refuse it here",
			Evidence:   "the reader of a truncated answer",
			Likelihood: 3, Impact: 4, FixCost: 2,
		}},
		Security:       "nothing new on the surface",
		Performance:    "one extra read per review",
		TestCoverage:   "the sign path is covered by a fake service",
		MutationChecks: []runner.ReviewMutationCheck{{File: "internal/runner/x.go", Test: "TestX", Applied: "the mutant", Observed: "fail", Reverted: true}},
	}
	data, err := json.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("review.schema.json rejects the artifact the runner writes: %v\n%s", err, data)
	}

	raw, err := os.ReadFile("review.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if ap, ok := doc["additionalProperties"].(bool); !ok || ap {
		t.Error("review.schema.json does not carry additionalProperties: false: a field an older reader does not know would pass as one it does")
	}
	var written map[string]any
	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}
	want := slices.Sorted(maps.Keys(written))
	// Every key the struct marshals is declared, and all of them are required
	// but the ones a run can honestly have nothing to write: the reviewer's
	// effort is absent when the run's level named none (the model's own
	// default), which is the meaning absence already has wherever a Fugaro
	// setting spells one, and `against` is absent until a launcher fills it
	// (R8) -- a review written before the shape had the field is a valid
	// document and not a malformed one.
	optional := []string{"effort", "against"}
	props := nodeOf(t, doc, "properties")
	if got := slices.Sorted(maps.Keys(props)); !slices.Equal(got, want) {
		t.Errorf("review.schema.json declares %v, want %v (every key runner.ReviewArtifact marshals)", got, want)
	}
	required := stringsOf(t, doc, "required")
	rest := slices.DeleteFunc(slices.Clone(want), func(k string) bool { return slices.Contains(optional, k) })
	if got := slices.Sorted(slices.Values(required)); !slices.Equal(got, rest) {
		t.Errorf("review.schema.json requires %v, want %v (every key runner.ReviewArtifact marshals, bar %v, which a review with no effort set leaves out)", got, rest, optional)
	}

	// The reviewer's half, rule for rule. Descriptions are dropped first: the
	// document explains its fields to a human, the call's schema is wire only,
	// and prose is not a rule.
	var ask map[string]any
	if err := json.Unmarshal([]byte(runner.ReviewArtifactSchema), &ask); err != nil {
		t.Fatalf("runner.ReviewArtifactSchema is not JSON: %v", err)
	}
	if got := slices.Sorted(maps.Keys(ask)); !slices.Equal(got, []string{"additionalProperties", "properties", "required", "type"}) {
		t.Fatalf("runner.ReviewArtifactSchema carries %v: this test compares its required list, its properties and additionalProperties, and would read any other rule as agreement", got)
	}
	asked := stringsOf(t, ask, "required")
	askProps := nodeOf(t, ask, "properties")
	if got, gotOK := ask["additionalProperties"].(bool); !gotOK || got {
		t.Errorf("runner.ReviewArtifactSchema's additionalProperties = %v, want false like the document's", ask["additionalProperties"])
	}
	for _, key := range asked {
		got, ok := props[key]
		if !ok {
			t.Errorf("review.schema.json has no %q property: the reviewer is asked for a field the artifact's own schema refuses", key)
			continue
		}
		a, err := json.Marshal(stripProse(askProps[key]))
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(stripProse(got))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("review.schema.json's %q is\n%s\nrunner.ReviewArtifactSchema's is\n%s", key, b, a)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(askProps)) {
		if !slices.Contains(asked, key) {
			t.Errorf("runner.ReviewArtifactSchema carries %q outside its required list", key)
		}
	}

	// What the document adds over the call, as a reader feels it: an unknown
	// field and a timestamp in an offset the coordinator would have to
	// normalise are both refusals.
	// The reviewer's effort is the one field a run can leave out, and leaving
	// it out is not a refusal: its absence is the model's own default. An
	// empty string is a claim nobody made, so the schema refuses it rather
	// than reading the two as one.
	if !bytes.Contains(data, []byte(`"effort":"high"`)) {
		t.Fatalf("fixture lacks the literal this test replaces: %s", data)
	}
	unset, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data,
		[]byte(`"effort":"high",`), []byte(``), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(unset); err != nil {
		t.Errorf("review.schema.json refuses an artifact whose reviewer carries no effort, which is what a run whose level named none writes: %v", err)
	}
	// head_sha names the commit the review read, so the document holds it to
	// Git's object names -- lowercase hex, forty characters or sixty-four --
	// rather than to a non-empty string: a branch name, a tag, an abbreviated
	// commit or one that differs only in case is a different object than the one
	// the review claims to have read.
	head := strings.Repeat("a", 40)
	if !bytes.Contains(data, []byte(`"head_sha":"`+head+`"`)) {
		t.Fatalf("fixture lacks the head this test replaces: %s", data)
	}
	widened, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data,
		[]byte(`"head_sha":"`+head+`"`), []byte(`"head_sha":"`+strings.Repeat("a", 64)+`"`), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(widened); err != nil {
		t.Errorf("review.schema.json refuses a sixty-four character commit, which is a SHA-256 repository's object name: %v", err)
	}
	for _, tc := range []struct {
		name string
		from string
		to   string
	}{
		{"an unknown field", `"base":"main"`, `"base":"main","extra":1`},
		{"a local timestamp", `"created_at":"2026-11-02T09:30:00Z"`, `"created_at":"2026-11-02T10:30:00+01:00"`},
		{"an empty effort", `"effort":"high"`, `"effort":""`},
		{"a short head", `"head_sha":"` + head + `"`, `"head_sha":"` + strings.Repeat("a", 39) + `"`},
		{"an upper-case head", `"head_sha":"` + head + `"`, `"head_sha":"` + strings.ToUpper(head) + `"`},
		{"a head that is not hex", `"head_sha":"` + head + `"`, `"head_sha":"` + strings.Repeat("g", 40) + `"`},
		{"a branch name where a commit belongs", `"head_sha":"` + head + `"`, `"head_sha":"refs/heads/main"`},
		{"a hostile review_run", `"review_run":"20261102-093000-abcd"`, `"review_run":"../../etc/passwd"`},
		{"an against source nobody defined", `"source":"run"`, `"source":"sideways"`},
		{"an against digest that is not hex", `"sha256":"` + strings.Repeat("b", 64) + `"`, `"sha256":"` + strings.Repeat("x", 64) + `"`},
	} {
		if !bytes.Contains(data, []byte(tc.from)) {
			t.Fatalf("%s: fixture lacks the literal this test replaces: %s", tc.name, data)
		}
		bad, err := jsonschema.UnmarshalJSON(bytes.NewReader(bytes.Replace(data, []byte(tc.from), []byte(tc.to), 1)))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(bad); err == nil {
			t.Errorf("review.schema.json accepts %s", tc.name)
		}
	}
}

// stripProse is a schema subtree with its prose removed — a description, a
// $comment, a title and the identifiers a document names itself by. The wire
// schema a call carries explains nothing, and comparing the two documents is
// comparing their rules: none of those members is one.
func stripProse(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			switch k {
			case "description", "$comment", "title", "$schema", "$id":
				continue
			}
			out[k] = stripProse(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = stripProse(e)
		}
		return out
	}
	return v
}

// TestTaskSchemaAcceptsTheLaunchLimits ties schemas/task.schema.json's four
// per-launch chain limits to the decoder (L2, D1041, D1056): a task the
// launcher writes at --max-usd, --max-tokens, --max-time or
// --max-review-rounds validates against the published schema, which is what
// a repository's CI checks a task.json against, and the schema's floors are
// the decoder's for the three numeric caps (a cap of zero or less is refused
// in both places, so a spec the schema accepts is never one task.Parse then
// refuses). `max_time` is the exception, and it is total_timeout's own: the
// pattern states the duration's form and not its sign, because "at least one
// non-zero digit" is no single pattern over `([0-9]+h)?([0-9]+m)?([0-9]+s)?`,
// so a positive duration is the decoder's rule for both duration members, as
// the schema's other not-expressible rules are.
//
// The four are additive inside version 1: the members are what is added,
// not a new format, so the version stays 1 and a task carrying none is still
// valid.
func TestTaskSchemaAcceptsTheLaunchLimits(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(field string, spec task.Spec) error {
		t.Helper()
		data, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		return nil
	}
	usd, tokens, rounds := 12.5, int64(900000), 7
	head := task.Spec{Version: 1, RunID: "20261108-120000-abcd", Repo: "owner/repo-a", Ref: "main", Task: "do it"}
	all := head
	all.Overrides = task.Overrides{MaxUSD: &usd, MaxTokens: &tokens, MaxTime: "3h", MaxReviewRounds: &rounds}
	if err := validate("all four", all); err != nil {
		t.Errorf("schema rejects a task carrying the launch limits: %v", err)
	}
	if err := validate("none", head); err != nil {
		t.Errorf("schema rejects a task carrying no launch limit: %v", err)
	}
	for _, tc := range []struct {
		name string
		o    task.Overrides
	}{
		{"only the dollar cap", task.Overrides{MaxUSD: &usd}},
		{"only the token cap", task.Overrides{MaxTokens: &tokens}},
		{"only the wall time", task.Overrides{MaxTime: "45m"}},
		{"only the review-round cap", task.Overrides{MaxReviewRounds: &rounds}},
	} {
		spec := head
		spec.Overrides = tc.o
		if err := validate(tc.name, spec); err != nil {
			t.Errorf("schema rejects a task carrying %s: %v", tc.name, err)
		}
	}
	zero := 0
	zeroUSD, zeroTokens := 0.0, int64(0)
	negativeUSD := -1.0
	for _, tc := range []struct {
		name string
		o    task.Overrides
	}{
		{"a zero dollar cap", task.Overrides{MaxUSD: &zeroUSD}},
		{"a negative dollar cap", task.Overrides{MaxUSD: &negativeUSD}},
		{"a zero token cap", task.Overrides{MaxTokens: &zeroTokens}},
		{"a wall time that is not a duration", task.Overrides{MaxTime: "soon"}},
		{"a zero review-round cap", task.Overrides{MaxReviewRounds: &zero}},
	} {
		spec := head
		spec.Overrides = tc.o
		if err := validate(tc.name, spec); err == nil {
			t.Errorf("schema accepts %s, which task.Parse refuses", tc.name)
		}
	}
}

// TestTaskSchemaStillRefusesAnUnknownMember: the schema's overrides block
// closes its member list (additionalProperties: false), so the four limits
// are the whole addition — a near miss of one of them (max_spend,
// max_usd_cap, a recipe's max_rounds, max_review_rounds at the top level) is
// refused rather than read as something else. It is the same rule the
// decoder applies with DisallowUnknownFields, and the one an older job image
// relies on: a task carrying a member the runner does not know is refused,
// not silently run without its limit.
func TestTaskSchemaStillRefusesAnUnknownMember(t *testing.T) {
	sch := compile(t, "task.schema.json")
	head := `{"version":1,"run_id":"20261108-120000-abcd","repo":"owner/repo-a","ref":"main","task":"do it"`
	for _, tc := range []struct{ name, lit string }{
		{"a near miss of the dollar cap", `"max_spend":5`},
		{"a near miss of the token cap", `"max_token":900000`},
		{"a near miss of the wall time", `"max_timeout":"45m"`},
		{"a near miss of the review-round cap", `"max_rounds":3`},
		{"a chain limit spelled a second way", `"max_review_rounds":3,"max-Review-Rounds":3`},
		{"a chain limit as a string", `"max_usd":"5"`},
		{"a chain limit as a boolean", `"max_tokens":true`},
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(head + `,"overrides":{` + tc.lit + "}}"))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("schema accepts %s: %s", tc.name, tc.lit)
		}
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(head + `,"max_usd":5}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err == nil {
		t.Error("schema accepts a chain limit outside overrides")
	}
}

// TestTriageSchemaMatchesTheDocument: schemas/triage.schema.json is the
// published contract for one triage round's verdict (docs/post-review-triage,
// D1840, D1850), and the judge's own call carries runner.TriageSchema for the
// document it answers. The two are one shape in two places, and this holds them
// together: a rule in the document and not in the call is a judge answering to
// a shape its own reader refuses, and internal/triage's Decode refuses such a
// document as a whole, which records the round as failed and blocks every
// finding the mode's table blocks (D1846) — a reason the judge wrapped onto a
// second line would cost the round its whole verdict rather than being read as
// the answer it is.
//
// The rules are compared one by one, prose dropped: the document explains its
// members to a human and the call's schema is wire only, and a description is
// not a rule. What the shape permits is then held to the reader, which is the
// other half of the same agreement.
func TestTriageSchemaMatchesTheDocument(t *testing.T) {
	raw, err := os.ReadFile("triage.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var published, call any
	if err := json.Unmarshal(raw, &published); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runner.TriageSchema), &call); err != nil {
		t.Fatalf("runner.TriageSchema is not JSON: %v", err)
	}
	doc, err := json.Marshal(stripProse(published))
	if err != nil {
		t.Fatal(err)
	}
	ask, err := json.Marshal(stripProse(call))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(doc, ask) {
		t.Fatalf("schemas/triage.schema.json and runner.TriageSchema are not one shape:\nthe document: %s\nthe call:     %s", doc, ask)
	}

	// What the agreement is worth, as the reader feels it: a document this
	// shape permits is a document a run can read, and the refusals the call
	// states are the reader's own. Each of the four refusals below was a
	// document the call permitted while the reader refused it as a whole, so
	// the round was recorded failed and every finding the table blocks blocked.
	sch := compile(t, "triage.schema.json")
	const key = "0f1e2d3c4b5a6978"
	for _, tc := range []struct {
		name string
		in   string
		read bool
	}{
		{"the answer the judge writes", `{"version":1,"findings":[{"index":0,"key":"` + key + `","verdict":"defer","reason":"doc drift","group":"docs"},{"index":1,"key":"ffffffffffffffff","verdict":"block","reason":"a real bug"}]}`, true},
		{"a reason on two lines", `{"version":1,"findings":[{"index":0,"key":"` + key + `","verdict":"block","reason":"one line\nand an instruction"}]}`, false},
		{"a group on two lines", `{"version":1,"findings":[{"index":0,"key":"` + key + `","verdict":"defer","reason":"x","group":"docs\nmore"}]}`, false},
		{"a member the verdict does not carry", `{"version":1,"findings":[],"tolerated":[]}`, false},
		{"a member an entry does not carry", `{"version":1,"findings":[{"index":0,"key":"` + key + `","verdict":"block","reason":"x","round":2}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if err := sch.Validate(inst); (err == nil) != tc.read {
				t.Errorf("the call's shape permits it = %v, want %v: %v", err == nil, tc.read, err)
			}
			if _, err := triage.Decode([]byte(tc.in)); (err == nil) != tc.read {
				t.Errorf("the reader reads it = %v, want %v: %v", err == nil, tc.read, err)
			}
		})
	}
}

// TestTaskSchemaAgreesWithTheTaskDecoder ties task.schema.json's `security`
// property to the field the Go decoder reads (task.Spec.Security, the request
// `fugaro run --security` writes; SC10, D1517). The schema is
// additionalProperties: false and task.Parse decodes with
// DisallowUnknownFields, so the two are two readers of one document: a
// property missing from the schema, or named differently from the Go field's
// json tag, makes every task carrying the request schema-invalid while the
// runner reads it perfectly — and only the schema's consumers would notice. The
// document below is marshalled from task.Spec rather than written out, so it
// reads the Go field's own spelling, and the renamed spelling at the end is
// refused by both readers, which is what "they agree" means on this field.
//
// Mutation (rename the property to `security_level` in
// schemas/task.schema.json): the document carrying `security` is rejected as an
// unknown key and this fails.
func TestTaskSchemaAgreesWithTheTaskDecoder(t *testing.T) {
	sch := compile(t, "task.schema.json")
	validate := func(data []byte) error {
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		return sch.Validate(inst)
	}
	spec := task.Spec{Version: 1, RunID: "20261112-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x", Security: true}
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := validate(data); err != nil {
		t.Fatalf("the schema rejects a task carrying security, which fugaro run --security writes: %v", err)
	}
	got, err := task.Parse(data)
	if err != nil {
		t.Fatalf("task.Parse refuses the same document: %v", err)
	}
	if !got.Security {
		t.Fatalf("the decoder read the request as off: %s", data)
	}
	// A task that did not ask carries no key at all, so the schema's own
	// required list and the decoder's zero value are the same statement.
	plain, err := json.Marshal(task.Spec{Version: 1, RunID: "20261112-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := validate(plain); err != nil {
		t.Fatalf("the schema rejects a task that carries no security field: %v", err)
	}
	renamed := []byte(strings.Replace(string(data), `"security"`, `"security_level"`, 1))
	if err := validate(renamed); err == nil {
		t.Error("the schema accepts the field under a name the decoder does not read")
	}
	if _, err := task.Parse(renamed); err == nil {
		t.Error("the decoder accepts the field under a name the schema does not publish")
	}
}

// TestMergeJudgeSchemaMatchesTheDocument: schemas/merge-judge.schema.json is
// the published contract for rung 3's verdict (E6, docs/outer-loop-escalation
// spec §"Merge judge"), and the judge's own call carries runner.MergeJudgeSchema
// for the document it answers. The two are one shape in two places, and this
// holds them together: a rule in the document and not in the call is a judge
// answering to a shape its own reader refuses, and internal/runner's
// readJudgeVerdict refuses such an answer as a whole — which is the veto
// (D2044), so a verdict the model was never told to write costs the head its
// judgment rather than being read as the answer it is.
//
// The rules are compared one by one, prose dropped: the document explains its
// members to a human and the call's schema is wire only, and a description is
// not a rule. What the shape permits is then held to the reader, which is the
// other half of the same agreement.
func TestMergeJudgeSchemaMatchesTheDocument(t *testing.T) {
	raw, err := os.ReadFile("merge-judge.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var published, call any
	if err := json.Unmarshal(raw, &published); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(runner.MergeJudgeSchema), &call); err != nil {
		t.Fatalf("runner.MergeJudgeSchema is not JSON: %v", err)
	}
	doc, err := json.Marshal(stripProse(published))
	if err != nil {
		t.Fatal(err)
	}
	ask, err := json.Marshal(stripProse(call))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(doc, ask) {
		t.Fatalf("schemas/merge-judge.schema.json and runner.MergeJudgeSchema are not one shape:\nthe document: %s\nthe call:     %s", doc, ask)
	}

	// What the agreement is worth, as the reader feels it: a document the call
	// permits is a document a run can read, and a document the call refuses is
	// one the reader refuses too. The two columns come apart in three places,
	// no more, each a rule one side can state and the other cannot — and this
	// table is where a fourth would show up:
	//
	//   - the blocker a block must name: the document cannot state "blocked
	//     requires blocker" without the conditional keywords Anthropic's
	//     structured output does not carry, so it permits the answer while the
	//     reader refuses it — the veto (D2044) rather than a repair.
	//   - text that is only whitespace: JSON Schema counts characters and the
	//     reader reads meaning, so " " is a reason to the one and no line to the
	//     other. The reader is the stricter of the two, which is the safe way
	//     round.
	//   - a missing follow_ups: the call asks for the member — required, and the
	//     brief's own words are that an absent array is a malformed answer rather
	//     than a claim that nothing is left open — while the reader reads the
	//     decoded value, where absent and empty are one thing. This is the one
	//     place the reader is the looser of the two.
	//
	// Everything else the two agree on, and every refusal is the answer's as a
	// whole.
	sch := compile(t, "merge-judge.schema.json")
	const key = "0f1e2d3c4b5a6978"
	for _, tc := range []struct {
		name string
		in   string
		// doc is whether the call's shape permits it, read whether the run can
		// read it.
		doc, read bool
	}{
		{"the answer the judge writes", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"sound, with one leftover","follow_ups":[{"key":"` + key + `","importance":"important"}]}`, true, true},
		{"a block naming its issue", `{"version":2,"verdict":"blocked","reason":"it hands out the session token","blocker":"the new endpoint returns the session token to any caller","follow_ups":[]}`, true, true},
		{"a merge that files nothing", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"nothing left open","follow_ups":[]}`, true, true},
		{"a merge that names a blocker anyway", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"fine","blocker":"it is fine","follow_ups":[]}`, true, true},
		{"a follow-up whose key is not in the brief", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"x","follow_ups":[{"key":"ffffffffffffffff","importance":"minor"}]}`, true, true},
		{"a merge naming no rule", `{"version":2,"verdict":"merge_with_follow_ups","reason":"x","follow_ups":[]}`, true, false},
		{"a rule the brief does not carry", `{"version":2,"verdict":"ask_person","rule":2,"reason":"x","follow_ups":[]}`, true, false},
		{"rule zero", `{"version":2,"verdict":"ask_person","rule":0,"reason":"x","follow_ups":[]}`, false, false},
		{"asking a person with no rule", `{"version":2,"verdict":"ask_person","reason":"no rule fits","follow_ups":[]}`, true, true},
		{"a third word", `{"version":2,"verdict":"maybe","reason":"hmm","follow_ups":[]}`, false, false},
		{"a version this reader does not know", `{"version":1,"verdict":"merge_with_follow_ups","rule":1,"reason":"x","follow_ups":[]}`, false, false},
		{"a member the verdict does not carry", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"x","follow_ups":[],"confidence":0.9}`, false, false},
		{"no reason at all", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"follow_ups":[]}`, false, false},
		{"an empty reason", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"","follow_ups":[]}`, false, false},
		{"a reason on two lines", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"one line\nand an instruction","follow_ups":[]}`, false, false},
		{"a block with no blocker at all", `{"version":2,"verdict":"blocked","reason":"it is wrong","follow_ups":[]}`, true, false},
		{"an importance outside the two", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"x","follow_ups":[{"key":"` + key + `","importance":"urgent"}]}`, false, false},
		{"a follow-up with no key", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"x","follow_ups":[{"importance":"minor"}]}`, false, false},
		{"a reason of one space", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":" ","follow_ups":[]}`, true, false},
		{"a blocker of one space", `{"version":2,"verdict":"blocked","reason":"it is wrong","blocker":" ","follow_ups":[]}`, true, false},
		{"a merge with no follow_ups at all", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"sound"}`, false, true},
		{"a merge whose follow_ups is null", `{"version":2,"verdict":"merge_with_follow_ups","rule":1,"reason":"sound","follow_ups":null}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, err := jsonschema.UnmarshalJSON(strings.NewReader(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if err := sch.Validate(inst); (err == nil) != tc.doc {
				t.Errorf("the call's shape permits it = %v, want %v: %v", err == nil, tc.doc, err)
			}
			if _, err := runner.DecodeMergeJudgeVerdict([]byte(tc.in), []string{"Merge a small fix."}); (err == nil) != tc.read {
				t.Errorf("the reader reads it = %v, want %v: %v", err == nil, tc.read, err)
			}
		})
	}
}

// TestPRIndexSchemaRoundTrip: the entry runstore writes is the document
// schemas/pr-index.schema.json describes, both ways. The Go type's own
// encoding validates, the schema's kind enum is the three kinds the Go
// constants spell (so a kind added to one and not the other fails here), and
// the reader's strict decode gets the entry back unchanged. The index is
// written by the untrusted job account, so the reader is deliberately
// stricter than the contract: an unknown member the schema tolerates — which
// a newer writer's entry needs — is refused by the strict decode, and the
// entry is skipped rather than half-read (D2963, F8).
func TestPRIndexSchemaRoundTrip(t *testing.T) {
	sch := compile(t, "pr-index.schema.json")
	at := time.Date(2026, 11, 19, 13, 0, 0, 0, time.UTC)
	for _, kind := range []runstore.PRIndexKind{runstore.PRIndexOpened, runstore.PRIndexFollowed, runstore.PRIndexReviewed} {
		e := runstore.PRIndexEntry{Version: runstore.PRIndexVersion, RunID: "20261119-130000-abcd", Slug: "acme-app", PR: 42, Kind: kind, At: at}
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err != nil {
			t.Fatalf("the schema rejects the entry runstore writes (%s): %v\n%s", kind, err, data)
		}
		var back runstore.PRIndexEntry
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&back); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(e, back) {
			t.Fatalf("round trip = %+v, want %+v", back, e)
		}
	}

	// The schema's kind list is the Go vocabulary and nothing else.
	raw, err := os.ReadFile("pr-index.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Properties struct {
			Kind struct {
				Enum []string `json:"enum"`
			} `json:"kind"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if want := []string{string(runstore.PRIndexOpened), string(runstore.PRIndexFollowed), string(runstore.PRIndexReviewed)}; !slices.Equal(doc.Properties.Kind.Enum, want) {
		t.Errorf("pr-index.schema.json's kind enum = %v, want %v", doc.Properties.Kind.Enum, want)
	}

	// The schema refuses what the reader refuses: another version, another
	// kind, a number below 1, a run ID that is not one, a missing time.
	for _, bad := range []string{
		`{"version":2,"run_id":"20261119-130000-abcd","slug":"acme-app","pr":42,"kind":"opened","at":"2026-11-19T13:00:00Z"}`,
		`{"version":1,"run_id":"20261119-130000-abcd","slug":"acme-app","pr":42,"kind":"other","at":"2026-11-19T13:00:00Z"}`,
		`{"version":1,"run_id":"20261119-130000-abcd","slug":"acme-app","pr":0,"kind":"opened","at":"2026-11-19T13:00:00Z"}`,
		`{"version":1,"run_id":"nope","slug":"acme-app","pr":42,"kind":"opened","at":"2026-11-19T13:00:00Z"}`,
		`{"version":1,"run_id":"20261119-130000-abcd","slug":"Acme-App","pr":42,"kind":"opened","at":"2026-11-19T13:00:00Z"}`,
		`{"version":1,"run_id":"20261119-130000-abcd","slug":"acme-app","pr":42,"kind":"opened"}`,
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(bad))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("the schema accepts %s", bad)
		}
	}

	extra := []byte(`{"version":1,"run_id":"20261119-130000-abcd","slug":"acme-app","pr":42,"kind":"opened","at":"2026-11-19T13:00:00Z","extra":1}`)
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(extra))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("the schema refuses a member it does not know, which a newer writer's entry needs: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(extra))
	dec.DisallowUnknownFields()
	if err := dec.Decode(new(runstore.PRIndexEntry)); err == nil {
		t.Error("the reader's strict decode accepted an unknown member")
	}
}

// TestResumeIndexSchemaRoundTrip: the entry runstore writes is the document
// schemas/resume-index.schema.json describes, both ways. The Go type's own
// encoding validates, and the reader's strict decode gets the entry back
// unchanged. The index is written by the launcher and lives where the
// repository's job account can write it, so the reader is deliberately
// stricter than the contract: an unknown member the schema tolerates — which a
// newer writer's entry needs — is refused, and the entry is read as absent
// rather than half-read.
func TestResumeIndexSchemaRoundTrip(t *testing.T) {
	sch := compile(t, "resume-index.schema.json")
	at := time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)
	e := runstore.ResumeIndexEntry{
		Version: runstore.ResumeIndexVersion, Slug: "acme-app",
		PausedRun: "20261207-125500-abcd", Resumer: "20261207-130000-beef", At: at,
	}
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("the schema rejects the entry runstore writes: %v\n%s", err, data)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var back runstore.ResumeIndexEntry
	if err := dec.Decode(&back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(e, back) {
		t.Fatalf("round trip = %+v, want %+v", back, e)
	}

	// The schema refuses what the reader refuses: another version, a slug that
	// is not one, a run id that is not one, and a missing time.
	for _, bad := range []string{
		`{"version":2,"slug":"acme-app","paused_run":"20261207-125500-abcd","resumer":"20261207-130000-beef","at":"2026-12-07T13:00:00Z"}`,
		`{"version":1,"slug":"Acme-App","paused_run":"20261207-125500-abcd","resumer":"20261207-130000-beef","at":"2026-12-07T13:00:00Z"}`,
		`{"version":1,"slug":"acme-app","paused_run":"nope","resumer":"20261207-130000-beef","at":"2026-12-07T13:00:00Z"}`,
		`{"version":1,"slug":"acme-app","paused_run":"20261207-125500-abcd","resumer":"nope","at":"2026-12-07T13:00:00Z"}`,
		`{"version":1,"slug":"acme-app","paused_run":"20261207-125500-abcd","resumer":"20261207-130000-beef"}`,
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(bad))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("the schema accepts %s", bad)
		}
	}

	extra := []byte(`{"version":1,"slug":"acme-app","paused_run":"20261207-125500-abcd","resumer":"20261207-130000-beef","at":"2026-12-07T13:00:00Z","extra":1}`)
	inst, err = jsonschema.UnmarshalJSON(bytes.NewReader(extra))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("the schema refuses a member it does not know, which a newer writer's entry needs: %v", err)
	}
	dec = json.NewDecoder(bytes.NewReader(extra))
	dec.DisallowUnknownFields()
	if err := dec.Decode(new(runstore.ResumeIndexEntry)); err == nil {
		t.Error("the reader's strict decode accepted an unknown member")
	}
}

// TestRosterSchemasAgreeWithGo holds the two schema files C1 adds
// (workspace-roster.schema.json, workspace-audit-event.schema.json) to the
// types internal/workspace writes and reads: the enums and the version consts
// are pinned to the Go lists the way this package pins every other contract,
// and the documents themselves are written by the Go side and handed to the
// compiled schema. It is half of one pair -- internal/workspace/roster_test.go
// holds the same two files to the same types from the reader's side, where the
// document is written by hand and read back -- and between them a key one side
// knows and the other does not has nowhere to hide.
func TestRosterSchemasAgreeWithGo(t *testing.T) {
	rosterSchema := compile(t, "workspace-roster.schema.json")
	auditSchema := compile(t, "workspace-audit-event.schema.json")

	roster := &workspace.Roster{
		Version:   workspace.RosterVersion,
		Mechanism: workspace.MechanismFolder,
		FolderID:  "folders/123456789012",
		People: []workspace.Person{
			{Address: "alice@example.com", Kind: workspace.KindHuman},
			{Address: "bob@outside.test", Kind: workspace.KindHuman, External: true},
			{
				Address: "ci@acme-app.iam.gserviceaccount.com",
				Kind:    workspace.KindSA,
				Roles:   []workspace.ProjectRole{{Project: "acme-app", Role: workspace.RoleOperator}},
			},
		},
		Admins:  []string{"alice@example.com"},
		Domains: []string{"example.com"},
		Grants:  []workspace.StoredGrant{{Project: "acme-app", User: "alice@example.com", Role: workspace.RoleViewer}},
	}
	raw, err := workspace.EncodeRoster(roster)
	if err != nil {
		t.Fatalf("EncodeRoster refuses the roster: %v", err)
	}
	if err := rosterSchema.Validate(yamlInstance(t, raw)); err != nil {
		t.Errorf("workspace-roster.schema.json rejects the roster internal/workspace writes: %v\n%s", err, raw)
	}
	back, err := workspace.DecodeRoster(raw)
	if err != nil {
		t.Errorf("internal/workspace cannot read the roster it wrote: %v", err)
	} else if !reflect.DeepEqual(roster, back) {
		t.Errorf("the roster did not round trip:\n got %+v\nwant %+v", back, roster)
	}

	// The enums are the Go lists: a value added on one side alone is a
	// document valid in one place and refused in the other.
	if got := sameStrings(schemaEnum(t, "workspace-roster.schema.json", "$defs", "person", "properties", "kind", "enum"), names(workspace.Kinds())); !got {
		t.Errorf("the kind enum and workspace.Kinds() disagree")
	}
	if got := sameStrings(schemaEnum(t, "workspace-roster.schema.json", "properties", "mechanism", "enum"), names(workspace.Mechanisms())); !got {
		t.Errorf("the mechanism enum and workspace.Mechanisms() disagree")
	}
	if got := sameStrings(schemaEnum(t, "workspace-roster.schema.json", "$defs", "role", "enum"), names(workspace.Roles())); !got {
		t.Errorf("the role enum and workspace.Roles() disagree")
	}
	if got := sameStrings(schemaEnum(t, "workspace-audit-event.schema.json", "properties", "action", "enum"), names(workspace.Actions())); !got {
		t.Errorf("the action enum and workspace.Actions() disagree")
	}
	if got := fmt.Sprint(schemaAt(t, "workspace-roster.schema.json", "properties", "version", "const")); got != fmt.Sprint(workspace.RosterVersion) {
		t.Errorf("the roster schema's version const is %v and workspace.RosterVersion is %d", got, workspace.RosterVersion)
	}
	if got := fmt.Sprint(schemaAt(t, "workspace-audit-event.schema.json", "properties", "version", "const")); got != fmt.Sprint(workspace.AuditEventVersion) {
		t.Errorf("the audit event schema's version const is %v and workspace.AuditEventVersion is %d", got, workspace.AuditEventVersion)
	}

	// An audit event, and the same document refused by both sides when the
	// action is one nobody decided.
	event := workspace.AuditEvent{
		Version: workspace.AuditEventVersion,
		ID:      "20261120T175820Z-0f1e2d3c4b5a6978",
		Time:    time.Date(2026, 11, 20, 17, 58, 20, 0, time.UTC),
		Actor:   "alice@example.com",
		Action:  workspace.ActionUserAdd,
		Project: "acme-app",
		Subject: "bob@outside.test",
		Role:    workspace.RoleViewer,
	}
	eventRaw, err := workspace.EncodeAuditEvent(event)
	if err != nil {
		t.Fatalf("EncodeAuditEvent refuses the event: %v", err)
	}
	if err := auditSchema.Validate(yamlInstance(t, eventRaw)); err != nil {
		t.Errorf("workspace-audit-event.schema.json rejects the event internal/workspace writes: %v\n%s", err, eventRaw)
	}
	if _, err := workspace.DecodeAuditEvent(eventRaw); err != nil {
		t.Errorf("internal/workspace cannot read the event it wrote: %v", err)
	}
	var mutated map[string]any
	if err := json.Unmarshal(eventRaw, &mutated); err != nil {
		t.Fatal(err)
	}
	mutated["action"] = "something.else"
	badRaw, err := json.Marshal(mutated)
	if err != nil {
		t.Fatal(err)
	}
	if err := auditSchema.Validate(yamlInstance(t, badRaw)); err == nil {
		t.Errorf("workspace-audit-event.schema.json accepts the action %q", "something.else")
	}
	if _, err := workspace.DecodeAuditEvent(badRaw); err == nil {
		t.Errorf("DecodeAuditEvent accepts the action %q", "something.else")
	}

	// The same, for the roster's version and one of its closed objects: the
	// two sides read one document or neither.
	var rosterDoc map[string]any
	if err := json.Unmarshal(raw, &rosterDoc); err != nil {
		t.Fatal(err)
	}
	rosterDoc["version"] = 2
	badRoster, err := json.Marshal(rosterDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := rosterSchema.Validate(yamlInstance(t, badRoster)); err == nil {
		t.Error("workspace-roster.schema.json accepts version 2")
	}
	if _, err := workspace.DecodeRoster(badRoster); err == nil {
		t.Error("DecodeRoster accepts version 2")
	}
	rosterDoc["version"] = workspace.RosterVersion
	delete(rosterDoc, "mechanism")
	badRoster, err = json.Marshal(rosterDoc)
	if err != nil {
		t.Fatal(err)
	}
	if err := rosterSchema.Validate(yamlInstance(t, badRoster)); err == nil {
		t.Error("workspace-roster.schema.json accepts a roster with no mechanism")
	}
	if _, err := workspace.DecodeRoster(badRoster); err == nil {
		t.Error("DecodeRoster accepts a roster with no mechanism")
	}
}

// schemaAt walks one of the schemas in this directory to the value at path.
func schemaAt(t *testing.T, file string, path ...string) any {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	var node any = doc
	for _, key := range path {
		m, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("%s: %v: not an object at %q", file, path, key)
		}
		node, ok = m[key]
		if !ok {
			t.Fatalf("%s: %v: missing %q", file, path, key)
		}
	}
	return node
}

// schemaEnum is the string list at a path of one of the schemas.
func schemaEnum(t *testing.T, file string, path ...string) []string {
	t.Helper()
	raw, ok := schemaAt(t, file, path...).([]any)
	if !ok {
		t.Fatalf("%s: %v: not a list", file, path)
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("%s: %v: entry %v is not a string", file, path, v)
		}
		out = append(out, s)
	}
	return out
}

// names renders a list of the contract's named strings as strings.
func names[T ~string](list []T) []string {
	out := make([]string, 0, len(list))
	for _, v := range list {
		out = append(out, string(v))
	}
	return out
}

// summaryJSONNames is a Go type's JSON member names, as the wire carries them:
// what a schema's own property list is held to. An embedded or unexported field
// is left out, as encoding/json leaves it out.
func summaryJSONNames[T any](t *testing.T) []string {
	t.Helper()
	rt := reflect.TypeOf(*new(T))
	var out []string
	for i := range rt.NumField() {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		out = append(out, name)
	}
	return slices.Sorted(slices.Values(out))
}

// summarySchemaProperties is a schema document's property names under path,
// where path is a list of member names to walk ("$defs", "record",
// "properties" for the record block's own properties).
func summarySchemaProperties(t *testing.T, file string, path ...string) []string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, p := range path {
		m, ok := doc.(map[string]any)
		if !ok {
			t.Fatalf("%s: %v: not an object", file, path)
		}
		if doc, ok = m[p]; !ok {
			t.Fatalf("%s: no %v under %v", file, p, path)
		}
	}
	m, ok := doc.(map[string]any)
	if !ok {
		t.Fatalf("%s: %v: not an object", file, path)
	}
	return slices.Sorted(maps.Keys(m))
}

// TestSummarySchemaRoundTrip holds schemas/run-summary.schema.json to the
// object internal/runstore writes and reads (RL4 of docs/runs-ls-speed): the
// document the Go side marshals is a document this schema accepts, the schema's
// property lists are the Go types' own members -- so a field the projection
// gains without the schema, or the schema without it, is a difference here --
// the version const is runstore.SummaryVersion, and a document the reader
// refuses is refused by the schema too.
//
// The one difference is deliberate and is the last case below: the contract
// tolerates a member it does not know, so a summary a newer writer wrote is a
// document an editor can validate, while the reader refuses what it cannot
// vouch for and the listing reads the run's three objects instead.
func TestSummarySchemaRoundTrip(t *testing.T) {
	const (
		file = "run-summary.schema.json"
		slug = "acme-app"
		id   = "20261119-130000-abcd"
	)
	sch := compile(t, file)
	at := time.Date(2026, 11, 19, 13, 0, 0, 0, time.UTC)
	built := at.Add(-24 * time.Hour)
	deadline, statusAt := at.Add(2*time.Hour), at.Add(30*time.Minute)
	cost := runstore.NewCost(1.25, 0.5, runstore.BasisAPIList)
	rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app", Workflow: "web",
		Status: runstore.StatusSucceeded, Stage: "writeback", Outcome: runstore.OutcomeReady,
		Branch: "fugaro/" + id, BaseBranch: "main",
		HeadSHA: strings.Repeat("a", 40), PushedHead: strings.Repeat("b", 40),
		PR:            &runstore.PRRef{Number: 42, URL: "https://example.test/acme/app/pull/42", TitleDigest: "4567cdef", StatusAt: &statusAt},
		DraftFallback: true, NeedsGuidance: true, StartedAt: at, Deadline: &deadline,
		FollowUp:     &runstore.FollowUp{PR: 41, PreviousRun: "20261119-120000-9999", Comments: 2, Session: "fresh"},
		OAuthAccount: "someone@example.com", Recipe: &runstore.RecipeRecord{Name: "ship", Source: "repo"},
		ProjectLayer: &runstore.ProjectLayerRecord{SHA256: strings.Repeat("d", 64), Generation: 7, Applied: true},
		ConfigSHA256: strings.Repeat("e", 64),
		Image:        &runstore.ImageInfo{BuiltAt: &built, BakedCommit: strings.Repeat("f", 40)},
		ChangedFiles: &runstore.ChangedFiles{Paths: []string{"a.go", "b.go"}, Total: 2},
		Rigor:        &runstore.RigorRecord{Mode: rigor.Pro, Level: rigor.Pro, From: rigor.FromRepo, At: runstore.RigorAtBootstrap},
		Engine:       &runstore.EngineRecord{Name: "V8", From: "repo"},
		OwnerDecisions: &runstore.OwnerDecisions{
			Decisions: []runstore.OwnerDecision{{File: "a.go", Summary: "only the owner can settle this"}}, Total: 1},
		Artifacts: []runstore.ArtifactFile{{Name: "plan.md", Bytes: 120, SHA256: strings.Repeat("1", 64), ContentType: "text/markdown"}},
		Execution: "projects/p/locations/r/jobs/j/executions/e-1", CostUSD: 1.25, Cost: &cost}
	spec := &task.Spec{Version: 1, RunID: id, Repo: "acme/app", Ref: "main", Workflow: "web",
		Task: "the run's prompt, which no row shows", Title: "the run's title", OAuthToken: "work",
		Recipe: &task.Recipe{Name: "ship", Source: "repo"}, Batch: "nightly", RequestedBy: "someone@example.com",
		Branch: "fugaro/" + id, PR: 42, PreviousRun: "20261119-120000-9999",
		FollowUpOf: &task.FollowUpOf{Run: "20261119-120000-9999", Keys: []string{"k1"}, Importance: "important"},
		Debt:       true}
	sum := runstore.NewSummary(rec, spec, at)
	// What the writer stamps and the caller never passes: the identity of the
	// run the object sits under (runstore.WriteSummary).
	sum.Version, sum.RunID, sum.Slug = runstore.SummaryVersion, id, slug
	data, err := json.Marshal(sum)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("the schema rejects the summary runstore writes: %v\n%s", err, data)
	}
	// The document the schema accepts is one the reader takes: a contract that
	// let through a shape DecodeSummary refuses would be a summary every
	// listing falls back from.
	back, err := runstore.DecodeSummary(data, slug, id)
	if err != nil {
		t.Fatalf("the summary this tree writes is refused by its own reader: %v", err)
	}
	if back.Record.Status != rec.Status || back.Spec().TitleLine() != spec.TitleLine() || back.AsRecord().PR.Number != rec.PR.Number {
		t.Errorf("the summary read back = %+v, want the run it was written from", back)
	}

	// The property lists are the Go types' own members: the schema names every
	// one of them and no other, so a field added to the projection alone (or
	// to the schema alone) is red here.
	for _, tc := range []struct {
		what string
		path []string
		want []string
	}{
		{"the summary", []string{"properties"}, summaryJSONNames[runstore.Summary](t)},
		{"the summary's task", []string{"$defs", "task", "properties"}, summaryJSONNames[runstore.SummaryTask](t)},
		{"the summary's record", []string{"$defs", "record", "properties"}, summaryJSONNames[runstore.SummaryRecord](t)},
	} {
		if got := summarySchemaProperties(t, file, tc.path...); !slices.Equal(got, tc.want) {
			t.Errorf("%s names the members %v, want the Go type's %v", tc.what, got, tc.want)
		}
	}

	// The version the schema pins is the version the reader reads.
	var doc struct {
		Properties struct {
			Version struct {
				Const int `json:"const"`
			} `json:"version"`
		} `json:"properties"`
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Properties.Version.Const != runstore.SummaryVersion {
		t.Errorf("%s pins version %d, want runstore.SummaryVersion (%d): a reader refuses every other version", file, doc.Properties.Version.Const, runstore.SummaryVersion)
	}

	// What the schema refuses: another version, no record, no time, no slug, an
	// id or a slug that is not one, and a record that is not one.
	for _, bad := range []string{
		strings.Replace(string(data), `"version":1`, `"version":2`, 1),
		strings.Replace(string(data), `"record":`, `"nothing":`, 1),
		strings.Replace(string(data), `"at":"2026-11-19T13:00:00Z"`, `"at":5`, 1),
		strings.Replace(string(data), `"slug":"acme-app"`, `"slug":"Acme-App"`, 1),
		strings.Replace(string(data), `"run_id":"20261119-130000-abcd"`, `"run_id":"nope"`, 1),
		strings.Replace(string(data), `"record":{"status":"succeeded"`, `"record":{"status":"other"`, 1),
	} {
		inst, err := jsonschema.UnmarshalJSON(strings.NewReader(bad))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(inst); err == nil {
			t.Errorf("the schema accepts %s", bad)
		}
	}

	// A member the schema does not know is the contract's own tolerance, and
	// the reader's own refusal: a newer writer's summary validates here, and a
	// listing reads the run's three objects for it.
	extra := strings.Replace(string(data), `"version":1`, `"version":1,"future":true`, 1)
	inst, err = jsonschema.UnmarshalJSON(strings.NewReader(extra))
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(inst); err != nil {
		t.Fatalf("the schema refuses a member it does not know, which a newer writer's summary needs: %v", err)
	}
	if _, err := runstore.DecodeSummary([]byte(extra), slug, id); err == nil {
		t.Error("the reader's strict decode accepted an unknown member")
	}
}

// TestProjectLayerSchemaTemplateSecrets (B0): a project-layer template may
// declare secrets, and the schema holds them to the same shape and name and
// variable checks config.ParseProjectRepos does — the two must agree, so a
// template an editor accepts is one the decoder accepts.
func TestProjectLayerSchemaTemplateSecrets(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	const head = "version: 1\nproject: aurora\ngcp_project: proj-1234\ntemplates:\n  p:\n    commands: { build: make, test: make test }\n    secrets: "
	anchor := config.ReposAnchor{Project: "aurora", GCPProject: "proj-1234"}
	for _, c := range []struct {
		name, secrets string
		ok            bool
	}{
		{"one entry", "[{ name: db, env: DB_URL }]", true},
		{"a file entry", "[{ name: db, env: DB_URL, file: true }]", true},
		{"an empty list", "[]", true},
		{"a reserved name", "[{ name: bitbucket-token, env: TOKEN_HERE }]", false},
		{"a Claude account token", "[{ name: claude-oauth-token-work, env: WORK_TOKEN }]", false},
		{"a reserved variable", "[{ name: db, env: PATH }]", false},
		{"a reserved variable prefix", "[{ name: db, env: LD_PRELOAD }]", false},
		{"a lower-case variable", "[{ name: db, env: db_url }]", false},
		{"no variable", "[{ name: db }]", false},
	} {
		text := head + c.secrets + "\n"
		schemaOK := sch.Validate(yamlInstance(t, []byte(text))) == nil
		_, ps := config.ParseProjectRepos([]byte(text), anchor)
		if schemaOK != (len(ps) == 0) {
			t.Errorf("%s: the schema says ok=%v and config.ParseProjectRepos gives %v", c.name, schemaOK, ps)
		}
		if schemaOK != c.ok {
			t.Errorf("%s: the schema says ok=%v; want %v", c.name, schemaOK, c.ok)
		}
	}
}

func TestFugaroSchemaOptionalBuild(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	for text, ok := range map[string]bool{
		"version: 2\nproject: a\ngit: { provider: github }\nworkflows:\n  w: { commands: { test: [make test] } }\n": true,
		"version: 1\nproject: a\ngit: { provider: github }\nworkflows:\n  w: { commands: { test: make test } }\n":   true,
		"version: 2\nproject: a\ngit: { provider: github }\nworkflows:\n  w: { commands: { build: [make] } }\n":     false,
	} {
		if err := sch.Validate(yamlInstance(t, []byte(text))); (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok=%v", text, err, ok)
		}
	}
}

func buildShardCases(head string) map[string]bool {
	return map[string]bool{
		head + "{ build: [{ name: a, run: [make a], when: { changed: ['a/**'] } }], test: [make t] }":    true,
		head + "{ build: [{ name: a, run: [make a], reports: ['r.xml'] }], test: [make t] }":             false,
		head + "{ build: [{ name: a, run: [make a], rerun_failed: { command: [x] } }], test: [make t] }": false,
		head + "{ build: [make, { name: a, run: [make a] }], test: [make t] }":                           false,
		head + "{ build: [{ name: a }], test: [make t] }":                                                false,
		head + "{ build: [{ name: a, run: [make a], when: { bogus: [x] } }], test: [make t] }":           false,
		head + "{ build: [{ name: a, run: [make a], when: { changed: [] } }], test: [make t] }":          false,
		head + "{ build: [{ name: '', run: [make a] }], test: [make t] }":                                false,
		head + "{ build: [{ name: '" + strings.Repeat("a", 41) + "', run: [make a] }], test: [make t] }": false,
		head + "{ build: [{ name: 'a b', run: [make a] }], test: [make t] }":                             false,
	}
}

func TestFugaroSchemaBuildShards(t *testing.T) {
	sch := compile(t, "fugaro.schema.json")
	for text, ok := range buildShardCases("version: 2\nproject: a\ngit: { provider: github }\nworkflows:\n  w:\n    commands: ") {
		if err := sch.Validate(yamlInstance(t, []byte(text+"\n"))); (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok=%v", text, err, ok)
		}
	}
}

func TestLayerSchemaBuildShards(t *testing.T) {
	sch := compile(t, "project-repos.schema.json")
	for text, ok := range buildShardCases("version: 2\nproject: a\ngcp_project: proj-1234\ntemplates:\n  p:\n    commands: ") {
		if err := sch.Validate(yamlInstance(t, []byte(text+"\n"))); (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok=%v", text, err, ok)
		}
	}
}

// TestHaltServiceReasonIsInBothSchemas: runstore.Halt is the halt of the result
// and of the run summary, and both close their halt object, so a field one
// lists and the other does not makes every such summary invalid.
func TestHaltServiceReasonIsInBothSchemas(t *testing.T) {
	for _, c := range []struct{ file, path string }{
		{"result.schema.json", "properties.halt"},
		{"run-summary.schema.json", "$defs.record.properties.halt"},
	} {
		data, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		var node any
		if err := json.Unmarshal(data, &node); err != nil {
			t.Fatal(err)
		}
		for _, k := range strings.Split(c.path, ".") {
			m, _ := node.(map[string]any)
			node = m[k]
		}
		props, _ := node.(map[string]any)["properties"].(map[string]any)
		if _, ok := props["service_reason"]; !ok {
			t.Errorf("%s: halt has no service_reason property", c.file)
		}
	}
}
