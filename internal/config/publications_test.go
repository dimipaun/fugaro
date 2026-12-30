package config

import (
	"slices"
	"strings"
	"testing"
)

const publicationsYAML = `version: 2
project: acme
gcp_project: acme-gcp
git: {provider: github}
workflows:
  web:
    commands: {test: [echo test]}
    publications:
      - names: [api, api-client]
        build: [echo build]
        version: [echo 1.0.0]
        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]
`

func TestPublications(t *testing.T) {
	c, probs := Parse([]byte(publicationsYAML))
	if len(probs) != 0 {
		t.Fatalf("problems: %v", probs)
	}
	ps := c.Workflows["web"].Publications
	if len(ps) != 1 || !slices.Equal(ps[0].Names, []string{"api", "api-client"}) || ps[0].Secrets[0].Env != "REGISTRY_DEPLOY" {
		t.Fatalf("publications = %+v", ps)
	}
}

func TestPublicationsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ old, new, path string }{
		"duplicate in entry": {"api-client]", "api]", ".names[1]"},
		"duplicate across":   {"      - names", "      - {names: [api], build: [b], version: [v]}\n      - names", "publications[1].names[0]"},
		"bad name":           {"api-client]", "Api_Client]", ".names[1]"},
		"no names":           {"[api, api-client]", "[]", ".names"},
		"no build":           {"build: [echo build]", "build: []", ".build"},
		"blank version":      {"version: [echo 1.0.0]", `version: [" "]`, ".version[0]"},
		"reserved secret":    {"registry-deploy", "github-app-key", ".secrets[0].name"},
	} {
		t.Run(name, func(t *testing.T) {
			_, probs := Parse([]byte(strings.Replace(publicationsYAML, tc.old, tc.new, 1)))
			if !slices.ContainsFunc(probs, func(p Problem) bool { return strings.HasSuffix(p.Path, tc.path) }) {
				t.Fatalf("no problem at %s: %v", tc.path, probs)
			}
		})
	}
}

func TestPublicationsTemplate(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  svc:\n    publications:\n      - {names: [api], build: [echo build], version: [echo 1]}\n")
	p := l.Templates["svc"]
	if len(p.Publications) != 1 || !p.HasExecutable() {
		t.Fatalf("template = %+v", p)
	}
}

func TestPublicationSecretOverlapRefused(t *testing.T) {
	const at = "workflows.web.publications[0].secrets[0]"
	has := func(ps []Problem, path string) bool {
		return slices.ContainsFunc(ps, func(p Problem) bool { return p.Path == path })
	}
	for name, tc := range map[string]struct {
		add     string
		refused bool
	}{
		"same entry":               {"    secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]\n", true},
		"same name, other env":     {"    secrets: [{name: registry-deploy, env: OTHER, file: true}]\n", true},
		"same env, other name":     {"    secrets: [{name: other, env: REGISTRY_DEPLOY}]\n", true},
		"distinct":                 {"    secrets: [{name: other, env: OTHER}]\n", false},
		"name in another workflow": {"  api:\n    commands: {test: [t]}\n    secrets: [{name: registry-deploy, env: X}]\n", true},
		"env in another workflow":  {"  api:\n    commands: {test: [t]}\n    secrets: [{name: other, env: REGISTRY_DEPLOY}]\n", false},
	} {
		if _, ps := Parse([]byte(publicationsYAML + tc.add)); has(ps, at) != tc.refused || !tc.refused && len(ps) != 0 {
			t.Errorf("%s: %v", name, ps)
		}
	}

	pub := "    publications:\n      - {names: [api], build: [b], version: [v], secrets: [{name: deploy, env: DEPLOY}]}\n"
	sec := "    secrets: [{name: deploy, env: DEPLOY}]\n"
	_, ps := ParseProjectRepos([]byte(layerHead+"templates:\n  svc:\n"+sec+pub), testAnchor)
	if !has(ps, "templates.svc.publications[0].secrets[0]") {
		t.Errorf("one template: %v", ps)
	}
	_, ps = ParseProjectRepos([]byte(layerHead+"templates:\n  a:\n"+pub+"  b:\n"+sec), testAnchor)
	if !has(ps, "templates.a.publications[0].secrets[0]") {
		t.Errorf("across templates: %v", ps)
	}
	// The overlap that only the merge of template and repository makes.
	l := mustLayer(t, layerHead+"templates:\n  web:\n"+pub)
	repo := "version: 2\nproject: acme\ngcp_project: acme-fugaro\ngit: {provider: github}\nworkflows:\n  web:\n    template: web\n    commands: {test: [t]}\n" + sec
	if _, _, ps := Resolve([]byte(repo), l); !has(ps, at) {
		t.Errorf("merged: %v", ps)
	}

	c, _ := Parse([]byte(publicationsYAML))
	providers := map[string]ModelProvider{"deepseek": {Secret: "registry-deploy"}}
	if ps := CheckWorkflowProviderSecrets(c, providers); !has(ps, at+".name") {
		t.Errorf("provider key: %v", ps)
	}
}
