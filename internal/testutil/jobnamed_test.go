package testutil_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// cloudRunJobNameRE is Cloud Run's job-name shape (lowercase letters, digits
// and dashes, at most 49 characters, starting with a letter), which a fixture
// name must satisfy so any check the code still makes of one accepts it.
var cloudRunJobNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,48}$`)

// TestJobNamed pins the fixture job name: stable, distinct per (slug,
// workflow), a Cloud Run name, and opaque — it carries neither the slug nor
// the workflow.
func TestJobNamed(t *testing.T) {
	pairs := []struct{ slug, workflow string }{
		{"acme/widget-0123456789abcdef", "web"},
		{"acme/widget-0123456789abcdef", "app"},
		{"acme/other", "web"},
		{"github/acme/widget", "base"},
		{"bitbucket/acme/widget", "base"},
	}
	seen := map[string]string{}
	for _, p := range pairs {
		name := testutil.JobNamed(p.slug, p.workflow)
		if got := testutil.JobNamed(p.slug, p.workflow); got != name {
			t.Errorf("JobNamed(%q, %q) is not stable: %q then %q", p.slug, p.workflow, name, got)
		}
		if !cloudRunJobNameRE.MatchString(name) {
			t.Errorf("JobNamed(%q, %q) = %q, which is not a Cloud Run job name", p.slug, p.workflow, name)
		}
		if strings.Contains(name, p.slug) || strings.Contains(name, p.workflow) {
			t.Errorf("JobNamed(%q, %q) = %q, which is not opaque: it carries the slug or the workflow", p.slug, p.workflow, name)
		}
		key := p.slug + "\x00" + p.workflow
		if other, ok := seen[name]; ok && other != key {
			t.Errorf("JobNamed(%q, %q) and the pair for %q are one name %q: two pairs are two jobs", p.slug, p.workflow, other, name)
		}
		seen[name] = key
	}
}
