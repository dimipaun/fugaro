package cli

//fugaro:labels update

import (
	"strings"
	"testing"
)

// TestUpdateNotesNoUnservedRepoForAnExistingProviderProfile is #5528's case: a
// standard Bitbucket profile mounting the Bitbucket token and listing two repositories no longer
// narrows the project's enrolment, so a third repository the project admits
// gets no "runs on no shared job shape" line (D4190, F2).
func TestUpdateNotesNoUnservedRepoForAnExistingProviderProfile(t *testing.T) {
	const third = "acme/third"
	r := newEnrolledRootsRig(t, enrolledRootsOpts{
		repos: []string{enrolledRootsSandbox, enrolledRootsSibling, third}, proxy: true,
		profiles: map[string]any{"standard": map[string]any{
			"provider": "bitbucket", "cpu": 2, "memory": "8Gi", "timeout_class": "6h",
			"secrets": []string{"bitbucket-token"},
		}},
		written: map[string]any{"standard": []string{canonicalOf(t, enrolledRootsSandbox), canonicalOf(t, enrolledRootsSibling)}},
	})
	out, err := r.update(t)
	if err != nil {
		t.Fatalf("the update failed: %v\n%s", err, out)
	}
	if strings.Contains(out, third+" runs on no shared job shape") {
		t.Errorf("the update notes %s unserved though the project admits it:\n%s", third, out)
	}
}
