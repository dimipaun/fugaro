package config

import (
	"slices"
	"strings"
	"testing"
)

// publishAtProblems parses one publications entry, with extra keys, in a workflow and in a template.
func publishAtProblems(t *testing.T, extra string) (pubs []Publication, problems [][]Problem) {
	t.Helper()
	add := func(doc string) []byte {
		return []byte(strings.Replace(doc, "version: [echo 1.0.0]", "version: [echo 1.0.0]"+extra, 1))
	}
	repo := add(strings.Replace(publicationsYAML, "        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]\n", "", 1))
	c, ps := Parse(repo)
	if c != nil {
		pubs = append(pubs, c.Workflows["web"].Publications...)
	}
	layer := add(releasedLayer)
	l, lps := ParseProjectRepos(layer, ReposAnchor{Project: "acme", GCPProject: "acme-gcp"})
	if l != nil {
		pubs = append(pubs, l.Templates["web"].Publications...)
	}
	for _, d := range []struct {
		schema string
		doc    []byte
		ps     []Problem
	}{{"fugaro.schema.json", repo, ps}, {"project-repos.schema.json", layer, lps}} {
		if got := abSchemaAccepts(t, compileABSchema(t, d.schema), string(d.doc)); got != (len(d.ps) == 0) {
			t.Errorf("%q: %s accepted = %v, the Go check's problems are %v", extra, d.schema, got, d.ps)
		}
	}
	return pubs, [][]Problem{ps, lps}
}

func TestPublishAt(t *testing.T) {
	const secret = "\n        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]"
	const file = "\n        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY, file: true}]"
	for extra, onRequest := range map[string]bool{
		"":                                 false,
		"\n        publish_at: ready":      false,
		"\n        publish_at: ''":         false,
		"\n        publish_at:":            false,
		"\n        publish_at: on_request": true,
		"\n        publish_at: on_request" + secret: true,
		"\n        publish_at: ready" + file:        false,
	} {
		pubs, problems := publishAtProblems(t, extra)
		if len(problems[0])+len(problems[1]) != 0 || len(pubs) != 2 {
			t.Errorf("%q: %d publications, problems %v", extra, len(pubs), problems)
			continue
		}
		for _, p := range pubs {
			if p.OnRequest() != onRequest {
				t.Errorf("%q: OnRequest = %v", extra, p.OnRequest())
			}
		}
	}
}

func TestPublishAtRefused(t *testing.T) {
	wantPublishAtProblem(t, "\n        publish_at: verified", "on_request", "ready")
}

func TestPublishAtFileSecretRefused(t *testing.T) {
	wantPublishAtProblem(t, "\n        publish_at: on_request\n        secrets: [{name: a-deploy, env: A_DEPLOY}, {name: b-deploy, env: B_DEPLOY, file: true}]", "on_request", "secrets[1].file")
}

// A publications list merges whole: the repository's own replaces the
// template's, publish_at with it.
func TestPublishAtMerge(t *testing.T) {
	l := mustLayer(t, layerHead+"templates:\n  p:\n    commands: {build: make, test: make test}\n    publications:\n      - {names: [api], build: [b], version: [v], publish_at: on_request}\n")
	for own, onRequest := range map[string]bool{
		"": true,
		"    publications:\n      - {names: [api], build: [b], version: [v]}\n":                    false,
		"    publications:\n      - {names: [api], build: [b], version: [v], publish_at: ready}\n": false,
	} {
		c, _, ps := Resolve([]byte(minimalRepo+"git: {provider: github}\nworkflows:\n  web:\n    template: p\n"+own), l)
		if len(ps) != 0 {
			t.Fatalf("%q: %v", own, ps)
		}
		if got := c.Workflows["web"].Publications; len(got) != 1 || got[0].OnRequest() != onRequest {
			t.Errorf("%q: publications = %+v, want OnRequest %v", own, got, onRequest)
		}
	}
}

func wantPublishAtProblem(t *testing.T, extra string, words ...string) {
	t.Helper()
	_, problems := publishAtProblems(t, extra)
	for _, ps := range problems {
		if len(ps) != 1 || !strings.HasSuffix(ps[0].Path, "web.publications[0].publish_at") ||
			slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(ps[0].Message, w) }) {
			t.Errorf("problems = %v, want one at publish_at naming %q", ps, words)
		}
	}
}
