package cli

//fugaro:labels orchestrator

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// contextState is item "a" of acme/lib in phase, and a queued, approved item
// "b" of acme/app that reads entry and publishes "api".
func contextState(phase orchestrator.Phase, entry string) (orchestrator.State, orchestrator.Action) {
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	a := orchestrator.WorkItem{ID: "a", Title: "the library", Repo: "acme/lib", Recipe: "standard", RigorTier: "medium", Brief: "Change it.", Phase: phase, RunID: "20261117-040000-aaaa"}
	b := orchestrator.WorkItem{ID: "b", Title: "the app", Repo: "acme/app", Recipe: "standard", RigorTier: "medium", Brief: "Use it.", Phase: orchestrator.PhaseQueued,
		Context: []string{entry}, Publish: []string{"api"}}
	b.Approved = &orchestrator.Approval{By: "owner", At: at, SpecDigest: orchestrator.SpecDigest(b), Attempts: orchestrator.ApprovalAttempts}
	s := orchestrator.State{SchemaVersion: orchestrator.SchemaVersion, Rev: 1, AgentID: orchestratorTestID, Role: orchestrator.RoleOrchestrator,
		Goal: "g", WorkItems: []orchestrator.WorkItem{a, b}}
	return s, orchestrator.Action{Kind: orchestrator.ActionLaunch, ItemID: "b", IntentID: orchestrator.IntentID("b", 1), Attempt: 1,
		Digest: orchestrator.SpecDigest(b), ApprovalAt: at}
}

func TestLauncherResolvesItemRef(t *testing.T) {
	head, branch := strings.Repeat("a", 40), strings.Repeat("b", 40)
	old := contextRefResolve
	contextRefResolve = func(context.Context, string, string, string, contextRead) (string, error) { return branch, nil }
	t.Cleanup(func() { contextRefResolve = old })
	for name, tc := range map[string]struct {
		phase       orchestrator.Phase
		entry, want string
	}{
		"an upstream at review": {orchestrator.PhaseReview, "Acme/Lib@item:a", "acme/lib@" + head},
		"a merged upstream":     {orchestrator.PhaseDone, "acme/lib@item:a", "acme/lib"},
		"a branch":              {orchestrator.PhaseDone, "acme/lib@main", "acme/lib@" + branch},
		"a bare entry":          {orchestrator.PhaseDone, "acme/lib", "acme/lib"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newLauncherFixture(t)
			repoConfigWithPublications(t)
			const runID = "20261117-050000-abcd"
			s, a := contextState(tc.phase, tc.entry)
			d := orchestrator.Starter{
				Launcher: f.launcher(t),
				Commit:   func(context.Context, orchestrator.State) error { return nil },
				Mint:     func(time.Time) (string, error) { return runID, nil },
				Upstream: func(context.Context, string, []string) (*runstore.Record, error) {
					return &runstore.Record{PushedHead: head}, nil
				},
			}
			next, err := d.Start(context.Background(), s, a, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			ts := readSpec(t, f.cloudFixture, runID)
			if !slices.Equal(ts.ContextRepos, []string{tc.want}) || !slices.Equal(ts.Publish, []string{"api"}) {
				t.Fatalf("the task carries %v and publishes %v, want [%s] and [api]", ts.ContextRepos, ts.Publish, tc.want)
			}
			if got := next.Intents[0].Context; !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("the intent pinned %v, want [%s]", got, tc.want)
			}
			if got := orchestratorStateItems(next, nil)[1]; len(got.Context) != 1 || len(got.Pins) != 1 || got.Pins[0].Context[0] != tc.want {
				t.Fatalf("state --json shows %+v", got)
			}
		})
	}
}

// An upstream that cannot be read, or has nothing to pin, commits nothing.
func TestLauncherResolvesItemRefRefusals(t *testing.T) {
	for name, phase := range map[string]orchestrator.Phase{"no ready run": orchestrator.PhaseReview, "upstream running": orchestrator.PhaseRunning} {
		s, a := contextState(phase, "acme/lib@item:a")
		d := orchestrator.Starter{
			Launcher: &fakeResidentLauncher{},
			Commit:   func(context.Context, orchestrator.State) error { t.Fatal(name + ": committed"); return nil },
			Mint:     func(time.Time) (string, error) { return "20261117-050000-abcd", nil },
			Upstream: func(context.Context, string, []string) (*runstore.Record, error) { return nil, nil },
		}
		if _, err := d.Start(context.Background(), s, a, time.Now()); err == nil || !strings.Contains(err.Error(), "could not be pinned") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A resident re-issue hands the launcher the pins the intent stores, whatever
// the upstream's head is now (a rebase moved it).
func TestResidentFenceAdmitsItemContext(t *testing.T) {
	pin := "acme/lib@" + strings.Repeat("a", 40)
	s, a := contextState(orchestrator.PhaseReview, "acme/lib@item:a")
	const runID = "20261117-050000-abcd"
	s.Intents = []orchestrator.Intent{{ID: a.IntentID, RunID: runID, SpecDigest: a.Digest, ApprovalAt: a.ApprovalAt, Context: []string{pin}}}
	a.Kind, a.RunID = orchestrator.ActionReissue, runID
	launched := &specLauncher{}
	d := orchestrator.Starter{Launcher: launched, Upstream: func(context.Context, string, []string) (*runstore.Record, error) {
		return &runstore.Record{PushedHead: strings.Repeat("c", 40)}, nil
	}}
	if _, err := d.Start(context.Background(), s, a, time.Now()); err != nil {
		t.Fatal(err)
	}
	ts := residentStoredTask(launched.spec, "dana@example.com", runID)
	ts.ContextRepos, ts.Publish = []string{pin}, []string{"api"}
	if err := residentRunIsTheItems(launched.spec, "acme-app", ts, "", nil); err != nil {
		t.Fatal(err)
	}
}

type specLauncher struct{ spec orchestrator.Spec }

func (l *specLauncher) Launch(_ context.Context, spec orchestrator.Spec, runID string) (string, error) {
	l.spec = spec
	return runID, nil
}

func TestResidentFenceRefusesForeignContext(t *testing.T) {
	pin := "acme/lib@" + strings.Repeat("a", 40)
	spec := residentFieldSpec()
	spec.Context = []string{pin}
	for name, repos := range map[string][]string{
		"another commit":     {"acme/lib@" + strings.Repeat("c", 40)},
		"another repository": {"acme/other"},
		"one more":           {pin, "acme/other"},
		"none":               nil,
	} {
		ts := residentStoredTask(spec, "dana@example.com", "20261117-050000-abcd")
		ts.ContextRepos = repos
		if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err == nil || !strings.Contains(err.Error(), "context repositories") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestResidentFenceRefusesForeignPublish(t *testing.T) {
	spec := residentFieldSpec()
	spec.Publish = []string{"lib"}
	for name, change := range map[string]func(*task.Spec){
		"another name": func(ts *task.Spec) { ts.Publish = []string{"app"} },
		"one more":     func(ts *task.Spec) { ts.Publish = []string{"lib", "app"} },
		"none":         func(ts *task.Spec) { ts.Publish = nil },
	} {
		ts := residentStoredTask(spec, "dana@example.com", "20261117-050000-abcd")
		change(ts)
		if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err == nil || !strings.Contains(err.Error(), "publish request") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An item that declares none admits none.
func TestResidentFenceRefusesContextTheItemDoesNotDeclare(t *testing.T) {
	spec := residentFieldSpec()
	ts := residentStoredTask(spec, "dana@example.com", "20261117-050000-abcd")
	ts.ContextRepos = []string{"acme/lib"}
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err == nil || !strings.Contains(err.Error(), "context repositories") {
		t.Fatal(err)
	}
}
