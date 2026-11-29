package runner

import (
	"context"
	"fmt"
	"strings"

	jobfence "github.com/dimipaun/fugaro/internal/fence"
)

// childFence is the argv prefix every repository-controlled process of this
// run runs under: the agent, the repository's own verify commands, mise, and
// the setup commands the workflow itself declares (D3601, F3/F15/F19; RS0's
// A3). A process under it reaches no instance metadata server — so it cannot
// take the job's token — and sees no /proc of the runner's, so it cannot read
// the run's identity ticket out of the runner's environment.
//
// nil for a run that is not isolated: a local one, which has no job identity
// to lose and whose own services the person running it is watching (D149's
// shape, `fugaro exec`). A cloud run is never nil here: what the kernel
// refuses is refused once at bootstrap, before this is asked (probeFence).
func (r *run) childFence() []string {
	if r.d.Local {
		return nil
	}
	// The entry's own services, started inside each fence: a namespace has a
	// loopback of its own, so the services the runner's bootstrap started are
	// on the other side of it, and a test command under this fence that wants
	// a database wants this one (provision.go, startServices).
	return jobfence.Argv(jobfence.Options{Services: r.imageServices()})
}

// agentFence is childFence for one agent stage, and it is nil for the one
// stage a fence would cut off from its own model: a stage whose calls go
// straight to Anthropic on a credential of its own rather than through this
// run's gateway — the run's auth is oauth with no gateway, or the stage is
// served by the run's stage account (agent.OAuthStageEnv). A fence takes
// every network away, and a unix socket is what a fenced model call needs,
// so there is nothing to point such a stage at. It is named once per run
// (warnAgentUnfenced) rather than left to be discovered.
func (r *run) agentFence(stage string) []string {
	if r.gateway() == nil || r.stageAccount(stage) != "" {
		return nil
	}
	return r.childFence()
}

// warnAgentUnfenced says, once per run, that an agent stage runs unisolated
// and why. Everything else the run executes is fenced either way.
func (r *run) warnAgentUnfenced(stage string) {
	if r.d.Local {
		// A local run is unisolated by design and says nothing about it.
		return
	}
	r.unfencedOnce.Do(func() {
		why := "its model calls do not go through the gateway"
		if r.stageAccount(stage) != "" {
			why = "this stage runs on an account of its own"
		}
		r.d.Log.Warn("the agent runs unisolated: " + why + ", so there is no unix socket to point a fenced agent at, and nothing else in this run changes (the verify commands, mise and the setup steps are fenced as usual)")
	})
}

// imageServices is the services list the catalog entry of this job's image
// declares (provision.go, ServicesEnv): "" for a job whose entry declares
// none, which starts none.
func (r *run) imageServices() string {
	return strings.TrimSpace(envLookup(r.d.Env, ServicesEnv))
}

// probeFence asks the kernel for the fence before any repository-controlled
// process runs, and refuses the run where it will not give one. A run that
// went on unfenced would leave every such process able to take the job's
// token, which is the whole of what RS5 is for; the refusal names the cause
// and changes nothing else about the run.
func (r *run) probeFence(ctx context.Context) error {
	if r.d.Local {
		return nil
	}
	if err := jobfence.Probe(ctx); err != nil {
		return fmt.Errorf("this run cannot be isolated: %w", err)
	}
	return nil
}
