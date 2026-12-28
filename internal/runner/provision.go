package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/logtail"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/toolpath"
)

// ImageNameEnv is the job environment variable internal/infra sets to the
// name of the project image_catalog entry the job's image was deployed from,
// on a job whose image the catalog chose and on no other (docs/image-env,
// reconciliation F5/F6, D1371). It is the one fact that says where a run's
// image came from: the deploy knows the entry, and the image itself cannot be
// asked — a catalog entry built from a Dockerfile is indistinguishable from a
// repository's own derived image, and a registry read at run time would need a
// credential inside the job.
//
// It is set on every workflow job and EMPTY on a job whose image the catalog did
// not choose (a repository-built image, checkout: clone's base image and its
// shared sibling): a key the job sets overrides a derived image's own ENV of
// the same name, an absent one would not, and a repository Dockerfile could
// forge the stamp. A run whose job carries an empty stamp passes none
// of the image's own variables: the fail-closed direction, so a job deployed
// before this constant existed behaves as it did until its next
// `fugaro update` redeploys it.
//
// The value is an entry's own name and nothing else — config.ValidateCatalog
// checks it, so the runner never parses it, and a name is what a report
// prints. Being FUGARO_-prefixed, config.ReservedEnv refuses it, so it stays
// out of the agent's own environment.
//
// The name itself is spelled in internal/backend (backend.ImageNameEnv),
// beside the platform names both compute backends reserve: a launch entry
// naming the stamp is refused on either backend, and neither backend may import
// this package. This alias is what internal/infra (spec.go) sets the variable
// from, the way it takes RemoteEnv.
const ImageNameEnv = backend.ImageNameEnv

// LegacyImageEntryEnv is the pre-D4067 spelling of ImageNameEnv, kept for one
// release: internal/infra writes it beside ImageNameEnv on every workflow job,
// and imageNameStamp reads it first — its presence is the deploy's own stamp,
// so an image's ENV of the new name can never stand in for it — falling back to
// the new name only where no old-name stamp is present, a job redeployed past
// the rename. See backend.LegacyImageEntryEnv for when it goes.
const LegacyImageEntryEnv = backend.LegacyImageEntryEnv

// ServicesEnv is the environment variable the launcher sets to the services
// the catalog entry of this job's image provides (D1904): the entry's own
// list, space separated, which startServices runs `fugaro-services start`
// with before the run's tests. It is written on every launch, the empty value
// included, so an image's own ENV under the same name can never forge it
// (backend.ServicesEnv states the rule; this alias is the reader's side of it,
// the way ImageNameEnv's is).
//
// It is not FUGARO_-prefixed-only by accident: config.ReservedEnv drops every
// FUGARO_ name from the agent's own environment, so the list never reaches the
// agent through the image-env passthrough either — the runner is the only
// reader, and a repository's text cannot add a service to it.
const ServicesEnv = backend.ServicesEnv

// CheckoutEnv is the retired job environment variable a release before CF2a
// set to the workflow's own config.Checkout value (clone or shared) on a
// workflow whose image held no repository's source (design generic-tool.md §2,
// G3/G4).
//
// No release writes it and no run reads it (CF1, CF2a, D3440): whether a run
// clones is the absence of a usable baked tree, which the runner settles from
// the tree itself, and a marker a launcher can write must not decide it. The
// name stays because a job an earlier release deployed may still carry it, and
// the tests that pin the runner ignoring it spell it from here.
const CheckoutEnv = "FUGARO_CHECKOUT"

// RemoteEnv is the job environment variable internal/infra sets to the
// repository's credential-free clone URL on a job whose image has no checkout
// of this repository baked into it: a checkout: clone or checkout: shared
// workflow's job, and a job whose image is a prebuilt catalog entry (whose
// image is shared by every repository that names the entry, so it can bake no
// checkout). Bootstrap has to clone one, and this says from where. It is what
// fugaro exec's --remote flag defaults to (internal/cli/exec.go), so the
// repository reaches the runner the way every other job setting does, from the
// job's own environment — without it such a job on Cloud Run has no remote at
// all and fails bootstrap ("this job has no repository to clone" for a clone
// job; gitops.OpenOrClone's "no git checkout and no remote to clone" for a
// prebuilt entry's, which is not a clone job and so takes that path).
//
// Named here, in the runner, for the same reason CheckoutEnv is: the runner
// is what reads it (Deps.Remote), and internal/infra sets it from this
// constant. It carries no credentials (no userinfo, https only:
// internal/infra's repoURL checks both); the token travels separately, as
// the credential env cloneVars builds.
//
// **A project job does not read it at all** (plan task 3.3 step 3, design
// §4.1(1)): the remote a project job clones from is computed from task.json's
// repository, the provider the job's own name pins and the project's policy
// (internal/runner's cloneURL), because a shared job serves every repository
// of its profile and its environment is a launcher's to override. The constant
// stays for the per-repository path, which is every repository until phase 4
// migrates it (D3); Task 4.4 drops it.
const RemoteEnv = "FUGARO_REMOTE"

// provisionStage is the name provisioning's own time is recorded under: the
// stage timing a checkout: clone run pays before its first agent stage
// (design generic-tool.md §2, G4), the way every agent stage records its
// own (run.stageFinished).
const provisionStage = "provision"

// provisionTimeout bounds mise install. The design measures it as start-up
// cost (Check 38); Node is about 30 MB and Temurin about 200 MB, and a cold
// cache means downloading them, so the bound is generous but finite: a
// stalled download must not hold the run until its total timeout.
const provisionTimeout = 10 * time.Minute

// clones reports whether the checkout this run works on is one it cloned for
// itself, rather than a tree its image laid down. It is what the function that
// settled the tree recorded (run.cloned: openBakedCheckout for a per-repository
// job, checkProjectCheckoutOrigin for a project job, discardBakedCheckout for a
// tree that went), and it is never read from the environment: whether a job
// clones is the absence of a usable baked tree, and FUGARO_CHECKOUT — the
// marker a launcher wrote for a job whose image held no checkout — is ignored
// (CF1, D3440). A local invocation has no image and so no bake; what it decides
// on is the work directory it was given, which is opened as it stands when it
// holds a checkout.
//
// Its four call sites each do the cloned run's thing, and each is what a run
// with a baked tree must not do: openCheckout makes the blobless clone
// (gitops.CloneBlobless) and not the whole one gitops.OpenOrClone makes;
// provision installs the checkout's mise tools (images/base's mise-system.toml
// sets auto_install = false, so a tool its mise.toml names otherwise fails
// loudly rather than installing); bootstrap's review arm checks origin/<spec.Ref>
// out, because a blobless clone is --no-checkout and review mode checks out no
// branch of its own; and prefetchObjects fills the objects a review's reads
// want.
func (r *run) clones() bool { return r.cloned }

// jobEnv reads key from the runner's environment; a nil Deps.Env means "the
// process's own", the same meaning procgroup.Cmd.Env gives nil.
func (r *run) jobEnv(key string) string {
	if r.d.Env != nil {
		return envLookup(r.d.Env, key)
	}
	return os.Getenv(key)
}

// jobEnvOK is jobEnv with presence: ok is false only when the environment holds
// no such name at all, which is what tells the deploy's empty stamp from an
// absent one (imageNameStamp).
func (r *run) jobEnvOK(key string) (string, bool) {
	if r.d.Env != nil {
		return envLookupOK(r.d.Env, key)
	}
	return os.LookupEnv(key)
}

// provision installs the checkout's mise tools, for a run whose job has no
// derived image (design generic-tool.md §2, G4): nothing was installed for
// it at build time, so the run pays `mise install` itself, before its first
// stage, and its time is recorded as the provision stage. It does nothing
// for a baked job (the image already installed the repository's root mise
// config) and nothing when the checkout has no root mise config at all.
//
// A failure ends bootstrap as infra_error, with mise's last line as the
// run's reason: the run cannot do its work without the tools its own
// repository declares.
func (r *run) provision(ctx context.Context) error {
	if !r.clones() {
		return nil
	}
	configs, err := config.MiseConfigFiles(r.d.WorkDir)
	if err != nil {
		return fmt.Errorf("reading the checkout's mise config: %w", err)
	}
	if len(configs) == 0 {
		return nil
	}
	started := r.d.Now()
	err = r.miseInstall(ctx, configs)
	r.rec.Stages = append(r.rec.Stages, runstore.StageTiming{
		Name: provisionStage, StartedAt: started.UTC(), DurationS: r.d.Now().Sub(started).Seconds(), PeakMemoryBytes: peakMemory(),
	})
	r.save(ctx)
	return err
}

// servicesScript is the program the base image ships for the backing services
// a test suite wants (the runtime contract, images/common/fugaro-services):
// `start` brings up every service its FUGARO_SERVICES names and returns 0
// once they all answer, so it is idempotent and a run may call it beside the
// command a repository's test: already calls.
const servicesScript = "fugaro-services"

// startServices starts the backing services the catalog entry of this job's
// image provides, before any test runs (D1904). The list is the entry's own
// — what the launcher stamped into this job's environment from the deployed
// entry, never the repository's text and never the image's own ENV
// (ServicesEnv) — and it is the only source: a run whose stamp is empty
// starts nothing at all rather than the script's own default of all three,
// because no entry declared a service and the script's default would be a
// list read from somewhere other than the entry.
//
// It runs with the agent's own environment (r.env, agent.BuildEnv's), which
// is the environment a stage's tests run in — the same PATH, the same HOME and
// the same state directory the repository's own `fugaro-services start` sees,
// and whatever else a stage's own commands are handed, the run's model
// credential included when the route puts one there (agent.BuildEnv: the
// user's API key under api-key with the gateway off, the OAuth token under
// oauth). That is deliberate: a test command of this run's own stage starts
// the services itself when it wants them, so the process started here must see
// exactly what that one sees, and a service that came up under a scrubbed
// environment would be a service nobody's tests agree with. Nothing is added
// to that environment but the list itself, which is not carried by it:
// config.ReservedEnv drops every FUGARO_ name from the agent's environment,
// service stamp included, so the one command that has to read it is handed it
// here.
//
// A failure ends bootstrap: the entry's own image declares these services, so
// a service that does not come up is the image's contract broken, and every
// test the run would go on to make would fail on it with the reason buried in
// a stage's output instead of named here. Nothing of the script's output is
// recorded or logged (it may quote the repository's own paths and config), so
// the error carries the exit code alone.
func (r *run) startServices(ctx context.Context) error {
	want := r.imageServices()
	if want == "" {
		return nil
	}
	if r.childFence() != nil {
		// An isolated run starts its services in the fence each of its
		// repository-controlled processes runs in, not here (fence.go,
		// childFence): a namespace of its own has a loopback of its own, so
		// a service started in this one is one no fenced command can reach,
		// and the fence reports a start that fails exactly as this does.
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, r.wf.Timeouts.Verify.Duration)
	defer cancel()
	code, err := procgroup.Run(sctx, procgroup.Cmd{
		Name: "sh",
		Args: []string{"-c", servicesScript + " start"},
		Dir:  r.d.WorkDir,
		Env:  append(slices.Clone(r.env), ServicesEnv+"="+want),
	})
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s start did not finish within %s, so the services this image declares are not up", servicesScript, r.wf.Timeouts.Verify.Duration)
	case err != nil:
		return fmt.Errorf("starting the services this image declares: %w", err)
	case code != 0:
		return fmt.Errorf("%s start failed with exit status %d, so the services this image declares are not up: the image has to install them (the entry's services list and the base image's own packages)", servicesScript, code)
	}
	return nil
}

// provisionGitToken is the GITHUB_TOKEN provision hands mise: the run's git
// token, which is what mise's GitHub API calls use for their rate limit —
// or "" when it must not travel at all. Two cases, both credential
// boundaries rather than conveniences:
//
//   - A follow-up (review H1). It checks out the pull request's branch,
//     written by an earlier agent that never held the push token
//     (agent/env.go's allowlist), and then provision would run that branch's
//     own mise config. A mise config executes code: [env] with {{exec(...)}}
//     templates, [hooks], and backend plugins fetched from any git URL. So a
//     branch could exfiltrate the token that pushes it, and the boundary
//     "an agent never holds the push token" would be gone. A follow-up's
//     mise installs without it. (checkPullRequest also runs before
//     provision, never after: nothing from the branch runs at all until the
//     pull request itself has been checked.)
//   - A provider other than GitHub (review M1): a Bitbucket access token
//     exported as GITHUB_TOKEN would be sent to api.github.com and to every
//     GitHub-backed plugin host, which is a credential handed to the wrong
//     third party.
//
// A first run's ref is the user's own choice and git.provider is GitHub, so
// there the token travels, and it is already registered for redaction
// (r.addSecret), so nothing mise echoes can publish it.
func (r *run) provisionGitToken() string {
	if r.follow != nil || r.providerKind != gitprov.KindGitHub {
		return ""
	}
	return r.auth.Token
}

// miseTimeout is how long mise install may take: the run's own bound
// (Deps.ProvisionTimeout), or provisionTimeout by default.
func (r *run) miseTimeout() time.Duration {
	if r.d.ProvisionTimeout > 0 {
		return r.d.ProvisionTimeout
	}
	return provisionTimeout
}

// miseInstall runs `mise install` in the checkout, bounded by miseTimeout,
// checks that nothing the config declares is still missing, and reports
// either failure as an error naming mise's own diagnosis (miseFailureLine).
// Its environment is the runner's with the model credentials (and the
// gateway's provider keys) removed — a tool's own install script is
// repository-chosen code (a mise backend such as cargo: or go: runs one),
// and must never see either — and with GITHUB_TOKEN set only when
// provisionGitToken allows it. Both its runs go through miseFence rather than
// the fence the rest of the run uses: mise downloads what it installs, and a
// fence's own network namespace reaches no resolver; a local run's go through
// the provisioning proxy instead (isolation.go, provisionproxy.go).
func (r *run) miseInstall(ctx context.Context, configs []string) error {
	bound := r.miseTimeout()
	mctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	env := provisionEnv(r.d.Env, r.provisionGitToken())
	what := strings.Join(configs, " ")

	mise, err := toolpath.Look("mise")
	if err != nil {
		return err
	}
	defer r.openProvisionNet()()
	res := r.runMise(mctx, mise, env)
	if err := r.miseInstallFailure(ctx, mctx, bound, what, res); err != nil {
		// A transient failure — the registry, the network, a rate limit —
		// would otherwise end the run in its first seconds, and mise's
		// install is idempotent, so a plain non-zero exit is tried once more
		// inside the same bound. A timeout, a cancel or a spawn error is
		// not retried: retrying those only spends the bound again.
		if !canRetryMise(res, ctx, mctx) {
			return err
		}
		r.d.Log.Warn("mise install failed, retrying once within the same bound",
			"config", what, "err", r.redact(miseFailureLine(res.out)))
		res = r.runMise(mctx, mise, env)
		if err = r.miseInstallFailure(ctx, mctx, bound, what, res); err != nil {
			return err
		}
	}
	return r.miseComplete(ctx, bound, mise, env, configs)
}

// miseRes is one `mise install` run: its exit code, the error procgroup
// reported, and the output the failure is reported from.
type miseRes struct {
	code   int
	runErr error
	out    string
}

// miseRun is procgroup.Run for both of provisioning's mise calls. A var, and
// only here, because the one thing a hermetic test of these two spawn sites
// cannot do is execute the fence argv they hand over: the runner's test binary
// is not the binary that dispatches the fence entry, so a test that let the
// call run would fail on the fence rather than read it. Swapping it for a
// recorder is what lets a test assert what `mise install` and `mise ls` are
// started with — the fence that keeps the run's network, and an environment
// with no credential in it (misefence_internal_test.go).
var miseRun = procgroup.Run

// runMise runs `mise install` once in the checkout.
func (r *run) runMise(mctx context.Context, mise string, env []string) miseRes {
	// Two buffers, never one: procgroup copies each pipe in its own
	// goroutine, so one writer shared by both would be a data race.
	var stdout, stderr strings.Builder
	code, runErr := miseRun(mctx, procgroup.Cmd{
		Name:   mise,
		Args:   []string{"install"},
		Fence:  r.miseFence(),
		Dir:    r.d.WorkDir,
		Env:    env,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	// mise reports what it could not install on stderr; stdout is the
	// fallback for a mise that says nothing there.
	out := stderr.String()
	if strings.TrimSpace(out) == "" {
		out = stdout.String()
	}
	return miseRes{code: code, runErr: runErr, out: out}
}

// canRetryMise reports whether res is a plain failed install the run may try
// again: a non-zero exit with both contexts still live and no spawn error.
func canRetryMise(res miseRes, ctx, mctx context.Context) bool {
	return res.code != 0 && res.runErr == nil && ctx.Err() == nil && mctx.Err() == nil
}

// miseInstallFailure is the error res ends the run with, or nil when the
// install succeeded.
func (r *run) miseInstallFailure(ctx, mctx context.Context, bound time.Duration, what string, res miseRes) error {
	// What mise actually said is recorded in the run's log as well as
	// summarised in the reason: a reason carries one line and cannot hold the
	// registry, proxy or rate-limit sentence around it, and the two runs of
	// the sandbox web job on 2026-12-03 left only mise's --verbose pointer
	// anywhere a later reader could look. The run's own log is where fugaro
	// diagnose and fugaro logs read (redacted and clipped like every line
	// published from here).
	if tail := r.miseLogTail(res.out); tail != "" {
		r.d.Log.Warn("mise install output", "config", what, "exit", res.code, "output", tail)
	}
	switch {
	case ctx.Err() != nil:
		// The run's own context ended (a cancel, or the run's total
		// timeout) while mise was running: that is the run's business, not
		// provision's, and it must be reported as such — a bare "did not
		// finish within 10m0s" would blame the wrong clock, and a killed
		// mise that happened to exit 0 must not read as success.
		return fmt.Errorf("mise install for %s: %w: %s", what, ctx.Err(), miseFailureLine(res.out))
	case res.runErr != nil && mctx.Err() == nil:
		// procgroup.Run reports a command killed by ctx as ctx.Err() and
		// nothing else.
		return fmt.Errorf("running mise install for %s: %w", what, res.runErr)
	case mctx.Err() != nil:
		// The bound fired, not the run's own context (checked above):
		// procgroup.Run reports the kill as mctx.Err(), the parent context
		// is still live, and mise's last line is what says where it hung.
		return fmt.Errorf("mise install for %s did not finish within %s: %s", what, bound, miseFailureLine(res.out))
	case res.code != 0:
		return fmt.Errorf("mise install failed (exit %d) for %s: %s", res.code, what, miseFailureLine(res.out))
	}
	return nil
}

// miseComplete checks `mise ls --current --missing` after a successful
// install and fails the same way the derived image's build does
// (images/derived/Dockerfile.tmpl): a config whose tool is not installed
// after mise install exited 0 (a tool the config's own version never
// resolves, a partial download mise tolerated) would otherwise surface much
// later, as a stage failing on a missing binary, with auto_install off. It
// runs under miseFence with the install it checks: the same step, the same
// config, and a version list mise still has to resolve when the config names
// a range rather than a version.
func (r *run) miseComplete(ctx context.Context, bound time.Duration, mise string, env []string, configs []string) error {
	mctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	var stdout, stderr strings.Builder
	// `mise ls --current --missing` names what is missing on stdout and
	// exits 0 (the derived image's build reads it exactly this way), so its
	// stdout, not its status, says whether a tool is missing — but a
	// non-zero status with nothing on stdout (a config mise cannot parse,
	// say) is a broken check, not a clean bill of health, and the derived
	// image's own `missing="$(mise ls ...)" && ...` fails on exactly that.
	code, runErr := miseRun(mctx, procgroup.Cmd{
		Name:   mise,
		Args:   []string{"ls", "--current", "--missing"},
		Fence:  r.miseFence(),
		Dir:    r.d.WorkDir,
		Env:    env,
		Stdout: &stdout,
		Stderr: &stderr,
	})
	out := stderr.String()
	if strings.TrimSpace(out) == "" {
		out = stdout.String()
	}
	what := strings.Join(configs, " ")
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("checking the mise install for %s: %w: %s", what, ctx.Err(), miseFailureLine(out))
	case runErr != nil && mctx.Err() == nil:
		return fmt.Errorf("checking the mise install for %s: %w", what, runErr)
	case mctx.Err() != nil:
		return fmt.Errorf("checking the mise install for %s did not finish within %s: %s", what, bound, miseFailureLine(out))
	case code != 0:
		return fmt.Errorf("checking the mise install for %s failed (exit %d): %s", what, code, miseFailureLine(out))
	}
	missing := strings.TrimSpace(stdout.String())
	if missing == "" {
		return nil
	}
	// mise names each missing tool on its own line; keep the report short
	// and one-lined, the way every other reason is.
	return fmt.Errorf("mise installed %s but left these tools missing: %s", what, lastLine(missing))
}

// provisionEnv is env with everything Fugaro's own and everything secret
// removed, and GITHUB_TOKEN set to token (the run's git token, for mise's
// rate limit; left unset when the run has none, so an empty variable never
// shadows one the job's own environment carries).
//
// mise install is repository-chosen code: a mise backend such as `cargo:` or
// `go:` runs the tool's install script, a `[hooks]` entry and an `[env]`
// template run whatever the config says, and a plugin is fetched from any
// git URL. On a follow-up the config that runs is the pull request branch's
// own — written by an agent — so what mise may see is a credential boundary,
// not a convenience. Removed, therefore:
//
//   - every FUGARO_* variable, by prefix rather than by list: they are
//     Fugaro's own protocol and credentials, mise reads none of them, and a
//     prefix rule is fail-closed — a credential added later cannot be
//     forgotten here. This is what covers the static git-provider
//     credentials specifically: providers.EnvBitbucketToken (a repository
//     access token), EnvGitHubAppKey/EnvGitHubAppKeyFile/EnvGitHubAppID
//     (from that private key an installation token for every repository the
//     App covers can be minted), and the derived FUGARO_GIT_TOKEN. The
//     boundary H1 and M1 draw is only a boundary if the key it comes from
//     goes too. Withholding the GITHUB_TOKEN minted
//     from the App key while handing over the key itself would be no
//     boundary at all.
//   - the model credentials (modelCredentialVars) and the gateway's provider
//     keys (config.IsProviderKeyEnv, which is absent from the agent's own
//     allowlist for the same reason).
//   - GITHUB_TOKEN and GH_TOKEN, the names mise or a git it shells out to
//     would send to api.github.com: readded below only when the caller
//     allows one.
//
// What is kept is everything else the job carries — PATH, HOME, the proxy
// and CA-certificate variables, TMPDIR, MISE_* and whatever a repository's
// own Dockerfile set — because a mise backend may need them and the agent's
// allowlist (agent.baseEnv) does not carry them all. A denylist is weaker
// than an allowlist here, which is why the FUGARO_-prefix rule above is what
// the credential names are derived from rather than enumerated.
func provisionEnv(env []string, token string) []string {
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "FUGARO_") || k == "GITHUB_TOKEN" || k == "GH_TOKEN" ||
			config.IsProviderKeyEnv(k) || slices.Contains(modelCredentialVars, k) {
			continue
		}
		out = append(out, kv)
	}
	if token != "" {
		out = append(out, "GITHUB_TOKEN="+token)
	}
	return out
}

// lastLine is the last non-empty line of out, one-lined and clipped. The
// caller redacts it.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return logtail.Clip(safetext.OneLine(l), logtail.DefaultLineBytes)
		}
	}
	return "mise said nothing"
}

// miseFailureLine is the line a failed mise is reported with: its own
// diagnosis, never the trailer that closes its output.
//
// Non-verbose, mise prints the cause above its closing lines — `mise ERROR
// Failed to install core:node@24: …`, then `mise ERROR Version: …` and `mise
// ERROR Run with --verbose or MISE_VERBOSE=1 for more information` — so the
// last line says nothing about what went wrong, and a run that reported it
// blamed nothing at all (the two runs of the sandbox web job on 2026-12-03,
// both ended naming only the pointer). Verbose (MISE_VERBOSE=1, or -v, either
// of which the job's own environment may carry) mise prints an anyhow report
// instead, whose numbered lines carry the cause above `Location:`, `Version:`
// and a DEBUG dump. miseDiagnosis reads both shapes; a failure that prints
// neither falls back to the last line mise wrote, never to nothing.
func miseFailureLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	fallback := ""
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" || miseVerbosePointer(l) {
			continue
		}
		if fallback == "" {
			fallback = l
		}
		if miseDiagnosis(l) {
			return logtail.Clip(safetext.OneLine(l), logtail.DefaultLineBytes)
		}
	}
	if fallback != "" {
		return logtail.Clip(safetext.OneLine(fallback), logtail.DefaultLineBytes)
	}
	return lastLine(out)
}

// miseLogTail is mise's output as the run's log carries it: redacted whole,
// then clipped per line and bounded to a tail (redactTail, and logtail's own
// bounds), so a failed install's full diagnosis is in the run itself and not
// only in the one line the reason keeps. "" for an install that said nothing.
func (r *run) miseLogTail(out string) string {
	text := strings.TrimRight(out, "\n")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(r.redactTail(text), "\n")
	if len(lines) > logtail.DefaultLines {
		lines = lines[len(lines)-logtail.DefaultLines:]
	}
	return strings.Join(lines, "\n")
}

// miseDiagnosis reports whether line is mise's own diagnosis rather than a
// closing trailer. A non-verbose run writes it as `mise ERROR …`, whose one
// non-diagnosis is the version trailer (`mise ERROR Version: …`); a verbose
// run writes it as one of the numbered lines of its anyhow report instead.
func miseDiagnosis(line string) bool {
	if strings.HasPrefix(line, "mise ERROR ") {
		return !strings.HasPrefix(line, "mise ERROR Version:")
	}
	return miseCauseNumber.MatchString(line)
}

// miseCauseNumber matches the numbered line a verbose mise report puts its
// cause on — the anyhow output of mise 2026.10.4, `   0: …`.
var miseCauseNumber = regexp.MustCompile(`^\d+: `)

// miseVerbosePointer reports whether line is mise's own pointer to a verbose
// rerun — the one line that says nothing about what went wrong.
func miseVerbosePointer(line string) bool {
	return strings.Contains(line, "Run with --verbose") || strings.Contains(line, "MISE_VERBOSE")
}
