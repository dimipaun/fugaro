// Package runner executes one Fugaro run: bootstrap, implement, review and
// fix rounds, finalize (design §4).
package runner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/headroomproc"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/lock"
	"github.com/dimipaun/fugaro/internal/logtail"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

// Deps is everything a run touches.
type Deps struct {
	Store *runstore.Store
	// CacheRoot is the object root of the runtime cache (OpenRunBucket's
	// RunBucketConfig.CacheRoot); empty means cache/.
	CacheRoot string
	// OpenProvider opens the git provider. It is called once, as soon as
	// the provider's kind is known: before the checkout when ProviderKind
	// or the origin URL's host names it, otherwise right after fugaro.yaml
	// is read, from git.provider.
	OpenProvider gitprov.Opener
	// ProviderKind, when set, names the provider before fugaro.yaml is
	// read, for remotes whose host does not identify it. git.provider
	// must agree with it.
	ProviderKind string
	// RetryDelay is the pause between attempts to open the pull request;
	// zero means 3 seconds.
	RetryDelay  time.Duration
	Agent       agent.Agent
	WorkDir     string   // the repository checkout (baked into the image)
	Remote      string   // cloned into WorkDir when it has no checkout
	StateDir    string   // FUGARO_STATE_DIR; must be outside WorkDir
	Env         []string // the runner's environment, usually os.Environ()
	PathPrepend string   // directory holding the fugaro binary, put first on the agent's PATH
	Log         *slog.Logger
	Now         func() time.Time
	CancelPoll  time.Duration
	// ProvisionTimeout bounds a checkout: clone job's mise install
	// (provision.go); zero means 10 minutes. Tests inject a small one to
	// exercise the bound.
	ProvisionTimeout time.Duration
	// Bucket is the runs bucket, for the branch lock and caches
	// (design §3.3). Nil disables both.
	Bucket *blobx.Bucket
	// Execution is the canonical execution name (backend.ExecID.String()),
	// recorded in result.json; empty for local runs, which skips the
	// duplicate-execution check. Compare with backend.SameExecution.
	Execution string
	// BaseImage is FUGARO_BASE_IMAGE, the base the image was built FROM;
	// it is part of every cache key.
	BaseImage string
	// CacheMaxBytes caps a cache archive; zero means cache.DefaultMaxBytes.
	CacheMaxBytes int64
	// Prices are the backend's list prices for the job's compute; nil
	// means compute is not estimated, as on a local run.
	Prices *backend.Prices
	// ImageInfoPath is the image's build record; empty means
	// DefaultImageInfoPath.
	ImageInfoPath string
	// Project is FUGARO_PROJECT: the Fugaro project this job belongs to.
	// When set, fugaro.yaml on the base branch must name it.
	Project string
	// Local says this process is a local invocation (`fugaro exec
	// --task-file`), as the CLI resolved it (backend.Platform.Local, design
	// compute-backend.md §2.5). It is the exception, not the rule: the zero
	// value means in the cloud, so a caller that forgets the field gets the
	// cloud's checks -- a missing Project fails bootstrap and the
	// routing-refusal escape knob is refused -- rather than a run with them
	// switched off.
	Local bool
	// ManagedSettingsPath is where the managed Claude Code settings are
	// written before each stage; empty means agent.ManagedSettingsPath.
	ManagedSettingsPath string
	// Spend is the job's budget, from SpendFromEnv; the zero value is off.
	Spend Spend
	// Providers are the owner's model providers (local config, never
	// fugaro.yaml). A pin or allow-list entry that is not Claude's must be
	// claimed by one that lists the repository in allow_data_to, or
	// bootstrap refuses the run before any call; the zero value has none.
	Providers map[string]config.ModelProvider
	// SpendErr is SpendFromEnv's error: bootstrap fails with it once the
	// run's record is claimed.
	SpendErr error
	// GatewayUpstream, for tests only, is http://127.0.0.1:<port>: where the
	// gateway sends its calls instead of the real API. Empty is the real one.
	GatewayUpstream string
	// GatewayStageWait, for tests only, shortens how long the gateway waits
	// for a stage's calls in flight; zero is 30 seconds.
	GatewayStageWait time.Duration
	// VertexTokens is the gateway's Vertex credential; nil is
	// google.DefaultTokenSource (the metadata server on Cloud Run).
	VertexTokens oauth2.TokenSource
	// Backend is the project's budget database (BackendFromEnv); the zero
	// value is none, and the run is M9a's. It is used only when the merged
	// budget mode is observe or enforce.
	Backend Backend
	// ClaimedToken is the custom token OpenRunBucket's claim of this run's
	// ticket answered. A ticket is claimed once, so the run holds this
	// identity and claims nothing again; empty where nothing was claimed
	// ahead of the run.
	ClaimedToken string
	// BackendErr is BackendFromEnv's error: bootstrap fails with it once the
	// run's record is claimed.
	BackendErr error
	// CompressionForTest, for tests only, is the value a test's in-memory
	// config gets for agent.compression. It is applied after the config is
	// resolved and validated, so a test's fugaro.yaml never carries the key:
	// config.Validate refuses it while it is reserved (the plan's P11), and
	// what a test reaches through here is a run that is fully wired but
	// could not be asked for from repository content.
	CompressionForTest string
	// StartHeadroom, for tests only, starts the compression sidecar in place
	// of headroomproc.Start, so no test spawns a real process. Like every
	// Deps field it is built by Fugaro's own bootstrap code (cmd/fugaro,
	// internal/cli), never from repository content, so nothing on a run's
	// branch can reach it.
	StartHeadroom func(context.Context, headroomproc.Options) (SidecarProcess, error)
	// WrapUpBound, for tests only, shortens how long a wrap-up turn may run
	// before the coder stage ends (rule 3). The owner's own bound is fifteen
	// minutes, which no test can wait for; zero means that bound.
	WrapUpBound time.Duration
	// UpgradedDir and UpgradedSha, when set, are the read-only install a
	// self-upgrade left (selfupgrade.EnvDir and EnvSum, set by exec before it
	// re-execs): before every stage the runner checks the directory still
	// holds exactly that binary. The job runs as one non-root user, which
	// could undo the read-only mode and write its own tool beside the binary
	// for a later review or finalize stage to find (F33). Empty is a run
	// that never upgraded, and nothing is checked for it.
	UpgradedDir string
	UpgradedSha string
	// ClaudeDir and ClaudeSum, when set, are the read-only install of the
	// release's Claude Code exec fetched before the run started
	// (selfupgrade.EnsureClaude, D3466): the directory is already first on
	// every stage's PATH (PathPrepend, built by exec), and before every stage
	// the runner checks it still holds exactly that one binary — a tool
	// planted beside it, or a file written over it, would be what the next
	// stage runs (F33). Empty is a run that kept the image's own claude.
	ClaudeDir string
	ClaudeSum string
}

type run struct {
	claimNonce string // the nonce this process's claim was made with
	d          Deps
	rec        *runstore.Record
	spec       *task.Spec
	taskDigest string // of the task.json bytes spec was parsed from
	// claimedTask is the task digest the claimed identity names, or "".
	claimedTask string
	// pluginDirs are the laid-out plugin folders of the task's pinned skill
	// set (skills.go), passed to coding stages; nil when it pins none.
	pluginDirs []string
	// sessionSkills is what each session loaded, by session ID: a fix resumes
	// the session implement loaded its skills in (craftskills.go).
	sessionSkills map[string]sessionSkills
	// slug and runID are the run's own names, set at launch for a run whose
	// identity is claimed before its store exists — the bucket opens on the
	// run's token, so what the store would have said is known first (RS4).
	// A run with a store reads them from it (runKeys).
	slug  string
	runID string
	cfg   *config.Config
	wf    config.Workflow
	// cfgRes is how cfg was resolved: the layer each key cfg carries came
	// from (resolveConfig, set beside cfg). It is read to name the layer the
	// run's own timeouts.stage came from, which is the source of the bound a
	// dropped governance.stage_timeout is recorded against (T7.6), and to tell
	// a workflow's own `commands.reports` from the defaults filled in behind it
	// (bootstrap, verify.Settings.ReportsDeclared); it is nil only for a run
	// that resolved no config.
	cfgRes *config.Resolution
	// rawAuth is the retired agent.auth the document a local run resolved still
	// writes, read from the document's own bytes (config.RetiredAuthOf) because
	// config.Resolve drops the key on every ref (D3762). It is the exec hold
	// (R8, D3764): a local `fugaro exec` run authenticates exactly as it does
	// on main, so modelAuth answers this where a cloud run reads no auth at
	// all. It is empty for a cloud run and for a local file that writes none,
	// which is a Vertex run on the developer's own credentials.
	rawAuth string
	// providers are r.d.Providers with the project layer's claude_models
	// merged in (config.ApplyClaudeClaims), set once in resolveConfig --
	// the one place both entry points (bootstrap and readBaseConfig)
	// resolve a config -- and read by every rule that asks which route
	// serves a model, planOf's first-line decision included. It is never
	// written into the environment: internal/infra/spec.go writes
	// FUGARO_MODEL_PROVIDERS from the local config alone, so the claim
	// travels with the layer, which is re-read on every launch.
	providers map[string]config.ModelProvider
	// plan is the loop after implement, from the recipe resolved at
	// bootstrap (resolveRecipe) and the review levels resolved with it
	// (resolveLevels), with its rounds decided (planOf); it always ends with
	// a review step.
	plan []planStep
	// rcp is the recipe the run resolved at bootstrap (resolveRecipe), kept
	// because the review levels are resolved against it and its steps are
	// what the plan is built from.
	rcp *recipe.Recipe
	// derived is whether rcp is the catalog's own `default`, the one recipe
	// whose first_line step runs only when a layer turns level 1 on
	// (config.LevelInputs.CatalogDefault).
	derived bool
	// levels are the run's three review levels, resolved by resolveLevels
	// inside resolvePolicy (config.ResolveLevels, L3.1): which levels run,
	// the model, effort and focus each one runs with, and whether the recipe
	// has no step for it. The plan is built from them (planRecipe) and every
	// review stage reads its own level here.
	levels config.Levels
	// gateSteps are the recipe's leading check steps (gate.go), run before
	// implement; nil for a recipe with none.
	gateSteps []recipe.Step
	// gateHandBack is the account the check gate wrote for a first run whose
	// autofix took implement's place, as a reader of the file gets it back,
	// and gateHandBackSHA the commit it was written on. Both are "" for every
	// other run. refreshGateHandBack rewrites from them at finalize, where the
	// account written before the review loop is stale whenever a fix round
	// committed on top of the autofix (handback_part.go, LV5.1).
	gateHandBack    string
	gateHandBackSHA string
	// stateCleared is set once clearStateDir has run, and answerStored once
	// followup.md is in the run's prefix (storeAccount).
	stateCleared, answerStored bool
	// digest is whether the resolved recipe's first step is the digest step
	// (recipe.UsesDigest, T3.1): a report run, whose first step the runner
	// executes itself -- the reports it writes are its own work, with no
	// model call and no implement stage (digest.go, T3.2). Set once at
	// bootstrap, from the recipe the run resolved.
	digest bool
	// diagnose is whether the resolved recipe's one step is the diagnose
	// step (recipe.UsesDiagnose, T-TC3): a cloud diagnosis, whose one model
	// stage the runner runs in commands.render's place — the bundle it reads
	// and the answer it writes are its own work, and no command of the
	// repository's runs at all (diagnose.go, T-TC4, D2402). Set once at
	// bootstrap, from the recipe the run resolved.
	diagnose bool
	// judgeModel is the merge-judge craft's model when the recipe judges and a
	// layer named one, "" otherwise: the judge then runs the coder slot.
	judgeModel string
	// selectorModel is judgeModel for the test-selector craft, set only for a
	// workflow with test_selection.
	selectorModel string
	// tests is the run's test selection (selection.go).
	tests testSelection
	// actionsToken reads the repository's full CI. It is the runner's alone:
	// nothing puts it in the agent's environment (testprepare.go).
	actionsToken gitprov.TokenSource
	// rebase is whether the resolved recipe's one step is the rebase step
	// (recipe.UsesRebase, E5): the run puts its branch on its base, resolves
	// the conflicts, runs the workflow's tests again and pushes — with no
	// coder pass and no review (rebase.go). Set once at bootstrap, from the
	// recipe the run resolved.
	rebase bool
	// commitReports is whether the resolved recipe's first step is the
	// commit-reports step (recipe.UsesCommitReports, periodic-reviews R9): the
	// run commits the stored reports the launcher handed in (spec.Reports) into
	// the project's designated folder, with no model call and no implement
	// stage (reports_commit.go). Set once at bootstrap, from the recipe the run
	// resolved, together with reportsDir.
	commitReports bool
	// reportsDir is the folder the run commits those reports into, resolved
	// with commitReports from the published policy's reports_commit at
	// bootstrap (reportsCommitDesignation): relative to the checkout, never
	// absolute and never carrying a ".." segment, which is what the
	// designation's own path check and the step's symlink walk both hold it to.
	reportsDir string
	// review is whether this run is mode: review (reviewmode.go, Task 12
	// of the generic-tool plan): set from spec.ReviewPRs at bootstrap,
	// before the recipe is resolved, the same way follow is set from
	// spec.IsFollowUp(); cross-checked against the resolved recipe's own
	// Mode once it is known, since the two must always agree.
	review bool
	// reviewSpec is what this run's reviews are checked against (taskspec.go):
	// the brief the pull request was written for, the follow-up's own text
	// beside it and the plan task the brief names. It is read once at
	// bootstrap and before any agent stage — the run's own task, the root
	// task the branch names for a follow-up, or the block the launcher wrote
	// for a launched review — and never from the branch under review, which
	// the run's own agent controls (R16).
	reviewSpec *task.ReviewSpec
	// inRunAgainst is what this run's review rows record they were checked
	// against (RA2, R8). It is resolved once, where the shared review brief is
	// built (reviewTaskBlock), from the same answer that brief's task block is
	// built from, so the prompt a round read and the row it wrote never
	// disagree. Nil until then, and for a run that never reaches a review.
	inRunAgainst *runstore.Against
	// reviewHeads is what bootstrap's checkReviewPRs resolved for a review
	// run: one entry per spec.ReviewPRs, in order, each already past the
	// fork and open checks. Empty for any other run.
	reviewHeads []reviewHead
	// commentsFailed are the pull request numbers whose review comment
	// (reviewmode.go, postReviewComments) failed to post; reported in
	// review mode's report.md, never retried in a loop.
	commentsFailed []int
	// bounce counts how many times a senior rejection has sent the run back
	// to the cheap loop (review: {bounce: first_line}); 0 until the first
	// one. Stamped onto each first-line ReviewSummary (firstLine) so the
	// record shows which cheap loop a review followed.
	bounce int
	repo   *gitops.Repo
	// cloned is whether the checkout this run works on is one it cloned for
	// itself, rather than a tree the image laid down (openBakedCheckout,
	// checkProjectCheckoutOrigin). It is what the clone's shape follows — the
	// blobless clone, the `mise install` before the first stage, the fetches a
	// follow-up and a review read their base through — and it is a fact about
	// the tree this run found, never a value in the job's environment: what
	// decides is whether a usable tree is there (CF1, D3440).
	cloned bool
	// bakeDiscarded is whether the tree the image laid down was removed and
	// this run clones instead (discardBakedCheckout). It is what tells the two
	// ways a cloud run comes to `cloned` apart: a job whose image baked a
	// checkout carries no FUGARO_REMOTE — the deployer writes one only on a job
	// whose image holds none — so for that one the tree that went was the only
	// thing naming the repository, and the clone URL is computed where no tree
	// is (cloneURL, CF1).
	bakeDiscarded bool
	// jobDir is the work directory the job started in, before any adoption of
	// a tree the image laid down (openBakedCheckout and
	// checkProjectCheckoutOrigin rewrite Deps.WorkDir when they adopt one). A
	// run that discards an unusable tree clones here.
	jobDir string
	env    []string
	// mixedStages are the stages of this run that run on a stage-scoped
	// Claude OAuth account of its own instead of the run's own credential,
	// keyed by stage (docs/mixed-credentials/spec.md §11, the owner's B0
	// ruling). It holds at most the senior review and the adversarial review,
	// and it is empty for every run that does not mix credentials. It is read
	// once at bootstrap (resolveMixedStages, agentenv.go) and never changes: a
	// stage's environment, its pins and its managed settings all read it, and
	// they have to read one answer.
	mixedStages map[string]string
	// unfencedOnce carries the one warning a run whose agent stage cannot be
	// isolated prints (fence.go, warnAgentUnfenced): the stage runs every
	// round, and the reason is a fact of the run.
	unfencedOnce sync.Once
	// egressList and egressSock are what this run's fenced commands may reach
	// and where: the hosts the job's entry declares on the published node, and
	// the runner's egress listener under the state directory (isolation.go,
	// fence-egress R7). Empty for a run with no list, which starts no listener
	// and passes neither to the fence.
	egressList []string
	egressSock string
	// egress is the run's listener on egressSock, nil when it started none; it
	// is closed with the run (closeEgress).
	egress *egress
	// provNet is the proxy of a local run's mise and warm, nil on any other.
	provNet *provisionProxy
	secrets []string
	budget  Budget
	// stampHooks and runnerHooks are the two hook directories bootstrap wrote
	// for this run's commits (writeStampHooks): the agent's stages commit
	// under stampHooks, chained to the repository's own hooks, and the
	// runner's own commits under runnerHooks, which chain nowhere. stampAuthor
	// is the author its commits claim, nil for a run that names none. All
	// three are empty for a run that never stamps — a review or an artifact
	// run, whose commits are not the run's (A3).
	stampHooks  string
	runnerHooks string
	stampAuthor *gitops.Person
	// secretFiles is the directory the run's own file secrets were written in
	// (secretfile.go's secretFileRoot), empty for a run that declares none.
	secretFiles string
	// secMu guards secrets and secretNames: the budget session registers a
	// refreshed ID token from its own goroutine.
	secMu sync.RWMutex
	// secretNames is the variable a secret's value came in under, by value.
	secretNames map[string]string
	// publicForms is, for each form of a secret already looked up, whether it
	// is public (scanwork.go). Touched as checkpointState is.
	publicForms map[string]bool
	// spend and policy are the run's effective budget, merged once at
	// bootstrap (resolvePolicy) from the ceiling, the default branch and
	// the run's own fugaro.yaml. Nothing recomputes them, so an edit of
	// fugaro.yaml during the run changes neither.
	spend  Spend
	policy policy.Effective
	// govLayers are the four layers the policy merge consumed, kept as they
	// were handed to it: the effective policy cannot say which of them asked
	// for a governance key, and a build whose hook ignores governance resolves
	// none of them, so the layers themselves are what "somebody wrote this"
	// has to be read from (governance_hook.go, noteIgnoredStageBound).
	govLayers []policy.Layer
	// ceiling is the layer the merge started from: the job environment's
	// budget, or — when the project has published a policy — the policy node
	// (resolvePolicy). Error messages name the right one.
	ceiling policy.Layer
	// projPolicy and ident memoize the run's read of the project's policy and
	// the Firebase identity it is read with, so the node is read once, decoded
	// once and its token taken once (projectpolicy.go).
	projPolicy policyRead
	// projects is the service's answer for project patterns, nil until asked.
	projects projectpolicy.ProjectResolver
	// routedClaude is the switch applyRouting applied to this run's pins, nil
	// when it applied none (no switch, or a state with nothing to act on: the
	// gateway off, via direct, via auto under a Vertex run or with an Anthropic
	// key in the job). A pin written after that loop — a replay arm's
	// challenger, which can only be written once the levels are resolved — is
	// routed through this (routeModel), because a pin the switch names has to
	// name the route's own ID wherever it is written: the run would otherwise
	// carry two spellings of one model, and the gateway would have no route for
	// the one the arm's stage pins (abreplay.go's applyReplayLevel).
	routedClaude *config.RoutingClaude
	// job is the identity this run adopted from the Cloud Run job it is in,
	// computed and matched in admissionCheck (projectjob.go, plan task 3.3):
	// the (profile, catalog entry) of a profile job (J1) — a job whose name
	// holds no provider, no account and no review twin, so its readers ask for
	// those through the functions that know them (runKind, reviewClassRun).
	// A zero value means the run is in a per-repository job — or is not on
	// Cloud Run at all — and r.job.Profile == "" is how every reader tells
	// them apart (projectJob). It is written once, before any git credential
	// exists, and never from the environment: the provider, the admission and
	// the clone URL of a project job all come from it.
	job          jobTriple
	ident        budgetIdentity
	defFile      defaultBranchData
	instructions string
	reviewFile   string
	stageN       map[string]int
	// accounts is the ordered failover the stage-start account choice keeps
	// for this run (accountchoice.go, D874): off unless the owner's published
	// policy turns it on, and the account each stage has reached.
	accounts accountChoice
	// pools is the ordered failover the stage-start pool choice keeps for this
	// run (poolchoice.go, MC5): off unless a craft's access names a pool, and
	// the member each stage has reached.
	pools poolChoice
	// recipeCap is the recipe's own output cap by role (recipeOutputCap).
	recipeCap config.RoleTokens
	// mu guards halt, cancelled, environment, memoryKills, failReason, failClass, tokens,
	// gatewayTokens and haltStage: the cancel watcher and, with the gateway, its halt
	// callback record into them from other goroutines. Whichever of a halt
	// and a cancel is recorded first wins (see haltNow and markCancelled).
	mu sync.Mutex
	// failClass is the class of the reason in failReason, when the site that
	// recorded the failure could name one: the two are one fact, so they are
	// written together by failWithClass and the first failure keeps both.
	failClass  failure.Class
	failReason string
	cancelled  bool
	halt       *runstore.Halt
	// environment is that stopForEnvironment stopped the run; memoryKills counts
	// the verifies memory killed under (watchMemory).
	environment bool
	memoryKills int
	// haltDone is closed by the first halt recorded (recordHaltLocked), so a
	// caller waiting outside a stage stops at once: the credential wait
	// (C1.17) sleeps for a reset that may be hours away, and nothing else
	// would end it. It is never closed twice and never nil'd after Run
	// creates it, so it is either open (no halt) or closed (halted).
	// Guarded by mu; created by Run.
	haltDone      chan struct{}
	tokens        int64                   // the stages' tokens so far, for the token cap
	gatewayTokens int64                   // the last stage's tokens as the gateway counted them
	haltStage     context.CancelCauseFunc // the running stage's cancel; nil between stages
	// stageExtra, when set, is called once after each stage's agent
	// returns, and says what the gateway saw: violations of the stage's
	// rules (the first fails the stage) and its token count.
	wroteManaged bool // this run wrote the managed settings file (guarded by mu)
	// warnedManagedWrite is whether the one line about a local run's managed
	// settings that could not be written has been logged: every stage writes
	// the file, and the machine either holds the directory or does not
	// (guarded by mu).
	warnedManagedWrite bool
	warnedKnob         bool // the routing-settings knob's Cloud Run warning was logged
	// ignoredGovernanceSaid is whether the untagged build's one line about the
	// governance block it ignores has been written: the line is about the
	// build, so a run says it once however many stages it has (guarded by mu).
	ignoredGovernanceSaid bool
	// checkpointCall is whether the halt this run ended on left a checkpoint
	// report for the stopping agent to answer, which is what the checkpoint
	// stage runs for (governance_hook.go, checkpoint_stage.go, T7.3). It is
	// set only by a stage hook's own decision, so a stop no checkpoint call
	// may follow — a stage's own timeout, a cap, the review-scope stop —
	// leaves it false (guarded by mu).
	checkpointCall bool
	stageExtra     func(stage string) (violations []string, tokens int64)
	// sess is the run's session with the budget backend; nil when the run
	// has none. frozen is set when the agent loop is over, after which a
	// halt from the backend changes nothing. Both guarded by mu.
	sess   *budget.Session
	frozen bool
	// slip is the slip this run claimed at its start and the beat that keeps
	// the credentials service warm for as long as it lives (DS1.5, D1933,
	// D1934); nil for a run that holds none, which is every run of an
	// installation the launcher was granted no slip for. slipMu guards it,
	// because the beat's own goroutine runs while the run goes on.
	slip *slipHold
	// wsSlip is the workspace's own slip, claimed at bootstrap from the id the
	// launcher was granted (creds.PersonSlipEnv, WC8) and presented to the
	// workspace's service alone (R4). It is a second hold rather than the same
	// one because the two slips have two grantors and two claim secrets, and
	// they travel under two pairs of headers exactly so that no call can carry
	// the wrong one; nil for a run the workspace granted no slip, which is
	// every run of a member whose launcher holds no personal token. slipMu
	// guards it with slip above.
	wsSlip *slipHold
	slipMu sync.Mutex
	// credRoute is the run's read of its own credential route record — read
	// once for the whole run (gateway.go's credentialRoute) and asked at least
	// twice: for the service the run's forge traffic goes to (WS18) and for the
	// gateway's upstream (WS11). Guarded by mu, and routeRead says the read is
	// done, so the route and the error beside it are the answer.
	credRoute    creds.Route
	routeReadErr error
	routeRead    bool
	// workspaceBeat is the keep-warm beat this run sends to its workspace's
	// credentials service, or nil for a run whose route record serves no kind
	// there, a run whose agent.workspace_beat is off, and a local run — which
	// is not routed at all (WS13, R10). workspaceMu guards it, because the
	// beat's own goroutine runs while the run goes on.
	workspaceBeat *workspaceBeat
	workspaceMu   sync.Mutex
	// The gateway, when the budget is on for an api-key or vertex run, and
	// what its stages cost; all guarded by mu. gwUsed is the money its calls
	// settled -- the run's billed model spend -- and gwNotional is the tier-A
	// part of them, which is the subscription's and never the run's (C1.16,
	// D140): the two are disjoint, and their sum is the run's whole model
	// figure (record.CostUSD, cost.model_usd). Only a cascade run's calls
	// carry a tier, so gwNotional is 0 for every other run.
	gw *gateway.Server
	// compression is the context-compression sidecar Claude Code's calls go
	// through first, or nil when the run has none: startCompression sets it
	// from the sidecar it started, and it is what agent.BuildEnv and
	// writeManagedSettings point Claude Code at. No real run can have one
	// yet -- agent.compression is still refused by config.Validate (the
	// plan's P11) -- so Deps.CompressionForTest is the only way in.
	compression *agent.CompressionProxy
	// sidecar is the process behind compression, nil when there is none; it
	// is what fails a stage the sidecar dies under (watchSidecar) and what
	// stopCompression ends at run end.
	sidecar        SidecarProcess
	sidecarStopped bool
	gwAgent        *agent.Gateway
	gwClosed       bool
	gwUsed         pricing.Micros
	gwNotional     pricing.Micros
	// gwFallback is the part of gwUsed that bought a fallback: the calls the
	// credentials service served from a source that is not its chain's first
	// and a metered source paid for (C1, CS8, D140). It is the ledger's
	// figure and not a sum of the stages' (recordLedgerCost), and it is a
	// part of the run's model money -- cost.fallback_usd -- where a fallback
	// a subscription served is notional and counted nowhere.
	gwFallback pricing.Micros
	// chainSource and chainFallback are what the credentials service's
	// answers have said about the stage running now (C1's ChainAnswer, CS8):
	// the source of the last call it answered -- nil when it answered none of
	// them -- and whether any call of the stage came from a source that is
	// not the chain's first. The gateway calls the hook once per answered
	// call, from its own goroutines, so both are guarded by mu; a stage's row
	// takes them and clears them (cost.go's stageTiming, stephook.go's
	// stepTiming), which is what makes them the stage's own.
	chainSource   *routing.SourceName
	chainFallback bool
	// direct is the model spend of the stages a stage-scoped Claude OAuth
	// account served -- a mixed run's review and adversarial stages
	// (docs/mixed-credentials/spec.md §11). The gateway saw none of their
	// calls, so nothing settles them: their figure is Claude Code's own result
	// event, recorded here by recordAccountStageCost, and it is in
	// record.CostUSD and cost.model_usd beside the ledger's two (P11, P12).
	// All of it is notional -- the subscription paid it -- so it is in no
	// total and against no cap (P15).
	direct pricing.Micros
	// gwCacheRead and gwCacheWrite are the run's prompt-cache read and write
	// token totals, taken from the gateway's ledger when it closes: what the
	// run's record carries so a reader can see whether the cache behaved as
	// the design's compression risk (§3) says it should (P12).
	gwCacheRead  int64
	gwCacheWrite int64
	lastStage    *gateway.StageReport
	modelBy      map[string]pricing.Micros
	routeBy      map[string]pricing.Micros
	// stepSpend is what a mode: evaluate run's registered step has spent and
	// how many calls it made, accumulated by DirectCall (directcall.go). The
	// gateway's own accumulators above cover it too, but a stage's timing is
	// the sum of ITS calls and not of the run's, and nothing beside the step
	// makes one in that mode (stephook.go's stepTiming).
	stepSpend stepSpend
	// modelTokens is the run's token counts by model, from whichever path
	// filled them: the gateway's per-call usage under the model it priced
	// each call for, taken from its ledger when it closes, or, with no
	// gateway, the agent's own per-model usage, taken stage by stage (G1.2,
	// F8). The record carries them so `fugaro estimate` can price the run's
	// own usage again on another model. Empty until one of the two fills it,
	// which for a gateway run is its last step, as the cache totals beside
	// them are.
	modelTokens  map[string]runstore.ModelTokenCounts
	routed       bool // the gateway has provider routes, so route_by exists
	reported     pricing.Micros
	unreconciled pricing.Micros
	unparsed     int
	// reportedBy, tableLoBy and tableHiBy are the run's provider reports and
	// the price table's band behind them, by serving model, and
	// unreportedCalls counts the settled calls that came back with none:
	// the ledger's figures, taken when the gateway closes (F24, D2650).
	// They are the ledger's and never a sum of the stage reports, which do
	// not hold a call that settled after its stage's wait ran out -- such a
	// call is in the ledger's figures and in no report, so adding the two
	// would count it twice (SA1.5).
	reportedBy      map[string]pricing.Micros
	tableLoBy       map[string]pricing.Micros
	tableHiBy       map[string]pricing.Micros
	unreportedCalls int
	// serviceTiers are the service tiers the run's calls came back at that
	// the price table has no multiplier for, from every stage's report:
	// those calls were charged conservatively rather than failing the
	// stage, and the record carries the names so the figure they are in
	// explains itself (gateway.StageReport's ServiceTiers, design §6.1).
	// The set is bounded when the record is written, not while the run goes
	// on (gateway.ServiceTierSet.List).
	serviceTiers gateway.ServiceTierSet
	provider     gitprov.Provider
	providerKind string
	providerFrom string // where providerKind came from, for mismatch errors
	// identity is the author and committer this run's commits carry: nil
	// until resolveCommitIdentity reads one from the provider (a GitHub
	// App's bot account), and gitops.Identity for every run without one.
	identity   map[string]string
	credURL    string          // scheme://host of an HTTPS origin; "" when git needs no token
	auth       gitprov.GitAuth // current git credentials
	authWarned bool            // whether a mid-run refresh failure has already been logged
	// proxied is whether this run's Bitbucket access goes through the loopback
	// forwarder (B1.7): the published node's bitbucket_token block admits this
	// repository with proxy: true AND the installation has its credentials
	// service on (G9, G15). admissionCheck is what decides it -- it is the
	// one read of the node -- and the forwarder, the credential URL, the
	// provider and the git environment all read it.
	proxied bool
	// forward is the loopback forwarder a proxied run's git and Bitbucket API
	// calls go through (gateway.GitForward, B1.6), nil for every other run.
	forward *gateway.GitForward
	// forwardClosed makes the forwarder's close the once-and-once the
	// gateway's is: the deferred cleanup is the one caller that reaches it
	// today, and a second one would stop a listener whose run is over while
	// a forward is still in flight.
	forwardClosed bool
	tail          *LogTail // output of the first failed stage, for the draft PR
	// hintLogged makes the no-network hint a line the run's log carries once,
	// however many of its report sites call logTail (finalize and a follow-up
	// each do).
	hintLogged bool
	lock       *lock.Lock // the branch lock, while held
	// owned is whether this execution owns result.json: it created the
	// first record, or found one naming itself. Until then the record is
	// only ever created if absent, never overwritten (design §4.7).
	owned  bool
	caches []cacheSlot // the cache entries restored, for writeback
	// secretBuild is set once a build holds a publication secret: it may have
	// written it under a cached path, which a later run's agent would restore.
	// An early build sets it under lazyMu, where a lazy warm reads it.
	secretBuild bool
	// early is the early publishes' state (publish_early.go).
	early earlyPublishState
	// lazy holds the entries with shards, restored when a shard runs
	// (cachelazy.go); lazyMu guards it and caches against the hook.
	lazy      []cacheSlot
	lazyMu    sync.Mutex
	runCtx    context.Context // the run's own context, which a lazy restore's bound derives from
	cacheBase string          // the base-image part of every cache key
	toolchain string          // the toolchain part of every cache key (toolchainHash)
	// sessionID is the session the latest implement or fix stage's result
	// reported: the one the next fix resumes, and the one saveSession
	// uploads as the run's session.
	sessionID string
	// reviewSession is the session the latest review stage ran in (C1.17,
	// D138). It is saved too, under its own objects, and never becomes the
	// run's session: a review runs in a session of its own, and a follow-up
	// resumes the work, not the review of it.
	reviewSession string
	// follow is a follow-up's state; nil for a first run.
	follow *followState
	// shadow is whether this run is a challenger arm (shadow.go): its task
	// carried ab.publish: none, so nothing of it reaches the developer —
	// no push, no pull request, no comment, no git credential the agent
	// could push with. It is set at bootstrap, before the provider is even
	// opened, and never cleared.
	shadow bool
	// ab is the ab: block of the project layer this run read, nil when the
	// layer has none (or none applied): the list a challenger must be a
	// member of at bootstrap (applyChallenger), and what the one D522
	// capability line is about (noteIgnoredAB).
	ab *config.AB
	// abSaid is whether that line has been written; guarded by mu, for the
	// same reason as ignoredGovernanceSaid: it is about the build, so a run
	// says it once.
	abSaid bool
	// championCoder is a challenger arm's champion coder model, the one the
	// plan is derived from (applyChallenger); the routing switch rewrites it
	// with the run's own pins (pinSlots). Empty for every other run.
	championCoder string
	// replay is the review level a reviewer arm replays (abreplay.go, D728),
	// empty for every other run: a challenger whose pair varies a review slot
	// runs no coding loop at all — it reviews the champion's recorded patch at
	// this level with the challenger model and publishes nothing (B1.2). It is
	// set at bootstrap, before anything reads a model, and never cleared.
	replay policy.Level
	// msgs is the message channel (messages.go): what this run has read out
	// of its message prefix, what a coder stage has been given, and what the
	// record says about each message. It is opened once at bootstrap, and it
	// is the only authority for what has been delivered (F13).
	msgs messageState
	// pr is the early draft pull request's state (prflow.go).
	pr prFlow
	// baseSHA is the base branch's commit as bootstrap fetched it (the
	// local origin/<base> read right after the fetch, before the agent
	// runs), and startSHA the run branch's first commit, read right after
	// the checkout; both empty for a follow-up, which never checkpoints. A
	// checkpoint's scans, schedule and "ahead" check use these, never a ref
	// name such as origin/<base>: the agent controls the checkout while a
	// stage runs and could repoint a local ref, but not these already-read
	// values (checkpoint.go). They differ when the run starts from another
	// ref than its base branch (--ref develop with base_branch main).
	baseSHA, startSHA string
	// readonly is readonly_paths as the start commit's fugaro.yaml names it,
	// read once (readonlyRead); what the guard put back is on the record.
	readonly     []string
	readonlyRead bool
	// readonlyErr keeps a config refusal, so the line prints once.
	readonlyErr error
	// commitOf reads a ref's commit at bootstrap; nil is the repo's own. A
	// seam: a failed read has no honest way to be made in a test.
	commitOf func(context.Context, *gitops.Repo, string) (string, error)
	// verifySettings is the verify settings bootstrap resolved from the
	// workflow, handed to this run's own verifies from memory so a workflow.json
	// the agent rewrites reaches neither the command nor the shard selection
	// (R8, D3977). Nil for a run that resolved none.
	verifySettings *verify.Settings
	// knownNonce fences the known-failing names in every stage's system prompt.
	knownNonce string
	// runnerVerifies are the records this run's own verifies returned in this
	// process, appended as they come back (noteRunnerVerify). They are the only
	// records readiness counts (R8, D3980): the files in the state directory
	// stay there for the report and `runs show`, and a record the agent wrote
	// never decides the outcome.
	runnerVerifies []verify.Record
	// inherited is an earlier run's chain of passed tests, oldest first, which
	// this run trusts beside its own (inheritVerifies).
	inherited []verify.Record
	// verifiesMu guards runnerVerifies and inherited: the verify server appends while the
	// checkpoint goroutine reads for the status section.
	verifiesMu sync.Mutex
	// freezeFn is the seam a test replaces; nil is freezeFence.
	freezeFn func(pid int) (func() error, error)
	// finalVerifyRan is whether the run's own final test verify returned a
	// record at all. A run whose budget left only the finalize reserve makes
	// none, and its readiness reason says so (ReasonNoFinalVerify, R8).
	finalVerifyRan bool
	// narrowBase is the commit a first run's review range starts from when
	// it was narrowed to the run's own commits (diffbase.go,
	// narrowReviewRange), "" when the range is origin/<diffBase>. It is set
	// once, between stages, so no checkpoint goroutine reads it mid-write.
	narrowBase string
	// narrowText is narrowSummary's line, read once at finalize for both the
	// status section and the report.
	narrowText string
	// binariesAdmitted are the binaries this run added at a path the project's
	// policy admits, both readings together, sorted (stray.go's
	// admittedBinaries). The two checks fill it at finalize and the pull
	// request's status section reports it, so a reader knows an unreadable file
	// is in the diff (D993); it is empty for a run that added none, which is
	// every run whose task was not an asset.
	binariesAdmitted []string
	// promote is the run's promote pass (fugaro run --promote, LV7.1),
	// resolved once from the checkout at the first brief (promoteRun) and read
	// again at finalize, where the branch's own items answer what the run did
	// with the area's debt: nil for every run whose task carries no promote
	// block, which is every run that is not raising an area's level.
	promote *promotePass
	// rigorCfg is the run's rigor configuration *as the base branch has it*
	// (docs/rigor-modes D25), read once at bootstrap and reused at every
	// later moment (rigor.go); rigorRev is the revision it was read from, ""
	// when the read could not be made, which the record leaves `revision`
	// absent for. It is deliberately not r.cfg's own rigor: for a first run
	// r.cfg comes from the checked-out ref, which is the artifact under
	// review, and the mode must not come from there.
	rigorCfg rigor.Config
	rigorRev string
	// layersRigor is the mode the layers alone resolved at the moments that
	// have run — the run's own request left out (rigor.LayersRigor) — and it is
	// set only when that request took the run *below* them. It is the mode
	// whose floor holds beside the requested one's: a request lowers a mode and
	// never a floor (D8, LF5), so reading only the row of the mode the request
	// chose would lower one (policy.Effective.ReviewFloorFor,
	// resolveLevelsForcing). A request that took the run to hotfix sets none:
	// hotfix reads its own row and nothing beside it (the owner's ruling of
	// 2026-11-20).
	layersRigor rigor.Rigor
	// baseCfg is the whole resolved configuration the base branch's
	// fugaro.yaml produced at bootstrap, of which rigorCfg is the mode's
	// half: the triage stage's switch is the other key read from there and
	// not from the checkout (D1854, triage_stage.go), and reading it from
	// out.Cfg is what makes it the base's answer rather than a second read
	// of the same file. It is nil exactly when the base could not be read or
	// did not resolve — the run then has no base file to read a switch from
	// and does not triage, which is the strict direction.
	baseCfg *config.Config
	// triageRounds is the triage rounds this run has recorded, in the order it
	// ran them: the raw list the record's block is rebuilt from (triage_stage.go),
	// kept here rather than appended to the block because runstore.NewTriage is
	// what bounds and clips it and a second append would build on the bounded
	// list.
	triageRounds []runstore.TriageRound
	// deferred is the deferrals that took effect, in the order the findings were
	// first deferred in, across every round and level (T-TR7b, D1850). It is the
	// raw list the record's block is rebuilt from wherever it changes — a judged
	// round's placements, and the round no judge weighed that takes a finding
	// back (forgetRoundDeferred) — for the reason triageRounds is: NewDeferred is
	// what bounds and clips it, and a second append would build on the bounded
	// list.
	deferred []runstore.DeferredFinding
	// rigorRaise is the last raise the run's mode took during the run, set by
	// the moment that took it (noteRigorRaise, rigor.go) and nil while the mode
	// has never risen above the one bootstrap resolved. It is kept here because
	// the record's block carries no per-moment history: which moment raised the
	// mode is what readiness reads (T3.5, outcome.go).
	rigorRaise *RigorRaise
	// lastSenior is the last review round the level that decides readiness
	// recorded as the loop read it: the findings the record's summary only
	// counts, kept because the mode's threshold table reads their scores
	// (outcome.go, T3.1). It is the round decidingReview(r.rec.Reviews)
	// returns, which is the only one readiness reads: level 3's where it ran,
	// level 2's otherwise, and level 1's where no outer level ran at all.
	lastSenior seniorRound
	// firstLineLast is level 1's own last round, kept for the same reason
	// seniorLevelLast is: lastSenior holds it only where the cheap loop decides
	// readiness itself, and a run the stop ended before an outer level could
	// start has no outer round for readiness to read. Without this the
	// findings the stop has to accept at that moment are the empty round the
	// policy would otherwise be built from, and asking for the outer level
	// would make the run a draft where the same run without it is ready (the
	// owner's ruling of 2026-11-08, item 6b).
	firstLineLast seniorRound
	// seniorLevelLast is the senior level's own last round, kept beside
	// lastSenior because level 3 overwrites that one. Readiness is decided on
	// the highest enabled level, but the decisions the run owes the owner are
	// what the last round of every enabled OUTER level left (OD1,
	// decidingOwnerDecisions): without this, a senior round that shipped while
	// carrying one — or that ran out of rounds with one beside a fixable
	// finding — would be forgotten the moment the adversarial review ran, and
	// the run would go ready, or end a draft with the question recorded
	// nowhere and the follow-up that answers it launched blind.
	seniorLevelLast seniorRound
	// reviewRoundsRun counts the review rounds the loop has run, over every
	// enabled level: it is the loop's own count and not a level's, because
	// the stop rule counts rounds across the levels a run has on (D727's
	// doubling — the owner's ruling of 2026-11-08, item 6b — is what it
	// answers). Read by stopNow, and by nothing that decides readiness: a
	// level's own cap is still its own.
	reviewRoundsRun int
	// stopAt is the half of the stop rule that ended the run's rounds, or ""
	// for a run that has not stopped: runstore.StopRoundsSpent when the last
	// review step of the plan ended at its cap without shipping, and
	// runstore.StopTimeThreshold when the fraction of the run's time budget
	// elapsed before another round. It is the one input readiness reads to
	// widen a mode's split to its at-the-stop row (findingsPolicyOf), and the
	// value the record's accepted block and the run's reason carry. Written
	// between stages only.
	//
	// Nothing clears it and nothing has to: every write is on a path that ends
	// the plan's review rounds, so no round runs after it and no later ship can
	// leave a stale stop widening a split. The time half is written where the
	// loop answers stopNow and returns out of the loop it asked in (timeStop,
	// which every one of those sites goes through), and the rounds half where
	// the plan's own last review step ends at its cap without shipping
	// (seniorLoop, adversarialLoop, firstLine) — the one write that returns
	// true is that last step's, and the step after it is finalize's, which
	// starts no review at all.
	stopAt string
	// ckpt is the checkpoint pushes' state (checkpoint.go).
	ckpt checkpointState
	// stageCkptStop is the running stage's checkpointer stop — startCheckpoints'
	// return — and nil between stages; guarded by mu. It is what lets a
	// mid-stage governance halt stop that goroutine and wait for it before it
	// writes any pull-request state of its own (governanceHalt, halt.go;
	// stopStageCheckpointer, checkpoint.go), so exactly one writer is left.
	stageCkptStop func()
	// released holds the versions a bump read, by publication name; nil unless
	// the task names a release_bump (release.go).
	released map[string]string
	// skipPR is set when the check gate already ended the run (clean, or an
	// infra error of its own, gate.go): finalize, which still runs after,
	// does nothing more. A review run, an artifact run and an evaluate run
	// set it for their whole lives: none of them ever pushes or opens a pull
	// request.
	skipPR bool
	// evaluate is whether this run is a mode: evaluate run (stephook.go):
	// set at bootstrap from the task spec's Mode, beside r.review and for the
	// same reason — the checkout arm is decided before the recipe is read —
	// and confirmed against the resolved recipe's mode there. Its one step is
	// a registered one, run with no agent and no checkout of the repository's
	// own code.
	evaluate bool
	// artifact is whether this run is a mode: artifact run (design
	// artifact-runs.md §3): set at bootstrap from the task spec's Mode,
	// beside r.review, and confirmed against the resolved recipe's mode
	// there (an empty spec.Mode takes the recipe's). out is that recipe's
	// outputs: block, artifactPlan whether its steps lead with a plan
	// stage, and useWhen its use_when text for the plan prompt.
	artifact     bool
	out          *recipe.Outputs
	artifactPlan bool
	useWhen      string
	// renderRec is what the render step did, stored as Record.Render: the
	// same record the report and result.json are written from.
	renderRec *runstore.RenderRecord
}

// Git credential lifetimes (design §6.2). A stage must not outlive its
// token, so before each stage the runner asks for one valid for the stage
// timeout plus gitAuthSlack; bootstrap's clone and fetch need only
// bootstrapAuthMinValid. authRefreshTimeout bounds how long a mid-run
// refresh itself may take, so a slow or hanging provider call cannot eat
// into the stage's own budget.
//
// No request asks for more than maxAuthValid: a GitHub installation token
// lives about an hour, so a longer request could never be met and every
// refresh would fail, keeping the old token until it expired. A stage
// longer than that therefore outlives its token; the agent's git and gh
// calls late in such a stage fail, and only the refresh before the next
// stage (and before finalize's push) restores working credentials.
const (
	gitAuthSlack          = 5 * time.Minute
	bootstrapAuthMinValid = 10 * time.Minute
	maxAuthValid          = 50 * time.Minute
	authRefreshTimeout    = 30 * time.Second
)

// authValidity is the validity to ask a token for when it must last d.
func authValidity(d time.Duration) time.Duration { return min(d, maxAuthValid) }

// giveUpCommentTimeout bounds the not-ready comment finalize posts when
// ensurePR gives up with a pull request, on a context detached from the
// possibly expired finalize deadline, so it may run up to this long past
// FinalizeReserve.
const giveUpCommentTimeout = 30 * time.Second

// prAttempts is how many times finalize tries to open the pull request.
// EnsurePR finds what an earlier attempt created, so retrying is safe.
const prAttempts = 3

// storageTokenPath is where a run asks the credentials service for the storage
// token its own bucket access is cut down to (C-RS, RS3): POST
// credsvc.StorageTokenPath, answered against the run's verified identity and
// nothing else.
//
// It is the SERVICE's own constant and not a spelling of this file's (I-RS):
// the route is mounted at one path and a run that asked at another would find
// every ask answered 404 — a run that then opened its bucket with the job's own
// credentials, which is the state D3601 removes. One spelling, in the package
// the service owns.
const storageTokenPath = credsvc.StorageTokenPath

// storageTokenTimeout bounds one ask for the run's storage token: the service
// mints a downscoped token against Google's STS, which is the same round trip
// a git token's mint is, and it is bounded the same way (internal/credsvc's
// own service timeouts, and github's serviceMintTimeout).
const storageTokenTimeout = 30 * time.Second

// storageIdentityRefreshMargin is how long before the run's own Firebase ID
// token expires a storage-token ask replaces it: the margin budget/token's
// Keep refreshes its own session by (its RefreshBefore default), so the two
// refreshes of one identity leave the same room. A change to that default
// belongs here too.
const storageIdentityRefreshMargin = 5 * time.Minute

// errStorageRouteAbsent is the answer of a credentials service that does not
// serve the storage route at all: a release-behind installation, whose jobs
// still grant their runs the bucket (C-RS, `slipRouteAbsent`).
var errStorageRouteAbsent = errors.New("the credentials service does not serve the run's storage route")

// RunBucketConfig is the launch state the runs bucket is opened with when the
// run's own identity opens it (RS4, F18).
type RunBucketConfig struct {
	// URL is FUGARO_BUCKET, the runs bucket this run reads and writes.
	URL string
	// Slug and RunID name the run: the repository the token's prefixes are
	// derived from, and the id the run's record lives under.
	Slug, RunID string
	// Backend is the project's budget database. The identity claim is made
	// against it and exchanged with it; a zero Backend.Ticket means this
	// launch left no identity to claim, and the bucket opens on the job's own
	// credentials.
	Backend Backend
	// Env is the job's environment: the ticket, the credentials service's
	// address and the platform's own names are read from it.
	Env []string
	// Execution is the canonical execution name (backend.ExecID.String()),
	// recorded in the run's record and used to place the run's job; empty for
	// a local run.
	Execution string
	// Log receives what opening the bucket has to say. Nil discards.
	Log *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Claimed, when set, receives the custom token the claim answered, so the
	// run that follows holds the identity it already claimed instead of
	// claiming the same ticket a second time (a ticket is claimed once, R5).
	Claimed *string
	// Nonce, when set, receives the nonce the claim was made with, for the
	// process to hand to the one it re-execs into (ClaimNonceEnv).
	Nonce *string
	// CacheRoot, when set, receives the object root the runtime cache uses:
	// identitywire.StorageCacheRoot on the run's storage token, which reaches
	// no other, and empty where the job's own account opens the bucket.
	CacheRoot *string
	// UpgradedDir is the read-only install a self-upgrade re-exec'd this
	// process from (Deps.UpgradedDir), read off the job's environment when
	// this process is the one the upgrade left. It is what tells a claim
	// refused after an upgrade apart from a claim lost to another caller
	// (claimLostToPreExec): the value never reaches the wire.
	UpgradedDir string
}

// OpenRunBucket opens the runs bucket this run reads task.json and everything
// else with, and returns the custom token this run claimed for itself. On a job
// whose launch left an identity to claim — every profile job, which holds no
// bucket grant at all (F18) — the run claims that identity FIRST and then opens
// the bucket on the storage token cut down to its own prefixes, so no read is
// ever made with the job's own credentials. It is the order the acceptance
// turns on: the claim, then the token, then the bucket.
//
// The custom token it returns is the run's identity and the whole of what the
// caller passes on (Deps.ClaimedToken): a ticket is claimed once (LM2, R2)
// and this claim is the run's own, so the bootstrap that follows takes its
// identity from it rather than claiming the same ticket a second time — which
// the service refuses. Empty means the launch left nothing to claim and the
// bucket opens on the job's own credentials.
//
// Where there is nothing to claim (a local invocation, a launch of the release
// behind) the bucket opens on the job's own credentials, which is what it did
// before this existed. Where the service holds no storage route — the
// release-behind installation whose jobs still grant the bucket — that is the
// answer this reads and the fallback it takes (C-RS). A service that does
// serve the route and refuses is a halt: the job's credentials open nothing on
// such an installation, so falling back would produce a run that reads its
// task off a bucket it cannot read and reports a permission problem where the
// refusal was the answer.
//
// Every error it returns is a sentence the caller prints; the run's own
// identity and the token it is answered never reach one.
func OpenRunBucket(ctx context.Context, cfg RunBucketConfig) (*blobx.Bucket, string, error) {
	if cfg.Backend.Ticket == "" {
		b, err := blobx.Open(ctx, cfg.URL)
		return b, "", err
	}
	if cfg.Slug == "" || cfg.RunID == "" {
		// A run's identity is for one repository and one run: the storage
		// boundary is derived from the repository, and the exchange is checked
		// against both, so a launch that named neither is a wiring fault and
		// not a claim to make.
		return nil, "", errors.New("this run was launched with an identity ticket and its repository and run id were not named, so there is no identity to claim: this is a wiring fault in the launch, and nothing was asked of the credentials service")
	}
	d := Deps{Env: cfg.Env, Backend: cfg.Backend, Execution: cfg.Execution, Log: cfg.Log, Now: cfg.Now, UpgradedDir: cfg.UpgradedDir}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	r := &run{d: d, slug: cfg.Slug, runID: cfg.RunID, stageN: map[string]int{}, haltDone: make(chan struct{})}
	serviceURL := envLookup(d.Env, credentialsServiceURLEnv)
	if serviceURL == "" {
		// The launcher asked an issuer for this run's identity, so the
		// installation has one, and a job that carries no address for it is a
		// job deployed before the service did (U4): nothing to ask for the
		// run's own storage token, and the job's credentials open nothing.
		return nil, "", fmt.Errorf("this run was launched with an identity ticket (%s is set in the job's environment) and the job carries no %s, so the credentials service cannot be asked for the storage token this run's bucket access goes on, and the job's own credentials open nothing: run fugaro update for this repository, then %s", identitywire.TicketEnv, credentialsServiceURLEnv, claimAgain)
	}
	if err := checkSlipServiceURL(serviceURL); err != nil {
		return nil, "", fmt.Errorf("this run's storage token was not asked for: %w. Run fugaro update for this repository, then %s", err, claimAgain)
	}
	custom, err := r.claimBudgetIdentity(ctx, r.d.Backend.Ticket)
	if err != nil {
		return nil, "", err
	}
	r.addSecret(custom)
	if cfg.Claimed != nil {
		*cfg.Claimed = custom
	}
	if cfg.Nonce != nil {
		*cfg.Nonce = r.claimNonce
	}
	bcfg := r.budgetConfig()
	if _, err := r.exchangeIdentity(ctx, &bcfg, custom); err != nil {
		return nil, "", r.budgetIdentityError(err)
	}
	src := blobx.RunTokenSource(ctx, func(ctx context.Context) (string, time.Time, error) {
		return r.storageToken(ctx, serviceURL)
	})
	if _, err := src.Token(); err != nil {
		// Asked once here rather than on the bucket's first read: a service
		// that does not serve the route is told apart from one that refused,
		// and the fallback is taken before anything is read.
		if errors.Is(err, errStorageRouteAbsent) {
			r.d.Log.Info("this installation's credentials service does not serve the run's storage route, so the runs bucket opens on the job's own credentials")
			b, oerr := blobx.Open(ctx, cfg.URL)
			return b, custom, oerr
		}
		return nil, "", err
	}
	if cfg.CacheRoot != nil {
		*cfg.CacheRoot = identitywire.StorageCacheRoot
	}
	b, err := blobx.OpenOnToken(ctx, cfg.URL, src)
	return b, custom, err
}

// storageToken asks the credentials service for the storage token of this
// run's own identity: the token, and when it stops working.
//
// The ask carries no body — the repository, the boundary and the lifetime are
// the run's identity's (identitywire.StorageTokenRequest is empty, and a body
// naming anything is refused by the service's strict decoder) — and the run
// presents the same two identities every other call to the service does: the
// job's own Google ID token on the bearer, which is what Cloud Run IAM admits
// and what the service verifies the caller AS, and the run's Firebase ID token
// beside it, which is what the claim set is read from. That identity is
// refreshed first when it is close to expiry (identityTokenForAsk), because a
// run outlives the one-hour token it bootstrapped with.
//
// The answer is checked against the boundary this run holds to —
// identitywire.StoragePrefixes of its own repository — before its token is
// kept: a token cut to a boundary that is not the derivation would be a
// credential reaching further than the contract says, and holding it is the
// one thing the runner can still do about an answer it disagrees with.
func (r *run) storageToken(ctx context.Context, serviceURL string) (string, time.Time, error) {
	run, err := r.identityTokenForAsk(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	if run == "" {
		return "", time.Time{}, errors.New("this run's own identity token is not available, so the credentials service cannot be asked for its storage token")
	}
	id, err := metadataIDToken(ctx, r.d.Env, serviceURL)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("the job's identity token could not be read for the storage token's ask: %w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, storageTokenTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, strings.TrimSuffix(serviceURL, "/")+storageTokenPath, strings.NewReader("{}"))
	if err != nil {
		return "", time.Time{}, errors.New("the storage token's ask could not be built")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+id)
	req.Header.Set(github.ServiceHeaderRunIdentity, run)
	job, jerr := r.jobName()
	if jerr == nil {
		req.Header.Set(github.ServiceHeaderRunJob, job)
	}
	resp, err := slipClient.Do(req)
	if err != nil {
		if cctx.Err() != nil {
			return "", time.Time{}, cctx.Err()
		}
		return "", time.Time{}, errors.New("the installation's credentials service could not be reached for this run's storage token")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSlipAnswerBytes+1))
	if err != nil {
		return "", time.Time{}, errors.New("the credentials service's answer could not be read")
	}
	if len(data) > maxSlipAnswerBytes {
		return "", time.Time{}, errors.New("the credentials service's answer is larger than a storage token's")
	}
	if slipRouteAbsent(resp.StatusCode) {
		return "", time.Time{}, errStorageRouteAbsent
	}
	if gateway.RunEndedAnswer(resp.StatusCode, data) {
		r.runEnded()
	}
	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, fmt.Errorf("the credentials service refused this run's storage token (%d): run fugaro update for this repository, then %s", resp.StatusCode, claimAgain)
	}
	var ans identitywire.StorageTokenAnswer
	if err := identitywire.DecodeStrict(data, &ans); err != nil {
		return "", time.Time{}, errors.New("the credentials service answered this run's storage token with a body that is not this contract's answer")
	}
	if ans.Token == "" {
		return "", time.Time{}, errors.New("the credentials service answered this run's storage token with no token")
	}
	if want := identitywire.StoragePrefixes(r.slug); !slices.Equal(ans.Prefixes, want) {
		return "", time.Time{}, errors.New("the credentials service answered a storage boundary that is not this run's own prefixes, so the token reaches further than the run's repository and it was refused")
	}
	// A credential's value from here on: registered with the redactor before
	// anything can print it.
	r.addSecret(ans.Token)
	return ans.Token, ans.ExpiresAt, nil
}

// runKeys are the (slug, run id) this run's budget configuration is keyed by.
// They come from the store once it exists, and from the launch before that:
// the identity claim and the exchange behind it happen ahead of the bucket, so
// the runs bucket's prefix cannot be where the run's own names are read from
// (RS4).
func (r *run) runKeys() (slug, runID string) {
	if r.d.Store != nil {
		return r.d.Store.Slug(), r.d.Store.RunID()
	}
	return r.slug, r.runID
}

// Run executes the run whose task spec is in d.Store. It returns the final
// record, reflecting the run's actual status and outcome whether or not Run
// itself returns an error, except when this execution does not own the run
// (ErrDuplicateExecution, or a record it may not replace): then it writes
// nothing and returns a nil record. The error is non-nil for an
// infra_error, for a cancellation seen during bootstrap or the preflight
// (before any stage or finalize runs, where the record's status is cancelled
// rather than infra_error), or when writing the final record itself fails.
// Whatever error it returns is redacted (redactedErr): the caller prints it —
// internal/cli's exec hands it to the command's error and cmd/fugaro/main.go
// writes that to the job's stderr — and a git failure quotes the remote it was
// given.
func Run(ctx context.Context, d Deps) (rec *runstore.Record, err error) {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.CancelPoll == 0 {
		d.CancelPoll = 30 * time.Second
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	r := &run{
		d:        d,
		stageN:   map[string]int{},
		haltDone: make(chan struct{}),
		rec: &runstore.Record{Version: 1, RunID: d.Store.RunID(), Execution: d.Execution, Status: runstore.StatusRunning,
			Stage: "bootstrap", Outcome: runstore.OutcomeNone, StartedAt: d.Now().UTC()},
		// A local run has no duplicate to tell apart: its record is its own.
		owned: d.Execution == "",
	}
	// Runs after the last save, which the deferred function below makes.
	defer r.removeEarlyCheckout()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
		}
		// Before anything it could still use is closed, and before the record's
		// last write: no early build outlives the run.
		r.settleEarlyPublish(ctx, "")
		// First, on every path out of here: the keep-warm beats are the two
		// goroutines of this run that are not waited for anywhere else, and a
		// request still in flight when the run ends is a request of a
		// finished run (DS1.5, WS13's beat for the workspace's service).
		r.stopSlipBeat()
		r.stopWorkspaceBeat()
		if errors.Is(err, ErrDuplicateExecution) || errors.Is(err, errOwnerUnknown) {
			// Another execution owns this run, or may: its result.json and
			// lock are not ours to touch.
			d.Log.Error("not the run's owner; exiting without writing", "execution", d.Execution, "err", r.redact(err.Error()))
			// The lock is lost after the session started; its heartbeat and kill
			// poll would otherwise outlive Run, writing on the owner's entry.
			r.mu.Lock()
			sess := r.sess
			r.mu.Unlock()
			if sess != nil {
				sess.Abandon()
			}
			rec = nil
			err = r.redactErr(err)
			return
		}
		r.stopCompression()
		r.closeGateway()
		// The forwarder goes with the gateway, and only here: the clone, every
		// fetch and the push finalize makes all go through it, so it is stopped
		// once the run has nothing left to send.
		r.closeForward()
		// The egress listener goes with the run: no fenced command is left to
		// reach a listed host, and closing it logs the refusals it suppressed
		// (isolation.go, egress.Close).
		r.closeEgress()
		// The run is over and no commit of it is still to be made: the two
		// hook directories went with it. They are the one thing a run leaves
		// in a temporary directory every run writes to, and a directory left
		// behind is /tmp filling up with hooks of finished runs.
		r.removeStampHooks()
		// The values this run exposed as files go with it (G3): the directory
		// holds credentials and nothing of a finished run is left to read them.
		r.removeSecretFiles()
		rctx, cancelRelease := context.WithTimeout(context.WithoutCancel(ctx), releaseDeferredTimeout)
		r.releaseLock(rctx)
		cancelRelease()
		if err != nil {
			// Provider and git errors can quote what they were sent, so
			// the reason is redacted like everything else published.
			reason := r.redact(err.Error())
			// A more specific outcome (such as a bootstrap cancellation) may
			// already be recorded; only fall back to infra_error when the
			// run never got far enough to decide anything else.
			if r.rec.Status == runstore.StatusRunning {
				// The status is here for every error of this shape — the
				// machinery stopped the run — while the class is the error's
				// own where its site named one (endClass): a configuration the
				// runner refused and a forge call it could not make are causes
				// this fallback can read off the error itself, and every other
				// error is the one infra_error means.
				r.recordEnd(runstore.StatusInfraError, runstore.OutcomeNone, endClassOf(err), reason)
			}
			d.Log.Error("run failed", "stage", r.rec.Stage, "err", reason)
		}
		if h := r.haltValue(); h != nil && r.rec.Halt == nil {
			r.rec.Halt = h // kept even when finalize then failed
		}
		// The shared budget hears how the run ended: the outcome, once, and
		// the registry entry goes.
		r.freezeHalts()
		r.finishBudget(ctx)
		// The report's figure stops before writeback; the record's covers
		// the whole run.
		r.updateCost()
		finished := d.Now().UTC()
		r.rec.FinishedAt = &finished
		if !r.owned {
			// The run failed before it could claim result.json: record the
			// failure only if no execution has, so a duplicate that failed
			// early never replaces the owner's record.
			switch cerr := r.createRecord(ctx); {
			case errors.Is(cerr, runstore.ErrExists):
				d.Log.Error("another execution's run record is in place; not replacing it", "execution", d.Execution)
				rec = nil
				// The error is the run's own bootstrap failure — the one this
				// execution met before it could claim anything — and the
				// caller prints it, so it is redacted here like the ones
				// above and below. It is the third of the not-the-owner
				// returns: ErrDuplicateExecution and errOwnerUnknown come
				// back earlier, and this is the execution whose bootstrap
				// failed outright while another execution's record was
				// already in the bucket.
				err = r.redactErr(err)
				return
			case cerr != nil && err == nil:
				err = fmt.Errorf("writing run record: %w", cerr)
			default:
				// The failure record this execution just created is the run's
				// own, so its summary goes beside it: a listing reads the
				// summary where it read result.json, and a summary a deleted
				// record left behind would otherwise stand in for this one
				// (saveSummary).
				r.saveSummary(ctx, r.rec)
			}
			rec = r.rec
			err = r.redactErr(err)
			return
		}
		// Here and not with the report: a failed push, a pull request that
		// could not be opened and a panic store no report.
		r.storeAccount(ctx)
		wctx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
		defer cancelWrite()
		final := r.recordSnapshot()
		werr := writeRecord(d.Store, wctx, final)
		if werr != nil && wctx.Err() == nil {
			// The run's work is done and this is the only object that can
			// still carry it: a write that failed on the storage token -- the
			// ask at the credentials service refused at the moment the run
			// outlived the identity it bootstrapped with -- is tried once
			// more, with the cached token dropped so the retry asks the
			// service for a fresh one (Bucket.InvalidateToken), which the ask
			// itself mints from the identity it keeps fresh
			// (identityTokenForAsk). A failure that is not the token's -- a
			// refusal, a bucket that is gone -- fails the same way the second
			// time, and one retry is where this stops.
			if d.Bucket != nil {
				d.Bucket.InvalidateToken()
			}
			werr = writeRecord(d.Store, wctx, final)
		}
		if werr != nil {
			if err == nil {
				err = fmt.Errorf("writing run record: %w", werr)
			}
		} else {
			// The run's last summary goes with its last record, so a listing
			// reads the ending a person's `runs ls` shows (saveSummary).
			r.saveSummary(wctx, final)
		}
		rec = r.rec
		err = r.redactErr(err)
	}()

	r.addIdentityTicket()
	r.addMountedSecrets()
	r.registerModelCredentials()
	if onNewRun != nil {
		onNewRun(r)
	}
	runCtx, stopWatch := WatchCancel(ctx, d.Store.CancelRequested, d.CancelPoll, r.markCancelled)
	defer stopWatch()
	r.runCtx = runCtx
	if err := r.bootstrap(runCtx); err != nil {
		if r.stoppedBeforeStages(runCtx, err, "bootstrap") {
			return r.rec, nil
		}
		return nil, fmt.Errorf("bootstrap: %w", err)
	}
	// The egress listener, before the first fenced command of the run: a run
	// whose entry declares a list gives its fenced processes the socket's path
	// (childFence), and the listener has to be bound before one is started. A
	// run with no list, or a local one, starts nothing (isolation.go).
	if err := r.startEgressListener(runCtx); err != nil {
		return nil, fmt.Errorf("starting the egress listener: %w", err)
	}
	// After the listener, whose socket childFence hands the commands.
	if err := r.preflight(runCtx); err != nil {
		if r.stoppedBeforeStages(runCtx, err, "preflight") {
			return r.rec, nil
		}
		return nil, err
	}
	r.inheritVerifies(runCtx)
	// Before the first agent stage, whose transcript is redacted of the values
	// known when it starts.
	r.fetchEarlySecrets(runCtx)
	stopMessages := r.watchMessages(runCtx)
	switch {
	case r.artifact:
		r.runArtifactMode(runCtx)
	case r.evaluate:
		r.runEvaluateMode(runCtx)
	case r.review:
		r.runReviewMode(runCtx)
	case r.replay != "":
		// A pair at a review slot's challenger (abreplay.go, D728): one review
		// of the champion's recorded patch and nothing else — no implement, no
		// fix, no test and no push. A review run is never a challenger arm
		// (readArm), so this arm is only ever reached by a run of its own.
		r.runReviewReplay(runCtx)
	default:
		r.runAgentLoop(runCtx)
	}
	// Stopped here rather than deferred: the stop waits for the poll, and
	// everything below it — the stopping agent's checkpoint report and the
	// final writes — must not have another goroutine publishing the record
	// beside it.
	stopMessages()
	// The run's own last boundary (yield.go): a launcher's ask that arrived
	// while the stage just ended ran — the last review, the triage after it —
	// is answered here, because nothing after this runs through r.stage and
	// what follows is finalize, which cannot suspend: a launcher told its run
	// would suspend is not handed a pull request instead. A run that suspended
	// itself here carries on into the tail a suspended stage already leaves:
	// skipPR is set and the record is ended.
	if err := r.pauseAtStageBoundary(runCtx); err != nil && !errors.Is(err, errSuspended) {
		return nil, err
	}
	// Even with no last verify below: readiness reads the inherited records too.
	r.dropContradicted()
	// The run's last verify, and the whole run's selection (TV2,
	// docs/in-run-targeted-verify): the stages' verifies measured the change
	// since the last passing one, and the outcome rule asks for a whole-run
	// verify on the commit that ships (latestVerifiedTest, outcome.go). It
	// runs here, before finalize and on the run's own budget, because
	// finalize's context is the reserve alone and a repository's test command
	// is longer than that; finalVerify bounds each of its attempts by
	// timeouts.verify and the reserve (verifyAttempt, gate.go). A report run
	// makes its own last verify, on the step's commit finalize puts the branch
	// back to (verifyOnce, digest.go); a reviewer replay runs no test of its own
	// (abreplay.go, D728), so it gets none here either; a run that halted,
	// opens no pull request, or has only the reserve left, spends nothing on it,
	// nor does one its environment stopped: this verify would fail the same way.
	_, reportRun := r.deterministicStepOf()
	if !reportRun && r.replay == "" && !r.skipPR && r.haltValue() == nil && !r.stoppedForEnvironment() && !r.budget.Exhausted() {
		r.finalVerify(runCtx)
	}
	// The stop's own last call, before anything that cannot make one: a
	// governance halt asks the stopping agent for the three fields of its
	// checkpoint report, from a fresh session, and the answers go into the
	// report the halt left (checkpoint_stage.go, T7.3). It runs after the mode
	// loop, which is the moment the stopped stage's agent process is gone, and
	// before freezeHalts and closeGateway, which it needs a live gateway to
	// make its call through.
	r.checkpointStage(runCtx)
	// From here nothing the backend says can stop a stage.
	r.freezeHalts()
	// Finalize makes no model calls: the gateway is closed first, and the
	// run's model cost is its ledger's. The sidecar in front of it goes with
	// it, for the same reason.
	r.stopCompression()
	r.closeGateway()
	if errors.Is(context.Cause(runCtx), ErrCancelled) {
		// The cancel may have landed after the last stage already returned
		// successfully; make sure it still turns into a draft PR, unless a
		// halt was recorded first.
		if r.markCancelled() {
			r.fail("cancelled")
		}
	}
	finCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.wf.Timeouts.FinalizeReserve.Duration)
	defer cancel()
	// writeback, which saves the session, won't run when finalize fails
	// or panics: save it then, on a context of its own, as finalize's may
	// have run out.
	saveSession := func() {
		sctx, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), sessionSaveTimeout)
		r.saveSession(sctx)
		cancelSave()
	}
	finErr := func() error {
		defer func() {
			if p := recover(); p != nil {
				saveSession()
				panic(p)
			}
		}()
		return r.finalize(finCtx)
	}()
	if finErr != nil {
		finErr = r.saveUnpushed(ctx, fmt.Errorf("finalize: %w", finErr))
		// The full CI runs this one counted are counted by no other: its misses
		// are in its history or nowhere.
		r.recordTestHistory(ctx)
		saveSession()
		return nil, finErr
	}
	r.recordTestHistory(ctx)
	r.recordBumped()
	r.writeback(ctx)
	return r.rec, nil
}

// stoppedBeforeStages records the halt or the cancel that err, or runCtx, says
// ended the run in step, and reports whether it was a halt: a policy halt
// before anything was pushed or opened is an outcome, not a failure, so Run
// returns no error for it.
func (r *run) stoppedBeforeStages(runCtx context.Context, err error, step string) bool {
	var halt *HaltError
	switch {
	case errors.As(err, &halt):
		r.rec.Halt = &halt.Halt
		r.recordEnd(runstore.StatusHalted, runstore.OutcomeNone, haltClass(halt.Halt.Reason), halt.Error())
		r.d.Log.Warn("run halted at "+step, "reason", string(halt.Halt.Reason), "detail", halt.Halt.Detail)
		return true
	case errors.Is(err, ErrCancelled) || errors.Is(context.Cause(runCtx), ErrCancelled):
		if r.markCancelled() {
			r.recordEnd(runstore.StatusCancelled, runstore.OutcomeNone, failure.Cancelled, "cancelled during "+step)
		}
	}
	return false
}

// runAgentLoop runs agentLoop, recovering a panic so finalize always runs and
// still pushes a draft PR explaining what happened.
func (r *run) runAgentLoop(ctx context.Context) {
	defer func() {
		if p := recover(); p != nil {
			r.fail(fmt.Sprintf("stage %s panicked: %v", r.rec.Stage, p))
		}
	}()
	r.agentLoop(ctx)
}

// save writes the record, if this execution owns it, within
// recordWriteTimeout of its own: detached from ctx's cancellation and
// deadline, and bounded, so a stalled bucket can't hold the run.
func (r *run) save(ctx context.Context) {
	if !r.owned {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
	defer cancel()
	rec := r.recordSnapshot()
	if err := writeRecord(r.d.Store, wctx, rec); err != nil {
		r.d.Log.Warn("writing run record failed", "err", err)
		return
	}
	// The summary follows the record it projects, and only a record that
	// reached the bucket: an object standing in for one that is not there
	// would be a listing's row of a run that never happened.
	r.saveSummary(wctx, rec)
}

// saveSummary writes the run's summary object beside the record it projects:
// the two objects `runs ls` reads a row from instead of three
// (docs/runs-ls-speed, RL4, D2966). It is written where the record is written
// -- every save, which is each stage end and the finalize -- because a listing
// shows the run as it is now, and a summary that lagged its record would show
// a row that never was.
//
// It is best-effort in the way the pull-request index is (prindex.go): the
// object is a shortcut over the run's own objects, so a summary that fails to
// write costs a listing its speedup and never the run, and a run that has none
// is read from its three objects exactly as before. rec is the record as it
// was written, so the summary and the record it stands in for cannot disagree.
func (r *run) saveSummary(ctx context.Context, rec *runstore.Record) {
	// A run with no bucket, no record or no clock is a run there is nothing to
	// write here for: the first two are a run too early to have a record and a
	// fixture that carries none, and the clock is the one Run fills in, absent
	// from a run assembled by hand (which is where the other two come from).
	// A summary names the moment it was written, so with no clock there is no
	// object to write, and writing one is never worth a panic in a run.
	now := r.d.Now
	if r.d.Bucket == nil || rec == nil || now == nil {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
	defer cancel()
	if err := runstore.WriteSummary(wctx, r.d.Store, runstore.NewSummary(rec, r.spec, now().UTC())); err != nil {
		r.d.Log.Warn("writing the run summary failed", "err", err)
	}
}

// recordSnapshot is the record as a write encodes it: a copy taken under the
// run's lock, so the encode -- which reads every field of the record -- cannot
// read a field another goroutine is writing.
//
// The record has two writers that are not the goroutine a save runs on: the
// credentials service's per-call answer, which names the credential the call
// was served with (recordCredential, C1.19) and logs the switch it made
// (recordSwitch, C1.16), and nothing else. Both hold r.mu, so a copy taken
// under it is consistent with them; every other field is written by the run's
// own goroutine, which is the one that saves, and by the checkpoint poll,
// which is a goroutine of its own and writes the run branch's tip (C1.10's
// poll) — the poll's own writes are ordered with its own save, and a save the
// governance halt makes while a poll is alive is ordered after that poll as
// well, because the halt stops it and waits for it first (governanceHalt,
// stopStageCheckpointer, checkpoint.go). Mid-stage that save is not the run
// goroutine's: a tripwire fires the halt on a goroutine of its own, which the
// run goroutine joins before its own unlocked writes (the paragraph below).
//
// What the copy does not cover is a writer that holds neither r.mu nor that
// ordering: the run goroutine's own unlocked writes between stages (the
// stage's cost and spend, afterStage's branch tip). No lock is held around
// them, so a save made from a goroutine they are not ordered with would encode
// a record they are still writing — which is why a governance halt must be
// called by the run goroutine or by one it joins before those writes
// (governanceHalt, halt.go). That is what makes the copy enough here rather
// than a lock held around the write.
//
// The copy is shallow, and that is deliberate: the callback goroutines only
// ever append to the record's slices and set scalars, both under the lock, so
// what a snapshot's slice header covers cannot be rewritten after it — an
// append writes past the length the header was copied with. A field a
// callback goroutine ever comes to mutate in place (a map entry, say) would
// have to be deep-copied here, and this is the comment that says so.
func (r *run) recordSnapshot() *runstore.Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rec == nil {
		return nil
	}
	cp := *r.rec
	return &cp
}

// createRecord creates result.json if absent, within recordWriteTimeout.
func (r *run) createRecord(ctx context.Context) error {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
	defer cancel()
	return createRecord(r.d.Store, wctx, r.rec)
}

// recordCredential is the cascade's own record (C1.19, D140): the name -- never
// the value, which never leaves the service -- of the credential the run's
// cascade answered a call with, and the owner of that credential's token (F16
// of docs/secrets-brokering/dynamic-delivery, runstore.Record.CredentialOwner,
// the account id of the person it belongs to, which the service states on the
// same answer -- gateway.ServiceAnswer.CredentialOwner, read from
// credsvc.HeaderCredentialOwner -- and only for a credential the launcher
// OWNS). It is written in two places,
// each the one its reader has: the record the run ends with
// (runstore.Record.OAuthAccount, which `fugaro runs` reads when a record
// exists) and the registry entry the dashboard reads while the run is running
// (budget.AgentEntry.Credential).
//
// The name and the owner are ONE answer's pair, and they are written by ONE
// writer under ONE lock for that reason: the stages of a cascade call at the
// same time, so two answers reach serviceAnswer together, and a second writer
// of either field would let the two interleave -- the record would end pairing
// one answer's credential with another answer's owner, which is the
// misattribution F16 exists to prevent. owner is therefore a value of this
// call and never a field read back beside it.
//
// An empty owner is a write and not a no-op: a credential the launcher does not
// own -- a pool's, a bundle entry, a per-user name of another person -- is
// answered no owner (credsvc.credentialOwnedBy), so an answer that names a
// credential and no owner CLEARS the field. Keeping the owner an earlier answer
// gave would name the launcher beside a credential that is not theirs.
//
// Both are whatever the service answered, so they are written as one word: a
// name carrying a control or bidi character would have the whole PATCH denied
// and freeze the run's registry, which clipEntry's clipString already strips
// (internal/budget) -- this is the second bound, for the record, which no
// clipEntry sees. No credential's VALUE is ever in play: the owner is an
// account id, and no value ever leaves the service.
//
// A cascade run is the only run whose auth makes a credential that is not
// its own visible to it, and the gateway only ever forwards to the credentials
// service for one, so no test of the auth is needed here to keep another
// run's record untouched: a non-cascade run's answers carry no credential, the
// gateway having answered them itself with its own route's key.
//
// Its one caller is serviceAnswer (internal/runner/gateway.go), the callback
// startGateway hands the gateway: the write is here, with the run's other
// record writers, and the answer that decides it arrives there.
func (r *run) recordCredential(name, owner string) {
	name = safetext.Field(name)
	if name == "" {
		return
	}
	owner = safetext.Field(owner)
	r.mu.Lock()
	if r.rec != nil {
		if r.rec.OAuthAccount != name {
			r.rec.OAuthAccount = name
		}
		if r.rec.CredentialOwner != owner {
			r.rec.CredentialOwner = owner
		}
	}
	r.mu.Unlock()
	r.noteRegistry(func(e *budget.AgentEntry) { e.Credential = name })
}

// recordSwitch writes the run's switch log (C1.16, D140): the call that just
// was answered moved from one credential to another, and what the service said
// about it -- from, to and the reason word -- joins the record beside the
// cache-miss estimate only the gateway can make (F24, gateway.SwitchCost).
//
// raw is the contract's switch header exactly as it arrived (the gateway
// validates nothing of its content: a switch is the run's record, not a ledger
// input), so it is read back with the contract's own reader -- credsvc's, the
// one the service writes it with -- rather than a second reading kept here. A
// header that reader refuses is logged and dropped: the switch is a record of
// what the run did and decides nothing, so a call whose switch this code cannot
// read is still a call that was made, and nothing here echoes the value (it is
// text from another process).
//
// Its caller is serviceAnswer (gateway.go), the same hand-off recordCredential
// has, and for the same reason: the answer is the only place the switch exists,
// and one writer of the record's switch log is what keeps its order the order
// the gateway settled the calls in.
func (r *run) recordSwitch(raw string, cost gateway.SwitchCost) {
	if raw == "" {
		return
	}
	h := http.Header{}
	h.Set(credsvc.HeaderSwitch, raw)
	sw, ok, err := credsvc.SwitchHeader(h)
	if err != nil || !ok {
		r.d.Log.Warn("the service's switch could not be read; the call is recorded without it")
		return
	}
	e := runstore.Switch{
		From: sw.From, To: sw.To, Reason: sw.Reason,
		CacheMissUSD: cost.USD, CacheMissUnmeasured: cost.Unmeasured,
	}
	r.mu.Lock()
	if r.rec != nil {
		r.rec.Switches = append(r.rec.Switches, e)
	}
	r.mu.Unlock()
}

// errOwnerUnknown means the first record's create failed and nothing
// could be read back, so whether another execution owns the run is not
// known. The run stops and writes nothing.
var errOwnerUnknown = errors.New("could not tell whether another execution owns this run")

// claimRecord makes this Cloud Run execution the owner of result.json, or
// tells it that it is a duplicate (design §4.7). It creates the first
// record if absent; when one is already there, or the create failed for
// another reason, it reads the record back: one naming this very
// execution (a restart, or a create whose response was lost) is ours,
// one naming any other execution makes this a duplicate, and an
// unreadable one after a failed create leaves ownership unknown.
func (r *run) claimRecord(ctx context.Context) error {
	cerr := r.createRecord(ctx)
	if cerr == nil {
		r.owned = true
		return nil
	}
	exists := errors.Is(cerr, runstore.ErrExists)
	if !exists {
		r.d.Log.Warn("creating the first run record failed; reading it back", "err", r.redact(cerr.Error()))
	}
	prev, rerr := r.d.Store.ReadRecord(ctx)
	switch {
	case rerr != nil && exists:
		return ErrDuplicateExecution // someone else's, unreadable: nothing written
	case rerr != nil:
		return fmt.Errorf("%w: creating the first run record: %w; reading it back: %w", errOwnerUnknown, cerr, rerr)
	case !backend.SameExecution(prev.Execution, r.d.Execution):
		return ErrDuplicateExecution
	}
	r.owned = true
	if prev.PR != nil && prev.PR.TitleDigest != "" {
		r.pr.opened = prev.PR.Number
	}
	r.save(ctx) // this very execution restarted, or its create landed: carry on
	return nil
}

// redact removes every known secret value from s.
func (r *run) redact(s string) string { return agent.Redact(s, r.secretList()) }

// redactedErr is an error whose text is the redacted one: Error returns it,
// Unwrap returns the error underneath, so errors.Is and errors.As still find
// what the caller was matching on (Run's callers match ErrDuplicateExecution
// and errOwnerUnknown that way, and internal/cli matches the run's own error
// kinds through the layers above).
type redactedErr struct {
	err  error
	text string
}

func (e redactedErr) Error() string { return e.text }
func (e redactedErr) Unwrap() error { return e.err }

// redactErr is the error Run returns: the same error with its text redacted.
// The value Run returns is not only recorded — internal/cli/exec.go hands it to
// the command's own error, which cmd/fugaro/main.go prints, so in a job it is
// the process's stderr and then Cloud Logging. Git's own failures quote the
// remote they were given (internal/gitops writes "git <args>" with the URL
// among the args, and git's stderr quotes it too), so that text is redacted the
// same way the record's reason is, not only where the run publishes it.
func (r *run) redactErr(err error) error {
	if err == nil {
		return nil
	}
	return redactedErr{err: err, text: r.redact(err.Error())}
}

// secretList is a snapshot of the secrets known now.
func (r *run) secretList() []string {
	r.secMu.RLock()
	defer r.secMu.RUnlock()
	return slices.Clone(r.secrets)
}

// addSecret adds v to the values redacted from everything the run publishes.
func (r *run) addSecret(v string) {
	r.secMu.Lock()
	defer r.secMu.Unlock()
	if v != "" && !slices.Contains(r.secrets, v) {
		r.secrets = append(r.secrets, v)
	}
}

// SecretEnvsVar is set on the Cloud Run job to the comma-separated names
// of every secret variable the job mounts: the platform's own and the
// job's own workflow's secrets in the fugaro.yaml it was deployed from.
// The ref a task runs may declare fewer, but the values are in the
// runner's environment either way, where the agent can read them.
const SecretEnvsVar = "FUGARO_SECRET_ENVS"

// IgnoredSecretsVar is set on the Cloud Run job to the comma-separated NAMES
// of the repository-level secrets D2313 ignores for this repository: the ones
// the plan that deployed the job left out of its mounts, no store being
// writable for a name the ruling disables (config.RepoSecretsOff).
//
// The plan STATES them, and the runner does not infer them from SecretEnvsVar,
// because the mounts cannot answer that question: a job the credentials service
// serves mounts none of its workflow's secrets — the flip puts the values in
// the run's environment from the service instead (workflowsecrets.go) — so a
// name absent from that list is not the ruling's answer about it, and a reader
// that took it for one dropped every workflow secret of every switched
// repository, fetching nothing and starting the run with the variable empty
// where it used to fail closed.
//
// A job that carries no such variable is one whose plan ignored no name, or one
// no plan wrote at all (a local `fugaro exec --task-file`, a job deployed
// before this release): the two are told apart by the same rule the mounts are,
// and neither drops anything on a guess.
const IgnoredSecretsVar = "FUGARO_IGNORED_SECRETS"

// minSecretLen is the shortest value redacted; agent.BuildEnv refuses a
// shorter declared secret for the same reason.
const minSecretLen = 4

// addMountedSecrets registers the values of the variables SecretEnvsVar
// names, before anything else runs, so even a failure reason from the
// first moments of bootstrap is redacted of them. A missing variable is
// skipped; one too short to redact safely is skipped with a warning that
// names only the variable.
func (r *run) addMountedSecrets() {
	names, _ := r.mountedEnvs()
	for _, name := range names {
		switch v := envLookup(r.d.Env, name); {
		case v == "":
		case len(v) < minSecretLen:
			r.d.Log.Warn("a mounted secret is too short to redact", "env", name)
		default:
			r.addNamedSecret(name, v)
		}
	}
}

// mountedEnvs are the variable names SecretEnvsVar lists: the secrets the job
// this run is in mounts, which is the fugaro.yaml it was deployed from and not
// necessarily the one the run's ref declares. The second return says whether
// the job carries the list at all — an empty list the deployment wrote (a job
// that mounts no secret) and an environment nobody described (a local `fugaro
// exec --task-file`) are different answers, and the callers read them apart.
func (r *run) mountedEnvs() ([]string, bool) {
	return r.envList(SecretEnvsVar)
}

// ignoredSecrets are the names IgnoredSecretsVar lists: the repository-level
// secrets the plan that deployed this job left out of its mounts (D2313), which
// are the ones this run must not require a value of. The second return is
// mountedEnvs's: a job whose plan ignored no name carries no variable, and that
// is a different fact from a list the plan wrote empty, so the callers here too
// read the two apart.
func (r *run) ignoredSecrets() ([]string, bool) {
	return r.envList(IgnoredSecretsVar)
}

// envList is a comma-separated list of names out of the run's environment: the
// one parser behind every such list a job carries, so a list is split one way
// and its absence is read one way. Last one wins, as envLookup reads every
// other variable: a list a test or a launcher appends must override the one
// already there, and the value addMountedSecrets redacts from has to be the
// value this parses.
func (r *run) envList(name string) ([]string, bool) {
	for i := len(r.d.Env) - 1; i >= 0; i-- {
		k, value, ok := strings.Cut(r.d.Env[i], "=")
		if !ok || k != name {
			continue
		}
		var out []string
		for _, v := range strings.Split(value, ",") {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return out, true
	}
	return nil, false
}

// declaredSecrets are the secrets this run's workflow declares in the checkout
// and its own job can still supply a value for. The two are not the same list
// under D2313 (config.RepoSecretsOff): a repository-level secret is accepted and
// ignored, and no store may be written for it — so a bootstrap that demanded
// its value would refuse every run of a repository the ruling says is brought
// up, failing at the agent's own start in a job that was deployed exactly as the
// ruling intends.
//
// Which names those are is the DEPLOYMENT's answer and not the file's, and it is
// three facts rather than one:
//
//   - The plan that deployed this job states them (IgnoredSecretsVar, written by
//     internal/infra's Readiness as it drops each mount). That is the ruling's
//     own answer and it is read first, because it is the one that survives the
//     credentials service's flip: a switched job mounts none of its workflow's
//     secrets, so its SecretEnvsVar names none of them whatever the plan decided
//     about the file (B3.8).
//   - A job the credentials service serves is therefore required to hold every
//     declared name: its mounts say nothing about the workflow's secrets, and
//     each value comes from the service instead (workflowsecrets.go), so a
//     name dropped here is a variable the run starts with empty. A local run is
//     never this case (D149), and the service's URL is the fact the fetch
//     itself reads (gateway.go's credentialsServiceURLEnv).
//   - Every other job's mounts ARE the plan's decision about its workflow's
//     secrets, so a repository-level name absent from them is one the plan left
//     out (the pre-ruling deployment, a shared job that mounts only the
//     project's secrets) and demanding it would refuse a run nothing can
//     supply. A name the job does mount is required whatever the ruling says of
//     the file — a name the project covers included, which the file does not
//     decide.
//
// A job that carries no list at all is not read as one mounting nothing: no plan
// computed that environment (a local `fugaro exec --task-file`, a shell a person
// assembled), so there is no deployment to trust here and the pre-ruling answer
// stands — the declared name is required. Every job this release deploys carries
// the list, the empty one included, so the ruling's own deployment is never the
// ambiguous case.
func (r *run) declaredSecrets(wf config.Workflow) []config.Secret {
	if !config.RepoSecretsOff {
		return wf.Secrets
	}
	ignored, stated := r.ignoredSecrets()
	mounted, described := r.mountedEnvs()
	switched := !r.d.Local && envLookup(r.d.Env, credentialsServiceURLEnv) != ""
	out := make([]config.Secret, 0, len(wf.Secrets))
	for _, s := range wf.Secrets {
		if stated && slices.Contains(ignored, s.Name) {
			continue
		}
		if !switched && described && config.RepoLevelSecret(s.Name) && !slices.Contains(mounted, s.Env) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// redactRecords returns records with the text the agent can influence
// (test names from its reports, the retried IDs and the previous record's
// failed ones they copy, the warning quoting them, the scope filter built from
// the settings it can rewrite, and a sharded verify's own shard names, reasons,
// per-shard IDs and launch variables) redacted. The records it is given are left
// as they are. A selection keeps its files only on a record the runner made, the
// newest first, while maxStoredFileLists has room.
func (r *run) redactRecords(records []verify.Record) []verify.Record {
	out := make([]verify.Record, len(records))
	room := maxStoredFileLists
	for i, v := range slices.Backward(records) {
		v.Failed = r.redactAll(v.Failed)
		v.Flaky = r.redactAll(v.Flaky)
		v.Retried = r.redactAll(v.Retried)
		v.Warning = r.redact(v.Warning)
		v.ScopeFilter = r.redact(v.ScopeFilter)
		v.ShardEnv = r.redactAll(v.ShardEnv)
		// A copy: the runner's own records share the slice.
		v.Shards = slices.Clone(v.Shards)
		for j := range v.Shards {
			v.Shards[j].Name = r.redact(v.Shards[j].Name)
			v.Shards[j].Why = r.redact(v.Shards[j].Why)
			v.Shards[j].Failed = r.redactAll(v.Shards[j].Failed)
			v.Shards[j].Flaky = r.redactAll(v.Shards[j].Flaky)
		}
		if v.TestSelection != nil {
			sel := *v.TestSelection
			sel.Files = r.redactAll(sel.Files)
			if size := storedSize(sel.Files); v.Runner && size <= room {
				room -= size
			} else {
				sel.Files = nil
			}
			v.TestSelection = &sel
		}
		out[i] = v
	}
	return out
}

// maxStoredFileLists caps the selections' files a run's record holds: a record
// over runstore.MaxRecordBytes is not read again.
const maxStoredFileLists = 256 << 10

// storedSize is what files take in result.json, each on a line of its own.
func storedSize(files []string) int {
	size := 0
	for _, f := range files {
		quoted, _ := json.Marshal(f)
		size += len(quoted) + len("          ,\n")
	}
	return size
}

// noteRunnerVerify keeps a record this run's own verify returned in this
// process: the only records readiness counts (R8, D3980). final marks the
// record of a run's last test verify, so a run whose budget left it unrun is
// known to have made none.
func (r *run) noteRunnerVerify(rec verify.Record, final bool) {
	// The reason clips a name, and a cut secret no longer matches.
	rec.Named = r.redactAll(rec.Named)
	r.verifiesMu.Lock()
	r.runnerVerifies = append(r.runnerVerifies, rec)
	r.verifiesMu.Unlock()
	if final {
		r.finalVerifyRan = true
	}
}

// frozenBase is the base branch commit bootstrap froze, "" before it did.
func (r *run) frozenBase() string {
	if r.verifySettings == nil {
		return ""
	}
	return r.verifySettings.BaseSHA
}

// runnerVerifyRecords is the records this run's own verifies returned, marked as
// the runner's (R8, D3980); readiness adds the inherited (trustedVerifyRecords). The mark is the
// runner's to set, so a file claiming it decides nothing.
func (r *run) runnerVerifyRecords() []verify.Record {
	r.verifiesMu.Lock()
	defer r.verifiesMu.Unlock()
	out := make([]verify.Record, 0, len(r.runnerVerifies))
	for _, v := range r.runnerVerifies {
		v.Runner = true
		out = append(out, v)
	}
	return out
}

// verifyRecords is the records this run publishes: the files the state
// directory holds, with the run's own verifies written over them by record
// number and the mark set only where the runner made the record (R8, D3980).
// A record the agent wrote under a number the runner's own verify used is
// replaced whole; one it wrote under another number is published as it stands,
// unmarked, for the report and `runs show` — and read by nobody's readiness.
// Every record the runner made is in the result, so a file the agent deleted
// cannot hide one.
func (r *run) verifyRecords() ([]verify.Record, error) {
	files, err := verify.Records(r.d.StateDir)
	if err != nil {
		return nil, err
	}
	held := r.runnerVerifyRecords()
	mine := make(map[int]bool, len(held))
	for _, v := range held {
		mine[v.N] = true
	}
	out := make([]verify.Record, 0, len(files)+len(held))
	for _, f := range files {
		if mine[f.N] {
			// A number this run's own verify wrote: the file may have been
			// edited since, so the runner's copy is published below instead.
			continue
		}
		f.Runner = false
		out = append(out, f)
	}
	// Every record the runner made goes last, which is where its number puts
	// it: writeRecord numbers a record after the files already there.
	out = append(out, held...)
	return r.redactRecords(out), nil
}

// verifyBaseRefs names what verifyBase reads a run's base from: the branch
// whose remote-tracking commit is the pull request's base, and the head the run
// started on. A first run starts at its own branch's first commit; a follow-up
// at the pull request branch's head. A review run and an evaluate run make no
// test verify of their own and resolve neither.
func (r *run) verifyBaseRefs(cfg *config.Config) (branch, head string) {
	switch {
	case r.review || r.evaluate:
		return "", ""
	case r.follow != nil:
		return r.diffBase(), r.follow.startSHA
	default:
		return cfg.Git.BaseBranch, r.startSHA
	}
}

// verifyBase freezes the commit a sharded verify measures its change from: the
// merge base of the base branch's commit and the head the run starts on, both
// read before the agent runs and never a ref (R3, F21, F25). It is empty when
// either cannot be read, which the selection reads as "no base" and fails closed
// on — every shard runs.
func (r *run) verifyBase(ctx context.Context, repo *gitops.Repo, branch, head string) string {
	if branch == "" || head == "" {
		return ""
	}
	base, err := repo.CommitOf(ctx, "refs/remotes/origin/"+branch)
	if err != nil {
		r.d.Log.Warn("resolving the base branch's commit failed; the final verify selects every shard",
			"base", branch, "err", r.redact(err.Error()))
		return ""
	}
	mb, err := repo.MergeBase(ctx, base, head)
	if err != nil {
		r.d.Log.Warn("resolving the merge base failed; the final verify selects every shard",
			"base", branch, "err", r.redact(err.Error()))
		return ""
	}
	return mb
}

// verifyShards is the workflow's test shards as the verify settings carry them
// (internal/verify's own Shard, spec §1): the same fields, converted because the
// settings file's type and the config's are separate, so the engine decodes what
// it runs without the versions having to move together.
func verifyShards(shards []config.Shard) []verify.Shard {
	if len(shards) == 0 {
		return nil
	}
	out := make([]verify.Shard, len(shards))
	for i, s := range shards {
		out[i] = verify.Shard{
			Name: s.Name, Run: s.Run, Reports: s.Reports, RerunFailed: s.RerunFailed,
			When: verify.ShardWhen{Changed: s.When.Changed, Env: s.When.Env},
		}
	}
	return out
}

// checkShardEnvSecrets refuses a launch whose variables name one the workflow
// declares for a secret (R6, F28): the shard commands are handed the launch's
// values, so a name a secret uses would be shadowed for them — and
// task.Validate, which refuses the malformed and reserved names, cannot see the
// workflow, so this is where that rule holds for a task written another way
// than by the launcher.
func (r *run) checkShardEnvSecrets(wf config.Workflow) error {
	if len(r.spec.ShardEnv) == 0 || len(wf.Secrets) == 0 {
		return nil
	}
	secret := make(map[string]bool, len(wf.Secrets))
	for _, s := range wf.Secrets {
		secret[s.Env] = true
	}
	var names []string
	for name := range r.spec.ShardEnv {
		if secret[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	return fmt.Errorf("--env sets %s, which the workflow declares for a secret; rename it in shard_env", strings.Join(names, ", "))
}

// redactAll redacts each of ss, keeping nil as nil.
func (r *run) redactAll(ss []string) []string {
	if ss == nil {
		return nil
	}
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = r.redact(s)
	}
	return out
}

// checkBitbucketAPIRoot refuses a cloud run whose Bitbucket API root
// (FUGARO_BITBUCKET_API_URL) is neither Bitbucket's own API nor a root the
// owner allow-listed in the published policy (D474, T2.8). It runs before the
// provider opens, so a launcher who overrode the job's environment -- the
// variable is launcher-writable -- cannot have the run send the token to a
// host of their own. A local invocation keeps the override: it runs on the
// developer's own credentials, not the job's (Deps.Local).
//
// The roots are the project's published bitbucket_api_roots, read through the
// run's one policy read (projectPolicy, memoized and already made by
// admissionCheck): a node the run cannot read stops it there, and no node, or
// a node with no roots, admits only the default.
func (r *run) checkBitbucketAPIRoot(ctx context.Context) error {
	if r.d.Local {
		return nil
	}
	root := envLookup(r.d.Env, providers.EnvBitbucketAPIURL)
	if root == "" {
		return nil
	}
	canonical := canonicalAPIRoot(root)
	if canonical != "" && canonical == canonicalAPIRoot(bitbucket.DefaultBaseURL) {
		return nil
	}
	p, found, err := r.projectPolicy(ctx)
	if err != nil {
		return err
	}
	if found && p != nil {
		for _, allowed := range p.BitbucketAPIRoots {
			if c := canonicalAPIRoot(allowed); c != "" && c == canonical {
				return nil
			}
		}
	}
	where := "a root with no host"
	if u := parseAPIRoot(root); u != nil && u.Host != "" {
		where = "the host " + strconv.Quote(u.Host)
	}
	return fmt.Errorf("%s names %s, which is neither Bitbucket's own API (%s) nor a root this project's published policy allows: a cloud run sends its Bitbucket token to no other root. The owner allows the root by listing it in bitbucket_api_roots and running 'fugaro project policy publish'; until then, unset %s so the run uses Bitbucket's own API",
		providers.EnvBitbucketAPIURL, where, bitbucket.DefaultBaseURL, providers.EnvBitbucketAPIURL)
}

// canonicalAPIRoot is how a Bitbucket API root is compared: scheme and host
// case-folded and one trailing "/" trimmed, the normalization the node's own
// validator uses (projectpolicy.validBitbucketAPIRoots). It is an equality,
// never a prefix test -- a root that merely begins with an allowed one
// (https://api.bitbucket.org.evil.example/2.0) is another host and is refused.
// A value with no scheme or host canonicalizes to "" and matches nothing.
func canonicalAPIRoot(raw string) string {
	u := parseAPIRoot(raw)
	if u == nil {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + strings.TrimSuffix(u.Path, "/")
}

// parseAPIRoot parses raw, nil when it is not a URL: a value's host is read
// for the refusal's message and its parts compared by canonicalAPIRoot, and
// neither is done on a string that is not a URL.
func parseAPIRoot(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	return u
}

// openProvider opens the provider of kind, which from names the source of
// (for error messages), and fetches its first git credentials.
func (r *run) openProvider(ctx context.Context, kind, from string) error {
	if kind == gitprov.KindBitbucket {
		if err := r.checkBitbucketAPIRoot(ctx); err != nil {
			return err
		}
	}
	// A proxied Bitbucket run opens a tokenless provider whose requests go to
	// the forwarder (B1.7, G1): the job holds no token to give it, and the
	// service puts one on the wire. The opener is proxiedOpener's rather than
	// Deps' because the endpoint it carries is this run's own loopback listener
	// -- the run started it, and no launch-time wiring could know its port --
	// and because it carries the identity set the published node names (T16).
	// providers.Proxied refuses every kind but Bitbucket, so a proxied run
	// cannot open another provider by asking for one.
	// A forge credential this run's route serves from a workspace's service is
	// the workspace's and not the job's (WS18, D2979), so the provider is
	// opened the way a service-held credential is: no token and no key of the
	// job's own is read, whatever the environment carries, and the runner
	// installs the service's tokens below (C2.2, D145).
	//
	// The two arms are the two providers, and each is the same fact seen once:
	// bitbucket's requests go to this run's forwarder, which is pointed at the
	// service the route named -- the same one the model path's upstream calls
	// when the model kind is served there -- and github's provider is opened
	// keyless, its tokens coming from the mint below.
	forgeService, fromWorkspace, err := r.forgeService(ctx, forgeKind(kind))
	if err != nil {
		return err
	}
	open := r.d.OpenProvider
	switch {
	case r.proxied || (fromWorkspace && kind == gitprov.KindBitbucket):
		open = r.proxiedOpener(ctx, forgeService)
	case fromWorkspace && kind == gitprov.KindGitHub:
		open = providers.ServiceHeldGitHub(r.d.Env, nil, func(msg string) { r.d.Log.Warn(r.redact(msg)) })
	}
	p, secrets, err := open(ctx, kind, r.spec.Repo)
	for _, s := range secrets {
		r.addSecret(s)
	}
	if err != nil {
		return fmt.Errorf("opening the %s provider: %w", kind, err)
	}
	// With the installation's credentials service on, the App's key is the
	// service's and the provider was opened without one
	// (providers.FromEnv): this is where the run hands it the service the
	// installation opted into, so its installation tokens are minted there
	// and nowhere else (C2.2, D145). The install must happen before the
	// first GitAuth below, and it is not optional -- a provider that took
	// ServiceHeldKey refuses every token until one is installed, so a run
	// that skipped this would stop rather than mint in-job.
	src, err := r.serviceTokens(ctx)
	if err != nil {
		return err
	}
	if src != nil {
		if s, ok := p.(gitprov.ServiceTokenSetter); ok {
			s.UseServiceTokens(src)
		}
		if kind == gitprov.KindGitHub {
			r.actionsToken = src.Actions()
		}
	}
	r.provider, r.providerKind, r.providerFrom = p, kind, from
	if err := r.refreshGitAuth(ctx, bootstrapAuthMinValid); err != nil {
		if errors.Is(err, errNoReadOnlyToken) {
			// The arm's own boundary, not a provider that failed: the
			// provider this repository runs on has no read-only credential
			// to carry a challenger, so the run stops here, before the
			// clone (shadow.go, mintGitAuth).
			return r.refuseArm(err.Error())
		}
		return fmt.Errorf("getting git credentials from the %s provider: %w", kind, err)
	}
	r.resolveCommitIdentity(ctx)
	return nil
}

// resolveCommitIdentity sets the identity this run's commits carry, when the
// provider names one. GitHub links a commit's author and committer to
// accounts separately, by their own addresses, and a run sets both to that
// account's own noreply identity (gitops.BotIdentity): without this every
// run commit is authored by an address no account owns, so GitHub shows no
// author for it and CLA Assistant cannot tell whose it is (docs/git-providers.md).
//
// A provider with no account of its own (Bitbucket's, and the file-backed
// test provider) keeps gitops.Identity, and so does every failure here: the
// read is one API call a run can live without, so it is logged once and the
// run goes on rather than stopping over an identity.
//
// It runs in openProvider, which is called once per run and before the
// checkout when the provider's kind is known from the flag or the origin URL
// (bootstrap), and after it when fugaro.yaml names the provider. A checkout
// already open gets the identity in its environment here, so both orders
// commit as the same account.
func (r *run) resolveCommitIdentity(ctx context.Context) {
	reader, ok := r.provider.(gitprov.BotAccountReader)
	if !ok {
		return
	}
	account, err := reader.BotAccount(ctx)
	identity := gitops.BotIdentity(account.ID, account.Login)
	if err != nil || identity == nil {
		reason := "the provider named no account"
		if err != nil {
			reason = r.redact(err.Error())
		}
		r.d.Log.Warn("this run's commits carry the default identity: the git provider's bot account could not be read",
			"provider", r.providerKind, "reason", reason)
		return
	}
	r.identity = identity
	if r.repo != nil {
		r.repo.Env = gitops.WithVars(r.repo.Env, identity)
	}
}

// writeStampHooks writes the commit stamp of this run (A1, A3): two hook
// directories outside the checkout, one for the agent's own commits and one
// for the runner's, and the stamp the runner's own commits carry.
//
// Outside the checkout, because the hook directory is not part of the run's
// work: nothing in it is the agent's to read, commit, clean or push, and a
// directory inside the tree would put a file of the runner's in every diff of
// a commit the agent makes while the stamp is installed.
//
// Two directories, because the two kinds of commit want opposite things from
// the repository's own hooks. The agent's commits run under the directory
// chained to the repository's configured hooks — a repository's husky or
// lint-staged hook still runs on the agent's commits, which is the whole of
// constraint 2 — and the runner's own commits run under one that chains
// nowhere: the repository's configuration and $GIT_DIR/hooks are files and a
// directory the agent can write, and no code of the agent's runs inside a git
// call the runner makes.
//
// The runner's directory is made in a temporary directory of its own and not
// beside the agent's, because the agent's environment names the agent's one
// (StampEnv's core.hooksPath) and a sibling could be derived from it: an agent
// that could name the runner's directory could leave a prepare-commit-msg in
// it and have it run inside the runner's own commit. Nothing it writes in the
// checkout, or is told by its own stamp environment, reaches it.
//
// The chain directory is read once, here, so the 21 pass-throughs written for
// it each carry the answer instead of spawning a git of their own at every
// commit: `git rev-parse --git-path hooks` with the repository's own
// configuration, which is what core.hooksPath resolves to once the stamp's own
// environment entry is out of the way.
//
// The author is the launcher's, and only when the repository opted in
// (git.author: launcher) and the task carries one (Spec.Author, A2b): with no
// author here the commits are authored by the identity the run resolves, as
// every run's were before this (D606, constraint 3).
func (r *run) writeStampHooks(ctx context.Context) error {
	chain, err := r.repo.HooksDir(ctx)
	if err != nil {
		return fmt.Errorf("reading the repository's hook directory: %w", err)
	}
	agentRoot, err := os.MkdirTemp("", "fugaro-stamp-")
	if err != nil {
		return fmt.Errorf("making a directory for the run's commit hooks: %w", err)
	}
	r.stampHooks = filepath.Join(agentRoot, "agent")
	if err := gitops.WriteStampHooks(r.stampHooks, chain); err != nil {
		return fmt.Errorf("writing the run's commit hooks: %w", err)
	}
	// The second root is made once the first is written, and not beside it:
	// each root is named by the field removeStampHooks reads, so a failure
	// between the two would otherwise leave a directory nothing removes —
	// the one thing this pair of calls is here to prevent.
	runnerRoot, err := os.MkdirTemp("", "fugaro-stamp-")
	if err != nil {
		return fmt.Errorf("making a directory for the runner's commit hooks: %w", err)
	}
	r.runnerHooks = filepath.Join(runnerRoot, "runner")
	if err := gitops.WriteStampHooksNoChain(r.runnerHooks); err != nil {
		return fmt.Errorf("writing the runner's commit hooks: %w", err)
	}
	if r.cfg.Git.Author == config.GitAuthorLauncher && r.spec.Author != nil {
		r.stampAuthor = &gitops.Person{Name: r.spec.Author.Name, Email: r.spec.Author.Email}
	}
	r.repo.CommitHooks = r.runnerHooks
	r.repo.CommitStamp = func() gitops.Stamp {
		// Written again at each commit: the agent can write what git is about
		// to run. A failed write leaves no hook, and finalize counts that.
		if err := errors.Join(os.RemoveAll(r.runnerHooks), gitops.WriteStampHooksNoChain(r.runnerHooks)); err != nil {
			r.d.Log.Warn("rewriting the run's commit hooks failed", "err", r.redactErr(err))
		}
		return gitops.Stamp{Author: r.stampAuthor, Trailers: r.stampTrailers("")}
	}
	return nil
}

// removeStampHooks takes the two hook directories writeStampHooks made back
// out of the temporary directory, root and all — the MkdirTemp root of each
// holds the one hook directory and nothing else. The run's last commit is
// already made by the time it runs, and a hook of a finished run is a file
// nothing is left to read: what the commit stamp travels in is the environment
// of the commit, which is gone with the run. It is called from Run's deferred
// handler, with the gateway's close and the lock's release: the paths that
// return early out of it are the ones where another execution owns the run,
// and those never reach bootstrap's writeStampHooks to have a directory to
// remove.
func (r *run) removeStampHooks() {
	temp := filepath.Clean(os.TempDir())
	for _, dir := range []string{r.stampHooks, r.runnerHooks} {
		if dir == "" {
			continue
		}
		// The root MkdirTemp made and nothing else: this removes the parent
		// of the directory it is given, so a hook directory anywhere but
		// directly under the temporary directory — a repository's own hooks,
		// if the two fields ever named one — is refused rather than having
		// its parent taken with it.
		root := filepath.Dir(dir)
		if filepath.Dir(root) != temp {
			r.d.Log.Warn("refusing to remove a commit hook directory that is not the run's own", "dir", dir)
			continue
		}
		if err := os.RemoveAll(root); err != nil {
			r.d.Log.Warn("removing the run's commit hook directory failed", "dir", dir, "err", err)
		}
	}
}

// stampTrailers is the trailer set every commit a run makes carries: the run's
// own ID and the rigor mode it has resolved (D601). model is the pin of the
// stage that made the commit and is left out when there is none — a stage that
// pinned no model, and every commit the runner makes itself, which belongs to
// no stage (D602).
func (r *run) stampTrailers(model string) []gitops.Trailer {
	trailers := []gitops.Trailer{
		{Key: gitops.TrailerRun, Value: r.rec.RunID},
		{Key: gitops.TrailerRigor, Value: string(r.reachedRigor())},
	}
	if model != "" {
		trailers = append(trailers, gitops.Trailer{Key: gitops.TrailerModel, Value: model})
	}
	return trailers
}

// stageEnv is the environment a stage's agent runs in: the run's own, the
// stage's pins, and the stamp every commit it makes carries (A3). The model
// trailer is this stage's pin, read the same way the record's StageTiming
// reads it (cost.go).
//
// The stage's credential is the part of it that is not the run's own: a stage
// the run's stage-scoped Claude OAuth account serves gets that account's
// environment instead (stageAgentEnv, docs/mixed-credentials/spec.md §11),
// and the error here is the refusal of a stage whose account token the runner
// does not hold.
func (r *run) stageEnv(stage string, pins map[string]string) ([]string, error) {
	env, err := r.stageAgentEnv(stage, pins)
	if err != nil {
		return nil, err
	}
	if r.stampHooks == "" {
		return env, nil
	}
	stamp := gitops.Stamp{Author: r.stampAuthor,
		Trailers: r.stampTrailers(r.stageModel(stage))}
	return gitops.StampEnv(stamp, r.stampHooks, env), nil
}

// logUnstampedCommits writes the one line finalize owes about the commits it
// pushed: how many of the run's own commits carry no Fugaro-Run trailer
// (D603, constraint 6). The agent can unset its environment, name a hook
// directory of its own, or push the branch itself, so the trailers are a
// record and never proof — and the count is how a reader tells a run whose
// commits were stamped from one whose were not. Nothing is rewritten: a
// commit rewritten after it was made is a commit nothing verified.
func (r *run) logUnstampedCommits(ctx context.Context) {
	if r.repo == nil || r.stampHooks == "" {
		return
	}
	total, unstamped, err := r.unstampedCommits(ctx)
	if err != nil {
		r.d.Log.Warn("counting the run's commits without a Fugaro-Run trailer failed", "err", r.redactErr(err))
		return
	}
	r.d.Log.Info("the run's own commits and how many carry no Fugaro-Run trailer", "commits", total, "unstamped", unstamped)
}

// unstampedCommits counts the run's own commits and how many of them lack the
// trailer, in one git call: the boundary is guardBounds', which is the run's
// own work and never the checkout's origin/<base>, which the agent can repoint
// while a stage runs.
//
// The message is read through git's trailer placeholder rather than grepped:
// a Fugaro-Run line anywhere in the body is not a trailer, and a commit with
// an empty value has no run ID in it either. A trailer block prints as more
// than one line — one per value — so the lines that do not begin with a commit
// SHA belong to the commit before them.
func (r *run) unstampedCommits(ctx context.Context) (total, unstamped int, err error) {
	since, except, _ := r.guardBounds(ctx)
	// --ignore-missing is what the other readers of the same bounds get from
	// gitops.ReadableBounds: a base branch's tip that this checkout never
	// fetched is a bound git ignores rather than a git that refuses the whole
	// range, so a base the remote moved on to cannot cost the run its count.
	args := []string{"log", "--ignore-missing",
		"--format=%H%x09%(trailers:key=" + gitops.TrailerRun + ",valueonly)",
		"--end-of-options", since + "..HEAD"}
	for _, e := range except {
		args = append(args, "^"+e)
	}
	out, err := sessionGit(ctx, r.repo, args...)
	if err != nil {
		return 0, 0, err
	}
	var shas []string
	stamped := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if sha, value, ok := strings.Cut(line, "\t"); ok && gitops.ValidCommitSHA(sha) {
			shas = append(shas, sha)
			stamped[sha] = strings.TrimSpace(value) != ""
			continue
		}
		if strings.TrimSpace(line) != "" && len(shas) > 0 {
			stamped[shas[len(shas)-1]] = true
		}
	}
	for _, sha := range shas {
		if !stamped[sha] {
			unstamped++
		}
	}
	return len(shas), unstamped, nil
}

// serviceTokens returns the credentials service this run's github kind is
// served by as the source of its installation tokens, or nil when there is
// none: the project's own, which the job's environment names and which is
// every run with no record, or the workspace's, whose address the run's own
// route record carries (WS18, D2979). A run whose route serves the github kind
// from the workspace has a mint to make even where its own installation names
// no service, and the route's answer is what says so.
//
// nil is left for a run with no service at all: with the service off the App's
// key is the job's own and its provider mints tokens itself, as it always did.
//
// A LOCAL run whose environment names a service is refused rather than
// served, in the words serviceUpstream refuses the same situation in (D149):
// `fugaro exec` runs on the developer's own credentials and never through
// the credentials service, and a local run has no run identity for a mint to
// be verified by, so the only thing the service could do here is refuse the
// run later, further from the reason.
//
// The two identities a mint is verified by are the run's own Firebase ID
// token (runIDToken) and the job's Google ID token for the service's URL
// (metadataIDToken), and the job name is what the run reports it is in. The
// App's ID is the job's own environment value: a number, not a credential.
//
// It is built per provider, so each provider has the cache ServiceTokens
// documents -- one mint per hour per provider, not one per API call.
func (r *run) serviceTokens(ctx context.Context) (*github.ServiceTokens, error) {
	url, _, err := r.forgeService(ctx, creds.KindGitHub)
	if err != nil {
		return nil, err
	}
	if url == "" {
		return nil, nil
	}
	if r.d.Local {
		return nil, fmt.Errorf("this is a local run (%s) and its environment names a credentials service in %s: %s runs on the developer's own credentials and never through the credentials service (D149), and a local run has no run identity for a mint to be verified by. Unset %s to use the credentials this environment holds, or run this as a job", execName, providers.EnvCredentialsServiceURL, execName, providers.EnvCredentialsServiceURL)
	}
	// The job name is a claim the service holds to its own rule and decides
	// nothing from (C1.10), and a run that cannot name its job is a refusal
	// there rather than a call that named something else: a jobName failure
	// is reported as no job at all, which the service refuses.
	job, err := r.jobName()
	if err != nil {
		job = ""
	}
	return &github.ServiceTokens{
		URL:   url,
		AppID: envLookup(r.d.Env, providers.EnvGitHubAppID),
		IDToken: func(ctx context.Context) (string, error) {
			return metadataIDToken(ctx, r.d.Env, url)
		},
		RunIDToken: r.runIDToken,
		Job:        job,
		Now:        r.d.Now,
		RunEnded:   r.runEnded,
	}, nil
}

// runIDToken is the run's own Firebase ID token: the identity the budget
// backend admitted the run by, which is what the credentials service
// verifies a mint with (C1.10). It is the session's token as the run has it
// now, and never a copy taken once -- the session refreshes it under the run.
//
// The session that admitted the run is the budget session (r.sess), and it
// does not exist yet when the run's first git credential is fetched: the
// clone comes before the budget opens, and the policy read is what exchanges
// the launcher's custom token first (exchangeIdentity), so that read's
// session is the run's identity until the budget session takes over. Both
// are the same identity -- the claim check of the second exchange is the
// first's own -- so which one answers is a question of what exists, not of
// which the service trusts.
//
// An empty answer is not a fallback: a run with neither session cannot be
// verified by the service, and ServiceTokens refuses rather than calling
// under the job's identity alone.
func (r *run) runIDToken() string {
	r.mu.Lock()
	sess, tok := r.sess, r.ident.tok
	r.mu.Unlock()
	if sess != nil {
		return sess.IDToken()()
	}
	if tok != nil {
		return tok.Token()
	}
	return ""
}

// identityTokenForAsk returns the run's own Firebase ID token for a call made
// after the budget session may have taken over: the current token, refreshed
// first when it is close to expiry.
//
// The run's identity is a Firebase ID token and lives one hour; a run's time
// budget can outlast it. A call made through the live budget session presents
// that session's token, which the session's Keep keeps fresh -- but the
// storage token's ask is made on the identity this process exchanged before
// the session existed (OpenRunBucket's own run, whose session nothing else
// keeps), so past the hour it would present an expired token and the service
// would refuse the mint (403), stopping every read and write of a run that
// had outlived its first identity. This is where that identity is kept fresh,
// refreshed the way the budget session refreshes its own: with the refresh
// token the exchange answered.
//
// An empty answer is not a fallback (runIDToken): a run with neither session
// cannot be verified by the service, and the ask refuses rather than calling
// under the job's identity alone.
func (r *run) identityTokenForAsk(ctx context.Context) (string, error) {
	r.mu.Lock()
	sess, tok := r.sess, r.ident.tok
	r.mu.Unlock()
	if sess != nil {
		return sess.IDToken()(), nil
	}
	if tok == nil {
		return "", nil
	}
	now := r.d.Now
	if now == nil {
		now = time.Now
	}
	if tok.Expiry().Sub(now()) > storageIdentityRefreshMargin {
		return tok.Token(), nil
	}
	if err := tok.Refresh(ctx); err != nil {
		// Refresh installs nothing on error, so the token already in hand is
		// kept: if it still has life the ask is made with it rather than
		// failing here, and only an expired one makes the refresh an error.
		if !tok.Expiry().After(now()) {
			return "", fmt.Errorf("this run's identity token could not be refreshed for the storage token's ask: %w", err)
		}
	}
	return tok.Token(), nil
}

// branchClaim is the branch the run's identity may push (fb), "" for one that
// names none. It is read from the identity the policy read exchanged -- the
// same exchange budget.Open makes and the same claims it carries -- because
// the budget session does not exist yet where this is asked (startProxiedGit,
// before the clone, and runIDToken's comment has the rest).
func (r *run) branchClaim() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ident.tok == nil {
		return ""
	}
	return r.ident.tok.Claims().Branch
}

// startProxiedGit starts the loopback forwarder this run's git and Bitbucket
// API calls go through (B1.7, D495), and refuses the run before it starts when
// the identity it was handed could not push through it, or when the run is in
// a shared Bitbucket job the proxy does not serve.
//
// The branch-claim refusal is the first. The credentials service admits a push
// only for the branch the run's identity names (G6), so a run that pushes --
// a first run or a follow-up; a review run, an artifact run, an evaluate run
// and a challenger arm push nothing and are not judged -- cannot do its work
// with an identity that names no branch. Only a launcher older than fugaro branchClaimSince
// mints one of those: the claim is the launcher's to write (B1.1), and an
// identity without it is one that predates the claim. The run stops here,
// before the clone, rather than at its first push, where the service's refusal
// names nothing the operator can act on.
//
// The forwarder holds no credential (G5): it attaches the job's Google ID
// token, the run's own identity and the job's name to every request it makes,
// and it is the credentials service that authenticates the upstream one with
// the installation's token. Nothing here is a credential, so nothing here is
// redacted.
func (r *run) startProxiedGit(ctx context.Context) error {
	// The route decides which service this run's git traffic reaches (WS18,
	// D2979): the project's own, which is where it goes for every run with no
	// record and every run whose record serves the Bitbucket kind from its
	// project -- and the workspace's, at the address the record carries, for a
	// run whose forge credential of that kind is the workspace's.
	service, fromWorkspace, err := r.forgeService(ctx, creds.KindBitbucket)
	if err != nil {
		return err
	}
	if !r.proxied && !fromWorkspace {
		// Not proxied is the ordinary state of a per-repository job whose
		// published block does not admit its repository -- it carries its own
		// mounted token, and nothing about it changed (G9) -- and of every
		// repository of a provider this rule is not about. For a shared
		// Bitbucket job it is fatal, because that job mounts no token at all,
		// and sharedJobNeedsTheProxy is what says so in one clear sentence.
		return r.sharedJobNeedsTheProxy(ctx)
	}
	if !fromWorkspace && service == "" {
		// Belt and braces: admissionCheck decides proxied-ness from this same
		// variable, so a run that is proxied carries one. Refusing rather
		// than starting a forwarder with no service keeps the failure here,
		// where the reason is known, instead of at the first git command. A
		// run whose route serves the kind from the workspace carries the
		// address there and needs no variable of its own: the record is what
		// says where a credential is served (R3), and it is the address a
		// workspace's service is called at.
		return fmt.Errorf("this run's Bitbucket access goes through the installation's credentials service, and this job names no service (%s is not set): the run stops before anything is cloned", providers.EnvCredentialsServiceURL)
	}
	// A challenger arm is exempt for the same reason the three run kinds
	// above are: it publishes nothing, so no push of it needs a branch claim.
	// Left unexempt it would be refused here, before openProvider, and told to
	// upgrade a launcher -- when what is true of it is that a Bitbucket
	// repository is never a challenger at all (A2.1, mintGitAuth).
	if !r.review && !r.artifact && !r.evaluate && !r.shadow && r.branchClaim() == "" {
		// Which service this run's proxy chain ends at is the message's own
		// first clause: a run routed to the workspace was not admitted by its
		// project's published block, and telling its operator to look there
		// would name a record that says the opposite.
		where := fmt.Sprintf("the installation's credentials service (the published policy admits %s with proxy: true)", r.spec.Repo)
		if fromWorkspace {
			where = fmt.Sprintf("the workspace's credentials service (this repository's own credential route serves its Bitbucket credential there, %s)", r.spec.Repo)
		}
		return fmt.Errorf("this run's Bitbucket access goes through %s, and that service admits a push only for the branch the run's identity names (fb): this identity names none, so the launcher that started this run is older than fugaro %s. Upgrade Fugaro on the machine that launches this repository's runs (brew upgrade dimipaun/tap/fugaro), run 'fugaro update' to bring the installation and the job images to it, and launch it again — the run stops before anything is cloned, and nothing was pushed or changed",
			where, branchClaimSince)
	}
	job, err := r.jobName()
	if err != nil {
		return errors.New(r.redact(err.Error()))
	}
	o := gateway.GitForwardOptions{
		Service: service,
		Identity: gateway.Service{
			Job:        job,
			RunIDToken: r.runIDToken,
			IDToken:    func(ctx context.Context) (string, error) { return metadataIDToken(ctx, r.d.Env, service) },
			RunEnded:   r.runEnded,
		},
		Log: r.d.Log,
	}
	if fromWorkspace {
		// The record's address, and the identity this run presents there: a
		// workspace upstream and not the project's service (WS11's second
		// upstream, WS18). The project's own Service and Identity stay beside
		// it, because a run's proxy chain has one end and this is the route's
		// answer to which (R3).
		ws, err := r.workspaceUpstream(service)
		if err != nil {
			return fmt.Errorf("starting the Bitbucket forwarder: %w", err)
		}
		o.Workspace = ws
	}
	f, err := gateway.StartGitForward(ctx, o)
	if err != nil {
		return fmt.Errorf("starting the Bitbucket forwarder: %w", err)
	}
	r.forward = f
	return nil
}

// sharedJobNeedsTheProxy is the halt a run in a shared Bitbucket job reaches
// when the installation's credential proxy does not serve its repository, and
// nil for every other run.
//
// The job mounts no Bitbucket token at all (D2302: internal/infra deploys a
// Bitbucket profile no mount, and refuses a profile that carries one), so the
// proxy is the only thing that can carry this run's git, REST, submodule and
// LFS traffic to bitbucket.org. Where the published block does not serve the
// repository, nothing of this run could reach it, and the run says so before
// any git credential exists: without this it would go on to clone with no
// credential and stop at git's own "could not read Username for
// 'https://bitbucket.org'", which names neither the repository, nor the switch
// that is off, nor the list that is short.
//
// Nothing here decides a repository's admission: proxiedBitbucket already
// answered, from the same two facts the credentials service reads (the node's
// block, and the service's URL in the job), which is what stops this sentence
// from becoming a second verdict. The four ways that answer is no are told
// apart because each has its own fix, and each names the repository the run is
// for -- the one an operator edits the profile or the block for. A repository
// the proxy refuses is a policy edit and never a retry (contract.md, "A
// refusal as retryable").
func (r *run) sharedJobNeedsTheProxy(ctx context.Context) error {
	job, project := r.projectJob()
	if !project {
		// A per-repository job holds its own mounted token, so a repository
		// the block does not admit is exactly the run B1.7 left unproxied.
		return nil
	}
	// A project job's kind is the run's own on a profile job (runKind): the
	// profile job's name carries no forge, and this rule is about the
	// repository the run is for. A project job of another provider is not this
	// rule's at all.
	kind, ok := r.runKind()
	if !ok || kind != gitprov.KindBitbucket {
		return nil
	}
	canonical, err := projectpolicy.Canonical(kind, r.spec.Repo)
	if err != nil {
		// admissionCheck canonicalises the repository before it reaches the
		// project branch, so this is unreachable; refusing rather than
		// reporting an unpinned repository keeps a halt out of a message.
		return fmt.Errorf("the repository this run is for cannot be named in the project's policy: %w", err)
	}
	p, found, err := r.projectPolicy(ctx)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("this run is in the shared Bitbucket job %s, which mounts no Bitbucket token: its git, REST, submodule and LFS traffic reaches bitbucket.org only through the installation's credentials service, and that service does not serve %s", job.name(), canonical)
	var why string
	switch {
	case !found || p == nil || p.BitbucketToken == nil:
		why = fmt.Sprintf("This project has published no policy, or one whose bitbucket_token block is absent: the block is derived at publish time from project_secrets.%s.allow_data_to, which holds no repository today. Add it with 'fugaro secrets allow %s %s', then run 'fugaro update', which publishes the block and hands this job the service's URL",
			config.BitbucketSecret, config.BitbucketSecret, r.spec.Repo)
	case !p.BitbucketToken.Proxy:
		why = "The published policy's bitbucket_token block carries proxy: false, so the credentials service forwards nothing for it. Run 'fugaro update' with the current Fugaro, which republishes the block"
	case envLookup(r.d.Env, providers.EnvCredentialsServiceURL) == "":
		why = fmt.Sprintf("This job names no credentials service (%s is not set), so it has nothing to forward through. Run 'fugaro update' with the current Fugaro: it turns the proxy on for this project and hands its jobs the service's URL",
			providers.EnvCredentialsServiceURL)
	default:
		why = fmt.Sprintf("The published policy's bitbucket_token.allow_repos (%s) does not cover it. Add the repository with 'fugaro secrets allow %s %s', then run 'fugaro update', which publishes the widened list",
			strings.Join(p.BitbucketToken.AllowRepos, ", "), config.BitbucketSecret, r.spec.Repo)
	}
	return fmt.Errorf("%s. %s. The run stops before any git credential is requested and before anything is cloned", what, why)
}

// closeForward stops the forwarder, once, when the run is over. It is called
// from the deferred cleanup alone and never before finalize: the final push
// and the pull request finalize opens go through it, so a run that stopped it
// earlier would fail at the one thing it was launched to do.
func (r *run) closeForward() {
	r.mu.Lock()
	f, closed := r.forward, r.forwardClosed
	r.forwardClosed = true
	r.mu.Unlock()
	if f == nil || closed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), gatewayCloseTimeout)
	defer cancel()
	if err := f.Close(ctx); err != nil {
		r.d.Log.Warn("closing the Bitbucket forwarder failed", "err", r.redact(err.Error()))
	}
}

// refreshGitAuth gets git credentials valid for at least minValid and puts
// them in the environment of the runner's git and of the agent (design
// §6.2). With the GitHub provider this is what replaces a near-expiry
// installation token between stages. The credentials are validated (and the
// environment built) before r.auth is updated, so a bad refresh — for
// instance a token or username CredentialVars refuses — never clobbers
// working credentials with ones that can't be turned into an environment;
// the caller decides how to handle the error (fail at open, warn and keep
// the current ones mid-run).
func (r *run) refreshGitAuth(ctx context.Context, minValid time.Duration) error {
	auth, err := r.mintGitAuth(ctx, minValid)
	if err != nil {
		return err
	}
	vars, err := r.credentialVars(auth)
	if err != nil {
		return err
	}
	r.addSecret(auth.Token)
	for _, v := range auth.Env {
		r.addSecret(v)
	}
	r.auth = auth
	if r.repo != nil {
		r.repo.Env = gitops.WithVars(r.repo.Env, vars)
	}
	// A follow-up's agent gets no git credentials (design §6.1): the
	// runner fetches and pushes for it. Neither does a review run's
	// (design generic-tool §3.6, G12): the runner fetches its checkout(s)
	// itself, and never pushes or opens anything on its behalf. Nor an
	// artifact run's (design artifact-runs.md §3): its deliverable goes to
	// the runs bucket, nothing is ever pushed, and the plan stage is the
	// only agent stage there is. Nor an evaluate run's (A5.2): it starts no
	// agent at all, so nothing of it could use one. Nor a challenger arm's
	// (A2.1): the runner pushes nothing for it, and a credential in its
	// environment would be the one thing this store could still hand a
	// developer's repository through.
	if r.env != nil && r.follow == nil && !r.review && !r.artifact && !r.evaluate && !r.shadow {
		r.env = gitops.WithVars(r.env, vars)
	}
	return nil
}

// authVars is the environment that carries the current git credentials.
func (r *run) authVars() (map[string]string, error) {
	return r.credentialVars(r.auth)
}

// credentialVars builds the environment that carries auth's credentials
// against r.credURL. It errors when gitops.CredentialVars refuses auth's
// username or token (for instance one holding a newline), rather than
// silently dropping the credentials.
func (r *run) credentialVars(auth gitprov.GitAuth) (map[string]string, error) {
	vars := map[string]string{}
	switch {
	case r.forward != nil && r.credURL != "":
		// A proxied run (B1.7): the credential helper is installed against
		// the forwarder's endpoint carrying NO token -- the job holds none
		// (G1), and it is the credentials service that authenticates the
		// request on the wire -- and the rewrite that sends Bitbucket to the
		// forwarder goes in with it, so a git command the agent names
		// Bitbucket in reaches it only through the service. The helper's two
		// entries are gitops.CredentialVars'; the rewrite is the third.
		cred, err := gitops.CredentialVars(r.credURL, "", "")
		if err != nil {
			return nil, err
		}
		maps.Copy(vars, cred)
		vars["GIT_CONFIG_COUNT"] = "3"
		vars["GIT_CONFIG_KEY_2"] = "url." + r.forward.URL() + ".insteadOf"
		vars["GIT_CONFIG_VALUE_2"] = bitbucketOrigin
	case auth.Token != "" && r.credURL != "":
		cred, err := gitops.CredentialVars(r.credURL, auth.Username, auth.Token)
		if err != nil {
			return nil, err
		}
		maps.Copy(vars, cred)
	}
	maps.Copy(vars, auth.Env)
	return vars, nil
}

// bitbucketOrigin is the Bitbucket URL a proxied run's git environment
// rewrites to the forwarder (B1.7): the origin a launcher writes for a
// Bitbucket repository, and the one a git command of the agent's names. It is
// the host gitprov.KindForHost reads as KindBitbucket, with the trailing slash
// that makes the rewrite a textual prefix replacement and keeps
// "https://bitbucket.org.evil.example/" out of it.
const bitbucketOrigin = "https://bitbucket.org/"

// branchClaimSince is the Fugaro release whose LAUNCHER writes the branch the
// run may push into the run's identity (fb, B1.1): 0.14.0, the first release
// that carries the claim (internal/cli's budgetBranch, and the commit that
// added it is in no earlier tag). It is the version this run names when it
// refuses an identity that names no branch -- the launcher that started such a
// run predates the claim, whatever the run's own image is, and the fix is on
// the machine that launches the repository's runs.
//
// It is deliberately not the release the proxy ships in (internal/cli's
// proxySince, which names it for the image gate): the two facts are different
// and a reader who conflated them would name the wrong command's version at
// the operator. A launcher at any release between this one and the proxy's
// mints the claim a proxied run needs; only the image has to be that new.
const branchClaimSince = "0.14.0"

// warnAuthRefresh logs a mid-run git-credential refresh failure once per
// run: a persistent problem (an expiring provider, a misconfigured token)
// would otherwise print the same warning before every stage.
func (r *run) warnAuthRefresh(err error) {
	if r.authWarned {
		return
	}
	r.authWarned = true
	r.d.Log.Warn("refreshing git credentials failed; keeping the current ones", "err", r.redact(err.Error()))
}

// forwarderRemote is the runner's own forwarder endpoint for this run's
// repository: the URL the insteadOf rewrite credentialVars installs lands
// every Bitbucket URL on, and therefore the one the run's git credential is
// scoped to (B1.7). It is built from the run's own repository and the
// listener's address, never from the launcher's remote: what git asks its
// credential helper for is the rewritten URL, and the helper is installed for
// this endpoint alone.
//
// Nothing writes it into a checkout, and nothing hands it to git as a remote:
// it is derived per execution, from a listener whose port dies with the
// execution. The remote stays the Bitbucket URL, which is what makes a
// checkout an earlier execution left behind still fetchable -- the rewrite
// credentialVars installs sends every https://bitbucket.org/ URL a command or
// a tool names, the repository's own tooling included, to the endpoint of the
// execution that is running now.
func (r *run) forwarderRemote(remote string) string {
	if r.forward == nil {
		return remote
	}
	owner, name, ok := gitprov.SplitRepo(r.spec.Repo)
	if !ok {
		return remote
	}
	return strings.TrimSuffix(r.forward.URL(), "/") + "/" + owner + "/" + name + ".git"
}

// routedOrigin is the checkout's own remote when this run has an endpoint to
// route a nested fetch at and that remote is bitbucket.org's, and "false" for
// every other run: a run with no forwarder has no endpoint to point anything at
// (a per-repository job holds the token its own nested fetches need), and a
// checkout this run's provider does not host is one whose nested fetches are
// not this run's route to decide — a local run's own checkout, cloned from a
// path, declares its submodules against that path, and a route the run cannot
// map is not one it may refuse.
//
// The origin is read as it is *configured* (gitops' OriginConfigURL) and never
// as git reports it: a proxied run's environment rewrites every bitbucket.org
// URL to this execution's listener, and what a URL the repository itself
// declares is resolved against is the remote as it is written.
func (r *run) routedOrigin(ctx context.Context) (string, bool, error) {
	if r.forward == nil || r.repo == nil {
		return "", false, nil
	}
	origin, err := r.repo.OriginConfigURL(ctx)
	if err != nil {
		return "", false, err
	}
	if gitprov.KindForURL(origin) != gitprov.KindBitbucket {
		return "", false, nil
	}
	return origin, true, nil
}

// routeLFSEndpoint points git-lfs at this execution's forwarder (N2, R4): the
// checkout's lfs.url, which git-lfs reads in preference both to the endpoint it
// derives from the remote and to a .lfsconfig the repository commits
// (gitops' PointLFSAt).
//
// It is called before the checkout, and that is what the split from
// routeNestedFetches is for: the checkout is itself a fetch — a clone job's
// clone is --no-checkout (gitops.CloneBlobless), so CheckoutNewBranch fetches
// what it checks out, and the smudge filters the image installed run over the
// files it writes — so the LFS route has to be in the checkout's configuration
// before anything checks it out.
//
// Nothing else is written here. A run with no forwarder, or one whose checkout
// is not on bitbucket.org, writes nothing at all: no LFS endpoint is installed,
// so the checkout keeps exactly what the job's own configuration gives it —
// lfsFiltersOff is how review mode's checkouts already turn the filters off,
// and a per-repository job that is not proxied holds the token its own LFS
// traffic needs.
func (r *run) routeLFSEndpoint(ctx context.Context) error {
	origin, routed, err := r.routedOrigin(ctx)
	if err != nil || !routed {
		return err
	}
	endpoint, routed, err := r.nestedEndpoint(ctx, "the origin of this checkout", origin)
	if err != nil || !routed {
		return err
	}
	return r.repo.PointLFSAt(ctx, strings.TrimSuffix(endpoint, "/")+"/info/lfs")
}

// routeNestedFetches sends the fetches of the checkout's submodules through
// this execution's forwarder (N2, R4), so that a nested fetch reaches no more
// than the run's own fetch does: the same listener, the same credentials
// service, and the same repository list the published block holds (D2302).
//
// It is called once the run's own tree is checked out, because the tree is what
// it reads: gitops.Submodules reads the checkout's .gitmodules, and a clone
// job's clone is --no-checkout (gitops.CloneBlobless), so before the checkout
// there is no file to read — every submodule would go unrouted, and neither
// refusal below could fire. Nothing but a checkout fetches a submodule, so
// moving it after the checkout costs the route nothing: the LFS endpoint is the
// half that has to be written first (routeLFSEndpoint).
//
// Only the submodules on bitbucket.org are routed: a submodule of another host
// is left exactly as .gitmodules declares it, for the reasons nestedEndpoint
// gives. What it writes is the checkout's own configuration and never a tracked
// file (gitops' PointSubmoduleAt): submodule.<name>.url outranks what
// .gitmodules declares, and `git submodule init` writes it and never overwrites
// it. A route written into a tracked file would be a change of the run's own
// making in the work it commits, and the route belongs to this execution alone:
// the endpoint's port dies with it, and the next execution routes its own.
func (r *run) routeNestedFetches(ctx context.Context) error {
	if _, routed, err := r.routedOrigin(ctx); err != nil || !routed {
		return err
	}
	subs, err := r.repo.Submodules(ctx)
	if err != nil {
		return err
	}
	for _, sub := range subs {
		// The name is the repository's own text (.gitmodules is untrusted
		// content), and it is the subject of a refusal an operator reads.
		endpoint, routed, err := r.nestedEndpoint(ctx, fmt.Sprintf("the submodule %s of %s", safetext.OneLine(sub.Name), r.spec.Repo), sub.URL)
		if err != nil {
			return err
		}
		if !routed {
			continue
		}
		if err := r.repo.PointSubmoduleAt(ctx, sub.Name, endpoint); err != nil {
			return err
		}
	}
	return nil
}

// nestedEndpoint is the endpoint this execution's forwarder serves remote at:
// the forwarder's own URL with remote's path on it, which is the URL the
// insteadOf rewrite credentialVars installs lands every bitbucket.org URL on
// (forwarderRemote is this same endpoint for the run's own repository). routed
// is false for a remote this run's route is not for — one on another host, or
// one git parses no host out of at all — and the caller leaves that remote
// exactly as the repository declared it.
//
// Only bitbucket.org is routed because the insteadOf rewrite names bitbucket.org
// and nothing else: a submodule on another host — a public GitHub one inside a
// Bitbucket repository, a shape repositories do carry — is fetched anonymously
// by git exactly as it would be without this run, and this run withholds no
// credential from it (a shared Bitbucket job holds none for that host either,
// D2302, which is why nothing here needs one). Refusing it would stop every
// proxied run of a repository that declares one; what this run owes a refusal
// for is a Bitbucket repository its own access does not cover.
//
// what names the thing that declared the URL and is the subject of every
// refusal below, so the operator reads which submodule to edit. A nested fetch
// of bitbucket.org this run may not make is refused rather than routed: a URL
// whose path does not name a repository the forwarder can serve, and a
// repository the published block does not cover. Each has its own fix, and the
// service would refuse the same fetch a moment later with a class rather than a
// repository name (G7) — after the agent had started, which is what makes the
// sentence here worth having.
//
// The refusals never quote a remote as it was written: a URL a repository
// declares may carry a credential of its own, and remoteDisplay is what drops
// one.
func (r *run) nestedEndpoint(ctx context.Context, what, remote string) (endpoint string, routed bool, err error) {
	host, repoPath, ok := gitprov.SplitRemote(remote)
	if !ok || gitprov.KindForHost(host) != gitprov.KindBitbucket {
		return "", false, nil
	}
	repo := gitprov.TrimRepoPath(repoPath)
	// The repository as the policy spells it, which is what the block's
	// allow_repos is written in (projectpolicy.Canonical): a pattern is
	// provider-qualified and a bare "acme/lib" — what the URL's path holds —
	// matches nothing.
	canonical, err := projectpolicy.Canonical(gitprov.KindBitbucket, repo)
	if err != nil {
		return "", false, fmt.Errorf("%s names %s, which does not name a Bitbucket repository as owner/name: a nested fetch is made through this run's forwarder, whose path is the repository it serves, and a path that is not one cannot be served. Point it at the repository it is, or at a relative URL git resolves against this checkout's own remote", what, remoteDisplay(remote))
	}
	p, found, err := r.projectPolicy(ctx)
	if err != nil {
		return "", false, err
	}
	if !found || p == nil || p.BitbucketToken == nil || !(projectpolicy.AdmitRepo(p.BitbucketToken.AllowRepos, canonical) || projectPatternNames(p.BitbucketToken.AllowRepos, canonical)) {
		return "", false, fmt.Errorf("%s is the repository %s, which this run's Bitbucket access does not cover: a submodule's fetch and an LFS object's reach bitbucket.org through the installation's credentials service, which serves a repository only when the published policy's bitbucket_token.allow_repos covers it (the block is derived at publish time from project_secrets.%s.allow_data_to). Add the repository with 'fugaro secrets allow %s %s', then run 'fugaro update', which publishes the widened list. The run stops before the agent starts and before any git credential is requested", what, canonical, config.BitbucketSecret, config.BitbucketSecret, repo)
	}
	return strings.TrimSuffix(r.forward.URL(), "/") + "/" + repo, true, nil
}

// originURL returns the checkout's origin URL, or the remote it will be
// cloned from when there is no checkout yet.
func (r *run) originURL(ctx context.Context) string {
	if repo, err := gitops.Open(r.d.WorkDir, nil); err == nil {
		if u, err := strip(repo).OriginURL(ctx); err == nil {
			return u
		}
	}
	return r.d.Remote
}

// fail records the first reason the run cannot produce a ready PR.
func (r *run) fail(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failLocked(reason)
}

// failWithClass is fail for a site that can also name the class the cause is
// in: the two answer one question, so they are written together and the first
// failure keeps both, and a class can never describe a sentence the record
// does not carry. finalize's failed case is what reads the pair back
// (failureClass), and a site that knows only the reason leaves the class to
// whichever task reads that cause from the run's own state.
func (r *run) failWithClass(class failure.Class, reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failReason != "" {
		return
	}
	r.failReason, r.failClass = reason, class
}

// failLocked is fail for a caller holding r.mu.
func (r *run) failLocked(reason string) {
	if r.failReason == "" {
		r.failReason = reason
	}
}

// failureClass is the class of the reason the run failed for, and
// unclassified when no site named one: a failure the vocabulary does not hold
// is counted rather than dropped, and its count is the signal to name it.
// Every site that chooses a class of its own writes the record's ending
// itself, so this is only what finalize's failed case reads.
func (r *run) failureClass() failure.Class {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failClass == "" {
		return failure.Unclassified
	}
	return r.failClass
}

// endClass is an error that carries the class of the ending it will cause. The
// errors that end a run without going through r.fail still know their cause
// where they are raised — a configuration the runner refuses before any work
// starts, a forge call finalize could not make — and the ending itself is
// written far from there, by Run's deferred fallback, which has only the error
// left. It wraps, so errors.Is and errors.As keep answering what they answered
// before this existed (the shadow arm's own refusal among them), and the
// fallback reads the class back with endClassOf.
type endClass struct {
	class failure.Class
	err   error
}

func (e endClass) Error() string { return e.err.Error() }

func (e endClass) Unwrap() error { return e.err }

// endClassOf is the class the ending of err is written with: the class an
// endClass carries, and infra_error for every other error — the run never got
// far enough to name anything else, which is what the fallback wrote for all
// of them before this existed (design §3).
func endClassOf(err error) failure.Class {
	// Any git call can meet the key, so no one site names this class.
	var key *gitops.ConfigKeyError
	if errors.As(err, &key) {
		return failure.ConfigInvalid
	}
	var ec endClass
	if errors.As(err, &ec) {
		return ec.class
	}
	if errors.Is(err, agent.ErrNoClaudeToken) {
		return failure.NoClaudeToken
	}
	return failure.InfraError
}

// stateDirOutsideCheckout validates that stateDir is non-empty, resolvable,
// and disjoint from workDir in both directions, so it can be neither inside,
// equal to, nor an ancestor of the checkout. Symlinks are resolved first, so
// a state dir that only looks outside the checkout is refused too. This must
// run before any git or filesystem work.
func stateDirOutsideCheckout(workDir, stateDir string) error {
	if stateDir == "" {
		return errors.New("state dir must not be empty")
	}
	bad := fmt.Errorf("state dir %s must be outside the checkout %s", stateDir, workDir)
	absWork, err := resolvePath(workDir)
	if err != nil {
		return bad
	}
	absState, err := resolvePath(stateDir)
	if err != nil {
		return bad
	}
	sep := string(filepath.Separator)
	fromWork, err := filepath.Rel(absWork, absState)
	if err != nil || !(fromWork == ".." || strings.HasPrefix(fromWork, ".."+sep)) {
		return bad
	}
	fromState, err := filepath.Rel(absState, absWork)
	if err != nil || !strings.HasPrefix(fromState, ".."+sep) {
		return bad
	}
	return nil
}

// resolvePath returns p as an absolute path with symlinks resolved. Only the
// part of p that exists can be resolved; the rest (a checkout still to be
// cloned, a state dir still to be created) is appended unchanged.
func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	var rest []string
	for dir := abs; ; dir = filepath.Dir(dir) {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(append([]string{resolved}, rest...)...), nil
		}
		if dir == filepath.Dir(dir) {
			return abs, nil
		}
		rest = append([]string{filepath.Base(dir)}, rest...)
	}
}

// prFile is where the agent writes the PR title and body.
const prFile = "pr.md"

// clearStateDir removes Fugaro's own entries left in stateDir by an earlier
// run, creating stateDir if it is absent. The directory is operator-chosen,
// so anything else in it is left alone.
func clearStateDir(stateDir string) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return fmt.Errorf("creating state dir %s: %w", stateDir, err)
	}
	if err := verify.ClearState(stateDir); err != nil {
		return err
	}
	for _, name := range []string{prFile, followupFile, discoveredFile, publishRequestFile} {
		if err := os.Remove(filepath.Join(stateDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("removing stale %s: %w", name, err)
		}
	}
	return nil
}

// bashTimeoutSlack is added to timeouts.verify for the agent's Bash tool
// timeout, so the tool never kills `fugaro verify` before verify's own
// timeout does. The lazy restore's cap (restoreBound) is added too: a served
// verify may spend it before the tests start.
const bashTimeoutSlack = 2 * time.Minute

// openCheckout opens the checkout the run works on at r.d.WorkDir: the tree it
// found there when the run works on one (r.cloned false), and otherwise a clone
// of the run's remote. A run that clones has no usable baked tree, so its clone
// is the blobless one gitops.CloneBlobless makes — full history, no file
// contents until the checkout of the task's ref needs them — and its job
// installs the tools the checkout declares (provision). cloneVars are the git
// credentials authVars built.
//
// Which of the two it is was decided before this call, by the function that
// settled the tree (openBakedCheckout, checkProjectCheckoutOrigin): a tree the
// image baked and this run may work on, a fresh clone because there was none or
// the one there was went (discardBakedCheckout), or the work directory a local
// invocation was given, which is its caller's and is opened as it stands. Read
// here rather than asked of the filesystem again, so the clone's shape cannot
// disagree with the tree the run decided on.
//
// The branch cloned is the remote's own default branch, not
// git.base_branch: that is in the repository's fugaro.yaml, which cannot be
// read before the checkout exists. It costs nothing — bootstrap's FetchBase
// brings origin/<base> up to date before anything reads it — and the task's
// own ref is fetched separately either way (CheckoutNewBranch).
//
// A checkout the image baked is not always at the work directory: on the
// shared image D1900 gives every per-repository job it is at a per-slug path
// under BakedRepoRoot, and bootstrap makes that path the work directory when it
// is this run's repository's (openBakedCheckout). Every arm below therefore
// works on r.d.WorkDir alone.
//
// remote is where the clone comes from. It is r.cloneURL's answer for this run
// — computed from task.json, the job's provider and the policy on a project
// job, the job's environment's remote on a per-repository one (projectjob.go) —
// and never r.d.Remote read again here: the two must be the same string the
// admission check and the credential URL were built from.
//
// A clone is held to the push binding like a tree the image laid down
// (checkBakedCheckoutOrigin, CF1, F39): a checkout is where the run's branch
// lands, and a clone can still carry a rewrite from the machine's own git
// configuration. What the binding reads is the checkout and not the environment
// the clone was made with (heldCheckout).
func (r *run) openCheckout(ctx context.Context, remote string, cloneVars map[string]string) (*gitops.Repo, error) {
	env := gitops.WithVars(gitops.IdentityEnvFor(r.identity), cloneVars)
	if !r.cloned {
		return gitops.OpenOrClone(ctx, r.d.WorkDir, remote, env, modelCredentialVars...)
	}
	if remote == "" {
		return nil, fmt.Errorf("%s holds no checkout and this run has no remote to clone (%s is empty)", r.d.WorkDir, RemoteEnv)
	}
	repo, err := gitops.CloneBlobless(ctx, r.d.WorkDir, remote, "", env, modelCredentialVars...)
	if err != nil {
		return nil, err
	}
	// The push binding holds a clone the run made for itself too (CF1, F39):
	// what it protects is where the run's branch lands, and a clone carries a
	// rewrite from the machine's own git configuration as readily as a baked
	// tree carries one (TestPushBindingOnFreshClone). It is read through
	// heldCheckout and not through the environment the clone was made with. A
	// local invocation is not held to it here, though its baked tree is: this
	// clone is of the remote the caller's own invocation named (F24), while a
	// tree already in the caller's work directory is one the run did not make.
	if kind, ok := r.cloneKind(); ok {
		held, err := r.heldCheckout(repo)
		if err != nil {
			return nil, err
		}
		if err := r.checkBakedCheckoutOrigin(ctx, kind, held); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

// heldCheckout is the checkout a run cloned for itself as the push binding reads
// it: the same tree, opened on its own configuration instead of through the git
// environment the clone was made with (cloneVars).
//
// That environment carries exactly one rewrite, and it is this run's own route
// to the credentials service's forwarder — every bitbucket.org URL onto this
// execution's loopback listener (credentialVars). Read through it, a fresh clone
// of a proxied run answers the guard with an http endpoint and the run stops on
// the one rewrite Fugaro itself wrote (the review finding on this change). What
// the binding decides is what the checkout says about where a push lands — the
// origin git recorded for the clone, the pushurls the checkout carries, a remote
// section named by the URL, and the rules it meets in the machine's own git
// configuration, which this read keeps.
func (r *run) heldCheckout(repo *gitops.Repo) (*gitops.Repo, error) {
	held, err := gitops.Open(repo.Dir, nil)
	if err != nil {
		return nil, err
	}
	return strip(held), nil
}

// checkoutKind is the git provider kind the repository this run is for is named
// under, and whether this run can name one at all. It is the job identity's own
// answer: a project job's provider is the one its name pins (projectjob.go), and
// a per-repository job's is the kind this run's storage slug derives
// (providerForSlug). A run that can name none — a local invocation launched with
// a provider kind no slug derives — has no repository to hold a checkout to, and
// so nothing for the binding to decide.
// cloneKind is checkoutKind for a clone the run made for itself: a local
// invocation is held to no push binding there (F24).
func (r *run) cloneKind() (string, bool) {
	if r.d.Local {
		return "", false
	}
	return r.checkoutKind()
}

func (r *run) checkoutKind() (string, bool) {
	return r.runKind()
}

// BakedRepoRoot is the directory a shared image keeps the repositories it baked
// in: one checkout per repository, named by the repository's storage slug
// (openBakedCheckout). The name is fixed here rather than discovered because
// both ends of the layout are Fugaro's own code — the bake step writes these
// directories (internal/imagebake's Root, which a generated definition spells
// into the image), and a run of the image reads them here, as a sibling of the
// work directory. The two ends are one layout only while a job's work directory
// is what the base image and `fugaro exec` say it is, which is what
// TestBakedRootIsTheJobWorkDirectorysSibling pins: the constants agreeing is not
// something either package can check for the other.
//
// It is a sibling of the work directory and never a path inside it, because the
// work directory is the run's own checkout and a repository the image merely
// carries is not part of it.
const BakedRepoRoot = "baked"

// BakedDir is where a run whose work directory is workDir finds the checkout a
// shared image baked for slug: a sibling of the work directory (BakedRepoRoot).
// It is the path internal/imagebake's generated stage writes into the image and
// the one openBakedCheckout opens, and it is exported — and openBakedCheckout
// goes through it — because the layout has one end in each package, so a test
// is the only place that can hold them together (internal/cli's
// TestBakedRootIsTheJobWorkDirectorysSibling, over the work directory a job's
// image actually starts in).
func BakedDir(workDir, slug string) string {
	return filepath.Join(filepath.Dir(workDir), BakedRepoRoot, slug)
}

// openBakedCheckout settles the checkout this run finds in its image, before
// anything of the run can use it.
//
// A checkout in the image is not one this run made, and which repository it is
// a checkout OF is not a property of the path it sits at. The run therefore
// opens the work directory when it holds a checkout and, otherwise, the
// directory the image baked this run's own repository at (BakedRepoRoot,
// named by the run's storage slug) — and never another repository's, which is
// the half of the shared image's layout that a single clone at a fixed path
// could not do (D1900: a per-repository job runs the project's catalog image,
// which bakes the project's repositories and not just this run's, F7).
// Whichever checkout it opens is then held to the repository its task names
// (checkBakedCheckoutOrigin); a run with neither clones (openCheckout), and so
// does a cloud run whose tree is not this run's repository's or cannot be read
// at all: the tree goes before the agent starts and the run clones its own
// (discardBakedCheckout, CF1, D3440). A local invocation keeps the refusal
// instead — its work directory is its caller's, and nothing of a caller's is
// removed (F24) — which is also what keeps the binding a halt rather than a
// fallback for the run that has no image to clone instead of.
//
// Adopting the per-slug directory is what makes it the run's work directory,
// and everything bootstrap reads about the checkout from there on reads this
// one: which remote the clone, the fetches and the push name (cloneURL's
// phase-1 answer), and which remote's credential is scoped to the endpoint git
// will open (credentialVars). bootstrap therefore calls this before it asks
// where the run clones from.
//
// Only a per-repository job looks here, and returns below for the other class:
// a project job's image bakes the project's repositories, and the run settles
// the checkout it works on in checkProjectCheckoutOrigin instead — the reset,
// the verification and the removal of the rest that D2308 and D2309 put there.
// What this class shares with that one is D2309, and it is done here: the other
// repositories the image baked are removed before this function adopts the
// per-slug directory, because that read is a property of the image's layout and
// not of the job class — this class runs the same shared image (D1900). So
// whichever class a run is in, the checkout it works on is settled under this
// binding, and the image's other repositories are gone, before anything of the
// run reads one. And the run must be able to name the repository its task
// names under the kind its own slug derives (providerForSlug): a slug no
// provider kind produces — what `--provider fake` gives a local invocation —
// names no repository to call a baked directory after and no remote to hold the
// checkout the run finds to, so such a run looks for neither.
//
// A local run whose slug does derive one (`fugaro exec --run <slug>/<id>`) is
// held to the binding like a cloud one, and deliberately: the slug it was given
// keys its bucket paths, its locks, its cache and its budget session, so a
// checkout of another repository is not this run's to work on and push from
// there either.
func (r *run) openBakedCheckout(ctx context.Context) error {
	slug := r.d.Store.Slug()
	kind, ok := providerForSlug(slug, r.spec.Repo)
	if !ok {
		return nil
	}
	if _, project := r.projectJob(); project {
		return nil
	}
	// The other repositories the image baked go before anything of this run
	// reads one (D2309, review F23): this class runs the same shared image a
	// project job does (D1900), so the image bakes the project's repositories
	// and not just this run's. Here rather than after the adoption below, which
	// rewrites r.d.WorkDir: the directories are found by their position beside
	// the work directory the job started in — the image's own, which is why a
	// local invocation, whose work directory is its caller's, removes nothing
	// there at all (review F24, removeOtherBakedRepos).
	if err := r.removeOtherBakedRepos(); err != nil {
		return err
	}
	repo, err := gitops.Open(r.d.WorkDir, nil)
	if err != nil {
		dir := BakedDir(r.d.WorkDir, slug)
		// No checkout at the work directory: this run's own repository is at
		// its own baked path on a shared image, and a run that has none there
		// either has no baked checkout at all — the image baked nothing for
		// this repository (a shared dependency layer, F35, or an entry whose
		// bake leaves it out), so the run clones its own (D3440).
		if repo, err = gitops.Open(dir, nil); err != nil {
			r.cloned = true
			return nil
		}
		// The run's state stays outside the checkout it works on, and from
		// here the checkout it works on is this one.
		if err := stateDirOutsideCheckout(dir, r.d.StateDir); err != nil {
			return err
		}
		r.d.WorkDir = dir
		// A third remote the run's git commands can name, beside the job's own
		// FUGARO_REMOTE and the origin of a checkout in the work directory:
		// bootstrap registers both of those before anything can quote them, and
		// this checkout's origin is only read here. What a remote can carry is
		// what gets registered, never the path itself (addRemoteSecrets).
		r.addRemoteSecrets(r.originURL(ctx))
	}
	if err := r.checkBakedCheckoutOrigin(ctx, kind, repo); err != nil {
		return r.discardBakedCheckout(ctx, err)
	}
	return nil
}

// discardBakedCheckout removes the tree the image laid down and sends the run
// to a clone of its own (CF1, D3440): the tree is another repository's, or no
// remote ties it to any, and either way it is not one this run may work on — so
// it goes, logged in one line, before the agent starts, and the clone is made
// in the work directory the job itself started in. What a fallback must never
// do is leave the tree where anything of the run can read it (F39): the work
// directory is where the agent's stages run, and the run adopts another
// directory when the image baked this run's repository at its per-slug path.
//
// A local invocation keeps the refusal it was handed: its work directory is its
// caller's and the directories beside it are the caller's too, so a local run
// removes nothing at all and stops instead (F24, removeOtherBakedRepos).
//
// The run clones from the remote it computed (cloneURL, read after this) and
// never from the tree that went, and the clone is opened once the provider is
// up: openCheckout makes it.
//
// reason is the refusal the tree's own guard wrote; it is what the log line
// reports, so a reader of the run's log sees why the tree went.
func (r *run) discardBakedCheckout(ctx context.Context, reason error) error {
	if r.d.Local {
		return reason
	}
	r.d.Log.Warn("the checkout the image holds is unusable; removing it and cloning this run's repository", "err", r.redact(reason.Error()))
	// The tree the run would have worked on goes, and the work directory it
	// started in goes with it when they differ: the clone is made there, and
	// what the image or an earlier execution left in it is not this run's
	// either. os.RemoveAll on the path a clone is about to fill is what makes
	// the clone possible at all — git clones into a directory that is empty or
	// absent and refuses one that is not.
	dirs := []string{r.d.WorkDir, r.jobDir}
	if slug := r.d.Store.Slug(); slug != "" && r.jobDir != "" {
		dirs = append(dirs, BakedDir(r.jobDir, slug))
	}
	for _, dir := range dirs {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("removing the unusable checkout at %s: %w", dir, err)
		}
	}
	r.d.WorkDir = r.jobDir
	r.cloned = true
	r.bakeDiscarded = true
	return nil
}

// settleTree puts the checkout this run works on into the state the run works
// from, and falls back to a clone when it cannot (CF1, D3440, F26).
//
// A fetch or a checkout the tree cannot do is the second way a checkout the
// image laid down proves unusable — the first is a guard's refusal, before this
// (openBakedCheckout, checkProjectCheckoutOrigin) — and the tree goes for it
// exactly as it does for the first: an execution whose job timed out mid-fetch
// leaves a tree whose index and refs disagree with its objects, an image built
// from a remote that has since moved or vanished leaves one whose origin answers
// nothing, and neither is a reason to end a run that has a remote of its own to
// clone. The fallback happens once, and the second attempt is on a clone this
// run has just made, whose failure is the one that ends bootstrap.
//
// The configuration is read after this and never inside it, which is why the
// fetch is here rather than in readBaseConfig: a fugaro.yaml this run cannot use
// is that failure and not a broken tree, and the clone it would fall back to
// carries the same file — so a bad file is reported, not retried by cloning.
func (r *run) settleTree(ctx context.Context, repo *gitops.Repo, remote string, cloneVars map[string]string) (*gitops.Repo, error) {
	err := r.checkoutTree(ctx, repo)
	if err == nil || r.cloned {
		return repo, err
	}
	if err := r.discardBakedCheckout(ctx, err); err != nil {
		return nil, err
	}
	next, err := r.openCheckout(ctx, remote, cloneVars)
	if err != nil {
		return nil, fmt.Errorf("opening checkout %s: %w", r.d.WorkDir, err)
	}
	repo = strip(next)
	r.repo = repo
	// The LFS endpoint is configured in the checkout's own git configuration,
	// and the checkout that carries it is the one that just went: the clone
	// starts unrouted.
	if err := r.routeLFSEndpoint(ctx); err != nil {
		return nil, err
	}
	if err := r.checkoutTree(ctx, repo); err != nil {
		return nil, err
	}
	return repo, nil
}

// checkoutTree is the git half of bootstrap's checkout: the branch this run
// works on, the fetch of the ref its base is read at, and the checkout each
// mode makes of it. It is the half that says whether the tree is usable, which
// is why it runs before the configuration is read (settleTree).
func (r *run) checkoutTree(ctx context.Context, repo *gitops.Repo) error {
	ref := r.spec.Ref
	switch {
	case r.follow != nil:
		pending := r.restoreLFS(ctx, repo, "refs/heads/"+r.spec.Branch)
		if err := r.checkoutFollowUp(ctx, repo); err != nil {
			return err
		}
		r.saveLFS(ctx, repo, pending)
	case r.review, r.evaluate:
		// Review and evaluate read their configuration from the base branch
		// (readBaseConfig), which is origin/<ref>, so it is fetched here.
	default:
		pending := r.restoreLFS(ctx, repo, ref)
		if err := repo.CheckoutNewBranch(ctx, ref, r.firstRunBranch()); err != nil {
			return fmt.Errorf("checking out %s: %w", ref, err)
		}
		r.saveLFS(ctx, repo, pending)
		return nil
	}
	if err := repo.FetchBase(ctx, ref); err != nil {
		return fmt.Errorf("fetching base %s: %w", ref, err)
	}
	return nil
}

// checkBakedCheckoutOrigin refuses the checkout a run works on when it is not
// this run's repository's (F7, IS8, CF1): the run would commit another
// repository's source under this run's slug, push it with a git credential
// minted for this run's repository, and open the pull request as this
// repository's.
//
// It runs on whichever checkout the run opens, and that is now two kinds of
// them (CF1, D3440): a tree the image laid down — the work directory's or the
// per-slug one openBakedCheckout has just adopted, which admission never saw —
// and the clone the run makes for itself when it finds no usable tree
// (openCheckout), whose own configuration can carry a rewrite from the
// environment it was cloned in. The binding is the one that holds either: a
// checkout is where the run's branch lands, and whether the run made it is no
// part of that.
//
// The refusal is the admission's own remote binding (remoteAdmissionErr), read
// against the checkout the run is about to work on instead of the remote it was
// launched with. On a per-repository job a cloud run has had its origin checked
// there already; what this adds is the origin of the checkout the run actually
// opens, and the same check for a local run, which has no admission at all. A remote that names no repository at all — a local path,
// an empty remote, an scp-like remote whose userinfo is everything in front of
// its colon — passes exactly as it does there, which is what keeps a local
// invocation's own checkout usable. An scp-like remote that does name a
// repository (git@github.com:acme/app.git) is compared like any other, and one
// naming another repository is refused here as it is there: the binding reads
// the path a remote names whichever spelling it is written in
// (remoteRepoPath), and the ssh spelling is no exception to it.
//
// It runs where checkProjectCheckoutOrigin does, before the provider is opened,
// so a refusal means no git credential was ever requested and nothing was
// fetched.
//
// The fetch URL is not the only URL this checkout can send the run's git to.
// The run's last git command is a push of its own branch to origin
// (gitops' Push), and git sends that push to the remote's pushurl when the
// checkout sets one, resolved through insteadOf and pushInsteadOf as well —
// while the run's git credential is scoped to the remote's endpoint and not to
// its path (gitops' CredentialURL), so a pushurl naming another repository on
// the provider's own host carries this repository's credential to it. A
// checkout whose origin is this run's repository and whose pushurl is not would
// therefore pass on its origin and push the run's branch into the other
// repository, which is the same hole by another door: every push URL is held to
// the binding too. A push URL that is the fetch URL is the ordinary case (no
// pushurl is set) and is not compared twice.
//
// A push that names the origin URL rather than the remote is the third door,
// and it is the one the two reads above leave open between them. That push is
// the checkpoint's (gitops' PushFastForward is handed origin's URL, which is
// what keeps a pushurl set after the read from redirecting it) and it meets the
// checkout's url.*.pushInsteadOf and url.*.insteadOf rules, while `git remote
// get-url --push` answers for the *remote*: on a checkout that sets a pushurl
// the rewrite is nowhere in its answer, so a checkout whose pushurl is this
// repository and whose configuration rewrites the URL a push names to another
// one would pass both reads and send every checkpoint into that other
// repository, with this repository's credential and under this run's slug. The
// URL that push names is the one this function read, which git's read of the
// remote has already rewritten once, so a rule matching what another rule
// produced is a rewrite of this push too. gitops' PushURLs resolves both kinds
// against the origin URL, in the order git reads them, and returns what they
// produce with the rest — which is why it is given the URL this function read.
//
// A remote named by that URL is the fourth door. A checkout can carry a section
// [remote "https://github.com/acme/app.git"] — a remote whose name is the URL —
// with a push URL of its own, and git resolves the URL a push names to a remote
// by name, so the checkpoint push goes to that section's push URL while both of
// the reads above answer for the remote named "origin" and for the URL's own
// rewrite. gitops' PushURLs asks git for the URL read as a name too, so that
// section's push URL is in the list this function holds to the binding.
func (r *run) checkBakedCheckoutOrigin(ctx context.Context, kind string, repo *gitops.Repo) error {
	origin, err := strip(repo).OriginURL(ctx)
	if err != nil {
		return fmt.Errorf("the checkout at %s carries no origin this run can read, and this run is for %s: what a run pushes to and works on is decided by the repository its task names and never by a checkout nothing ties to it, so the run stops before any git credential is requested", repo.Dir, r.spec.Repo)
	}
	if err := remoteAdmissionErr(origin, kind, r.spec.Repo, r.d.Store.Slug()); err != nil {
		return fmt.Errorf("the checkout at %s is not this run's repository: %w", repo.Dir, err)
	}
	pushURLs, err := strip(repo).PushURLs(ctx, origin)
	if err != nil {
		return fmt.Errorf("the checkout at %s carries no push URL this run can read, and this run is for %s: the run's branch is pushed to this checkout's own origin, so a checkout whose push URL cannot be read is one this run cannot say where its work would land, and the run stops before any git credential is requested", repo.Dir, r.spec.Repo)
	}
	for _, url := range pushURLs {
		if url == origin {
			continue
		}
		// The refusal is the binding's decision and not its sentence: every
		// sentence remoteAdmissionRefusal writes is about the remote the run
		// *clones* from (the job's environment, or the origin of a checkout in
		// the work directory), and a push URL is neither of those. The reasons
		// it refuses for are this one's too — another repository, another host,
		// an endpoint a credential is scoped to that the launcher writes none
		// of — so the decision is reused and the sentence is this one's.
		if err := remoteAdmissionErr(url, kind, r.spec.Repo, r.d.Store.Slug()); err != nil {
			return fmt.Errorf("the checkout at %s pushes to %s, which is not this run's repository: the run's last git command pushes its branch to origin (gitops' Push), which git sends to the remote's pushurl when the checkout sets one, and a checkpoint pushes by origin's URL (gitops' PushFastForward), which git sends to the remote that URL names when the checkout has one and otherwise rewrites by the checkout's url.*.pushInsteadOf and url.*.insteadOf rules — and the run's git credential is scoped to the remote's endpoint rather than to its path, so the branch would land in another repository with this repository's credential, under the slug %s, while the pull request would be opened for %s: what a run pushes to is decided by the repository its task names and never by a checkout nothing ties to it, so the run stops before any git credential is requested", repo.Dir, remoteDisplay(url), r.d.Store.Slug(), r.spec.Repo)
		}
	}
	return nil
}

func (r *run) bootstrap(ctx context.Context) error {
	spec, digest, err := r.d.Store.ReadTaskDigest(ctx)
	if err != nil {
		return fmt.Errorf("reading task spec: %w", err)
	}
	r.spec, r.taskDigest = spec, digest
	r.rec.RunID, r.rec.Repo = spec.RunID, spec.Repo
	// Set, not appended: a resumed run bootstraps over its own record.
	r.rec.WaitsOn = nil
	for _, in := range spec.PublicationInputs {
		if in.PR > 0 && in.Repo != "" {
			r.rec.WaitsOn = append(r.rec.WaitsOn, runstore.WaitsOn{Repo: in.Repo, PR: in.PR, Publication: in.Name, Version: in.Version, Run: in.Run})
		}
	}
	// The owner's ruling this launch was given (OD1), onto the record with the
	// rest of what the task says the run is: it is the answer the brief below
	// works from, and a reader of the record has to find the same text the
	// agent was given. A follow-up launched without one refines this with the
	// ruling the run before it worked from, once that record has been read
	// (recordRuling, owner.go).
	r.rec.OwnerRuled = spec.OwnerRuled
	// The task's arm, before anything else the task's text can reach: an
	// arm refuses the run further down the very path an unsampled run
	// takes (shadow.go, readArm).
	if err := r.readArm(); err != nil {
		return err
	}
	// Read before the sync below moves the checkout off the baked commit.
	r.rec.Image = r.imageInfo(ctx)

	// Every credential the run's two remotes can carry — the job's own
	// FUGARO_REMOTE and the origin of a checkout already in the work
	// directory — is in the redactor before anything can quote either of
	// them: the run's own record, which the claim below is what writes, the
	// admission refusal further down, git's messages about a remote it could
	// not reach, and result.json.
	r.addRemoteSecrets(r.d.Remote)
	r.addRemoteSecrets(r.originURL(ctx))

	if r.owned {
		r.save(ctx)
	} else if err := r.claimRecord(ctx); err != nil {
		// Claimed before the lock, so two executions of one run are
		// always told apart here (design §4.7) — and before the admission
		// check below, so a duplicate is told it is a duplicate whatever
		// else about it would have been refused (fugaro exec exits a
		// duplicate as a remote error, and prints no record).
		return err
	}
	if r.d.SpendErr != nil {
		return fmt.Errorf("the budget in the job's environment: %w", r.d.SpendErr)
	}
	// A cancel that landed before the run started is seen now, not only
	// at the watcher's first poll, before anything is cloned or locked.
	if ok, err := r.d.Store.CancelRequested(ctx); err != nil {
		r.d.Log.Warn("checking for a cancel request failed", "err", r.redact(err.Error()))
	} else if ok {
		return fmt.Errorf("%w before the run started", ErrCancelled)
	}
	if spec.IsFollowUp() {
		r.follow = &followState{}
	}
	// An evaluate run's review_prs is who its verdict is signed for, not a
	// pull request it checks out (the merge judge, checked below).
	if len(spec.ReviewPRs) > 0 && spec.Mode != recipe.ModeEvaluate {
		r.review = true
	}
	// What this run's reviews are checked against, read here rather than at the
	// review stage: the root task of a follow-up is read out of the runs bucket
	// before any agent of this run has run, so an agent that rewrote the record
	// it is judged against could not (taskspec.go, R16, F34).
	r.readReviewSpec(ctx)
	// An artifact run's shape comes from the TASK SPEC's mode, beside
	// r.review and for the same reason: resolveRecipe runs further down,
	// after the configuration is read, and the checkout arm above is
	// decided in between (design artifact-runs.md §3, plan Task 2). The
	// resolved recipe is cross-checked against this below, in both
	// directions.
	if spec.Mode == recipe.ModeArtifact {
		r.artifact = true
	}
	// An evaluate run's shape comes from the task spec's mode too, and for
	// the same reason: its checkout arm is decided before the recipe is read,
	// and a mode: evaluate recipe holds one registered step and no
	// repository command.
	if spec.Mode == recipe.ModeEvaluate {
		r.evaluate = true
	}
	// The work directory the job started in, before anything adopts a tree the
	// image baked elsewhere: a run that discards such a tree clones here
	// (discardBakedCheckout).
	r.jobDir = r.d.WorkDir
	if err := stateDirOutsideCheckout(r.d.WorkDir, r.d.StateDir); err != nil {
		return err
	}

	// The run's admission, in the order the security property needs it:
	// task.json has been read, the project's policy is read here (memoized;
	// Task 1.3), and only then is the provider opened and the clone made. No
	// git credential is requested, nothing is cloned, and no lease, no
	// outcome and no spend is written, so a run that is not admitted for this
	// repository leaves exactly one trace: its own run record, claimed above
	// and carrying the refusal — which is what makes it visible to the
	// operator and to the launcher instead of looking like a run that never
	// started (R2-12). It is the record and nothing else: the claim above is
	// what makes this execution the run's owner, and a duplicate was turned
	// away there.
	if err := r.admissionCheck(ctx); err != nil {
		return err
	}

	// The forwarder a proxied run reaches Bitbucket through (B1.7), started
	// here: after the admission, which is what decides that this run is
	// proxied (its one read of the published node), and before anything of
	// this run talks to Bitbucket -- the git environment built below points
	// every Bitbucket URL at it, so the clone, every fetch and the final push
	// go through it.
	if err := r.startGit(ctx); err != nil {
		return err
	}

	// The checkout this run works on, settled before where it clones from is
	// asked, because D1900 makes every per-repository job run the project's
	// catalog image, which is shared by the project's repositories and holds
	// this run's own at its per-slug path and not at the work directory: a
	// per-repository job's remote is the phase-1 answer, "the origin of a
	// checkout already in the work directory, else the job's remote"
	// (cloneURL), and a baked job's environment carries no FUGARO_REMOTE — its
	// checkout is the only thing that names the repository. Asked the other way
	// round, that answer is the empty string for exactly the run the adoption
	// exists for: the credential URL is built from it below, so the bootstrap
	// fetch, the agent's git and the final push would all run with no git
	// credential at all (the review finding on this change).
	//
	// It is also the per-repository half of checkProjectCheckoutOrigin's
	// question, for the job that may hold a baked checkout: which repository the
	// one in the image is a checkout of, and whether this run may work on it at
	// all (a shared image bakes several; the project job's half is that
	// function's, which resets this run's own and removes the rest, D2308,
	// D2309). Here rather than in openCheckout, which is
	// called once the provider below has minted this run's git credential, so a
	// refusal is still a run that requested nothing.
	if err := r.openBakedCheckout(ctx); err != nil {
		return err
	}
	// The checkout this run works on is settled only now, and the record's
	// image has to name the commit that checkout is at. The read above ran
	// while the work directory held the image's own checkout or nothing at all
	// — on the shared catalog image every per-repository job runs (D1900) it
	// holds no checkout of this run's repository — where imageInfo falls back
	// to the commit the image's own record names, which belongs to whichever
	// repository the image was built from and not to this run's. Read again
	// here: after the adoption, and still before the sync below moves the
	// checkout off the baked commit.
	if sha := r.bakedHead(ctx); sha != "" {
		if r.rec.Image == nil {
			r.rec.Image = &runstore.ImageInfo{}
		}
		r.rec.Image.BakedCommit = sha
	}
	// Where this run clones from (design §4.1(1), plan task 3.3 step 3). On a
	// project job the answer is computed from task.json's repository, the
	// job's own provider and the policy's clone URL for it, so FUGARO_REMOTE
	// is not read at all and a launcher who overrode it cannot point the run
	// at another repository; on a per-repository job it is the phase-1 answer
	// (a checkout's origin, else the job's remote) — that origin being the
	// adopted checkout's when openBakedCheckout adopted one — and, where the
	// image's tree was discarded and the job names no remote, the same computed
	// URL (cloneURL).
	remote, err := r.cloneURL(ctx)
	if err != nil {
		return err
	}
	if err := r.checkProjectCheckoutOrigin(ctx, remote); err != nil {
		return err
	}
	// A proxied run keeps the remote it was given -- the launcher's Bitbucket
	// URL, the origin of a checkout an earlier execution left here, which is
	// that same URL, or the URL this run computed for a project job
	// (cloneURL, which repourl.CloneURL builds on bitbucket.org too) -- and it
	// is the insteadOf rewrite its git environment carries (credentialVars)
	// that sends every Bitbucket URL to this execution's forwarder. The remote
	// is not rewritten to the endpoint because git reaches it through what the
	// checkout records, not through what this function hands it: a port
	// written into the remote would be one an earlier execution drew, dead by
	// the time this one fetches, and the
	// final push would go to nobody. Written this way, the port exists in the
	// environment alone and every execution routes by its own.
	//
	// The git credential is the one thing scoped to the endpoint: git asks its
	// helper for the URL it is about to open, which is the rewritten one.
	r.credURL = gitops.CredentialURL(r.forwarderRemote(remote))
	// The clone and fetch below may already need credentials, so the
	// provider is opened now if anything but fugaro.yaml names it.
	switch job, project := r.projectJob(); {
	case project:
		// On a project job the provider is the one admissionCheck resolved and
		// matched (runKind, projectjob.go): the run's identity's, a
		// profile job's name carrying no forge. FUGARO_GIT_PROVIDER is not consulted here even as a
		// default: a run that got this far has already refused if the variable
		// disagreed (admissionCheck).
		kind, ok := r.runKind()
		if !ok {
			// Unreachable: admissionCheck refused a run whose slug and
			// repository name no one repository under any kind, and it runs
			// before the provider is opened.
			return fmt.Errorf("this run is in the project job %s, and the slug it was launched with is not the slug of the repository its task names under any provider kind: the run stops before opening a provider", job.name())
		}
		if err := r.openProvider(ctx, kind, "the project job "+job.name()); err != nil {
			return err
		}
	case r.d.ProviderKind != "":
		if err := r.openProvider(ctx, r.d.ProviderKind, "the --provider flag"); err != nil {
			return err
		}
	default:
		if kind := gitprov.KindForURL(remote); kind != "" {
			// remote may carry embedded userinfo (a token in the remote
			// URL); the message never quotes more than scheme://host.
			display := remote
			if r.credURL != "" {
				display = r.credURL
			}
			if err := r.openProvider(ctx, kind, "the origin URL "+display); err != nil {
				return err
			}
		}
	}
	cloneVars, err := r.authVars()
	if err != nil {
		return fmt.Errorf("building git credentials: %w", err)
	}
	repo, err := r.openCheckout(ctx, remote, cloneVars)
	if err != nil {
		return fmt.Errorf("opening checkout %s: %w", r.d.WorkDir, err)
	}
	r.repo = strip(repo)
	// Before the checkout, which is where an LFS object would be fetched: a
	// checkout of an LFS repository brings its objects in through the smudge
	// filters, and a route written after it would be written after the fetch
	// that needed it.
	if err := r.routeLFSEndpoint(ctx); err != nil {
		return err
	}
	// The tree this run works on, put into the state the run works from before
	// anything reads it. A fetch or a checkout the tree cannot do is the second
	// way a checkout the image laid down proves unusable — the first being a
	// guard's refusal, above — and a tree that cannot be brought to that state
	// goes, with the run cloning its own (settleTree, CF1, D3440, F26).
	//
	// The configuration is read after this and never inside it: a fugaro.yaml
	// this run cannot use is that failure and not a broken tree, and the clone
	// it would fall back to carries the same file.
	if repo, err = r.settleTree(ctx, repo, remote, cloneVars); err != nil {
		return err
	}
	var cfg *config.Config
	var startErr error // reading a first run's start commit (checkpoints)
	switch {
	case r.follow != nil:
		// The pull request's branch, with the configuration of its base.
		r.rec.Branch = spec.Branch
		if cfg, err = r.readBaseConfig(ctx); err != nil {
			return err
		}
	case r.review:
		// mode: review skips CheckoutNewBranch entirely: there is no
		// branch of this run's own, and r.rec.Branch is set only as the
		// branch lock's key (acquireLock), never pushed or read back as a
		// ref. The configuration comes from the base branch, exactly as a
		// follow-up's does (readBaseConfig), since review mode never
		// trusts a pull request's own fugaro.yaml.
		r.rec.Branch = "fugaro/" + spec.RunID
		if cfg, err = r.readBaseConfig(ctx); err != nil {
			return err
		}
		// A cloned run's checkout is --no-checkout (gitops.CloneBlobless), and
		// review mode checks out no branch of its own, so it checks the
		// base out here — after settleTree's fetch of origin/<ref>, and
		// before provision, which reads the mise config from the working
		// tree: the base branch's, the same branch the run's configuration
		// comes from, not whatever branch the remote happens to call its
		// default. (A review-only run checks the pull request's own head
		// out into this directory later, in checkReviewPRs.)
		if r.clones() {
			if err := repo.CheckoutRef(ctx, "origin/"+spec.Ref); err != nil {
				return fmt.Errorf("checking out %s: %w", spec.Ref, err)
			}
		}
	case r.evaluate:
		// mode: evaluate checks no branch out (stephook.go): its step runs no
		// repository command and reads no file of the tree, so unlike review
		// mode — whose provision reads the mise config from the working tree
		// — a clone job's clone is left exactly as --no-checkout made it. The
		// configuration still comes from the base branch, as a review run's
		// does: the task's ref names the configuration a repository recipe
		// and the workflow come from, never a tree this run would read. As
		// for review mode, r.rec.Branch is the branch lock's key alone
		// (acquireLock), never pushed or read back as a ref.
		r.rec.Branch = "fugaro/" + spec.RunID
		r.skipPR = true
		if cfg, err = r.readBaseConfig(ctx); err != nil {
			return err
		}
	default:
		branch := r.firstRunBranch()
		r.rec.Branch = branch
		// The start commit, read at once and locally: a checkpoint never
		// pushes a tip at or behind it (nothing of the agent's yet), and it
		// is the base the workflow guard measures the run's changes
		// against (workBase) — the task's ref, which is not the base branch
		// when the run was started from another one. Recorded as it is read,
		// so what the guard compared against is in the record.
		if startErr = r.readStart(ctx, repo, branch); startErr != nil && r.guardCoversStart() {
			return startErr
		}
		data, err := config.ReadFugaroYAML(filepath.Join(r.d.WorkDir, "fugaro.yaml"))
		if err != nil {
			return fmt.Errorf("reading fugaro.yaml at %s: %w", spec.Ref, err)
		}
		if cfg, err = r.resolveConfig(ctx, data); err != nil {
			return err
		}
	}
	// The submodules of the tree this run will work on, once that tree is
	// here: a clone job's clone is --no-checkout (openCheckout, gitops'
	// CloneBlobless), so the .gitmodules it is read from exists only after the
	// checkout each arm above makes (a run whose arm checks nothing out —
	// evaluate, whose step reads no file of the tree — has no tree and so no
	// nested fetch to route). Before any stage, so a submodule this run may not
	// fetch stops it here, naming the repository, rather than at git's own
	// "could not read Username" once the agent is running.
	if err := r.routeNestedFetches(ctx); err != nil {
		return err
	}
	name, wf, err := cfg.SelectWorkflow(spec.Workflow)
	if err != nil {
		// The file is what is refused here: a workflow the task does not name
		// and the configuration defines more than one of is a fugaro.yaml the
		// runner cannot run as it stands, which is config_invalid's own case.
		return endClass{failure.ConfigInvalid, fmt.Errorf("selecting workflow: %w", err)}
	}
	if err := spec.Apply(cfg, &wf); err != nil {
		return fmt.Errorf("applying task overrides: %w", err)
	}
	// The workflow's job shape, once the config is resolved and the
	// overrides are applied: the selection is a name the published policy must
	// define (plan task 3.1 step 1, the fail-closed half).
	if err := r.checkJobShape(ctx, name, wf); err != nil {
		return err
	}
	// And the credential the job holds, against the one this run's own
	// configuration resolved to (plan task 3, design §4.4 rows 6 to 9): the
	// runner's own half of the launch gate, here because the job identity is a
	// fact of admissionCheck, which ran before any git credential existed.
	if err := r.checkProjectJobAccount(ctx); err != nil {
		return err
	}
	rcp, rrec, err := r.resolveRecipe(ctx, cfg)
	if err != nil {
		// The refusals about the recipe itself carry config_invalid already
		// (recipe.go, which raises them); a read that failed leaves it to the
		// deferred fallback, the way every other machinery error does.
		return err
	}
	// The digest step is the runner's own work (T3.2): it writes the run
	// reports the repository is missing and commits them, with no model call,
	// and planOf has no arm for it (it must be the first step of a mode:
	// implement recipe, recipe.order). Marked here, right after the recipe is
	// resolved and before any stage, and dispatched in agentLoop in place of
	// implement: a run that reached implement instead would spend a full
	// stage on the recipe's prompt and open an ordinary pull request in its
	// name — the opposite of what run-digest asks for. The launcher's image
	// gate refuses a digest launch against a release image that predates the
	// step (digestSince, internal/cli/recipes_skew.go).
	r.digest = recipe.UsesDigest(rcp)
	// The diagnose step is a model stage, and it stands in commands.render's
	// place rather than beside it (D2402): a recipe holding the step is
	// mode: artifact like the digest recipes, but what it delivers is the
	// answer the model wrote into out/, not the output of a command the
	// repository wrote. Marked here, right after the recipe is resolved and
	// before any stage, and dispatched in artifactMode in place of the render
	// (artifact.go): a run that rendered instead would run the repository's
	// render command in the step's place and end succeeded/artifacts having
	// diagnosed nothing — the catalog's troubleshoot names
	// out/diagnosis.md and out/diagnosis.json, which no repository's render
	// writes, so its run would even end with an empty artifact set. The
	// launcher's image gate refuses a diagnosis launch against a release
	// image that predates the step (T-TC6's *Since constant,
	// internal/cli/recipes_skew.go); this is the arm the resolved recipe
	// decides.
	r.diagnose = recipe.UsesDiagnose(rcp)
	// The rebase step is the runner's own work plus one model stage for the
	// conflicts (rebase.go, E5): its run's step is the whole plan, it reviews
	// nothing and it opens no pull request — what it delivers is a branch put
	// back on its base, and the head it leaves is reviewed by a run of its own
	// (G13, D2043). Marked here, right after the recipe is resolved, and
	// dispatched in agentLoop in place of implement for the same reason the
	// digest step is: the loop below walks review levels, and this run has
	// none. The launcher's image gate refuses a rebase launch against a
	// release image that predates the step (escalationSince, internal/cli/
	// recipes_skew.go).
	r.rebase = recipe.UsesRebase(rcp)
	// The commit-reports step is the runner's own work too (periodic-reviews
	// R9, E5): it writes the stored reports the launcher handed in into the
	// project's designated folder and commits them, with no model call and no
	// implement stage, and planOf has no arm for it (it must be the first step
	// of a mode: implement recipe, recipe.order). Marked here, right after the
	// recipe is resolved and before any stage, and dispatched in agentLoop in
	// place of implement for the digest step's own reason: a run that reached
	// implement instead would spend a full stage on the recipe's prompt and
	// open a pull request that holds a model's edits rather than the store's
	// documents.
	//
	// Its folder comes from the published policy and is resolved here with it,
	// before any stage, because a run with no designation -- or one that names
	// another repository, or a folder no report may be written under -- has
	// nothing to commit and must be refused while it still costs nothing: a
	// designation read at the step would spend the recipe's review round first
	// and fail after it. The launcher's image gate refuses a commit-reports
	// launch against a release image that predates the step (reportsCommitSince,
	// internal/cli/recipes_skew.go).
	r.commitReports = recipe.UsesCommitReports(rcp)
	if r.commitReports {
		dir, err := r.reportsCommitDesignation(ctx, rrec.Name)
		if err != nil {
			// The refusal is the launch that was wrong, not the machinery: it
			// carries the designation's own class, the way an unregistered
			// step's or an --attach recipe's refusal does.
			return endClass{failure.ConfigInvalid, err}
		}
		r.reportsDir = dir
	}
	// A follow-up cannot run one whatever this image executes: a report run
	// is launched on its own, because it lists the records it may read and
	// refuses while another report run of the repository is going
	// (digestManifest, internal/cli/run_digest_manifest.go), and a follow-up
	// carries no manifest at all — the launcher writes one for a fresh
	// report launch only. Refused here, keyed on the RESOLVED recipe, which
	// is the arm the launcher's own report refusals cannot be: a repository
	// recipe by name is read here, at this run's base, and not there
	// (refuseFollowUpReportMode, internal/cli/recipes_resolve.go).
	if r.follow != nil && recipe.UsesDigest(rcp) {
		return fmt.Errorf("recipe %s holds the digest step, which writes this repository's run reports; this task continues pull request #%d, and a report run is launched on its own — it lists the records it may read and refuses while another report run of the repository is going — so it cannot continue one", rrec.Name, spec.PR)
	}
	// The commit-reports step has no such reason and no way to work without
	// one either: a follow-up carries no reports at all, because the list is
	// the launcher's and a fresh commit launch writes it (spec.Reports), so a
	// follow-up of a commit run would reach the step, find nothing handed in
	// and die inside it as an infrastructure failure rather than as the launch
	// that was wrong. Refused here by the same rule and for the same reason the
	// digest step is: a report run is launched on its own, from the designated
	// repository's checkout, and never continues a pull request.
	if r.follow != nil && recipe.UsesCommitReports(rcp) {
		return fmt.Errorf("recipe %s holds the commit-reports step, which commits this project's stored run reports; this task continues pull request #%d, and the reports are handed to a launch rather than to a follow-up, which carries none — so it cannot continue one", rrec.Name, spec.PR)
	}
	// A rebase recipe puts an existing branch back on its base (E5): a first
	// run has none — it cuts its own branch from the task's ref, whose base
	// is the commit it came from — so the step would rebase nothing, re-run
	// the tests for a branch nobody asked about and then find no branch on
	// origin to push to, which reads as a branch someone deleted rather than
	// as the launch that was wrong. Rung 0 is launched on the pull request
	// whose branch it rebases (--pr N, E10a).
	if r.follow == nil && recipe.UsesRebase(rcp) {
		return fmt.Errorf("recipe %s puts the branch of an existing pull request back on its base, and this task continues no pull request, so there is no branch to rebase: launch it on the pull request it rebases (--pr N)", rrec.Name)
	}
	// A merge judge recipe (E6) judges one thing: the brief its launch left
	// under the run's own prefix — the diff at a pull request's head, the
	// findings the ladder still has open there and the head they belong to
	// (MergeJudgeInput, runstore.MergeJudgeInputName). Without one the run
	// would start, resolve this recipe and die at its first step on a missing
	// object, as a config error rather than as the launch that was wrong;
	// refused here by name instead, at this run's base and before any stage, as
	// the rebase arm above is. The test is the brief itself and not the recipe,
	// because the launcher that writes one is the escalation ladder's (E10a,
	// E10b): a launch it serves carries the brief and passes here, and one it
	// could not write is refused with the object named rather than halfway
	// through a run.
	if recipe.UsesMergeJudge(rcp) {
		_, err := r.d.Store.ReadFile(ctx, runstore.MergeJudgeInputName)
		if errors.Is(err, runstore.ErrNotFound) {
			return fmt.Errorf("recipe %s holds the merge_judge step, whose whole work is one read of a brief left under the run's own prefix — the diff at a pull request's head, the findings the ladder still has open there and the head they belong to — and this launch left none at %s: the launcher that writes one is the escalation ladder's, so a merge judge run is launched by the ladder rather than by hand", rrec.Name, runstore.MergeJudgeInputName)
		}
		if err != nil {
			return fmt.Errorf("the brief a merge judge run reads at %s could not be read: %w", runstore.MergeJudgeInputName, err)
		}
	}
	switch {
	case r.review && rcp.Mode != recipe.ModeReview:
		return fmt.Errorf("recipe %s is not mode: review, but the task names pull requests to review", rrec.Name)
	case !r.review && rcp.Mode == recipe.ModeReview:
		return fmt.Errorf("recipe %s is mode: review, but the task names no pull request to review", rrec.Name)
	// The review-class marker is the diagnosis's, and a diagnosis is the one
	// run the review-only variant carries without being a review (docs/
	// troubleshoot-cloud D2411): task.Spec.ReviewClass is what runClass
	// and checkProjectReviewJobAccount read, so a task carrying it is admitted
	// to that container and its model calls take the credentials service's
	// review class (reviewClassRun, gateway.go). The step that makes a run a
	// diagnosis is the diagnose one, and task.Validate cannot see it — it pins
	// the field to mode: artifact and no more — so a mode: artifact spec naming
	// a render recipe would run that recipe's stages in the variant's container,
	// its model calls served by the class's credential rather than its own
	// account's, and so past the allow_repos that bounds the latter. Refused
	// before any stage, keyed on the RESOLVED recipe and not on what the task
	// claims, because a repository recipe read by name at this run's base is the
	// recipe that would run.
	case spec.ReviewClass && !recipe.UsesDiagnose(rcp):
		return fmt.Errorf("recipe %s holds no diagnose step, and this task claims the review class (review_class): that marker admits a run to the review-only job variant, whose container mounts no App key and no Claude token and whose model calls the credentials service serves as the review class's, and the only run of it that is not a review is the diagnosis the diagnose step runs. The run stops before any stage", rrec.Name)
	}
	// A follow-up continues a pull request: it inherits that PR's branch
	// and base, pushes to the branch and reports on the PR. A mode:
	// artifact recipe renders a deliverable into the run's bucket and opens
	// no pull request at all (design artifact-runs.md §3), so there is no
	// pull request for one to continue — and a follow-up does not ask for
	// its recipe anyway: it INHERITS it (the previous task's embedded text,
	// a repository recipe carried by name, or the one the runner chose for
	// the previous run), so an artifact recipe can arrive here without
	// anyone choosing it for this task. Refused before any stage, and keyed
	// on the RESOLVED recipe rather than any mode the task carries, because
	// a follow-up spec carries none and an empty one takes the recipe's
	// (below). This is the backstop the launcher's own refusal cannot be:
	// a repository recipe by name is read here, at this run's base, and not
	// there (refuseFollowUpArtifactMode, internal/cli/recipes_resolve.go).
	if r.follow != nil && rcp.Mode == recipe.ModeArtifact {
		return fmt.Errorf("recipe %s is mode: artifact, which renders a deliverable into the run's bucket and opens no pull request; this task continues pull request #%d, so it cannot run that recipe", rrec.Name, spec.PR)
	}
	// The spec's mode and the resolved recipe's mode must agree, and an
	// EMPTY spec.Mode takes the resolved recipe's mode rather than
	// defaulting to implement: the launcher leaves the recipe to the runner
	// whenever it cannot resolve one (runnerChooses, internal/cli/run.go),
	// so a spec that carries no mode is a real launch and not a mistake.
	// Both directions are refused, because both are silent pull requests
	// otherwise: an artifact spec against a non-artifact recipe would run
	// the mode the recipe names instead, and a non-artifact spec against an
	// artifact recipe would run an implement loop and push a branch for a
	// recipe that asked for a file (design §8.2, Review Focus 10).
	mode := spec.Mode
	if mode == "" {
		mode = rcp.Mode
	}
	if mode != rcp.Mode {
		return fmt.Errorf("recipe %s is mode: %s, but the task says mode: %s", rrec.Name, rcp.Mode, spec.Mode)
	}
	r.artifact, r.out = rcp.Mode == recipe.ModeArtifact, rcp.Outputs
	// The same assignment for the evaluate mode, and the one that matters: a
	// spec carrying no mode leaves r.evaluate false through the checkout arm,
	// and the dispatch below is decided right after this. Without it, a
	// hand-written task.json naming a mode: evaluate recipe would run the
	// agent loop over a recipe whose one step is not an agent step.
	r.evaluate = r.evaluate || rcp.Mode == recipe.ModeEvaluate
	if r.evaluate && spec.ReviewPRs != nil && (len(spec.ReviewPRs) != 1 || !recipe.UsesMergeJudge(rcp)) {
		return fmt.Errorf("recipe %s is mode: evaluate, and only a merge judge names a pull request, exactly one", rrec.Name)
	}
	// The artifact boundary on the Batch backend (plan
	// 2026-10-19-compute-backend.md Task 10 step 5, Global Constraint 13, design
	// artifact-runs.md §8.5 and D11): an artifact-producing run is never run on
	// cloud-batch, because a Batch run's account is not per-repository and the
	// same run's inputs, artifacts and record would then be readable and
	// overwritable by every run on that account.
	//
	// This is the arm the launcher's own gate cannot be, and the plan says which
	// is which: the launch gate reads the REF's copy of the recipe (a repository
	// recipe by name, resolved in the working tree), and the ref can be stale --
	// a task launched against a base whose recipe was mode: implement an hour ago
	// launches, and the runner is the process that actually reads the recipe it
	// will run. So the runner refuses on the RESOLVED recipe, before any stage
	// and before any model call, and the gate's ref read stays as defence in
	// depth beside it rather than as the substitute for it.
	//
	// Keyed on FUGARO_BACKEND, which every job of either backend carries
	// (backend.BackendEnv, written by internal/infra into every job): the
	// platform a run's job is on is a fact of its own environment, and nothing
	// else here knows it -- the launch gate runs in the launcher, on the other
	// side of the job.
	if r.artifact && r.jobEnv(backend.BackendEnv) == backend.CloudBatch {
		return fmt.Errorf("recipe %s is mode: artifact, which renders a deliverable into the run's bucket, and this run's job is on the cloud-batch backend: an artifact-producing run is never launched on it, because a Batch run's account is not per-repository -- the same run's inputs, artifacts and record would be readable and overwritable by every run on that account (docs/artifact-runs/spec.md §8.5 and D11, plan 2026-10-19-compute-backend.md Global Constraint 13). Launch an artifact recipe on backend: cloud-run", rrec.Name)
	}
	// A task that attached files under a resolved recipe of another mode
	// fails the run before its first step (design §8.2): the launcher
	// refuses this for every launch that resolves a recipe, and this is the
	// arm that catches the ones it could not resolve — a recipe the runner
	// chose, or a hand-written task.json — where the inputs would otherwise
	// be downloaded into a run that commits a diff and opens a pull request,
	// and nothing in its steps reads inputs/. Keyed on the RESOLVED mode, not
	// on spec.Mode, because a spec is allowed to carry none.
	if len(spec.Inputs) > 0 && !r.artifact {
		return fmt.Errorf("the task attached %d file(s), but recipe %s is mode: %s: an attached file is only read by a mode: artifact run", len(spec.Inputs), rrec.Name, rcp.Mode)
	}
	if r.artifact {
		r.artifactPlan, r.useWhen = artifactHasPlan(rcp), r.redact(rcp.UseWhen)
		if err := r.downloadInputs(ctx, wf.Inputs); err != nil {
			return err
		}
	}
	if lo, hi, ok := recipe.ReviewPRRange(rrec.Name); ok {
		if n := len(spec.ReviewPRs); n < lo || n > hi {
			if lo == hi {
				return fmt.Errorf("recipe %s needs exactly %d pull request(s) to review, got %d", rrec.Name, lo, n)
			}
			return fmt.Errorf("recipe %s needs %d to %d pull requests to review, got %d", rrec.Name, lo, hi, n)
		}
	}
	r.rec.Recipe = &rrec
	derived := rrec.Name == recipe.DefaultName && rrec.Source == string(recipe.SourceCatalog)
	r.rcp, r.derived = rcp, derived
	r.gateSteps = checkGateSteps(rcp)
	// The message channel opens here and not earlier: every flag coderStages
	// reads is set by now, and a block written before the recipe is resolved
	// could promise a coder stage a review-only run has not got. It is before
	// any stage, which is what a sender reads to tell this runner from one
	// that predates the feature (F9).
	r.openMessages()
	if err := checkGateCommands(rcp, wf, spec.Ref); err != nil {
		return fmt.Errorf("recipe %s: %w", rrec.Name, err)
	}
	if rcp.ReviewerIsCoder && cfg.Agent.Models.Reviewer != "" {
		r.d.Log.Info("agent.models.reviewer ignored: recipe maps reviewer to coder", "recipe", rrec.Name, "reviewer", cfg.Agent.Models.Reviewer)
	}
	if rcp.CoderIsReviewer && cfg.Agent.Models.Coder != "" {
		r.d.Log.Info("agent.models.coder ignored: recipe maps coder to reviewer", "recipe", rrec.Name, "coder", cfg.Agent.Models.Coder)
	}
	ApplyRoles(&cfg.Agent, rcp)
	// Kept apart from the role slots too, so a craft's limit cannot lift it.
	r.recipeCap = recipeOutputCap(rcp)
	// The recipe's own output bound, beside the role mapping and for the same
	// reason: resolvePolicy reads the run's per-call limits off this
	// configuration into the file layer it merges, so a bound written after it
	// would move the pin without the record or the policy ever seeing it.
	if applyRecipeOutputLimit(&cfg.Agent, rcp) {
		if r.diagnose {
			r.d.Log.Info("agent.max_output_tokens.coder capped: the diagnose stage reserves at the recipe's bound",
				"coder", cfg.Agent.MaxOutputTokens.Coder)
		} else {
			r.d.Log.Info("agent.max_output_tokens.reviewer capped: the run-digest review reserves at the recipe's bound",
				"reviewer", cfg.Agent.MaxOutputTokens.Reviewer)
		}
	}
	r.cfg, r.wf, r.rec.Workflow, r.rec.BaseBranch = cfg, wf, name, cfg.Git.BaseBranch
	// The launch's variables may not shadow a secret's, and this is the first
	// moment the workflow's secrets are known (R6, F28).
	if err := r.checkShardEnvSecrets(wf); err != nil {
		return endClass{failure.ConfigInvalid, err}
	}
	// The arm's coder model, after the recipe's own role mapping and before
	// anything reads a model: the routing switch and the pins resolvePolicy
	// applies, the stage loop, the budget session and checkBudget's
	// allow-list, price table and provider policy all judge the challenger
	// as the coder this run runs (shadow.go, applyChallenger).
	if err := r.applyChallenger(&r.cfg.Agent); err != nil {
		return err
	}
	r.rec.FinalizeReserveS = wf.Timeouts.FinalizeReserve.Seconds()
	r.rec.MemoryLimitBytes = r.memoryLimit(ctx)
	dl := r.lockDeadline()
	r.rec.Deadline = &dl
	if r.follow == nil && !r.review {
		// A read, so it comes before the lock; a follow-up or a review run
		// fetched its base, and read its configuration from it, above
		// (readBaseConfig); neither ever checkpoints.
		if err := repo.FetchBase(ctx, cfg.Git.BaseBranch); err != nil {
			return fmt.Errorf("fetching base %s: %w", cfg.Git.BaseBranch, err)
		}
		if fetchedBaseSeam != nil {
			fetchedBaseSeam()
		}
		// The commit just fetched, read locally right after the fetch and
		// before the agent ever runs: checkpoints use this SHA rather than
		// the local origin/<base> ref, which the agent could repoint once
		// it controls the checkout. A second ls-remote would name a newer
		// commit, one the checkout lacks, if the base moved meanwhile, and
		// every checkpoint's scan would fail. A failure only turns
		// checkpoints off for this run; it does not fail bootstrap.
		if cfg.Git.PR.CheckpointsOn() {
			sha, err := repo.CommitOf(ctx, "refs/remotes/origin/"+cfg.Git.BaseBranch)
			switch {
			case err != nil:
				r.d.Log.Warn("resolving the base commit failed; checkpoint pushes are off for this run", "err", r.redact(err.Error()))
			case startErr != nil:
				r.d.Log.Warn("resolving the run branch's start commit failed; checkpoint pushes are off for this run", "err", r.redact(startErr.Error()))
			default:
				r.baseSHA = sha
			}
		}
	}
	// A follow-up's and a review run's configuration already is the base's.
	if r.follow == nil && !r.review && !r.evaluate {
		wf.TestSelection = r.baseTestSelection(ctx, name, cfg.Git.BaseBranch, wf.TestSelection)
		r.wf.TestSelection = wf.TestSelection
	}
	// The mode this run resolved, read from the base branch and recorded at
	// D22's first moment (rigor.go). Here, and not earlier: a first run has
	// just fetched its base above, and a follow-up's or a review run's
	// configuration already *is* the base's. A first run's own read asks
	// origin for the default branch, which is the file the project check and
	// the policy are read from — the checkout cannot choose it. It fails the
	// run for one answer only, release B's refusal of a default branch that
	// still writes a lifted key (XB2); every other read it cannot make leaves
	// the mode where the project layer put it, since the mode acts on nothing
	// yet.
	if err := r.bootstrapRigor(ctx); err != nil {
		return err
	}
	if err := r.checkProject(ctx, cfg); err != nil {
		return err
	}
	if err := r.resolvePolicy(ctx, cfg); err != nil {
		return err
	}
	// The reviewer arm's own model, after the policy has resolved every level
	// (resolveLevels, inside resolvePolicy) and before checkBudget judges the
	// pins: the challenger is the slot level's reviewer, so it is written into
	// that level's block and judged as agent.levels.lN.model, the path the
	// run's allow-list, price table and provider policy read for a level's own
	// model (checkLevels, levelModelPath) — and the path the stage itself
	// reads it from (stageModel). Written after the resolution rather than
	// before it: the resolution is what says which levels run at all, and a
	// level the run does not run has no stage for a replay to be.
	if r.replay != "" {
		if err := r.applyReplayLevel(); err != nil {
			return err
		}
	}
	// The tier the task carries and the expectation the policy just resolved
	// for it (tier.go). Here, and not earlier: the expectation is the run's
	// own governance's, which resolvePolicy settles, and the tier acts on
	// nothing yet.
	r.recordTier()
	// The scope the task expected the run to touch (tier.go, T8.3): the
	// expectation envelope's other half, recorded beside the tier so the digest
	// can flag a run that changed a path outside it.
	r.recordExpectedScope()
	// The plan is derived here, *after* the policy: the routing switch is
	// applied inside resolvePolicy, and the levels it resolved with it are what
	// decide which steps the plan carries (L2.1's O7). A plan derived before
	// the switch would answer from the pins it replaced, and a plan derived
	// before the levels would be the recipe's steps rather than the run's.
	// Nothing between here and the loop reads the plan, so deriving it here
	// changes nothing else.
	if !r.artifact && !r.evaluate {
		// An artifact run has no implement/fix/review loop: planOf builds
		// the ordinary loop's plan and checkPlan demands a trailing review
		// step, neither of which an artifact recipe's [plan], render shape
		// has. Its own stage list is read directly (artifactHasPlan), and
		// the render is the runner's (artifact.go). An evaluate run is out
		// for the same reason: its plan is its one registered step, which
		// orderEvaluate has already pinned and the loop that reads a plan
		// never runs.
		//
		// The rounds come from the run's own configuration, which for a shadow
		// run is the arm's: resolveLevels put the champion's coder back only
		// for the length of its own call, because the level 1 *model* is read
		// off the coder while the rounds are not.
		if err := r.buildPlan(); err != nil {
			return fmt.Errorf("recipe %s: %w", rrec.Name, err)
		}
	}
	// The run's Firebase identity, the shared caps and the kill switches:
	// a halt here is outcome none (nothing is locked, pushed or opened).
	if err := r.startBudgetBackend(ctx); err != nil {
		return err
	}
	// The slip, taken at the run's own start: the session above is the
	// identity the claim is bound to, and the gateway this run is about to
	// build presents the claim on every model call (DS1.5, D1933). A run
	// whose installation has no slip route proceeds without one.
	r.claimSlip(ctx)
	if err := r.checkBudget(ctx); err != nil {
		// These checks judged the challenger as this run's coder
		// (applyChallenger), so the policy refusing *that* pin is the arm's
		// own refusal and is recorded as one (D556) rather than as
		// infrastructure that failed. Only the coder pin is the arm's: the
		// pins both arms share fail a challenger exactly as they fail a run
		// carrying no arm, and what refuses them is the run's configuration —
		// the same cause, and so the same class, the arm's own refusal is
		// recorded under (refuseArm, shadow.go). What these checks raise with
		// no refusal in it — a Vertex budget, a settings directory — keeps the
		// fallback's infra_error. A halt is not a refusal either: a cap the run
		// has reached stops a shadow exactly as it stops any other run.
		var refused *modelRefusal
		if r.shadow && errors.As(err, &refused) && refused.coderPin {
			return r.refuseArm(err.Error())
		}
		if errors.As(err, &refused) {
			// A model this run may not run, or a pin no price covers: the
			// configuration the run resolved was refused before any stage
			// could start, which is config_invalid's own case — the pins are
			// the resolved file's, and the remedy is to change them. Every
			// other error these checks raise is machinery under the run and
			// keeps the fallback's infra_error.
			return endClass{failure.ConfigInvalid, err}
		}
		return err
	}
	if err := r.haltedErr(); err != nil {
		return err
	}
	// The lock comes before anything changes remote state: the clone and
	// checkout above are local, and the provider has only been asked for
	// credentials.
	if err := r.acquireLock(ctx); err != nil {
		return err
	}
	switch {
	case r.provider == nil:
		if err := r.openProvider(ctx, cfg.Git.Provider, "git.provider"); err != nil {
			return err
		}
	case r.providerKind != cfg.Git.Provider:
		return fmt.Errorf("fugaro.yaml sets git.provider to %s, but %s says %s", cfg.Git.Provider, r.providerFrom, r.providerKind)
	}
	if r.follow != nil {
		// Before provision, never after (review H1): checkPullRequest is
		// what refuses a pull request this run must not touch (its state,
		// its source repository, followup.allow_public), and provision runs
		// the *branch's own* mise config — code an earlier agent wrote,
		// which a mise config is free to make arbitrary. Nothing from that
		// branch may run before the checks that decide the branch may be
		// used at all.
		if err := r.checkPullRequest(ctx); err != nil {
			return err
		}
		// The branch the pull request targets NOW — read above, by
		// checkPullRequest, from the provider — is the base every diff this
		// follow-up takes is measured against (diffbase.go, diffBase). For
		// a pull request retargeted since the run before it (main ->
		// integration-0.9.6) that is not the ref this follow-up read its
		// configuration from. It is fetched below, with every other base the
		// run diffs against, once the review heads are resolved.
	}
	// Before anything the repository's own content can reach: a run whose
	// kernel will not give it a fence ends here, named, rather than running
	// every process that executes repository-controlled code unfenced
	// (fence.go, probeFence).
	if err := r.probeFence(ctx); err != nil {
		return err
	}
	// Before provisioning, whose downloads go through it on a local run.
	if err := r.startProvisionProxy(ctx); err != nil {
		return fmt.Errorf("starting the provisioning proxy: %w", err)
	}
	// A job that runs without a derived image installs the repository's
	// mise tools itself (provision.go, design generic-tool.md §2, G4): the
	// image installed none for it. It runs here, once the provider is
	// opened, so mise's own GitHub calls can use the run's git token where
	// provisionGitToken allows one, and before any stage records its own
	// time.
	if err := r.provision(ctx); err != nil {
		return err
	}
	if r.review {
		if err := r.checkReviewPRs(ctx); err != nil {
			return err
		}
	}
	// Every branch this run's diffs are measured against, brought in with
	// the run's own credentials (diffbase.go, fetchDiffBases): a first run's
	// --ref, which a clone job's --single-branch clone does not carry as a
	// remote-tracking ref at all, a follow-up's retargeted pull request base,
	// and each reviewed pull request's own base. Here, where all three are
	// resolved — the last of them by checkReviewPRs just above — and before
	// the prefetch reads them.
	r.fetchDiffBases(ctx)
	if r.follow != nil {
		// The commit the pull request's base is at, read locally off the
		// fetch above and before any stage runs: the security escalation
		// measures the pull request's whole diff against it (security.go's
		// securityBase), and that read must start from a SHA, never from the
		// ref it came from, which the agent's own git could repoint at its
		// tip once a stage runs (refused.go's workBase; the same read a
		// first run's checkpoints make of their base, above). A failure
		// leaves the field empty, and the escalation then classifies the
		// follow-up's own commits alone — which the warning says, because
		// the commits the pull request's earlier runs added are lost with
		// it.
		if sha, err := repo.CommitOf(ctx, "refs/remotes/origin/"+r.diffBase()); err != nil {
			r.d.Log.Warn("resolving the pull request's base commit failed; the security escalation classifies the follow-up's own commits only",
				"base", r.diffBase(), "err", r.redact(err.Error()))
		} else {
			r.follow.baseSHA = sha
		}
	}
	// A follow-up's and a review run's agent has no git credentials of its
	// own, and a blobless clone fetches file contents lazily through
	// origin: the runner brings in what the agent's own git will read while
	// it still has the credentials to do it (prefetch.go, review N1/M2).
	// Here, after the base and the review heads are resolved, and before
	// any stage runs.
	r.prefetchObjects(ctx)
	r.restoreCaches(ctx)
	if r.follow == nil && !r.review {
		// A follow-up or a review run fetched its base, and read these
		// from it, above (readBaseConfig).
		if r.instructions, err = r.readRepoFile(cfg.Agent.Instructions); err != nil {
			return fmt.Errorf("agent.instructions: %w", err)
		}
		if cfg.Agent.Review != "" && !strings.HasPrefix(cfg.Agent.Review, "/") {
			if r.reviewFile, err = r.readRepoFile(cfg.Agent.Review); err != nil {
				return fmt.Errorf("agent.review: %w", err)
			}
		}
	}

	if err := clearStateDir(r.d.StateDir); err != nil {
		return fmt.Errorf("clearing state dir %s: %w", r.d.StateDir, err)
	}
	r.stateCleared = true
	// The commit the shard selection measures from, resolved here and never
	// later: the agent controls the checkout from the first stage on, and a ref
	// it can move is not a base (R3, F25). The same settings are kept in memory,
	// so the run's own final verify reads them rather than the file (R8).
	baseBranch, baseHead := r.verifyBaseRefs(cfg)
	settings := verify.Settings{
		RepoDir: r.d.WorkDir, Build: wf.Commands.Build, Test: wf.Commands.Test, Lint: wf.Commands.Lint,
		RerunFailed: wf.Commands.RerunFailed, Reports: wf.Commands.Reports,
		// Whether the workflow declared these reports or they are
		// config.DefaultReports filled in: a test run that then finds no report
		// of a workflow that declared none has no globs to name
		// (verify.Settings.ReportsDeclared).
		ReportsDeclared: r.cfgRes != nil &&
			r.cfgRes.SourceOf("workflows."+r.rec.Workflow+".commands.reports") != config.SourceDefault,
		TimeoutS: int(wf.Timeouts.Verify.Seconds()),
		// The launch's verify scope, which every test verify of this run hands
		// its command (docs/test-level-selection/verify-scope.md). Empty for a
		// launch that named none.
		VerifyRun: r.spec.VerifyRun, VerifyPackages: r.spec.VerifyPackages,
		// The workflow's shards, the frozen base and the launch's variables:
		// what a sharded verify selects with, and what the final verify hands
		// its command as FUGARO_VERIFY_BASE.
		Shards: verifyShards(wf.Commands.Shards), BuildShards: verifyShards(wf.Commands.BuildShards), BaseSHA: r.verifyBase(ctx, repo, baseBranch, baseHead),
		ShardEnv:    r.spec.ShardEnv,
		TestHistory: wf.TestSelection != nil,
	}
	// From the task read at bootstrap, never from a file the agent can write.
	if k := r.spec.KnownFailures; k != nil {
		settings.Known = k.Tests
	}
	if err := verify.WriteSettings(r.d.StateDir, settings); err != nil {
		return fmt.Errorf("writing verify settings: %w", err)
	}
	r.verifySettings = &settings
	// A declared secret this job does not mount is fetched from the
	// installation's credentials service here, before any of it is read
	// (workflowsecrets.go, B3.4): the flip's runs hold no value of their own,
	// and the values this leaves in r.d.Env are the ones a mount would have
	// left. A fetch that cannot be served stops the run here, before the
	// agent's environment is built and long before any stage.
	if err := r.fetchWorkflowSecrets(ctx, wf); err != nil {
		return err
	}
	// Every name the workflow declares a secret for, whether this job mounts the
	// value or the fetch above read it from the installation's credentials
	// service. The image arm drops an undeclared name by this set as well as by
	// the job's own FUGARO_SECRET_ENVS (agentenv.go's imageEnv): after the flip a
	// job names none of these, and a review run declares none of them, so this is
	// what keeps a fetched value out of a review run's agent (G12).
	wfSecretEnvs := make([]string, len(wf.Secrets))
	for i, s := range wf.Secrets {
		wfSecretEnvs[i] = s.Env
	}
	// A review run's agent gets none of the workflow's secrets (design
	// generic-tool §3.6, G12): it runs a reviewed pull request's own,
	// untrusted checkout and prompt (a hook, an auto-loaded CLAUDE.md), so
	// a workflow secret in its environment would be reachable by that
	// code. The model credential it still needs (the gateway's own, below)
	// is the one exception, and stays reachable by a trusted author's own
	// prompt injection: that is the residual risk the design accepts.
	declared := r.declaredSecrets(wf)
	var secretEnvs, fileSecretEnvs []string
	if !r.review {
		secretEnvs = make([]string, len(declared))
		for i, s := range declared {
			secretEnvs[i] = s.Env
		}
		// The entries exposed as a file are the ones whose variable holds the
		// path their value was written to rather than the value itself
		// (secretfile.go, D3327): the agent's own environment carries the path
		// and the redactor already holds the value, so agent.BuildEnv must not
		// take the path for a second secret to register.
		for _, s := range declared {
			if s.File {
				fileSecretEnvs = append(fileSecretEnvs, s.Env)
			}
		}
	} else {
		// Keeping secretEnvs empty stops agent.BuildEnv from putting these
		// in the agent's own environment, but the runner process still
		// holds their values in r.d.Env, readable by the agent through
		// /proc of a sibling process in the same container (SECURITY.md).
		// A review run's agent, unlike every other run's, reads an
		// untrusted checkout and prompt, so it must never be able to
		// exfiltrate one of these into the posted comment, the report or a
		// transcript unredacted: register the values for redaction
		// (r.secretList(), which every one of those goes through) even
		// though they never reach its environment. Because secretEnvs is
		// empty here, agent.BuildEnv never runs its own "secret %s is not
		// set" check for these (that check walks spec.Secrets, which
		// review mode leaves empty on purpose) — so this is the only place
		// a declared-but-unmounted workflow secret would ever be caught in
		// review mode; failing here, the same as BuildEnv would for every
		// other run, is this registration's whole point: a secret that
		// silently isn't here to redact is exactly the "last line of
		// defense" the comment above describes failing open. The one list
		// this does not catch is declaredSecrets' own: a repository-level
		// secret the job does not mount (D2313) has no value here to
		// redact, because it has no value anywhere.
		for _, s := range declared {
			v := envLookup(r.d.Env, s.Env)
			if v == "" {
				return fmt.Errorf("secret %s is not set in the runner environment", s.Env)
			}
			r.addNamedSecret(s.Env, v)
		}
	}
	// Claude Code's Bash tool defaults to a 2-minute timeout (10 minutes at
	// most), which would kill a long `fugaro verify` long before
	// timeouts.verify does.
	bashMS := strconv.FormatInt((wf.Timeouts.Verify.Duration + bashTimeoutSlack + restoreBound(wf.Timeouts.Total.Duration)).Milliseconds(), 10)
	set := map[string]string{
		"FUGARO_STATE_DIR":        r.d.StateDir,
		"BASH_DEFAULT_TIMEOUT_MS": bashMS,
		"BASH_MAX_TIMEOUT_MS":     bashMS,
		// The run's fixed variables, a contract for a repository's own
		// commands: names and values never change. Set wins over an image's
		// ENV, and the names are reserved, so a launch --env cannot reach them.
		"FUGARO":             "true",
		"FUGARO_RUN_ID":      r.rec.RunID,
		"FUGARO_REPO":        r.rec.Repo,
		"FUGARO_WORKFLOW":    r.rec.Workflow,
		"FUGARO_BASE_BRANCH": r.rec.BaseBranch,
	}
	if !r.review && !r.evaluate {
		// A review or evaluate run's rec.Branch is only its lock key: it pushes no branch.
		set["FUGARO_BRANCH"] = r.rec.Branch
	}
	if r.cfg.Agent.CI {
		// In Set, so it wins over an image's own CI; never set without the opt-in.
		set["CI"] = "true"
	}
	if len(r.spec.Inputs) > 0 {
		// The directory the task's attachments were downloaded into, for
		// the run that has them (design §4 step 5). It is absolute, so a
		// step that changes directory still finds it, and it is set only
		// when the task attached something: a variable naming a directory
		// that does not exist is worse than no variable at all.
		set["FUGARO_INPUTS_DIR"] = filepath.Join(r.d.WorkDir, inputsDir)
	}
	// An upstream's published versions. In Set, so every stage and command
	// gets them; setup does not (provisionEnv). task.Parse bounds the values.
	for _, in := range r.spec.PublicationInputs {
		set[runstore.PublicationEnvName(in.Name)] = in.Version
	}
	for k, v := range gitops.IdentityFor(r.identity) {
		set[k] = v
	}
	if r.follow == nil && !r.review && !r.artifact && !r.evaluate && !r.shadow {
		// A follow-up's agent gets no git credentials and no GH_TOKEN
		// (design §6.1): the runner fetched the branch and pushes it, and
		// the comments arrive in the prompt. A review run's agent gets
		// none either (design generic-tool §3.6, G12): it only ever reads
		// the checkout, and the runner never pushes or opens anything on
		// its behalf. An artifact run's gets none for the same reason
		// (design artifact-runs.md §3): no branch is pushed, and the
		// deliverable is uploaded by the runner. A challenger arm's gets
		// none because the arm pushes nothing at all (A2.1): the token in
		// this environment would be one an agent could push with, which is
		// exactly what no challenger may hold. A mode: evaluate run's gets
		// none for the same reason again, and the merge judge is why it
		// matters (E6, G1): its whole input is a diff anybody who opened
		// the pull request wrote, the run checks out no branch and pushes
		// none, and a judge that could push would be a veto with a
		// credential behind it — the one thing rung 3 may never be.
		agentAuthVars, err := r.authVars()
		if err != nil {
			return fmt.Errorf("building git credentials: %w", err)
		}
		maps.Copy(set, agentAuthVars)
	}
	// The stages this run may serve from a stage-scoped Claude OAuth account
	// (resolveMixedStages, agentenv.go), read from the published policy before
	// anything runs and before the gateway starts: they decide both halves of
	// a stage's credential, and a node the run cannot read stops it here
	// rather than at the first review.
	if r.mixedStages, err = r.resolveMixedStages(ctx); err != nil {
		return err
	}
	if r.gatewayOn() {
		// After the lock and the provider, so a run that never gets as far
		// starts nothing; before the agent's environment, which needs the
		// gateway's URL and token.
		if err := r.startGateway(ctx); err != nil {
			return err
		}
	}
	// After the gateway, whose loopback URL is what the sidecar forwards to,
	// and before the agent's environment, which is pointed at the sidecar.
	if err := r.startCompression(ctx); err != nil {
		return err
	}
	// The commits this run makes are stamped from here on (A3): the hooks the
	// agent's stages and the runner's own commits run under, and the author
	// the repository's git.author opt-in names. A review run, an artifact
	// run and an evaluate run write no trailer: none pushes a branch of its
	// own and none makes a commit, so no commit of theirs is one of this
	// run's (A3).
	if !r.review && !r.artifact && !r.evaluate {
		if err := r.writeStampHooks(ctx); err != nil {
			return err
		}
	}
	env, secrets, err := agent.BuildEnv(r.d.Env, agent.EnvSpec{
		Auth: r.servedAuth(), Secrets: secretEnvs, Set: set, PathPrepend: r.d.PathPrepend, FileSecrets: fileSecretEnvs,
		// The operator's own catalog image's variables, for a job whose image
		// the catalog chose (agentenv.go's imageEnv): nil for every other job,
		// whatever its environment holds.
		ImageEnv: r.imageEnv(secretEnvs, wfSecretEnvs),
		PlainEnv: wf.Env,
		Gateway:  r.gateway(), Compression: r.compression,
		// A job's agent is built as the cascade's whatever the file's auth says,
		// so it holds no model credential of its own (agentenv's chainServed,
		// X1): only a local invocation and a vertex job — whose own arm holds no
		// credential either — keep their document's own auth.
		ChainServed: r.chainServed(),
		// Docker stays false here, so the agent's environment has no
		// DOCKER_HOST: nothing yet tells this runner that its workflow asked
		// for `docker: true` (the workflow field and the runner's copy of it
		// are compute-backend Task 8's config plumbing). It fails closed: a
		// run with no socket mounted is a run with no daemon to point at,
		// and an operator's own exported DOCKER_HOST must not follow an
		// agent into one (design compute-backend.md §4.4 check 6).
		Docker: false,
	})
	if err != nil {
		return fmt.Errorf("building agent environment: %w", err)
	}
	r.env = env
	for _, s := range secrets {
		r.addSecret(s)
	}
	r.budget = Budget{Start: r.rec.StartedAt, Total: wf.Timeouts.Total.Duration,
		Reserve: wf.Timeouts.FinalizeReserve.Duration, Stage: wf.Timeouts.Stage.Duration,
		// The stop rule's fraction as the run really reads it (R20, RT2): the
		// repository's share where it tightens the baseline, and 0 — which
		// stopAt reads as config.DefaultReviewStopFraction — where the project
		// layer says nothing about the key and the share is smaller.
		StopFraction: config.TightenStopFraction(r.cfg, r.cfg.Agent.ReviewStopFraction), Now: r.d.Now}
	if r.follow != nil {
		if r.spec.Resumes != "" {
			// A resumed run's task is a follow-up's too (task.Spec.Resumes):
			// it works on the paused run's pull request and continues its
			// chain. What it starts from is the pause and not the pull
			// request's comments: it reads none. What it does inherit is what
			// the paused run worked from — its rulings and the questions they
			// answer — read off that run's record with the pause
			// (prepareResume, inheritRulings): suspending a run does not end
			// the answers the owner has given it.
			if err := r.prepareResume(ctx); err != nil {
				return err
			}
		} else {
			if err := r.prepareFollowUp(ctx); err != nil {
				return err
			}
			// The ruling this run works from, with the decisions it answers
			// (OD1): its launch's own, or the pair the run before it worked
			// from, which it inherits. Written here and not with the task's
			// other text above because only now has the previous record been
			// read.
			r.recordRuling()
		}
	}
	// The backing services this job's image provides, started now that the
	// checkout and the agent's environment exist and before any stage runs
	// (D1904, startServices): the entry's own list is the only source, and a
	// run whose entry declares none starts nothing.
	if err := r.startServices(ctx); err != nil {
		return err
	}
	// A kill switch or the grace may have halted the run while bootstrap
	// was busy: nothing is pushed yet, so it ends as a bootstrap halt.
	if err := r.haltedErr(); err != nil {
		return err
	}
	// The read-only context repositories this task was launched with, cloned
	// outside the work tree (C5c, D613; context_repos.go). Last, because the
	// clone spends a mint at the credentials service and a read of somebody
	// else's repositories, and every refusal that can end this run — an
	// admission, a halt, a checkout that is not this run's repository — has
	// been made by now: a run that was going to be refused gets away without
	// either. Before the record is saved below, because a run whose context is
	// not in place has not bootstrapped, and the record is what the next
	// execution and the follow-up read.
	if err := cloneContextsAtBootstrap(r, ctx); err != nil {
		return err
	}
	// The pinned skill set, after every refusal for the same reason as the
	// context clone: a refused run never pays for the download.
	if err := r.layOutSkills(ctx); err != nil {
		return err
	}
	r.prepareTests(ctx)
	r.warmCaches(ctx)
	// The last step before the first agent stage: the tool install, the warm
	// step and the cache restore can each have written the config.
	if err := r.repo.CheckConfig(ctx); err != nil {
		return err
	}
	r.save(ctx)
	return nil
}

// haltedErr is the HaltError of a halt recorded so far, or nil.
func (r *run) haltedErr() error {
	if h := r.haltValue(); h != nil {
		return &HaltError{*h}
	}
	return nil
}

// ConfigResolution is ResolveConfig's result: the pure core of
// (*run).resolveConfig, with everything the wrapper needs to set its own
// run record and log line, so both can share one resolution instead of
// two that could drift apart.
type ConfigResolution struct {
	Cfg      *config.Config
	Res      *config.Resolution
	Problems []config.Problem
	// Applied is whether Layer (below) was passed to config.Resolve: a
	// file whose project: and gcp_project: are not the layer's gets
	// Problems/Cfg as config.Resolve(data, nil) would.
	Applied bool
	// Layer is pl's own parsed layer, set whenever it parses (even when
	// it did not apply), nil only when pl itself was nil. LayerErr is
	// set instead when pl's own text fails to parse; Layer is nil then.
	Layer    *config.ProjectRepos
	LayerErr error
}

// ResolveConfig resolves fugaro.yaml (data) over pl, the task's embedded
// project layer (nil for none), anchored to the job's own project
// (project, r.d.Project — docs/layered-config/spec.md §8). The layer
// applies only to a file whose project: and gcp_project: are the layer's;
// a launch from outside a checkout may carry one for a file that is not,
// and Applied says so. Exported so a consumer that must prove it resolves
// the same bytes the runner does (internal/cli/consumers_test.go,
// TestEveryConsumerResolvesTheSameBytes) calls the runner's own
// resolution, not a copy of its logic that could silently diverge from
// it; every other caller stays (*run).resolveConfig.
//
// base is the task's base_branch, the project's default base branch a launch
// resolved (internal/config's EffectiveBaseBranch): a file that writes no
// git.base_branch of its own takes it, and the resolution says so
// (Sources["git.base_branch"] = SourceProject, ConfigSHA256 recomputed over
// the config that came out). A file that writes the key keeps it — the
// repository's own reviewed text is the branch the run is cut from and the
// one its pull request targets — and so does a task carrying none, which is
// every task that resolved no such default.
func ResolveConfig(data []byte, pl *task.ProjectLayer, project, base string) ConfigResolution {
	return resolveConfigData(data, pl, project, base, false)
}

// ResolveConfigAtDefaultBranch is ResolveConfig for the repository's default
// branch, where release B refuses what release A only dropped and named (XB2,
// R2, D3298): a file that writes a lifted key, or that is left with an empty
// rigor: block, resolves to the problems C1's sentences state
// (config.ResolveDefaultBranch, config.RefusesLiftedKeys) rather than to a
// config a run goes on with. It is the same resolution in everything else, so a
// default branch that writes neither answers byte for byte what ResolveConfig
// answers.
//
// Only the file that *is* the default branch's is resolved this way. The runner
// reads three other refs — a follow-up's and a review's base (readBaseConfig), a
// first run's own ref, and a --ref branch — and each of those keeps the naming
// mode: a branch under review may write a key the project owns, and the run
// that resolves it drops the key and names it.
func ResolveConfigAtDefaultBranch(data []byte, pl *task.ProjectLayer, project, base string) ConfigResolution {
	return resolveConfigData(data, pl, project, base, true)
}

// resolveConfigData is ResolveConfig and ResolveConfigAtDefaultBranch:
// refuseLifted is which of config's two readers the file is read with.
func resolveConfigData(data []byte, pl *task.ProjectLayer, project, base string, refuseLifted bool) ConfigResolution {
	var out ConfigResolution
	var layer *config.ProjectRepos
	if pl != nil {
		l, ps := config.ParseProjectRepos([]byte(pl.YAML), config.ReposAnchor{Project: project})
		if len(ps) > 0 {
			out.LayerErr = fmt.Errorf("the task's project layer (sha256 %s) is invalid: %s", pl.SHA256, problemsText(ps))
			return out
		}
		out.Layer = l
		p, _ := config.ProjectOf(data)
		gcp, _ := config.GCPProjectOf(data)
		out.Applied = l.Applies(p, gcp)
		if out.Applied {
			layer = l
		}
	}
	if refuseLifted {
		out.Cfg, out.Res, out.Problems = config.ResolveDefaultBranch(data, layer)
	} else {
		// config.Resolve and not ResolveKeepingRetired (D3762): every ref a run
		// reads drops the retired keys — the auth, the oauth token, a
		// craft's or a grade's access — and names them, and no runner file
		// reads one. The one exception is the exec hold, which reads the
		// document's own bytes instead (resolveConfig, modelAuth). The
		// migration is what still keeps the keys, and it is not a runner
		// (RA8, F25).
		out.Cfg, out.Res, out.Problems = config.Resolve(data, layer)
	}
	if base != "" && out.Cfg != nil && out.Res.SourceOf("git.base_branch") != config.SourceRepo {
		// The file's own value is asked for by its source, never by comparing
		// with the default: Resolve fills main in, so a file that writes
		// nothing and one that chose main resolve alike, and the layers below
		// must not be lost to the second.
		out.Cfg.Git.BaseBranch = base
		out.Res.Sources["git.base_branch"] = config.SourceProject
		out.Res.ConfigSHA256 = out.Cfg.SHA256()
	}
	return out
}

// resolveConfig resolves fugaro.yaml (data) over the task's project layer
// (docs/layered-config/spec.md §8) and records which layer and which
// resolved config the run uses. The layer applies only to a file whose
// project: and gcp_project: are the layer's; a launch from outside a
// checkout may carry one for a file that is not, and the record says the
// layer was not applied. An invalid layer fails bootstrap, as an invalid
// fugaro.yaml does.
//
// It is the naming mode: every ref's file a run reads this way — a follow-up's
// and a review's base (readBaseConfig), the ref a first run works on, a --ref
// branch included — drops a lifted key and names it (R2, noteLifted), and drops
// the retired model-credential keys and names them too (X2, D3762, noteRetired).
// The one file release B refuses rather than drops is the repository's default
// branch's, and it is not read here: the run's own level read resolves it
// (baseRigorConfig, ResolveConfigAtDefaultBranch).
func (r *run) resolveConfig(ctx context.Context, data []byte) (*config.Config, error) {
	// The exec hold (R8, D3764): a local run's own auth is read from the
	// document itself, because the resolution below drops the key on every ref
	// (D3762). It is what feeds the arms a local run's own auth builds
	// (gatewayUpstream), and a cloud run never reads it.
	r.rawAuth = ""
	if r.d.Local {
		r.rawAuth = config.RetiredAuthOf(data)
	}
	pl := r.spec.ProjectLayer
	out := ResolveConfig(data, pl, r.d.Project, r.spec.BaseBranch)
	if pl != nil {
		if out.LayerErr != nil {
			// Recorded before returning: an invalid layer still names the
			// run's layer for ls and diagnose (design §8, task 17), even
			// though it never resolved anything.
			r.rec.ProjectLayer = &runstore.ProjectLayerRecord{SHA256: pl.SHA256, Generation: pl.Generation}
			return nil, endClass{failure.ConfigInvalid, out.LayerErr}
		}
		r.rec.ProjectLayer = &runstore.ProjectLayerRecord{SHA256: pl.SHA256, Generation: pl.Generation, Applied: out.Applied}
		if !out.Applied {
			r.d.Log.Info("project layer not applied: fugaro.yaml does not name its project and gcp_project", "layer_project", out.Layer.Project, "layer_gcp_project", out.Layer.GCPProject)
		}
	}
	if out.Layer != nil {
		// The layer's ab: block, read here because this is where every path
		// that resolves a configuration comes through (bootstrap's own read,
		// and readBaseConfig's for a follow-up or a review run). What a
		// challenger must be a member of (applyChallenger), and the one D522
		// line a build with no A/B feature owes the person who wrote it.
		r.ab = out.Layer.AB
		r.noteIgnoredAB()
	}
	if len(out.Problems) > 0 {
		return nil, endClass{failure.ConfigInvalid, fmt.Errorf("fugaro.yaml is invalid: %s", problemsText(out.Problems))}
	}
	// Every lifted key the file wrote, named: the drop is silent in the config
	// a run carries (config.Resolve), so this line is where a person reads what
	// the repository's file said and the run does not honour (R2, D3237). The
	// launcher prints the same sentence for the launch, and release B refuses
	// the file where the runner reads the default branch's.
	r.noteLifted(out.Res.Lifted)
	// The retired keys of model-credentials-routing's release 2 (X2), on every
	// ref a run reads this way: the drop is silent in the config a run carries
	// (config.Resolve reads them as ignored off the default branch), so this line
	// is where a person reads what the file said and the run does not honour.
	r.noteRetired(out.Res.Retired)
	// The layer's claims are merged here, before anything reads a route:
	// bootstrap reaches this at runner.go's own first step, and the plan that
	// reads a claim — planOf's FirstLineOn about the reviewer, derived after
	// resolvePolicy returns, which is also where the routing switch rewrites
	// the pins it reads — is derived later still, well before checkBudget and
	// the gateway's routes. A merge any later leaves a layer-only claimed
	// senior looking unclaimed and the derived recipe keeps its cheap first
	// line. An overlap — a claim colliding with a route this run has — fails
	// bootstrap here, as a config error naming the key, before any call.
	//
	// ClaimsOnRoutes first, because the run's routes are the job's own
	// FUGARO_MODEL_PROVIDERS: written per repository, holding only the
	// providers that list that repository in allow_data_to. A claim naming
	// any other provider is a route *this* repository does not have, and
	// the run cannot tell that from a name nothing defines — refusing
	// either would break every repository the owner did not list for that
	// provider, including ones that never name the claimed model, while
	// `fugaro validate` calls the same layer valid. The name nothing
	// defines is refused there and by `fugaro config publish`, where the
	// installation config's whole table is known.
	r.providers = r.d.Providers
	if out.Applied {
		merged, ps := config.ApplyClaudeClaims(r.d.Providers, config.ClaimsOnRoutes(r.d.Providers, out.Layer.ClaudeModels))
		if len(ps) > 0 {
			return nil, endClass{failure.ConfigInvalid, fmt.Errorf("the project layer's claude_models: %s", problemsText(ps))}
		}
		r.providers = merged
	}
	r.cfgRes = out.Res
	r.rec.ConfigSHA256 = out.Res.ConfigSHA256
	// The project's own follow-up trust, for the keys the repository's file
	// leaves silent (A3, R1/R5): a node read failure stops the run here, before
	// anything of it is used. It is applied after the hash is recorded, as the
	// per-task overrides are: ConfigSHA256 is the resolved fugaro.yaml's, and the
	// node is not part of that document.
	if err := r.projectFollowup(ctx, out.Cfg, out.Res); err != nil {
		return nil, err
	}
	if r.d.CompressionForTest != "" {
		// The one way a test reaches a run with compression on. It is
		// applied here, on the resolved config and after Validate has
		// accepted the file the test committed, so that file never has to
		// carry the key config.Validate refuses while it is reserved (P11).
		// Every entry point that resolves a config -- bootstrap's own read,
		// readBaseConfig's for a follow-up or a review run -- comes through
		// here, so no path can miss it and none can set it from repository
		// content.
		out.Cfg.Agent.Compression = r.d.CompressionForTest
	}
	if r.spec.CompressionOff {
		// The run's own --no-compression, applied last so it wins over every
		// other input: the configuration it overrides, and (for a test)
		// Deps.CompressionForTest above. It is the one direction the
		// override goes -- nothing here can turn compression on for a
		// configuration that does not ask for it -- and it is applied on the
		// resolved config for the same reason CompressionForTest is: every
		// entry point that resolves one comes through here.
		out.Cfg.Agent.Compression = ""
	}
	return out.Cfg, nil
}

// noteLifted names every lifted key the file a run resolved still writes. The
// drop is silent in the configuration that comes out (config.Resolve), so the
// log line is where a person reads what the repository's file says and the run
// does not honour (R2, D3237). It is release A's naming on every ref a run
// reads this way — a follow-up's and a review's base, the ref a first run works
// on (XB2) — and the sentence is C1's, the same one the launcher prints and
// release B refuses the default branch's file with, so a key a repository has to
// move reads the same wherever it is met.
func (r *run) noteLifted(notes []config.RetiredKeyNote) {
	if r.d.Log == nil {
		return
	}
	for _, n := range notes {
		r.d.Log.Warn("a lifted key is written in fugaro.yaml and not honoured", "key", n.Path, "why", n.Why)
	}
}

// noteRetired names every key model-credentials-routing's release 2 retires that
// the file a run resolved still writes, off the default branch: the drop is
// silent in the configuration that comes out (config.Resolve reads it as
// ignored), so the log line is where a person reads what the repository's file
// says and the run does not honour (X2, F46). The sentence is the row's own, the
// same one `fugaro validate` prints and a default-branch launch refuses the
// file with.
func (r *run) noteRetired(notes []config.RetiredKeyNote) {
	if r.d.Log == nil {
		return
	}
	for _, n := range notes {
		r.d.Log.Warn("a retired key is written in fugaro.yaml and ignored", "key", n.Path, "why", n.Why)
	}
}

// modelProviders are the providers this run routes by: Deps.Providers with
// the project layer's claims merged in when one applied (resolveConfig).
// The fallback is for a run that never resolved a config -- the unit tests
// that build one directly -- which reads the providers the environment
// carried, exactly as before.
func (r *run) modelProviders() map[string]config.ModelProvider {
	if r.providers != nil {
		return r.providers
	}
	return r.d.Providers
}

// problemsText is problems as one line, "; "-separated.
func problemsText(ps []config.Problem) string {
	msgs := make([]string, len(ps))
	for i, p := range ps {
		msgs[i] = p.String()
	}
	return strings.Join(msgs, "; ")
}

func (r *run) readRepoFile(rel string) (string, error) {
	if rel == "" {
		return "", nil
	}
	data, err := os.ReadFile(filepath.Join(r.d.WorkDir, rel))
	return string(data), err
}

// systemPromptData is what the implementing agent's system prompt is built
// from: the run's own state decides each conditional rule.
func (r *run) systemPromptData() PromptData {
	pd := PromptData{Branch: r.rec.Branch, Base: r.cfg.Git.BaseBranch, StateDir: r.d.StateDir,
		ContextRepos: r.contextRepoLines(),
		NoWorkflows:  r.providerKind == gitprov.KindGitHub, Checkpoints: r.checkpointsOn(),
		// A person's machine can have a daemon at the default socket, which no
		// DOCKER_HOST names, so a local invocation is told nothing.
		NoDocker:        r.noDockerDaemon() && !r.d.Local,
		LintConfigured:  strings.TrimSpace(r.wf.Commands.Lint) != "",
		BuildConfigured: strings.TrimSpace(r.wf.Commands.Build) != "",
		Shards:          r.wf.Commands.Shards,
		BuildShards:     r.wf.Commands.BuildShards,
		// The paths the project admits a binary at, and the cap it holds one
		// to, are the run's resolved policy: a coder that has to add an asset
		// is told where before it writes one (D992). An empty list leaves the
		// clause out (prompts.go's binariesRule), and the cap is the effective
		// one, so a project that wrote none is named the shipped bound.
		BinariesAllow: r.policy.BinariesAllow, BinariesMaxBytes: r.binaryCap(),
		// The brief is the coder's, and "implement" is one of its stages: the
		// answer is the coder's own model, never a review stage's, which is
		// why denyBinaryReads' review half cannot reach it (D2014).
		NoImageReads:      r.denyBinaryReads("implement"),
		PublicationInputs: r.spec.PublicationInputs,
		EarlyPublish:      r.earlyPublishNames(), // none in a follow-up, which a rebase always is
		ReleaseBump:       r.spec.ReleaseBump, Released: r.released}
	if k := r.spec.KnownFailures; k != nil {
		r.knownNonce = cmp.Or(r.knownNonce, followup.NewNonce())
		pd.KnownFailures, pd.KnownFailuresNonce = k.Tests, r.knownNonce
	}
	if r.follow != nil {
		pd.FollowUp = followup.SystemPromptLines(r.promptData())
	}
	if r.cfgRes != nil && r.cfgRes.SourceOf("git.pr.title_pattern") == config.SourceRepo {
		pd.TitlePattern = r.cfg.Git.PR.TitlePattern
		if r.cfgRes.SourceOf("git.pr.title_fallback_prefix") == config.SourceRepo {
			pd.TitleFallbackPrefix = r.cfg.Git.PR.TitleFallbackPrefix
		}
	}
	// The promote brief (LV7.1), resolved here and once: it reads the
	// checkout's own backlog items, and the same list is what the finalize
	// reading judges the branch against (promoteRun).
	if p := r.promoteRun(); p != nil {
		pd.Promote = p.brief
	}
	return pd
}

// reviewTaskBlock resolves what this run's reviews are judged against, keeps
// the record every review row carries, and returns the block the review brief
// gains (RA2).
//
// It is resolved once per run, where the brief the three levels share is built
// (agentLoop), so level 1, level 2 and level 3 read one answer and their rows
// record the one they read: a level that resolved it again could record a
// different answer than the prompt in front of it. The block is quoted as data
// — redacted, cleaned, nonce-fenced under a nonce minted here, which is what
// keeps a brief from passing itself off as one more instruction of the prompt
// (R3, R5).
//
// An empty return is an ordinary answer and not a failure: the run's reviews
// judged the code alone, and inRunAgainst says why (spec §9).
func (r *run) reviewTaskBlock(ctx context.Context) string {
	spec := r.resolveReviewSpec(ctx)
	r.inRunAgainst = againstRecord(spec)
	if !spec.found() {
		return ""
	}
	return taskSpecBlock(spec, r.redactor(), followup.NewNonce())
}

// againstRecord is what a review row records it was checked against (RA2, R8):
// the source the launcher named or this run resolved, the root run when the
// brief came out of one, the digest of the text the reviewer was shown, and —
// for a review checked against nothing — the reason why.
//
// The name is the launcher's claim and is not evidence (R16). It is a record
// of what the reviewer was given and not of what the text is worth; the text
// itself travels in the prompt rather than here.
func againstRecord(s reviewSpecFound) *runstore.Against {
	if !s.found() {
		return &runstore.Against{Source: runstore.AgainstSourceNone, Reason: s.source.reason}
	}
	return &runstore.Against{Source: string(s.source.source), Run: s.source.run, SHA256: s.source.sha256}
}

func (r *run) agentLoop(ctx context.Context) {
	if len(r.spec.ReleaseBump) > 0 && !r.releaseBump(ctx) {
		return
	}
	// A rebase run's whole work is one step, and it is not a step of this
	// loop: no implement stage, no review level, no plan walk (rebase.go,
	// E5). It ends the run itself, either way it goes.
	if r.rebase {
		r.rebaseStep(ctx)
		return
	}
	sys := SystemPrompt(r.systemPromptData(), r.instructions, r.coderPersona())
	req := agent.Request{Prompt: r.spec.Task, SessionID: agent.NewSessionID(), AppendSystemPrompt: sys}
	var opts stageOpts
	if f := r.follow; f != nil {
		req.Prompt = followup.ImplementPrompt(r.promptData(), f.sel)
		if f.restored.Resumed {
			req.SessionID, req.Resume = f.restored.ID, true
			// Claude Code may still not find the session it was given: for a
			// follow-up that is a reason to start fresh, not a failed stage.
			// A resumed run may not: the session it was given is the one its
			// pause names, and a run that started a fresh one instead would be
			// the start-afresh R18 refuses.
			if f.resumedStage == "" {
				opts.Recoverable = func(err error) bool { return errors.Is(err, agent.ErrNoSession) }
			} else {
				// The work chain of a resumed run is the session its pause
				// named: a fix a review round asks for, and the writeback's own
				// save, continue that conversation rather than starting one of
				// their own (fix prefers r.sessionID over the session it was
				// handed).
				r.sessionID = f.restored.ID
			}
		}
	}
	skipImplement := false
	if len(r.gateSteps) > 0 {
		r.rec.Stage = "check"
		r.save(ctx)
		g, err := r.runGate(ctx, r.gateSteps)
		if r.stoppedForEnvironment() {
			return // finalize ends the run, as it does for a failed stage
		}
		switch {
		case err != nil:
			// Halt takes priority over everything else here, the same
			// convention the g.Clean case below follows: WatchCancel's
			// context is cancelled with ErrCancelled unconditionally, even
			// when markCancelled() loses the race to a concurrent haltNow
			// (a budget cap, a kill switch, the token cap), so
			// context.Cause(ctx) == ErrCancelled is not proof this was a
			// plain cancel — a halt may have landed first and must not be
			// lost as an infra_error.
			if h := r.haltValue(); h != nil {
				r.endHalted(ctx, h, "")
				return
			}
			// A cancel landing mid-command (verify.Run / procgroup.Run)
			// returns an ordinary context error, indistinguishable from any
			// other process failure by err alone: context.Cause(ctx) still
			// carries ErrCancelled, so it ends cancelled, not infra_error,
			// exactly as a cancel during any other stage does.
			if errors.Is(context.Cause(ctx), ErrCancelled) && r.markCancelled() {
				r.endCancelled(ctx, "cancelled during the check gate")
			} else {
				r.failInfra(ctx, err)
			}
			return
		case g.Clean:
			r.rec.Gate = "clean"
			// The gate's commands run outside r.stage(), so nothing re-checks
			// a halt (a budget cap, a kill switch, the token cap) recorded
			// while they ran; this path is the only one that would otherwise
			// finalize as succeeded despite it (fixed and red both still
			// reach a real r.stage() call before any outcome is decided,
			// which checks haltValue() at its own top). A halt ends the run
			// regardless of follow-up status.
			if h := r.haltValue(); h != nil {
				r.endHalted(ctx, h, "")
				return
			}
			if r.follow == nil {
				r.endWithoutPR(ctx, "every check passed: nothing to fix")
				return
			}
			// A follow-up: the launcher asked for a specific action (reply
			// to comments, apply instructions) that a clean gate must not
			// silently swallow. req.Prompt is already the follow-up's own
			// ImplementPrompt (set above); fall through to implement as
			// usual, on top of whatever the gate found (nothing, here).
		case g.Fixed:
			r.rec.Gate = "fixed"
			r.verifyOnce(ctx, verify.KindTest, "the check gate's autofix commit", false)
			if r.stoppedForEnvironment() {
				return
			}
			// A follow-up still runs implement with its own instructions,
			// on top of the autofix commit the gate already made; only a
			// first run (nothing else asked of it) skips straight to review.
			if r.follow == nil {
				// No coder stage will run, so the hand-back the run's level
				// owes is the runner's to write: readiness asks for a file no
				// agent on this path could have written (writeGateHandBack,
				// the owner's ruling of 2026-11-26).
				if err := r.writeGateHandBack(ctx); err != nil {
					r.d.Log.Warn("writing the check gate's hand-back failed; the run will hand none back", "err", r.redact(err.Error()))
				}
				skipImplement = true
			}
		default:
			req.Prompt = GatePrompt(req.Prompt, g)
		}
		if r.countedKills() > 0 {
			req.Prompt += "\n\nThe check gate's tests ran out of memory."
		}
	}
	// The digest step takes implement's place (digest.go, T3.2): a report run's
	// work is the runner's own, so it starts no implement stage and no model
	// call before its review. Like the gate, it either ends the run (nothing is
	// due: no pull request to open) or hands what it committed to the review
	// loop below, which is the recipe's one senior round.
	if r.digest {
		err := r.digestStep(ctx)
		if r.stoppedForEnvironment() {
			return
		}
		if err != nil {
			// A halt recorded while the step read or committed outranks the
			// error, exactly as it does around the check gate.
			if h := r.haltValue(); h != nil {
				r.endHalted(ctx, h, "")
				return
			}
			if errors.Is(context.Cause(ctx), ErrCancelled) && r.markCancelled() {
				r.endCancelled(ctx, "cancelled during the digest step")
			} else {
				r.failInfra(ctx, err)
			}
			return
		}
		if r.skipPR {
			// The step read and committed outside r.stage(), the way the
			// gate's own commands do, so nothing re-checked a halt (a budget
			// cap, a kill switch, the token cap) recorded while it ran: no
			// review round follows this path to check it (g.Clean's own
			// haltValue check is the same guard on the same race).
			if h := r.haltValue(); h != nil {
				r.endHalted(ctx, h, "")
			}
			return // nothing was due: the step ended the run with no pull request
		}
		skipImplement = true
	}
	// The commit-reports step takes implement's place the same way
	// (reports_commit.go, periodic-reviews R9): the reports a commit run
	// delivers are the store's documents, handed in by the launcher, so the
	// runner writes and commits them itself and starts no implement stage and
	// no model call before its review. Like the digest step, it either ends the
	// run (every report is already in the folder: no pull request to open) or
	// hands what it committed to the review loop below, which is the recipe's
	// one senior round.
	if r.commitReports {
		err := r.reportsCommitStep(ctx)
		if r.stoppedForEnvironment() {
			return
		}
		if err != nil {
			// A halt recorded while the step read or committed outranks the
			// error, exactly as it does around the check gate and the digest
			// step.
			if h := r.haltValue(); h != nil {
				r.endHalted(ctx, h, "")
				return
			}
			if errors.Is(context.Cause(ctx), ErrCancelled) && r.markCancelled() {
				r.endCancelled(ctx, "cancelled during the commit-reports step")
			} else {
				r.failInfra(ctx, err)
			}
			return
		}
		if r.skipPR {
			if h := r.haltValue(); h != nil {
				r.endHalted(ctx, h, "")
			}
			return // nothing differed: the step ended the run with no pull request
		}
		skipImplement = true
	}
	// A resumed run enters the stage the paused run was in and not the first
	// one (R18, D3185): a pause taken in the review loop skips implement
	// altogether — the work is on the branch and in the restored session —
	// and one taken in a fix round enters that stage, in the session that
	// round was in, before the loop reviews what the branch carries. A pause
	// taken in the triage a review round bought enters the review loop too:
	// triage's input is that round's verdict and no record, so the round is
	// re-read on the branch the pause pushed and the triage re-runs on the
	// verdict it buys, which is the work carried on and not started afresh.
	resumedFix := r.follow != nil && r.follow.resumedStage == "fix"
	if f := r.follow; f != nil && (config.IsReviewStage(f.resumedStage) || f.resumedStage == stageTriage) {
		skipImplement = true
	}
	// "" until implement actually runs and starts one: a Fixed gate skips
	// implement, so there is no session yet for fix (below) to resume.
	var sessionID string
	switch {
	case resumedFix:
		var ok bool
		if sessionID, ok = r.resumeFix(ctx, req, opts); !ok {
			return
		}
	case !skipImplement:
		// Rule 1's first call site. The block is taken once and rides in both
		// this request and the fresh one a recovered stage is retried with:
		// the retry is the same stage, and a second take would find the queue
		// already drained.
		mb := r.messageBlock(ctx, "implement")
		brief := req.Prompt
		if mb != "" {
			req.Prompt += "\n\n" + mb
		}
		// A `now` or `wrap_up` message may stop this stage where it stands and
		// resume it with the brief and the message (yield.go, rules 2 and 3).
		opts.Yield = &yieldOpts{Resume: func(block string) string { return brief + "\n\n" + block }}
		res, ok, err := r.stage(ctx, "implement", req, opts)
		r.noteSession(req, res)
		r.countTokens(res)
		// Only an error stage recovered from, and so recorded nothing about:
		// one that came with a timeout or a cancel is a failed stage.
		if rec := (recoveredError{}); !ok && errors.As(err, &rec) {
			r.fellBackFresh(ctx)
			req = agent.Request{Prompt: followup.ImplementPrompt(r.promptData(), r.follow.sel), SessionID: agent.NewSessionID(), AppendSystemPrompt: SystemPrompt(r.systemPromptData(), r.instructions, r.coderPersona())}
			if mb != "" {
				req.Prompt += "\n\n" + mb
			}
			// The same stage, so the same yield: a message may stop the retry
			// too, and it resumes on this prompt rather than the first one.
			fresh := req.Prompt
			res, ok, _ = r.stage(ctx, "implement", req,
				stageOpts{Yield: &yieldOpts{Resume: func(block string) string { return fresh + "\n\n" + block }}})
			r.noteSession(req, res)
			r.countTokens(res)
		}
		r.noteImplemented(ctx)
		if !ok || r.capReached() {
			return
		}
		r.afterStage(ctx, "implement")
		// D1507's first seam: the diff the implement stage left is the run's
		// first answer to "does this change touch what the list in force calls
		// security-sensitive", and the level it decides has to be in the plan
		// before the loop below walks it (security.go).
		r.escalateSecurity(ctx, runstore.SecurityAtImplement)
		if r.pr.gone {
			return // a person closed the PR: nothing more to spend on it
		}
		sessionID = req.SessionID
	}
	if skipImplement {
		// D1507's first seam, for the two paths that reach the review loop
		// with no implement stage: a first run whose check gate fixed the tree
		// itself, whose autofix commit is the run's own work, and a digest
		// run, whose step's own commit is. Both are a diff the list in force
		// has to classify before the loop below walks the plan — the seam
		// inside the implement branch above is the only other one, and a run
		// that skipped it would be reviewed at level 2 alone, with nothing in
		// its record to say the list had matched (security.go).
		r.escalateSecurity(ctx, runstore.SecurityAtImplement)
		if r.pr.gone {
			return // a person closed the PR: nothing more to spend on it
		}
	}
	// The prompt as it is before the input each review round adds to it
	// (reviewPromptWithInput): the diff under review is built per round,
	// never once here, because a fix between two rounds changes the branch.
	// The base is the run's own base of work, not the branch its
	// configuration came from (diffbase.go, diffBase): a run started from
	// another ref must review its own change, not the whole of that ref's
	// divergence from the default branch — and a first run whose work was
	// cut from another branch than its ref is narrowed to its own commits
	// here, once, before the prompt and every round's input read the range.
	r.narrowReviewRange(ctx)
	// Everything the review prompt says but the level's own stance is resolved
	// once here: the range the reviewer is pointed at, the size read off it,
	// the task the pull request was written for and the follow-up addenda. The
	// stance is not, and it is the one part that moves: D22's round moment
	// raises the level after a fix, and the round that follows has to judge the
	// change by the level the run is at then rather than by the one it started
	// its reviews at (persona.go, reconciliation §3b item 10). reviewPrompt is
	// therefore a builder, and every round reads it again.
	rev, size, unread := r.reviewRev(ctx), r.reviewDiffSize(ctx), r.baseUnreadable()
	tail := ""
	// The task the pull request was written for, quoted after the brief the
	// levels already read (RA2, R3). It goes on the one prompt all three
	// levels are handed — first line, senior and adversarial — so a finding of
	// `unmet` or `differs` can be made at every level rather than only at the
	// one that happened to be given the task. Appended and never prepended: a
	// configured review may be a slash command (agent.review starting with
	// "/"), and the reviewer's skill only loads when the prompt starts with it.
	if block := r.reviewTaskBlock(ctx); block != "" {
		tail += "\n\n" + block
	}
	if f := r.follow; f != nil {
		if add := followup.ReviewAddendum(f.sel, f.nonce); add != "" {
			tail += "\n\n" + add
		}
		// The ruling the run was launched with (OD1) reaches the reviewer here
		// and not only the implement brief: the review stages read in sessions
		// of their own, and a reviewer that does not know the run was answered
		// marks the same finding needs_owner again — the run stops where it
		// stopped and the next follow-up is refused, which is the loop the
		// ruling exists to end. Every ruling the run works from goes in, each
		// with the decisions it answers listed beside it, so a ruling settles
		// those and not whatever else it names — including the rulings behind
		// the newest one, whose questions are as settled as its own: the
		// reviewer that re-raises one of those stops the run on a question the
		// owner answered two rulings ago. All three levels are handed this one
		// brief (reviewPromptWithFocus, AdversarialPrompt), so they all read it.
		if add := followup.RulingAddendum(r.ownerRulings(), f.nonce, r.redactor()); add != "" {
			tail += "\n\n" + add
		}
		if add := followup.PersonCommitsAddendum(f.personCommits, f.personCommitsUnsure, r.redactor()); add != "" {
			tail += "\n\n" + add
		}
	}
	reviewPrompt := func() string {
		return ReviewPrompt(r.cfg.Agent.Review, r.reviewFile, rev, size, unread, r.reviewerPersona()) + tail
	}
	tier := ""
	// The plan is read through the slice on every step, rather than ranged
	// once, because a step may rebuild it: the security escalation rebuilds it
	// after the fix seam inside this loop, and a range would keep walking the
	// plan it captured (security.go, D1507). The step the loop takes next is
	// the first of the current plan it has not walked yet, and not the plan's
	// next index, because a rebuild can also leave a step the loop has already
	// walked out of the plan: level 1 runs at POC on the mode's own row and on
	// no model of the run's, so a fix that raises the mode out of POC drops the
	// first_line step (applyLevels writes a level that runs into the run's own
	// configuration, and level 1 had no model to write), which moves every step
	// after it up one place — an index would then step over the adversarial
	// step the escalation just put in the plan. A kind names a step: a recipe
	// carries at most one of each of the three (recipe.Parse).
	walked := map[recipe.StepKind]bool{}
	for {
		next := -1
		for i, st := range r.plan {
			if !walked[st.Kind] {
				next = i
				break
			}
		}
		if next < 0 {
			return
		}
		st := r.plan[next]
		walked[st.Kind] = true
		switch st.Kind {
		case recipe.StepFirstLine:
			tier = runstore.TierSenior
			var ok bool
			if sessionID, ok = r.firstLine(ctx, st.Rounds, r.firstLinePrompt(reviewPrompt), sessionID); !ok {
				return
			}
		case recipe.StepReview:
			// The plan ends with the review step when level 3 is off, and with
			// the adversarial step when it is on (planRecipe): a review that
			// could not finish — a failed stage, a cap, a closed pull request,
			// an answer with no verdict — is where the run stops, and the
			// levels after it are not run (checkPlan keeps the order fixed).
			if !r.seniorLoop(ctx, st, tier, reviewPrompt, sessionID) {
				return
			}
		case recipe.StepAdversarial:
			if !r.adversarialLoop(ctx, st, reviewPrompt, sessionID) {
				return
			}
		}
	}
}

// endsThePlan reports whether kind's step is the plan's last review step now:
// the stop rule's rounds half is spent there and nowhere else, because the
// mode's rounds are spent only when the last level it enabled has run its own
// out (the owner's ruling of 2026-11-08, item 6b: a run that enabled level 3
// stops at the same moment as one that did not, and the senior step is not a
// stop while an adversarial step follows it).
//
// The plan is read here rather than at the step's dispatch because a step's own
// fix seam rebuilds it: the security escalation turns level 3 on inside the
// senior loop and puts the adversarial step after the step that is running
// (security.go, D1507), so a step that ended the plan when the loop dispatched
// it is one whose rounds are not the mode's last. Reading the plan the loop
// captured would spend the rounds half while a level still had to run, and
// finalize would read the level behind through the stop's own split and accept
// what its floor blocks (heldBackLevel).
func (r *run) endsThePlan(kind recipe.StepKind) bool {
	return len(r.plan) > 0 && r.plan[len(r.plan)-1].Kind == kind
}

// stopNow reports whether the loop must go to finalize rather than start
// another review or fix round: the configured share of the run's time budget
// has elapsed (Budget.PastStop) and at least one review round has run.
//
// It is the time half of the owner's stop rule of 2026-11-08 (item 2), asked
// between rounds and never inside one — a round already running is bounded by
// the finalize reserve, not by this — and it is asked of every review level, so
// a run that enabled level 3 stops at the same moment as one that did not
// (item 6b). The guard is what keeps a run whose implement stage ate the budget
// from being left with nothing reviewed: the loop buys its first review round
// whatever the clock says, and stops from the second on. A run with no time
// budget at all has no threshold (Budget.stopAt), so it never stops here.
//
// The caller ends the loop through timeStop when it acts on the answer: this
// asks the question and records nothing, because the half is recorded once,
// where the loop was ended.
func (r *run) stopNow() bool {
	return r.reviewRoundsRun > 0 && r.budget.PastStop()
}

// seniorLoop is a review step: up to (*run).reviewRounds senior reviews on the
// reviewer's model, each followed by a fix while it asks for changes. tier is
// "senior" when a first line came before it, "" otherwise, as runs without a
// first line always recorded. When st.Bounce and st.FirstRounds > 0 (review:
// {bounce: first_line} with a first_line step before it), a rejection's fix
// is followed by another cheap loop (firstLine) instead of going straight to
// the next senior round; a bounce with FirstRounds == 0 behaves like a plain
// review step, since there is no cheap loop to bounce back to.
//
// A round whose answer carries no parseable verdict is asked once more
// (seniorRound) and, failing that, recorded as the `none` a skipped review is
// recorded as: a reviewer that answered nothing asked for nothing, so it is not
// a finding, and no fix round and no phantom blocker are spent on it (D4's rule
// is about a round that names what it wants). The run then carries on to
// finalize, where the record and the pull request's status say what happened
// and the run ends a draft — a round with no verdict is not a review the run
// can be called ready on (Decide, reviewsPart), and no level after this one
// runs: an outer level that could not answer cannot be part of the "every
// enabled outer level shipped" readiness is decided on (G4).
//
// It reports whether the plan may go on to the step after it, which is false
// for every way the run stops here.
func (r *run) seniorLoop(ctx context.Context, st planStep, tier string, reviewPrompt func() string, sessionID string) bool {
	// Level 2's own reviewer reads the level's focus quoted under the run's
	// heading (reviewPromptWithFocus), exactly as level 3's does; the bounce's
	// cheap loop below is level 1's and reads level 1's. The prompt itself is
	// built inside the round: the fix at the end of a round can raise the level
	// the run is at (D22's round moment), and the round that follows is then
	// handed the raised level's own stance rather than this level's first one.
	for round := 1; ; round++ {
		if r.stopNow() {
			r.timeStop()
			return false
		}
		// The review-scope stop is asked before the round's call and never
		// after it (T7.3): a reviewer about to be handed a range covering files
		// this run never changed is a round the run must not buy at all.
		if !r.beforeReview(ctx, "review") {
			return false
		}
		// The loop counts the review rounds it starts, across every enabled
		// level: it is what the time half of the stop rule asks before it
		// fires (stopNow), so a run whose first stage ate its budget still
		// buys one review of its change before the threshold can end the loop.
		r.reviewRoundsRun++
		// The head is read per round rather than once: a fix between two rounds
		// moves the branch, and the summary keeps the commit *this* round read
		// (D727), so the levels can be told apart by the head they approved.
		head := r.reviewedHead(ctx)
		prompt := reviewPromptWithFocus(reviewPrompt(), r.levelFocus(policy.LevelL2))
		v, parsed, ok := r.seniorRound(ctx, round, prompt)
		if !ok {
			return false
		}
		if !parsed {
			r.lastSenior = seniorRound{Round: round}
			r.seniorLevelLast = r.lastSenior
			model, effort := r.reviewFacts("review")
			r.rec.Reviews = append(r.rec.Reviews, runstore.ReviewSummary{Round: round, Tier: tier, Verdict: "none", Head: head, Model: model, Effort: effort, Against: r.inRunAgainst})
			r.save(ctx)
			r.d.Log.Warn("the review round returned no parseable verdict after a retry; the run carries on and ends a draft", "round", round)
			return false
		}
		// The round is kept whole as well as counted: the mode's threshold
		// table reads the findings' scores, which the summary does not carry
		// (outcome.go, T3.1). The senior level's own copy of it is kept too, so
		// the owner decisions it left survive level 3's round overwriting this
		// one (seniorLevelLast).
		r.lastSenior = seniorRound{Round: round, Findings: v.Findings}
		r.seniorLevelLast = r.lastSenior
		model, effort := r.reviewFacts("review")
		r.rec.Reviews = append(r.rec.Reviews, runstore.ReviewSummary{Round: round, Tier: tier, Verdict: v.Verdict, Findings: len(v.Findings), Head: head, Model: model, Effort: effort, Against: r.inRunAgainst})
		r.save(ctx)
		if r.capReached() {
			return false
		}
		// The judge weighs this round's findings (T-TR7a, D1840): it is called
		// after the round is recorded and before anything acts on it. A judge
		// the run could not make is a stage failure like any other, and the loop
		// stops on it: nothing of the round is acted on by a run that is already
		// over.
		triaged, ok := r.triageRound(ctx, round, policy.LevelL2, v)
		if !ok {
			return false
		}
		// The round's deferrals are kept beside its findings, on the round
		// readiness and the held-back rule read it through: a round whose
		// findings a judge deferred whole is not a round the mode blocks on, and
		// neither rule can read that off the recorded verdict word, which is
		// still `changes` (F21).
		r.lastSenior.Deferred = triaged.Deferred
		r.seniorLevelLast.Deferred = triaged.Deferred
		// Every finding of the round is a follow-up: there is nothing left for
		// this level to fix and nothing left to review, so the level ends on
		// this round and readiness reads it as the tolerated one it is (F21).
		// The loop goes on to the next enabled level, which this return does not
		// skip: the plan walks its steps, and level 3's is one of them.
		if triaged.Judged && triaged.AllDeferred {
			return true
		}
		// OD1: a round that asks for changes and names nothing but decisions
		// only the owner can make is where the loop stops. No fix round is
		// dispatched — there is nothing a coder could change — and no further
		// round is bought, because the reviewer would be asked the same
		// question about the same unchanged code. The decisions are recorded
		// and the run ends waiting for them (ownerStop). What it reads is what
		// the round still blocks on, and a deferred finding is not one of those:
		// a round that defers a finding beside a needs_owner one is a round of
		// the owner's alone by this rule, and the run stops here on it (T-TR7b,
		// TestNeedsOwnerFindingStillStopsTheLoopWhenTriaged) — the fixer has
		// nothing to change for either finding, and the deferred one is filed as
		// the follow-up it is.
		if v.Verdict != "ship" && !r.commitReports && allOwner(triaged.fixable(v)) {
			r.ownerStop(ctx, triaged.fixable(v))
			return false
		}
		// hand_over: this review is where the run ends (recipe.Step.HandOver,
		// E5). The round's verdict and findings are recorded above and nothing
		// follows them — no fix, and no further round — which is what the
		// escalation's escalate recipe asks for: one coder pass and one review,
		// with what the review found left for whoever reads the verdict rather
		// than handed back to the coder. The plan has nothing after this step
		// (recipe.Parse refuses an adversarial step after a hand_over review),
		// so the loop's answer only decides that it walks no step it does not
		// have; finalize then decides readiness on the round the run recorded,
		// exactly as it does for any other run whose last review asked for
		// changes.
		if st.HandOver {
			return true
		}
		if v.Verdict == "ship" || round >= r.reviewRounds(st) {
			if v.Verdict != "ship" && r.endsThePlan(st.Kind) {
				// The rounds half of the stop rule, at the moment it is spent:
				// this step still ends the plan and no round shipped, so the
				// plan's own rounds for its last review level are gone, the
				// loop starts no further round and finalize decides on what
				// this one left (stopNow is the time half of the same rule,
				// asked above and below; endsThePlan is why the plan is read
				// here and not at the step's dispatch).
				r.stopAt = runstore.StopRoundsSpent
			}
			return true
		}
		r.afterStage(ctx, "review")
		if r.pr.gone {
			return false
		}
		if r.stopNow() {
			// The time half: the share of the run's budget for reviewing has
			// elapsed, so the fix that would be followed by another review is
			// not bought. Without this the fix round runs into the run's own
			// deadline and the run dies of "time budget exhausted during fix"
			// instead of finalizing what it already has.
			r.timeStop()
			return false
		}
		if sessionID, ok = r.fix(ctx, triaged.fixable(v), sessionID); !ok {
			return false
		}
		if st.Bounce && st.FirstRounds > 0 {
			r.bounce++
			if sessionID, ok = r.firstLine(ctx, st.FirstRounds, r.firstLinePrompt(reviewPrompt), sessionID); !ok {
				return false
			}
		}
	}
}

// firstLinePrompt is the cheap loop's prompt builder: the brief the caller's
// reviewPrompt builds at the moment a round is bought, with level 1's own focus
// quoted under the run's heading (reviewPromptWithFocus). It is a builder and
// not a string because both the focus and the stance are read at that moment,
// whichever step bought the loop — level 1's own step, or a bounce carrying its
// rounds into it (seniorLoop's and adversarialLoop's).
func (r *run) firstLinePrompt(reviewPrompt func() string) func() string {
	return func() string { return reviewPromptWithFocus(reviewPrompt(), r.levelFocus(policy.LevelL1)) }
}

// adversarialLoop is level 3's step: up to (*run).adversarialRounds adversarial
// reviews on the level's own model and prompt, each followed by a fix while it
// asks for changes. It is seniorLoop's twin, and the two differ in three
// things that are the level's own: the stage, the tier it records, and the
// prompt — an adversarial reviewer asked to find what the senior review missed,
// rather than the senior question asked again.
//
// A rejection bounces to the cheap loop exactly as the senior review's does
// (st.Bounce, st.FirstRounds), and the level 2 loop is never run on the way
// back: the senior review shipped the head it read, and asking it again about a
// head it never saw would be a second review of the change level 3 already
// rejected (D727). The level that decides readiness is level 3 from then on.
//
// It reports whether the run may go on, which the plan does not ask of it: the
// adversarial step is the plan's last, so the answer only decides whether the
// loop returns early or falls out of its own bottom.
func (r *run) adversarialLoop(ctx context.Context, st planStep, reviewPrompt func() string, sessionID string) bool {
	for round := 1; ; round++ {
		if r.stopNow() {
			r.timeStop()
			return false
		}
		// Asked exactly as seniorLoop asks it, and for the same reason: level
		// 3's round reads the same range, so a moved one stops it here (T7.3).
		if !r.beforeReview(ctx, stageAdversarial) {
			return false
		}
		// Counted exactly as seniorLoop counts it, and never per level: the
		// stop rule's guard and its time half are the run's, not a level's
		// (stopNow).
		r.reviewRoundsRun++
		head := r.reviewedHead(ctx)
		prompt := AdversarialPrompt(reviewPrompt(), r.levelFocus(policy.LevelL3))
		v, parsed, ok := r.adversarialRound(ctx, round, prompt)
		if !ok {
			return false
		}
		if !parsed {
			// The deciding round is this one, whatever it answered: the round
			// is kept so the policy is read off the level that ran and never
			// off the round the bounce before it left behind (seniorLoop does
			// the same).
			r.lastSenior = seniorRound{Round: round}
			model, effort := r.reviewFacts(stageAdversarial)
			r.rec.Reviews = append(r.rec.Reviews, runstore.ReviewSummary{Round: round, Tier: runstore.TierAdversarial, Verdict: "none", Head: head, Model: model, Effort: effort, Against: r.inRunAgainst})
			r.save(ctx)
			r.d.Log.Warn("the adversarial review round returned no parseable verdict after a retry; the run carries on and ends a draft", "round", round)
			return false
		}
		r.lastSenior = seniorRound{Round: round, Findings: v.Findings}
		model, effort := r.reviewFacts(stageAdversarial)
		r.rec.Reviews = append(r.rec.Reviews, runstore.ReviewSummary{Round: round, Tier: runstore.TierAdversarial, Verdict: v.Verdict, Findings: len(v.Findings), Head: head, Model: model, Effort: effort, Against: r.inRunAgainst})
		r.save(ctx)
		if r.capReached() {
			return false
		}
		// The judge, exactly as seniorLoop calls it and for this level's own
		// rounds: level 3's findings are judged too (D1847), whichever level
		// decides readiness. A judge that failed the run stops this loop the
		// same way.
		triaged, ok := r.triageRound(ctx, round, policy.LevelL3, v)
		if !ok {
			return false
		}
		// Level 3's own deferrals, kept on the round readiness reads it through
		// exactly as level 2's are (seniorLoop): it is the deciding level of a
		// run whose mode enabled it.
		r.lastSenior.Deferred = triaged.Deferred
		if triaged.Judged && triaged.AllDeferred {
			return true
		}
		// OD1, exactly as seniorLoop stops: level 3 is the deciding level of a
		// run whose mode enabled it, so a round that names only the owner's
		// decisions stops the run here rather than buying a fix round and a
		// further adversarial review of code that cannot change.
		if v.Verdict != "ship" && !r.commitReports && allOwner(triaged.fixable(v)) {
			r.ownerStop(ctx, triaged.fixable(v))
			return false
		}
		if v.Verdict == "ship" || round >= r.adversarialRounds(st) {
			if v.Verdict != "ship" && r.endsThePlan(st.Kind) {
				// The rounds half of the stop rule, exactly as seniorLoop sets
				// it, and here it is the level that decides readiness: the
				// mode's own review rounds across every level it enabled are
				// spent, and what level 3 left is what finalize reads.
				r.stopAt = runstore.StopRoundsSpent
			}
			return true
		}
		r.afterStage(ctx, stageAdversarial)
		if r.pr.gone {
			return false
		}
		if r.stopNow() {
			r.timeStop()
			return false
		}
		if sessionID, ok = r.fix(ctx, triaged.fixable(v), sessionID); !ok {
			return false
		}
		if st.Bounce && st.FirstRounds > 0 {
			r.bounce++
			if sessionID, ok = r.firstLine(ctx, st.FirstRounds, r.firstLinePrompt(reviewPrompt), sessionID); !ok {
				return false
			}
		}
	}
}

// adversarialRound runs one adversarial review round's stage calls, retrying
// the review when the answer carries no parseable verdict, exactly as
// seniorRound does and for the same reasons: the retry is a stage of its own,
// in a session of its own, and it is not run once the run has crossed its token
// cap.
func (r *run) adversarialRound(ctx context.Context, round int, prompt string) (Verdict, bool, bool) {
	for attempt := 1; attempt <= noVerdictRetries+1; attempt++ {
		if attempt > 1 && r.capReached() {
			return Verdict{}, false, false
		}
		req := agent.Request{Prompt: r.reviewPromptWithInput(ctx, prompt), SessionID: agent.NewSessionID(), JSONSchema: VerdictSchema}
		res, ok, _ := r.stage(ctx, stageAdversarial, req, stageOpts{})
		r.noteReviewSession(req, res)
		r.countTokens(res)
		if !ok {
			return Verdict{}, false, false
		}
		if v, parsed := TryVerdict(res); parsed {
			return v, true, true
		}
		r.d.Log.Warn("the adversarial review round produced no parseable verdict", "round", round, "attempt", attempt)
	}
	return Verdict{}, false, true
}

// noVerdictRetries is how many times one round's review is asked again after an
// answer with no parseable verdict: one, so a round costs at most two calls.
const noVerdictRetries = 1

// reviewedHead is the commit the review stage about to run reads: the
// checkout's HEAD, which every fix round, every checkpoint and the agent's own
// commits move. It is read immediately before each round rather than once per
// level, because the levels can approve different heads (D727): after an
// adversarial rejection the cheap loop runs and the senior level is not
// reviewed again, so its verdict names an earlier head than the one shipped. A
// head that cannot be read is recorded as none, which is how every review
// written before the field existed reads.
func (r *run) reviewedHead(ctx context.Context) string {
	sha, err := r.repo.HeadSHA(ctx)
	if err != nil {
		r.d.Log.Warn("reading the head this review round reads failed", "err", r.redact(err.Error()))
		return ""
	}
	return sha
}

// levelFocus is the text the level's reviewer is asked to look at, "" for a
// level no layer gave one. It is quoted into the prompt as data (FocusPrompt)
// and into the pull request body through the sanitiser every job-written field
// takes: it is written by a launcher, and a launcher's text must not become
// instructions to the reviewer (L4.2).
func (r *run) levelFocus(level policy.Level) string {
	return resolvedLevel(r.levels, level).Focus
}

// stageEffort is a stage's reasoning effort as its craft answers it and as it
// reaches the stage: the craft's effort and EffortVars' variables for the
// stage's route. The effort is "" and the variables nil for a stage with no
// craft, for a craft with no effort, and for a stage a provider serves
// (stageServedByProvider), whose calls run with thinking off (G5, D725) -- an
// empty effort is then the same statement the stage's own environment makes.
//
// It exists so the one rule is spelled once: reviewFacts and the artifact record
// the effort that reached the stage and applyStageEffort merges the variables
// into the stage's pins, so a stage cannot be given the route's variables and
// an effort beside them. The crafts are read from the cache bootstrap filled
// (stageCrafts), which is why no context is asked for.
func (r *run) stageEffort(stage string) (string, map[string]string, error) {
	effort, _ := craft.EffortFor(r.stageCrafts(context.Background()), stage)
	if effort == "" {
		return "", nil, nil
	}
	vars, err := agent.EffortVars(effort, r.stageServedByProvider(r.stageModel(stage), r.backgroundModel()))
	if err != nil || len(vars) == 0 {
		return "", nil, err
	}
	return effort, vars, nil
}

// reviewFacts is what a review round's summary records beside its verdict: the
// model the stage was pinned to and the reasoning effort it ran at
// (runstore.ReviewSummary.Model, .Effort). The two are read off the stage's own
// pins — the same answers stageTiming and applyStageEffort take — so the record
// names the model that reviewed the head beside it and not a second spelling of
// the run's configuration.
//
// The effort is the value that reached the stage rather than the one a layer
// asked for: EffortVars drops a provider-served stage's, whose calls run with
// thinking off (G5, D725), so an empty effort is the same statement the stage's
// own environment makes. Nothing is answered for a stage that is not a review
// one.
func (r *run) reviewFacts(stage string) (model, effort string) {
	model = r.stageModel(stage)
	effort, _, err := r.stageEffort(stage)
	if err != nil {
		return model, ""
	}
	return model, effort
}

// applyStageEffort merges the stage's craft's reasoning effort into the
// stage's pins (EffortVars). It is merged into the pins rather than set
// beside them because the pins are what the stage's environment and its managed
// settings both read, and one answer is what keeps a stage from running under
// two (stagePins, agentenv.go). A provider-served stage, whose calls run with
// thinking off (G5, D725), gets nothing; a Claude stage whose craft has no
// effort gets agent.NoEffortVars, so a checkout's own effort cannot steer it.
func (r *run) applyStageEffort(stage string, pins map[string]string) (map[string]string, error) {
	_, vars, err := r.stageEffort(stage)
	if err != nil {
		return pins, err
	}
	if len(vars) == 0 {
		if r.stageServedByProvider(r.stageModel(stage), r.backgroundModel()) {
			return pins, nil
		}
		vars = agent.NoEffortVars()
	}
	if pins == nil {
		// stagePins answers nil with the gateway off, and a Claude stage's
		// effort is not the gateway's business: the variable is the stage's
		// however the run is billed.
		pins = map[string]string{}
	}
	maps.Copy(pins, vars)
	return pins, nil
}

// seniorRound runs one senior review round's stage calls, retrying the review
// when the answer carries no parseable verdict (TryVerdict). It reports the
// verdict, whether there was one to read, and whether the run may go on at all
// — a failed stage ends the loop whether or not the round had a verdict.
//
// The retry is a stage of its own, in a session of its own, exactly as another
// round would be: the reviewer is asked the same question again rather than
// reminded of the answer that did not parse, because what the run needs is a
// verdict, not a repair of the one it got. Being a stage, it is not run once
// the run has crossed its token cap (capReached): a round that costs more than
// the cap allows is where the review stops.
func (r *run) seniorRound(ctx context.Context, round int, reviewPrompt string) (Verdict, bool, bool) {
	for attempt := 1; attempt <= noVerdictRetries+1; attempt++ {
		// The retry is a stage the run pays for, and the cap that stops it is
		// the runner's own: the gateway enforces the dollar cap, and nothing
		// else in this loop reads the token one between two attempts of the
		// same round.
		if attempt > 1 && r.capReached() {
			return Verdict{}, false, false
		}
		req := agent.Request{Prompt: r.reviewPromptWithInput(ctx, reviewPrompt), SessionID: agent.NewSessionID(), JSONSchema: VerdictSchema}
		res, ok, _ := r.stage(ctx, "review", req, stageOpts{})
		// The review's own session is saved like a work stage's (C1.17,
		// D138), and not made the one a fix resumes: see noteReviewSession.
		r.noteReviewSession(req, res)
		r.countTokens(res)
		if !ok {
			return Verdict{}, false, false
		}
		if v, parsed := TryVerdict(res); parsed {
			return v, true, true
		}
		r.d.Log.Warn("the review round produced no parseable verdict", "round", round, "attempt", attempt)
	}
	return Verdict{}, false, true
}

// resumeFix runs the fix stage a resumed run enters when the paused run
// suspended in one (R18, D3185), in the session that round was in and with the
// resuming prompt rather than FixPrompt: the findings that round was working
// from are in the restored conversation, and this run has read no review of its
// own. It reports the session to go on with and whether the loop may continue,
// exactly as fix does, whose seams it keeps — the mode and the security
// escalation are resolved again from the diff the work in progress carries.
func (r *run) resumeFix(ctx context.Context, req agent.Request, opts stageOpts) (string, bool) {
	const stage = "fix"
	// Rule 1's third call site, as implement's is above: a message may stop
	// this stage where it stands and resume it with the brief it was given
	// and the message.
	mb := r.messageBlock(ctx, stage)
	brief := req.Prompt
	if mb != "" {
		req.Prompt += "\n\n" + mb
	}
	opts.Yield = &yieldOpts{Resume: func(block string) string { return brief + "\n\n" + block }}
	res, ok, _ := r.stage(ctx, stage, req, opts)
	r.noteSession(req, res)
	r.countTokens(res)
	if !ok || r.capReached() {
		return req.SessionID, false
	}
	r.afterStage(ctx, stage)
	r.roundRigor(ctx)
	r.escalateSecurity(ctx, runstore.SecurityAtFix)
	return req.SessionID, !r.pr.gone
}

// fix runs a fix stage for the findings a review round still blocks on, in the
// implement session, and reports the session to go on with and whether the loop
// may continue.
//
// It takes the findings and not the round (T-TR7b): a deferred finding is a
// follow-up and never this round's work, and the caller is what knows which
// findings those are — the judge's answer and the mode's table, applied inside
// the floor (triageOutcome.fixable). A round that deferred everything never
// reaches here at all; the loop ends on it.
func (r *run) fix(ctx context.Context, findings []Finding, sessionID string) (string, bool) {
	if r.sessionID != "" {
		sessionID = r.sessionID
	}
	// The system prompt is built here, at the moment the fix runs, and never
	// carried in from the implement stage: the level the run is at when this
	// round's brief is built is the one its coder stance comes from
	// (persona.go), so the two halves of one request — this and FixPrompt
	// below — name the same level however far the run has climbed since
	// implement (finding 2).
	sys := SystemPrompt(r.systemPromptData(), r.instructions, r.coderPersona())
	// Rule 1's third call site, with rule 4 in it: FixPrompt writes the
	// widening sentence for the block, so the turn a message resumes this fix
	// into carries it the same way the first turn did (D2943).
	opts := stageOpts{Yield: &yieldOpts{Resume: func(block string) string { return FixPrompt(findings, block, r.coderPersona()) }}}
	req := agent.Request{Prompt: FixPrompt(findings, r.messageBlock(ctx, "fix"), r.coderPersona()), AppendSystemPrompt: sys}
	if sessionID == "" {
		// No session exists to resume: a Fixed check gate (gate.go) skipped
		// implement entirely, so this fix is the run's first real agent
		// stage. Start fresh, exactly as implement would have; resuming ""
		// (or any session no stage ever started) would raise
		// agent.ErrNoSession against the real binary, which this call,
		// unlike implement's, has no Recoverable handling for.
		req.SessionID = agent.NewSessionID()
	} else {
		req.SessionID, req.Resume = sessionID, true
	}
	res, ok, _ := r.stage(ctx, "fix", req, opts)
	r.noteSession(req, res)
	r.countTokens(res)
	if !ok || r.capReached() {
		return req.SessionID, false
	}
	r.afterStage(ctx, "fix")
	// D22's second moment: the fix just changed the tree, so the run resolves
	// its mode again from the diff it now carries — before the next round is
	// asked for, so a mode the run's own work reached is the one the rounds it
	// has left are spent at (rigor.go).
	r.roundRigor(ctx)
	// D1507's second seam, at the same moment and for the same reason: a fix
	// round can add a path the implement round did not touch, and the plan has
	// to carry level 3's step before the next round is asked for
	// (security.go). The read is roundRigor's, above.
	r.escalateSecurity(ctx, runstore.SecurityAtFix)
	return req.SessionID, !r.pr.gone
}

// firstLine is the first-line review (design m10 §11a): up to rounds
// reviews (the plan's first_line step) by the coder's model, each followed by a
// fix when it asks for changes. Its verdict never decides readiness on its own:
// it is recorded with its tier, and the senior review that follows is told
// nothing of it. A first-line stage that fails or has no verdict is
// recorded and skipped, never failing the run; a halt or a cancel still
// ends it. It reports the session to go on with, and whether the run may
// go on to the senior review.
//
// A run in which level 2 does not run at all has no outer level only when level
// 3 is off too, so the first line is what decides readiness (D723,
// rigor.defaultLevels' POC row): its last round is kept as the deciding round
// exactly as a senior round would be. In a run with an outer level the cheap
// loop is never the decider, and a bounce's extra rounds must not overwrite the
// senior round the mode's findings policy is read off (outcome.go,
// findingsPolicy).
func (r *run) firstLine(ctx context.Context, rounds int, reviewPrompt func() string, sessionID string) (string, bool) {
	for round := 1; round <= rounds; round++ {
		// Read per round, not once before the loop: the fix at the end of a
		// round can turn level 3 on (the escalation's fix seam, security.go),
		// and from that round on an outer level exists and the cheap loop is
		// no longer the one that decides readiness — a round whose findings
		// are all the owner's is handed to it rather than stopping the run
		// here, and the adversarial step the escalation bought is reached.
		decides := !levelOn(r.levels, policy.LevelL2) && !levelOn(r.levels, policy.LevelL3)
		if r.stopNow() {
			// The stop rule's time half, asked of the cheap loop exactly as it
			// is asked of the outer ones: level 1 is a review level, and a run
			// whose clock ran out starts no round of it either (item 6b — the
			// stop is the run's, not one level's).
			return r.firstLineStop(sessionID)
		}
		// The review-scope stop, asked before the round's call like the two
		// outer loops' (T7.3). It is not the stop rule's time half, so it is
		// not firstLineStop: a governance stop has already recorded itself.
		if !r.beforeReview(ctx, "review_first") {
			return sessionID, false
		}
		// Counted as seniorLoop counts its rounds: the stop's guard and its
		// time half read the run's review rounds, never one level's.
		r.reviewRoundsRun++
		head := r.reviewedHead(ctx)
		req := agent.Request{Prompt: r.reviewPromptWithInput(ctx, reviewPrompt()), SessionID: agent.NewSessionID(), JSONSchema: VerdictSchema}
		res, ok, err := r.stage(ctx, "review_first", req, stageOpts{Skippable: true})
		r.noteReviewSession(req, res)
		r.countTokens(res)
		model, effort := r.reviewFacts("review_first")
		sum := runstore.ReviewSummary{Round: round, Tier: runstore.TierFirst, Verdict: "none", Head: head, Model: model, Effort: effort, Bounce: r.bounce, Against: r.inRunAgainst}
		var v Verdict
		// parsed is whether this round answered a verdict at all, read by the
		// triage step below: a round with none has nothing for a judge to weigh,
		// and a skipped or unparsed round is exactly the round the record's own
		// verdict "none" says nothing was read from.
		parsed := false
		switch skipped := (skippedError{}); {
		case errors.As(err, &skipped):
			r.d.Log.Warn("the first-line review failed; skipping it", "round", round, "err", r.redact(skipped.err.Error()))
		case !ok:
			return sessionID, false
		default:
			if v, parsed = TryVerdict(res); parsed {
				sum.Verdict, sum.Findings = v.Verdict, len(v.Findings)
			} else {
				r.d.Log.Warn("the first-line review produced no parseable verdict; skipping it", "round", round)
			}
		}
		if decides {
			r.lastSenior = seniorRound{Round: round, Findings: v.Findings}
		}
		// Kept whether or not this loop decides: a run the stop ends before
		// level 2 starts has only this round for finalize to read, and the
		// findings the mode accepts at the stop are the ones it left
		// (decidingRound).
		r.firstLineLast = seniorRound{Round: round, Findings: v.Findings}
		r.rec.Reviews = append(r.rec.Reviews, sum)
		r.save(ctx)
		if r.capReached() {
			return sessionID, false
		}
		// The judge weighs the cheap loop's round too (D1847): level 1 is a
		// review level, its findings are what the level above is handed, and
		// which level decided them does not change what the judge is asked. A
		// round that answered no verdict has none to weigh, so it is skipped
		// rather than judged on findings nothing named. A judge that failed
		// the run ends this loop, which is the session's own return.
		var triaged triageOutcome
		if parsed {
			var ok bool
			if triaged, ok = r.triageRound(ctx, round, policy.LevelL1, v); !ok {
				return sessionID, false
			}
			// The cheap round's deferrals are kept beside it wherever the round
			// itself is kept, its findings' own record: a stop that cuts level 2
			// off leaves this round for finalize to read (decidingRound), and the
			// policy built for a round must be able to count what a judge took out
			// of it. Where that policy is the stop's own split the deferrals are
			// already in it and are not added again (withDeferred), so this is the
			// round kept whole and not a second reading of it.
			r.firstLineLast.Deferred = triaged.Deferred
			if decides {
				r.lastSenior.Deferred = triaged.Deferred
			}
		}
		if sum.Verdict != "changes" {
			return sessionID, true
		}
		// Every finding of the cheap round is a follow-up: this level ends on
		// the round, no fix is bought for it, and the loop goes on to the outer
		// level, whose review is what decides (F21). The stop's rounds half is
		// not set here — the level did not spend its rounds, it settled them.
		if triaged.Judged && triaged.AllDeferred {
			return sessionID, true
		}
		if r.commitReports {
			// The bytes are the store's: no fix may change them, so one round is
			// all this loop can buy (findingsPolicy).
			return sessionID, true
		}
		if allOwner(triaged.fixable(v)) {
			// OD1: the round names nothing but decisions only the owner can
			// make, so the cheap loop fixes nothing here. Where it decides
			// readiness — a run whose level 2 and level 3 are both off (POC) —
			// that is the run's stop; where an outer level does, the round is
			// handed on and that level's review is what decides, the first line
			// advising it and never overruling it (seniorReview).
			if decides {
				r.ownerStop(ctx, triaged.fixable(v))
				return sessionID, false
			}
			return sessionID, true
		}
		r.afterStage(ctx, "review_first")
		if r.pr.gone {
			return sessionID, false
		}
		if r.stopNow() {
			// The time half again, before the fix this round would be followed
			// by: a fix bought here is one the next round would review, and the
			// stop says the loop starts neither.
			return r.firstLineStop(sessionID)
		}
		var more bool
		if sessionID, more = r.fix(ctx, triaged.fixable(v), sessionID); !more {
			return sessionID, false
		}
	}
	if r.endsThePlan(recipe.StepFirstLine) {
		// The rounds half: the cheap loop is the plan's last step — no level
		// above it is on, so nothing follows it — every round it was given has
		// run and none of them shipped, so the mode's review rounds are spent
		// and finalize decides on the last one (item 1's rounds half of the
		// stop — the same assignment seniorLoop makes). A bounce is not this:
		// the plan carries the level above it, so the plan's last step is not
		// this one.
		r.stopAt = runstore.StopRoundsSpent
	}
	return sessionID, true
}

// firstLineStop ends the cheap loop at the stop rule's time half (item 2),
// through timeStop, which leaves the round readiness reads where readiness
// reads it.
func (r *run) firstLineStop(sessionID string) (string, bool) {
	r.timeStop()
	return sessionID, false
}

// timeStop ends the run's review loop at the stop rule's time half and leaves
// the round readiness reads where readiness reads it.
//
// The stop ends the whole loop, not only the level it is asked in, so where no
// outer level has reviewed yet the round finalize decides on is the cheap
// loop's — level 1's. lastSenior is the field every reader of that round goes
// through (findingsPolicy and the two record blocks), and where the cheap loop
// decides readiness itself it writes lastSenior already; this is the other
// case, the level the stop cut before it could start. Without it the policy is
// built from the empty round lastSenior still holds and the run ends a draft on
// findings no level recorded, which is the strictness the ruling of 2026-11-08
// forbids: the same run with the outer level configured off would be ready.
//
// Every act on stopNow's answer goes through here, wherever the loop asked it:
// the cheap loop's own two sites (firstLineStop) and the round an outer level
// would have started but for the clock — its loop's top, and the fix it would
// have bought. The hand-over is guarded rather than asked per site because it
// is the same question at all of them and only one answer can be right: an
// outer loop's own sites have recorded that level's round already, so
// outerLevelReviewed is true and lastSenior holds it, and the cheap round is
// the hand-over exactly where no outer round exists (the top of the first
// round an enabled outer level never got to start).
func (r *run) timeStop() {
	if !r.outerLevelReviewed() {
		r.lastSenior = r.firstLineLast
	}
	r.stopAt = runstore.StopTimeThreshold
}

// outerLevelReviewed reports whether an enabled level above the cheap one has
// left a round in the record: where none has, level 1's round is the one
// readiness reads (decidingReview), and the stop hands it to lastSenior.
func (r *run) outerLevelReviewed() bool {
	for _, l := range []policy.Level{policy.LevelL2, policy.LevelL3} {
		if levelOn(r.levels, l) && lastRoundOf(r.rec.Reviews, l) != nil {
			return true
		}
	}
	return false
}

// seniorReview is the last review the readiness rule reads: the latest
// senior one, never a first-line review (a run that ended after only the
// first line has none, so it is not ready).
func seniorReview(rs []runstore.ReviewSummary) *runstore.ReviewSummary {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i].Tier != runstore.TierFirst {
			return &rs[i]
		}
	}
	return nil
}

// decidingRound is the review of one round number that decided: the last
// review carrying that number that is not the cheap loop's, and the last cheap
// one where every review of that number is the cheap loop's. It answers for a
// reader that has the record alone and a round the run named — the accepted
// block's own round (runstore.AcceptedFindings.Round) and the round a findings
// policy was split from (FindingsPolicy.Round) — which is why the round comes
// in and the review is not simply the last one written.
//
// The tier is what tells the two apart because the record carries nothing else
// that does: the levels number their rounds from 1 of their own, so a cheap
// round and an outer one can carry the same number (a bounce's cheap loop after
// level 2's round 2), and only the deciding one is a round the stop can have
// accepted or the policy read. Where no outer level left a round at all — the
// stop that ended the run before level 2 could start, which is the case this
// exists for — the cheap round is the deciding one and the only review carrying
// that number.
//
// Its readers are the record's two: the report's accepted section
// (report.go toleratedSection) and the pull request's review line
// (prflow.go reviewsPart), both of which have the record and not the run. A run
// reads the same round through timeStop's lastSenior and decidingReview.
func decidingRound(rs []runstore.ReviewSummary, round int) *runstore.ReviewSummary {
	var cheap, deciding *runstore.ReviewSummary
	for i := range rs {
		if rs[i].Round != round {
			continue
		}
		if rs[i].Tier == runstore.TierFirst {
			cheap = &rs[i]
			continue
		}
		deciding = &rs[i]
	}
	if deciding != nil {
		return deciding
	}
	return cheap
}

// recoveredError is an agent error stage left to its caller, having
// recorded nothing about it (stageOpts.Recoverable).
type recoveredError struct{ err error }

func (e recoveredError) Error() string { return e.err.Error() }
func (e recoveredError) Unwrap() error { return e.err }

// skippedError is a failed stage the caller skips (stageOpts.Skippable):
// stage recorded no failure for it.
type skippedError struct{ err error }

func (e skippedError) Error() string { return e.err.Error() }
func (e skippedError) Unwrap() error { return e.err }

// transientError is a stage attempt that ended on the model's stream being
// closed before its response finished (transientStageError), which stage's
// own loop answers by running the stage once more. The attempt it describes
// failed and nothing is recorded about it: no failure reason, no log tail.
// Its message is the runner's own sentence about the stream, which names no
// stage and quotes nothing the agent or an upstream wrote, because the only
// reader it ever has is a log line or a test.
type transientError struct{ err error }

func (e *transientError) Error() string { return e.err.Error() }
func (e *transientError) Unwrap() error { return e.err }

// stageOpts adjust how stage treats the agent's error.
type stageOpts struct {
	// Skippable marks a stage the run does without: when the agent fails
	// or reports an error (not a halt, a cancel, an exhausted time budget
	// or a violation), stage records no failure and returns a
	// skippedError.
	Skippable bool
	// Recoverable, when set, picks the agent errors the caller handles
	// itself: stage records nothing about them (no failure reason, no
	// log tail) and returns them.
	Recoverable func(error) bool
	// RetryTransient, when set, lets stageOnce answer an attempt that ended
	// on a closed model stream with a transientError instead of a failure,
	// so stage's own loop can run the stage once more (transientStageError).
	// The caller — stage, and only stage — owns whether a retry is still
	// available at all: the failure and its log tail are recorded by the
	// attempt that has none left, which is why this is a flag the caller
	// sets per attempt and not a decision stageOnce makes on its own.
	RetryTransient bool
	// Dir is the working directory the stage's agent runs in, "" for the
	// run's own checkout — which is every stage but three. The triage judge
	// runs in a directory of its own that holds nothing of the run
	// (triage_stage.go): the brief is text, and a stage with the artifact
	// under review in reach is what the empty tool list and the empty
	// setting sources are there to prevent (F25). The diagnose stage runs in
	// the source tree the job fetched for it (diagnose.go): that tree is what
	// it reads, and the run's own checkout holds the repository the failed
	// command ran in, which is not what a diagnosis of Fugaro reads.
	Dir string
	// Ordinal is which of the run's triage rounds this stage's call serves: the
	// triage stage is the one today, and it reaches the record on each of the
	// stage's attempt rows so that the report pairs a row with its round's
	// failure by a key and not by position (runstore.StageTiming.Ordinal,
	// D1846). It is the row's key where Round and Level are not: a level numbers
	// its own rounds from 1 and a bounce starts that numbering again (D727,
	// D1847), so the pair repeats where this does not. 0 for every stage that is
	// not tied to a round.
	Ordinal int
	// Round is the review round this stage's call serves, and Level is the
	// level that round belongs to; both are set wherever Ordinal is. They say
	// which review round a row is for a reader, and not which triage round.
	Round int
	Level policy.Level
	// Yield marks a coder stage — a first run's implement, a follow-up's
	// implement, a fix (rule 1) — as one a `now` or `wrap_up` message may
	// stop mid-stage and resume (yield.go, rules 2 and 3). It carries how
	// the turn that resumes is prompted. Every other stage leaves it nil
	// and is therefore never run with a yield request at all.
	Yield *yieldOpts
	// The three fields below are the yield's own, set by stage for each
	// attempt of a coder stage and left zero everywhere else.
	//
	// YieldAsk is the ask the attempt's segment is stopped by: the message
	// watch closes it when a flagged message reaches the run's queue, and a
	// wrap-up turn's own bound closes it too.
	YieldAsk <-chan struct{}
	// YieldBound is how long that segment may then wait for a quiet point
	// before the agent stops it where it stands (rule 2's ten minutes, or
	// none at all on a wrap-up turn, whose own bound is the whole of its
	// clock — rule 3).
	YieldBound time.Duration
	// BudgetUSD, when non-nil, is what is left of the stage's model budget:
	// a segment resumed after a stop gets the stage's remainder and not a
	// second agent.max_budget_usd (rule 2).
	BudgetUSD *float64
	// Bounds, when non-nil, carries the stage's own clock from its first
	// attempt to the ones that resume it: a resume does not restart the
	// stage's deadline or its governance.stage_timeout (rule 2).
	Bounds *stageBounds
}

// transientRetries is the run's own bound on the retry a closed model stream
// earns (issue #1827), with the retry a stage's loop gives itself
// (stage's own `retried`). One, in both scopes: a stage is never run a third
// time, and the run as a whole retries one stage attempt and no more.
//
// One is the whole point of the bound rather than a budget: a stream closed
// before its response finished is a fault somewhere between the run and the
// model, and a run that has already seen one, and sees another, is a run
// whose connection is broken — running every stage twice would double what
// the run costs and how long it takes, under caps that were sized for one
// pass. The reported cases (issue #1827) are each a single stage lost at the
// end of a run, which one retry saves.
const transientRetries = 1

// stage runs one agent stage and reports whether the loop may continue,
// with the agent's error. The error is only for the caller to inspect: a
// failure is already recorded, unless it is a recoveredError.
//
// It is stageOnce in a loop, because of the credentials cascade (C1.17,
// D138): when the service answers its typed `exhausted_until` while a stage
// runs, that stage did not fail — the runner waits for the reset the answer
// names, inside the job's own timeout, and runs the very same stage again on
// the session it had started, with --resume. The stage's own session, not
// the run's: a review runs in a session of its own, and a wait during one
// resumes that one.
//
// The loop's second reason is the account's own subscription allowance (A7b,
// D874): a stage that ended on it did not fail either, and the attempt that
// follows is the same stage again — on the walk's next account, in a session
// of its own, and with nothing to wait for, because no service answered.
//
// The cascade's wait is bounded (maxCredentialResumes): each wait is bounded by
// waitForCredential's own check against the job's remaining time, but a
// reset that has already passed resumes the stage at once, and a service
// that kept answering that way would run the stage again and again with no
// wait between. The bound ends the run named (HaltNoCredential) instead.
//
// The loop's third reason is a model stream closed before its response
// finished (issue #1827, transientStageError): the attempt failed on the
// connection and not on the work, so the stage is run once more, on the
// session it already had, and everything it committed in the checkout is
// kept. It is bounded on both sides — one retry a stage, one a run
// (transientRetries) — and the attempt that finds the bound spent is the one
// that records the failure, with the agent's own words for it.
func (r *run) stage(ctx context.Context, name string, req agent.Request, opts stageOpts) (agent.Result, bool, error) {
	// resumes is how many times this stage has already been resumed on an
	// exhausted answer, this one included.
	resumes := 0
	// retried is whether this stage has already spent its one retry of a
	// transient stream failure (transientStageError). It is the loop's own
	// counter and not a field on the run: the bound is one per stage, and a
	// stage that is re-entered later — a second fix round, an adversarial
	// round of its own — is a stage of its own with its own one retry, under
	// the run's own ceiling the same way.
	retried := false
	// A coder stage runs under the message channel's stop-and-resume
	// (yield.go, rules 2 and 3): the watch that closes a segment's ask when a
	// flagged message reaches the run's queue, and what each stop cost the
	// stage it is resuming into. Bounds is filled by the first attempt, so
	// every resume runs under the clock the stage started with.
	var y *coderYield
	var ys *yieldStage
	if opts.Yield != nil {
		y = r.beginYield(name)
		defer y.stop()
		opts.Bounds = &stageBounds{}
		ys = &yieldStage{before: r.stageSpend()}
	}
	for {
		// The launcher's own pause, at this stage's boundary (yield.go): an ask
		// that arrived while a stage with no yield armed for it ran — a review,
		// a triage — is answered here, before this stage's prompt carries
		// anything, and never handed to an agent as ordinary text.
		if err := r.pauseAtStageBoundary(ctx); err != nil {
			return agent.Result{}, false, err
		}
		once := opts
		once.RetryTransient = !retried && r.transientRetryLeft()
		if y != nil {
			once.YieldAsk, once.YieldBound = y.segment(ys.wrapUp)
			once.BudgetUSD = ys.remaining
			if ys.forced {
				once.Recoverable = yieldRecoverable(opts.Recoverable)
			}
		}
		res, ok, err := r.stageOnce(ctx, name, req, once)
		if y != nil {
			y.endSegment()
		}
		// A forced stop may leave a session that cannot be resumed at all:
		// the agent was killed at its bound, on an unanswered tool call, and
		// the next turn finds no session to continue (rule 2's fallback). The
		// stage starts again from the repository, in a fresh session, with
		// the message and the instruction to read what is already there
		// first, and the record says why.
		var rec recoveredError
		if y != nil && ys.forced && errors.As(err, &rec) && errors.Is(err, agent.ErrNoSession) {
			ys.forced = false
			r.retagYield(ys.msgs, yieldSessionLost)
			req.Prompt = opts.Yield.Resume(r.resumeBlock(ys.msgs, ys.wrapUp, true))
			req.SessionID, req.Resume = agent.NewSessionID(), false
			continue
		}
		// The message's stop, and not a failure: the agent stopped itself
		// between two tool calls, the session is intact, and the segment just
		// ended is charged for what it spent before the stage carries on in
		// that same session with the message in its next prompt (D2945). It
		// is stage's own loop and not a second call to stage, so the attempt
		// counts against the run's caps and deadlines exactly as a transient
		// retry's does.
		if y != nil && err == nil && res.Yielded {
			next, done, yerr := r.yieldStopped(ctx, name, res, &req, opts, ys)
			if yerr != nil {
				// The launcher's own pause: the stage ends here and the run
				// suspends itself (yield.go, suspend.go), which is the ending
				// its record already carries.
				return res, false, yerr
			}
			if done {
				// Rule 3: the wrap-up turn ended, or reached its own bound,
				// and the coder stage ends here as succeeded (D2946). The
				// run carries on to its reviews and its finalize on whatever
				// the turn committed.
				return res, true, nil
			}
			req = next
			continue
		}
		// The model's stream ended before it finished, and nothing about
		// the work did: the stage is run once more, in the session it
		// already had, so the conversation and everything it committed are
		// kept. The retry is a whole stage — its own session turn, its own
		// gateway stage, its own place under the run's caps and deadlines —
		// and the attempt that just ended is charged for what it spent like
		// any other: the gateway settles its calls and the time budget it
		// ran inside does not come back.
		var tr *transientError
		if errors.As(err, &tr) {
			retried = true
			// The ended attempt's tokens go on the run's total here, before
			// the retry: the caller's own countTokens only ever sees the
			// last attempt of this stage (countTokens, halt.go), so without
			// this a run could spend two attempts a stage and count one
			// against its token cap.
			r.countTokens(res)
			r.noteTransientRetry(ctx, name)
			session := res.SessionID
			if !agent.ValidSessionID(session) {
				session = req.SessionID
			}
			req.SessionID, req.Resume = session, true
			continue
		}
		// The account's own subscription allowance ended this attempt (A7b,
		// spec §11.3). Nothing is waited for -- no service answered, and the
		// allowance's own reset is hours away -- so the stage's next attempt
		// follows at once, on the account the walk has moved to, which is what
		// stageOnce's own stage-start check chooses.
		//
		// It is a fresh attempt and not a resumed one: the attempt that ended
		// was another account's, and a session resumed across accounts would
		// carry one account's conversation into another account's attempt --
		// the shape §11.3's "never mid-stage" rule keeps out of the record.
		// No bound of its own is needed either, unlike the resume loop below:
		// each pass advances the walk by one account, and the stage's
		// stage-start check stops it once the stage's own list is exhausted.
		var limited *accountLimitedError
		if errors.As(err, &limited) {
			// The attempt that ended spent what it spent, for the reason the
			// wait below counts its own: the caller's countTokens only ever
			// sees the last attempt of this stage.
			r.countTokens(res)
			req.SessionID, req.Resume = agent.NewSessionID(), false
			continue
		}
		var un *unreachableError
		if errors.As(err, &un) {
			// The credentials service could not be reached at all (D2983):
			// the stage in flight ended -- it did not fail -- and the run waits
			// for the service until the instant the gateway's own bound names,
			// then resumes the stage's session. The attempt that ended spent
			// what it spent, for the reason the exhausted branch below counts
			// its own (countTokens, halt.go).
			//
			// No cap of its own, unlike the exhausted branch: the bound is the
			// gateway's and it halts the run, naming the service, on the first
			// call that meets the spent bound -- so the wait below ends at the
			// bound, and the call the resumed stage makes either reaches the
			// service or ends the run. maxCredentialResumes is not it: an
			// outage is not a credential the run could switch to, and a run
			// stopped with a credential's reason would send its operator to
			// 'fugaro accounts ls'.
			r.countTokens(res)
			session := res.SessionID
			if !agent.ValidSessionID(session) {
				session = req.SessionID
			}
			if werr := r.waitForService(ctx, name, un.Service, un.Until); werr != nil {
				return res, false, werr
			}
			r.d.Log.Info("the wait for the credentials service is over; resuming the stage",
				"stage", name, "service", un.Service, "session", session)
			req.SessionID, req.Resume = session, true
			continue
		}
		var ex *exhaustedError
		if !errors.As(err, &ex) {
			return res, ok, err
		}
		// The attempt that the exhausted answer ended spent what it spent,
		// and it is a whole agent process: its tokens go on the run's total
		// here, before the wait, because the caller's own countTokens only
		// ever sees the last attempt of this stage (countTokens, halt.go).
		// Without this a run could spend maxCredentialResumes attempts a
		// stage and have the ceiling count one.
		r.countTokens(res)
		// The session the ended stage ran in: what its result reported (the
		// result event's ID, else its init event's, so a stage killed before
		// its result still names it), or the one it was asked for when it
		// reported none — that one is the runner's own fresh ID, and its file
		// exists from the moment the agent started. Read here rather than at
		// the wait below because the pause records it (suspend.go).
		session := res.SessionID
		if !agent.ValidSessionID(session) {
			session = req.SessionID
		}
		// The action the service decided decides what the run does about this
		// answer (R19): a halt ends the run here, a pause suspends it, and only
		// the wait goes on to the bound below and the wait itself, which is the
		// one a run could repeat.
		if herr := r.followExhaustedAnswer(ctx, name, session, *ex); herr != nil {
			return res, false, herr
		}
		if resumes++; resumes > maxCredentialResumes {
			return res, false, r.haltNoCredential(fmt.Sprintf(
				"the credential service answered that no credential was usable %d times while stage %s ran, the last until %s; the run stopped rather than resume the stage again (see 'fugaro accounts ls' for the accounts' states)",
				resumes, name, ex.Until.UTC().Format(time.RFC3339)))
		}
		if werr := r.waitForCredential(ctx, name, *ex); werr != nil {
			return res, false, werr
		}
		r.d.Log.Info("the credential wait is over; resuming the stage", "stage", name, "session", session, "resume", resumes)
		// The resumed stage is the same stage, on the same session. A
		// further exhausted answer during it waits again, within the same
		// bound.
		req.SessionID, req.Resume = session, true
	}
}

// maxCredentialResumes bounds one stage's resume loop (C1.17). The reset an
// exhausted answer names is normally in the future, and the wait for it is
// the whole of the runner's reaction; but an answer naming an instant that
// has already passed resumes the stage at once, so a service that kept
// answering that way — a stale mark, a reset that keeps moving back — would
// run the stage again and again with no wait between, each attempt a whole
// agent process. Three is more than the cascade needs: the service's answer
// is already the wait-or-switch decision, and one wait covers every account
// that is exhausted at that instant. A fourth answer ends the run named.
const maxCredentialResumes = 3

// stageTimeout is a stage's own wall-clock ceiling (T7.6), asked of the stage
// hook: the tripwires move to ee/governance with the block they read, and the
// stage's own bound is the first of them (R2, §5.3). The core default, and
// what the value means, is stageTimeoutOf in governance_hook.go.
func (r *run) stageTimeout(stage string) time.Duration {
	return stageHook().Timeout(r.stageView(stage))
}

// stageTimeoutKey is the policy key a stage's own governance.stage_timeout is
// read and recorded under (policy.KeyStageTimeout*, the spelling the merge's
// sources and a dropped value's key both use). It is the one stage-to-key
// mapping stageTimeout and noteStageTimeoutClamped are read through, so the
// bound a stage is given and the key its record names cannot disagree. A stage
// governance bounds none of answers "" (T7.1: an artifact run's plan and
// render steps).
func stageTimeoutKey(stage string) string {
	switch {
	case stage == "implement":
		return policy.KeyStageTimeoutImplement
	case config.IsReviewStage(stage):
		return policy.KeyStageTimeoutReview
	case stage == "fix":
		return policy.KeyStageTimeoutFix
	}
	return ""
}

// noteStageTimeoutClamped records and warns about a stage's own
// governance.stage_timeout that the run does not apply: the run's own
// timeouts.stage bounds the stage at least as tightly, so the stage's own
// bound is dropped rather than given a deadline of its own (stageOnce makes
// that comparison; this is only what the drop is recorded as).
//
// Dropping it in silence was the finding this answers. An operator who writes
// stage_timeout: { implement: 1h } under a run whose timeouts.stage is 40m has
// asked for a bound no run of that repository applies, and neither the log nor
// result.json said so. The entry is one of policy.ignored, so the report's
// policy line and the digest carry it the way they carry a value of
// fugaro.yaml that a stricter layer dropped.
//
// Source is the layer the run's own timeouts.stage came from, which is the
// bound actually in force: the project layer's governance (the ceiling) when
// its template set it, the branch when either file set it, and the branch as
// well when neither did — workflows.*.timeouts.stage is InTemplate | InRepo, so
// the common case, Fugaro's own 40m default, has no layer that set it and is
// recorded as the branch's, the layer the run's file would have said it in.
// Value is the bound the layer in From asked for. From is the layer the
// stage_timeout key itself came from,
// which for a governance key is the project layer's ceiling or one of the two
// files, so result.schema.json's `from` carries "ceiling" as well; the two are
// different layers, and the warning spells them as recordPolicy does
// ("from" the asking layer, "limit_from" the one that set what is in force).
//
// A stage whose bound is dropped more than once — review repeats, and a
// resumed stage runs again — is recorded and warned about once: the entry is
// keyed by the key and the value, which are the same every time.
func (r *run) noteStageTimeoutClamped(stage string, own time.Duration) {
	key := stageTimeoutKey(stage)
	if key == "" {
		return
	}
	from := r.policy.Sources[key]
	if from == "" {
		from = policy.SourceBranch
	}
	source := policy.SourceBranch
	if r.cfgRes != nil && config.IsLayerSource(r.cfgRes.SourceOf("workflows."+r.rec.Workflow+".timeouts.stage")) {
		source = policy.SourceCeiling
	}
	ig := runstore.PolicyIgnored{Key: key, Value: own.String(), Effective: r.budget.Stage.String(),
		Source: source, From: from, Clamped: true}
	r.mu.Lock()
	if r.rec.Policy == nil {
		r.rec.Policy = &runstore.PolicyRecord{}
	}
	for _, e := range r.rec.Policy.Ignored {
		if e.Key == ig.Key && e.Value == ig.Value {
			r.mu.Unlock()
			return
		}
	}
	r.rec.Policy.Ignored = append(r.rec.Policy.Ignored, ig)
	r.mu.Unlock()
	r.d.Log.Warn("policy: a stage timeout at or above the run's timeouts.stage was ignored",
		"key", PolicyKeyPath(key), "value", ig.Value, "effective", ig.Effective,
		"from", ig.From, "limit_from", ig.Source)
}

// checkInstalls is the check before an agent starts that what a job-start
// upgrade installed is still the file it verified.
func (r *run) checkInstalls() error {
	return cmp.Or(
		selfupgrade.Check(r.d.UpgradedDir, r.d.UpgradedSha, selfupgrade.BinaryName),
		selfupgrade.Check(r.d.ClaudeDir, r.d.ClaudeSum, selfupgrade.ClaudeName),
	)
}

// stageOnce is one attempt at a stage: the whole of what stage did before
// C1.17, including its own failure handling.
func (r *run) stageOnce(ctx context.Context, name string, req agent.Request, opts stageOpts) (agent.Result, bool, error) {
	if ctx.Err() != nil {
		r.failWithClass(clockClass(ctx, r.budget), r.stageReason(ctx, name, StageError(name, ctx, r.budget, ctx.Err())))
		if errors.Is(context.Cause(ctx), ErrCancelled) {
			r.markCancelled()
		}
		return agent.Result{}, false, ctx.Err()
	}
	// A kill switch or the grace may have halted the run between stages.
	if h := r.haltValue(); h != nil {
		r.save(ctx)
		return agent.Result{}, false, &HaltError{*h}
	}
	if r.stoppedForEnvironment() {
		return agent.Result{}, false, errEnvironment
	}
	// A run that upgraded itself re-checks the install before every stage:
	// the binary it re-exec'd is read-only, but the job runs as one non-root
	// user, which could plant a tool beside it for a later stage to find
	// (F33). The release's own Claude Code, which exec installed before the
	// run started, is checked the same way.
	if err := r.checkInstalls(); err != nil {
		r.fail("stage " + name + ": " + err.Error())
		return agent.Result{}, false, err
	}
	if r.budget.Exhausted() {
		r.failWithClass(failure.TimeBudgetExhausted, "time budget exhausted before stage "+name)
		return agent.Result{}, false, nil
	}
	// The stage's own account (accountchoice.go, D874): with the switch on
	// this is the walk's next account for the stage, and a stage this run's
	// own credential cannot serve is refused here rather than run as another
	// account.
	if reason := r.checkStageAccount(ctx, name); reason != "" {
		r.fail("stage " + name + ": " + reason)
		return agent.Result{}, false, errors.New(reason)
	}
	// The stage's own credential or pool (poolchoice.go, MC5): the craft this
	// stage's calls go out on, the pool member that serves it, and a stage
	// whose pool serves nothing yet or names a member this job does not hold
	// refused here rather than run as another credential. The member is the one
	// the run's own route for the stage's model already carries; the check
	// decides whether the pool lets it serve at all.
	if _, reason := r.checkStagePool(ctx, name); reason != "" {
		r.fail("stage " + name + ": " + reason)
		return agent.Result{}, false, errors.New(reason)
	}
	if err := r.unfencedRefusal(name); err != nil {
		r.fail(err.Error())
		return agent.Result{}, false, err
	}
	// With the gateway on, nothing the agent or the repository wrote since
	// the last stage may send Claude Code around it.
	if r.gatewayOn() {
		if reason := r.checkSettingsRouting(); reason != "" {
			r.fail("stage " + name + ": " + reason)
			return agent.Result{}, false, errors.New(reason)
		}
	}
	pins, effErr := r.applyStageEffort(name, r.stagePins(name))
	if effErr == nil {
		r.recordStageEffort(name)
		r.recordStageMaxOutput(name)
	}
	if effErr != nil {
		// The resolver refuses an effort outside the closed set (L3.1), so this
		// is a value that reached the run some other way: the stage is not run
		// with an effort Claude Code would drop in silence.
		r.fail("stage " + name + ": " + effErr.Error())
		return agent.Result{}, false, effErr
	}
	if err := r.writeManagedSettings(name, pins); err != nil {
		r.fail("stage " + name + ": " + err.Error())
		return agent.Result{}, false, err
	}
	r.stageN[name]++
	n := r.stageN[name]
	started := r.d.Now()
	r.rec.Stage = name
	r.save(ctx)
	log := r.d.Log.With("stage", name)
	// Refresh before the stage's environment is built, so the agent is handed
	// the new token (the environment is a copy of the run's own), and before
	// the redactors below are built, so they know it. Bounded on its own: a
	// slow or hanging provider call must not eat into the stage's own budget.
	authCtx, cancelAuth := context.WithTimeout(ctx, authRefreshTimeout)
	err := r.refreshGitAuth(authCtx, authValidity(r.budget.Stage+gitAuthSlack))
	cancelAuth()
	if err != nil {
		r.warnAuthRefresh(err)
	}
	// Before the stage's transcript is read at all: a stage the run's account
	// serves is refused here when the run holds no token for it, and the
	// refusal is one of the run's own errors, redacted like any other.
	stageEnv, envErr := r.stageEnv(name, pins)
	if envErr != nil {
		var class failure.Class
		if errors.Is(envErr, agent.ErrNoClaudeToken) {
			class = failure.NoClaudeToken
		}
		r.failWithClass(class, "stage "+name+": "+envErr.Error())
		return agent.Result{}, false, envErr
	}
	log.Info("stage started", "n", n)
	if r.follow != nil && r.spec.PR != 0 && !r.rebase && n == 1 && len(r.stageN) == 1 {
		// Not at bootstrap: a refused follow-up, a failed preflight and a
		// release still pending leave the pull request as it was, and so may a
		// rebase run even after this stage.
		r.postBrief(ctx, gitprov.PR{Number: r.spec.PR, URL: r.follow.pr.URL})
	}

	var transcript bytes.Buffer
	stderrTail := logtail.New(logtail.DefaultLines, logtail.DefaultLineBytes)
	transcriptTail := logtail.New(logtail.DefaultLines, logtail.DefaultLineBytes)
	// The relay logs the agent's events live (design §10). It sits behind
	// the transcript's redactor and redacts again after decoding. It logs
	// synchronously in the agent's stdout path on purpose, as the stderr
	// LineWriter does: a stalled log stalls the agent rather than dropping
	// events or buffering without bound.
	relay := agent.NewRelay(log, r.secretList())
	relay.Dir = r.d.WorkDir
	relay.OnTool = func(s string) {
		r.mu.Lock()
		sess := r.sess
		r.mu.Unlock()
		if sess != nil {
			sess.Update(func(e *budget.AgentEntry) { e.Action = s })
		}
	}
	tw := agent.NewRedactor(io.MultiWriter(&transcript, transcriptTail, relay), r.secretList())
	sw := agent.NewRedactor(io.MultiWriter(NewLineWriter(log, "agent"), stderrTail), r.secretList())
	req.Dir, req.Env, req.Transcript, req.Stderr = r.d.WorkDir, stageEnv, tw, sw
	if opts.Dir != "" {
		// The stage's own directory rather than the checkout: the stages that
		// ask for it are the two judges — internal/triage's (F25) and the merge
		// judge's (E6, mergejudge.go) — which must have nothing of the run in
		// reach. Everything the stage's own environment names — the state
		// directory, the home it runs with, the git credentials — is an
		// absolute path, so nothing else moves with the working directory.
		req.Dir = opts.Dir
	}
	req.Model, req.MaxBudgetUSD = r.stageModel(name), r.stageFlagUSD(name, opts)
	if opts.YieldAsk != nil {
		// The agent stops itself at its next quiet point when this closes
		// (RM3, internal/agent/quiet.go); the bound is how long it may wait
		// for one first, after which it stops where it stands instead.
		req.Yield = &agent.YieldRequest{Ask: opts.YieldAsk, Bound: opts.YieldBound}
	}

	deadlineCtx, cancelDeadline := opts.stageDeadline(ctx, r.budget)
	defer cancelDeadline()
	// The stage's own governance.stage_timeout, when the run resolved one: it
	// only ever shortens a stage, so a value at or above the run's own
	// timeouts.stage leaves that bound in charge and is dropped here rather
	// than given a deadline of its own — dropped loudly, on the run log and as
	// one key of result.json's policy.ignored, because a bound the operator
	// wrote and the run does not apply is exactly what ignoring it silently
	// means (noteStageTimeoutClamped). deadlineCtx stays the context that says
	// which of the two ended the stage (below): it is done only when the run's
	// own bound, or the finalize reserve under it, is what fired.
	//
	// ownCtx is built before the registry write below, so the deadline the
	// registry and the console show is the one the stage is actually under:
	// when a tighter stage_timeout applies, that is the stage's own bound, and
	// a registry naming the run's own later one would say the stage has time
	// it does not have.
	own := r.stageTimeout(name)
	r.noteIgnoredStageBound(name, own)
	ownCtx, cancelOwn := deadlineCtx, context.CancelFunc(func() {})
	if own > 0 && own < r.budget.Stage {
		// An attempt that resumes a stage a message stopped runs under that
		// stage's own bound and not a fresh one (rule 2).
		if b := opts.Bounds; b != nil && !b.own.IsZero() {
			ownCtx, cancelOwn = context.WithDeadline(deadlineCtx, b.own)
		} else {
			ownCtx, cancelOwn = context.WithTimeout(deadlineCtx, own)
		}
	} else {
		if own > 0 {
			r.noteStageTimeoutClamped(name, own)
		}
		own = 0
	}
	defer cancelOwn()
	if dl, ok := ownCtx.Deadline(); ok {
		r.beginBudgetStage(name, n, dl)
	}
	// The stage's own clock, kept for the attempts that resume it: this one
	// is the first, and what it runs under is what they run under (rule 2).
	if b := opts.Bounds; b != nil {
		if b.deadline.IsZero() {
			if dl, ok := deadlineCtx.Deadline(); ok {
				b.deadline = dl
			}
		}
		if b.own.IsZero() && own > 0 && own < r.budget.Stage {
			if dl, ok := ownCtx.Deadline(); ok {
				b.own = dl
			}
		}
	}
	// The halt's way to stop this stage: cancelling with the halt as the
	// cause, which StageError reads.
	stageCtx, cancelCause := context.WithCancelCause(ownCtx)
	// A stage the run's stage-scoped Claude OAuth account serves opens no stage
	// in the gateway and takes no figure of its own from it: its calls go
	// straight to Anthropic, so the gateway has nothing to admit, nothing to
	// refuse and nothing to report for it (docs/mixed-credentials/spec.md
	// §11, P11). Its account stage is cleared of the previous stage's report
	// for the same reason: nothing of this stage may be read from r.lastStage.
	direct := r.stageDirect(name)
	r.mu.Lock()
	r.haltStage = cancelCause
	extra := r.stageExtra
	if direct {
		extra, r.lastStage = nil, nil
	}
	early := r.halt
	r.mu.Unlock()
	if early != nil {
		// A halt recorded between the check above and now found no stage to
		// stop: stop this one before the agent starts.
		cancelCause(&HaltError{*early})
	}
	defer func() {
		r.mu.Lock()
		r.haltStage = nil
		r.mu.Unlock()
		cancelCause(nil)
	}()
	var watching sync.WaitGroup
	stopWatch := func() {}
	if r.gw != nil && !direct {
		r.beginGatewayStage(name)
		done := make(chan struct{})
		watching.Add(1)
		go func() { defer watching.Done(); r.watchHalt(stageCtx, done, name) }()
		if p := r.sidecarProc(); p != nil {
			// The sidecar is watched with the same shape and for the same
			// reason, and it can only be here with the gateway: a sidecar
			// that dies or stops answering under a stage must end that stage
			// rather than leave it waiting on a process that never will
			// (P8, P10).
			watching.Add(1)
			go func() { defer watching.Done(); r.watchSidecar(stageCtx, done, name, p) }()
		}
		stopWatch = sync.OnceFunc(func() { close(done); watching.Wait() })
	}
	// Checkpoints run only while the agent does: stopped (and waited for)
	// the moment it returns, and by the defer if it panics. The stop is
	// registered while it is live so a mid-stage governance halt can stop it
	// too, before it writes pull-request state of its own (governanceHalt).
	stopCheckpoints := r.startCheckpoints(stageCtx, name)
	r.setStageCkptStop(stopCheckpoints)
	defer func() {
		// Stopped first, and only then unregistered: on the panic path — the
		// only path where this defer runs with the poll still alive — a halt
		// on another goroutine must find the stop and wait on it rather than
		// read a nil and write the record while the poll's in-flight tick
		// still is. stop is idempotent, so the normal path, where the stop
		// above already ran it, is unaffected.
		stopCheckpoints()
		r.setStageCkptStop(nil)
	}()
	// Fenced here rather than where the request was built: every stage of
	// every kind reaches the agent through this call, and what runs under
	// the fence is the session whose tools execute repository code
	// (fence.go, agentFence).
	if f := r.agentFence(name); f != nil {
		req.Fence = f
	} else {
		r.warnAgentUnfenced(name)
	}
	// No stage starts an MCP server, the checkout's own .mcp.json included:
	// no fence holes and a reproducible run (D4541). Set here, where every
	// stage passes, so no request builder can forget it.
	req.StrictMCPConfig = true
	// The project's skills reach the coding stages only: a stage that loads
	// the checkout's own settings (no --setting-sources), and not the
	// artifact plan (R5, A4). Review mode, triage, the judge and diagnose set
	// their own sources.
	var skills []string
	if req.SettingSources == nil && name != "plan" {
		req.PluginDirs = r.pluginDirs
		skills = r.tellCraftSkills(name, &req)
	}
	stopVerify := r.serveVerify(stageCtx, name, &req)
	defer stopVerify()
	res, err := r.d.Agent.Run(stageCtx, req)
	stopVerify()
	// What ended the stage is what was already true when the agent returned:
	// the stage's own deadline is the one that fired, and not the run's own
	// bound — or the finalize reserve under it — whose context is the parent
	// and which is done too whenever one of those fired. Read straight away,
	// so an agent that returned a failure of its own a moment before its
	// stage ran out keeps that failure rather than being read as a stop. A
	// stage whose result arrived as its deadline did is not stopped either:
	// its work is done, the same way a result that races the run's own
	// timeouts.stage is a stage that succeeded.
	cutByOwn := errors.Is(stageCtx.Err(), context.DeadlineExceeded) && deadlineCtx.Err() == nil
	ownTimedOut := own > 0 && err != nil && cutByOwn
	stopCheckpoints()
	stopWatch()
	// An account stage has no gateway: its stage's own cost figure is its
	// notional spend, reported whatever became of the stage. A stage the run's
	// stage-scoped Claude OAuth account serves reports the same way though the
	// run's gateway is on, and it is the only stage of a gateway run that does
	// (P13).
	r.reportNotional(ctx, name, res)
	r.mu.Lock()
	sess := r.sess
	r.mu.Unlock()
	if sess != nil && err == nil {
		// Only a stage whose stream reached a result event has a real
		// token count: Usage/ModelUsage are set from that event alone, so
		// a killed, timed-out or crashed stage's res is a zero Result and
		// StageTokens() would be 0. Tokens is one key of the whole-entry
		// registry write, which a 0 (omitempty) would delete outright,
		// erasing the last completed stage's real total instead of simply
		// leaving it in place until a real completion overwrites it (the
		// same way beginBudgetStage leaves Tokens alone at stage start).
		tokens := res.StageTokens()
		sess.Update(func(e *budget.AgentEntry) { e.Tokens = tokens })
	}
	_ = tw.Flush()
	relay.Flush()
	_ = sw.Flush()
	if perr := r.d.Store.PutFile(context.WithoutCancel(ctx), fmt.Sprintf("transcripts/%s-%d.jsonl", name, n), transcript.Bytes(), "application/x-ndjson"); perr != nil {
		log.Warn("storing transcript failed", "err", perr)
	}
	// What the gateway saw comes first, whatever the agent reported.
	var violations []string
	if extra != nil {
		var gw int64
		violations, gw = extra(name)
		r.mu.Lock()
		r.gatewayTokens = gw
		r.mu.Unlock()
	}
	if r.gw != nil && !direct {
		r.recordGatewayStageCost(ctx, name, res.CostUSD, stageCtx.Err() != nil || r.haltValue() != nil)
	} else if direct {
		r.recordAccountStageCost(name, res.CostUSD)
	} else {
		r.rec.CostUSD += res.CostUSD
	}
	// The stage's own per-model tokens, which a run with no gateway has no
	// other account of (G1.2, F8): it ignores the report of a gateway run,
	// whose counts are the gateway's per-call sums.
	r.recordAgentModelTokens(res)
	r.updateCost()
	// The relay has seen the whole stream by now, so its counts of the
	// stage's sub-agent tool calls and of the most times one identical shell
	// command ran are final: the record carries them as the stage's agents
	// and repeats, for every credential (task-governance T1.3, T1.4).
	res.SubAgents = relay.SubAgents
	res.Repeats = relay.Repeats
	st := r.stageTiming(name, started, res.CostUSD, res.SubAgents, res.Repeats)
	st.Ordinal = opts.Ordinal
	st.Round = opts.Round
	st.Level = opts.Level
	st.PeakMemoryBytes = peakMemory()
	st.Skills = r.stageSkills(log, name, skills, req, res, relay)
	r.rec.Stages = append(r.rec.Stages, st)
	var errText any // the agent's error may carry a key an upstream echoed
	if err != nil {
		errText = r.redact(err.Error())
	}
	log.Info("stage finished", "n", n, "cost_usd", res.CostUSD, "err", errText)

	// A halt recorded first decides the stage, whatever the agent says:
	// is_error, any subtype (even success) or exit code, a kill by the
	// halt's own cancel included. No log tail: nothing failed.
	if h := r.haltValue(); h != nil {
		r.save(ctx)
		return res, false, &HaltError{*h}
	}
	// Ahead of the stage's own timeout, a pause and a skip: none of them may
	// keep a run going whose tests cannot pass here.
	if r.stoppedForEnvironment() {
		r.save(ctx)
		return res, false, errEnvironment
	}
	// A stage that reached its own governance.stage_timeout is a governance
	// stop, not a failed stage: the run halts with the checkpoint report the
	// other tripwires leave, and the detail is the runner's own word for the
	// bound that fired (T7.6, D329, G7). The run's own timeouts.stage is not
	// this — a stage that ends at that bound is the failure it has always
	// been — which is why own is zero unless it was the tighter of the two.
	//
	// It runs here, on the run goroutine and after the stage's spend and
	// history above are recorded, which is the ordering governanceHalt
	// requires of its caller. A cancel that landed first keeps the run
	// cancelled: governanceHalt then records nothing, and the stage fails the
	// way it would have without the timeout.
	//
	// What the ceiling leaves is the stage hook's to decide (governance_hook.go,
	// §5.3): its default is the halt above, and a build whose hook raises
	// nothing ignores the block the ceiling came from — the stage then falls
	// through and fails on the bound the run's own timeouts.stage set, which is
	// the stage hook's answer and not a refusal of the run (D522, G2).
	if ownTimedOut {
		if d := stageHook().TimedOut(r.stageView(name)); d.Halt {
			// The reason is the core's to write, so a hook that left one
			// outside the vocabulary governanceHalt records — and
			// haltReasonText has words for, in result.schema.json's enum —
			// fails the stage named instead of writing a halt nobody can read
			// back (D521, D529, governance_hook.go).
			if !governanceHaltReasons[d.Reason] {
				r.fail(fmt.Sprintf("stage %s: the stage hook left the halt reason %q, which is not a governance stop this runner can record", name, d.Reason))
				r.keepTail(fmt.Sprintf("%s-%d", name, n), stderrTail, transcriptTail)
				return res, false, fmt.Errorf("stage %s: unknown halt reason %q", name, d.Reason)
			}
			if r.governanceHalt(ctx, d.Reason, d.Detail) {
				if h := r.haltValue(); h != nil {
					return res, false, &HaltError{*h}
				}
			}
		}
	}
	// What the gateway saw a moment ago decides the stage before the
	// credential service's answer does: a call the gateway refused as a
	// violation — a model that is not pinned, a tool the policy forbids, a
	// request shape it will not forward — is a fact about what the agent
	// asked for, and a stage that is about to run again must not swallow it.
	// The stage fails, named, and the resume never happens (C1.17): the
	// refused call would simply be made again, and the record would lose the
	// reason the run is not to continue.
	if len(violations) > 0 {
		r.fail("stage " + name + ": " + violations[0])
		r.keepTail(fmt.Sprintf("%s-%d", name, n), stderrTail, transcriptTail)
		return res, false, fmt.Errorf("stage %s: %s", name, violations[0])
	}
	// The credential service's typed answer (C1.17) ended this stage: it did
	// not fail, and nothing is recorded about it — stage waits for the reset
	// it names and resumes it. It comes after the halt check (a halt recorded
	// first still decides) and after the violations above.
	//
	// A stage whose work was already done when the answer arrived is not
	// resumed: the answer ends a stage that the exhaustion stopped, and an
	// agent that exited with a result event and no error finished its work,
	// so throwing that away to run the same prompt again would spend a stage
	// on nothing. The answer changes nothing for it; the next stage gets its
	// own.
	var exhausted *exhaustedError
	if errors.As(context.Cause(stageCtx), &exhausted) && (err != nil || res.IsError) {
		// The answer ended this attempt, so the stage's next attempt is the
		// walk's next account (accountchoice.go, D874): nothing inside the
		// attempt that just ended moves it.
		r.noteStageExhausted(name)
		r.save(ctx)
		return res, false, exhausted
	}

	// A call that could not reach the credentials service at all ended this
	// stage (D2983), the way an exhausted answer does and with the same
	// reading: the stage did not fail, nothing is recorded about it, and stage
	// waits for the instant the answer names and resumes the stage's session.
	// It has no counterpart of noteStageExhausted above: which service the
	// call goes to is not a walk, and the call the resumed stage makes is
	// served by the same one.
	var unreachable *unreachableError
	if errors.As(context.Cause(stageCtx), &unreachable) && (err != nil || res.IsError) {
		r.save(ctx)
		return res, false, unreachable
	}

	// The message's stop, before everything below: the agent stopped itself
	// at a quiet point between two tool calls because the ask closed (rules 2
	// and 3), so this attempt did not fail and must not be read as one — not
	// as a recoverable error, not as a skipped stage, and above all not as
	// the ordinary failure the exit path would otherwise make of an attempt
	// whose process was told to stop. What it spent is recorded above, like
	// any attempt's; stage's own loop resumes it with the message.
	if res.Yielded && err == nil && stageCtx.Err() == nil {
		r.save(ctx)
		return res, false, nil
	}

	switch {
	case err != nil && opts.Recoverable != nil && stageCtx.Err() == nil && opts.Recoverable(err):
		r.save(ctx)
		return res, false, recoveredError{err}
	case err != nil && opts.Skippable && r.skippable(ctx, stageCtx):
		r.save(ctx)
		return res, false, skippedError{err}
	// The model's stream was closed before its response finished (issue
	// #1827): the attempt failed on the connection and not on the work, so
	// with a retry still available it is not a failed stage -- it is an
	// attempt stage's own loop runs again on the session it had, and nothing
	// is recorded about it: no failure reason, and no log tail, which would
	// otherwise be the tail of the one stage in this run that failed for a
	// reason that is not about the run.
	//
	// It comes after the two cases above, so an error the caller recovers
	// itself is still its own and a stage the run may do without is still
	// skipped when the agent failed outright; and before the ordinary failure
	// below, which is where an attempt with no retry left ends -- the second
	// closed stream in a row for one stage, or the first one in a run that
	// already spent its retry (transientRetries). That attempt records the
	// failure exactly as this stage always did, quoting the agent's own words
	// for it, so the reason a run ends on is unchanged.
	//
	// It is asked only of an attempt nothing else ended (stageCtx.Err, the
	// test the Recoverable case above makes): a stage its own clock stopped --
	// the run's timeouts.stage, or the run's own deadline under it -- is the
	// failure that clock is there to produce, whatever a stream did earlier in
	// the attempt. Retrying it would spend a second model call and a fresh
	// stage window on a run that is out of time, and would spend the run's one
	// retry so that a later, genuine cut stream is not retried at all. A
	// cancel reads the same way: the stage ends as the cancellation does.
	case opts.RetryTransient && stageCtx.Err() == nil && (err != nil || res.IsError) && r.transientStageError(res, err):
		return res, false, &transientError{errors.New("the model's stream was closed before the stage finished; the stage is run once more")}
	case err != nil:
		reason := r.stageReason(ctx, name, StageError(name, stageCtx, r.budget, err))
		if w := r.lastWaited(); w > 0 && r.gw != nil {
			reason += fmt.Sprintf(" (the budget gateway told the agent to retry %d call(s) with a 429 because calls in flight held the run's budget; the run cap may be too small for parallel work)", w)
		}
		class := clockClass(stageCtx, r.budget)
		if stageCtx.Err() == nil && errors.Is(err, agent.ErrKilled) {
			class = failure.Crash
		}
		r.failWithClass(class, reason)
		if errors.Is(context.Cause(stageCtx), ErrCancelled) {
			r.markCancelled()
		}
		r.keepTail(fmt.Sprintf("%s-%d", name, n), stderrTail, transcriptTail)
		return res, false, err
	case res.IsError && opts.Skippable && r.skippable(ctx, stageCtx):
		r.save(ctx)
		return res, false, skippedError{fmt.Errorf("the agent reported an error (%s)", res.Subtype)}
	// The account's own subscription allowance ended this attempt (A7b, spec
	// §11.3): the attempt was refused by the credential that served it and not
	// by anything about the work, so with the walk on it is not a failed stage
	// — it is the attempt the next account makes, and stage's own loop runs it
	// on the account the walk has moved to.
	//
	// It comes after the Skippable case above, so a stage the run may skip is
	// skipped exactly as it is today: §11.3 says a rate limit ends that attempt
	// "as it does today", and a skipped stage has no next attempt for the walk
	// to serve. It comes before the ordinary error below, which is what the same
	// text is whenever the walk does not apply: D875's explicit-only run keeps
	// B5's named reason, and so does any text the closed classifier does not
	// read as the account's own allowance.
	//
	// Nothing about the ended attempt is recorded. It did not fail, and a run
	// the walk can serve goes on, so a failure reason here would outlive the
	// failure. Why the stage moved is the line below and the failover line the
	// next attempt's stage-start check writes; the agent's own words stay in
	// the stage's transcript, where they already are.
	case r.accountEndedTheAttempt(res) && r.accountAuto(ctx):
		r.noteStageExhausted(name)
		// The account that served the attempt is the run's own credential's:
		// the walk serves a stage only as the account the run holds, so the
		// line and the record's own account cannot disagree.
		log.Info("the account's subscription usage limit ended this attempt, so the stage's next attempt is the walk's next account",
			"account", selectedName(r.spec.OAuthToken))
		r.save(ctx)
		return res, false, &accountLimitedError{}
	// A stage that reported an error carries its own words for it in the
	// result event's text, and its subtype says nothing: Claude Code reports
	// a refused API call as subtype "success". The reason therefore quotes
	// that text, and one stop gets a name of its own (stageErrorReason): the
	// OAuth account's subscription usage limit. The same text, folded the
	// same way, is what the record's class is read from (stageFailureClass),
	// so the reason and the class are written together and the class
	// describes the sentence the record carries.
	case res.IsError:
		r.failWithClass(r.stageFailureClass(r.modelAuth(), res), r.stageErrorReason(name, res))
		r.keepTail(fmt.Sprintf("%s-%d", name, n), stderrTail, transcriptTail)
		return res, false, nil
	}
	r.save(ctx)
	return res, true, nil
}

// stageErrorReason is the failure reason for a stage that reported an error
// result (is_error). The subtype does not describe such an error -- Claude
// Code reports a refused API call as subtype "success" with is_error set --
// so the reason quotes the event's own text, redacted, on one line and
// clipped: what the agent was told is the only thing that says why the call
// failed, and without it the record, the report and the draft pull request
// say nothing.
//
// The one error that gets a name of its own is the OAuth account's
// subscription usage limit (subscriptionUsageLimit): the allowance is the
// account's, shared with the owner's own use, and it resets on its own
// schedule, so the stage is not going to succeed by being run again on that
// account. It is the reason a run that cannot move records: the walk off,
// which is what D875 ships, or a stage the walk may not serve. With the walk
// on, the same classification ends the attempt instead and nothing about it is
// recorded (A7b, stageOnce's own case). A stage on an API key, a provider
// route or Vertex has no such allowance and keeps the reason above.
func (r *run) stageErrorReason(stage string, res agent.Result) string {
	what := "the agent reported an error"
	if res.Subtype != "" && res.Subtype != "success" {
		what += " (" + res.Subtype + ")"
	}
	if subscriptionUsageLimit(r.modelAuth(), res.Text) {
		what = "the OAuth account's subscription usage limit was reached, so the run stops here: " +
			"the account's allowance is shared with the owner's own Claude Code use and resets on its own schedule"
	}
	reason := "stage " + stage + ": " + what
	if text := r.stageErrorText(res.Text); text != "" {
		reason += ": " + text
	}
	return reason
}

// stageErrorText is a result event's text as a reason may carry it: the
// agent's own words, so redacted first, then put on one line (a reason is a
// sentence), then redacted again and clipped to one log line's length. Neither
// redaction is redundant: the first sees a multi-line secret's own lines where
// they are, before OneLine folds the text into one line, and the second
// catches a secret an upstream split with an escape sequence -- OneLine
// deletes the sequence, so the halves the first pass saw separately come back
// together inside the line the reason would carry. The stage's transcript
// holds the whole text either way.
func (r *run) stageErrorText(text string) string {
	return logtail.Clip(r.redact(safetext.OneLine(r.redact(text))), logtail.DefaultLineBytes)
}

// oauthLimitPhrases are what an OAuth account's spent subscription allowance
// is reported as, each matched as the shape it is rather than as English: the
// CLI's own sentence about the allowance, its newer wording, and the API error
// type a token past its allowance gets -- read inside the envelope that
// carries it, so that a type merely named in a result text (an echoed snippet,
// a "previous_error_type" field) is not taken for the refusal itself.
//
// The exact wording is Anthropic's and is unverified (named-oauth-tokens U4),
// so the match is deliberately narrow and leans the safe way. A "usage limit"
// with no more than that around it is a disk's or a container's as often as
// the account's, and a wall this cannot read only leaves the reason quoting the
// agent's own text -- which the skill's own loose "usage limit" match reads
// there anyway -- while naming an allowance a run never spent is a claim the
// reason has no business making.
//
// It is the claude-oauth row of exhaustionSignals (F5), which is where those
// shapes are recorded and where every other credential type's are: the name is
// kept because this is what the allowance's own readers cite, and it is a view
// of that one table rather than a second list to keep in step.
var oauthLimitPhrases = signalPhrases(config.CredentialTypeClaudeOAuth)

// subscriptionUsageLimit reports whether a stage's own text says it stopped on
// the OAuth account's subscription usage limit rather than on anything about
// the work. Only an OAuth run is asked: the phrases are the subscription's, and
// a run authenticated any other way holds no allowance of its own -- a cascade
// run's credential is the credentials service's, and a spent one there is the
// service's own answer to give (C1.17), not this text's.
func subscriptionUsageLimit(auth, text string) bool {
	if auth != "oauth" {
		return false
	}
	lower := strings.ToLower(text)
	for _, p := range oauthLimitPhrases {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}

// authRefusedPhrases are what a provider or a gateway that refused the run's
// credential is reported as, each matched as the shape it is rather than as
// English, the way oauthLimitPhrases is: the gateway's own sentence for a
// refusal it relayed from the provider (internal/gateway, providerError), and
// the API error type a failed authentication arrives under -- read inside the
// envelope that carries it, so that a type merely named in a result text (an
// echoed snippet, a "previous_error_type" field) is not taken for the refusal
// itself.
var authRefusedPhrases = []string{"the provider answered with status 403", `"error":{"type":"authentication_error"`}

// transportFailedPhrases are what a model stream or connection that ended
// before its response finished is reported as: Claude Code's own sentence
// (issue #1827), which is the phrase transientStagePhrases matches too.
//
// The two lists are separate lists on purpose, though today they hold one
// phrase in common: they answer different questions -- whether a stage may be
// run again, and which family the run's failure is counted in -- so a member
// added to one of them is not silently a member of the other.
var transportFailedPhrases = []string{"stream closed before completion"}

// stageFailureClass names the cause inside an is_error result. The text is
// model output, and it is read for one thing only: to pick a value of the
// closed vocabulary. The class is a value of the runner's own words, so no
// byte of the message reaches the record through it, and nothing in the runner
// branches on it -- it is written and reported, never acted on. The reason
// already quotes the text, redacted and on one line (stageErrorReason); the
// class adds no second copy for a secret to travel in.
//
// It reads the folded text the reason carries and for that reason: what the
// reason may hold is what may be matched, so a phrase cannot be recognised in
// a byte the run would not otherwise publish. A phrase table is the rule
// subscriptionUsageLimit already follows (oauthLimitPhrases): shapes are
// matched rather than English, and a text the table does not know is
// stage_error_unexplained -- counted rather than guessed at, which is the
// class the runs that ended this way after writing a normal final message
// take.
//
// The subtype is deliberately not read: Claude Code reports a refused API call
// as subtype "success". The OAuth account's spent subscription allowance stays
// stage_error_unexplained whatever its text says, because the class that stop
// deserves is O6's to answer and subscriptionUsageLimit is unchanged until it
// is; the auth is asked here so that the two answers cannot drift apart.
func (r *run) stageFailureClass(auth string, res agent.Result) failure.Class {
	text := strings.ToLower(r.stageErrorText(res.Text))
	if text == "" || subscriptionUsageLimit(auth, res.Text) {
		return failure.StageErrorUnexplained
	}
	for _, p := range authRefusedPhrases {
		if strings.Contains(text, p) {
			return failure.ProviderAuthRefused
		}
	}
	for _, p := range transportFailedPhrases {
		if strings.Contains(text, p) {
			return failure.TransportFailed
		}
	}
	return failure.StageErrorUnexplained
}

// transientStagePhrases are what a model stream closed before its response
// finished is reported as, each matched as the shape it is rather than as
// English: Claude Code's own sentence when the stream it was reading ended
// without the response's terminal event (issue #1827).
//
// The list is closed and deliberately has one member. A retry throws away a
// whole stage attempt -- its spend, and the minutes it took -- so the one
// thing it may be spent on is a failure that is not about the work at all: a
// text that says the connection ended, which the runner can neither fix nor
// attribute to what the agent did. Everything else a stage can end on is a
// reason to stop and not to re-run, whether it is about the work (a failed
// test, a refused edit), about the run's own money (a budget refusal, a run
// cap), about the credential (an OAuth allowance, an auth failure), or about
// the clock (a stage or run timeout). All of those fail the stage exactly as
// they did before this existed.
//
// The match is a substring of the lowercased text, as oauthLimitPhrases'
// is, and it is read from the agent's own result text and from the runner's
// error for it, so a stage that said this in either place is read the same.
var transientStagePhrases = []string{"stream closed before completion"}

// transientStageError reports whether an attempt ended on a model stream
// closed before its response finished. Two things, either of which is enough:
// the agent's own result text says so (or the runner's error for the attempt),
// or the attempt left no result text at all and the gateway recorded a
// streamed call of this stage whose response ended before its terminal event
// (gateway.StageReport.StreamsCut, issue #1827's diagnostics).
//
// The gateway's witness is the second half of the issue's own evidence: the
// stream closed between the provider and the gateway, and what the agent was
// told depends on where in the response it happened -- an agent whose stream
// ends before any text arrives may report an error with no words in it at
// all, and the only thing left to read is the exit that killed its process.
// It is asked only for a stage the gateway served: a stage the run's
// stage-scoped Claude OAuth account serves (docs/mixed-credentials/spec.md)
// forwards its calls itself, so there is no gateway to witness anything for
// it, and such a stage is retried on its text alone -- or not at all. That is
// the whole of the mixed-credential case here: no report of its own, no
// change to how its calls are made.
//
// The gateway's count is a fact about the stage, though, and the words are
// the attempt's own: a stage can lose one call's stream and still go on to
// fail for a reason of its own -- an auth error, a refused edit, a sub-agent's
// failing test -- and then the attempt's text is what ended it, so the count
// is not read at all. Reading it for any failed attempt that had a cut call
// anywhere in it would retry stages that failed for reasons about the work,
// which is the set this one member list exists to bound.
//
// It is only ever asked about an attempt that failed (stageOnce's transient
// case): a stage whose own result was a success is not retried because a
// sub-agent's call lost its stream, which is a fact the stage already
// handled.
func (r *run) transientStageError(res agent.Result, err error) bool {
	lower := strings.ToLower(res.Text)
	if err != nil {
		lower += "\n" + strings.ToLower(err.Error())
	}
	for _, p := range transientStagePhrases {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return res.Text == "" && r.stageStreamsCut() > 0
}

// stageStreamsCut is how many streamed calls of the gateway stage that just
// ended reached the agent without their terminal event, with the upstream's
// own end as the one that cut them: a stream the gateway cancelled or the
// agent stopped reading is not a lost answer. It is 0 for a run with no
// gateway, for a stage the gateway did not serve, and for every stage before
// this one -- the report it reads is the stage's own, replaced as each stage
// begins.
func (r *run) stageStreamsCut() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastStage == nil {
		return 0
	}
	return r.lastStage.StreamsCut
}

// transientRetryLeft reports whether the run may still spend its retry of a
// closed model stream (transientRetries). The record's own count is the
// run's: it is what makes the bound survive a stage that is re-entered later,
// and it is what the run reports as what it spent.
func (r *run) transientRetryLeft() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rec.Retries < transientRetries
}

// noteTransientRetry records and logs the one retry a stage gets for a
// closed model stream, before the attempt that spends it starts: the record's
// count is written and saved here, so a run that dies during the retry still
// reports having spent it, and the log line is what an operator reads to tell
// this apart from the stage failing on the work. It carries the stage's name
// and the run's count and nothing else -- no text from the agent, no model,
// no prompt, no credential.
func (r *run) noteTransientRetry(ctx context.Context, stage string) {
	r.mu.Lock()
	r.rec.Retries++
	n := r.rec.Retries
	r.mu.Unlock()
	r.d.Log.Warn("the model's stream was closed before the stage finished; running the stage once more in the session it already had",
		"stage", stage, "retries", n)
	r.save(ctx)
}

// skippable reports whether a failed Skippable stage may be skipped: the run
// itself is fine (not cancelled, out of time or without its compression
// sidecar) and only the stage failed.
// A halt is decided before this is asked.
func (r *run) skippable(ctx, stageCtx context.Context) bool {
	cause := context.Cause(stageCtx)
	return ctx.Err() == nil && !r.budget.Exhausted() && !errors.Is(cause, ErrCancelled) && !errors.Is(cause, errSidecarDead)
}

// stageReason turns an "interrupted" stage reason into the cancel's when
// the cancel marker is there: cancel --now writes the marker, then stops
// the execution, so the runner gets SIGTERM before its poll sees the marker.
// Any other reason, and the recorded status, are left as they are.
func (r *run) stageReason(ctx context.Context, name, reason string) string {
	if !strings.HasPrefix(reason, interruptedPrefix) {
		return reason
	}
	if by := r.cancelledBy(ctx); by != "" {
		return by + " during " + name
	}
	return reason
}

// cancelledBy is how the reason of a run a cancel stopped starts, or "" for a
// run nobody cancelled. The marker is read here, on a context a SIGTERM has not
// ended, because the watcher may not have seen it.
func (r *run) cancelledBy(ctx context.Context) string {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusCallTimeout)
	defer cancel()
	now, err := r.d.Store.CancelNowRequested(cctx)
	if err != nil {
		r.d.Log.Warn("reading the cancel marker failed; a cancel --now may be recorded as a plain one", "err", r.redact(err.Error()))
	}
	if now {
		return cancelNowPrefix
	}
	if marked, _ := r.d.Store.CancelRequested(cctx); marked || r.isCancelled() {
		return cancelPrefix
	}
	return ""
}

// keepTail remembers the failing stage's output for the draft PR (design
// §4.5): the end of its stderr, or of its transcript when stderr was empty.
// Both were redacted on the way in. Only the first failure is kept, as
// with fail.
func (r *run) keepTail(stage string, stderr, transcript *logtail.Writer) {
	if r.tail != nil {
		return
	}
	if lines := stderr.Lines(); len(lines) > 0 {
		r.tail = &LogTail{Source: "stage " + stage + ", stderr", Lines: lines}
	} else if lines := transcript.Lines(); len(lines) > 0 {
		r.tail = &LogTail{Source: "stage " + stage + ", transcript", Lines: lines}
	}
}

// noNetworkSignals are the name-resolution and connection failures a fenced
// verify's output shows when the fence's missing network is the cause
// (fence-egress R6). "Could not transfer artifact" is deliberately absent: a
// registry's 401 prints it, and a 401 is not a missing network.
var noNetworkSignals = []string{
	"Temporary failure in name resolution",
	"UnknownHostException",
	"ENOTFOUND",
	"EAI_AGAIN",
	"Could not resolve host",
	"Network is unreachable",
}

// The no-network hint texts (fence-egress R6, H1). Each names the one fix the
// run's own state leaves open, and none names the `warm` command, which does
// not exist yet on main.
const (
	// hintNoList: the job's catalog entry declares no egress list, so a fenced
	// command reaches nothing.
	hintNoList = "Fenced commands have no network: list the registry under the image's catalog egress."
	// hintNoEntry: the job has no catalog entry, so there is no list to add the
	// registry to.
	hintNoEntry = "Fenced commands have no network: this job has no catalog entry to list a registry under."
	// hintWithList: the entry declares a list, and the failing host is not on it.
	hintWithList = "Fenced commands reach only the image's catalog egress hosts: add the missing one there."
	// hintAddressRefused: a listed host resolved into a blocked address, so
	// adding it again would not help.
	hintAddressRefused = "A catalog egress host resolved to a blocked address: point it at a routable one."
)

// noNetworkHint is the line a fenced verify failure's tail carries when it
// looks like the fence's missing network (fence-egress R6, H1): "" for a
// local run, an ordinary failure, or a tail matching none of noNetworkSignals.
// Its text is chosen by whether the job has a catalog entry and an egress list,
// and whether the run's listener refused a listed host by address (D4065).
func (r *run) noNetworkHint(tail *LogTail) string {
	if tail == nil || !r.isolated() || !tailLooksLikeNoNetwork(tail.Lines) {
		return ""
	}
	if len(r.egressList) > 0 {
		if r.egress != nil && r.egress.refusedListedAddress() {
			return hintAddressRefused
		}
		return hintWithList
	}
	if r.egressEntry() == "" {
		return hintNoEntry
	}
	return hintNoList
}

// tailLooksLikeNoNetwork reports whether any tail line carries one of
// noNetworkSignals.
func tailLooksLikeNoNetwork(lines []string) bool {
	for _, l := range lines {
		for _, s := range noNetworkSignals {
			if strings.Contains(l, s) {
				return true
			}
		}
	}
	return false
}

// logHintOnce writes the no-network hint to the run's log one time, however
// many of the run's report sites call logTail (finalize and a follow-up each
// do).
func (r *run) logHintOnce(hint string) {
	if r.hintLogged {
		return
	}
	r.hintLogged = true
	r.d.Log.Warn(hint)
}

// logTail picks the log tail a draft PR carries: the failing stage's
// output if a stage failed, otherwise the output of the last verify run if
// that run failed. A ready PR carries none.
//
// The last run is the newest failed record that left output, which is usually
// the newest record but not after a rerun of the tests that failed in the one
// before it: a rerun is a handful of tests, and a repository whose rerun
// command prints nothing (the fixture's is the case in point) would leave the
// report with no tail at all where the whole selection's log is what a reader
// diagnosing the failure needs. The walk stops at the newest record that
// passed: everything older than it is stale.
func (r *run) logTail(ready bool, records []verify.Record) *LogTail {
	if ready {
		return nil
	}
	if r.tail != nil {
		return r.tail
	}
	for i := len(records) - 1; i >= 0; i-- {
		last := records[i]
		if last.Good() {
			return nil
		}
		text, err := verify.LogTail(r.d.StateDir, last.N)
		if err != nil {
			r.d.Log.Warn("reading the verify log tail failed", "n", last.N, "err", err)
			return nil
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		// Redact whole lines first, then clip them to the published width, so
		// a secret straddling the cut is never partly published.
		lines := strings.Split(r.redact(text), "\n")
		for j, l := range lines {
			lines[j] = logtail.Clip(l, logtail.DefaultLineBytes)
		}
		tail := &LogTail{Source: fmt.Sprintf("fugaro verify %s #%d", last.Kind, last.N), Lines: lines}
		if hint := r.noNetworkHint(tail); hint != "" {
			tail.Hint = hint
			r.logHintOnce(hint)
		}
		return tail
	}
	return nil
}

func (r *run) finalize(ctx context.Context) error {
	r.rec.Stage = "finalize"
	// Rule 5's last read, before anything else saves the record: a message
	// written after the final poll is recorded rather than lost, and every
	// message still pending becomes undelivered here, which is the only place
	// a run that ends without another coder stage can say so (D2944, F18).
	r.finalReadMessages(ctx)
	// The paths this run changed, recorded before anything else saves the
	// record, so every run that reaches finalize carries them — the ones
	// that end without a pull request included (design D27, V2.1.2).
	r.recordChangedFiles(ctx)
	r.save(ctx)
	if r.skipPR {
		// The check gate already ended the run (gate.go: endWithoutPR or
		// failInfra), status, outcome and the stored report all theirs:
		// there is nothing left to commit, push or open a pull request for.
		//
		// A challenger arm stands down here too, and before shadowFinalize:
		// the gate ends both arms of a pair the same way, so the two records
		// agree (D559). An arm finalized from a checkout no stage ran in
		// would turn a clean gate's succeeded/none into "the agent made no
		// commits" and mask the gate's own infra_error behind it.
		return nil
	}
	ctx = shareOriginTime(ctx)
	if r.shadow {
		// A challenger arm's finalize is its own (shadow.go,
		// shadowFinalize): the same record it would otherwise carry, and
		// nothing that reaches the developer — no push, no pull request, no
		// comment.
		return r.shadowFinalize(ctx)
	}
	// A stopped container has seconds, and this run pushes nothing.
	cancelNow := r.cancelNow(ctx)
	if cancelNow {
		giveUpOnOrigin(ctx)
	}
	// A report run's last word before anything is pushed: the files it commits
	// -- the digest step's generated reports (digest.go, T3.2's call, which
	// T3.3 fills) or the commit-reports step's stored ones (reports_commit.go,
	// periodic-reviews R9) -- are the runner's own, byte for byte. The commit it
	// put the branch back to is held to once more after the leftover commit
	// below, because that is the last moment before the push.
	step, err := r.deterministicFinalize(ctx)
	if err != nil {
		return err
	}
	base := r.cfg.Git.BaseBranch
	halt := r.haltValue()
	if halt != nil && r.isCancelled() {
		// haltNow and markCancelled exclude each other under the lock, so
		// this is a bug. The halt is kept.
		r.d.Log.Error("both a halt and a cancel were recorded; keeping the halt")
		if strictHaltCheck {
			panic("both a halt and a cancel were recorded")
		}
	}
	leftover := "fugaro: uncommitted work at finalize"
	if halt != nil {
		leftover = leftoverHaltMessage
	}
	// A build's artifact the run left in the tree is never this commit's
	// (stray.go): it is refused by name, and held out of the commit, so what
	// the branch carries is the run's work and no compiled file beside it. A
	// binary the run's own policy admits at that path and size is not one —
	// the check reads the policy the run resolved, and no file in the checkout
	// may widen it (D986) — so a task whose work is an asset ships it.
	//
	// The refusal is a failure and not a stop, like every other failure at this
	// point of a run: finalize carries on, and what a refused run leaves is the
	// same draft a failed run leaves — the work pushed, the pull request open,
	// the reason naming the file. That is what makes it actionable; a run that
	// returned here would put nothing on the branch and open nothing.
	strays, admitted, err := r.strayArtifacts(ctx)
	if err != nil {
		return fmt.Errorf("listing what the run left untracked: %w", err)
	}
	// And the other end of the same reading: a binary the run's own commits
	// added is in a commit, so the untracked listing above cannot see it and no
	// commit finalize makes would carry it (stray.go, spec.md §4.2, D997). Both
	// are answers of one predicate, and a run refused by both is refused once,
	// with both lists named.
	//
	// A reading that fails is one of those answers and not an error out of
	// finalize: a run whose own commits nothing read is refused rather than
	// passed — the check is the last thing between a payload and the branch —
	// and refusing it is not a stop, which is what the note above says of every
	// other refusal here. Returning the error instead would leave the person
	// with nothing at all: no branch, no pull request, and a run whose work the
	// agent did and nobody can see.
	added, committedAdmitted, err := r.committedBinaries(ctx)
	unread := ""
	if err != nil {
		unread = r.redact(err.Error())
		r.d.Log.Error("reading the run's own diff for binaries it added failed; the run is refused for it", "err", unread)
	}
	if len(strays) > 0 || len(added) > 0 || unread != "" {
		r.fail(strayRefusal(strays, added, unread))
	}
	// The other answer of the two readings: the binaries the run added at a
	// path the project's list admits, which the pull request's status section
	// names so a reader knows an unreadable file is in the diff (D993,
	// prflow.go's binariesPart). It is read here, where the two readings are,
	// and read once: the section is written later, and no part of it may go
	// looking through the run's diff of its own.
	r.binariesAdmitted = admittedBinaries(admitted, committedAdmitted)
	committed, err := r.repo.CommitAllExcept(ctx, leftover, strayPaths(strays))
	if err != nil {
		return fmt.Errorf("committing leftover work: %w", err)
	}
	// A report run's branch must still be the commit its own first step made,
	// and nothing committed on top of it: what finalize commits is what the pull
	// request carries (digest.go's deterministicRefuseChangedBranch).
	r.deterministicRefuseChangedBranch(ctx, step, committed)
	if r.follow == nil {
		// A follow-up's branch is already ahead of its base: when its
		// agent adds nothing, the report says so rather than an empty
		// commit. What is counted is the run's own commits — those after
		// the commit it was cut from that the base branch does not have —
		// not origin/<base>..HEAD: for a run cut from another ref (--ref
		// console) every one of that ref's commits is ahead of the base
		// branch, and "the agent made no commits" could never fire.
		ahead, err := r.runCommits(ctx)
		if err != nil {
			return fmt.Errorf("counting the run's own commits: %w", err)
		}
		if ahead == 0 {
			// The count is the runner's own — it read the branch — so the
			// class is known here and no other site can name it later
			// (design §3's no_commits, which cites this count).
			r.failWithClass(failure.NoCommits, "the agent made no commits")
			if err := r.repo.CommitEmpty(ctx, "fugaro: "+r.failure()); err != nil {
				return fmt.Errorf("recording an empty commit: %w", err)
			}
		}
	}
	if _, err := r.restoreReadonly(ctx); err != nil {
		return err
	}
	sha, err := r.repo.HeadSHA(ctx)
	if err != nil {
		return fmt.Errorf("reading head sha: %w", err)
	}
	// Read once more now that the run's own commits are final: work the
	// agent left uncommitted was just committed above, and those paths are
	// this run's too. A failed read keeps the set read at the top of
	// finalize, which is still this run's work.
	r.recordChangedFiles(ctx)
	// The escalation's own last look, and the only moment it can leave nothing
	// but a refusal: a file the agent wrote and never committed is invisible to
	// both of its seams, and the leftover commit above is what makes it this
	// run's work (security.go, D1509).
	r.escalateSecurityAtFinalize(ctx)
	// The run's own diff is now measured, which is D22's third moment: the
	// mode is resolved from it before Decide reads the run's gates, so the
	// value a later slice's rules act on is the one the run's whole diff
	// answered (rigor.go).
	r.finalizeRigor()
	// A promote run's own reading of its branch (LV7.1, D31): the area's items
	// as the run's first brief found them against the folder the run's own
	// commits left. It writes nothing — the agent closed what it paid down, in
	// its own commits — and the pull request's status section reports what it
	// read (promotePart, promote.go).
	r.readPromote(ctx)
	// Nothing is written after the commit the suite ran on. The run used to
	// file the findings it left open as backlog items here, which committed
	// after that suite run and was not verified: a test that pins a fact
	// about the tree — the repository's own census of docs/backlog/ is the
	// one that bit (docs/rigor-modes/reconciliation.md) — then fails on the
	// commit the run pushes, though it passed on the commit it tested. What
	// the run left open stays in the record (Reviews, Tolerated) and in the
	// pull request's status section instead (reviewsPart, report.go).
	decided := sha
	records, err := r.verifyRecords()
	if err != nil {
		return fmt.Errorf("reading verify records: %w", err)
	}
	// Stored in result.json and verify/<n>.json, like everything published.
	r.rec.HeadSHA, r.rec.Verify = sha, records
	if iv := r.rec.InheritedVerify; iv != nil {
		// Again: the run may have learned a secret since it inherited this.
		clean := *iv
		clean.RunID, clean.HeadSHA, clean.Flaky = r.redact(iv.RunID), r.redact(iv.HeadSHA), r.redactAll(iv.Flaky)
		r.rec.InheritedVerify = &clean
	}
	r.uploadVerifyRecords(ctx, records)
	// Both arms' patch objects (A2.1): the run's own tree diff, from the
	// commit it started at to the head it is about to push. sha is that head
	// — the leftover commit and the run's own commits are behind it — so the
	// champion's patch is the diff of the branch it publishes and the
	// challenger's is the diff it holds back.
	r.uploadPatch(ctx, sha)

	// The decisions the deciding round left go into the record before Decide
	// reads it: the loop stops on an all-owner round (ownerStop), and a round
	// that shipped with one or left it beside a fixable finding ends a draft
	// that waits on it just the same (OD1). A run that stopped for its own
	// reason records none (recordOwnerDecisions).
	r.recordOwnerDecisions(halt)
	pol := r.findingsPolicy()
	decidedRound := r.decidingReview()
	// The check gate's own account is refreshed before it is read: the commits
	// are all made by now, and a fix round's (or the leftover commit's) landed
	// on top of the autofix it was written on (LV5.1).
	if err := r.refreshGateHandBack(ctx); err != nil {
		r.d.Log.Warn("refreshing the check gate's hand-back failed; the account stays as the gate wrote it", "err", r.redact(err.Error()))
	}
	// What the level promised the reader and what the agent handed back, read
	// here so readiness reads the agent's own file rather than a second parse
	// of it (LV5.1).
	hb, fromAgent := r.handBack()
	// Readiness reads the runner's records, never the files: an agent can
	// write verify/<n>.json, and a run is ready only for a verify it ran itself
	// in this process (D3980, F14) or inherited from an earlier run (D5140).
	dec := Decide(r.trustedVerifyRecords(), decided, decidedRound, pol, r.rec.OwnerDecisions, hb, fromAgent, r.owesHandBack())
	// The run's own answer about the questions its agent asked (LV5.2): read off
	// the decision rather than the hand-back again, and written here and not by
	// the ending below, because it is a fact about what the run left open and
	// not a second word for why it stopped — a run that asked a question and
	// then failed for its own reason still asked it, and a follow-up can still
	// answer.
	r.rec.NeedsGuidance = dec.NeedsGuidance
	r.rec.Tolerated = r.toleratedRecord(pol, decidedRound)
	r.rec.Accepted = r.acceptedRecord(pol, decidedRound)
	// The cap's leftovers are filed beside them and before the body is built:
	// they are what the pull request's body and the report name as the
	// follow-ups the run left (T-TR8, T-TR9).
	r.recordUnfiled(ctx) // first, as the cap leaves an entry that is there alone
	r.recordCapDeferrals()
	// The open findings the run ended with, written beside the record for the
	// readers that judge a long run by them (findings.go, BF1). The three
	// blocks above are the record's account of the same round, and this is the
	// artifact those readers take instead of the record the run wrote itself.
	r.writeFindings(ctx)
	// The answer is replaced whole rather than having its sentence rewritten:
	// the one reason this fires on is Decide's own, and the kind it came with is
	// the one the replacement keeps (Decision, D995).
	if committed && dec.Reason == ReasonNoVerifiedTest {
		dec = blockedDecision("uncommitted changes were committed at finalize, after the last verified test run", dec.Class)
	}
	// A run whose own final verify never ran — the budget ran out before it, or
	// the process was cut short — is not ready however it ended, and its reason
	// says so rather than pointing at a test that never ran (R8, F27).
	if !r.finalVerifyRan && dec.Reason == ReasonNoVerifiedTest {
		dec = blockedDecision(ReasonNoFinalVerify, dec.Class)
	}
	// A run whose diff matched a security row and whose escalation was refused
	// is not ready, whatever Decide answered (D1509): the level the
	// classification required never ran, so the review the record shows did not
	// cover the change. It replaces the uncommitted case's sentence above when
	// both hold — a refusal found at finalize is found there because the run
	// committed work nobody reviewed, and the member's own `at` says so — and
	// the run's own failure still outranks it (the override below).
	dec = r.applySecurityRefusal(dec)
	dec = r.applyLostFailures(dec)
	// The reason, the class and the kind follow each other, and they are chosen
	// by this same three-way choice in the same place by the same lines (design
	// §4.2): the run's own first failure outranks what Decide read, a halt
	// outranks both, and each override hands over the sentence it just wrote
	// with the class and the kind that sentence carries. That is what keeps the
	// fields describing the status the record carries — unverified_final_commit
	// under a halt's reason would name a cause the record no longer holds, and a
	// run refused for a stage it never finished is `failed`, never the label a
	// run no review answered carries, however few rounds it got to.
	if fr := r.failure(); fr != "" {
		dec = blockedDecision(fr, r.failureClass())
	}
	if halt != nil {
		// Never ready, and the reason is the halt's, whatever failed first. The
		// owner-decision stop is the one halt that is not a limit the run
		// passed but a question it cannot answer, so its reason is the plain
		// sentence the record, the pull request's status block and the
		// launcher's refusal all print, and not the halt's own
		// "halted: <reason>: <detail>" spelling of it (OD1). The class is the
		// halt's own family either way: the sentence a reader sees changes with
		// the reason, and what the run stopped for does not.
		reason := (&HaltError{*halt}).Error()
		if halt.Reason == runstore.HaltOwnerDecision {
			reason = halt.Detail
		}
		dec = blockedDecision(reason, haltClass(halt.Reason))
	}
	ready, reason, class := dec.Ready, dec.Reason, dec.Class
	// The hold a change set puts on its members (D614, F15): a member run
	// never flips its own pull request ready, because the set's pull requests
	// go ready together and the step that flips them is the set's own (D3). It
	// is applied here — after every cause the run named for itself above, and
	// before the pull request is created or updated below — so the member's
	// pull request is opened, or kept, a draft, no reviewer is requested for
	// it (settlePR applies them to a ready pull request only), and the answer
	// the run earned becomes the verdict its member record carries for the set
	// to read rather than the outcome of its own pull request.
	//
	// A follow-up carries the same block as the run it continues (the launcher
	// writes it into the task), so the hold binds a follow-up too and no
	// `fugaro run --pr N` is a way around it (F15).
	held := false
	verdict := ""
	if r.spec.ChangeSet != nil && ready {
		held, verdict = true, runstore.VerdictShip
		ready, reason = false, changeSetHoldReason(r.spec.ChangeSet)
	} else if r.spec.Draft && ready {
		held, ready, reason = true, false, draftOnRequestReason
		r.rec.DraftOnRequest = true
	}
	if cancelNow {
		r.endCancelNow(ctx, records)
		return nil
	}
	if err := r.silentAtStop(ctx); err != nil {
		return err
	}
	// Finalize's push must not outlive its token either; a short reserve
	// still asks for at least what bootstrap's fetch does.
	r.refreshForPush(ctx)
	if r.follow != nil {
		if done, err := r.pushFollowUp(ctx, records); done || err != nil {
			return err
		}
	} else if err := r.pushFinal(ctx, sha, func(ctx context.Context) error { return r.repo.Push(ctx, r.rec.Branch, sha) }); err != nil {
		if errors.Is(err, errCancelNow) {
			r.endCancelNow(ctx, records)
			return nil
		}
		if rejected := r.asRefusal(err); rejected != nil {
			return r.endRefused(ctx, rejected, r.prNumber(), records)
		}
		if errors.Is(err, gitops.ErrForeignTip) {
			r.d.Log.Warn("the final push was refused over a commit on the branch", "err", r.redact(err.Error()))
			return r.endRefused(ctx, &gitops.PushRejected{Kind: gitops.RejectForeignTip}, r.prNumber(), records)
		}
		return fmt.Errorf("pushing %s: %w", r.rec.Branch, err)
	}
	// What the run pushed is final from here: the commits are all made, and
	// the count of the ones without the trailer is logged beside them (D603).
	r.logUnstampedCommits(ctx)
	early := r.follow == nil && r.rec.PR != nil // opened at a stage boundary: settled by its number
	var spec gitprov.PRSpec
	switch {
	case r.follow != nil && !r.noPRResume():
		// The pull request exists: only its draft state changes here, and
		// people may have edited its title and description.
		spec = gitprov.PRSpec{Number: r.spec.PR, Branch: r.rec.Branch, Base: base, Draft: !ready}
	case early:
		// By the recorded number, never by branch: a PR a person closed
		// must not be answered with a second one.
		spec = gitprov.PRSpec{Number: r.rec.PR.Number, Branch: r.rec.Branch, Base: base, Draft: !ready}
	default:
		title, body := r.finalPRText()
		r.noteTitle(title)
		r.pr.opening = body
		spec = gitprov.PRSpec{
			Branch: r.rec.Branch, Base: base, Title: title, Body: body, Draft: !ready,
		}
		if ready {
			// Only a PR created ready carries them; a draft spec never does.
			spec.Labels, spec.Reviewers = r.cfg.Git.PR.Labels, r.cfg.Git.PR.Reviewers
		}
	}
	pr, err := r.ensurePR(ctx, spec)
	if r.noPRResume() && pr.Number != 0 {
		r.adoptOpenedPR(ctx, pr)
	}
	r.notePR(ctx, pr) // the number is in the record before anything else is done
	if err != nil && early && pr.Number == 0 {
		// The PR is the early draft, whatever the failed call returned.
		pr = gitprov.PR{Number: r.rec.PR.Number, URL: r.rec.PR.URL, Draft: true}
	}
	if r.follow != nil {
		// The pull request bootstrap checked, whatever EnsurePR returned
		// alongside an error.
		pr = gitprov.PR{Number: r.spec.PR, URL: r.follow.pr.URL, Draft: pr.Draft, DraftFallback: pr.DraftFallback}
	}
	if pr.DraftFallback {
		r.rec.DraftFallback = true
	}
	var partial *gitprov.PartialError
	switch {
	case errors.Is(err, gitprov.ErrPRNotOpen) && r.follow != nil:
		// Closed or merged after the push: nothing more may be posted.
		r.endUnchanged(ctx, fmt.Sprintf("PR #%d was closed during finalize; the branch was pushed", r.spec.PR), records)
		return nil
	case errors.Is(err, gitprov.ErrPRNotOpen) && early:
		// A person closed the PR during the run. Never open a second one.
		r.endUnchanged(ctx, fmt.Sprintf("PR #%d was %s during the run; the branch was pushed", r.rec.PR.Number, r.closedWord(ctx, r.rec.PR.Number)), records)
		return nil
	case errors.As(err, &partial):
		r.d.Log.Warn("pull request settings not fully applied", "err", r.redact(err.Error()))
		if ready && pr.Draft {
			// EnsurePR's adapters can only err this way in the
			// conservative direction: the PR was left looking more
			// like a draft than requested, never more ready. A ready
			// outcome must never be reported unless the PR really is
			// ready, so this is recorded as a draft with a reason
			// naming the failure.
			ready, reason, class = false, r.redact(err.Error()), failure.GitProviderError
			dec = blockedDecision(reason, class)
		}
	case err != nil:
		if pr.Number != 0 && r.giveUpNoteAllowed(ctx) {
			// The PR exists but its state could not be settled, and it may
			// even look ready: say so on the PR itself, best effort.
			note := "**Fugaro:** this pull request is not ready. The run could not finish setting it up (" +
				r.redact(err.Error()) + "), so it may not reflect the run's outcome, and it may look ready when it is not. " +
				"Please check it by hand.\n" + gitprov.ReportMarker(r.rec.RunID) + "\n"
			// ensurePR may have given up because finalize's reserve ran
			// out, which is when this warning matters most: post it on a
			// short context of its own, detached from that deadline.
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), giveUpCommentTimeout)
			cerr := r.provider.Comment(cctx, pr, note)
			cancel()
			if cerr != nil {
				r.d.Log.Warn("posting the not-ready comment failed", "err", r.redact(cerr.Error()))
			}
		}
		if early {
			// The draft still says it is running; best effort to say it stopped.
			stopped := "**Stopped:** the run could not finish setting up this pull request (" + inlineText(r.redact(err.Error())) + "). Check it by hand."
			if serr := r.settleText(ctx, r.rec.PR.Number, r.sectionLines(stopped, r.updated("stopped"))); serr != nil {
				r.d.Log.Warn("updating the pull request status failed", "err", r.redact(serr.Error()))
			}
		}
		err = providerRefusal(fmt.Errorf("opening pull request: %w", err))
		if r.follow != nil {
			// The branch was pushed: the next follow-up quotes this run's
			// answer, and diagnose shows its report.
			err = r.storeUnposted(ctx, err, records)
		}
		return err
	}
	// The class is never empty in the failed case: every way of reaching it
	// above hands one over — Decide names its own refusal, r.failure() names
	// the class written with the run's first reason (unclassified where its
	// site named none), and the forge's own failure names git_provider_error.
	//
	// The label a run no review answered carries is the one case of the
	// default that is not a failure: Decide read a round that answered nothing,
	// or no round at all, and nothing else in the run ended it (D994, D995).
	// The kind is what says so — a sentence would not, which is why the
	// decision carries one — and it is the *last* case, because every ending
	// above it replaces the decision with a sentence of its own and the reason
	// is the run's own: a run halted, cancelled or refused is not a run that
	// merely went unread.
	switch {
	case ready:
		r.recordEnd(runstore.StatusSucceeded, runstore.OutcomeReady, "", reason)
	case held:
		// The hold is the only thing keeping this pull request a draft: the
		// run's work is done, its tests passed and its review shipped, so it
		// is a succeeded run — what turns it ready is the set's own step
		// (D3), not a second run of this repository — and its outcome is the
		// draft its pull request carries. The class is empty, as every
		// succeeded ending's is.
		r.recordEnd(runstore.StatusSucceeded, runstore.OutcomeDraft, "", reason)
	case halt != nil:
		r.rec.Halt = halt
		r.recordEnd(runstore.StatusHalted, runstore.OutcomeDraft, haltClass(halt.Reason), reason)
	case r.isCancelled():
		r.recordEnd(runstore.StatusCancelled, runstore.OutcomeDraft, failure.Cancelled, reason)
	case dec.Kind == KindUnreviewed:
		r.recordEnd(runstore.StatusUnreviewed, runstore.OutcomeDraft, class, reason)
	default:
		r.recordEnd(runstore.StatusFailed, runstore.OutcomeDraft, class, reason)
	}
	// Here, between the outcome and the next write of the record (D4870).
	r.publish(ctx)
	// The verdict joins the member's record once the ending is known — here
	// and not at the hold above — so what the set's step reads is the ending
	// this run reached. Every ending that gets this far writes it, the empty
	// word included, which is what clears a `ship` an earlier attempt at the
	// same pull request left behind; an ending that returns above this line (a
	// push that failed, a pull request closed during the run) writes nothing
	// and leaves the last word about this pull request standing.
	//
	// The commit and its test go with it, and they are THIS run's: a follow-up
	// pushes to the member's branch and answers on the member's record, so the
	// head it pushed is the one the set's step must compare the pull request
	// against (D3).
	r.recordChangeSetVerdict(ctx, pr, verdict, sha, pushedVerified(r.trustedVerifyRecords(), sha, r.frozenBase()))
	r.updateCost()
	r.narrowText = r.narrowSummary(ctx)
	// Detached, as the report is: the reserve may have run out by now.
	r.postBrief(context.WithoutCancel(ctx), pr)
	notes, gone := r.settlePR(ctx, pr, ready, reason, records)
	if r.narrowText != "" {
		notes = append(notes, r.narrowText)
	}
	if r.pr.titleMissed {
		notes = append(notes, titleMissNote)
	}
	if gone {
		r.endUnchanged(ctx, fmt.Sprintf("PR #%d was %s during the run; the branch was pushed", pr.Number, r.closedWord(ctx, pr.Number)), records)
		return nil
	}
	var fu *FollowUpSection
	if r.follow != nil {
		fu = r.followUpSection()
		fu.MovedToDraft = r.follow.wasReady && !ready
	}
	report := agent.Redact(reportWithMessages(r.rec, r.d.Store.Prefix(), r.logTail(ready, records), fu, notes,
		r.reportMessages(pr.Number)), r.secretList())
	// A follow-up's pull request is the one people watch: an earlier
	// attempt of this execution may already have posted this report.
	if r.follow != nil && r.reportPosted(ctx, pr) {
		r.d.Log.Info("the run report is already on the pull request; not posting it again")
	} else {
		// On a short context of its own: a slow status write or reviewer
		// request must not leave the report with an expired one.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), giveUpCommentTimeout)
		err := r.provider.Comment(cctx, pr, report)
		cancel()
		if err != nil {
			r.d.Log.Warn("posting the run report failed", "err", r.redact(err.Error()))
		}
	}
	r.storeReport(ctx, report, fu)
	return nil
}

// closedWord says "merged" when the provider can tell the PR was merged,
// else "closed".
func (r *run) closedWord(ctx context.Context, n int) string {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusCallTimeout)
	defer cancel()
	if info, err := r.provider.PullRequest(cctx, n); err == nil && info.State == gitprov.PRMerged {
		return "merged"
	}
	return "closed"
}

// settlePR does what follows a PR's flip: the final description and status
// section (settleText says what a follow-up leaves alone), then,
// only if the PR is now ready, the reviewers and labels. gone is true when
// the PR turned out to be closed meanwhile; notes are for the report.
func (r *run) settlePR(ctx context.Context, pr gitprov.PR, ready bool, reason string, records []verify.Record) (notes []string, gone bool) {
	if pr.DraftFallback {
		notes = append(notes, "this host has no draft pull requests: the PR is a normal one marked [DRAFT], so reviews may already have been requested")
	}
	// Built inside the write, after the title swap has settled whether
	// the title matches.
	section := func() string { return r.finalSection(ready, reason, records) }
	err := r.settleWith(ctx, pr.Number, section)
	if err != nil && !errors.Is(err, gitprov.ErrPRNotOpen) {
		// One more try, so a ready PR does not keep saying Running.
		r.d.Log.Warn("updating the pull request status failed; retrying once", "pr", pr.Number, "err", r.redact(err.Error()))
		err = r.settleWith(ctx, pr.Number, section)
	}
	if errors.Is(err, gitprov.ErrPRNotOpen) {
		// With early_draft off a first run has only just created it, so its
		// work is delivered and its outcome stands.
		return notes, r.follow != nil || r.cfg.Git.PR.EarlyDraftOn()
	} else if err != nil {
		r.d.Log.Warn("updating the pull request status failed", "pr", pr.Number, "err", r.redact(err.Error()))
		notes = append(notes, "the pull request description could not be updated; its status section may be out of date")
	}
	// Only a PR that is ready now gets reviewers: a follow-up only when it
	// is the one that flipped a draft to ready, and not a first run's with
	// early_draft off, which was created with them.
	if ready && !pr.Draft && (r.follow == nil && r.cfg.Git.PR.EarlyDraftOn() || r.follow != nil && !r.follow.wasReady) {
		if note := r.applyReady(ctx, pr.Number); note != "" {
			notes = append(notes, note)
		}
	}
	return notes, false
}

// storeReport stores the report, and a follow-up's followup.md as the
// report quotes it, in the run's prefix.
func (r *run) storeReport(ctx context.Context, report string, fu *FollowUpSection) {
	if err := r.d.Store.PutFile(ctx, "report.md", []byte(report), "text/markdown"); err != nil {
		r.d.Log.Warn("storing the run report failed", "err", err)
	}
	if fu != nil && fu.Answer != "" {
		if err := r.d.Store.PutFile(ctx, followupFile, []byte(fu.Answer), "text/markdown"); err != nil {
			r.d.Log.Warn("storing followup.md failed", "err", err)
		} else {
			r.answerStored = true
		}
	}
}

// ensurePR opens or updates the pull request, retrying a plain failure: a
// transient provider error at this point would otherwise leave a pushed
// branch with no pull request. EnsurePR finds what an earlier attempt
// created, so retrying never duplicates the PR. A *gitprov.PartialError is
// returned as is, with its populated PR, rather than retried: it means the
// PR exists but some settings, in the conservative direction, could not be
// applied. When retries run out on a plain error, the last populated PR is
// still returned alongside it, so the caller can keep it in the record.
func (r *run) ensurePR(ctx context.Context, spec gitprov.PRSpec) (gitprov.PR, error) {
	delay := r.d.RetryDelay
	if delay == 0 {
		delay = 3 * time.Second
	}
	var last gitprov.PR // the most recent populated PR seen across attempts
	for attempt := 1; ; attempt++ {
		pr, err := r.provider.EnsurePR(ctx, spec)
		if pr.Number != 0 {
			last = pr
			// Recorded the moment it exists, even when the call erred: a
			// retry, or a crash, then finds it by number.
			r.notePR(ctx, pr)
		}
		var partial *gitprov.PartialError
		if err == nil || errors.As(err, &partial) {
			return pr, err
		}
		if errors.Is(err, gitprov.ErrPRNotOpen) {
			// Merged or closed: retrying can't reopen it, and nothing
			// more may be done to it.
			return last, err
		}
		if attempt == prAttempts {
			return last, err
		}
		r.d.Log.Warn("opening the pull request failed; retrying", "attempt", attempt, "err", r.redact(err.Error()))
		select {
		case <-ctx.Done():
			return last, err
		case <-time.After(delay):
		}
	}
}

// uploadVerifyRecords stores each verify record as verify/<n>.json in the
// run's prefix (design §3.3). A failed upload is logged, not fatal: the
// records are also embedded in result.json.
func (r *run) uploadVerifyRecords(ctx context.Context, records []verify.Record) {
	for _, v := range records {
		data, err := json.MarshalIndent(v, "", "  ")
		if err == nil {
			err = r.d.Store.PutFile(ctx, fmt.Sprintf("verify/%d.json", v.N), data, "application/json")
		}
		if err != nil {
			r.d.Log.Warn("storing verify record failed", "n", v.N, "err", err)
		}
	}
}

// titleLine is the run's own title, redacted and cut to 72 runes: the title a
// person stored on the task, else the brief's first line (task.Spec.TitleLine).
// The draft and the hand-back the check gate writes (gateHandBackText) both
// take it from here, so the two cannot drift.
func (r *run) titleLine() string {
	first := r.redact(r.spec.TitleLine())
	if runes := []rune(first); len(runes) > 72 {
		first = string(runes[:71]) + "…"
	}
	return first
}

// Pull request text bounds. They keep well under GitHub's limits (titles
// of 256 characters, bodies of 65,536), so a long pr.md cannot fail
// finalize.
const (
	maxTitleRunes = 200
	maxBodyBytes  = 60000
)

const truncatedNote = "\n\n*(Truncated by Fugaro: the description was longer than a pull request allows.)*"

// clipBody cuts body to at most limit bytes, ending with a note when it
// was cut. The note is kept whatever the limit.
func clipBody(body string, limit int) string {
	limit = max(limit, len(truncatedNote))
	if len(body) > limit {
		body = strings.ToValidUTF8(body[:limit-len(truncatedNote)], "") + truncatedNote
	}
	return body
}

// startGit is bootstrap's git setup: the forwarder, then the check that the
// identity it holds names the branch this run will push, before any clone.
func (r *run) startGit(ctx context.Context) error {
	if err := r.startProxiedGit(ctx); err != nil {
		return err
	}
	return r.refuseUnmintedRunBranch()
}

// refuseUnmintedRunBranch stops a first run whose identity names another
// branch than its task's run_branch: a service that predates the field mints
// the bare branch, and the run would do all its work to be refused at push.
func (r *run) refuseUnmintedRunBranch() error {
	if fb := r.branchClaim(); r.spec.RunBranch != "" && fb != "" && fb != r.spec.RunBranch {
		return fmt.Errorf("the installation predates this CLI (its identity allows %s, the run needs %s); run `fugaro update`", fb, r.spec.RunBranch)
	}
	return nil
}

// firstRunBranch is the branch a first run pushes: the launcher's slugged
// run_branch, which the credentials service mints into the identity, else the
// bare one (a task from a launcher that predates the field).
func (r *run) firstRunBranch() string {
	if r.spec.RunBranch != "" {
		return r.spec.RunBranch
	}
	return "fugaro/" + r.spec.RunID
}
