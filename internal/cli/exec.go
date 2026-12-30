package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/toolpath"
)

type execOptions struct {
	bucket, run, taskFile     string
	workDir, remote, stateDir string
	provider, providerState   string
	claudeBin                 string
	cancelPoll                time.Duration
	// Test hooks, hidden: the gateway's upstream (loopback only) and where
	// the managed Claude Code settings are written.
	gatewayUpstream, managedSettings string
	// identityURL, hidden, is where Identity Toolkit and Secure Token calls
	// go instead of Google's (loopback only): the budget backend's fakes.
	identityURL string
	// publish is --publish: added to the --task-file task.
	publish []string
}

// defaultExecWorkDir is where a job's container starts the runner: the base
// image's own WORKDIR, and the default of --workdir below, which is what a job
// passes when it names none (the image's CMD is a bare `fugaro exec`). The two
// are one value because a run looks for a baked checkout beside the work
// directory (internal/runner's BakedRepoRoot), and the bake step writes it
// under the image's own path (internal/imagebake's Root): a work directory
// anywhere else is a job that finds no baked checkout and clones instead, with
// every test still green. TestBakedRootIsTheJobWorkDirectorysSibling holds the
// three together, the image's Dockerfile included.
const defaultExecWorkDir = "/work/repo"

func newExecCmd() *cobra.Command {
	var o execOptions
	cmd := &cobra.Command{
		Use:    "exec",
		Short:  "Execute a run inside a Fugaro worker (the container entrypoint)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   func(cmd *cobra.Command, _ []string) error { return runExec(cmd, o) },
	}
	f := cmd.Flags()
	f.StringVar(&o.bucket, "bucket", os.Getenv("FUGARO_BUCKET"), "runs bucket URL (gs://… or file://…)")
	f.StringVar(&o.run, "run", os.Getenv("FUGARO_RUN"), "run to execute, as <repo-slug>/<run-id>")
	f.StringVar(&o.taskFile, "task-file", "", "store this task spec (path, or - for stdin) and run it; a run ID is generated if missing")
	f.StringArrayVar(&o.publish, "publish", nil, "with --task-file: publish this publication once the run is ready, or when the agent asks if the entry sets publish_at: on_request (repeatable)")
	f.StringVar(&o.workDir, "workdir", defaultExecWorkDir, "repository checkout; it is force-reset to the task's ref and untracked files are removed (ignored ones are kept)")
	// The default is the job's own FUGARO_REMOTE (infra.RemoteEnv), which a
	// checkout: clone workflow's job carries and a baked one does not: the
	// repository has to reach a clone job from its environment, since its
	// image holds no checkout and nothing else on Cloud Run names one.
	f.StringVar(&o.remote, "remote", os.Getenv("FUGARO_REMOTE"), "clone this remote when --workdir has no checkout (default: $FUGARO_REMOTE)")
	f.StringVar(&o.stateDir, "state-dir", "/work/state", "run state directory, outside the checkout; created if absent, and only Fugaro's own entries in it (verify/, workflow.json, pr.md) are replaced")
	f.StringVar(&o.provider, "provider", os.Getenv("FUGARO_GIT_PROVIDER"), `git provider: github or bitbucket to open it before fugaro.yaml is read (it must match git.provider), or "fake" for the file-backed test provider; empty lets the origin URL's host, then git.provider, decide`)
	f.StringVar(&o.providerState, "provider-state", "", "state file for --provider fake")
	f.StringVar(&o.claudeBin, "claude", "claude", "claude binary")
	f.DurationVar(&o.cancelPoll, "cancel-poll", 30*time.Second, "how often to check for a cancel request")
	f.StringVar(&o.gatewayUpstream, "gateway-upstream", "", "tests only: send the budget gateway's calls to http://127.0.0.1:<port> instead of the model API")
	f.StringVar(&o.managedSettings, "managed-settings", os.Getenv("FUGARO_MANAGED_SETTINGS"), "tests only: where to write Claude Code's managed settings (needs a loopback upstream)")
	f.StringVar(&o.identityURL, "budget-identity-url", "", "tests only: send the budget backend's Firebase Auth calls to http://127.0.0.1:<port>")
	for _, name := range []string{"gateway-upstream", "managed-settings", "budget-identity-url"} {
		_ = f.MarkHidden(name)
	}
	return cmd
}

func runExec(cmd *cobra.Command, o execOptions) error {
	ctx := cmd.Context()
	// The runner talks to Google too (the bucket, the metadata server), so
	// it refuses http2debug as every cloud command does: Go would log its
	// bearer tokens.
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	if o.bucket == "" {
		return errors.New("--bucket (or FUGARO_BUCKET) is required")
	}
	// The budget, parsed once; a malformed one reaches the runner, which
	// reports it as the run's infra_error after claiming the record.
	spend, spendErr := runner.SpendFromEnv(os.LookupEnv)
	providers, provErr := runner.ProvidersFromEnv(os.LookupEnv)
	if spendErr == nil {
		spendErr = provErr
	}
	// Where this process runs, resolved once and read by every check below.
	platform := execPlatform(o, os.Getenv)
	// The budget backend (the project's Firebase database): a local run may
	// point it at a loopback database, a cloud run never.
	// The hidden --budget-identity-url, which only a loopback address passes
	// (checkTestHooks), already moves the backend's auth to a fake, so a
	// loopback database goes with it: a Cloud Run execution of a test rig has
	// nowhere else to reach one.
	be, beErr := runner.BackendFromEnv(os.LookupEnv, platform.Local() || loopbackUpstream(o.identityURL))
	if o.identityURL != "" {
		be.Tune = func(c *budget.Config) { c.IdentityURL, c.SecureTokenURL = o.identityURL, o.identityURL }
	}
	if err := checkTestHooks(o); err != nil {
		return err
	}
	if len(o.publish) > 0 && o.taskFile == "" {
		return userErr("--publish needs --task-file: a stored run keeps the list it was launched with")
	}
	if o.taskFile != "" && o.run != "" {
		return errors.New("--task-file and --run (or FUGARO_RUN) are mutually exclusive; pass exactly one")
	}
	env := os.Environ()
	// The run's logger needs the run ID, known only once the task is read,
	// but the provider options are checked before anything is written.
	// Adapter warnings (such as Bitbucket's unsupported labels) come
	// later, once the run is under way, so they go to the logger then.
	var log *slog.Logger
	warn := func(msg string) {
		if log != nil {
			log.Warn(msg)
		}
	}
	providerKind, openProvider, err := providerOptions(o, env, warn)
	if err != nil {
		return err
	}
	// On Cloud Run the job's own names come first: a job set up before M9a
	// fails here, cleanly, before anything compares its old FUGARO_PROJECT
	// (a GCP ID) with a project name.
	if err := refuseOldJobEnv(ctx, cmd, o, platform, os.Getenv, time.Now); err != nil {
		return err
	}
	// The canonical execution name of the run this process is; "" for a
	// local run and for a platform no backend claims.
	execName, err := platform.ExecutionFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	if execName != "" && o.taskFile != "" {
		// --task-file writes task.json before the runner can tell a
		// duplicate execution apart; Cloud Run launches name the run.
		return errors.New("--task-file is for local runs; on Cloud Run the run comes from FUGARO_RUN (or --run)")
	}
	// The run's own names are read before the bucket is opened, and not out
	// of it: a profile job holds no bucket grant, so the bucket is opened on
	// the identity this run claims and the token that identity is answered
	// (RS4, F18), and what the store would have said is known first. A ref
	// is a string, so nothing here reads the runs bucket.
	var slug, runID string
	if o.taskFile == "" {
		if slug, runID, err = runstore.ParseRef(o.run); err != nil {
			return err
		}
		// The run's logger exists before the bucket for the same reason:
		// the claim, the exchange and the storage-token ask all happen in
		// OpenRunBucket, and what they have to say are the run's first
		// lines.
		log = runner.NewLogger(cmd.ErrOrStderr(), "run_id", runID, "repo", slug)
	}
	var bucket *blobx.Bucket
	// claimed is the identity the bucket was opened on, when this launch left
	// one to claim: the run claims its ticket once, here, and the runner takes
	// the same identity rather than claiming it again (LM2).
	var claimed, claimNonce, cacheRoot string
	if o.taskFile != "" {
		// A local run: no launch asked an issuer for this process's
		// identity, so there is nothing to claim and the bucket opens on
		// the credentials this invocation holds.
		bucket, err = blobx.Open(ctx, o.bucket)
	} else {
		bucket, claimed, err = runner.OpenRunBucket(ctx, runner.RunBucketConfig{
			URL: o.bucket, Slug: slug, RunID: runID,
			Backend: be, Env: env, Execution: execName, Log: log, Claimed: &claimed, Nonce: &claimNonce, CacheRoot: &cacheRoot,
			// When this process is the one an upgrade re-exec'd, the claim
			// it makes is the second of the run: the marker is what tells a
			// refusal of it (its own pre-exec claim) from a lost race.
			UpgradedDir: os.Getenv(selfupgrade.EnvDir),
		})
	}
	if err != nil {
		return err
	}
	defer bucket.Close()

	if o.taskFile != "" {
		spec, err := readTaskFile(o.taskFile, cmd.InOrStdin())
		if err != nil {
			return err
		}
		// The provider kind is part of the slug. It comes only from
		// --provider (or FUGARO_GIT_PROVIDER), never from the origin host:
		// on Cloud Run the slug arrives whole in FUGARO_RUN instead.
		if o.provider == "" {
			return errors.New("--task-file needs --provider (or FUGARO_GIT_PROVIDER): the provider kind is part of the repository's storage slug")
		}
		if slug, err = task.Slug(o.provider, spec.Repo); err != nil {
			return fmt.Errorf("task file: %w", err)
		}
		if len(o.publish) > 0 {
			spec.Publish = o.publish
			if err := spec.Validate(); err != nil {
				return userErr("%v", err)
			}
			if err := checkPublish(spec, nil); err != nil {
				return err
			}
		}
		runID = spec.RunID
		if err := runstore.Open(bucket.Bucket, slug, runID).WriteTask(ctx, spec); err != nil {
			return fmt.Errorf("writing task file: %w", err)
		}
	}
	store := runstore.Open(bucket.Bucket, slug, runID)
	if log == nil {
		log = runner.NewLogger(cmd.ErrOrStderr(), "run_id", runID, "repo", slug)
	}
	// A task a newer launcher stamped upgrades this runner before it does
	// anything else (spec §6, D3441). Nothing below this line runs in the
	// process when it upgrades: the installed binary is re-exec'd, and the
	// strict read of the task the runner makes is the stamped release's own.
	if err := upgradeToStamp(ctx, cmd, store, runID, platform, log, claimNonce); err != nil {
		return err
	}

	workDir, err := filepath.Abs(o.workDir)
	if err != nil {
		return fmt.Errorf("resolving --workdir %q: %w", o.workDir, err)
	}
	stateDir, err := filepath.Abs(o.stateDir)
	if err != nil {
		return fmt.Errorf("resolving --state-dir %q: %w", o.stateDir, err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding the fugaro executable: %w", err)
	}
	// The claude the image carries is the one the image was built with, which
	// a Fugaro release that pins a newer one leaves behind (D3466). The
	// release's own is fetched here, before any stage runs.
	// In a job image that keeps its tools root-owned, the runner starts its
	// own only from there (#6464).
	if platform.InCloud() && !toolpath.Enforce() {
		log.Info("tools: this image predates the tool location check; fugaro update rebuilds it")
	}
	claudeBin, err := toolpath.Look(o.claudeBin)
	if err != nil {
		return recordExecFailure(ctx, cmd, store, runID, err.Error(), time.Now)
	}
	claude, err := upgradeClaude(ctx, cmd, store, runID, claudeBin, platform, log)
	if err != nil {
		return err
	}
	// The release's install is named outright: a stage with no fence resolves
	// a bare name on the runner's own PATH, which finds the image's old one.
	// The run's user owns that file, so the checksum before every stage is what
	// guards it.
	if claude.Exe != "" && o.claudeBin == "claude" {
		claudeBin = claude.Exe
	}
	prices := execPrices(platform, os.Getenv, warn)
	rec, runErr := execRun(ctx, runner.Deps{
		Store: store, OpenProvider: openProvider, ProviderKind: providerKind, Agent: agent.Claude{Bin: claudeBin},
		WorkDir: workDir, Remote: o.remote, StateDir: stateDir, Env: env,
		PathPrepend: pathPrepend(claude.Dir, filepath.Dir(exe)), Log: log, CancelPoll: o.cancelPoll,
		Bucket: bucket, Execution: execName, BaseImage: os.Getenv("FUGARO_BASE_IMAGE"), ClaimedToken: claimed, CacheRoot: cacheRoot,
		Prices: prices, Spend: spend, SpendErr: spendErr, Providers: providers, Backend: be, BackendErr: beErr,
		GatewayUpstream: o.gatewayUpstream, ManagedSettingsPath: o.managedSettings,
		// What a self-upgrade left, when this process is the one that
		// re-execed it: the runner re-checks the install before every later
		// stage (F33). The release's Claude Code, installed above, is checked
		// the same way.
		UpgradedDir: os.Getenv(selfupgrade.EnvDir), UpgradedSha: os.Getenv(selfupgrade.EnvSum),
		ClaudeDir: claude.Dir, ClaudeSum: claude.Sum,
		// A job belongs to one Fugaro project; a run in the cloud that
		// doesn't say which is refused at bootstrap. Local is the
		// exception the runner reads, and its zero value is the cloud, so
		// the field is set only by the invocation that named it.
		Project: os.Getenv("FUGARO_PROJECT"), Local: platform.Local(),
	})
	var writeErr error
	if rec != nil {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		writeErr = enc.Encode(rec)
	}
	if runErr != nil {
		return &ExitError{Code: ExitRemoteError, Err: runErr}
	}
	if writeErr != nil {
		return fmt.Errorf("writing run record: %w", writeErr)
	}
	return nil
}

// execSelf replaces this process with the binary an upgrade installed. It
// is syscall.Exec, and a variable so a test can read what a run would
// re-exec instead of letting the test process itself be replaced.
var execSelf = syscall.Exec

// execRun is runner.Run, a variable so a test can read the dependencies an
// exec built — the installs it hands the runner — instead of starting a run.
var execRun = hardenedRun

var (
	runnerRun = runner.Run
	// jobImageMark is in every Fugaro job image, root's.
	jobImageMark = "/etc/fugaro/base.json"
)

// hardenedRun is runner.Run with the runner's git distrusting the checkout, in
// every cloud run and in a job image: there is a fence to protect there, and a
// local run on a person's own checkout (--workdir) keeps its configuration.
// The mark alone is not enough, as a custom base image may carry none. Here and
// not in runner.Run: the extra git processes would double its tests' time.
func hardenedRun(ctx context.Context, d runner.Deps) (*runstore.Record, error) {
	if _, err := os.Stat(jobImageMark); err == nil || !d.Local {
		// Restored so that one test's run does not harden the next.
		defer gitops.Harden()()
	}
	return runnerRun(ctx, d)
}

// pathPrepend is what a stage finds first on its PATH, in the order given,
// with the empty entries dropped: the release's Claude Code when the run
// installed one (D3466), then the directory holding the fugaro binary this
// run is.
func pathPrepend(dirs ...string) string {
	kept := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if dir != "" {
			kept = append(kept, dir)
		}
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

// upgradeToStamp upgrades this runner to the release the run's task was
// stamped with, when that release is newer, and re-execs the installed
// binary: the job image's runner is the image's own release, and the
// launcher that wrote the task may be a newer one (spec §6, D3441, F29). A
// stamp that cannot be fetched ends the run in one line naming the version
// (D3443), recorded like any other failure that happens before the runner
// starts the run.
func upgradeToStamp(ctx context.Context, cmd *cobra.Command, store *runstore.Store, runID string, platform backend.Platform, log *slog.Logger, claimNonce string) error {
	// A local invocation is a person's own binary on a person's own
	// machine: `--task-file` names it, and it never upgrades itself.
	if !platform.InCloud() {
		return nil
	}
	stamp := storedStamp(ctx, store)
	if stamp == "" {
		return nil
	}
	start := time.Now()
	inst, err := selfupgrade.Ensure(ctx, stamp, Version)
	if err != nil {
		return recordExecFailure(ctx, cmd, store, runID, err.Error(), time.Now)
	}
	if inst.Exe == "" {
		return nil
	}
	log.Info("fugaro: upgraded to the launcher's release", "version", stamp, "seconds", elapsed(start))
	env := append(os.Environ(), selfupgrade.EnvDir+"="+inst.Dir, selfupgrade.EnvSum+"="+inst.Sum)
	if claimNonce != "" {
		// The re-exec'd process claims the ticket again; the same nonce is the
		// claim's own retry, a fresh one is refused as already claimed (R5).
		env = append(env, runner.ClaimNonceEnv+"="+claimNonce)
	}
	if err := execSelf(inst.Exe, append([]string{inst.Exe}, os.Args[1:]...), env); err != nil {
		return recordExecFailure(ctx, cmd, store, runID, "could not run the upgraded fugaro: "+err.Error(), time.Now)
	}
	return nil
}

// upgradeClaude installs the release's pinned Claude Code when the image's is
// older, and returns the install the run puts first on every stage's PATH
// (D3466). A local `--task-file` invocation is a person's own claude on a
// person's own machine, and installs nothing. A fetch that fails ends the run
// in one line naming the version, recorded like a failed fugaro upgrade
// (D3443).
func upgradeClaude(ctx context.Context, cmd *cobra.Command, store *runstore.Store, runID, bin string, platform backend.Platform, log *slog.Logger) (selfupgrade.Install, error) {
	if !platform.InCloud() {
		return selfupgrade.Install{}, nil
	}
	have, verr := claudeVersion(ctx, bin)
	if verr != nil {
		// Unknown is not older (D3449): nothing is fetched for a version
		// this could not read, and the image's own claude stays.
		log.Warn("claude: could not read the image's version, so no upgrade was installed", "err", verr.Error())
	}
	start := time.Now()
	inst, err := selfupgrade.EnsureClaude(ctx, have)
	if err != nil {
		return selfupgrade.Install{}, recordExecFailure(ctx, cmd, store, runID, err.Error(), time.Now)
	}
	if inst.Exe != "" {
		log.Info("claude: upgraded to the release's pin", "version", selfupgrade.ClaudeVersion,
			"from", have, "seconds", elapsed(start))
	}
	return inst, nil
}

// claudeVersionTimeout bounds the `claude --version` call. It is generous for
// a process that only prints a line, and short enough that a binary that hangs
// costs a run's start and not the whole run.
const claudeVersionTimeout = 10 * time.Second

// claudeVersion is the version the claude at bin reports, and why it could not
// be read. `claude --version` prints "2.1.283 (Claude Code)" — the line the
// base image's own check reads — and the first field of it is the version the
// release's pin is compared against.
func claudeVersion(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, claudeVersionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", bin, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return "", fmt.Errorf("%s --version printed no version", bin)
	}
	return fields[0], nil
}

// elapsed is a duration in seconds for the log, rounded to the tenth so a
// reader compares two upgrades rather than reading a float.
func elapsed(start time.Time) float64 {
	return time.Since(start).Round(100 * time.Millisecond).Seconds()
}

// storedStamp reads the launcher's stamp (task.Spec.CLIVersion) out of the
// run's task with a lenient decode: the task was written by a newer launcher
// and may carry fields this binary does not know, which the runner's strict
// parse refuses (F41). Anything else — a missing object, a value that is not
// JSON — is no stamp, and the strict parse is where that failure is
// reported.
func storedStamp(ctx context.Context, store *runstore.Store) string {
	data, err := store.ReadFile(ctx, "task.json")
	if err != nil {
		return ""
	}
	var head struct {
		CLIVersion string `json:"cli_version"`
	}
	if json.Unmarshal(data, &head) != nil {
		return ""
	}
	return head.CLIVersion
}

// checkTestHooks refuses the hidden test flags where they could take the
// model's credential somewhere else: the gateway's upstream must be on
// loopback, and the managed settings path can move only with such an
// upstream. The mode is not read here any more (AB3, D3009, R3): the ceiling
// and the checkout's own fugaro.yaml used to decide it, and an off in either
// let the path move, but there is always a budget now, so a real upstream
// writes Claude Code's real managed settings whatever any layer says.
//
// A run whose repository is on the switch takes the installation's own
// credentials service as its upstream and so has no --gateway-upstream to
// give: the service's address is what stands in for it,
// and a rig that serves the service on loopback is the test upstream this
// check is about. A real service is never on loopback.
func checkTestHooks(o execOptions) error {
	if o.identityURL != "" && !loopbackUpstream(o.identityURL) {
		return userErr("--budget-identity-url %q: it must be http://127.0.0.1:<port>", o.identityURL)
	}
	// A switched run's upstream is the service, whose URL is https (a rig
	// serves it over TLS, internal/localcfg holds the name to it), so the
	// service's own loopback address counts here too.
	loopback := loopbackUpstream(os.Getenv(envCredentialsServiceURL)) || loopbackService(os.Getenv(envCredentialsServiceURL))
	if o.gatewayUpstream != "" {
		if !loopbackUpstream(o.gatewayUpstream) {
			return userErr("--gateway-upstream %q: it must be http://127.0.0.1:<port>", o.gatewayUpstream)
		}
		loopback = true
	}
	if o.managedSettings != "" && !loopback {
		return userErr("--managed-settings (or FUGARO_MANAGED_SETTINGS) needs a loopback upstream when the budget is on: a job with a real upstream writes Claude Code's real managed settings")
	}
	return nil
}

// loopbackUpstream reports whether s is exactly http://127.0.0.1:<port>.
func loopbackUpstream(s string) bool { return loopbackOn(s, "http") }

// loopbackService reports whether s is exactly https://127.0.0.1:<port>:
// the address a test rig serves the credentials service on, which is https
// because that is what the service's own URL must be (credentials_serve.go).
func loopbackService(s string) bool { return loopbackOn(s, "https") }

// loopbackOn reports whether s is exactly <scheme>://127.0.0.1:<port>: the
// one host a test may put a hidden hook on, since traffic there never leaves
// the machine.
func loopbackOn(s, scheme string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != scheme || u.User != nil || u.Hostname() != "127.0.0.1" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port < 65536 && u.Host == "127.0.0.1:"+u.Port()
}

// oldJobEnvReason says what to do when a Cloud Run job lacks one of the
// names every job carries since M9a.
func oldJobEnvReason(missing string) string {
	if missing == "FUGARO_GCP_PROJECT" {
		return "job environment lacks FUGARO_GCP_PROJECT (it was set up before M9a): run fugaro update from the repository's checkout; see docs/m9-budget-and-dashboard/spec.md §13.1"
	}
	return "job environment lacks " + missing + ": run fugaro update from the repository's checkout; see docs/m9-budget-and-dashboard/spec.md §13.1"
}

// refuseOldJobEnv is nil unless this process is in the cloud and its job
// lacks FUGARO_GCP_PROJECT or FUGARO_PROJECT. Then it records an
// infra_error for the run (create-if-absent, like the runner's first
// record, so it never replaces another execution's) and returns the exit-2
// error. The record carries no execution name: without the GCP project one
// can't be formed.
//
// "In the cloud" is the platform's fail-closed answer, not Cloud Run's own
// signal: a process whose platform no backend recognises is checked here
// too, rather than slipping through as a local run (design
// compute-backend.md §2.5).
func refuseOldJobEnv(ctx context.Context, cmd *cobra.Command, o execOptions, platform backend.Platform, getenv func(string) string, now func() time.Time) error {
	if !platform.InCloud() {
		return nil
	}
	missing := ""
	for _, k := range []string{"FUGARO_GCP_PROJECT", "FUGARO_PROJECT"} {
		if getenv(k) == "" {
			missing = k
			break
		}
	}
	if missing == "" {
		return nil
	}
	reason := oldJobEnvReason(missing)
	fail := func() error { return &ExitError{Code: ExitRemoteError, Err: errors.New(reason)} }
	if o.taskFile != "" {
		return fail() // the later check refuses --task-file on Cloud Run
	}
	slug, runID, err := runstore.ParseRef(o.run)
	if err != nil {
		return fail()
	}
	bucket, err := blobx.Open(ctx, o.bucket)
	if err != nil {
		return fail()
	}
	defer bucket.Close()
	return recordExecFailure(ctx, cmd, runstore.Open(bucket.Bucket, slug, runID), runID, reason, now)
}

// recordExecFailure ends a run that never reached the runner: an upgrade
// that could not be fetched or run, and a job environment from before M9a.
// It records an infra_error carrying reason, create-if-absent so it never
// replaces another execution's, writes the run's summary beside it, and
// returns the exit-2 error. The record is what makes the run visible: without
// it `runs ls` would list nothing and no reader would see why the job died.
func recordExecFailure(ctx context.Context, cmd *cobra.Command, store *runstore.Store, runID, reason string, now func() time.Time) error {
	fail := &ExitError{Code: ExitRemoteError, Err: errors.New(reason)}
	rec := &runstore.Record{Version: 1, RunID: runID, Status: runstore.StatusInfraError, Stage: "bootstrap",
		Outcome: runstore.OutcomeNone, Reason: reason, StartedAt: now().UTC()}
	spec, terr := store.ReadTask(ctx)
	if terr == nil {
		rec.Repo, rec.Workflow = spec.Repo, spec.Workflow
	} else {
		spec = nil
	}
	finished := rec.StartedAt
	rec.FinishedAt = &finished
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := store.CreateRecord(wctx, rec); err != nil {
		if !errors.Is(err, runstore.ErrExists) {
			fmt.Fprintf(cmd.ErrOrStderr(), "fugaro exec: could not record the failure: %v\n", err)
		}
		return fail
	}
	// The record this execution just created is the run's own, so its summary
	// goes beside it: `runs ls` reads the summary where it read result.json,
	// and a summary a deleted record left behind would otherwise stand in for
	// this one. Best-effort, like the runner's own summary writes — a summary
	// that fails costs a listing its speedup and never the record.
	if err := runstore.WriteSummary(wctx, store, runstore.NewSummary(rec, spec, now().UTC())); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro exec: could not write the run summary: %v\n", err)
	}
	return fail
}

// fakeSelfID is the account ID `exec --provider fake` posts as.
const fakeSelfID = "fugaro-bot"

// providerOptions turns --provider into the runner's provider settings: the
// kind to open before fugaro.yaml is read ("" lets the origin URL's host or
// git.provider decide), and how to open it. warn receives the adapters'
// warnings.
func providerOptions(o execOptions, env []string, warn func(string)) (string, gitprov.Opener, error) {
	switch o.provider {
	case "fake":
		// The fake learns the task's repository from the runner, and reads
		// branch heads from --remote, as a real host would show them. It
		// posts as fakeSelfID, which is also its PRs' author, so Fugaro's
		// own comments and PRs look as they would on a real host.
		return "", func(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
			return &fake.Provider{Path: o.providerState, Repo: repo, Remote: o.remote, SelfID: fakeSelfID}, nil, nil
		}, nil
	case "", gitprov.KindGitHub, gitprov.KindBitbucket:
		if o.providerState != "" {
			return "", nil, errors.New("--provider-state only applies to --provider fake")
		}
		return o.provider, providers.FromEnv(env, nil, warn), nil
	default:
		return "", nil, fmt.Errorf("--provider must be github, bitbucket or fake, not %q", o.provider)
	}
}

func readTaskFile(path string, stdin io.Reader) (*task.Spec, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	var s task.Spec
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("task file: %w", err)
	}
	if s.Version == 0 {
		s.Version = 1
	}
	if s.RunID == "" {
		if s.RunID, err = task.NewRunID(time.Now(), rand.Reader); err != nil {
			return nil, err
		}
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("task file: %w", err)
	}
	return &s, nil
}

// execPlatform is where this process runs, resolved from the invocation
// first and from the platforms' own signals second (design
// compute-backend.md §2.5, C12). Every check in runExec reads this one
// value.
//
// Local is the invocation's own answer, never a missing marker: `exec
// --task-file` is the CLI's one local invocation, and it names the local
// case only where no platform claims the process -- the same flag on a
// Cloud Run execution stays a contradiction, refused later, because the
// two rules cannot both apply to one run. Everything else is in the cloud,
// so a platform no backend claims (or one whose marker was stripped) fails
// closed rather than open.
func execPlatform(o execOptions, getenv func(string) string) backend.Platform {
	platform := backend.DetectPlatform(getenv)
	if o.taskFile != "" && platform.Backend() == "" {
		return backend.LocalPlatform()
	}
	return platform
}

// execPrices are the prices the runner estimates compute with: on Cloud
// Run, the job's FUGARO_COMPUTE_PRICES override, else (or when it is
// malformed, with a warning) the list price of FUGARO_REGION; zero on
// docker-local, whose compute is a known $0 (D4532); nil for a local
// invocation, whose compute isn't estimated.
//
// It asks the platform, not FUGARO_BACKEND (design compute-backend.md
// §5.2, site 3): the variable is the launcher's record of the backend it
// chose, and keying prices on it made a second cloud backend record no
// compute cost at all. A platform no backend claims has no price table
// either, so its prices are nil -- the same as today's non-Cloud-Run
// answer, and a backend added to backend.DetectPlatform brings its own.
func execPrices(platform backend.Platform, getenv func(string) string, warn func(string)) *backend.Prices {
	if platform.Backend() == backend.DockerLocal {
		return &backend.Prices{}
	}
	if platform.Backend() != backend.CloudRun {
		return nil
	}
	p, ok, err := runner.PricesFromEnv(getenv)
	if err != nil {
		warn(err.Error() + "; using the list price")
	}
	if !ok {
		p = gcp.ListPrices(getenv("FUGARO_REGION"))
	}
	return &p
}
