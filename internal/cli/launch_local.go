package cli

// A launch placed on this machine (D4524, D4526): the same run, on the image and
// environment of the job the cloud launch would use, its calls through the
// person's relay (D4533). Whatever cannot be had leaves the launch in the cloud
// with one line.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/docker"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/localrelay"
	"github.com/dimipaun/fugaro/internal/task"
)

// Variables so no test reaches this machine's Docker or starts a relay.
var (
	localDocker      docker.Runner // nil is the docker CLI
	localArch        = runtime.GOARCH
	localRelayEnsure = ensureRelay
)

// localMachineName is this machine's name in an execution name, [a-z0-9-].
func localMachineName() string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(hostName()))
	if name = strings.Trim(name, "-"); name == "" {
		return "local"
	}
	return name
}

func (e *cloudEnv) dockerBackend(o docker.Options) *docker.Backend {
	o.GCPProject, o.Region, o.FugaroProject = e.lc.GCPProject, e.lc.Region, e.lc.Name
	o.Machine, o.Run = localMachineName(), localDocker
	return docker.New(o)
}

// backendFor is what can read, stop and tail execution: this machine's Docker
// for its own local run, else the project's backend.
func (e *cloudEnv) backendFor(execution string) backend.Backend {
	if m, ok := localMachine(e, execution); ok && m == localMachineName() {
		return e.dockerBackend(docker.Options{})
	}
	return e.be
}

// ensureRelay starts, or finds, this person's relay: its port and whose it is.
func ensureRelay(ctx context.Context, e *cloudEnv) (addr, person string, err error) {
	o, err := relayOptions(ctx, e.serviceConfig())
	if err != nil {
		return "", "", err
	}
	token, err := o.Token(ctx)
	if err != nil {
		return "", "", err
	}
	self, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	argv := []string{self, "local", "relay", "--project", e.lc.Name}
	if e.configFlag != "" {
		argv = []string{self, "local", "relay", "--config", e.configFlag}
	}
	addr, err = localrelay.Ensure(ctx, o.Dir, o.Key, argv)
	return addr, personTokenEmail(token), err
}

// localLaunch is one launch this machine takes.
type localLaunch struct {
	be *docker.Backend
	// person is who the relay presents, so the account a slip is granted to.
	person string
}

// toCloud says why a launch that could have been local is not.
func toCloud(why string) {
	fmt.Fprintf(launchWarn, "running in the cloud: %s\n", oneLine(why))
}

// placeLocally is the launch on this machine, nil for the cloud. A machine that
// did not opt in, and every launch of a review or a daemon, reads nothing here.
func (e *cloudEnv) placeLocally(ctx context.Context, slug string, spec *task.Spec, job *launchProjectJob, reviewJob bool) *localLaunch {
	if e.lc.LocalRuns.MaxJobs <= 0 {
		return nil
	}
	pol, _, err := e.policy.read(ctx, e.lc)
	if err != nil {
		toCloud("the project's policy could not be read")
		return nil
	}
	cfg := cascadeRefConfig(ctx, e, spec)
	if cfg == nil {
		toCloud("fugaro.yaml cannot be read at the run's ref from this directory")
		return nil
	}
	repo, ok := accessRunRepo(slug, spec.Repo)
	if !ok {
		repo = spec.Repo
	}
	w := cfg.Workflows[spec.Workflow]
	// The daemon's and the resident service's launches present their own identity.
	daemon := e.identity != nil || e.issuerAttempt != "" || e.launchService != nil
	reader := e.dockerBackend(docker.Options{})
	if !placeLaunch(ctx, launchWarn, placeRequest{
		Repo: repo, Policy: pol, MaxJobs: e.lc.LocalRuns.MaxJobs, Workflow: w, Docker: slices.Contains(w.Needs, catalog.DockerTag),
		Review: reviewJob, Orchestrator: daemon, Workspace: e.workspaceServes(ctx, slug), Getenv: os.Getenv,
	}, reader) {
		return nil
	}
	l, why := e.prepareLocal(ctx, job, float64(w.Resources.CPU), w.Resources.Memory)
	if l == nil {
		toCloud(why)
	}
	return l
}

// workspaceServes is true where a workspace's service serves any of the
// repository's credentials, or that cannot be read.
func (e *cloudEnv) workspaceServes(ctx context.Context, slug string) bool {
	if e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return false // no database publishes no route
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return true
	}
	var raw json.RawMessage
	found, err := db.Get(ctx, creds.RoutePath(slug), &raw)
	if err != nil || !found {
		return err != nil
	}
	route, _, err := creds.DecodeRoute(raw)
	return err != nil || slices.ContainsFunc(creds.Kinds, func(k creds.Kind) bool { return route.Holder(k) == creds.HolderWorkspace })
}

// prepareLocal gets everything a local launch needs before it asks a ticket:
// the deployed job's environment, its image on this machine and the relay.
func (e *cloudEnv) prepareLocal(ctx context.Context, job *launchProjectJob, cpu float64, memory string) (*localLaunch, string) {
	cloud, ok := e.be.(interface {
		jobBackendEnvReader
		JobImage(ctx context.Context, job string) (string, bool, error)
	})
	if !ok || job == nil {
		return nil, "local runs copy a Cloud Run job, and this launch has none"
	}
	env, deployed, err := cloud.JobFullEnv(ctx, job.Name)
	if err != nil || !deployed {
		return nil, "the job " + job.Name + " could not be read"
	}
	ref, _, err := cloud.JobImage(ctx, job.Name)
	if err != nil || ref == "" {
		return nil, "the image of job " + job.Name + " could not be read"
	}
	platform := "linux/amd64"
	if !strings.Contains(ref, "@sha256:") {
		entry, ok := gcp.CatalogImageEntry(ref)
		if !ok {
			return nil, "job " + job.Name + " runs no catalog image"
		}
		records, err := e.recordBucket(ctx)
		if err != nil {
			return nil, "the image's build record could not be read"
		}
		digest, _, _ := catalogEntryDigest(ctx, e, records, entry)
		if digest == "" {
			return nil, "image " + entry + " has no build record"
		}
		digest, platform, err = image.ResolveLocal(ctx, checkRegistry(), ref, digest, localArch)
		if err != nil {
			fmt.Fprintf(launchWarn, "warning: using the x86 image: %s\n", oneLine(err.Error()))
		}
		ref = strings.TrimSuffix(ref, ":latest") + "@" + digest
	}
	gib, err := backend.MemoryGiB(memory)
	if err != nil {
		return nil, err.Error()
	}
	o := docker.Options{Image: ref, Platform: platform, CPU: cpu, MemoryGiB: gib, JobEnv: maps.Clone(env)}
	// Pulled before the ticket and the relay: a pull can outlast both.
	if err := e.dockerBackend(o).Pull(ctx); err != nil {
		return nil, "the image could not be pulled: " + err.Error()
	}
	addr, person, err := localRelayEnsure(ctx, e)
	if err != nil {
		return nil, err.Error()
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, "the local relay answered no address"
	}
	o.RelayURL = "http://host.docker.internal:" + port
	return &localLaunch{be: e.dockerBackend(o), person: person}, ""
}

// refusedLocally reports whether a local ticket's error sends the launch to the
// cloud, saying so. The cloud ask then refuses in its own words what it would.
func refusedLocally(w io.Writer, err error) bool {
	switch {
	case errors.Is(err, errLocalTicketUnsupported):
		fmt.Fprintln(w, "running in the cloud: the credentials service issues no ticket for a local run")
	case errors.Is(err, errLaunchTicketRefused):
		fmt.Fprintln(w, "running in the cloud: the credentials service refused a local run's ticket")
	default:
		return false
	}
	return true
}
