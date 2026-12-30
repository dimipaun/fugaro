package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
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
				SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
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

// Two people's daemons share one backlog, so one of them syncs the issues.
func TestOnlyOneDaemonSyncsTheIssues(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	turns := map[string]int{}
	daemon := func(holder string) oneSync {
		l, err := orchestrator.NewLease(d.db, orchestratorTestProject, holder, "", d.db.ServerNow)
		if err != nil {
			t.Fatal(err)
		}
		return oneSync{lease: l, next: countSync{turns, holder}}
	}
	a, b := daemon("20261109-101500-aaaa"), daemon("20261109-101500-bbbb")
	turn := func(s oneSync) {
		t.Helper()
		if _, err := s.Sync(t.Context(), orchestrator.State{}, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	turn(a)
	turn(b)
	turn(a)
	if _, err := a.lease.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	turn(b)
	if turns["20261109-101500-aaaa"] != 2 || turns["20261109-101500-bbbb"] != 1 {
		t.Errorf("the turns are %v", turns)
	}
}

type countSync struct {
	turns map[string]int
	who   string
}

func (c countSync) Sync(context.Context, orchestrator.State, []orchestrator.State, time.Time) (orchestrator.Patch, error) {
	c.turns[c.who]++
	return orchestrator.Patch{}, nil
}

// A teammate's run in flight is their daemon's to adopt.
func TestARunIsAdoptedByItsOwnPersonsDaemon(t *testing.T) {
	f, d, cs := crashDaemon(t, true, true)
	for _, tc := range []struct {
		mine []string
		want bool
	}{{d.approvers(t.Context()), true}, {[]string{"teammate@example.com"}, false}} {
		l := &orchestratorRunLister{lc: d.env.lc, env: d.env, mine: tc.mine, now: func() time.Time { return f.now }}
		if _, got := l.runInFlight(t.Context(), "acme/app", appSlug, cs.runID); got != tc.want {
			t.Errorf("a daemon of %v lists the run: %v, want %v", tc.mine, got, tc.want)
		}
	}
}

// The runs of the project's old queue wait for its move, in a plan's node as in
// the state node. The shared backlog does not move, so it holds nothing back.
func TestAdoptionWaitsForTheOldQueuesPlans(t *testing.T) {
	f := newDaemonFixture(t)
	d, _ := f.daemon(t, "")
	var warned strings.Builder
	d.warn = &warned
	put := func(path string, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := orchestrator.EncodeState(orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, AgentID: orchestratorTestProject,
			Role: orchestrator.RoleOrchestrator, WorkItems: []orchestrator.WorkItem{approvedItem("wi-1", orchestratorTestNow)}})
		if err != nil {
			t.Fatal(err)
		}
		f.db.Set(path, json.RawMessage(raw))
	}
	const line = "old queue is not moved yet: run fugaro update"
	put(orchestrator.PathBacklog(orchestratorTestProject))
	d.adopt(t.Context())
	if strings.Contains(warned.String(), line) {
		t.Errorf("the backlog held adoption back: %s", warned.String())
	}
	put(orchestrator.PathPlan(orchestratorTestProject, "demo"))
	d.adopt(t.Context())
	if !strings.Contains(warned.String(), line) {
		t.Errorf("adoption did not wait for the old plan's move: %q", warned.String())
	}
}
