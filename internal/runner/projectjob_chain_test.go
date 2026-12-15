package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestAPerAccountJobNameIsRefusedUnderAPolicyThatDefinesItsProfile: the old
// (profile, provider, account) name of a profile the policy does define is a
// retired job, and no placement adopts an identity from it (J5d-b13).
func TestAPerAccountJobNameIsRefusedUnderAPolicyThatDefinesItsProfile(t *testing.T) {
	slug := identitySlug(t, "github", "acme/app")
	p := policyOf(map[string]config.JobProfile{"standard": profileOf("github", "acme-personal")})
	job := testutil.ProjectJobNamed("standard", "github", "acme-personal")
	r := identityRun(t, job, slug, nil, p, true)
	if _, _, _, err := r.jobIdentity(context.Background()); err == nil || !strings.Contains(err.Error(), job) {
		t.Fatalf("jobIdentity(%s) = %v, want a refusal naming the job", job, err)
	}
	if _, project := r.projectJob(); project {
		t.Fatal("a per-account name was adopted as a project job")
	}
}
