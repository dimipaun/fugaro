package config

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

const (
	plainEnvRepo      = minimalRepo + "git: { provider: github }\n"
	plainEnvWorkflows = plainEnvRepo + "workflows:\n  web: { template: p }\n  bare: { commands: { build: make, test: make test } }\n"
)

func plainEnvResolve(t *testing.T, repo string, l *ProjectRepos) (*Config, *Resolution) {
	t.Helper()
	c, res, ps := Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatalf("problems: %v", ps)
	}
	return c, res
}

func TestPlainEnvResolves(t *testing.T) {
	l := mustLayer(t, layerHead+"env: { URL: project, ONLY_PROJECT: p }\ntemplates:\n  p:\n    commands: { build: make, test: make test }\n    env: { URL: template, EMPTY: \"\" }\ndefault_template: p\n")
	onTemplate := map[string]string{"URL": "template", "ONLY_PROJECT": "p", "EMPTY": ""}
	c, _ := plainEnvResolve(t, plainEnvRepo, l)
	if got := c.Workflows[ImplicitWorkflow].Env; !maps.Equal(got, onTemplate) {
		t.Errorf("no workflows: env = %v, want %v", got, onTemplate)
	}
	// resources: is dropped, which resolves the file a second time.
	for _, repo := range []string{plainEnvWorkflows, strings.Replace(plainEnvWorkflows, "template: p }", "template: p, resources: { cpu: 2 } }", 1)} {
		c, res := plainEnvResolve(t, repo, l)
		if got := c.Workflows["web"].Env; !maps.Equal(got, onTemplate) {
			t.Errorf("web env = %v, want %v", got, onTemplate)
		}
		if got, want := c.Workflows["bare"].Env, map[string]string{"URL": "project", "ONLY_PROJECT": "p"}; !maps.Equal(got, want) {
			t.Errorf("bare env = %v, want %v", got, want)
		}
		if got := res.SourceOf("workflows.web.env.URL"); got != SourceTemplate("p") {
			t.Errorf("URL's source = %q", got)
		}
		if got := res.SourceOf("workflows.web.env.ONLY_PROJECT"); got != SourceProject {
			t.Errorf("ONLY_PROJECT's source = %q", got)
		}
	}
}

func TestPlainEnvSecretWins(t *testing.T) {
	const (
		project     = "env: { X: plain, KEPT: k }\n"
		template    = "templates:\n  p:\n    commands: { build: make, test: make test }\n"
		publication = "publications: [{ names: [api], build: [b], version: [v], secrets: [{ name: deploy, env: X }] }]"
		repoSecret  = "secrets: [{ name: x-token, env: X }]"
	)
	repo := func(add string) string {
		return plainEnvRepo + "workflows:\n  web: { template: p" + add + " }\n"
	}
	for _, tc := range []struct{ name, layer, repo string }{
		{"project against a template's secret", project + template + "    " + repoSecret + "\n", repo("")},
		{"project against a repository's secret", project + template, repo(", " + repoSecret)},
		{"project against a template publication's secret", project + template + "    " + publication + "\n", repo("")},
		{"template against a repository's secret", template + "    env: { X: plain, KEPT: k }\n", repo(", " + repoSecret)},
		{"with a dropped key", project + template, repo(", resources: { cpu: 2 }, " + repoSecret)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, res := plainEnvResolve(t, tc.repo, mustLayer(t, layerHead+tc.layer))
			if got, want := c.Workflows["web"].Env, map[string]string{"KEPT": "k"}; !maps.Equal(got, want) {
				t.Errorf("env = %v, want %v", got, want)
			}
			if src, ok := res.Sources["workflows.web.env.X"]; ok {
				t.Errorf("the dropped value has the source %q", src)
			}
		})
	}
}

func TestPlainEnvRefusals(t *testing.T) {
	const value = "s3cr3t-value"
	sch := compileABSchema(t, "project-repos.schema.json")
	levels := map[string]func(env string) string{
		"env": func(env string) string { return layerHead + "env: " + env + "\n" },
		"templates.p.env": func(env string) string {
			return layerHead + "templates:\n  p:\n    env: " + env + "\n"
		},
	}
	for _, tc := range []struct{ env, at, want string }{
		{"{ db_url: " + value + " }", ".db_url", "must be an upper-case environment variable name"},
		{"{ PATH: " + value + " }", ".PATH", "reserved"},
		{"{ FUGARO_X: " + value + " }", ".FUGARO_X", "reserved"},
		{"{ A: }", ".A", "must be text"},
		{"{ A: [" + value + "] }", ".A", "must be text"},
		{"{ A: { b: " + value + " } }", ".A", "must be text"},
		{"{ A: 'https://user:" + value + "@host/x' }", ".A", "holds a login"},
		{"{ A: 'https://" + value + "@host' }", ".A", "holds a login"},
		{"{ A: 'https://host/@scope https://" + value + "@host' }", ".A", "holds a login"},
		{"[" + value + "]", "", "must be a map of names to values"},
		{value, "", "must be a map of names to values"},
	} {
		for path, layer := range levels {
			// A login is the decoder's alone to refuse.
			if tc.want != "holds a login" && abSchemaAccepts(t, sch, layer(tc.env)) {
				t.Errorf("%s %s: project-repos.schema.json accepts it", path, tc.env)
			}
			got := layerProblems(t, layer(tc.env))
			if !strings.HasPrefix(got, path+tc.at) || !strings.Contains(got, tc.want) {
				t.Errorf("%s %s: problems %q, want one at %s containing %q", path, tc.env, got, path+tc.at, tc.want)
			}
			if strings.Contains(got, value) {
				t.Errorf("%s %s: the refusal prints the value: %q", path, tc.env, got)
			}
			if len(got) > 140 {
				t.Errorf("%s %s: the refusal is %d characters: %q", path, tc.env, len(got), got)
			}
		}
	}
	for _, tc := range []struct{ add, want string }{
		{"secrets: [{ name: x-token, env: A }]", "is also in secrets"},
		{"publications: [{ names: [api], build: [b], version: [v], secrets: [{ name: deploy, env: A }] }]", "is also in publications"},
	} {
		got := layerProblems(t, layerHead+"templates:\n  p:\n    env: { A: "+value+" }\n    "+tc.add+"\n")
		if !strings.Contains(got, "templates.p.env.A: "+tc.want) || strings.Contains(got, value) {
			t.Errorf("%s: problems %q, want %q and no value", tc.add, got, tc.want)
		}
	}
	for text, want := range map[string]string{
		"PORT: 8080":                   "8080",
		"ON: true":                     "true",
		"A: https://host/@scope/pkg":   "https://host/@scope/pkg",
		"A: user@example.com":          "user@example.com",
		"A: 'https://host user@other'": "https://host user@other",
	} {
		name, _, _ := strings.Cut(text, ":")
		for path, layer := range levels {
			if !abSchemaAccepts(t, sch, layer("{ "+text+" }")) {
				t.Errorf("%s %s: project-repos.schema.json refuses it", path, text)
			}
			l := mustLayer(t, layer("{ "+text+" }"))
			env := l.Env
			if path != "env" {
				env = l.Templates["p"].Env
			}
			if env[name] != want {
				t.Errorf("%s %s reads %q, want %q", path, text, env[name], want)
			}
		}
	}
}

func TestPlainEnvRefusedInARepository(t *testing.T) {
	l := mustLayer(t, layerHead+"env: { URL: project }\n")
	const web = "workflows:\n  web:\n    commands: { build: make, test: make test }\n"
	for _, tc := range []struct{ name, text, path string }{
		{"a workflow's", plainEnvRepo + web + "    env: { A: b }\n", "workflows.web.env"},
		{"an empty one", plainEnvRepo + web + "    env:\n", "workflows.web.env"},
		{"by a merge key", plainEnvRepo + web + "  api:\n    <<: { env: { A: b } }\n    commands: { build: make, test: make test }\n", "workflows.api.env"},
		{"top level", plainEnvRepo + "env: { A: b }\n" + web, "env"},
	} {
		for layer, given := range map[string]*ProjectRepos{"no layer": nil, "a layer": l} {
			_, _, ps := Resolve([]byte(tc.text), given)
			if len(ps) != 1 || ps[0].Path != tc.path || !strings.Contains(ps[0].Message, "belongs in the project's shared config: set it with fugaro config env") {
				t.Errorf("%s, %s: problems = %v", tc.name, layer, ps)
			}
		}
	}
}

func TestPlainEnvAbsentKeepsTheHash(t *testing.T) {
	data, err := json.Marshal(Workflow{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"env"`) {
		t.Fatalf("an absent env: is in the hashed JSON: %s", data)
	}
}
