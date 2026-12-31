package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const minimalRepo = "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"

func TestResolveMinimalTakesTheDefaultTemplate(t *testing.T) {
	l := mustLayer(t, testLayer)
	c, res, ps := Resolve([]byte(minimalRepo), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if c.Layer != l {
		t.Fatal("the resolved config does not carry its layer")
	}
	w, ok := c.Workflows[ImplicitWorkflow]
	if !ok || len(c.Workflows) != 1 {
		t.Fatalf("workflows = %v", c.Workflows)
	}
	if w.Commands.Test != "./gradlew test" || w.Template != "java-service" ||
		w.Timeouts.Total.Duration != 2*time.Hour || w.Timeouts.Stage.Duration != 60*time.Minute {
		t.Fatalf("workflow = %+v", w)
	}
	if c.Git.Provider != "github" || c.Agent.ReviewRounds != 3 || c.Agent.Recipe != "claude-solo" || c.Git.PR.EarlyDraftOn() {
		t.Fatalf("defaults not applied: %+v %+v", c.Git, c.Agent)
	}
	for path, want := range map[string]string{
		"project":                            SourceRepo,
		"git.provider":                       SourceProject,
		"git.pr.labels":                      SourceProject,
		"git.base_branch":                    SourceDefault,
		"workflows.default.commands.test":    SourceTemplate("java-service"),
		"workflows.default.template":         SourceProject,
		"workflows.default.timeouts.stage":   SourceDefault,
		"workflows.default.resources.memory": SourceTemplate("java-service"),
		"workflows.default.image.apt":        SourceTemplate("java-service"),
		"workflows.default.rebuild.check":    SourceDefault,
		"agent.first_line_rounds":            SourceDefault,
	} {
		if got := res.SourceOf(path); got != want {
			t.Errorf("SourceOf(%s) = %q, want %q", path, got, want)
		}
	}
	if res.LayerSHA256 != LayerSum([]byte(testLayer)) || res.ConfigSHA256 != c.SHA256() {
		t.Fatalf("sums = %+v", res)
	}
}

func TestTitleKeysResolveRepoOverLayer(t *testing.T) {
	layer := strings.Replace(testLayer, "    pr:\n", "    pr:\n      title_pattern: '^A '\n      title_fallback_prefix: 'A '\n", 1)
	l := mustLayer(t, layer)
	c, res, ps := Resolve([]byte(minimalRepo+"git:\n  pr:\n    title_pattern: '^(A|B) '\n"), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if c.Git.PR.TitlePattern != "^(A|B) " || c.Git.PR.TitleFallbackPrefix != "A " {
		t.Fatalf("pr = %+v", c.Git.PR)
	}
	if got := res.SourceOf("git.pr.title_pattern"); got != SourceRepo {
		t.Errorf("pattern source = %q", got)
	}
	if got := res.SourceOf("git.pr.title_fallback_prefix"); got != SourceProject {
		t.Errorf("prefix source = %q", got)
	}
	if re, err := c.Git.PR.TitleRule(); err != nil || !re.MatchString("B x") {
		t.Errorf("TitleRule = %v, %v", re, err)
	}
	if _, err := (PRSettings{TitlePattern: "("}).TitleRule(); err == nil {
		t.Error("a bad pattern compiled")
	}
}

func TestTitleKeysAbsentKeepTheHash(t *testing.T) {
	data, err := json.Marshal(PRSettings{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(data)), "title") {
		t.Fatalf("an absent title key is in the hashed JSON: %s", data)
	}
	if re, err := (PRSettings{}).TitleRule(); re != nil || err != nil {
		t.Errorf("TitleRule = %v, %v", re, err)
	}
}

// The golden table: each row is one repository file over testLayer, and
// the values and sources it must resolve to.
func TestResolveTable(t *testing.T) {
	type want struct{ value, source string }
	for _, tc := range []struct {
		name string
		repo string
		get  map[string]func(*Config) string
		want map[string]want
	}{
		{
			// review_rounds is a tighten-only key (B4): a repository's value
			// beats the project's where it raises it, and is dropped where it
			// lowers it (TestTightenOnly).
			name: "a repository scalar beats the project",
			repo: minimalRepo + "agent:\n  review_rounds: 9\n",
			get:  map[string]func(*Config) string{"agent.review_rounds": func(c *Config) string { return itoa(c.Agent.ReviewRounds) }},
			want: map[string]want{"agent.review_rounds": {"9", SourceRepo}},
		},
		{
			name: "false beats a project true, and the project's false beats the default",
			repo: minimalRepo + "git:\n  pr:\n    checkpoints: false\n",
			get: map[string]func(*Config) string{
				"git.pr.checkpoints": func(c *Config) string { return btoa(c.Git.PR.CheckpointsOn()) },
				"git.pr.early_draft": func(c *Config) string { return btoa(c.Git.PR.EarlyDraftOn()) },
			},
			want: map[string]want{"git.pr.checkpoints": {"false", SourceRepo}, "git.pr.early_draft": {"false", SourceProject}},
		},
		{
			name: "a list is replaced, never appended",
			repo: minimalRepo + "git:\n  pr:\n    labels: [mine]\n",
			get:  map[string]func(*Config) string{"git.pr.labels": func(c *Config) string { return strings.Join(c.Git.PR.Labels, ",") }},
			want: map[string]want{"git.pr.labels": {"mine", SourceRepo}},
		},
		{
			name: "an empty list clears",
			repo: minimalRepo + "git:\n  pr:\n    labels: []\n",
			get:  map[string]func(*Config) string{"git.pr.labels": func(c *Config) string { return strings.Join(c.Git.PR.Labels, ",") }},
			want: map[string]want{"git.pr.labels": {"", SourceRepo}},
		},
		{
			name: "null sets nothing",
			repo: minimalRepo + "git:\n  pr:\n    labels:\n",
			get:  map[string]func(*Config) string{"git.pr.labels": func(c *Config) string { return strings.Join(c.Git.PR.Labels, ",") }},
			want: map[string]want{"git.pr.labels": {"fugaro", SourceProject}},
		},
		{
			name: "template: picks another template",
			repo: minimalRepo + "template: node-web\n",
			get: map[string]func(*Config) string{
				"workflows.default.image.tools.node": func(c *Config) string { return c.Workflows["default"].Image.Tools["node"] },
				"workflows.default.template":         func(c *Config) string { return c.Workflows["default"].Template },
			},
			want: map[string]want{
				"workflows.default.image.tools.node": {"20", SourceTemplate("node-web")},
				"workflows.default.template":         {"node-web", SourceRepo},
			},
		},
		{
			name: "a workflow overrides one field of its template",
			repo: minimalRepo + "workflows:\n  api:\n    template: java-service\n    commands:\n      test: ./gradlew test -x slow\n    resources: { memory: 8Gi }\n",
			get: map[string]func(*Config) string{
				"workflows.api.commands.test":    func(c *Config) string { return c.Workflows["api"].Commands.Test },
				"workflows.api.commands.build":   func(c *Config) string { return c.Workflows["api"].Commands.Build },
				"workflows.api.resources.cpu":    func(c *Config) string { return itoa(c.Workflows["api"].Resources.CPU) },
				"workflows.api.resources.memory": func(c *Config) string { return c.Workflows["api"].Resources.Memory },
			},
			want: map[string]want{
				"workflows.api.commands.test":  {"./gradlew test -x slow", SourceRepo},
				"workflows.api.commands.build": {"./gradlew assemble", SourceTemplate("java-service")},
				// The resources: block beside them is the template's, not the
				// file's: a repository's workflows.*.resources is read and
				// ignored (D3421, TestRetiredWorkflowResources).
				"workflows.api.resources.cpu":    {"4", SourceTemplate("java-service")},
				"workflows.api.resources.memory": {"16Gi", SourceTemplate("java-service")},
			},
		},
		{
			name: "a workflow without template: takes nothing from any template",
			repo: minimalRepo + "workflows:\n  web:\n    commands: { build: make, test: make test }\n",
			get: map[string]func(*Config) string{
				"workflows.web.resources.memory": func(c *Config) string { return c.Workflows["web"].Resources.Memory },
				"workflows.web.timeouts.total":   func(c *Config) string { return c.Workflows["web"].Timeouts.Total.String() },
			},
			want: map[string]want{
				"workflows.web.resources.memory": {"8Gi", SourceDefault},
				"workflows.web.timeouts.total":   {"3h0m0s", SourceDefault},
			},
		},
		{
			name: "a repository Dockerfile replaces the template's image settings",
			repo: minimalRepo + "workflows:\n  api:\n    template: java-service\n    dockerfile: .fugaro/api.Dockerfile\n",
			get: map[string]func(*Config) string{
				"workflows.api.image.apt":  func(c *Config) string { return strings.Join(c.Workflows["api"].Image.Apt, ",") },
				"workflows.api.dockerfile": func(c *Config) string { return c.Workflows["api"].Dockerfile },
			},
			want: map[string]want{
				"workflows.api.image.apt":  {"", SourceDefault},
				"workflows.api.dockerfile": {".fugaro/api.Dockerfile", SourceRepo},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, res, ps := Resolve([]byte(tc.repo), mustLayer(t, testLayer))
			if len(ps) > 0 {
				t.Fatal(ps)
			}
			for path, w := range tc.want {
				if got := tc.get[path](c); got != w.value {
					t.Errorf("%s = %q, want %q", path, got, w.value)
				}
				if got := res.SourceOf(path); got != w.source {
					t.Errorf("source of %s = %q, want %q", path, got, w.source)
				}
			}
		})
	}
}

func TestResolveProblemsNameTheLayer(t *testing.T) {
	l := mustLayer(t, strings.Replace(testLayer, "default_template:", "  bare: {}\ndefault_template:", 1))
	// A template whose timeout pair only the merged workflow can be judged on:
	// the template is valid alone — validateTemplate checks each timeout is
	// positive, not that the reserve fits the total — and the problem is the
	// workflow's own, at a path the template set.
	shortLayer := mustLayer(t, strings.Replace(testLayer, "default_template:", "  short: { timeouts: { total: 1m, finalize_reserve: 5m } }\ndefault_template:", 1))
	for _, tc := range []struct {
		name, repo, want string
		layer            *ProjectRepos
	}{
		{"an unknown template", minimalRepo + "template: nope\n", `template: names template "nope", which project acme's layer does not have (its templates: bare, java-service, node-web)`, nil},
		{"template: beside workflows:", minimalRepo + "template: node-web\nworkflows:\n  web: { commands: { build: a, test: b } }\n", "applies only to a fugaro.yaml with no workflows:", nil},
		{"a value the repository set says nothing more", minimalRepo + "workflows:\n  api:\n    template: node-web\n    commands: { test: '' }\n", "workflows.api.commands.test: is required; ", nil},
		{"a value the template set names the template", minimalRepo + "workflows:\n  api:\n    template: short\n", "workflows.api.timeouts.finalize_reserve: must be shorter than timeouts.total (set by template short)", shortLayer},
		{"a value neither set names the template", minimalRepo + "workflows:\n  api:\n    template: bare\n", "workflows.api.commands.test: is required (set neither by the repository nor by template bare)", nil},
		{"a value the template set names the template for a bidi workflow name", minimalRepo + "workflows:\n  \"a\\u202eb\":\n    template: bare\n", "commands.test: is required (set neither by the repository nor by template bare)", nil},
		{"another project's layer", "version: 1\nproject: other\ngcp_project: acme-fugaro\n", `the project layer given is project "acme"'s`, nil},
		{"an unanchored file", "version: 1\nproject: acme\n", "the project layer applies only to a fugaro.yaml whose gcp_project: names it", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lyr := l
			if tc.layer != nil {
				lyr = tc.layer
			}
			_, _, ps := Resolve([]byte(tc.repo), lyr)
			var msgs []string
			for _, p := range ps {
				msgs = append(msgs, p.String())
			}
			if got := strings.Join(msgs, "; ") + "; "; !strings.Contains(got, tc.want) {
				t.Fatalf("problems %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveWithoutLayerIsParse(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "config", "valid", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatal("no corpus")
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		c, res, ps := Resolve(data, nil)
		if len(ps) > 0 || c == nil || res.LayerSHA256 != "" || res.ConfigSHA256 != c.SHA256() {
			t.Errorf("%s: %v", f, ps)
		}
	}
	_, _, ps := Resolve([]byte(minimalRepo+"template: x\n"), nil)
	if len(ps) != 1 || ps[0].Code != CodeNeedsLayer {
		t.Fatalf("a template with no layer: %v", ps)
	}
	_, _, ps = Resolve([]byte(minimalRepo+"git: { provider: github }\n"), nil)
	if len(ps) == 0 || !strings.Contains(ps[len(ps)-1].Message, "takes one from project acme's layer") || ps[len(ps)-1].Code != CodeNeedsLayer {
		t.Fatalf("an anchored file with no workflows: %v", ps)
	}
	// A missing git.provider may be the layer's; a wrong one written is not.
	for text, want := range map[string]string{"": CodeNeedsLayer, "git: { provider: gitlab }\n": ""} {
		_, _, ps := Resolve([]byte(minimalRepo+text), nil)
		if len(ps) == 0 || ps[0].Path != "git.provider" || ps[0].Code != want {
			t.Errorf("%q: %v", text, ps)
		}
	}
	// Without a layer every key the file sets is the repository's.
	_, res, ps := Resolve([]byte(minimalRepo+"git: { provider: github }\nworkflows:\n  api: { commands: { build: a, test: b } }\n"), nil)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	for path, want := range map[string]string{"git.provider": SourceRepo, "workflows.api.commands.test": SourceRepo, "git.base_branch": SourceDefault} {
		if got := res.SourceOf(path); got != want {
			t.Errorf("SourceOf(%s) = %q, want %q", path, got, want)
		}
	}
}

// anchored is a corpus file anchored to GCP project acme-fugaro, and a
// project layer for it that sets nothing.
func anchored(t *testing.T, data []byte) ([]byte, *ProjectRepos) {
	t.Helper()
	project, err := ProjectOf(data)
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := GCPProjectOf(data); g == "" {
		data = append([]byte("gcp_project: acme-fugaro\n"), data...)
	}
	g, _ := GCPProjectOf(data)
	l, ps := ParseProjectRepos([]byte("version: 1\nproject: "+project+"\ngcp_project: "+g+"\n"), ReposAnchor{Project: project, GCPProject: g})
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	return data, l
}

// TestResolveOverAnEmptyLayerIsParse is the merge's property: a layer that
// sets nothing changes nothing, so every valid file resolves to the config
// Parse reads, byte for byte.
func TestResolveOverAnEmptyLayerIsParse(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "config", "valid", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatal("no corpus")
	}
	cases := map[string][]byte{
		"literals": []byte(literalsRepo),
		"anchors and merge keys": []byte(minimalRepo + "git: { provider: github }\nworkflows:\n" +
			"  api: &w\n    commands: &c { build: make, test: make test }\n    timeouts: { total: 1h }\n" +
			"  web:\n    <<: *w\n    commands: { <<: *c, test: make check }\n" +
			"  cli: *w\n"),
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		cases[filepath.Base(f)] = data
	}
	for name, data := range cases {
		data, l := anchored(t, data)
		want, ps := Parse(data)
		if len(ps) > 0 {
			t.Fatalf("%s: Parse: %v", name, ps)
		}
		c, res, ps := Resolve(data, l)
		if len(ps) > 0 {
			t.Errorf("%s: %v", name, ps)
			continue
		}
		if res.ConfigSHA256 != want.SHA256() {
			t.Errorf("%s: resolves to %+v, Parse reads %+v", name, *c, *want)
		}
	}
}

// TestResolveDropsTheLayersPerRepoRigorMap: defaults.rigor.repos is the project
// layer's alone (LD4). It names the level each repository of the project runs
// at, a repository's own file cannot write it (Rigor.UnmarshalYAML refuses the
// key), and so it has no half to merge with: left in the document the merged
// config is decoded from, it makes the strict decode refuse every repository of
// the project. The layer keeps the map, and ProjectRigor reads it there, which
// is what the resolution carries it for.
func TestResolveDropsTheLayersPerRepoRigorMap(t *testing.T) {
	l := mustLayer(t, strings.Replace(testLayer, "defaults:\n",
		"defaults:\n  rigor:\n    default: pro\n    repos: { acme/app: critical }\n", 1))
	c, res, ps := Resolve([]byte(minimalRepo), l)
	if len(ps) > 0 {
		t.Fatalf("a repository resolving over a layer that names its per-repo levels: %v", ps)
	}
	// The layer's areas and default do reach the merged block — they are what a
	// run's area rules are read from — and the per-repo map does not.
	if c.Rigor == nil || c.Rigor.Default != "pro" || len(c.Rigor.Areas) != 0 {
		t.Fatalf("Rigor = %+v, want the layer's default and no areas", c.Rigor)
	}
	if got := res.SourceOf("rigor.default"); got != SourceProject {
		t.Errorf("SourceOf(rigor.default) = %q, want %q", got, SourceProject)
	}
	for p, src := range res.Sources {
		if p == "rigor.repos" || strings.HasPrefix(p, "rigor.repos.") {
			t.Errorf("Sources[%s] = %q: the map belongs to the layer, not to the merged config", p, src)
		}
	}
	if got := c.ProjectRigor().ProjectRepos["acme/app"]; got != "critical" {
		t.Errorf("ProjectRigor().ProjectRepos = %v, want the layer's map", c.ProjectRigor().ProjectRepos)
	}
}

// TestResolveLeavesTheLayersEnginesOut: Config has no field for the layer's
// retired defaults.engines and defaults.engine (D5097); left in the merged
// document, the strict decode refused every repository of the project ("field
// engines not found in type config.Config").
func TestResolveLeavesTheLayersEnginesOut(t *testing.T) {
	l := mustLayer(t, strings.Replace(testLayer, "defaults:\n",
		"defaults:\n"+
			"  engines:\n    fast:\n      crafts: {coder: {model: vendor/model-a}}\n"+
			"  engine:\n    default: fast\n    repos: { acme/app: fast }\n", 1))
	_, res, ps := Resolve([]byte(minimalRepo), l)
	if len(ps) > 0 {
		t.Fatalf("a repository resolving over a layer with an engines catalog and pick: %v", ps)
	}
	for p, src := range res.Sources {
		if p == "engines" || p == "engine" || strings.HasPrefix(p, "engines.") || strings.HasPrefix(p, "engine.") {
			t.Errorf("Sources[%s] = %q: the retired blocks reach no merged config", p, src)
		}
	}
}

// literalsRepo holds values YAML would read as numbers, a date or a bool,
// and folded, literal and tagged scalars whose decoded value depends on
// chomping, a more-indented line or an explicit tag, not just its text.
const literalsRepo = minimalRepo + `git:
  provider: github
  base_branch: 1.10
  pr:
    labels: [1.10, 1e3, 0x10, yes]
    early_draft: !!bool >-
      true
agent:
  model: 0x10
  review_rounds: !!int |-
    9
workflows:
  api:
    commands: { build: 1e3, test: 010 }
  lit1:
    commands:
      build: >
        folded  text
          more
      test: >
        a
         b
        c
  lit2:
    commands:
      build: >+
        a

      test: >-
        a

  lit3:
    commands:
      build: |+
        a

      test: !!binary |
        SGVsbG8=
`

// TestResolveKeepsLiterals: a value reaches the resolved config as it was
// written, from either layer, never decoded and printed again.
func TestResolveKeepsLiterals(t *testing.T) {
	// want is Parse's own decode of literalsRepo: the oracle the merge must
	// match, since Parse never goes through the node merge at all.
	want, ps := Parse([]byte(literalsRepo))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	l := mustLayer(t, strings.Replace(strings.Replace(strings.Replace(testLayer, "labels: [fugaro]", "labels: [1.10, 0x10]", 1),
		"build: npm run build, test: npm test", "build: 1e3, test: 010", 1),
		"default_template:", "  lit:\n    commands:\n      build: >\n        folded  text\n          more\n"+
			"      test: |+\n        a\n\ndefault_template:", 1))
	c, _, ps := Resolve([]byte(literalsRepo), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	api := c.Workflows["api"]
	if c.Git.BaseBranch != "1.10" || strings.Join(c.Git.PR.Labels, ",") != "1.10,1e3,0x10,yes" ||
		api.Commands.Build != "1e3" || api.Commands.Test != "010" {
		t.Fatalf("repository values changed: %q %q %+v", c.Git.BaseBranch, c.Git.PR.Labels, api.Commands)
	}
	// agent.model is a lifted key (D3237, R2), so the number-like literal is
	// read by the file's own decode and dropped before the merge: the value
	// the config carries is the empty one, and Parse's decode of the same file
	// — the oracle the rest of this test compares against — agrees, which is
	// the property the fixture is really about.
	if c.Agent.Model != "" || c.Agent.Model != want.Agent.Model {
		t.Fatalf("agent.model = %q, want the drop's empty value; Parse's own decode carries %q", c.Agent.Model, want.Agent.Model)
	}
	// review_rounds and early_draft are tagged (!!int, !!bool) block
	// scalars: a merge that drops the tag re-marshals them as plain
	// double-quoted strings, which fails to decode into an int or a bool.
	if c.Agent.ReviewRounds != want.Agent.ReviewRounds || c.Git.PR.EarlyDraftOn() != want.Git.PR.EarlyDraftOn() {
		t.Fatalf("tagged block scalars changed: review_rounds=%v (want %v) early_draft=%v (want %v)",
			c.Agent.ReviewRounds, want.Agent.ReviewRounds, c.Git.PR.EarlyDraftOn(), want.Git.PR.EarlyDraftOn())
	}
	// Folded, literal, chomping, a more-indented line and an explicit tag
	// (lit1-lit3 in literalsRepo) must reach the resolved config exactly as
	// Parse, which never merges nodes, reads them.
	for _, name := range []string{"lit1", "lit2", "lit3"} {
		got, w := c.Workflows[name].Commands, want.Workflows[name].Commands
		if got.Build != w.Build || got.Test != w.Test {
			t.Errorf("%s: commands = %+v, want %+v (Parse)", name, got, w)
		}
	}
	c, _, ps = Resolve([]byte(minimalRepo+"git:\n  base_branch: 2026-10-08\ntemplate: node-web\n"), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	w := c.Workflows[ImplicitWorkflow]
	if c.Git.BaseBranch != "2026-10-08" || strings.Join(c.Git.PR.Labels, ",") != "1.10,0x10" || w.Commands.Build != "1e3" || w.Commands.Test != "010" {
		t.Fatalf("layer values changed: %q %q %+v", c.Git.BaseBranch, c.Git.PR.Labels, w.Commands)
	}
	// The layer side: a template's own folded and literal scalars must reach
	// the resolved config exactly as the layer's own strict decode read
	// them (l.Templates, which never merges nodes either).
	c, _, ps = Resolve([]byte(minimalRepo+"template: lit\n"), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	got, wantLit := c.Workflows[ImplicitWorkflow].Commands, l.Templates["lit"].Commands
	if got.Build != wantLit.Build || got.Test != wantLit.Test {
		t.Fatalf("layer template commands = %+v, want %+v (the layer's own decode)", got, wantLit)
	}
}

// TestResolveRefusesKeysThatAreNotStrings: a workflow key YAML reads as a
// number, a bool or null would decode as another type and lose its
// workflow, so it is refused, with or without a layer.
func TestResolveRefusesKeysThatAreNotStrings(t *testing.T) {
	wf := "    commands: { build: make, test: make test }\n"
	for _, tc := range []struct{ name, repo, want string }{
		{"int", minimalRepo + "workflows:\n  1:\n" + wf, `line 5: has, under workflows, the key "1", which YAML reads as int, not a string; quote it`},
		{"bool", minimalRepo + "workflows:\n  true:\n" + wf, `line 5: has, under workflows, the key "true", which YAML reads as bool, not a string; quote it`},
		{"null", minimalRepo + "workflows:\n  ~:\n" + wf, `line 5: has, under workflows, the key "~", which YAML reads as null, not a string; quote it`},
		{"mixed", minimalRepo + "workflows:\n  api:\n" + wf + "  2:\n" + wf, `line 7: has, under workflows, the key "2", which YAML reads as int, not a string; quote it`},
	} {
		for _, l := range []*ProjectRepos{nil, mustLayer(t, testLayer)} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, ps := Resolve([]byte(tc.repo), l)
				if len(ps) != 1 || !strings.HasPrefix(ps[0].String(), tc.want) {
					t.Fatalf("layer %v: problems %v, want %q", l != nil, ps, tc.want)
				}
			})
		}
	}
}

// TestResolveEscapesNames: a project or workflow name in a problem is
// printed with its control and formatting characters escaped.
func TestResolveEscapesNames(t *testing.T) {
	l := mustLayer(t, testLayer)
	for _, tc := range []struct {
		name, repo string
		l          *ProjectRepos
	}{
		{"no layer hint", "version: 1\nproject: \"ac\\e[31mme\\u202e\"\ngcp_project: acme-fugaro\n", nil},
		{"template with no layer", minimalRepo + "workflows:\n  \"a\\e[2Jb\\u202e\":\n    template: x\n", nil},
		{"unknown template", minimalRepo + "workflows:\n  \"a\\e[2Jb\\u202e\":\n    template: nope\n", l},
		{"workflow name", minimalRepo + "git: { provider: github }\nworkflows:\n  \"a\\e[2Jb\\u202e\": { commands: { build: a, test: b } }\n", nil},
		// yaml.v3 percent-decodes a verbatim tag, so a key's own tag (not
		// just its value) can carry control or formatting characters.
		{"a key's tag", minimalRepo + "workflows:\n  !<tag:x,2000:%1B%5B2J%E2%80%AE> api:\n    commands: { build: a, test: b }\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, ps := Resolve([]byte(tc.repo), tc.l)
			if len(ps) == 0 {
				t.Fatal("no problems")
			}
			for _, p := range ps {
				if s := p.String(); strings.ContainsAny(s, "\x1b\u202e") {
					t.Fatalf("problem %q prints a control or formatting character", s)
				}
			}
		})
	}
}

func TestResolveSourceOfListsAndAncestors(t *testing.T) {
	l := mustLayer(t, testLayer)
	_, res, ps := Resolve([]byte(minimalRepo+"workflows:\n  api:\n    template: java-service\n    cache: [{ key: [a], paths: [b] }]\n"), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	for path, want := range map[string]string{
		"git.pr.labels[0]":              SourceProject,
		"workflows.api.cache[0].key[0]": SourceRepo,
		"workflows.api.image.apt[0]":    SourceTemplate("java-service"),
		"workflows.api.commands.test.x": SourceTemplate("java-service"),
		"workflows.api.cache":           SourceRepo,
		"workflows.api.timeouts.stage":  SourceDefault,
	} {
		if got := res.SourceOf(path); got != want {
			t.Errorf("SourceOf(%s) = %q, want %q", path, got, want)
		}
	}
}

// TestResolveEmptyDockerfileKeepsTheTemplateImage: dockerfile: "" names no
// Dockerfile, so it does not drop the template's image: block.
func TestResolveEmptyDockerfileKeepsTheTemplateImage(t *testing.T) {
	c, res, ps := Resolve([]byte(minimalRepo+"workflows:\n  api:\n    template: java-service\n    dockerfile: \"\"\n"), mustLayer(t, testLayer))
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if got := strings.Join(c.Workflows["api"].Image.Apt, ","); got != "graphviz" || res.SourceOf("workflows.api.image.apt") != SourceTemplate("java-service") {
		t.Fatalf("image.apt = %q from %s", got, res.SourceOf("workflows.api.image.apt"))
	}
}

// TestResolveWorkflowTemplateAllDigits: an unquoted all-digit template name
// (such as 12345) decodes as a YAML int in the plain tree, but is a valid
// template name (ProjectNameRE); Resolve must read it through the
// strict-typed Config.Workflows[name].Template, not an untyped assertion
// on the tree, so an unknown one is reported rather than silently treated
// as no template (which would surface as unrelated "commands.test is
// required" errors instead).
func TestResolveWorkflowTemplateAllDigits(t *testing.T) {
	l := mustLayer(t, testLayer)
	_, _, ps := Resolve([]byte(minimalRepo+"workflows:\n  api:\n    template: 12345\n"), l)
	var msgs []string
	for _, p := range ps {
		msgs = append(msgs, p.String())
	}
	want := `workflows.api.template: names template "12345", which project acme's layer does not have (its templates: java-service, node-web)`
	if got := strings.Join(msgs, "; "); !strings.Contains(got, want) {
		t.Fatalf("problems %q, want %q", got, want)
	}
}

// TestResolveEmptyWorkflowsBlockFallsBackToTemplate: an explicit
// `workflows: {}` must be treated the same as omitting workflows: or
// writing `workflows:` with no value, taking the implicit workflow from
// template: or the project's default_template, not merged as a (valid but
// empty) workflows: map that only later fails Validate's generic
// "must define at least one workflow", losing the project-layer hint.
func TestResolveEmptyWorkflowsBlockFallsBackToTemplate(t *testing.T) {
	l := mustLayer(t, testLayer)
	c, res, ps := Resolve([]byte(minimalRepo+"workflows: {}\n"), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	w, ok := c.Workflows[ImplicitWorkflow]
	if !ok || len(c.Workflows) != 1 || w.Template != "java-service" {
		t.Fatalf("workflows = %v", c.Workflows)
	}
	if got := res.SourceOf("workflows.default.template"); got != SourceProject {
		t.Fatalf("source = %q, want %q", got, SourceProject)
	}
}

func TestResolveIsDeterministic(t *testing.T) {
	l := mustLayer(t, testLayer)
	first, _, _ := Resolve([]byte(minimalRepo), l)
	for range 20 {
		c, _, _ := Resolve([]byte(minimalRepo), l)
		if c.SHA256() != first.SHA256() {
			t.Fatal("two resolutions of the same inputs differ")
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func btoa(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// TestResolveDropsATemplatesRetiredCheckout pins that a template's checkout
// retires with the repository's (D3440): ParseProjectRepos drops the two
// retired values, baked and clone, from the tree Resolve merges, so the
// template's value reaches nothing and the workflow resolves to the baked
// default.
func TestResolveDropsATemplatesRetiredCheckout(t *testing.T) {
	head := "version: 1\nproject: acme\ngcp_project: acme-fugaro\n"
	l := mustLayer(t, head+"templates:\n  p:\n    checkout: clone\n    commands: { build: make, test: make test }\n")
	c, res, ps := Resolve([]byte(minimalRepo+"git: { provider: github }\ntemplate: p\n"), l)
	if len(ps) > 0 {
		t.Fatalf("problems: %v", ps)
	}
	if w := c.Workflows[ImplicitWorkflow]; w.Checkout != CheckoutBaked {
		t.Fatalf("Checkout = %q, want %q (a template's retired checkout must decide nothing)", w.Checkout, CheckoutBaked)
	}
	if got := res.SourceOf("workflows.default.checkout"); got != SourceDefault {
		t.Fatalf("SourceOf(checkout) = %q, want %q", got, SourceDefault)
	}
}

func TestLayeredCorpus(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "project-layer", "valid", "full.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	l, ps := ParseProjectRepos(data, ReposAnchor{Project: "aurora", GCPProject: "proj-1234"})
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	for _, kind := range []string{"valid", "invalid"} {
		files, err := filepath.Glob(filepath.Join("..", "..", "testdata", "config", "layered", kind, "*.yaml"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no layered %s corpus", kind)
		}
		for _, f := range files {
			repo, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			c, _, ps := Resolve(repo, l)
			switch {
			case kind == "valid" && len(ps) > 0:
				t.Errorf("%s: unexpected problems %v", f, ps)
			case kind == "invalid" && c != nil:
				t.Errorf("%s: resolved without problems, want invalid", f)
			}
		}
	}
}
