package credsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"google.golang.org/api/googleapi"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/batch"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The Batch half of a launch (docs/design/cloud-batch-launch.md): the VM, the
// image and the env come from the published config and the deployed job, and
// nothing of them from the caller.

const (
	// maxProjectConfigBytes bounds the published project config this route reads.
	maxProjectConfigBytes = 1 << 20
	// batchCleanupDeadline bounds undoing a launch on a context of its own; with
	// launchDeadline it stays inside launchMarkLease.
	batchCleanupDeadline = 30 * time.Second
)

const _ = uint(launchMarkLease - launchDeadline - batchCleanupDeadline - 1)

// deployedJobs reads a deployed job's env and image in one read (gcp.Backend).
type deployedJobs interface {
	JobEnvAndImage(ctx context.Context, job string) (env map[string]string, image string, exists bool, err error)
}

// batchDoc is what a launch reads of the published project config. The decode is
// lenient: the CLI wrote the document and may be newer than this service.
type batchDoc struct {
	Name  string `yaml:"name"`
	Batch struct {
		MachineType string `yaml:"machine_type"`
		BootImage   string `yaml:"boot_image"`
		Network     string `yaml:"network"`
		Subnetwork  string `yaml:"subnetwork"`
		SocketGID   int    `yaml:"socket_gid"`
		OptIn       string `yaml:"opt_in"`
	} `yaml:"batch"`
}

// launchTimeouts is never what bounds a job: every launch carries its own.
type launchTimeouts struct{}

func (launchTimeouts) LongestTaskTimeout() (time.Duration, error) {
	return backend.DefaultTaskTimeout, nil
}

// isBatchAccount reports whether a verified account is the one every Batch
// run's VM runs as.
func (s *Server) isBatchAccount(account string) bool {
	return s.cfg.GCPProject != "" && sameAccount(account, identitywire.BatchJobAccount(s.cfg.GCPProject))
}

// openBatch is Cloud Batch as this launch's run starts on it. nil is a launch
// that was refused and answered.
func (l *launchRun) openBatch(ctx context.Context, w http.ResponseWriter) *batch.Backend {
	s, who := l.s, l.ask.Caller.Account
	unavailable := func(cause string, err error) *batch.Backend {
		s.log.Error("credsvc: a Batch launch could not be judged", "cause", cause, "error", err)
		l.settle(ctx, "")
		s.refuseLaunchUnavailable(ctx, w, who)
		return nil
	}
	doc, err := s.publishedBatch(ctx)
	if err != nil {
		return unavailable("the published project config could not be read", err)
	}
	if doc.Batch.OptIn != localcfg.BatchOptInOn {
		l.settle(ctx, "")
		s.refuseLaunchReason(ctx, w, who, StatusRequestRefused, identitywire.LaunchRejected, identitywire.LaunchRejectedNotOptedIn)
		return nil
	}
	if !s.cfg.Identity.BatchEnabled {
		// Opted in since this service was deployed: an update turns it on.
		l.settle(ctx, "")
		s.launchNotServed(ctx, w, who)
		return nil
	}
	jobs, ok := s.cfg.Backend.(deployedJobs)
	if !ok || s.cfg.OpenBatch == nil || s.cfg.Identity.VMIdentity == nil {
		return unavailable("the Batch launch is not wired", errors.New("the job reader, the Batch client or the VM link is missing"))
	}
	env, image, exists, err := jobs.JobEnvAndImage(ctx, l.ask.Job)
	switch {
	case err != nil:
		return unavailable("the deployed job could not be read", err)
	case !exists:
		l.refuse(ctx, w, identitywire.LaunchNotDeployed)
		return nil
	}
	be, err := s.cfg.OpenBatch(ctx, batch.Options{
		FugaroProject: doc.Name, JobEnv: env, Image: image,
		MachineType: doc.Batch.MachineType, BootImage: doc.Batch.BootImage,
		Network: doc.Batch.Network, Subnetwork: doc.Batch.Subnetwork,
		Docker: batch.Docker{SocketGID: doc.Batch.SocketGID}, Timeouts: launchTimeouts{},
	})
	if err != nil {
		return unavailable("Cloud Batch could not be opened", err)
	}
	return be
}

// publishedBatch reads the published project config. Every failure, a missing
// document included, is an error and never an installation that is not opted in.
func (s *Server) publishedBatch(ctx context.Context) (batchDoc, error) {
	var doc batchDoc
	objects, ok := s.cfg.ConfigObjects.(launchTasks)
	if !ok {
		return doc, errors.New("no runs-bucket reader")
	}
	raw, _, err := objects.ReadMax(ctx, configMirrorProjectKey, maxProjectConfigBytes)
	if err != nil {
		return doc, err
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return doc, fmt.Errorf("the document is not one this release can read: %w", err)
	}
	if project, ok := installationProject(s); !ok || doc.Name != project {
		return doc, errors.New("the document is not this installation's")
	}
	// A VM boots from the image, so a document that names another project's
	// must not reach a run; the CLI's readers hold the same three (internal/cli/sharedcfg.go).
	for field, name := range map[string]string{"boot_image": doc.Batch.BootImage, "network": doc.Batch.Network, "subnetwork": doc.Batch.Subnetwork} {
		if name != "" && (!strings.HasPrefix(name, "projects/"+s.cfg.GCPProject+"/") || strings.Contains(name, "..")) {
			return doc, fmt.Errorf("batch.%s %q is not project %s's", field, name, s.cfg.GCPProject)
		}
	}
	return doc, nil
}

// registerBatch records the created job's id, which its VM needs to claim. An id
// that could not be recorded ends the launch: the ticket is withdrawn before the
// job is deleted, so a VM that is already up cannot claim in between.
func (l *launchRun) registerBatch(ctx context.Context, w http.ResponseWriter, be *batch.Backend, rec identitywire.Record, jobID string) bool {
	s, req := l.s, l.ask.Request
	err := errors.New("Cloud Batch answered no id for the job")
	if jobID != "" {
		err = l.marks.RegisterJob(ctx, req.Slug, req.Run, rec.Job, jobID, rec.TicketHash)
	}
	if err == nil {
		return true
	}
	s.log.Error("credsvc: a Batch job's id could not be recorded", "repository", req.Slug, "run", req.Run, "error", err)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), batchCleanupDeadline)
	defer cancel()
	werr := l.marks.Withdraw(ctx, req.Slug, req.Run, rec.TicketHash)
	if errors.Is(werr, identitywire.ErrClaimed) {
		// Only a recorded id can be claimed, so the write did land: the run is going.
		return true
	}
	// A ticket still standing may belong to a registered run, so its job is kept:
	// that run goes on, and a retry deletes the job of one that is not registered.
	err = werr
	if werr == nil {
		err = be.Delete(ctx, string(rec.Job))
	}
	if err != nil {
		s.log.Error("credsvc: a Batch launch could not be undone", "repository", req.Slug, "run", req.Run, "error", err)
		l.settle(ctx, launchAmbiguous)
		s.refuseLaunchUnknown(ctx, w, l.ask.Caller.Account)
		return false
	}
	l.settle(ctx, "")
	s.refuseLaunchUnavailable(ctx, w, l.ask.Caller.Account)
	return false
}

// batchJobExists reports a create refused because the run's job name is taken.
func batchJobExists(err error) bool {
	var ge *googleapi.Error
	return errors.As(err, &ge) && ge.Code == http.StatusConflict
}

// dropLeftover ends a launch that met an earlier attempt's job under the run's
// name. That job can never claim: PutLaunch replaced its ticket, which it does
// only on a record that is unclaimed and carries no id. So it is deleted and never
// registered, and the answer is unknown: a retry creates the run's job once the
// deletion is done.
func (l *launchRun) dropLeftover(ctx context.Context, w http.ResponseWriter, be *batch.Backend, rec identitywire.Record) {
	s, req := l.s, l.ask.Request
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), batchCleanupDeadline)
	defer cancel()
	err := be.Delete(ctx, string(rec.Job))
	s.log.Warn("credsvc: an earlier attempt's Batch job held the run's name", "repository", req.Slug, "run", req.Run, "job", string(rec.Job), "delete_error", err)
	l.settle(ctx, launchAmbiguous)
	s.refuseLaunchUnknown(ctx, w, l.ask.Caller.Account)
}
