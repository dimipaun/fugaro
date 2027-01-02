package cli

//fugaro:labels orchestrator

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// The service looks an intent up in every node: the state node and the imported
// plans of every person's orchestrator, and the project's backlog.
func TestServiceSeesPlanNodeIntents(t *testing.T) {
	path := func(id string, of func(string) (string, error)) string {
		p, err := of(id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	plan := func(id string) (string, error) { return orchestrator.PathPlan(id, "demo") }
	for name, at := range map[string]struct {
		owner, path string
	}{
		"state":           {orchestratorTestProject, path(orchestratorTestProject, orchestrator.PathState)},
		"backlog":         {orchestratorTestProject, path(orchestratorTestProject, orchestrator.PathBacklog)},
		"plan":            {orchestratorTestProject, path(orchestratorTestProject, plan)},
		"a person's":      {orchestratorTestID, path(orchestratorTestID, orchestrator.PathState)},
		"a person's plan": {orchestratorTestID, path(orchestratorTestID, plan)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOrchestratorFixture(t)
			var s orchestrator.State
			if err := json.Unmarshal([]byte(residentNodeDoc(t, orchestratorTestNow)), &s); err != nil {
				t.Fatal(err)
			}
			s.AgentID = at.owner
			f.db.Set(at.path, s)
			_, db, err := openBudget(t.Context(), cloudOptions{})
			if err != nil {
				t.Fatal(err)
			}
			r := identityOrchestratorRecord{db: db, id: orchestratorTestProject}
			got, err := r.State(t.Context(), residentLaunchRun)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := orchestrator.ReissuableAttempt(got, "p5-1d:1", residentLaunchRun); err != nil {
				t.Errorf("the intent was not found: %v", err)
			}
			// A node that cannot be read hides no intent found elsewhere, and is an
			// error where none is.
			f.db.Set(path("aurora~broken", plan), json.RawMessage(`{"schema_version":999}`))
			if _, err := r.State(t.Context(), residentLaunchRun); err != nil {
				t.Errorf("a broken plan hid the intent: %v", err)
			}
			if _, err := r.State(t.Context(), "20261109-101500-ffff"); err == nil {
				t.Error("a plan that could not be read answered as one with no such run")
			}
		})
	}
}

func TestServiceSeesPlanNodeIntentsRefusalIsSaid(t *testing.T) {
	want, _ := identitywire.IntentReason(identitywire.IntentTask)
	_, kind, got := readRouteAnswer(http.StatusBadRequest, jsonBody(credsvc.WireError{Error: identitywire.LaunchNoScope, Reason: identitywire.IntentTask}))
	if kind != lrRefused || routeRefusalErr(got).Error() != identitywire.LaunchRefusalMessage(want) {
		t.Errorf("%d: %v", kind, routeRefusalErr(got))
	}
	// A newer service's word still reads as the type beside it.
	if _, kind, got = readRouteAnswer(http.StatusBadRequest, jsonBody(credsvc.WireError{Error: identitywire.LaunchNoScope, Reason: "intent-new"})); kind != lrRefused || got != identitywire.LaunchNoScope {
		t.Errorf("%d: %q", kind, got)
	}
}
