package config

import (
	"slices"
	"strings"
	"testing"
)

const releasedLayer = `version: 2
project: acme
gcp_project: acme-gcp
templates:
  web:
    commands: {test: [echo test]}
    publications:
      - names: [api]
        build: [echo build]
        version: [echo 1.0.0]
        released: [echo fetch, echo 1.0.0]
`

func TestPublicationReleased(t *testing.T) {
	yml := strings.Replace(publicationsYAML, "version: [echo 1.0.0]", "version: [echo 1.0.0]\n        released: [echo fetch, echo 1.0.0]", 1)
	c, ps := Parse([]byte(yml))
	if len(ps) != 0 {
		t.Fatalf("problems: %v", ps)
	}
	want := []string{"echo fetch", "echo 1.0.0"}
	if got := c.Workflows["web"].Publications[0].Released; !slices.Equal(got, want) {
		t.Fatalf("released = %q", got)
	}
	l, ps := ParseProjectRepos([]byte(releasedLayer), ReposAnchor{Project: "acme", GCPProject: "acme-gcp"})
	if len(ps) != 0 {
		t.Fatalf("layer problems: %v", ps)
	}
	if got := l.Templates["web"].Publications[0].Released; !slices.Equal(got, want) {
		t.Fatalf("layer released = %q", got)
	}
}

func TestPublicationReleasedRefused(t *testing.T) {
	for value, path := range map[string]string{"[]": ".released", `[echo 1, " "]`: ".released[1]"} {
		yml := strings.Replace(publicationsYAML, "version: [echo 1.0.0]", "version: [echo 1.0.0]\n        released: "+value, 1)
		_, ps := Parse([]byte(yml))
		if !slices.ContainsFunc(ps, func(p Problem) bool { return strings.HasSuffix(p.Path, "publications[0]"+path) }) {
			t.Errorf("released: %s: problems = %v", value, ps)
		}
		layer := strings.Replace(releasedLayer, "released: [echo fetch, echo 1.0.0]", "released: "+value, 1)
		_, ps = ParseProjectRepos([]byte(layer), ReposAnchor{Project: "acme", GCPProject: "acme-gcp"})
		if !slices.ContainsFunc(ps, func(p Problem) bool { return strings.HasSuffix(p.Path, "publications[0]"+path) }) {
			t.Errorf("layer released: %s: problems = %v", value, ps)
		}
	}
}
