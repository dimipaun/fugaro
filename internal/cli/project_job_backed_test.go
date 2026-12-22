package cli

//fugaro:labels project

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const backedRefusal = "the published policy maps it to"

// TestLaunchRefusesAJobThePublishedNodeDoesNotMap: a local catalog marking
// another default resolves an entry the node does not map, and the service
// would refuse that ticket; the launch refuses first, before any claim.
//
// Mutation (run, restore): drop the JobEntryFor comparison from
// launchProjectJobFor and the launch goes on to the service's refusal.
func TestLaunchRefusesAJobThePublishedNodeDoesNotMap(t *testing.T) {
	f := newUnmappedProjectJobFixture(t, `"github/acme/app"`)
	f.appendConfig(t, unmappedMarkedDefaultCatalogYAML)
	projectJobCheckout(t)

	err := unmappedLaunch(t, "20261222-090000-aaaa")
	if err == nil || !strings.Contains(err.Error(), backedRefusal) || !strings.Contains(err.Error(), "fugaro update") {
		t.Fatalf("want a refusal naming the published mapping and `fugaro update`, got %v", err)
	}
	if n := len(f.run.RunRequests()); n != 0 {
		t.Fatalf("a refused launch started %d executions", n)
	}
}

// TestLaunchAllowsAPublishedWorkflowKey: the node's own key is the entry the
// service admits, so the launch is not refused.
func TestLaunchAllowsAPublishedWorkflowKey(t *testing.T) {
	f := newMappedProjectJobFixture(t)
	projectJobCheckout(t)

	if _, _, err := execute(t, "run", "--repo", "acme/app", "--run-id", "20261222-090001-aaaa", "Add a feature"); err != nil {
		t.Fatalf("launch: %v", err)
	}
	if n := len(f.run.RunRequests()); n != 1 {
		t.Fatalf("the launch made %d executions, want one", n)
	}
}

// TestLaunchAllowsTheDefaultAfterAKeyIsDropped: with no key the service falls
// through to the default entry, which is what the launch resolves.
func TestLaunchAllowsTheDefaultAfterAKeyIsDropped(t *testing.T) {
	f := newUnmappedProjectJobFixture(t, `"github/acme/app"`)
	f.appendConfig(t, unmappedDefaultBaseCatalogYAML)
	projectJobCheckout(t)

	if err := unmappedLaunch(t, "20261222-090002-aaaa"); err != nil {
		t.Fatalf("launch: %v", err)
	}
}

// TestLaunchWithAnUnreadableNodeCarriesOn: a nil policy maps nothing, so the
// comparison refuses nothing and the service decides.
func TestLaunchWithAnUnreadableNodeCarriesOn(t *testing.T) {
	if got := (*projectpolicy.Policy)(nil).JobEntryFor("github", "acme/app", "web"); got != "" {
		t.Fatalf("a nil policy maps %q", got)
	}
}
