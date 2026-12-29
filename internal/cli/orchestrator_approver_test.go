package cli

//fugaro:labels orchestrator

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

// The fence knows a person by both names an approval may carry (#7364): the
// config's or git's from a hand launch, and the Google login's from a patch.
func TestDaemonApproversAreItsOwnPersonsNames(t *testing.T) {
	old := authenticatedUser
	t.Cleanup(func() { authenticatedUser = old })
	login, err := "", errors.New("offline")
	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { return login, err }

	d := &orchestratorDaemon{lc: &localcfg.Config{User: "git@example.com"}}
	if got := d.approvers(t.Context()); !slices.Equal(got, []string{"git@example.com"}) {
		t.Fatalf("with the login unreadable: %q", got)
	}
	login, err = "login@example.com", nil
	want := []string{"git@example.com", "login@example.com"}
	if got := d.approvers(t.Context()); !slices.Equal(got, want) {
		t.Fatalf("the login was not asked again: %q", got)
	}
	login, err = "", errors.New("offline")
	if got := d.approvers(t.Context()); !slices.Equal(got, want) {
		t.Fatalf("a read that failed later dropped the login: %q", got)
	}
}

// One queued item, approved by "owner": owner's daemon starts it, a teammate's
// leaves it on the node as it stands.
func TestDaemonLeavesATeammatesItemQueued(t *testing.T) {
	for login, want := range map[string]int{"owner": 1, "teammate@example.com": 0} {
		t.Run(login, func(t *testing.T) {
			f := newDaemonFixture(t)
			f.putState(t, orchestrator.State{
				SchemaVersion: orchestrator.SchemaVersion, AgentID: "aurora", Role: orchestrator.RoleOrchestrator,
				Goal: "keep the work moving", WorkItems: []orchestrator.WorkItem{approvedItem("wi-1", f.serverNow(t))},
			})
			d, out := f.running(t, "")
			d.login = login
			d.refreshCaps(t.Context())
			if _, err := d.tick.Step(t.Context()); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			w, _ := f.state(t).Item("wi-1")
			if n := len(f.run.Executions()); n != want || w.Approved == nil {
				t.Errorf("started %d run(s), want %d; the item is %+v", n, want, w)
			}
		})
	}
}
