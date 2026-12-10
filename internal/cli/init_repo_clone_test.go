package cli

//fugaro:labels init

import (
	"io"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
)

// TestPlanRepoAcceptsCloneWorkflow: the checkout key retires (CF2c, D3440),
// so no workflow is a clone one and planRepo has no gate to refuse one at its
// top — before DiscoverRepo, Readiness, Plan and Apply, and so before any
// cloud call. The nil c, t and wd below prove nothing refuses first: planRepo
// panics on the way into infra.DiscoverRepo with a nil *infra.Clients, and
// that panic is the evidence. A repository with a second workflow is covered
// too: nothing names one by its checkout any more.
func TestPlanRepoAcceptsCloneWorkflow(t *testing.T) {
	for _, tc := range []struct {
		name      string
		workflows map[string]infra.WorkflowSpec
	}{
		{"one workflow", map[string]infra.WorkflowSpec{
			"app": {Name: "app"},
		}},
		{"two workflows", map[string]infra.WorkflowSpec{
			"app": {Name: "app"},
			"api": {Name: "api"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &initRun{o: &initOptions{}, w: io.Discard}
			spec := infra.RepoSpec{Name: "acme/app", Workflows: tc.workflows}
			defer func() {
				if recover() == nil {
					t.Fatal("want a panic reaching infra.DiscoverRepo with a nil *infra.Clients: something refused a workflow before the cloud call, which no gate may do")
				}
			}()
			_, _, _ = r.planRepo(t.Context(), nil, nil, nil, spec, nil, infra.RepoRootOptions{}, true)
		})
	}
}

// TestPlanRepoPlanOnlySkipsTheCloneRefusal: --plan-only still runs the rest of
// planRepo's checks (DiscoverRepo and onward — nil c/t/wd here means reaching
// them panics, which this test relies on to prove nothing refused first, not
// that the rest of planRepo also works with nil clients).
func TestPlanRepoPlanOnlySkipsTheCloneRefusal(t *testing.T) {
	r := &initRun{o: &initOptions{planOnly: true}, w: io.Discard}
	spec := infra.RepoSpec{Name: "acme/app", Workflows: map[string]infra.WorkflowSpec{
		"app": {Name: "app"},
	}}
	defer func() {
		if recover() == nil {
			t.Fatal("want a panic reaching infra.DiscoverRepo with a nil *infra.Clients: nothing may refuse before the cloud call")
		}
	}()
	_, _, _ = r.planRepo(t.Context(), nil, nil, nil, spec, nil, infra.RepoRootOptions{}, true)
}

// TestPlanRepoNoCloneWorkflowUnaffected: same panic-as-proof technique as
// TestPlanRepoPlanOnlySkipsTheCloneRefusal, this time with planOnly left
// false.
func TestPlanRepoNoCloneWorkflowUnaffected(t *testing.T) {
	r := &initRun{o: &initOptions{}, w: io.Discard}
	spec := infra.RepoSpec{Name: "acme/app", Workflows: map[string]infra.WorkflowSpec{
		"app": {Name: "app"},
	}}
	defer func() {
		if recover() == nil {
			t.Fatal("want a panic reaching infra.DiscoverRepo with a nil *infra.Clients: nothing may refuse before the cloud call")
		}
	}()
	_, _, _ = r.planRepo(t.Context(), nil, nil, nil, spec, nil, infra.RepoRootOptions{}, true)
}
