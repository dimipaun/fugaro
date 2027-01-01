package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"

	"github.com/spf13/cobra"
)

// The launcher's part of the budget backend (M9b R5):
//
//   - The launcher holds no way to mint a run's identity (launcher-does-not-mint
//     LM18): it asks the installation's credentials service for a one-time
//     ticket and puts it on the execution (launch_identity.go), and the run
//     claims the identity back with it. The token is never in the jobs.run
//     request (the request reaches audit logs), an env var of the job's own, an
//     error or a message.
//   - The identity names exactly this run: fs, fr (the keys of the slug and run
//     id; the runner refuses a run whose names are not their own keys), fx
//     (the end of the identity), fp (the Fugaro project, which must equal
//     /fugaro/project) and rb (the launcher's own identity, which the
//     registry and outcome writes must carry). The service derives them from
//     the ask's ingredients and refuses an ask it will not serve (R4).
//   - Every launch of an installation that has a database is given an identity,
//     whatever its mode and whether or not a policy was published (AB4, F7):
//     the mode is the run's own business, read from the policy through the
//     identity the ticket gives it. A launch on an installation with no
//     database is refused here, with the fix, rather than reaching a runner
//     that would refuse it after the claim, the task and the bucket writes.

// budgetBackendOn reports whether runs of the project use the budget backend:
// the installation has a database. That is the whole of it — the mode decides
// nothing here any more. A launch of a project whose mode is unset or observe
// mints exactly as one of an enforce project does, because the mode is not what
// a launch needs: it needs the database the run's identity comes from, and the
// mode a run is accounted for under is the published policy's, which the run
// itself reads (AB4, F7, R3). A configuration with no signer account names an
// installation nothing mints on: say so.
//
// An installation with no database is refused, with the fix, and refused here
// rather than at some later door: every run has an identity and a gateway
// (spec §3), so a launch this CLI passed on would reach a runner that refuses
// it less clearly (internal/runner's ticketNoBackend, and AB1a's own
// bootstrap refusal) — after the claim, the task and the bucket writes. The
// database is `fugaro update`'s to create (AB7, R2), which is why the refusal
// names that command and not a hand edit of the config, and why it says who
// runs it in one wording (F5, and the same words internal/cli's own Firebase
// door uses).
func budgetBackendOn(lc *localcfg.Config) (bool, error) {
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return false, noBudgetDatabaseRefusal(lc)
	}
	return true, budgetSignerOn(lc)
}

// noBudgetDatabaseRefusal is the one refusal of a launch (and of everything
// else that asks budgetBackendOn) on an installation whose config names no
// budget database: what is missing, what it costs — no identity, so nothing is
// launched — and the one command that fixes it, with who runs it.
//
// It names the project, so it reads the config rather than taking a nil one:
// budgetBackendOn, its only caller, has already read the block by the time it
// gets here.
func noBudgetDatabaseRefusal(lc *localcfg.Config) error {
	return userErr("project %s has no budget database (budget.rtdb_url is not set in its config), and every run has a budget identity, so nothing is launched: a project owner runs fugaro update --firebase-project %s --name %s once, which creates the database",
		lc.Name, firebaseProjectIDWord(lc.GCPProject), lc.Name)
}

// budgetSignerOn refuses a launch on a configuration that names a database and
// no signer account: the signer is what the installation's credentials service
// mints a run's identity with (LM18; the service's own issuer, init_identity),
// and no update leaves that state behind, so a launch that met it would spend
// the claim, the task and the bucket writes on a service that cannot answer.
func budgetSignerOn(lc *localcfg.Config) error {
	if lc.Budget == nil || lc.Budget.TokenSigner == "" {
		return userErr("budget.token_signer is not set in project %s's config, so runs cannot be given a budget identity: a project owner runs fugaro update --firebase-project %s --name %s once", lc.Name, firebaseProjectIDWord(lc.GCPProject), lc.Name)
	}
	return nil
}

// budgetMintOn reports whether this launch gives the run a budget identity: it
// always does, on an installation that has a database, and an installation that
// has none is refused instead (budgetBackendOn).
//
// Both readings that made this a decision of its own are gone (AB4, F7); the
// name stays because it is the question a launch asks — sealGate judges by it
// whether the image this launch starts can read what it is given, and `doctor`
// reads it to say whether this installation's launches carry an identity — and
// what it answers is budgetBackendOn's own answer, which is now the whole
// condition: the database decides, and the local mode and the published policy,
// which used to be able to change it, do not. The context the policy read
// needed is gone with it; the signature keeps it, and the readers that already
// pass one.
func (e *cloudEnv) budgetMintOn(context.Context) (bool, error) {
	return budgetBackendOn(e.lc)
}

// projectPolicyRead is the CLI's read of the project's policy with the
// operator's own credentials: the read the CLI decides by (Readiness's D11
// gate, the launch gate, and in the ask's own ingredients). A project whose
// config carries no database
// URL has no policy this CLI can see, and says so without a call.
// policyReadOnce is what callers use, so one launch reads it once.
//
// It is the read with projectpolicy's typed errors intact, not the wording
// (policyReadErr), for the one caller that words the version skew itself —
// the launch gate (internal/cli/run_allowlist.go, plan
// task 1.5 step 4), which names the release the policy model ships in beside
// the policy's own version, because what it refuses is a *launch* and the fix
// is on the operator's side. Every other caller wants policyReadErr.
//
// A key this Fugaro does not know stops nothing (unknownPolicyKeysLine): the
// launch gate and `fugaro update` name it once.
func projectPolicyRead(ctx context.Context, lc *localcfg.Config) (*projectpolicy.Policy, bool, error) {
	return policyReadWith(ctx, lc, projectpolicy.Read)
}

// repoPolicyRead is the repository stage's read of the same node, carried
// forward from projectpolicy.ShapeFreeFloor up
// (projectpolicy.ReadCarriedForwardShapeFree) instead of refused.
//
// The repository stage runs before the policy stage, and the node the first
// `fugaro update` after a version bump reads is written in the version behind:
// a strict read refuses it, the stage then passes no policy at all
// (repoPolicyInput), and internal/infra reads a nil policy as "nothing is
// proxied" — the repository root loses the bitbucket_proxied fact, the job's
// service account regains the accessor and the mount on bitbucket-token that
// the credentials-service proxy withholds, and the node's published image
// catalog and image map are not enforced. That is the HARD RULE's second
// command, so the stage reads the node the policy stage is about to write: a
// carry in memory states exactly what the operator's own migration writes from
// ShapeFreeFloor up (projectpolicy's doc on that floor is the argument), and
// nothing is written back here.
//
// A launch's memo does not carry (policyReadOnce.carry): that one is the read
// the gates and the launch decide by, where a node no version of this reader
// understands is a refusal rather than a document to enforce. The converging
// door's memo does, and it is this read, so every stage of one `fugaro update`
// answers from the node the same run's policy stage is about to write — the
// stages that store a secret, the Readiness gate and the repository stage
// included.
func repoPolicyRead(ctx context.Context, lc *localcfg.Config) (*projectpolicy.Policy, bool, error) {
	return policyReadWith(ctx, lc, projectpolicy.ReadCarriedForwardShapeFree)
}

// policyReadWith is the two reads above with the decode as its parameter: the
// config's own answer without a call, and the client.
func policyReadWith(ctx context.Context, lc *localcfg.Config, read func(context.Context, *rtdb.Client) (*projectpolicy.Policy, bool, error)) (*projectpolicy.Policy, bool, error) {
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return nil, false, nil
	}
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return nil, false, err
	}
	p, found, err := read(ctx, db)
	if err != nil {
		return nil, false, err
	}
	return p, found, nil
}

// policyReadErr words the errors projectpolicy.Read returns. What is left to
// the default case is a node the database handed over and this Fugaro could
// not read: not JSON, over MaxPolicyBytes, a version that is not an integer, a
// budget block the decoder refuses. That is the project's own published data,
// and the same class is the user's own error (exit 1) everywhere else in the
// CLI — dbErr and checkDBProject both call a bad node a user error. Only an
// outage is remote, and a run cannot fix either one. The node is named: a
// decoder message says what is wrong with the document, not which document it
// is.
func policyReadErr(err error) error {
	if err == nil {
		return nil
	}
	var ve *projectpolicy.VersionError
	var me *projectpolicy.MarkerError
	switch {
	case errors.As(err, &ve):
		// The remedy depends on the direction of the skew — an older binary
		// wants upgrading, and an older node is moved by whichever of the two
		// moves its version allows: `fugaro update`'s in-place rewrite for one
		// the migration chain carries, `fugaro project policy publish
		// --delete` and a fresh publish for one below the chain's first step
		// (never a re-run of init, which writes no policy node) — and
		// projectpolicy.SkewSentence is the one place that picks between the
		// sentences for this reader (the launch gate beside this file
		// words the same error through it, ReaderCLI, and so does the
		// runner's own refusal, ReaderRunner).
		return userErr("%s", projectpolicy.SkewSentence(ve, projectpolicy.ReaderCLI))
	case errors.As(err, &me):
		return userErr("%v", err)
	case errors.Is(err, rtdb.ErrPermission):
		return userErr("%v: the deployed rules no longer let this project read its own policy; if they are older than %s, run fugaro update again in your own terminal with this Fugaro, whose rules stage deploys the generation that marker is about", err, projectpolicy.PathRulesMarker())
	case errors.Is(err, rtdb.ErrUnavailable):
		return remote(err)
	default:
		// An error that already carries an exit code is worded already:
		// prefixing it would print the node's path twice.
		var ee *ExitError
		if errors.As(err, &ee) {
			return err
		}
		return userErr("%s: %w", projectpolicy.PathShared(), err)
	}
}

// policyReadOnce memoizes one CLI run's read of the policy: a launch asks twice
// on one path — the gate before anything of it exists, and the mint decision —
// where two reads could disagree about the policy a single launch is admitted
// against, and the Readiness gate planRepo reads shares that one answer with
// every other caller of the run. A launch is not marked (carry below) and reads
// the node strictly, which is what the memo must do for a decision. A run that
// converges a checkout is marked, and every caller of that run then reads the
// node the same run's policy stage is about to write, so the read is one node's
// answer from the first stage to the last. The answer cannot change under any of
// them (and where it could, the run reads the node itself and is the one that
// counts).
//
// What is memoized is the raw read, with projectpolicy's typed errors intact,
// because two callers word the same error differently: the launch gate names the
// release a policy's version is from (policySkewRefusal), and every other caller
// wants policyReadErr.
type policyReadOnce struct {
	// mu makes the memo safe for the goroutines a batch of launches shares one
	// cloudEnv with (a best-of-N launch, or the concurrent same-run-ID test):
	// the first caller reads, the others wait for that one answer.
	mu    sync.Mutex
	done  bool
	p     *projectpolicy.Policy
	found bool
	err   error
	// carry makes the read the converging door's own: the node is read as the
	// same run's policy stage is about to write it
	// (projectpolicy.ReadCarriedForwardShapeFree, repoPolicyRead) instead of
	// refused where it is a predecessor or says the word the budget mode's
	// vocabulary dropped. It is what the upgrade's HARD RULE needs of every
	// stage of that run: the node the release behind published is exactly the
	// one this release's strict reader refuses, and the same run is the one that
	// rewrites it — a stage that stopped, or answered "no policy", would leave
	// the operator a second command, or would store a secret in the wrong place
	// for a repository the node admits (initsecrets' projectScope).
	//
	// It is set by initRun.policyMemo, the one way a run that converges reaches
	// this memo, and never by a launch: a launch decides by the node and must
	// refuse one no version of this reader understands (docs on repoPolicyRead).
	carry bool
	// named is whether warnUnknown has spoken.
	named bool
}

// warnUnknown names the read node's unknown keys, once for every launch or
// stage that shares the memo.
func (p *policyReadOnce) warnUnknown(warn func(string)) {
	p.mu.Lock()
	line := ""
	if !p.named {
		line = unknownPolicyKeysLine(p.p)
	}
	p.named = p.named || line != ""
	p.mu.Unlock()
	if line != "" {
		warn(line)
	}
}

// read is the memoized read: the policy, whether one was published, and the
// read's own error.
func (p *policyReadOnce) read(ctx context.Context, lc *localcfg.Config) (*projectpolicy.Policy, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.done {
		p.done = true
		if p.carry {
			p.p, p.found, p.err = repoPolicyRead(ctx, lc)
		} else {
			p.p, p.found, p.err = projectPolicyRead(ctx, lc)
		}
	}
	return p.p, p.found, p.err
}

// policyMode is the budget mode the published node carries, "" where no node
// was published, none could be read, or there is no local config to read one
// over. It is the switch's fourth condition, read by the launch and handed to
// credentialsServiceLaunchEnv (D2071): the credentials service is reached
// through the gateway, and the gateway exists only in `observe` and `enforce`,
// so a repository on a project whose mode is `off` is handed no address and
// keeps the mounts it has.
//
// It is the NODE's mode and not the local config's (lc.BudgetMode), and the
// two differ exactly where it matters: a run's mode is the node's (the
// runner's policyCeiling writes the node's mode over the deploy-time one), so
// a project that lowered it after the last apply would be handed an address
// its own runner refuses to use. A read that failed or found nothing answers
// "" deliberately rather than falling back to the local mode: every published
// node carries a mode (buildProjectPolicy refuses one without it), so a
// missing node is a project that has not published, and its runs are the ones
// the launch already refuses or runs on the environment ceiling. What the
// fail-closed direction costs a switched repository is its address and nothing
// else, which is D2071's own reading of it: the two ways this can answer ""
// without refusing the launch — no database to read a node from, and none
// published — are also the two ways the repository's own root read no mode when
// it was applied, so that root kept every mount (the switch's own `off`) and
// the launch it withholds the address from is one whose job still holds the
// credential it reads. `fugaro doctor` is where an operator reads why.
func (e *cloudEnv) policyMode(ctx context.Context) string {
	if e.lc == nil {
		return ""
	}
	p, found, err := e.policy.read(ctx, e.lc)
	if err != nil || !found || p == nil {
		return ""
	}
	return policyBudgetMode(p)
}

// policyBudgetMode is the mode a node carries, "" for the nil policy that
// stands for a node nobody read — the same reading internal/infra makes of its
// Inputs.Policy (D2071). It is here rather than beside each caller because the
// switch's fourth condition is read in two places of the same run: the launch
// (policyMode) and the repository door's record (recordCredentialsServiceReady,
// init.go), which must answer as the spec below them does.
func policyBudgetMode(p *projectpolicy.Policy) string {
	if p == nil {
		return ""
	}
	return p.Budget.Mode
}

// exists is read in the CLI's wording, for the callers that only ask whether
// the project has published a policy (Readiness's D11 gate). A node written in
// an older version is one of those: it is there, and the policy stage of the
// same `fugaro update` migrates it in place before any run is admitted by it.
// Refusing it here stopped the run at the stage *before* that one — the
// repository stage's readiness read, which no door orders after the policy
// stage — and told the operator to delete the node and publish again, for a
// document the run it stopped was about to rewrite. What this read may not
// swallow is a node it cannot go on with at all: one written by a *newer*
// Fugaro (the reader is the older side there, and no stage of this run can
// read or migrate it) and one no version words (malformed, oversized,
// unreadable) are the same refusal planRepo made before, at the same point.
func (p *policyReadOnce) exists(ctx context.Context, lc *localcfg.Config) (bool, error) {
	_, found, err := p.read(ctx, lc)
	if olderPolicyNode(err) {
		return true, nil
	}
	return found, policyReadErr(err)
}

// olderPolicyNode is whether err is the refusal of a published node older than
// this Fugaro, the one direction a later stage of the same run repairs.
func olderPolicyNode(err error) bool {
	var ve *projectpolicy.VersionError
	return errors.As(err, &ve) && ve.Found < ve.Understood
}

// chainLimits is the four --max-* flags of one launch, parsed once
// (chainLimitsFlag): the chain's dollar, token, wall-time and review-round
// limits (docs/run-limit-carry-over §2, D1041, D1042). Every dimension is
// optional and a launch that names none carries no chain at all: the task is
// then byte-identical to what the previous release wrote and the run gets
// today's per-run caps, which is what makes the feature opt-in.
//
// The four are the launcher's own numbers and never the caller's: they are
// written into the task's overrides (finishLaunch) and the runner merges them
// again at bootstrap as the last tighten-only layer (D1044), so a task written
// by hand or by an older CLI reaches it unchecked too.
type chainLimits struct {
	usd    *float64
	tokens *int64
	time   time.Duration
	rounds *int
}

// set reports whether this launch names any of the four.
func (c chainLimits) set() bool {
	return c.usd != nil || c.tokens != nil || c.time > 0 || c.rounds != nil
}

// layer is the four limits as the policy layer they merge as: the chain layer,
// merged last and under every layer above (policy.SourceChain).
func (c chainLimits) layer() policy.Layer {
	l := policy.Layer{MaxRunTime: c.time}
	if c.usd != nil {
		l.PerRunUSD = *c.usd
	}
	if c.tokens != nil {
		l.MaxRunTokens = *c.tokens
	}
	if c.rounds != nil {
		l.MaxReviewRounds = int64(*c.rounds)
	}
	return l
}

// chainLimitsFlag parses the four --max-* flags of a launch, once, for every
// launch shape below. The syntax is refused here — before openCloud, so a
// mistyped number costs no cloud call — and a value that would loosen is
// refused later, against the policy this launch resolves (chainLimitRefusal):
// the two are different refusals because only the second needs a read.
func chainLimitsFlag(cmd *cobra.Command, o *runOptions) error {
	f := cmd.Flags()
	if f.Changed("max-usd") {
		v, err := strconv.ParseFloat(o.maxUSD, 64)
		if err != nil {
			return userErr("--max-usd %q must be a number of dollars, such as 5 or 12.5", o.maxUSD)
		}
		if !(v > 0) || math.IsInf(v, 0) {
			return userErr("--max-usd %s must be greater than 0", o.maxUSD)
		}
		o.limits.usd = &v
	}
	if f.Changed("max-tokens") {
		v, err := strconv.ParseInt(o.maxTokens, 10, 64)
		if err != nil {
			return userErr("--max-tokens %q must be a whole number of tokens, such as 900000", o.maxTokens)
		}
		if v <= 0 {
			return userErr("--max-tokens %d must be greater than 0", v)
		}
		o.limits.tokens = &v
	}
	if f.Changed("max-time") {
		d, err := time.ParseDuration(o.maxTime)
		if err != nil {
			return userErr("--max-time %q must be a duration such as 45m or 2h", o.maxTime)
		}
		if d <= 0 {
			return userErr("--max-time %s must be greater than 0", o.maxTime)
		}
		o.limits.time = d
	}
	if f.Changed("max-review-rounds") {
		n, err := strconv.Atoi(o.maxReviewRounds)
		if err != nil {
			return userErr("--max-review-rounds %q must be a whole number of rounds, such as 3", o.maxReviewRounds)
		}
		o.limits.rounds = &n
	}
	return nil
}

// chainLimitPolicy is the effective policy a launch's chain limits are merged
// under, and the rigor mode the run resolves: the ceiling, the default branch's
// fugaro.yaml and the run's own file, in the order the runner merges them at
// bootstrap (internal/runner's resolvePolicy, D1044).
//
// The launcher resolves it rather than trusting the launch's own numbers
// because the refusal of a loosening limit is the launcher's (D1043): the
// repository layer's looser values are dropped and recorded, which is right
// for a file a team wrote once, and wrong for a number a caller typed at a
// terminal a second ago — a silent drop tells them their limit took effect
// when it did not.
type chainLimitPolicy struct {
	ceiling policy.Layer
	// under is the default branch's layer and the run's own, in that order,
	// and always two entries: a launch the launcher could not read a file for
	// merges the zero layer, so the chain layer is the fourth whatever the
	// launch resolved.
	under []policy.Layer
	// fromNode names the keys the project's published policy node set, which
	// are the ceiling's own only by name: the merge calls its first layer
	// "ceiling", and a figure the node wrote must be reported as the node's
	// (H1, internal/runner's policySources says the same at bootstrap).
	fromNode map[string]bool
	mode     rigor.Rigor
	// cfg is the file the run will read, kept for the one figure the
	// launcher quotes back at a launcher (chainRoundCeiling): the rounds the
	// run starts from are the file's own where they tighten the mode's row
	// (R20, RT2), and a refusal that named the row alone would name a number
	// the run may not start from.
	cfg *config.Config
}

// chainLimitPolicyOf resolves the layers above for a launch. cfg is the file
// the run will read (launchLevelsConfig), which is never nil: a launcher with
// no checkout of the repository merges the project layer the task carries.
func chainLimitPolicyOf(ctx context.Context, env *cloudEnv, spec *task.Spec, cfg *config.Config) chainLimitPolicy {
	mode := rigor.Resolve(cfg.RigorConfig(), spec.RigorRequest(spec.Paths)).Level
	c := chainLimitPolicy{
		ceiling: modeScaledCeiling(ceilingLayer(env.lc), mode),
		under:   []policy.Layer{defaultBranchPolicyLayer(ctx, spec.Repo), runner.FileLayer(cfg)},
		mode:    mode,
		cfg:     cfg,
	}
	// The node is what the owner says now, where the ceiling is the copy the
	// job was deployed with, and the runner reads it that way at bootstrap
	// (H1, internal/runner's policyCeiling): a launch judged against the older
	// copy would refuse a limit the run would carry, or accept one the node
	// lowers. A read that fails is the gate's own refusal a few lines further
	// on (launchPolicyGates): this fails towards the environment's figures
	// rather than refusing a launch twice.
	p, found, err := env.policy.read(ctx, env.lc)
	if err != nil || !found || p == nil {
		return c
	}
	c.fromNode = map[string]bool{}
	if v := p.Budget.PerRunUSD; v > 0 {
		c.ceiling.PerRunUSD, c.fromNode[policy.KeyPerRunUSD] = v, true
	}
	if v := p.Budget.MaxRunTokens; v > 0 {
		c.ceiling.MaxRunTokens, c.fromNode[policy.KeyMaxRunTokens] = v, true
	}
	return c
}

// modeScaledCeiling is the ceiling the runner's bootstrap merge will build for
// this run: the deployed dollar cap scaled by the run's own rigor mode
// (config.RigorBudgetCap, D16, plan T6.1), and nothing else touched.
//
// The launcher's own ceiling is the deployed figure, and the runner's is not:
// envCeiling scales the cap by the mode, so a run of mode Pro starts from 85%
// of it. Judging the merge's chain layer against the unscaled cap accepts a
// --max-usd between the two and writes it into the task, where the runner's own
// merge then drops it as looser than the ceiling — the silent drop D1043 exists
// to prevent, with the launcher reporting a figure that never took effect. Only
// the dollars are scaled, and only the ceiling's own cap: the token ceiling is
// the deployed one (envCeiling), and a cap the published node sets is the
// owner's word taken exactly as it stands (policyCeiling, H1) — which is why
// this runs before the node's keys are folded in above it.
func modeScaledCeiling(l policy.Layer, mode rigor.Rigor) policy.Layer {
	if l.PerRunUSD <= 0 {
		return l
	}
	deployed, err := pricing.FromUSD(l.PerRunUSD)
	if err != nil {
		return l
	}
	l.PerRunUSD = config.RigorBudgetCap(mode, deployed).USD()
	return l
}

// merge merges the launch's chain layer under the policy above and returns the
// effective policy. The ignored entries it appends past base's are the chain
// layer's own — Merge appends them in layer order — and they are the ones the
// launcher refuses (chainLimitRefusal); the ones before them are a file's, and
// a file's looser value is dropped and recorded as it always has been.
func (c chainLimitPolicy) merge(chain policy.Layer) (policy.Effective, int) {
	base := policy.Merge(c.ceiling, c.under...)
	e := policy.Merge(c.ceiling, append(slices.Clone(c.under), chain)...)
	for k := range c.fromNode {
		if e.Sources[k] == policy.SourceCeiling {
			e.Sources[k] = policy.SourcePolicy
		}
	}
	for i := range e.Ignored {
		if e.Ignored[i].Source == policy.SourceCeiling && c.fromNode[e.Ignored[i].Key] {
			e.Ignored[i].Source = policy.SourcePolicy
		}
	}
	return e, len(base.Ignored)
}

// chainLimitRefusal is the refusal of one value the merge dropped as looser
// (D1043): it names the flag, both numbers and the layer that set the lower
// one, because a caller who typed a number has to be told it did not take
// effect and where the number that beat it lives. nil for a key that is not
// one of the four — the merge records every key's losers, and only these four
// are a launch argument.
func chainLimitRefusal(ig policy.Ignored) error {
	flag, dim := "", ""
	switch ig.Key {
	case policy.KeyPerRunUSD:
		flag, dim = "max-usd", "chain dollar limit"
	case policy.KeyMaxRunTokens:
		flag, dim = "max-tokens", "chain token limit"
	case policy.KeyMaxRunTime:
		flag, dim = "max-time", "chain wall-time limit"
	case policy.KeyMaxReviewRounds:
		flag, dim = "max-review-rounds", "chain review-round limit"
	default:
		return nil
	}
	return userErr("--%s %s is above the %s this launch resolves: %s sets %s, and a launch can only tighten a limit, never loosen one. Pass %s or less, or raise the limit where it is set",
		flag, ig.Value, dim, layerWord(ig.Source), ig.Effective, ig.Effective)
}

// layerWord names a policy layer the way a refusal reads it.
func layerWord(src string) string {
	switch src {
	case policy.SourceCeiling:
		return "the owner's ceiling"
	case policy.SourcePolicy:
		return "this project's published policy"
	case policy.SourceDefaultBranch:
		return "the repository's default branch"
	case policy.SourceBranch:
		return "the branch this run checks out"
	case policy.SourceChain:
		return "this launch's own chain layer"
	}
	return "the " + src + " layer"
}

// chainRoundCeiling is the rounds one run of mode m starts its review loop
// from, as the run itself reads them (internal/runner's planAgent): the file's
// own number where it stands — the project layer states it, or it tightens the
// mode's senior row — and that row where it does not stand, which is a silent
// project and a number below the row (R3, R20, RT2), held inside the recipe's
// bound (internal/runner's setRounds, recipe.MaxReviewRounds).
//
// It is the figure a refusal about the review-round dimension quotes, and it
// is quoted from the functions rather than from the mode table: the plan that
// asked for this flag named rigor.RoundCeiling, which this tree no longer has
// (DefaultRounds and AdversarialDefault replaced it, #1483) and whose output
// the mode's row was never equal to anyway — POC's and Hotfix's rows sit below
// the floor that function used to apply and Pro's and Critical's above it
// (docs/run-limit-carry-over F15). Quoting the number a run of this mode
// starts from is the narrow, true claim: it is a default rather than a cap —
// the recipe's bound is the only ceiling it is held under.
func chainRoundCeiling(cfg *config.Config, m rigor.Rigor) int {
	row := rigor.DefaultRounds(m).Senior
	if n := config.TightenRounds(cfg, "agent.review_rounds", cfg.Agent.ReviewRounds, row); n > 0 {
		row = n
	}
	return min(row, recipe.MaxReviewRounds)
}

// budgetPrecheck refuses a launch the budget would refuse anyway (see
// budget.Precheck): exit 1 with the reason for a kill switch, a missing cap
// or too little headroom, exit 2 when the database can not be read (it fails
// closed). --no-budget-check skips this and only this: the token is still
// minted, and the run itself is held to every limit. Anyone who may launch
// may use it (it loosens nothing the rules and the runner do not enforce
// again); it says so on stderr.
func (e *cloudEnv) budgetPrecheck(ctx context.Context, slug string, spec *task.Spec, stderr io.Writer) error {
	on, err := budgetBackendOn(e.lc)
	if err != nil || !on {
		return err
	}
	if e.noBudgetCheck {
		fmt.Fprintln(stderr, "budget pre-check skipped (--no-budget-check); the run is still held to the budget's limits when it starts")
		return nil
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return err
	}
	res, err := budget.Precheck(ctx, db, budget.PrecheckInput{Project: e.lc.Name, Slug: slug, Capped: true, Now: time.Now()})
	if err != nil {
		return remote(fmt.Errorf("the budget database could not be read, so the launch of %s/%s is refused (fail closed): %w; fugaro run --no-budget-check launches anyway, and the run then halts if the backend stays unreachable", slug, spec.RunID, err))
	}
	for _, n := range res.Notes {
		fmt.Fprintf(stderr, "budget: %s\n", oneLine(n))
	}
	if res.Refused {
		return userErr("%w", &orchestrator.LaunchHeld{By: "the budget", Err: fmt.Errorf("the budget refuses the launch of %s/%s: %s (%s, %s); fugaro run --no-budget-check skips this check, but the run is held to the same limits when it starts",
			slug, spec.RunID, oneLine(res.Detail), res.Reason, res.Scope)})
	}
	return nil
}

// batchBudgetPrecheck is budgetPrecheck generalized to a best-of-N batch
// (fugaro run --attempts N, design generic-tool review 2026-10-13): it
// leases n * budget.MinLaunchHeadroom once, before any of the batch's n
// attempts, instead of n separate single-headroom leases that would let a
// batch with headroom for only the first attempt start, then halt attempts
// 2..n at their own pre-check. Its notes and the --no-budget-check warning
// print once here, for the whole batch; each attempt's own finishLaunch
// call then skips budgetPrecheck entirely (skipBudget).
func (e *cloudEnv) batchBudgetPrecheck(ctx context.Context, slug, repo string, n int, stderr io.Writer) error {
	on, err := budgetBackendOn(e.lc)
	if err != nil || !on {
		return err
	}
	if e.noBudgetCheck {
		fmt.Fprintln(stderr, "budget pre-check skipped (--no-budget-check); the batch's runs are still held to the budget's limits when they start")
		return nil
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return err
	}
	res, err := budget.Precheck(ctx, db, budget.PrecheckInput{
		Project: e.lc.Name, Slug: slug, Capped: true, Now: time.Now(), Amount: budget.MinLaunchHeadroom * budget.Micros(n),
	})
	if err != nil {
		return remote(fmt.Errorf("the budget database could not be read, so the batch of %d on %s is refused (fail closed): %w; fugaro run --no-budget-check launches anyway, and each run then halts if the backend stays unreachable", n, slug, err))
	}
	for _, note := range res.Notes {
		fmt.Fprintf(stderr, "budget: %s\n", oneLine(note))
	}
	if res.Refused {
		return userErr("the budget refuses this batch of %d runs on %s: %s (%s, %s); --attempts needs headroom for all %d at once, not one at a time; fugaro run --no-budget-check skips this check, but each run is held to the same limits when it starts",
			n, slug, oneLine(res.Detail), res.Reason, res.Scope, n)
	}
	return nil
}

// oauthServiceGate is the vertex arm of X1's launcher half, kept for its
// caller (run.go) until RA27 deletes it: a launch of a repository the
// credentials service does not serve is admitted here. The gate read the
// document's auth and refused an `oauth` repository with no address; every
// repository takes that arm now — no run carries a credential of its own, and
// the switch that decides what a job mounts is the project's routing table
// (R1, D3171) — so there is nothing left for this launch-time gate to judge.
func (e *cloudEnv) oauthServiceGate(ctx context.Context, spec *task.Spec) error {
	return nil
}

// routes is the project's table as a launch reads it: the file's, with the
// published route of each model the policy states and the file does not route.
func (e *cloudEnv) routes(ctx context.Context) routing.Table {
	if e.lc == nil || len(e.lc.ModelRouting) == 0 {
		return nil
	}
	table := e.lc.ModelRouting
	p, found, err := e.policy.read(ctx, e.lc)
	if err != nil || !found || p == nil {
		return table
	}
	// The table alone: a run reads the policy's crafts and engines, whatever this
	// file states or removes and has not published.
	return withKeptRoutes(&localcfg.Config{ModelRouting: table}, p).ModelRouting
}

// rereadRouting reads the published config again and returns the launch over it,
// its policy included, where that routes by another table than used, the one a
// refused slip was asked over; nil otherwise. Only a launch over the published
// config has anything to read again; a failed read changes nothing.
func (e *cloudEnv) rereadRouting(ctx context.Context, used routing.Table) *cloudEnv {
	if e.lc == nil || !e.lc.Published() || len(used) == 0 {
		return nil
	}
	lc, err := e.readConfig(ctx)
	if err != nil || len(lc.ModelRouting) == 0 {
		return nil
	}
	now := e.withConfig(lc)
	if reflect.DeepEqual(used, now.routes(ctx)) {
		return nil
	}
	return now
}

// gonePools are the pools table sends one of models to that the published policy
// does not hold, and whether that leaves one of the models nothing but the
// launcher's pool, which serves no run without a slip. The policy is read now:
// the launch's own read may be older than the pool.
func (e *cloudEnv) gonePools(ctx context.Context, table routing.Table, models []string, repo string) (gone []string, stranded bool) {
	p, found, err := projectPolicyRead(ctx, e.lc)
	if err != nil || !found || p == nil {
		return nil, false
	}
	for _, model := range models {
		sources := chainGrantSources(table, []string{model}, repo)
		lost, usable := false, false
		for _, s := range sources {
			switch routing.Kind(s.Kind) {
			case routing.KindLauncherPool:
			case routing.KindPool:
				if _, ok := craftPoolNamed(p, s.Pool); ok {
					usable = true
					continue
				}
				lost = true
				if !slices.Contains(gone, s.Pool) {
					gone = append(gone, s.Pool)
				}
			default:
				usable = true
			}
		}
		stranded = stranded || lost && !usable
	}
	return gone, stranded
}

// ownPools is what is known of the launcher's own pools before a slip is asked:
// several and none chosen, or none to serve from. The zero value knows nothing.
type ownPools struct {
	several []string
	none    bool
}

// ownPools reads them the way the service picks one (credsvc's LauncherPool). A
// designation, or anything it cannot read, leaves the answer to the service.
//
// shortcut: a designated pool that is empty or gone, and pools that cannot be
// read, are thus refused after the intent and use a max_running slot; resolve
// the designation here if that ever matters.
func (e *cloudEnv) ownPools(ctx context.Context) ownPools {
	ctx, cancel := context.WithTimeout(ctx, ownPoolsTimeout)
	defer cancel()
	listed, why := personalPoolsRead(ctx, e.lc)
	if why != "" || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return ownPools{}
	}
	var names []string
	for _, p := range listed {
		if len(p.Members) > 0 {
			names = append(names, p.Pool)
		}
	}
	if len(names) == 1 {
		return ownPools{}
	}
	if len(names) > 1 {
		// Without a published table the service serves no pool, and refuses none.
		if p, found, err := e.policy.read(ctx, e.lc); err != nil || !found || p == nil || p.ModelRouting == nil {
			return ownPools{}
		}
	}
	var who []routing.Principal
	if len(listed) > 0 {
		who = append(who, listed[0].Principal)
	} else if who = launcherPrincipals(ctx, configuredCredentialsServiceURL(e.lc)); len(who) == 0 {
		return ownPools{}
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return ownPools{}
	}
	for _, p := range who {
		if _, found, err := creds.ReadDesignation(ctx, db, p); err != nil || found {
			return ownPools{}
		}
	}
	return ownPools{several: names, none: len(names) == 0}
}

// ownPoolsTimeout keeps the read well inside the lease a daemon's cycle holds.
const ownPoolsTimeout = 10 * time.Second

// launcherPrincipals are whom the service may see this launcher as: its first
// token's person, and gcloud's, which is presented where that one is refused.
func launcherPrincipals(ctx context.Context, serviceURL string) []routing.Principal {
	if s := googlecred.For(serviceURL); s != nil {
		_, sub := s.Person()
		return []routing.Principal{{Kind: routing.PrincipalPerson, ID: sub}}
	}
	m, err := slipIdentity(ctx, serviceURL)
	if err != nil {
		return nil
	}
	tokens := []string{m.Token}
	if m.Gcloud != nil {
		if tok, err := m.Gcloud(ctx); err == nil {
			tokens = append(tokens, tok)
		}
	}
	var who []routing.Principal
	for _, tok := range tokens {
		sub := personTokenSubject(tok)
		if sub == "" {
			return nil
		}
		who = append(who, routing.Principal{Kind: routing.PrincipalPerson, ID: sub})
	}
	return who
}

// heldPoolGate is the refusal the launch's slip would meet over a pool, nil where
// that is not certain: runSlipEnv asks the service, and its word stands.
//
// shortcut: a run with another source starts without a slip when the service
// refuses it for a cause it reads before the pools; with two pools it is held here.
func (e *cloudEnv) heldPoolGate(ctx context.Context, spec *task.Spec, own func() ownPools) error {
	// A review may run on a job that asks for no slip.
	if configuredCredentialsServiceURL(e.lc) == "" || spec.Mode == recipe.ModeReview {
		return nil
	}
	table, models := e.routes(ctx), launchCalledModels(ctx, e, spec)
	required := e.requiresPool(ctx, spec)
	if _, why := slipCredentialNames(ctx, e, spec); why != "" {
		return nil
	}
	if required || len(models) > 0 && chainNamesTheLaunchersPool(table, models, spec.Repo) {
		switch mine := own(); {
		case len(mine.several) > 0:
			return userErr("%w", &multiplePoolsError{mine.several})
		case mine.none && required:
			return userErr("%w", &noPoolError{credsvc.NoPoolLine})
		}
	}
	if gone, stranded := e.gonePools(ctx, table, models, spec.Repo); stranded {
		return userErr("%w", &gonePoolError{gone})
	}
	return nil
}

// chainRoutingGate refuses a launch of a repository whose project publishes a
// routing table where a model the run can call has no entry (R22, D3172): such
// a run has no source to be served from at all, and it is refused here — before
// the claim and before the task, like every gate in this file — rather than by
// the run that cannot start.
//
// It reads the project's table (the local config's `model_routing`, the
// document `fugaro update` publishes from, CS11) and the models the run's recipe
// calls (launchCalledModels), which the launch's grant always covers.
//
// A repository the table does not serve is not judged either: a project that
// publishes no table and one whose every source is admitted to another
// repository are one answer here (infra.ChainPlanFor), because such a run goes
// out on the release-1 bridge exactly as it did (O7, R25) and a model no entry
// matches there is the config's own refusal to make. The table governs a run's
// models only where it serves the run.
func (e *cloudEnv) chainRoutingGate(ctx context.Context, spec *task.Spec) error {
	if e.lc == nil || !infra.ChainPlanFor(e.lc, spec.Repo).Serves {
		return nil
	}
	table := e.routes(ctx)
	for _, model := range launchCalledModels(ctx, e, spec) {
		if _, err := routing.Resolve(table, model); errors.Is(err, routing.ErrNoEntry) {
			return userErr("%w", &noRouteError{model})
		}
	}
	return nil
}

// noRouteError refuses a launch over a model no entry of the table matches.
type noRouteError struct{ model string }

func (e *noRouteError) Error() string {
	return fmt.Sprintf("no model_routing entry matches %s: this run has no source to be served from, so add one with fugaro routing set", oneLineCLI(e.model))
}

// warnEmptyPools is D5127: one line per pool where a model the launch reads has
// only empty pools to go to, or, where no table serves the run, a craft's
// access names one (a credential wins over a pool of its name). It reads every
// model and craft, not only those the recipe calls, so a spare line is possible.
// A route naming the launcher's pool warns only for a launcher known to have
// none. Where no file names a model the run takes one at run time, so every route of
// the table is judged, as chainNamesTheLaunchersPool does.
func (e *cloudEnv) warnEmptyPools(ctx context.Context, spec *task.Spec, warn io.Writer) {
	if e.lc == nil {
		return
	}
	var empty []string
	if infra.ChainPlanFor(e.lc, spec.Repo).Serves {
		table := e.routes(ctx)
		mine := sync.OnceValue(func() bool { return e.mayHavePool(ctx) })
		models := launchRunModels(ctx, e, spec)
		if len(models) == 0 {
			// A pattern resolves to its own entry.
			for _, entry := range table {
				models = append(models, entry.Match)
			}
		}
		for _, model := range models {
			var pools []string
			served, launchers := false, false
			for _, s := range chainGrantSources(table, []string{model}, spec.Repo) {
				switch routing.Kind(s.Kind) {
				case routing.KindLauncherPool:
					launchers = true
				case routing.KindPool:
					pools = append(pools, s.Pool)
					served = served || !e.emptyPool(ctx, s.Pool)
				default:
					served = true
				}
			}
			// Asked last: it is a call to the service.
			if len(pools) == 0 || served || launchers && mine() {
				continue
			}
			empty = append(empty, pools...)
		}
	} else if cfg := launchLevelsConfig(ctx, e, spec); cfg != nil {
		eff, _ := craft.Resolve(launchCraftModelLayers(e, cfg), false)
		for _, name := range config.CraftNames {
			access := eff[name].Access
			if _, held := config.CredentialNamed(e.lc.Credentials, access); !held && e.emptyPool(ctx, access) {
				empty = append(empty, access)
			}
		}
	}
	slices.Sort(empty)
	for _, pool := range slices.Compact(empty) {
		fmt.Fprintf(warn, "warning: pool %s is empty: add an account\n", oneLineCLI(pool))
	}
}

// mayHavePool is whether the launcher's-pool source may serve this launcher:
// true where that cannot be known (an agent's session, a failed read).
func (e *cloudEnv) mayHavePool(ctx context.Context) bool {
	if e.runPool != "" {
		return !e.emptyPool(ctx, e.runPool)
	}
	ctx, cancel := context.WithTimeout(ctx, slipGrantTimeout)
	defer cancel()
	// shortcut: a designated shared pool is not read, so its holder may get a spare line.
	pools, why := personalPoolsRead(ctx, e.lc)
	return why != "" || slices.ContainsFunc(pools, func(p credsvc.PersonalPoolRecord) bool { return len(p.Members) > 0 })
}

// emptyPool reads the published pool first: it is what the service serves from.
func (e *cloudEnv) emptyPool(ctx context.Context, name string) bool {
	if p, found, err := e.policy.read(ctx, e.lc); err == nil && found && p != nil {
		if pub, ok := accountsPoolOf(&localcfg.Config{Pools: p.CraftPools}, name); ok {
			return len(pub.Members) == 0
		}
	}
	p, ok := accountsPoolOf(e.lc, name)
	return ok && len(p.Members) == 0
}

// budgetBranch is the branch the run's identity may push (fb, G6): the branch
// a first run creates, or the one a follow-up continues. Only an implementing
// run has one (an allow-list, so a new mode fails closed). A review run writes
// only comments on its pull requests, an artifact run produces files and an
// evaluate run works on objects the runs bucket already holds: none of them
// pushes — the proxy admits all three with no
// fb and refuses every push of theirs (B1.4).
//
// The branch a follow-up continues is checked here rather than minted
// verbatim. A branch is named by the run id that created it, and the service
// admits that name only when it is not later than the identity's own fr (G6):
// a follow-up launched with a --run-id that sorts before the run it continues
// — the flag is the operator's own text, and prSpec holds it to its shape
// alone — would mint an identity the service refuses at its first call, and a
// refusal there halts the run. So the pairing is refused at the launch, where
// nothing has been signed yet; see the arm below.
func budgetBranch(spec *task.Spec) (string, error) {
	if spec.ReviewPRs != nil || (spec.Mode != "" && spec.Mode != recipe.ModeImplement) {
		return "", nil
	}
	if spec.Branch == "" {
		if spec.RunBranch != "" {
			return spec.RunBranch, nil
		}
		return "fugaro/" + spec.RunID, nil
	}
	root, ok := task.BranchRunID(spec.Branch)
	switch {
	case !ok:
		return "", userErr("the run follows up on %q, not a fugaro/<run id>[--<slug>] branch of this installation, so it may push to no branch", spec.Branch)
	case root > spec.RunID:
		return "", userErr("the run id %s sorts before %s, the run of the branch %s it continues, so the run would carry an identity naming a branch created after the run itself and the credentials service would refuse every call of it; launch the follow-up under a run id after %s, or without --run-id", spec.RunID, root, spec.Branch, root)
	}
	return spec.Branch, nil
}

// budgetPRs are the pull requests the run's identity may write (fpr, G6): the
// one a follow-up continues, or the one to four a review run reviews. A first
// run names none — it opens its own pull request, which is creation rather
// than a write to a pull request that exists — and an artifact run names none
// at all.
func budgetPRs(spec *task.Spec) []int {
	if len(spec.ReviewPRs) > 0 {
		return spec.ReviewPRs
	}
	if spec.PR > 0 {
		return []int{spec.PR}
	}
	return nil
}

// launchIdentityWindow is how long this run's identity may live, measured from
// the moment it is taken: the target job's own timeout, floor'd by the
// launch's own timeout.
//
// It is the ticket's MaxRuntimeSeconds and the sealed token's FX, in one
// function rather than two spellings, because the two mechanisms are one
// identity (R7): a launch that asked the service for one window and sealed the
// other would hand a bridged run an identity of a different length than the
// release beside it gives the same launch.
//
// The window is the target job's own timeout (a long job elsewhere must not
// lengthen it). The launch resolved it already (project_job.go: the workflow's
// own timeouts.total on the job the installation deployed for (profile, entry),
// the number each job is bounded by, so there is nothing to read back from the
// API). A launch that
// resolved no job is refused before this (launchProjectJobFor, J5d-a), so there
// is no repository job to read a timeout from either.
func (e *cloudEnv) launchIdentityWindow(ctx context.Context, slug string, spec *task.Spec, job *launchProjectJob) (time.Duration, error) {
	if job == nil {
		return 0, userErr("%s has no job-shape job to time this launch: run `fugaro update` in its checkout, then launch again", spec.Repo)
	}
	jobTimeout := job.Timeout
	if o := launchTimeoutOf(spec); o > 0 {
		jobTimeout = max(jobTimeout, o+backend.TaskTimeoutSlack)
	}
	return jobTimeout, nil
}

// jobBackendEnvReader is the backend's read of a deployed job's whole
// container environment, when the backend has one at all. It is asked as an
// optional interface, the way internal/cli's upgrade note and lswarn read a
// deployed job: the seam (internal/backend) holds no such read because only one
// of its two backends has a job to read — a Cloud Batch task is started per run
// and keeps none — and a backend that cannot answer is not what refuses a
// launch (Cloud Batch refuses a launch that mints outright, F9).
type jobBackendEnvReader interface {
	JobFullEnv(ctx context.Context, job string) (map[string]string, bool, error)
}

// budgetJobBackend refuses a launch that would mint onto a job that carries no
// budget database (R6, F20), before anything of the mint happens.
//
// A repository's job is re-applied only by `fugaro update` run for that
// repository, so a job applied before the installation had a database carries
// no address in its environment, and it never will until that root is applied
// again. The identity this launch is about to mint would be one the run cannot
// use — it reaches the database through its job's environment, not through the
// token — so the launch would end at the runner's own refusal of exactly this
// state, after the claim and the sealed object were written and the execution
// created (internal/runner's strayTokenNoBackend, which words the same fix).
// Refusing here costs none of that and names the job: the claim goes back and
// no object, no execution and no signed identity are made.
//
// The job read is the one the execution will land on: the shared project job the
// launch resolved by name, else the repository's own job derived from the
// workflow variant exactly as the backend derives it (gcp's jobFor, from the
// same pair). A job that is not deployed at all, and a workflow that is not a
// job name, are left to the launch's own steps, which refuse both with their
// own words — and a read that fails is remote, because whether this launch can
// be accounted for is exactly what cannot be answered then.
func (e *cloudEnv) budgetJobBackend(ctx context.Context, slug string, spec *task.Spec, job *launchProjectJob) error {
	be, ok := e.be.(jobBackendEnvReader)
	if !ok {
		return nil
	}
	name := launchJobName(slug, spec, job)
	if name == "" {
		return nil
	}
	env, deployed, err := be.JobFullEnv(ctx, name)
	if err != nil {
		return remote(fmt.Errorf("whether the job %s this launch would start carries a budget database could not be read, so the launch is refused: %w", name, err))
	}
	if !deployed || env[runner.RTDBURLEnv] != "" {
		return nil
	}
	return userErr("the job %s this launch would start carries no budget database (%s is not set in its environment), and it was deployed by a fugaro update run for %s from before this installation had a database: a repository's job is re-applied only by an update run for that repository, so the budget identity this launch would mint would be one the run cannot use. Nothing is launched: run fugaro update in %s's checkout, which re-deploys the job with the database, then launch the run again",
		name, runner.RTDBURLEnv, spec.Repo, spec.Repo)
}

// launchJobName is the deployed job this launch's execution lands on: the
// profile job the launch resolved by name (J5d-a — every launch runs on one).
// "" where this launch resolved none, which is a launch refused before any of
// these reads (launchProjectJobFor).
//
// Two readers hold it — the mint's budget-database check and the identity ask's
// own (executionServesTheService) — because both ask a deployed job's
// environment about the run they are about to start, and a second derivation
// would be a second answer to which job that is.
func launchJobName(slug string, spec *task.Spec, job *launchProjectJob) string {
	if job != nil {
		return job.Name
	}
	return ""
}

// pairHeadroomCaps is D573's margin: a pair is sampled only when the day has
// this many per-run caps left, in observe and enforce mode alike. Five
// because the day's own cap is the project's guardrail and a sampled pair
// spends two of it beside the runs the owner asked for.
const pairHeadroomCaps = 5

// pairBudgetPrecheck judges whether a sampled pair fits the budget, and
// answers "" when it does or the reason it does not. It is D566's pair
// pre-check — batchBudgetPrecheck with n = 2, one read-only lease of both
// arms' headroom before either starts — followed by D573's margin: the day
// must have pairHeadroomCaps per-run caps left, read through
// budget.ReadDailyHeadroom, which leases nothing.
//
// Every answer but "" is a pair not sampled, never a launch refused: the
// champion goes on alone and on the single pre-check every launch makes
// (D554). An unreadable database is a reason too, for the same reason — and
// --no-budget-check is one as well, because D573 never samples beside a
// skipped check.
//
// Its own notes print to warn, once for the pair, exactly as a batch's do:
// the champion's single pre-check is skipped below (skipBudget), so this is
// the launch's one budget reading.
func (e *cloudEnv) pairBudgetPrecheck(ctx context.Context, slug string, spec *task.Spec, warn io.Writer) string {
	// An installation that cannot mint never reaches a pair (AB4, F7): the
	// launch is refused by the mint, before anything is started. This runs
	// ahead of that refusal (sampledPair judges the pair before the launch
	// block does), so the answer here is the refusal's own reason and not a
	// headroom figure — a figure this read could only take from a database the
	// installation does not have, or from a block that cannot sign what it
	// would mint.
	if _, err := budgetBackendOn(e.lc); err != nil {
		return oneLine(err.Error())
	}
	if e.noBudgetCheck {
		return "the launch skips the budget pre-check (--no-budget-check), and a pair is never sampled beside a skipped pre-check"
	}
	if err := e.batchBudgetPrecheck(ctx, slug, spec.Repo, 2, warn); err != nil {
		return oneLine(err.Error())
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return oneLine(err.Error())
	}
	h, err := budget.ReadDailyHeadroom(ctx, db, budget.PrecheckInput{Project: e.lc.Name, Slug: slug, Capped: true, Now: time.Now()})
	if err != nil {
		return "the day's headroom could not be read: " + oneLine(err.Error())
	}
	if !h.Capped {
		return "the project has no per-run cap and daily cap to measure a margin of"
	}
	if margin := budget.Micros(pairHeadroomCaps) * h.PerRun; h.Remaining < margin {
		return fmt.Sprintf("the day has %s left and a pair is sampled only with %s (five per-run caps of %s) left",
			money(h.Remaining), money(margin), money(h.PerRun))
	}
	return ""
}
