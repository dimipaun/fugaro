package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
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

// A teammate's resumed run gets no personal token of the daemon's own person.
func TestAResumeOfATeammatesRunTakesNoPersonalToken(t *testing.T) {
	const operator = "someone@example.com"
	for requester, grants := range map[string]int{operator: 1, "teammate@example.com": 0} {
		t.Run(requester, func(t *testing.T) {
			f := newDaemonFixture(t)
			p := f.seedPausedRun(t, "20261109-101500-abcd", 9, time.Now().Add(-time.Hour))
			s := f.runStore(t, p.run)
			ts, err := s.ReadTask(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			ts.RequestedBy = requester
			if err := s.WriteTask(t.Context(), ts); err != nil {
				t.Fatal(err)
			}
			publishPolicy(t, f.launchBudgetFixture, personalLaunchPolicy(true))
			raw, err := creds.RouteRecord(personalRouteRecord(fakeWorkspaceAddress))
			if err != nil {
				t.Fatal(err)
			}
			f.db.Set(creds.RoutePath(appSlug), json.RawMessage(raw))
			(&personGcloudStub{configOut: personalAccountJSON, tokenOut: fakeLauncherToken}).use(t)
			asked, prev := 0, personGrant
			personGrant = func(_ context.Context, _ string, req creds.PersonGrantRequest) (creds.PersonGrant, error) {
				asked++
				return personalGrantHeld(req)
			}
			t.Cleanup(func() { personGrant = prev })

			d, _ := f.daemon(t, "")
			d.lc.User, d.env.lc.User = operator, operator
			l := &orchestratorPauseLauncher{env: d.env, warn: d.warn, now: time.Now}
			if _, err := l.Resume(t.Context(), orchestrator.ResumeRequest{Slug: appSlug, Run: p.run, Node: runstore.PauseNode{Launcher: "100000000000000000002"}}); err != nil {
				t.Fatal(err)
			}
			sent := f.route.launches()
			if last := sent[len(sent)-1]; last.Resumes != p.run || (last.PersonSlip != "") != (grants == 1) {
				t.Errorf("the resume was sent as %+v, want a personal slip: %v", last, grants == 1)
			}
			if asked != grants {
				t.Errorf("asked for %d personal token(s), want %d", asked, grants)
			}
		})
	}
}
