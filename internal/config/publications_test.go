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

func TestPublicationsProfile(t *testing.T) {
	l := mustLayer(t, layerHead+"profiles:\n  svc:\n    publications:\n      - {names: [api], build: [echo build], version: [echo 1]}\n")
	p := l.Profiles["svc"]
	if len(p.Publications) != 1 || !p.HasExecutable() {
		t.Fatalf("profile = %+v", p)
	}
}
