package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// repoSummaryRig is a repository stage whose engine run is the test's own, over
// a local config already written with the given repositories.
func repoSummaryRig(t *testing.T, repos map[string]localcfg.Repo) (*repositoryStage, func(map[string]localcfg.Repo)) {
	t.Helper()
	lc := parseLocalConfig(t, `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
`)
	isolateProjects(t, t.TempDir())
	t.Chdir(t.TempDir())
	cmd := newSetupCmd()
	cmd.SetOut(&bytes.Buffer{})
	r := newInitRun(cmd, &initOptions{yes: true, cloud: cloudOptions{stderr: discard}})
	r.repoDoor, r.repLog = true, detailSink{&bytes.Buffer{}}
	path := filepath.Join(t.TempDir(), "config.yaml")
	write := func(repos map[string]localcfg.Repo) {
		t.Helper()
		next := *lc
		next.Repos = maps.Clone(repos)
		var old []byte
		if r.localWrites > 0 {
			old = readFile(t, path)
		}
		if err := r.writeLocalConfig(&next, path, old, true); err != nil {
			t.Fatal(err)
		}
	}
	write(repos)
	es := &engineStage{e: &initEngine{r: r}, name: initflow.Repository,
		run: func(context.Context) error { return nil }}
	es.did = func() string { return r.enrolmentNote }
	return &repositoryStage{engineStage: es, st: initflow.Status{State: initflow.Done}, ledger: &initflow.Ledger{}}, write
}

func applyRepoStage(t *testing.T, s *repositoryStage, run func()) initflow.Outcome {
	t.Helper()
	s.engineStage.run = func(context.Context) error { run(); return nil }
	out, err := s.Apply(t.Context(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReenrolmentIsNoChange(t *testing.T) {
	repos := map[string]localcfg.Repo{"acme/app": {Provider: "github"}}
	s, write := repoSummaryRig(t, repos)
	out := applyRepoStage(t, s, func() {
		s.e.r.enrolmentNote = "enrolled acme/app"
		write(repos)
	})
	if out.Changed || out.Summary != "" || out.Detail != "enrolled acme/app" {
		t.Errorf("outcome = %+v", out)
	}
}

func TestRetireWalkThatRetiresNothingIsNoChange(t *testing.T) {
	s, _ := repoSummaryRig(t, nil)
	const note = "retired the own roots of 0 of the project's 2 enrolled repositories"
	out := applyRepoStage(t, s, func() { s.e.r.enrolmentNote = note })
	if out.Changed || out.Summary != "" || out.Detail != note {
		t.Errorf("outcome = %+v", out)
	}
}

func TestRepositoryStageNamesWhatItDid(t *testing.T) {
	app := localcfg.Repo{Provider: "github"}
	moved := localcfg.Repo{Provider: "github", BaseBranch: "dev"}
	one := map[string]localcfg.Repo{"acme/app": app}
	two := map[string]localcfg.Repo{"acme/app": app, "acme/web": app}
	for _, tc := range []struct {
		want          string
		before, after map[string]localcfg.Repo
		retired       int
	}{
		{"added acme/web", one, two, 0},
		{"removed acme/web", two, one, 0},
		{"updated acme/app's settings", one, map[string]localcfg.Repo{"acme/app": moved}, 0},
		{"updated 2 repositories' settings", two, map[string]localcfg.Repo{"acme/app": moved, "acme/web": moved}, 0},
		{"2 repositories moved to shared jobs", two, two, 2},
		{"1 repository moved to shared jobs", one, one, 1},
	} {
		t.Run(tc.want, func(t *testing.T) {
			s, write := repoSummaryRig(t, tc.before)
			out := applyRepoStage(t, s, func() {
				write(tc.after)
				s.e.r.rootsRetired += tc.retired
			})
			if !out.Changed || out.Summary != tc.want {
				t.Errorf("outcome = %+v, want %q", out, tc.want)
			}
		})
	}
}

// The installation stage already wrote a new repository's entry.
func TestOnboardedRepositoryReadsAdded(t *testing.T) {
	s, _ := repoSummaryRig(t, map[string]localcfg.Repo{"acme/app": {Provider: "github"}})
	s.onboards = "acme/app"
	out := applyRepoStage(t, s, func() {})
	if !out.Changed || out.Summary != "added acme/app" {
		t.Errorf("outcome = %+v", out)
	}
}

func TestHeldRepositoryStillReported(t *testing.T) {
	s, _ := repoSummaryRig(t, nil)
	s.engineStage.run = func(context.Context) error {
		s.hold("acme/app", "its root would not plan")
		return &initflow.NeedsYouError{}
	}
	_, err := s.Apply(t.Context(), initflow.Env{Yes: true})
	var ny *initflow.NeedsYouError
	if !errors.As(err, &ny) || !slices.Contains(s.Holds(), "acme/app") {
		t.Errorf("err = %v, holds = %q", err, s.Holds())
	}
}
