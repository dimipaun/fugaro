package cli

//fugaro:labels local

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type fakeMachine struct {
	desktop bool
	mem     int64
	running int
	err     error
}

func (f fakeMachine) Desktop(context.Context) (bool, error) { return f.desktop, f.err }
func (f fakeMachine) Free(context.Context) (int64, int, error) {
	return f.mem, f.running, f.err
}

const placeRepo = "github/acme/app"

// placeCase is a launch that places locally, changed by edit.
func placeCase(t *testing.T, edit func(*placeRequest, *fakeMachine), local bool, reason string) {
	t.Helper()
	r := placeRequest{
		Repo: placeRepo, MaxJobs: 2,
		Policy:   &projectpolicy.Policy{LocalRuns: &projectpolicy.LocalRuns{Mode: projectpolicy.LocalRunsNoSecrets}},
		Workflow: config.Workflow{Resources: config.Resources{CPU: 4, Memory: "8Gi"}},
		Getenv:   func(string) string { return "" },
	}
	m := fakeMachine{desktop: true, mem: 8 << 30, running: 1}
	edit(&r, &m)
	var out bytes.Buffer
	got := placeLaunch(context.Background(), &out, r, m)
	if got != local {
		t.Fatalf("local = %v, want %v: %s", got, local, out.String())
	}
	lines := strings.Count(out.String(), "\n")
	if want := 1; (reason == "" && lines != 0) || (reason != "" && (lines != want || !strings.Contains(out.String(), reason))) {
		t.Errorf("info = %q, want one line naming %q", out.String(), reason)
	}
}

func TestPlaceLocalUnderCap(t *testing.T) {
	placeCase(t, func(*placeRequest, *fakeMachine) {}, true, "")
}

func TestPlaceCloudAtCap(t *testing.T) {
	placeCase(t, func(_ *placeRequest, m *fakeMachine) { m.running = 2 }, false, "max_jobs")
}

func TestPlaceCloudShortOfMemory(t *testing.T) {
	placeCase(t, func(_ *placeRequest, m *fakeMachine) { m.mem-- }, false, "memory")
}

func TestPlaceCloudDockerWorkflow(t *testing.T) {
	placeCase(t, func(r *placeRequest, _ *fakeMachine) { r.Docker = true }, false, "Docker")
}

func TestPlaceCloudOnPlatform(t *testing.T) {
	placeCase(t, func(r *placeRequest, _ *fakeMachine) {
		r.Getenv = func(k string) string {
			if k == backend.LocalExecutionEnv {
				return "projects/p/locations/r/machines/m/containers/c"
			}
			return ""
		}
	}, false, "job")
}

// TestPlaceCloudWhenOff: a machine that never opted in is told nothing.
func TestPlaceCloudWhenOff(t *testing.T) {
	placeCase(t, func(r *placeRequest, _ *fakeMachine) { r.MaxJobs = 0 }, false, "")
}

func TestPlaceCloudProjectOff(t *testing.T) {
	placeCase(t, func(r *placeRequest, _ *fakeMachine) { r.Policy = nil }, false, "local_runs.mode is off")
	placeCase(t, func(r *placeRequest, _ *fakeMachine) {
		r.Policy.LocalRuns.Repos = projectpolicy.LocalRunsRepos{placeRepo: projectpolicy.LocalRunsOff}
	}, false, "local_runs.mode is off")
}

func TestPlaceCloudSecretsUnlessAll(t *testing.T) {
	secrets := func(r *placeRequest, _ *fakeMachine) { r.Workflow.Secrets = []config.Secret{{}} }
	placeCase(t, secrets, false, "secrets")
	placeCase(t, func(r *placeRequest, _ *fakeMachine) {
		r.Workflow.Publications = []config.Publication{{Secrets: []config.Secret{{}}}}
	}, false, "secrets")
	placeCase(t, func(r *placeRequest, m *fakeMachine) {
		secrets(r, m)
		r.Policy.LocalRuns.Mode = projectpolicy.LocalRunsAll
	}, true, "")
}

func TestPlaceCloudWorkspace(t *testing.T) {
	placeCase(t, func(r *placeRequest, _ *fakeMachine) { r.Workspace = true }, false, "workspace")
}

func TestPlaceCloudReviewAndDaemon(t *testing.T) {
	placeCase(t, func(r *placeRequest, _ *fakeMachine) { r.Review = true }, false, "review")
	placeCase(t, func(r *placeRequest, _ *fakeMachine) { r.Orchestrator = true }, false, "orchestrator")
}

func TestPlaceCloudNativeLinux(t *testing.T) {
	placeCase(t, func(_ *placeRequest, m *fakeMachine) { m.desktop = false }, false, "Docker Desktop")
	placeCase(t, func(_ *placeRequest, m *fakeMachine) { m.err = errors.New("no daemon") }, false, "no daemon")
}
