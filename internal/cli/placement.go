package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// localMachine is what placement asks this machine's Docker.
type localMachine interface {
	backend.LocalCapacity
	// Desktop reports whether the daemon is Docker Desktop (D4538).
	Desktop(ctx context.Context) (bool, error)
}

// placeRequest is one launch as placement judges it.
type placeRequest struct {
	Repo     string // canonical: provider/owner/name
	Policy   *projectpolicy.Policy
	MaxJobs  int // local_runs.max_jobs
	Workflow config.Workflow
	Docker   bool // the job needs its own Docker (D4531)
	Review   bool
	// Orchestrator is a launch of the orchestrator daemon's (D4527).
	Orchestrator bool
	Getenv       func(string) string
}

// placeLaunch reports whether the launch runs on this machine, and says in one
// line why not where the machine opted in (D4524).
func placeLaunch(ctx context.Context, w io.Writer, r placeRequest, m localMachine) bool {
	if r.MaxJobs <= 0 {
		return false
	}
	why := whyCloud(ctx, r, m)
	if why != "" {
		fmt.Fprintf(w, "running in the cloud: %s\n", why)
	}
	return why == ""
}

// whyCloud is why the launch cannot run here, "" when it can. Docker is asked
// last, so a launch refused on its own terms never waits for the daemon.
func whyCloud(ctx context.Context, r placeRequest, m localMachine) string {
	switch mode := r.Policy.LocalRunsFor(r.Repo); {
	case r.Review:
		return "a review never runs locally"
	case r.Orchestrator:
		return "the orchestrator's runs never run locally"
	case backend.OnPlatform(r.Getenv):
		return "a launch from a job or service never runs locally"
	case mode == projectpolicy.LocalRunsOff:
		return "the project's local_runs.mode is off for this repository"
	case r.Docker:
		return "the workflow needs Docker"
	case len(r.Workflow.Secrets) > 0 && mode != projectpolicy.LocalRunsAll:
		return "the workflow declares secrets and local_runs.mode is not all"
	}
	need, err := backend.MemoryGiB(r.Workflow.Resources.Memory)
	if err != nil {
		return oneLine(err.Error())
	}
	desktop, err := m.Desktop(ctx)
	if err != nil {
		return "Docker did not answer: " + oneLine(err.Error())
	}
	if !desktop {
		return "local runs need Docker Desktop"
	}
	free, running, err := m.Free(ctx)
	switch {
	case err != nil:
		return "Docker did not answer: " + oneLine(err.Error())
	case running >= r.MaxJobs:
		return fmt.Sprintf("%d local jobs are running (local_runs.max_jobs is %d)", running, r.MaxJobs)
	case free < int64(need*(1<<30)):
		return fmt.Sprintf("Docker has less than the workflow's %s of memory free", r.Workflow.Resources.Memory)
	}
	return ""
}
