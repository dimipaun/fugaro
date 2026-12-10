package cli

//fugaro:labels update

// The converge deletes no current member's secret (D3432, D3434) end to end
// through the one command a user runs. `fugaro update` retires the project-wide
// copies the release behind left (IS6) -- a container the plan no longer
// produces is marked retired and, when no deployed job names it, deleted --
// and a member's own container is not one of them at any point: not in the
// retired set, not relabelled, not deleted, its value untouched, and named by
// no terraform call.
//
// The container below is the shape that makes the test sharp rather than
// decorative: it carries the workflow-secret marker (G2), which is what the
// retirement's own name grammar reads on the values it may retire, and it
// carries it under a member's prefix. A step that reached the marker instead
// of the name would take it.

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// TestUpdateKeepsMemberSecrets is D3434: a converge never deletes the secret of
// a current member. The member's container is seeded exactly as intake writes
// it (R1's prefix, the owner annotation and label, one enabled version), the
// same run that retires two project copies and deletes one of them runs over
// it, and every fact that would show a deletion is asked afterwards.
func TestUpdateKeepsMemberSecrets(t *testing.T) {
	r, _, goneID, _, _ := retiredCopiesRig(t)
	dropProjectCopies(t, true)

	const sub, value = "4242", "member-token-value"
	memberID, err := secretname.User(sub, "github-token")
	if err != nil {
		t.Fatal(err)
	}
	r.sm.SeedShape(memberID, map[string]string{
		gcp.LabelManaged:           gcp.ManagedValue,
		intake.LabelScope:          string(intake.ScopeUser),
		intake.LabelOwnerSub:       sub,
		intake.LabelWorkflowSecret: intake.WorkflowSecretMarker,
	}, map[string]string{
		intake.AnnotationOwnerSub:   sub,
		intake.AnnotationOwnerEmail: "person@example.invalid",
		intake.AnnotationCreatedBy:  "person@example.invalid",
	}, []byte(value))

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	// The retire step ran: without this the test would pass on a run that had
	// nothing to retire at all, and say nothing about the container below.
	if !strings.Contains(out, "retired workflow-secret copies: 2 marked, 1 deleted (1 left alive)") {
		t.Fatalf("the run did not retire the project's copies, so this test cannot tell what it did with the member's:\n%s", out)
	}
	if d := r.sm.Deleted(); len(d) == 0 || slices.Contains(d, memberID) {
		t.Errorf("deleted = %v, and %s is a current member's container: no converge deletes one, whatever its labels say (D3434)", d, memberID)
	}
	if patched := r.sm.LabelPatches(); slices.Contains(patched, memberID) {
		t.Errorf("the member's container was relabelled (%v): it is nobody's project copy to mark", patched)
	}
	if v := r.sm.Latest(memberID); string(v) != value {
		t.Errorf("the member's container reads %q; want the value it held", v)
	}
	// Its labels are exactly what intake wrote: a run that rewrote them -- the
	// retirement's own mark, or a discovery adopting it -- is visible here.
	want := map[string]string{
		gcp.LabelManaged:           gcp.ManagedValue,
		intake.LabelScope:          string(intake.ScopeUser),
		intake.LabelOwnerSub:       sub,
		intake.LabelWorkflowSecret: intake.WorkflowSecretMarker,
	}
	if got := r.sm.Labels(memberID); len(got) != len(want) {
		t.Errorf("the member's container carries %v; want the four labels intake wrote and nothing else", got)
	}
	// And no terraform call names it: the state removal and the plan are the
	// installation's own addresses, never a member's container.
	for _, call := range r.calls(t) {
		for _, arg := range call {
			if strings.Contains(arg, memberID) {
				t.Errorf("terraform was called with %q, which is a member's container: %v", arg, call)
			}
		}
	}
	// The project copy the same run retired IS deleted, which is what says the
	// step above was not simply inert.
	if d := r.sm.Deleted(); !slices.Contains(d, goneID) {
		t.Errorf("deleted = %v; want the retired project copy %s gone with it", d, goneID)
	}
}
