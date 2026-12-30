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
	c, ps := Parse(add(strings.Replace(publicationsYAML, "        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]\n", "", 1)))
	if c != nil {
		pubs = append(pubs, c.Workflows["web"].Publications...)
	}
	l, lps := ParseProjectRepos(add(releasedLayer), ReposAnchor{Project: "acme", GCPProject: "acme-gcp"})
	if l != nil {
		pubs = append(pubs, l.Templates["web"].Publications...)
	}
	return pubs, [][]Problem{ps, lps}
}

func TestPublishAt(t *testing.T) {
	const secret = "\n        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY}]"
	const file = "\n        secrets: [{name: registry-deploy, env: REGISTRY_DEPLOY, file: true}]"
	for extra, onRequest := range map[string]bool{
		"":                                 false,
		"\n        publish_at: ready":      false,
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
