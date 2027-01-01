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

const upstreamRun = "20261117-040000-aaaa"

func taskInput(in orchestrator.PublicationInput) task.PublicationInput {
	return task.PublicationInput{Name: in.Name, Version: in.Version, Run: in.Run, Repo: in.Repo, PR: in.PR}
}

// publicationState is contextState with "b" taking a's "api".
func publicationState(phase orchestrator.Phase) (orchestrator.State, orchestrator.Action) {
	s, a := contextState(phase, "acme/lib@item:a")
	b := &s.WorkItems[1]
	b.PublicationsFrom = []string{"a:api"}
	b.Approved.SpecDigest = orchestrator.SpecDigest(*b)
	a.Digest = b.Approved.SpecDigest
	return s, a
}

func upstreamRecordWith(pubs ...runstore.Publication) orchestrator.UpstreamRead {
	return func(context.Context, string, []string) (*runstore.Record, error) {
		return &runstore.Record{RunID: upstreamRun, PushedHead: strings.Repeat("a", 40), PR: &runstore.PRRef{Number: 7}, Publications: pubs}, nil
	}
}

func TestLauncherPublicationsFrom(t *testing.T) {
	want := []task.PublicationInput{{Name: "api", Version: "1.2.0", Run: upstreamRun, Repo: "acme/lib", PR: 7}}
	for name, phase := range map[string]orchestrator.Phase{"at review": orchestrator.PhaseReview, "merged": orchestrator.PhaseDone} {
		t.Run(name, func(t *testing.T) {
			f := newLauncherFixture(t)
			repoConfigWithPublications(t)
			const runID = "20261117-050000-abcd"
			s, a := publicationState(phase)
			d := orchestrator.Starter{
				Launcher: f.launcher(t),
				Commit:   func(context.Context, orchestrator.State) error { return nil },
				Mint:     func(time.Time) (string, error) { return runID, nil },
				Upstream: upstreamRecordWith(runstore.Publication{Name: "api", Version: "1.2.0", Status: runstore.PublicationReused}),
			}
			next, err := d.Start(context.Background(), s, a, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if got := readSpec(t, f.cloudFixture, runID).PublicationInputs; !slices.Equal(got, want) {
				t.Fatalf("the task carries %+v, want %+v", got, want)
			}
			if got := next.Intents[0].PublicationInputs; len(got) != 1 || taskInput(got[0]) != want[0] {
				t.Fatalf("the intent pinned %+v", got)
			}
		})
	}
}

// Anything that cannot be resolved commits and starts nothing.
func TestLauncherPublicationsFromRefusals(t *testing.T) {
	published := runstore.Publication{Name: "api", Version: "1.2.0", Status: runstore.PublicationPublished}
	failed, bad := published, published
	failed.Status, bad.Version = runstore.PublicationFailed, "not a version"
	for name, tc := range map[string]struct {
		phase orchestrator.Phase
		read  orchestrator.UpstreamRead
	}{
		"upstream running": {orchestrator.PhaseRunning, upstreamRecordWith(published)},
		"no ready run":     {orchestrator.PhaseDone, func(context.Context, string, []string) (*runstore.Record, error) { return nil, nil }},
		"no such name":     {orchestrator.PhaseDone, upstreamRecordWith()},
		"failed":           {orchestrator.PhaseDone, upstreamRecordWith(failed)},
		"named twice":      {orchestrator.PhaseDone, upstreamRecordWith(published, published)},
		"a bad version":    {orchestrator.PhaseDone, upstreamRecordWith(bad)},
	} {
		s, a := publicationState(tc.phase)
		d := orchestrator.Starter{
			Launcher: &fakeResidentLauncher{},
			Commit:   func(context.Context, orchestrator.State) error { t.Fatal(name + ": committed"); return nil },
			Mint:     func(time.Time) (string, error) { return "20261117-050000-abcd", nil },
			Upstream: tc.read,
		}
		if _, err := d.Start(context.Background(), s, a, time.Now()); err == nil || !strings.Contains(err.Error(), "could not be pinned") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A re-issue of an attempt that pinned nothing would run without its inputs.
func TestLauncherPublicationsFromReissueWithoutPins(t *testing.T) {
	pinned := "acme/lib@" + strings.Repeat("a", 40)
	for name, it := range map[string]orchestrator.Intent{
		"no context": {PublicationInputs: []orchestrator.PublicationInput{{Name: "api", Version: "1.2.0", Run: upstreamRun}}},
		"no inputs":  {Context: []string{pinned}},
	} {
		s, a := publicationState(orchestrator.PhaseReview)
		it.ID, it.RunID, it.SpecDigest, it.ApprovalAt = a.IntentID, "20261117-050000-abcd", a.Digest, a.ApprovalAt
		s.Intents = []orchestrator.Intent{it}
		a.Kind, a.RunID = orchestrator.ActionReissue, it.RunID
		launched := &specLauncher{}
		d := orchestrator.Starter{Launcher: launched, Upstream: upstreamRecordWith()}
		if _, err := d.Start(context.Background(), s, a, time.Now()); err == nil || !strings.Contains(err.Error(), "pins nothing") || launched.spec.ItemID != "" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestResidentFenceRefusesForeignInputs(t *testing.T) {
	in := orchestrator.PublicationInput{Name: "api", Version: "1.2.0", Run: upstreamRun}
	spec := residentFieldSpec()
	spec.PublicationInputs = []orchestrator.PublicationInput{in}
	ts := residentStoredTask(spec, "dana@example.com", "20261117-050000-abcd")
	ts.PublicationInputs = []task.PublicationInput{taskInput(in)}
	if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err != nil {
		t.Fatal(err)
	}
	other := taskInput(in)
	other.Version = "9.9.9"
	for name, inputs := range map[string][]task.PublicationInput{"another version": {other}, "none": nil} {
		ts.PublicationInputs = inputs
		if err := residentRunIsTheItems(spec, "acme-app", ts, "", nil); err == nil || !strings.Contains(err.Error(), "publication inputs") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestLauncherRefusesUndeclaredPublish(t *testing.T) {
	f := newLauncherFixture(t)
	repoConfigWithPublications(t)
	const runID = "20261117-050000-abcd"
	s, a := contextState(orchestrator.PhaseDone, "acme/lib")
	d := orchestrator.Starter{
		Launcher: f.launcher(t),
		Commit:   func(context.Context, orchestrator.State) error { return nil },
		Mint:     func(time.Time) (string, error) { return runID, nil },
		Upstream: upstreamRecordWith(),
	}
	s.WorkItems[1].Publish = []string{"nope"}
	s.WorkItems[1].Approved.SpecDigest = orchestrator.SpecDigest(s.WorkItems[1])
	a.Digest = s.WorkItems[1].Approved.SpecDigest
	if _, err := d.Start(context.Background(), s, a, time.Now()); err == nil || !strings.Contains(err.Error(), "declares no publication nope") {
		t.Fatal(err)
	}
}
