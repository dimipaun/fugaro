package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/batch"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// cloudOptions are the flags every command that talks to the cloud shares.
type cloudOptions struct {
	// config is a project config file; project a project's name;
	// gcpProject a GCP project ID, which must be the selected config's.
	config, project, gcpProject, region string
	// stderr is the command's stderr, for notes; nil is os.Stderr.
	stderr func() io.Writer
	// sharedOK lets a missing local config fall back to the shared config
	// published to the runs bucket. Only selectProject sets it.
	sharedOK bool
	// launch is a command that starts runs: it reads the published shared config
	// from the bucket, never from a cached copy the bucket could contradict (#7372).
	launch bool
	// originDir is the checkout whose origin may select a project config
	// ("" is the working directory's): a command about a checkout other than
	// the working directory's sets it.
	originDir string
}

// addCloudFlags registers --config, --project (a Fugaro project name),
// --gcp-project and --region on cmd.
func addCloudFlags(cmd *cobra.Command, o *cloudOptions) {
	f := cmd.Flags()
	f.StringVar(&o.config, "config", "", "the project config file to use (default: the project's $XDG_CONFIG_HOME/fugaro/projects/<name>.yaml)")
	f.StringVar(&o.project, "project", "", "the Fugaro project to act on (default: the checkout's fugaro.yaml project:, else $FUGARO_PROJECT, else the only project config, else the default set by project use)")
	f.StringVar(&o.gcpProject, "gcp-project", "", "the GCP project ID; it must be the selected project config's gcp_project")
	f.StringVar(&o.region, "region", "", "GCP region (overrides the project config's)")
	o.stderr = cmd.ErrOrStderr
}

// cloudEnv is what a cloud command works against: the local config, the
// runs bucket and the compute backend.
type cloudEnv struct {
	lc     *localcfg.Config
	bucket *blobx.Bucket
	be     backend.Backend
	gcp    gcp.Options
	// records is the bucket build records are read from, once opened,
	// when it isn't bucket (see recordBucket).
	records *blobx.Bucket
	// enrolledInRun is whether the enrolled list is being read by the run
	// itself, mid-update (enrolledIn.InRun, which readEnrolledRepos copies
	// here). One reason varies by it: a project that publishes no credentials
	// service, where the fix outside a run -- run `fugaro update` -- is the
	// command a run is already running.
	enrolledInRun bool
	// noBudgetCheck is --no-budget-check: fugaro run skips the launch
	// pre-check of the budget (nothing else).
	noBudgetCheck bool
	// noPersonalToken is --no-personal-token: fugaro run asks the workspace for
	// no grant, so this launch's runs draw on the shared entries rather than on
	// the launcher's own token (D3142). It is read where the grant would be
	// asked for (run_personal.go) and nowhere else.
	noPersonalToken bool
	// configFlag is --config as given, which a local run's relay is started with.
	configFlag string
	// runPool is --pool: the pool "the launcher's pool" resolves to for this
	// launch's run (D3176 as amended, CS12), read where the run's grant is
	// asked for (run.go's runSlipEnv). Empty is a launch that named none,
	// which is every launch but `fugaro run --pool`.
	runPool string
	// policy is the project's published policy, read at most once per run
	// through the operator's own credentials (policyReadOnce.read): the launch
	// gate reads it before anything of the launch exists, and the mint
	// decision reads it again on the path where the local budget mode is off.
	// One launch must not be admitted against two different policies.
	policy policyReadOnce
	// projects is this command's one Bitbucket project lookup (bbProjectsOf),
	// projectsNoted says once that one failed, and launchWarn is where.
	// Both are Onces: concurrent launches share the env.
	projectsOnce  sync.Once
	projects      *bbProjects
	projectsNoted sync.Once
	launchWarn    io.Writer
	// stageAccountNote is whether this invocation has printed the note that a
	// cascade run skips the project's stage accounts: claudeAccountFor is
	// called once per stage the launch resolves (and twice more for the mix
	// and the review spec), and the operator needs the line once, not once per
	// call.
	stageAccountNote bool
	// issuerAttempt is the orchestrator attempt this launch re-issues, which is
	// what an ask of the installation's credentials service names (D3136). It
	// is set by the one launcher that re-issues an attempt — the resident
	// service's (orchestrator_launcher.go) — and empty on every other path,
	// where the contract wants no reference at all.
	issuerAttempt identitywire.AttemptID
	// identity mints the ID token this launch presents to the installation's
	// credentials service (launch_identity.go), where it is not the launcher's
	// own: a resident service presents the token of the account it runs as,
	// read from the metadata server. nil on every other path, which presents
	// the launcher's own (launchIdentity).
	identity func(ctx context.Context, serviceURL string) (string, error)
	// ciIdentity is the daemon's own, for its reads of CI alone: its launches
	// are otherwise a person's.
	ciIdentity func(ctx context.Context, serviceURL string) (string, error)
	// launchService is the installation's published record of its credentials
	// service, put here by the one launcher whose own config does not carry it:
	// a resident service composes a config of the deployment's own facts and
	// nothing else (orchestrator_serve.go's base), so the block, and the
	// repository records the switch's second condition reads, come out of the
	// shared document the installation publishes (orchestrator_launcher.go's
	// residentService, and launch_identity.go's serviceConfig, the one place
	// they are read). nil on every other path, whose config is its own.
	launchService *localcfg.Config
	// noSlip is why this launch asks for no slip, empty on one that may.
	noSlip string
	// ofLaunch marks an env forLaunch made: its config was read for this launch.
	ofLaunch bool
	// ranLocal says some config this process launched over let runs start on this
	// machine, so one may be going here whatever the config says now.
	ranLocal bool
	// personResume is set by `fugaro resume` and nowhere else (resume.go): this
	// launch is the pause's own launcher starting the run that continues it by
	// hand. Its identity ticket names the pause only where the run keeps context
	// repositories (launchTicketRequest).
	personResume bool
}

// forLaunch is e for one launch of a process that outlives its config: the
// config and the policy are read again, over the clients e holds. An env already
// read for this launch, and one whose config came from nowhere, is itself.
func (e *cloudEnv) forLaunch(ctx context.Context) (*cloudEnv, error) {
	if e.ofLaunch || e.lc == nil || !e.lc.Published() && e.lc.Path() == "" {
		return e, nil
	}
	lc, err := e.readConfig(ctx)
	if err != nil {
		return nil, err
	}
	// Opened on e, which closes it. One that cannot be opened is its reader's to report.
	_, _ = e.recordBucket(ctx)
	e.ranLocal = e.ranLocal || e.lc.LocalRuns.MaxJobs > 0 || lc.LocalRuns.MaxJobs > 0
	fresh := e.withConfig(lc)
	fresh.ofLaunch = true
	return fresh, nil
}

// readConfig is e's config as it stands now, in the region the clients were
// opened for. One that names another installation than they serve is refused,
// and so is a published one whose credentials service is not this
// installation's own: checked at every read, as the address may change again.
func (e *cloudEnv) readConfig(ctx context.Context) (*localcfg.Config, error) {
	var lc *localcfg.Config
	var err error
	if e.lc.Published() {
		if lc, _, err = sharedFetch(withoutFreshCache(ctx), os.Getenv, time.Now(), e.lc.Name, e.lc.GCPProject); err == nil {
			lc.MarkPublished()
		}
	} else {
		lc, err = localcfg.Load(e.lc.Path())
	}
	if err != nil {
		return nil, err
	}
	if lc.Name != e.lc.Name || lc.GCPProject != e.lc.GCPProject || lc.BucketURL() != e.lc.BucketURL() || lc.Backend() != e.lc.Backend() || budgetDatabaseURL(lc) != budgetDatabaseURL(e.lc) {
		return nil, userErr("the config of project %s now names another installation: restart this command", e.lc.Name)
	}
	if err := lc.Override("", e.lc.Region); err != nil {
		return nil, userErr("%v", err)
	}
	if lc.Published() {
		if err := checkPublishedAddress(ctx, lc, e.warnTo); err != nil {
			return nil, err
		}
	}
	registerSession(lc)
	return lc, nil
}

// warnTo is where e's own notes go: launchWarn, unless e was given a writer.
func (e *cloudEnv) warnTo() io.Writer {
	if e.launchWarn != nil {
		return e.launchWarn
	}
	return launchWarn
}

// budgetDatabaseURL is the database lc's budget lives in, "" for none.
func budgetDatabaseURL(lc *localcfg.Config) string {
	if lc.Budget == nil {
		return ""
	}
	return lc.Budget.RTDBURL
}

// withConfig is e over lc, with no policy read yet. It is built field by field,
// as e's locks cannot be copied: a new field of cloudEnv is added here too.
func (e *cloudEnv) withConfig(lc *localcfg.Config) *cloudEnv {
	return &cloudEnv{
		lc: lc, bucket: e.bucket, be: e.be, gcp: e.gcp, records: e.records,
		enrolledInRun: e.enrolledInRun, noBudgetCheck: e.noBudgetCheck, noPersonalToken: e.noPersonalToken,
		configFlag: e.configFlag, runPool: e.runPool, launchWarn: e.launchWarn, stageAccountNote: e.stageAccountNote,
		issuerAttempt: e.issuerAttempt, identity: e.identity, ciIdentity: e.ciIdentity,
		launchService: e.launchService, noSlip: e.noSlip, personResume: e.personResume, ofLaunch: e.ofLaunch, ranLocal: e.ranLocal,
	}
}

// openRecordBucket opens the bucket build records are read from. Tests
// replace it.
var openRecordBucket = blobx.Open

// recordBucket is the bucket ls, image status and the local image check
// read build records from (recordReadURL): the runs bucket, opened on
// first use when a bucket_url names another.
func (e *cloudEnv) recordBucket(ctx context.Context) (*blobx.Bucket, error) {
	u := recordReadURL(e.lc)
	if u == "" || u == e.lc.BucketURL() {
		return e.bucket, nil
	}
	if e.records == nil {
		b, err := openRecordBucket(ctx, u)
		if err != nil {
			return nil, err
		}
		e.records = b
	}
	return e.records, nil
}

// recordReadURL is where build records are read: where builds write them,
// the runs bucket (lc.RecordBucketURL). A bucket_url off GCS (file://,
// mem://) is a local stand-in for the runs bucket, which no build can
// write, and is read in its place.
func recordReadURL(lc *localcfg.Config) string {
	if lc.Bucket != "" {
		if u, err := url.Parse(lc.Bucket); err != nil || u.Scheme != "gs" {
			return lc.Bucket
		}
	}
	return lc.RecordBucketURL()
}

// prices are the compute prices one execution is priced with, for cost
// estimates of cloud runs (design §10.1, compute-backend.md §5.2): the local
// config's override, else the list price of the execution's own backend and
// region. The execution tells us both — its Region is the backend's own
// answer, not a parse of a name shape this package would have to know, and
// its MachineType is what makes a run a VM-backed one, whose table is
// Compute Engine's and not Cloud Run's.
//
// An execution no table prices — a machine type or a region the VM table
// does not carry — gets the zero price book, so its row reads "compute not
// estimated" rather than being priced with another platform's figures or
// with $0.00. A nil execution (a run with no execution at all) prices in the
// installation's own region.
//
// warn is how a refusal is said out loud, once per distinct reason: a listing
// whose rows all read "compute not estimated" would otherwise leave the
// operator with nothing to read, which is the quiet failure §5.2 warns about.
// The rows are still listed — a price table's gap is not a reason to fail a
// listing — and nil warn says nothing.
func (e *cloudEnv) prices(warn func(string)) runview.PriceBook {
	var (
		mu   sync.Mutex
		said = map[string]bool{}
	)
	refused := func(err error) {
		if warn == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		msg := err.Error()
		if said[msg] {
			return
		}
		said[msg] = true
		warn("warning: compute is not estimated: " + oneLine(msg) + "\n")
	}
	return func(x *backend.Execution) backend.Prices {
		region := e.lc.Region
		if x != nil && x.Region != "" {
			region = x.Region
		}
		vm := x != nil && x.MachineType != ""
		if p, ok := e.lc.PriceOverride(region); ok {
			if !vm {
				return p
			}
			// The override's rates win, but a VM run is billed for its
			// machine type's quantities and its line keeps the disk/NAT note
			// (batch.ForMachineType, design §5.2, C17).
			p, err := batch.ForMachineType(p, x.MachineType)
			if err != nil {
				refused(err)
				return backend.Prices{}
			}
			return p
		}
		if vm {
			p, err := batch.PricesFor(region, x.MachineType)
			if err != nil {
				refused(err)
				return backend.Prices{}
			}
			return p
		}
		return gcp.ListPrices(region)
	}
}

// Close releases the bucket.
func (e *cloudEnv) Close() {
	if e.bucket != nil {
		_ = e.bucket.Close()
	}
	if e.records != nil {
		_ = e.records.Close()
	}
}

// userErr is a user error (exit 1).
func userErr(format string, args ...any) error {
	return &ExitError{Code: ExitUserError, Err: fmt.Errorf(format, args...)}
}

// remote marks err as a remote failure (exit 2), unless it already carries a code.
func remote(err error) error {
	var ee *ExitError
	if err == nil || errors.As(err, &ee) {
		return err
	}
	return &ExitError{Code: ExitRemoteError, Err: err}
}

// openCloud selects the project config (selectProject: the header goes to
// stderr, --gcp-project and --region are applied) and connects to the
// backend and the runs bucket.
func openCloud(ctx context.Context, o cloudOptions) (*cloudEnv, error) {
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return nil, err
	}
	_, lc, err := selectProject(ctx, o)
	if err != nil {
		return nil, err
	}
	env, err := openCloudFor(ctx, lc)
	if env != nil {
		env.configFlag = o.config
	}
	return env, err
}

// openCloudBucket is a seam for a test that needs object generations.
var openCloudBucket = blobx.Open

// openCloudFor connects to the backend and the runs bucket of an already
// selected project config.
//
// D1541's fence is applied here, before any client exists: the command the
// root's pre-run filed in ctx (managed_require.go) is asked whether it may
// write to a project that is not managed, and a fenced one is refused with
// nothing opened. A command that reaches its cloud clients another way asks the
// same question itself (requireManaged); one whose clients are opened here gets
// the fence by construction, and cannot forget it.
func openCloudFor(ctx context.Context, lc *localcfg.Config) (*cloudEnv, error) {
	if err := checkSignIn(ctx, lc); err != nil {
		return nil, err
	}
	if err := requireManaged(ctx, managedCommandFrom(ctx), lc); err != nil {
		return nil, err
	}
	opts := gcp.Options{GCPProject: lc.GCPProject, Region: lc.Region, LogView: lc.LogView, Endpoints: gcp.Endpoints{
		Run: lc.Endpoints.Run, Logging: lc.Endpoints.Logging, SecretManager: lc.Endpoints.SecretManager,
		CloudBuild: lc.Endpoints.CloudBuild, NoAuth: lc.Endpoints.NoAuth}}
	be, err := backend.Open(ctx, lc.Backend(), cloudOpeners(lc, opts))
	if err != nil {
		return nil, remote(err)
	}
	b, err := openCloudBucket(ctx, lc.BucketURL())
	if err != nil {
		return nil, remote(err)
	}
	if err := checkCloudName(ctx, b, lc, os.Getenv, time.Now()); err != nil {
		_ = b.Close()
		return nil, err
	}
	return &cloudEnv{lc: lc, bucket: b, be: be, gcp: opts}, nil
}

// cloudOpeners is the opener map backend.Open picks from: one entry per
// backend name this build can open, each constructing its backend from the
// same project config. backend.Open's contract is kept on both sides:
// lc.Backend() is backend.CloudRun when the config names none, and a name with
// no entry here fails closed, naming the entries there are, rather than
// falling back to Cloud Run.
//
// The Batch entry is reached exactly as the Cloud Run one is: by a project
// config that names it, which internal/localcfg accepts since the enable
// (design compute-backend.md §8.1 task 9) and which `fugaro doctor` reports on
// -- the gate Task 10 puts in front of the choice is doctor's verdict, read by
// the operator, and this map is what a launch reaches either way. It is wired here and not in a test because the seam's second
// implementation has to be opened from an installation's own facts -- its run
// account, its network, its recorded socket gid -- and this is the only place
// that holds them.
func cloudOpeners(lc *localcfg.Config, runOpts gcp.Options) map[string]backend.Opener {
	return map[string]backend.Opener{
		backend.CloudRun: func(ctx context.Context) (backend.Backend, error) { return gcp.New(ctx, runOpts) },
		backend.CloudBatch: func(ctx context.Context) (backend.Backend, error) {
			return batch.New(ctx, batchOptions(lc))
		},
	}
}

// batchOptions is the Cloud Batch backend's Options, from the project config:
// the installation's own identity, and the batch block (localcfg.Batch) for
// everything a run's VM is built and placed from. It names no image, so this
// backend reads and cancels runs and cannot launch one: the credentials service
// does, with the deployed job's image.
//
// A field left out of the block stays empty here and is then the backend's own
// default or its refusal -- the machine type, the boot disk size and the socket
// path have defaults; the boot image, the network and the
// subnetwork are refused by batch.New, which is what a block that is missing one
// of them should do (an installation is provisioned by Task 9, not guessed).
func batchOptions(lc *localcfg.Config) batch.Options {
	o := batch.Options{
		GCPProject:    lc.GCPProject,
		Region:        lc.Region,
		FugaroProject: lc.Name,
		Timeouts:      batchTimeouts{lc: lc},
		Endpoints: batch.Endpoints{
			Batch: lc.Endpoints.Batch, Logging: lc.Endpoints.Logging, NoAuth: lc.Endpoints.NoAuth,
		},
		LogView: lc.LogView,
	}
	if b := lc.Batch; b != nil {
		o.MachineType, o.BootImage = b.MachineType, b.BootImage
		o.Network, o.Subnetwork = b.Network, b.Subnetwork
		o.Secrets = b.Secrets
		o.Docker = batch.Docker{SocketGID: b.SocketGID}
	}
	return o
}

// batchTimeouts is the Batch backend's Timeouts, read from the project config.
// On Cloud Run the workflow timeouts are read back from the deployed job; on
// Batch there is no deployed job to read (a job is created per run and is
// single-use), so they are a configuration read (design §2.3).
//
// What this holds is the installation's own bound, localcfg.BatchTaskTimeout --
// backend.MaxRunTime unless the operator wrote batch.task_timeout -- and it is
// deliberately one value for every workflow rather than a guess per workflow:
// the failure directions are not symmetric, and a bound shorter than a
// workflow's would truncate a run that was doing nothing wrong. A launch that
// carries its own total (--total-timeout, LaunchSpec.Timeout) is unaffected
// either way: the backend uses that one first, and this is only what a launch
// that names none falls back to. The workflow's own timeouts.total, read per
// workflow from the project layer, is what replaces this when the enable task
// lands.
type batchTimeouts struct{ lc *localcfg.Config }

// LongestTaskTimeout is the installation's bound: every workflow gets it, so
// it is the longest one too. It is what a launch without its own total is
// sized with, and it bounds how far back an active-only List looks.
func (t batchTimeouts) LongestTaskTimeout() (time.Duration, error) {
	return t.lc.BatchTaskTimeout(), nil
}

// launchBackend is the backend name a launch record carries: launch.json's
// backend field and the run's FUGARO_BACKEND. It is read from the seam --
// the codec of the backend the launch actually ran on -- and never written as
// a constant, because a record that names the wrong backend is a record
// fugaro logs, fugaro cancel, fugaro diagnose and the reaper all misread
// (design §2.5). A backend with no codec (none this build opens has none)
// records "" rather than a name that would be wrong.
func launchBackend(be backend.Backend) string {
	if c := be.Codec(); c != nil {
		return c.Backend()
	}
	return ""
}

// computeDep is the breaker of the platform this environment's runs start on, so
// one platform's outage never holds what the other serves.
func (e *cloudEnv) computeDep() orchestrator.Dependency {
	if e.onBatch() {
		return orchestrator.DepCloudBatch
	}
	return orchestrator.DepCloudRun
}

func (e *cloudEnv) tagCompute(err error) error {
	if err == nil {
		return nil
	}
	return orchestrator.TagDep(e.computeDep(), err)
}

// budgetScopes are the OAuth scopes the Realtime Database REST API takes
// from a person's Application Default Credentials (plan A2).
var budgetScopes = []string{"https://www.googleapis.com/auth/firebase.database", "https://www.googleapis.com/auth/userinfo.email"}

// openBudgetDB selects the project config (the header goes to stderr, as in
// openCloud) and returns a client of the project's budget database, acting as
// the person (ADC): their IAM roles on the Firebase project decide what the
// database lets them do (viewer reads, admin writes). The project needs
// budget.rtdb_url, which fugaro update --firebase-project writes. A config that sets
// endpoints.no_auth (fakes only) sends no credentials.
func openBudgetDB(ctx context.Context, o cloudOptions) (*localcfg.Config, *rtdb.Client, error) {
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return nil, nil, err
	}
	_, lc, err := selectProject(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	return budgetDBFor(ctx, lc)
}

// openBudgetFor is openBudgetDB without the selection: the project's own budget
// database, for a caller that already has one of the machine's configs.
// `fugaro orchestrator run --all` is that caller — it discovers the projects
// itself, one config at a time, so the step that refuses several configs and
// nothing selecting one (selectProject, the failure that crash-looped the unit)
// is exactly what it must not run.
func openBudgetFor(ctx context.Context, lc *localcfg.Config) (*rtdb.Client, error) {
	// Before the database is opened, as openBudgetDB does: this door takes a
	// config rather than selecting one, so it never passes through the door
	// that carries the refusal, and GODEBUG=http2debug makes Go print the
	// OAuth bearer token of the person's own ADC to stderr — which the login
	// unit's log file now keeps (refuseHTTP2Debug).
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return nil, err
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		// The caller gets no client, so this one goes back: this door opens one
		// per project per cycle for the supervisor, and a refused check that
		// repeated every interval must not leave a client behind each time.
		db.Close()
		return nil, err
	}
	return db, nil
}

// budgetDBFor is openBudgetDB's second half, for a config already selected.
//
// D1541's fence is applied here as it is in openCloudFor, and for the same
// reason: the budget database is the project's own store — its caps, its
// counters, its kill switch, its orchestrator and its pairing record — so a
// command that writes into it and is not managed-refused must not reach a
// client at all. An exempt command is answered without a read
// (requireManaged), which is what makes this safe to ask at a seam the
// read-only commands open too.
func budgetDBFor(ctx context.Context, lc *localcfg.Config) (*localcfg.Config, *rtdb.Client, error) {
	if err := checkSignIn(ctx, lc); err != nil {
		return nil, nil, err
	}
	if err := requireManaged(ctx, managedCommandFrom(ctx), lc); err != nil {
		return nil, nil, err
	}
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return nil, nil, userErr("project %s has no Firebase budget backend (budget.rtdb_url is not set in its project config): an operator runs fugaro update --firebase-project %s --name %s", lc.Name, firebaseProjectIDWord(lc.GCPProject), lc.Name)
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return nil, nil, err
	}
	return lc, db, nil
}

// newBudgetClient is the client of the budget database at url, acting as the
// person (googlecred, with the budget scopes); noAuth (fakes only) sends no
// credentials. The URL is validated first.
func newBudgetClient(ctx context.Context, url string, noAuth bool) (*rtdb.Client, error) {
	if err := rtdb.ValidateURL(url, noAuth); err != nil {
		return nil, userErr("budget.rtdb_url: %v", err)
	}
	auth := rtdb.Auth{IDToken: func() string { return "" }}
	if !noAuth {
		ts, err := googlecred.TokenSource(ctx, url, budgetScopes...)
		if err != nil {
			return nil, userErr("no Google credentials to reach the budget database: run gcloud auth application-default login (%v)", err)
		}
		auth = rtdb.Auth{Source: ts}
	}
	var opts []rtdb.Option
	if isUpdateRun(ctx) {
		opts = append(opts, rtdb.WithHTTPClient(&http.Client{Transport: &gcp.RetryTransport{Base: budgetTransport, NoWait: noAuth}}))
	} else if budgetTransport != nil {
		opts = append(opts, rtdb.WithHTTPClient(&http.Client{Transport: budgetTransport}))
	}
	db, err := rtdb.New(url, auth, opts...)
	if err != nil {
		return nil, userErr("budget.rtdb_url: %v", err)
	}
	return db, nil
}

// locateRun resolves "<slug>/<run-id>" or a bare run ID to a run in the
// bucket. A malformed reference, an unknown run or an ambiguous bare ID is
// a user error; anything else is remote.
func locateRun(ctx context.Context, env *cloudEnv, ref string) (slug, runID string, err error) {
	if strings.Contains(ref, "/") {
		if _, _, err := parseRunRef(ref); err != nil {
			return "", "", err
		}
	} else if _, err := runstore.RunTime(ref); err != nil {
		return "", "", userErr("%q is neither <repo-slug>/<run-id> nor a run ID", ref)
	}
	slug, runID, err = runstore.Locate(ctx, env.bucket.Bucket, ref)
	switch {
	case errors.Is(err, runstore.ErrNotFound), errors.Is(err, runstore.ErrAmbiguous):
		return "", "", userErr("%v", err)
	case err != nil:
		return "", "", remote(err)
	}
	return slug, runID, nil
}

// resolveRunOptions are the streams and the switches one run lookup is given.
// locateRun has none of them: it takes one reference and answers it or refuses
// it, which is all `run --retry` wants.
type resolveRunOptions struct {
	// in and out are the command's own streams: an ending that names several
	// runs is asked about on in and its candidates are written to out (D1700).
	in  io.Reader
	out io.Writer
	// errOut takes the lookup's notes (the unreadable feed, F6); nil is
	// os.Stderr, as cloudOptions.stderr's nil is.
	errOut io.Writer
	// asJSON is the command's --json: a machine reading is never asked to
	// choose, whatever the streams are.
	asJSON bool
	// noAsk refuses a name that matches several runs instead of asking which
	// one is meant, whatever the streams are: `resume` asks for nothing and
	// waits on no input (the no-prompt policy), so the numbered pick list that
	// a person's terminal otherwise gets is never offered here.
	noAsk bool
	// activeOnly is `cancel`'s list-only reading (D1710): the candidates are
	// the runs of the live feed alone — the seven-day window is not consulted —
	// and the answer is the list, never a run, so the command that stops a run
	// is only ever given one a person named in full.
	activeOnly bool
}

// resolveRunOpts is the lookup a command's own streams give it: the stdin a
// person answers the pick list on, the stdout that list is written to, the
// stderr the lookup's notes go to, and the command's --json, which is never
// asked to choose whatever the streams are (D1700).
func resolveRunOpts(cmd *cobra.Command, asJSON bool) resolveRunOptions {
	return resolveRunOptions{in: cmd.InOrStdin(), out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr(), asJSON: asJSON}
}

// notes is where the lookup's notes go.
func (o resolveRunOptions) notes() io.Writer {
	if o.errOut != nil {
		return o.errOut
	}
	return os.Stderr
}

// resolveRun is what a command that takes a run by name takes: a full run ID or
// <slug>/<run-id> behaves exactly as locateRun does, and an ending — the last
// task.MinEnding or more characters of a run ID, the form every surface shows a
// run in (D1701) — resolves against the runs that are active now and the runs
// of the last lsDefaultDays (D1702), never guessed at.
//
// An ending that names more than one run is answered one of two ways (D1700).
// At a person's terminal it is the numbered list and one question; anywhere
// else — a pipe, a script, --json, an agent's session — it is a user error that
// shows the same candidates and the endings that tell them apart, so nothing
// that cannot answer is handed a run it did not choose. An ending that names
// none is D1709's refusal, whose way out is the full ID.
//
// activeOnly is the option the commands that act on the answer set: `cancel`
// and `tell` take it, so an ending is read against the active runs alone and
// the answer is the list of them rather than a run. The command that stops a
// run is then only ever given a run a person named in full, and so is the one
// that steers a going run: what an ending gets back is the full IDs to paste
// (D1710).
func resolveRun(ctx context.Context, env *cloudEnv, ref string, o resolveRunOptions) (slug, runID string, err error) {
	// A full ID and <slug>/<run-id> are locateRun's, refusals included: this
	// adds endings to what a command accepts and changes nothing about what it
	// accepts already.
	if _, err := runstore.RunTime(ref); strings.Contains(ref, "/") || err == nil {
		return locateRun(ctx, env, ref)
	}
	// The minimum is checked here as well as in the resolver, because the
	// active-only reading below does not go through it, and "3bb" must be
	// refused in both (D1701).
	if n := utf8.RuneCountInString(ref); n < task.MinEnding {
		return "", "", userErr("%q is %d characters; an ending needs at least %d, the shortest form a run is shown in", ref, n, task.MinEnding)
	}
	if o.activeOnly {
		refs, err := env.activeRuns(ctx, ref)
		if err != nil {
			// There is no window to fall back to here, so the read's own error
			// is the answer: a lookup that cannot see the live runs does not
			// know whether this ending names one, and a command that stops runs
			// must not be told it names none (F6). dbErr names the role a
			// person lacks; anything else is remote.
			return "", "", err
		}
		if len(refs) == 0 {
			return "", "", userErr("no active run ending %q; pass the full run ID", ref)
		}
		matches := make([]runstore.Match, 0, len(refs))
		for _, r := range refs {
			matches = append(matches, runstore.Match{Slug: r.Slug, RunID: r.RunID, Active: true})
		}
		// The resolver's own order for the window's matches — newest first,
		// then by ID — so the two lists read the same way.
		slices.SortFunc(matches, func(a, b runstore.Match) int {
			if c := strings.Compare(b.RunID, a.RunID); c != 0 {
				return c
			}
			return strings.Compare(b.Slug, a.Slug)
		})
		cands := env.runCandidates(ctx, matches)
		// The list is part of the refusal and not a write to o.out: a
		// command's stdout is its document when --json is set, so `cancel
		// --json <ending>` must leave it empty. endingRefusal carries its
		// own candidates the same way (D1700).
		return "", "", userErr("%q names %d active runs:\n%spass one of the full run IDs above", ref, len(cands), fullRows(cands))
	}

	// The feed is read once per lookup and only for an ending: a full ID never
	// opens the database. Its failure is remembered rather than returned, so
	// the lookup can fall back to the window and say which answer this is.
	since := lsNow().UTC().Add(-lsDefaultWindow)
	var feedErr error
	active := func(ctx context.Context) ([]task.Ref, error) {
		refs, err := env.activeRuns(ctx, ref)
		feedErr = err
		return refs, err
	}
	matches, err := runstore.ResolveEnding(ctx, env.bucket.Bucket, active, ref, since)
	if feedErr != nil {
		fmt.Fprintf(o.notes(), "warning: could not read the active runs (%s); looking among the runs in the bucket only\n", oneLine(feedErr.Error()))
		matches, err = runstore.ResolveEnding(ctx, env.bucket.Bucket, nil, ref, since)
	}
	if errors.Is(err, runstore.ErrNotFound) {
		// The window is `runs ls`'s seven days; the bucket keeps a run for
		// runs_days (90). An ending older than the window is still an ending
		// of a run the bucket holds — and the short form is what every
		// message that hands one over prints (`fugaro logs <ending>`, `fugaro
		// artifacts ls <ending>`, `fugaro diagnose <ending>`), so a report or
		// a PR from a month ago names its run again. One more listing, on the
		// miss alone: D1702's own "widen on a miss: a second slower listing,
		// one more rule", which leaves the lookup of a recent run as cheap as
		// it was.
		//
		// The feed is not asked again: it was read above, and every run it
		// confirmed is one this listing finds (a run ID with its task.json in
		// the bucket), whether it is still active or not.
		matches, err = runstore.ResolveEnding(ctx, env.bucket.Bucket, nil, ref, time.Time{})
	}
	switch {
	case errors.Is(err, runstore.ErrTooShort):
		// Unreachable while the two minimums agree (the check above is the
		// resolver's own): kept so that a resolver that ever widened its rule
		// is still refused as the user error it is rather than as remote.
		return "", "", userErr("%v", err)
	case errors.Is(err, runstore.ErrNotFound):
		return "", "", userErr("no run ending %q among the active runs or the runs the bucket still holds; pass the full ID", ref)
	case err != nil && !errors.Is(err, runstore.ErrAmbiguous):
		return "", "", remote(err)
	}
	if len(matches) == 1 {
		return matches[0].Slug, matches[0].RunID, nil
	}
	cands := env.runCandidates(ctx, matches)
	if term := stdinIsTerminal(o.in); !o.noAsk && !o.asJSON && term && writerIsTerminal(o.out) && agentMarker(os.Getenv, term) == "" {
		return o.pickRun(ref, cands)
	}
	return "", "", endingRefusal(ref, cands)
}

// activeRuns is the live feed of the project's budget database: the runs the
// registry holds right now whose IDs end with ending, each one confirmed
// against the bucket. It is one read of /agents, the node `budget show` already
// counts the project's running runs with.
//
// Nothing in the feed is believed. The node is one the job account writes and
// every run writes its own entry, so an entry is a claim about a run and not a
// run, and it is confirmed the way every other reference is — a valid run ID
// with a task.json behind it (F6, runstore.Locate). An entry that does not
// confirm is dropped rather than refused: the ending may name a real run, and a
// lookup that failed on a stale key would refuse to find it.
func (env *cloudEnv) activeRuns(ctx context.Context, ending string) ([]task.Ref, error) {
	_, db, err := budgetDBFor(ctx, env.lc)
	if err != nil {
		return nil, err
	}
	agents := map[string]map[string]budget.AgentEntry{}
	if _, err := db.Get(ctx, "agents", &agents); err != nil {
		return nil, dbErr(env.lc, err, false)
	}
	var out []task.Ref
	for key, runs := range agents {
		slug, err := budget.Unkey(key)
		if err != nil {
			continue // a key that is not a slug names no run, and this node is job-writable
		}
		for runID := range runs {
			// The ending is filtered here rather than left to the resolver
			// only because the bucket confirmation below is per candidate: the
			// feed of a busy installation holds far more runs than any one
			// lookup matches.
			if !task.EndsWith(runID, ending) {
				continue
			}
			if _, _, err := runstore.Locate(ctx, env.bucket.Bucket, slug+"/"+runID); err != nil {
				continue
			}
			out = append(out, task.Ref{Slug: slug, RunID: runID})
		}
	}
	return out, nil
}

// runCandidate is one run a lookup may offer: what both answers show about it.
// Every fact comes from the run's own objects — the title from task.json, the
// status and the start from result.json — and the ending is SR1's rule over the
// candidates as the set they are shown in (D1706), so two runs sharing four
// characters are listed under endings that tell them apart.
type runCandidate struct {
	slug, runID string
	ending      string
	title       string
	status      string
	started     time.Time
}

// runCandidates reads those facts for each of a lookup's matches. A run the
// feed holds and whose record is not there yet is running — that is what the
// feed means — and a run of the window with no record has recorded nothing to
// show.
func (env *cloudEnv) runCandidates(ctx context.Context, matches []runstore.Match) []runCandidate {
	refs := make([]task.Ref, 0, len(matches))
	for _, m := range matches {
		refs = append(refs, task.Ref{Slug: m.Slug, RunID: m.RunID})
	}
	endings := task.DisplayRuns(refs)
	cands := make([]runCandidate, 0, len(matches))
	for i, m := range matches {
		c := runCandidate{slug: m.Slug, runID: m.RunID, ending: endings[refs[i]], title: "-", status: "-"}
		if started, err := runstore.RunTime(m.RunID); err == nil {
			c.started = started
		}
		s := runstore.Open(env.bucket.Bucket, m.Slug, m.RunID)
		if spec, err := s.ReadTask(ctx); err == nil && spec.Title != "" {
			c.title = cellOneLine(spec.Title)
		}
		if rec, err := s.ReadRecord(ctx); err == nil {
			c.status = cellOneLine(string(rec.Status))
			if !rec.StartedAt.IsZero() {
				c.started = rec.StartedAt
			}
		} else if m.Active {
			c.status = string(runstore.StatusRunning)
		}
		cands = append(cands, c)
	}
	return cands
}

// endingRows is the candidates as both answers show them, numbered: the
// repository and the ending that names the run, the status, when it started and
// the run's own title.
func endingRows(cands []runCandidate) string {
	var b strings.Builder
	for i, c := range cands {
		fmt.Fprintf(&b, "  %d) %s/%s  %s  %s  %s\n", i+1, c.slug, c.ending,
			c.status, c.started.UTC().Format("2006-01-02 15:04Z"), c.title)
	}
	return b.String()
}

// fullRows is the same candidates as `cancel` offers them (D1710): the full run
// ID to pass and the title, because what a person acts on is a run named
// exactly and the ending is not one.
func fullRows(cands []runCandidate) string {
	var b strings.Builder
	for _, c := range cands {
		fmt.Fprintf(&b, "  %s/%s  %s\n", c.slug, c.runID, c.title)
	}
	return b.String()
}

// endingRefusal is the answer to an ending away from a person's terminal: the
// candidates a pick list would show, and the two ways to name one of them
// exactly (D1700).
func endingRefusal(ref string, cands []runCandidate) error {
	return userErr("%q names %d runs:\n%spass a longer ending or the full run ID", ref, len(cands), endingRows(cands))
}

// pickRun asks which of an ending's candidates is the run meant, at a person's
// terminal (D1700). The list and the question go to out, the answer is one line
// from in, and every line of the list names a run this lookup found.
//
// It is not a confirmation of a write: what it answers is which of several runs
// a name means, and no command that would act on the answer is ever given one
// (D1710). An empty answer, or a line that is not one of the numbers, changes
// nothing and names the way to say the run exactly instead.
func (o resolveRunOptions) pickRun(ref string, cands []runCandidate) (string, string, error) {
	fmt.Fprintf(o.out, "%q names %d runs:\n%s", ref, len(cands), endingRows(cands))
	fmt.Fprintf(o.out, "which run? [1-%d] ", len(cands))
	line, err := readConfirmLine(o.in)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", "", remote(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(cands) {
		return "", "", userErr("%q is not one of the %d runs listed; pass a longer ending or the full run ID", oneLine(strings.TrimSpace(line)), len(cands))
	}
	c := cands[n-1]
	return c.slug, c.runID, nil
}

// checkExecutionName refuses an execution name the selected backend's codec does
// not parse in the configured region, and names the region it is in when that
// is the mismatch. It reads nothing.
func (e *cloudEnv) checkExecutionName(name string) error {
	if _, ok := localMachine(e, name); ok {
		return nil
	}
	// The name is parsed by the codec of the backend this command selected,
	// never by Cloud Run's own: the two backends spell a run's identity
	// differently (eight fields with an execution in them against six with
	// none), so a project whose backend is not Cloud Run would otherwise be
	// checked against the wrong shape (design compute-backend.md §2.5, §8.1
	// Task 8, C12). This is ParseInRegion rather than ValidateRun: the job
	// binding a name would need is the run's own, and it is checked below by
	// gcp.CheckRunExecution, which reads the FUGARO_RUN the execution itself
	// reports (internal/backend/codec.go's ValidateRun has no production
	// caller for that reason).
	if _, err := e.be.Codec().ParseInRegion(name, e.lc.Region); err != nil {
		var wr *backend.WrongRegionError
		if errors.As(err, &wr) {
			return fmt.Errorf("the run's execution is in region %s, not %s; pass --region %s to follow it", wr.Region, wr.Want, wr.Region)
		}
		return err
	}
	return nil
}

// checkExecution refuses name, an execution name read from the bucket
// objects of run slug/<runID>, unless it is that run's own execution: the
// FUGARO_RUN the execution itself reports is the run's (gcp.CheckRunExecution).
//
// What it used to bind the two by was the execution's job
// (JobName(slug, spec.Workflow)). Under the
// project-centric model one job is shared by every repository admitted to a
// profile (design §4.1), so the job says nothing about which run an
// execution is: two runs of one job — two --run-id repeats, or two
// repositories on one profile — would each be followable by the other's
// objects, and the run's service account can write its own (plan task 3.4
// step 2).
//
// The name is checked first, on its own, because it needs no request and
// because a name in another region must be refused with the region to pass
// (--region) rather than as a missing execution. x is the execution, when the
// caller already has it (a listing's own entry), and nil makes this read it
// back; an execution the backend does not have is not a refusal, since a run
// whose execution has been deleted (Cloud Run keeps them 30 days) can be
// neither followed nor made to act on anyone else's — cancel's own tolerance
// of a vanished execution depends on it. What comes back is that execution,
// nil when there is none, so a caller that needs it (ls) does not read it
// twice.
//
// The task.json is not read at all: the run the execution must be is the one
// the caller asked about, which the caller knows from the reference it
// resolved (and not from an object the run itself can write).
func (e *cloudEnv) checkExecution(ctx context.Context, x *backend.Execution, name, slug, runID string) (*backend.Execution, error) {
	if err := e.checkExecutionName(name); err != nil {
		return nil, err
	}
	if x == nil {
		// Another machine's local run cannot be read, and nothing here acts by it.
		if m, ok := localMachine(e, name); ok && m != localMachineName() {
			return nil, nil
		}
		got, err := e.backendFor(name).Execution(ctx, name)
		switch {
		case errors.Is(err, backend.ErrNotFound):
			return nil, nil
		case err != nil:
			return nil, e.tagCompute(err)
		}
		x = &got
	}
	if err := gcp.CheckRunExecution(*x, slug, runID); err != nil {
		return nil, err
	}
	return x, nil
}

// repoJobVariant is the variant a per-repository job's name and label are
// derived from: the workflow itself. The job model gives a per-repository job
// no account segment — the Claude account a run uses is its identity, served
// by the credentials service and never a job axis (docs/job-model/spec.md item
// 4, JX6) — so the variant is the workflow.
//
// It refuses instead of building a name from a workflow that is no job name:
// unlike OAuthToken (config.ClaudeAccountNameRE, enforced by task.Spec.Validate
// on every task.Parse), task.Spec's Workflow field is never shape-checked.
// config.WorkflowNameRE only constrains fugaro.yaml's own workflow: keys, not
// what reaches task.Spec.Workflow, which an unvalidated --workflow flag, a
// stored task a different process wrote, or bucket data a launcher wrote
// directly, can all carry unchanged. Every caller — the launch path (run.go),
// the asked window and job name (launch_budget.go) and the Bitbucket-direct
// check (doctor_brokering.go) — must treat "not a workflow name" as "no job
// can be derived from it", never as a reason to crash.
//
// Both backends name a run's per-repository job and label it with this same
// string -- Batch's job id is `fugaro-<slug>-<variant>-<hash>` (batch.JobID)
// and its labels carry the variant as gcp.LabelWorkflow (batch.Labels) -- so
// the one derivation is this function's.
func repoJobVariant(workflow string) (variant string, ok bool) {
	return workflow, config.WorkflowNameRE.MatchString(workflow)
}

// parseRunRef is runstore.ParseRef, with a bad reference as a user error.
// ParseRef takes only task.Slug's alphabet, so "." and "..", which
// path.Join would resolve outside runs/, never parse.
func parseRunRef(ref string) (slug, runID string, err error) {
	slug, runID, err = runstore.ParseRef(ref)
	if err != nil {
		return "", "", userErr("%v", err)
	}
	return slug, runID, nil
}

// localRepo is the local config's entry for repo, matched in canonical form
// (localcfg.Config.RepoFor, which `fugaro config list --json` reads its
// base_branch column through for the same rows: the branch that document shows
// has to be the branch this launch is cut from).
func (e *cloudEnv) localRepo(repo string) (localcfg.Repo, bool) {
	return e.lc.RepoFor(repo)
}

// localRepoProvider is the git provider kind the local config's entry for
// repo names, and "" when it names none or has no entry for repo.
//
// It is the half of repoProvider and repoSlug that needs no checkout, which
// is what a caller deciding anything *because* there is no checkout must read:
// the checkout's own fugaro.yaml is not there to fill a gap in, and reading it
// through repoProvider's fallback would dereference a nil *config.Config for a
// repository the local config does not name (reconciliation F3).
func (e *cloudEnv) localRepoProvider(repo string) string {
	if r, ok := e.localRepo(repo); ok {
		return r.Provider
	}
	return ""
}

// providerFix is what supplies the provider of a repository that has none:
// an entry, when the config has none for it, and the entry's provider when it
// has one with no provider.
func (e *cloudEnv) providerFix(repo string) string {
	if _, ok := e.localRepo(repo); !ok {
		return "it is not in the local config, add it with fugaro project repos add"
	}
	return "set provider in its repos entry of the local config"
}

// repoSlug is repo's storage slug. Its git provider kind comes from the
// local config's entry for repo and from the checkout's fugaro.yaml (only
// when the checkout's origin is repo; see checkoutOf). Either may be
// missing, but when both are set they must agree: the slug depends on it.
// It never comes from the origin host.
// ctx is the one checkout reads with.
func (e *cloudEnv) repoSlug(ctx context.Context, repo string, checkout func() *config.Config) (string, error) {
	local := e.localRepoProvider(repo)
	fromCheckout := ""
	if c := checkout(); c != nil {
		fromCheckout = c.Git.Provider
	}
	provider := local
	switch {
	case local != "" && fromCheckout != "" && local != fromCheckout:
		return "", userErr("the local config says %s is on %s, but this checkout's fugaro.yaml says %s; make them agree", repo, local, fromCheckout)
	case local == "":
		provider = fromCheckout
	}
	if provider == "" {
		return "", noProvider(ctx, repo, "cannot tell the git provider of %s: %s, or run from its checkout", repo, e.providerFix(repo))
	}
	slug, err := task.Slug(provider, repo)
	if err != nil {
		return "", userErr("%v", err)
	}
	return slug, nil
}

// noProvider refuses a repository whose git provider nothing names: with the
// problem that left its checkout unread, else with the caller's sentence.
func noProvider(ctx context.Context, repo, format string, args ...any) error {
	_, ps := checkoutParse(ctx, repo)
	if p, ok := layerProblemOf(ps); ok {
		return userErr("%s", p)
	}
	if len(ps) > 0 {
		return userErr("this checkout's fugaro.yaml does not parse: %s", ps[0])
	}
	return userErr(format, args...)
}

// originRepo is owner/name of the checkout's origin remote.
func originRepo(ctx context.Context) (string, error) {
	out, err := gitCmd(ctx, ".", "remote", "get-url", "origin").Output()
	if err != nil {
		return "", userErr("no --repo, and no origin remote here to take it from")
	}
	origin := strings.TrimSpace(string(out))
	repo, ok := repoFromOrigin(origin)
	if !ok {
		return "", userErr("origin %s does not name owner/name; pass --repo", gcp.RedactURL(image.HTTPSOrigin(origin)))
	}
	return repo, nil
}

// repoFromOrigin is the owner/name an origin remote URL (https, ssh or
// scp-like) names: the one rule for run, ls, secrets, image build and
// init. A nested path (group/subgroup/name) is not owner/name.
func repoFromOrigin(origin string) (string, bool) {
	u, err := url.Parse(image.HTTPSOrigin(origin))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", false
	}
	repo := strings.TrimSuffix(strings.Trim(u.Path, "/"), ".git")
	if _, _, ok := gitprov.SplitRepo(repo); !ok {
		return "", false
	}
	return repo, true
}

// checkoutConfig is the fugaro.yaml of the checkout in the working
// directory, when that checkout's origin is repo. Anything else (no
// checkout, another repository, no or an unparseable fugaro.yaml) is nil:
// the caller then asks for the flag it was after.
func checkoutConfig(ctx context.Context, repo string) *config.Config {
	cfg, _ := checkoutParse(ctx, repo)
	return cfg
}

// noCheckoutKey is the context key withoutCheckout installs.
type noCheckoutKey struct{}

// withoutCheckout is the resolution a caller has no checkout for: the
// daemon's launches (orchestrator_launcher), which resolve a plan for an
// item's repository while running in whatever directory its unit was started
// in — the operator's own checkout of that repository, of something else, or
// of nothing at all.
//
// It is installed once, by Launch, and it has to cover the whole launch: every
// read of the working directory's checkout on that path goes through
// checkoutRoot — the plan's ref and file (run_ref.go, run.go), the project
// layer (run_layer.go), the gates, the job a clone workflow selects
// (project_job.go), the docker tag's rule (catalogDockerAsk) and the
// credentials-service pair (launchFileConfig) — so a switch around part of it
// is a launch whose pieces disagree: gates that judged the repository with no
// checkout, deciding on the job and the rules of the checkout the directory
// happened to hold. Marked whole, the launch is the one `fugaro run` makes from
// outside a checkout: the ref is the base branch the layers resolve, the
// workflow and the recipe come from the local config and the catalog, and what
// cannot be answered without a checkout is refused rather than guessed
// (project_job.go's profiles refusal).
//
// What a daemon must never do is take the branch a person left checked out as
// the ref of an approved item: that ref is not what the approval's digest
// covers, and it moves under the daemon when the person switches branches.
func withoutCheckout(ctx context.Context) context.Context {
	return context.WithValue(ctx, noCheckoutKey{}, true)
}

// checkoutless reports whether ctx carries withoutCheckout.
func checkoutless(ctx context.Context) bool {
	on, _ := ctx.Value(noCheckoutKey{}).(bool)
	return on
}

// checkoutRoot is the working directory's checkout root when its origin is
// repo, and "" otherwise. It is "" for every resolution marked withoutCheckout
// as well: such a caller has no checkout to read, whatever directory it is in.
func checkoutRoot(ctx context.Context, repo string) string {
	if checkoutless(ctx) {
		return ""
	}
	origin, err := originRepo(ctx)
	if err != nil {
		return ""
	}
	a, err1 := task.CanonicalRepo(origin)
	b, err2 := task.CanonicalRepo(repo)
	if err1 != nil || err2 != nil || a != b {
		return ""
	}
	out, err := gitCmd(ctx, ".", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// checkoutParseCacheKey is the context key withCheckoutParseCache installs.
type checkoutParseCacheKey struct{}

// checkoutParseResult is what checkoutParse returns, cached whole: a nil
// cfg with no problems means "no such checkout or file", which is worth
// remembering too (a repeat of the same failed git/file lookup).
type checkoutParseResult struct {
	cfg      *config.Config
	problems []config.Problem
}

// checkoutParseCache memoizes two distinct reads of a checkout's
// fugaro.yaml by root, for one command invocation: the working tree's
// (checkoutParse, below) and the default branch's, read from git
// (defaultBranchParse, init_repo_target.go) — different bytes at the same
// root, so they get separate maps and never share a key. A third map,
// layer, is keyed the same way and shared with run.go's embedProjectLayer
// (Task 11): whichever of the two resolves the checkout's project layer
// first in a command leaves it here for the other, scoped (see
// layerCacheScope) so a launch never inherits an answer that was resolved
// under a different, or absent, project selection.
//
// checkoutParse: run.go's launch path calls it (through checkoutConfig) up
// to three times for the same spec.Repo, launch_budget.go once more, and
// secrets.go a fourth time when its own first read came back nil — each
// one, uncached, re-reads fugaro.yaml from disk and resolves the project
// layer again (a bucket read, Task 10). The one thing besides root that
// could vary call to call is layerOptions, but every path through
// checkoutParse hands parseCheckoutFugaroYAML the same fixed
// layerOptions{Lenient: true}, so root alone is key enough here.
//
// defaultBranchParse: the converge reads the default branch's fugaro.yaml
// up to three times in one run (once while gathering inputs for the
// anchor hint, once more in the repository stage, once in the secrets
// stage), every time with the same selectedProjectConfig(ctx) too.
type checkoutParseCache struct {
	mu            sync.Mutex
	workingTree   map[string]checkoutParseResult
	defaultBranch map[string]defaultBranchResult
	layer         map[string]layerCacheEntry
}

// layerCacheEntry is a cached project-layer resolution together with the
// scope it was resolved under.
type layerCacheEntry struct {
	layer foundLayer
	scope layerCacheScope
}

// layerCacheScope is the part of findLayer's input, besides the checkout's
// own bytes, that decides what it does: which local project config (if
// any) is selected. findLayer's bucket URL comes from lc when lc names the
// same project and GCP project the checkout does. checkoutParse
// resolves against selectedProjectConfig(ctx) (the ambient selection: a
// committed project, FUGARO_PROJECT, FUGARO_CONFIG...); embedProjectLayer
// resolves against env.lc (the one openCloud actually selected for this
// command, which may differ: --project, --config and --gcp-project all
// select env.lc without changing what selectedProjectConfig(ctx) sees).
// Two resolutions only ever share a cache entry when their scopes are
// equal, so a launch never reuses a resolution of another bucket.
type layerCacheScope struct {
	selected         bool
	name, gcpProject string
	bucketURL        string
}

// layerScopeOf is lc's scope. No config, and one whose runs bucket is the GCP
// project's default, read the same object (findLayer), so they share the empty
// scope: a launch with no local config reads it once.
func layerScopeOf(lc *localcfg.Config) layerCacheScope {
	if lc == nil || (lc.BucketURL() == "gs://fugaro-runs-"+lc.GCPProject && projectLayerBucketNote(lc) == "" && !fakeEndpointsOnGS(lc, lc.BucketURL())) {
		return layerCacheScope{}
	}
	return layerCacheScope{selected: true, name: lc.Name, gcpProject: lc.GCPProject, bucketURL: lc.BucketURL()}
}

// withCheckoutParseCache installs an empty checkoutParseCache, root.go's
// PersistentPreRun does this once per command so every checkoutParse and
// defaultBranchParse call within the same invocation shares it; a context
// without one (a direct unit test, or any call before the command tree
// installs it) makes both work exactly as before, uncached.
func withCheckoutParseCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, checkoutParseCacheKey{},
		&checkoutParseCache{workingTree: map[string]checkoutParseResult{}, defaultBranch: map[string]defaultBranchResult{}, layer: map[string]layerCacheEntry{}})
}

// cachedProjectLayer is the project layer checkoutParse (or embedProjectLayer
// itself) already resolved for root in this command under lc's exact scope
// (layerCacheScope), if any: only ever a determinate one (never Unknown —
// see cacheProjectLayer), and only ever one resolved under the same
// project selection lc names, so reusing it is exactly as safe as lc's own
// caller resolving it fresh.
func cachedProjectLayer(ctx context.Context, root string, lc *localcfg.Config) (foundLayer, bool) {
	cache, _ := ctx.Value(checkoutParseCacheKey{}).(*checkoutParseCache)
	if cache == nil {
		return foundLayer{}, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	e, ok := cache.layer[root]
	if !ok || e.scope != layerScopeOf(lc) {
		return foundLayer{}, false
	}
	return e.layer, true
}

// cacheProjectLayer records fl as root's project layer for the rest of this
// command, scoped to lc (the project config it was resolved against), when
// fl is a determinate answer (never Unknown: a lenient caller's "could not
// tell" is never reused by a strict one). cachedProjectLayer only ever
// returns an entry whose scope matches the caller's own lc.
func cacheProjectLayer(ctx context.Context, root string, lc *localcfg.Config, fl foundLayer) {
	if fl.Unknown {
		return
	}
	cache, _ := ctx.Value(checkoutParseCacheKey{}).(*checkoutParseCache)
	if cache == nil {
		return
	}
	cache.mu.Lock()
	cache.layer[root] = layerCacheEntry{layer: fl, scope: layerScopeOf(lc)}
	cache.mu.Unlock()
}

// checkoutParse is checkoutConfig with the parse's problems: nil and no
// problems when there is no such checkout or file, nil and the problems
// when its fugaro.yaml doesn't parse.
func checkoutParse(ctx context.Context, repo string) (*config.Config, []config.Problem) {
	root := checkoutRoot(ctx, repo)
	if root == "" {
		return nil, nil
	}
	// The launch's own answer first, where this launch resolved one: a launch
	// whose working tree cannot give a fugaro.yaml is judged by the document at
	// the ref its run checks out, and every reader of that launch — the gates
	// it passed, the job it runs on, its recipe and its layer — has to see that
	// same document (withLaunchDocument). Before the cache, because a reader
	// that ran before that resolution left it holding "no document".
	if d, ok := launchDocumentOf(ctx); ok && d.root == root {
		return d.cfg, d.problems
	}
	cache, _ := ctx.Value(checkoutParseCacheKey{}).(*checkoutParseCache)
	if cache != nil {
		cache.mu.Lock()
		r, ok := cache.workingTree[root]
		cache.mu.Unlock()
		if ok {
			return r.cfg, r.problems
		}
	}
	data, err := readFugaroYAML(filepath.Join(root, "fugaro.yaml"))
	var result checkoutParseResult
	if err == nil {
		lc := selectedProjectConfig(ctx)
		rf, rerr := resolveFugaroYAML(ctx, data, lc, layerOptions{Lenient: true})
		if rerr != nil {
			result.problems = []config.Problem{{Path: layerProblemPath, Message: oneLineCLI(rerr.Error())}}
		} else {
			result.cfg, result.problems = rf.Cfg, rf.Problems
			cacheProjectLayer(ctx, root, lc, rf.Layer)
		}
	}
	if cache != nil {
		cache.mu.Lock()
		cache.workingTree[root] = result
		cache.mu.Unlock()
	}
	return result.cfg, result.problems
}

// refuseHTTP2Debug refuses to talk to Google while GODEBUG holds
// http2debug: Go then prints HTTP/2 requests, headers (the OAuth bearer
// token) and, at 2, frames of the body (a secret being stored) to stderr.
// GODEBUG is read before main runs, so it can't be unset in time; every
// command that opens the cloud refuses instead, with a fixed message.
func refuseHTTP2Debug(getenv func(string) string) error {
	if strings.Contains(getenv("GODEBUG"), "http2debug") {
		return userErr("GODEBUG sets http2debug, which makes Go print HTTP requests, credentials and secrets included, to stderr; unset it (or drop http2debug) and rerun")
	}
	return nil
}
