package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend"
	jobfence "github.com/dimipaun/fugaro/internal/fence"
)

// IsolationOff turns the isolation of a cloud run's child processes off. It
// is false in every shipped binary and only a test binary changes it: the
// packages whose hermetic tests run a runner end to end set it in TestMain,
// and the binary internal/testutil builds for the end-to-end tests carries it
// through the fugaro_nofence build tag. A knob in the environment or a flag
// would be one a launch could set, which is what the fence exists to prevent.
var IsolationOff bool

// isolated is true for a run whose repository-controlled processes run under
// the fence: a cloud run, in a binary that does not turn the fence off.
func (r *run) isolated() bool { return !r.d.Local && !IsolationOff }

// childFence is the argv prefix every repository-controlled process of this
// run runs under: the agent, the repository's own verify commands, and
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
	if !r.isolated() {
		return nil
	}
	// The entry's own services, started inside each fence: a namespace has a
	// loopback of its own, so the services the runner's bootstrap started are
	// on the other side of it, and a test command under this fence that wants
	// a database wants this one (provision.go, startServices). The egress list
	// and socket go the same way: a fenced command reaches the entry's allowed
	// hosts through the relay the entry starts and the runner's listener
	// (fence-egress R3/R7, egress_wiring).
	return jobfence.Argv(jobfence.Options{
		Services:     r.imageServices(),
		Egress:       r.egressList,
		EgressSocket: r.egressSock,
	})
}

// miseFence is the fence provisioning's mise runs under, and the one place
// this run gives its network back: it is childFence with the network namespace
// left alone (fence.Options.KeepNetwork), because a fence's own network
// namespace reaches no resolver at all and mise install is a download.
//
// What that cost, measured: `/proc/net/route` is empty in a fence's network
// namespace, and a GCP container's `/etc/resolv.conf` is `nameserver
// 169.254.169.254` — the metadata server, over the route the namespace lost.
// So the lookup is the first thing that fails, and `mise install` reports it
// as "error sending request: client error (Connect): dns error: <...>
// Temporary failure in name resolution". Three runs of the sandbox repository
// ended that way at bootstrap on 2026-12-06, each within a second, with the
// single retry failing again just as fast — a retry cannot wait out a
// namespace. It also means the metadata server is reachable from this process,
// which is the residual docs/checkout.md has always carried for provisioning
// (the same one the fence cuts for everything else it covers).
//
// Nothing else is given up: mise keeps the scrubbed environment (provisionEnv)
// and its own PID and mount namespaces, so the runner's processes and the
// environment the ticket is in stay out of its /proc. It starts no services of
// its own either — that pair is refused by the entry (fence.parseEntry),
// because the network it now shares already carries the ones the runner
// started there.
//
// A local run is the exception: the network it would share has the person's
// LAN, machine and host relay on it, so it keeps its own and gets out only
// through the provisioning proxy, which refuses them (provisionproxy.go).
func (r *run) miseFence() []string {
	if !r.isolated() {
		return nil
	}
	if r.dockerLocal() {
		return r.localProvisionFence()
	}
	return jobfence.Argv(jobfence.Options{KeepNetwork: true})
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

// unfencedRefusal refuses an agent stage with no fence on a local run: it
// would reach the person's LAN and read the run's identity.
func (r *run) unfencedRefusal(stage string) error {
	if !r.isolated() || !backend.DockerLocalCodec().On(r.jobEnv) || r.agentFence(stage) != nil {
		return nil
	}
	return fmt.Errorf("stage %s can't be isolated, so a local run refuses it: launch this run in the cloud", stage)
}

// warnAgentUnfenced says, once per run, that an agent stage runs unisolated
// and why. Everything else the run executes is fenced either way.
func (r *run) warnAgentUnfenced(stage string) {
	if !r.isolated() {
		// A local run is unisolated by design and says nothing about it.
		return
	}
	r.unfencedOnce.Do(func() {
		why := "its model calls do not go through the gateway"
		if r.stageAccount(stage) != "" {
			why = "this stage runs on an account of its own"
		}
		r.d.Log.Warn("the agent runs unisolated: " + why + "; the rest of this run is fenced as usual")
	})
}

// imageServices is the services list the catalog entry of this job's image
// declares (provision.go, ServicesEnv): "" for a job whose entry declares
// none, which starts none.
func (r *run) imageServices() string {
	return strings.TrimSpace(envLookup(r.d.Env, ServicesEnv))
}

// egressEntry is the catalog entry whose egress list applies to this run (R7).
// A project job's entry is its own identity's, empty on a run in no project
// job, which then reaches nothing; a profile job's environment carries the
// same entry as its stamp, but the identity is what is read here. A
// per-repository workflow job's is the stamp the deploy wrote (imageNameStamp):
// the old name the deploy has written since D1371 read first, so the image's
// own ENV of the new name can never stand in for it, falling back to the new
// name only on a job redeployed past the rename. It is never the image's own
// ENV, which a repository's Dockerfile could forge, and never a launch stamp.
func (r *run) egressEntry() string {
	if _, project := r.projectJob(); project {
		return r.job.Entry
	}
	return imageNameStamp(r.jobEnvOK)
}

// egressAllow returns the hosts a fenced command of this run may reach: the
// published node's EgressFor of this run's entry, and nowhere else (R7). A run
// that read no policy, or one whose entry declares no list, reaches nothing.
func (r *run) egressAllow(ctx context.Context) []string {
	p, found, err := r.projectPolicy(ctx)
	if err != nil || !found {
		return nil
	}
	return p.EgressFor(r.egressEntry())
}

// startEgressListener starts the run's egress listener when this run is
// isolated and its entry declares a non-empty list, on egress.sock under the
// state directory; it starts nothing otherwise (E6, R2). The caller must call
// it before the first childFence command, so every fenced process is told the
// socket the listener is on.
func (r *run) startEgressListener(ctx context.Context) error {
	if !r.isolated() {
		return nil
	}
	allow := r.egressAllow(ctx)
	if len(allow) == 0 {
		return nil
	}
	r.egressList = allow
	r.egressSock = filepath.Join(r.d.StateDir, egressSocketName)
	// The launcher's variable is taken at its word: it only ever tightens.
	e, err := startEgress(ctx, r.egressSock, allow, backend.DockerLocalCodec().On(r.jobEnv))
	if err != nil {
		return err
	}
	e.setLog(r.d.Log)
	r.egress = e
	return nil
}

// closeEgress stops the run's listeners, if it started any. It is safe
// to call more than once (egress.Close is idempotent), and it logs the count
// of refusals past the first twenty, once (R2).
func (r *run) closeEgress() {
	if r.egress != nil {
		_ = r.egress.Close()
	}
	if r.provNet != nil {
		_ = r.provNet.Close()
	}
}

// fenceProbe is jobfence.Probe; tests may replace it.
var fenceProbe = jobfence.Probe

// probeFence asks the kernel for the fence before any repository-controlled
// process runs, and refuses the run where it will not give one. A run that
// went on unfenced would leave every such process able to take the job's
// token, which is the whole of what RS5 is for; the refusal names the cause
// and changes nothing else about the run.
func (r *run) probeFence(ctx context.Context) error {
	if !r.isolated() {
		return nil
	}
	return fenceProbe(ctx)
}
