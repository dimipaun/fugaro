package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// hangingDB answers the paths it holds and hangs on every other one.
type hangingDB struct {
	nodes map[string]any
	keys  map[string][]string
}

func (d hangingDB) Get(ctx context.Context, path string, into any) (bool, error) {
	v, ok := d.nodes[path]
	if !ok {
		<-ctx.Done()
		return false, ctx.Err()
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, into)
}

func (d hangingDB) Keys(ctx context.Context, path string) ([]string, error) {
	if keys, ok := d.keys[path]; ok {
		return slices.Clone(keys), nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (d hangingDB) ServerNow() (time.Time, bool) { return time.Time{}, false }

func TestReadRunStateHasOneLimit(t *testing.T) {
	const project, person, run = "aurora", "aurora~dana", "20261109-101500-abcd"
	now := time.Date(2026, 11, 9, 10, 15, 0, 0, time.UTC)
	path := func(p string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	node := func(owner string) orchestrator.State {
		w, it := o6OpenItem("wi-1", run, now.Add(-time.Hour), now)
		s := tickState(t, now, []orchestrator.WorkItem{w}, []orchestrator.Intent{it})
		s.AgentID = owner
		return s
	}
	plan := path(orchestrator.PathPlan(person, "demo"))
	for name, tc := range map[string]struct {
		db    hangingDB
		found bool
	}{
		"everything hangs": {},
		// The list of the orchestrators hangs, and the project's own node answers.
		"the list hangs": {hangingDB{nodes: map[string]any{path(orchestrator.PathState(project)): node(project)}}, true},
		// Only the plan that names the run and the lists that lead to it answer.
		"the rest hangs": {hangingDB{
			nodes: map[string]any{plan: node(person)},
			keys:  map[string][]string{orchestrator.SubtreeRoot: {project, person}, path(orchestrator.PathPlans(person)): {"demo"}},
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				began := time.Now()
				s, err := orchestrator.ReadRunState(t.Context(), tc.db, project, orchestrator.RoleOrchestrator, run)
				// A person's resume looks up twice, and the ticket's client gives up at 30 s.
				if took := time.Since(began); took > 10*time.Second {
					t.Errorf("the lookup took %s", took)
				}
				if _, _, ok := orchestrator.OpenAttempt(s, run); ok != tc.found {
					t.Errorf("found is %v, want %v (%v)", ok, tc.found, err)
				}
				if !tc.found && !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("the error is %v, want the limit's", err)
				}
			})
		})
	}
}
