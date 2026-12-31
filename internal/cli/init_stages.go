package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mirror"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// The converge (internal/initflow) over the engines the converge already
// has. The stages here only call them: what init, update --firebase-project and the
// rest do, their flags, confirmations and messages, are the engines' own.
// Stages that have no engine yet (project, services, images, the history
// job's second pass, secrets, plugin wiring, repository) are registered
// when the tasks that write them land.

// initEngine is what the engines need, built in the order the converge has
// always built it: the environment check, then the Terraform workdir, the
// Google clients and the Cloud Resource Manager readiness.
type initEngine struct {
	r         *initRun
	reposMove *reposMoveStage
	lc        *localcfg.Config
	spec      infra.InstallationSpec
	path      string
	old       []byte
	// budgetOffFound: the file said the retired budget word when the run found
	// it, which the rewrite then moved out of e.old.
	budgetOffFound bool

	// launcherPoolInserted: this run put launcher-pool first in a chain, which a
	// run in flight meets at its next call (update_launcher_pool.go).
	launcherPoolInserted bool

	// forgeDefaultsGone are the per-forge default profiles no workflow names,
	// which the tail step takes out of the published node (job-model P4).
	forgeDefaultsGone []string

	bin    string
	envErr error // the environment check's refusal, kept as the error init always returned
	envRan bool

	ready   bool
	rmReady bool // the Resource Manager readiness, done once (setupCloud)
	c       *infra.Clients
	t       *tf.TF
	wd      *infra.Workdir

	// tailResults is one result per tail step the run drew, for the summary
	// block; --json does not carry them.
	tailResults []tailResult
	// repeatsShown is how many of each warning text's repeats a step's end has
	// already counted on the screen (flushWarnRepeats).
	repeatsShown map[string]int

	authorized map[string]bool // repositories the user typed in this run (see init_repo_gate.go)
	declined   map[string]bool // repositories the user was asked about and did not type
	admins     []string        // the GCP project's owners and editors, read once for the review (init_review.go)
	adminsRead bool
	fpChecked  string          // "", "yes" or "no": the Firebase project's verification, once
	defaulted  string          // the member a new config's launchers and operators defaulted to (init_members.go)
	accessSaid map[string]bool // the access lines already on the screen (accessOnScreen)
	newMachine string          // set when the installation stage wrote a new machine's config from an existing installation instead of applying
	// rootCovered is the images edge's answer, memoized: whether this run's own
	// installation-root inputs are already covered by the fingerprint the
	// installation's last converged run stored (installationRootCovered,
	// D3475). A pointer so "not asked yet" is distinct from "asked and no".
	rootCovered *bool

	// What the record owed as this run found it, read before the first stage
	// plans (readOwedBefore): the update door clears only the entries of the
	// steps it answered that are still these (clearAnsweredSteps), and a step
	// another terminal queued while the run was going stays owed.
	owedBefore    *apply.Pending
	owedBeforeErr error

	// The update's progress lines in flight (update_progress.go): the one
	// ahead of the first stage, and a repository count's own.
	early, counting *report.Step

	// The one confirmation's review screen is built from the preview's stages
	// and the two stages it asks about (init_review.go).
	previewed []initflow.StageResult
	images    *imagesStage
	// audienceFirst is whether fillAudienceFirst wrote the services' URLs
	// before the first plan, so the fill after it still says so.
	audienceFirst bool
	// basePinRecorded is whether the written config holds the base pin the
	// first apply deployed.
	basePinRecorded bool
	// baseReplaced holds the version that pin replaced ("" for a first pin),
	// until the images stage reports it as its change.
	baseReplaced []string
	// catalogBuiltAt is the commit each context-free Dockerfile entry's last
	// build recorded, read by the update's catalog guard, so the rebuilt line
	// can name what the rebuild builds.
	catalogBuiltAt map[string]string
	// catalogBehind holds, per catalog entry whose branch is past its record,
	// the guard's read of both commits; the images stage stages the head for a
	// rebuild and names the rest.
	catalogBehind map[string]catalogBehind
	// earlyBuilds is the catalog builds submitted and not collected yet
	// (update_catalog_submit.go).
	earlyBuilds []*earlyBuild
	headMu      sync.Mutex
	repo        *repositoryStage
	policy      *policyMigrateStage

	// The lift stage, which names what each repository of the project still
	// writes that release B refuses and writes nothing of its own
	// (update_lift.go), and the layer stage after it.
	lift  *liftStage
	layer *layerStage

	// The credentials service's image as this run resolved it
	// (credentialsResolve): the policy stage asks for it before it raises the
	// published node's version and the credentials-service stage pins the
	// answer after that write, and one resolve is what makes the two the same
	// read.
	pinnedCredentials string
	credentialsRead   bool
	credentialsErr    error
	// intakeSaid is whether this run already said the secrets intake's own
	// line. The installation stage and the Firebase stage each call the
	// audience fill, and the intake's line is one per run: the audience where
	// the fill applied it, "planned" where this run applied nothing
	// (sayIntakePlanned). The credentials service's line is not held this way:
	// it is printed by the step that filled it, and a second stage that finds
	// nothing left to fill prints nothing at all.
	intakeSaid bool

	// checkoutBehind: this run found the checkout behind this release, which
	// the plugin stage is where to read (the pin it wires is this release's tag,
	// and the plugin in Claude Code is this release's too). The checkout stage
	// runs the checkout's cloud half for this checkout, and this is the
	// fact it decides on: the cloud step's own check reads fugaro.yaml and the
	// local config and never a build record (cloudCheck, U9), and the images
	// stage has already pinned this release's base in that config by the time
	// the checkout stage is checked — so a checkout whose job images are still
	// on the previous release's base reads as a finished cloud half there, while
	// this run, the one that moves the checkout to this release, is exactly the
	// run those images move with.
	//
	// Set and never cleared: the pin it was read from is written by this same
	// run, so the answer is about the run rather than about the file as it
	// stands now (init_plugin_stage.go's Check, init_checkout_upgrade.go's).
	checkoutBehind bool

	// repoStopRepo is the repository the repository stage stopped for the user
	// on (NeedsYou), as the checkout's own origin names it: the checkout stage
	// drops its cloud step for that one repository and builds every other, so
	// one repository's refusal no longer leaves the whole project on its old
	// job images. Empty when the stop names no repository the checkout can read
	// (a checkout with no origin), and the stage then builds none of them
	// rather than guess. Set by the repository stage's resolve (which its Check
	// runs) and read by the checkout stage, which runs after it.
	repoStopRepo string

	redact, held []string // the loop's redaction list, and the slots at its end a stage fills with a value it holds

	// accessDB is the grants node's database as the roles step found it
	// (update_access.go): set when this run has a node to read at all, and nil
	// when it has none — no budget backend, or a database this installation
	// never adopted. The installation root re-reads the node through it for the
	// lists its own apply carries (F29a, deriveAccessAgain), which is why the
	// client outlives the step that made it.
	accessDB *rtdb.Client

	// accessSeed is the migration's node as the roles step computed it, waiting
	// for the installation root to write it (update_access.go, landSeed): the
	// step runs before the loop's first stage, the run's confirmation and the
	// guard, so the write is the root's, past all three. It is nil when this run
	// migrates nothing — the node is there, --plan-only, a first run with no
	// list to hold, outputs that could not be read — and it is cleared by the
	// write, so a root that runs twice lands it once.
	accessSeed *accesslib.Node

	// accessMark is the migration's other landing (update_access.go): the roles
	// step read the installation's own lists and they hold no grant the node can
	// rank — a grant names a person, and a group:, a domain: and a
	// serviceAccount: are not addresses the CLI can match a caller against (F25)
	// — so there is no node to write and the marker alone is what lands. It is
	// what tells such an installation, which HAS run this update, from one whose
	// lists the node has never held: the two are one state otherwise, and RS6c's
	// gates would then never run on it. Cleared by the landing, as accessSeed is.
	accessMark bool

	// accessRoster is the grants node as last read, before this run's flags are
	// folded in; nil when the run derives from no node. accessInstalled is the
	// installation's own outputs, when read. Both are what warnLeftOut compares
	// with, and accessTold is who it has named.
	accessRoster    *accesslib.Node
	accessInstalled *infra.InstallationOutputs
	accessTold      map[string]bool
	// signIn is this run's one answer of signInServes, nil before it is asked, and
	// signInTold that the new operators were named.
	signIn     *bool
	signInTold bool
	// recordedAdmins is the project-scope admins the grants node itself held at
	// its last read: no flag, local list or migration's own computation.
	recordedAdmins []string

	// accessLanded is whether the flags' lists are in the node: from then on the
	// node is the roster, so a change made elsewhere during this run stands.
	accessLanded bool

	// accessGrantOwed is whether the marker landed and no admin's grant has.
	accessGrantOwed bool

	// jobModelSwitched is whether this run's job-model gate kept the
	// workflow-to-entry mapping and the policy stage will publish it
	// (update_job_model.go, J4): a launch after this update targets a profile
	// job. Set by the gate during createDefaultJobShapes and read by the door's
	// note about the runs in flight, which runs after it — the reach that note
	// names is the paused run that resumes onto a profile job.
	jobModelSwitched bool

	// reposState is the run's per-repository state: the enrolled list every
	// stage reads (memoized here, so one command reads the repositories once)
	// and the lines each stage and step reported about them
	// (update_repos.go).
	reposState reposState
	// moved is whether this run changed the credentials service or a value it
	// serves from (serviceMoves); rechecks are what the reread stage runs then.
	moved    bool
	rechecks []recheck
	// rereadEnv is the env the reread stage was applied with, for a re-check
	// that runs a stage's own write.
	rereadEnv initflow.Env

	// The runs in flight as this run read them (readRunsInFlight): the
	// registry's document and the project's paused chains, read once for the
	// two steps that ask — the update door's note (announceRunsInFlight) and
	// the credentials-service stage's phase-2 gate (credentialsClaimHeld).
	// One read is what makes the note's count and the gate's count the same
	// fact, and what keeps an installation with many runs from paying for the
	// registry twice in one update.
	inFlightRead   bool
	inFlightDB     *rtdb.Client
	inFlightAgents map[string]map[string]budget.AgentEntry
	inFlightPauses pauseCounts
	inFlightErr    error
	// enginesRemovedSaid is the removed engines the door's note named.
	enginesRemovedSaid []string
	// removalHold is takenBackRemovals' newest answer; removalUnchecked is
	// whether the run said the project file could not be asked.
	removalHold      map[string]bool
	removalChecked   bool
	removalUnchecked bool
	// inFlightPausedErr is the paused walk's own failure (pausedRuns): the
	// runs bucket this machine could not open, which the door's note reads as
	// silence and the phase-2 gate as a refusal. Kept apart from inFlightErr
	// because the two askers answer a failed read differently, and the note
	// may not lose its count over a bucket the gate is the one that must
	// refuse on.
	inFlightPausedErr error

	// The runs this installation LAUNCHED, as the runs bucket's own launch
	// records date them (runsLaunchedInFlight): the phase-2 gate's second
	// source, and not the door's, because a run's repository claim is fixed at
	// launch rather than at its bootstrap — so a run the launcher created a
	// moment ago is one no registry entry names, and one whose entry appeared
	// after the phase-1 deploy may still have been launched before it. Read
	// once for the gate's own two askers (the image move and the deploy).
	launchedRead bool
	launchedRuns []launchedRun
	launchedErr  error
}

// environment runs the environment check once (it prints the local
// config's warnings when it passes).
func (e *initEngine) environment() error {
	if !e.envRan {
		e.envRan = true
		e.bin, e.envErr = e.r.checkEnv(e.lc)
	}
	return e.envErr
}

// setup is the workdir, the clients and the Resource Manager readiness
// every installation engine needs, done once. The cloud half is setupCloud,
// which the rollback's refusal takes on its own before the workdir exists.
func (e *initEngine) setup(ctx context.Context) error {
	if e.ready {
		return nil
	}
	// The managed gate's owner (baseOwner) is read from the record and never
	// derived, so an installation with none is given the source it was copied
	// from before any guard can return: setup serves update, --forget and the
	// compute path, where e.images is nil.
	if e.lc.ImageSource == "" {
		e.lc.ImageSource = mirror.DefaultSources[0]
		if p := e.r.o.imageSource; p != "" {
			e.lc.ImageSource = p
		}
	}
	if err := e.environment(); err != nil {
		return err
	}
	dir, err := infra.InstallationWorkdir(os.Getenv, e.lc.GCPProject)
	if err != nil {
		return userErr("%v", err)
	}
	e.wd, e.t, err = e.r.terraform(e.bin, dir, "installation")
	if err != nil {
		return err
	}
	e.r.res.Workdir = e.wd.Dir
	if err := e.setupCloud(ctx); err != nil {
		return err
	}
	e.settleVertex(ctx)
	e.ready = true
	return nil
}

// setupCloud is the half of setup that reaches the cloud and touches no
// workdir: the environment, the clients, and the Resource Manager readiness
// every read of the project is made after. setup calls it, and so does the
// rollback's own refusal, which is decided before the workdir is prepared (see
// runInit's --forget door: the preparation rebuilds the tree, so a refused run
// may not reach it). Both callers share it so the work is done once:
// the engine's fields are the guard, and the environment's check prints its
// warnings once for the same reason.
func (e *initEngine) setupCloud(ctx context.Context) error {
	if err := e.environment(); err != nil {
		return err
	}
	if e.c == nil {
		c, err := newInitClients(ctx, e.lc)
		if err != nil {
			return err
		}
		e.c = c
	}
	if e.rmReady {
		return nil
	}
	if err := e.r.resourceManager(ctx, e.c); err != nil {
		return err
	}
	e.rmReady = true
	return nil
}

// secretsHeld lists values the process holds from the start that must never
// reach an output; none. The values the secrets stage prompts for are held
// later, in the slots options adds to the list (see initEngine.hold). Tests
// replace it.
var secretsHeld = func() []string { return nil }

// slots builds the run's redaction list once: the values the process held from
// the start (secretsHeld), then one slot per value a stage prompts for
// (initRun.hold). The loop and the log share it, and the log reads it at each
// line, so the slots are the same list as the run grows into it.
func (e *initEngine) slots() {
	if e.redact == nil {
		base := secretsHeld()
		e.redact = append(slices.Clone(base), make([]string, maxHeldSecrets)...)
		e.held = e.redact[len(base):]
	}
}

// redaction is the list a run's log is redacted with, read at each line: what
// slots built, as the stage that holds a value fills it in (F6).
func (e *initEngine) redaction() func() []string {
	e.slots()
	return func() []string { return e.redact }
}

// options is the loop's configuration from the flags.
func (e *initEngine) options() initflow.Options {
	r, o := e.r, e.r.o
	e.slots() // built once: the loop, the stage and the log share the slots
	opts := initflow.Options{
		Yes: o.yes, NonInteractive: o.nonInteractive, PlanOnly: o.planOnly,
		Terminal: r.stdinTerminal(), JSON: o.asJSON, Agent: agentMarker(os.Getenv, r.stdinTerminal()), Out: r.screen(),
		Program: o.loopProgram(),
		// Every stage of this door drives one machine's state — this engine,
		// its clients, its workdir, the run's writer, and the run's own
		// options, which a stage sets while it runs so the engines below it
		// read what the loop said (engineStage.with) — and none of it is
		// re-entrant. So the loop settles a wave in the canonical order and
		// runs it one stage at a time: the graph buys this door the order and
		// the account today, and two stages of it in the cloud at once wait
		// for the engine to become a value per stage rather than one per run.
		SharedState: true,
		// The run's account: one line per stage and the closing line, in place
		// of the result header and the plan view (CL5b). A run that has no
		// reporter — --print-vars, --forget, --config-only, or a test's
		// hand-built engine — prints exactly what it printed before.
		Report:  r.rep,
		Detail:  r.accountWriter(),
		Project: r.projectName, GCPProject: r.gcpProject, Region: e.lc.Region,
		Redact: e.redact, OnPreview: func(rs []initflow.StageResult) { e.previewed = rs },
		// The per-repository lines a stage reported go to the run's own
		// account, hint first (U13): a stage that does per-repository work
		// says one line per repository under its header, whatever door the run
		// came in by.
		OnRepos: e.printRepoLines,
		// The managed gate is `fugaro update`'s (D1016, update_managed.go):
		// managedStage answers which door and which stages — every stage of a
		// managed `update` but the two that never stage (D3425) — and the loop
		// asks it in a coding agent's session and at the owner's own terminal,
		// never in a run nobody is at.
		ManagedGate: e.managedStage,
		// A run that holds the project's update lease asks before every stage
		// whether it still does (UP1b, D3478): the Terraform commands of the
		// stages are guarded too (init.Terraform's tf.Guard), and this is the
		// boundary between them — a stage whose first act is not a Terraform
		// command, or a root that does no Terraform at all, would otherwise go
		// on inside a project the run no longer holds.
		StageGate: func(ctx context.Context, _ string) error { return r.leaseHeld(ctx) },
	}
	// The event feed (setup_events.go): a run told to write one hands the loop
	// the three moments a consumer renders — a stage reached, a stage settled,
	// and a step left for the user — and a run without --events hands it
	// nothing at all, which leaves the hooks nil and is exactly the run the CLI
	// had before the flag existed.
	if r.events != nil {
		opts.OnStep, opts.OnStage, opts.OnLeft = r.events.step, r.events.stage, r.events.left
	}
	if o.doorName() == updateDoor.name {
		// A stage's step line is its summary or its name, and what led to a
		// failed stage is shown with it (D4445, D4448).
		opts.SummaryOnly = true
		opts.OnChecking = e.endEarly
		prev := opts.OnStage
		opts.OnStage = func(s initflow.StageResult) {
			r.stageEnded(s)
			if prev != nil {
				prev(s)
			}
		}
	}
	return opts
}

// initStages is the stages converge() runs, in the canonical order, built
// here rather than inside converge so that the registration itself is one
// named thing: which stages a run has, and which flag a stage is behind, is
// the confirmation matrix's rows (setup_refusals_test.go, which calls this
// with an engine and reads the list back). The engines' own behaviour is
// theirs; this function is only who is in the run.
//
// Both front doors run this one list, and the door only removes: `update` is
// everything `setup` registers, minus the project stage's creation path (a
// project it never creates) and minus the Batch backend's --provision-batch
// registration, which update refuses; where the installation's opt-in fact
// says it is on Batch, update registers the same stage without the flag
// instead (R2, D3110, see below). So update's stages are
// preflight, installation, Firebase, images, installation a second time,
// secrets, plugin, the repository of the checkout it is run in (W5.1), the
// deployed security rules generation, the published policy node itself
// (migrated and published from the local config) and the checkout's own
// steps: fugaro
// upgrade's pin, plugin and cloud steps for that checkout
// (init_checkout_upgrade.go, the owner's rule of 2026-10-30). There is no
// services stage in either
// list: initflow.Services is a slot in the canonical order nothing registers.
func initStages(e *initEngine) []initflow.Stage {
	e.images, e.repo = newImagesStage(e), newRepositoryStage(e)
	stages := []initflow.Stage{&preflightStage{e}, newReposMoveStage(e), newInstallationStage(e), newFirebaseStage(e), e.images, newCatalogSubmitStage(e), newInstallation2Stage(e)}
	// The policy stage last: it writes the node every run of the project is
	// admitted by — migrated in place when it is an older node, built from the
	// local config when it does not carry what the config states — and the
	// stages before it are what those runs are launched against (see the
	// stage's own file for why it is a migration and never a delete and a
	// republish). Its write and the Bitbucket proxy switch S6 turns on in the
	// local config are ONE step for the reason the switch's file gives: the node
	// and the entry have to agree for every reader of this same update, and the
	// repository stage, which is the reader that refuses a disagreement, is
	// earlier in this list.
	stages = append(stages, newSecretsStage(e), newPluginStage(e), e.repo)
	// The rules stage before the policy stage: the deployed security rules
	// generation is what a published policy node is read under, and the policy
	// write is gated on it — a run that migrated the node first would refuse
	// its own write and leave the upgrade for a second command
	// (init_rules_stage.go, the owner's rule of 2026-10-30).
	stages = append(stages, newRulesStage(e))
	// The owner's own cache-price keys, renamed in place, before the policy
	// stage as the plan puts it (SA4.2) and before the writes made from this
	// config later in the run: the rename is applied to the config the run
	// holds, so the policy node and the run's own write of the file are made
	// from the renamed copy. The node is the same either way — its prices are
	// the folded multipliers, not key names (update_model_prices.go).
	stages = append(stages, newModelPricesStage(e))
	// The repos file's engines move into the config the policy stage publishes
	// from, so the node carries them in this same run (update_engines_move.go).
	stages = append(stages, newEnginesMoveStage(e))
	e.policy = newPolicyMigrateStage(e)
	// The run's own local-config write drops the read this stage's plan is made
	// from (initRun.writeConfig), so the stage is reachable from there too.
	e.r.policyStage = e.policy
	stages = append(stages, newDropChildrenStage(newGitCopyPolicyStage(e, e.policy)))
	// The credentials service's own stage, immediately after the policy one and
	// with nothing between them: the service reads the published node on every
	// call and refuses a node its own binary does not understand, so the node
	// has to be this release's before the process that reads it is replaced
	// (initflow.CredentialsService has the order and the window the order
	// leaves; the owner's ruling of 2026-11-10).
	stages = append(stages, newCredentialsStage(e))
	// The copy of this installation's model keys into that service's bundle,
	// immediately after the stage that deploys it and with nothing between
	// them: what it writes a value into is the document that service reads, the
	// guard it goes through reads the release of that service (so a service too
	// old for the entry refuses the write rather than landing it), and the
	// position is what leaves that refusal a state this same run has already
	// fixed (initflow.CredentialsCopy has the window). It is registered for
	// both doors, like the service's own stage: an installation that has not
	// turned the service on skips it with one line.
	stages = append(stages, reviewKeyStage{newCredentialsCopyStage(e)})
	// The re-checks of what was read before the service moved, in a slot of
	// their own (initflow.Reread).
	stages = append(stages, projectPinsStage{newRereadStage(e)})
	// The catalog collect after the service its own rebuilds call (initflow.CatalogImages).
	stages = append(stages, newCatalogImagesStage(e))
	// The craft efforts reach the node after the images and the service that
	// refuse them are this release's (update_effort_publish_stage.go).
	stages = append(stages, newEffortPublishStage(e))
	// The legacy repo-to-image member off the published node, after the service
	// that reads it has been replaced (U1c of docs/image-map-by-provider, D3376
	// as amended): the release behind's credentials service reads image_map and
	// finds no map on a node carrying only repo_images, so the removal waits
	// for the stage above to have moved that service onto this release's. It
	// sits after the copy because the copy is that service's own window.
	stages = append(stages, newImageMapRetireStage(e))
	stages = append(stages, newOrchestratorGrantStage(e))
	// The required-CLI stamp, registered for both doors and immediately after
	// the image-map retire: it is the last stage of the run that writes
	// something a deployed reader sees, and it raises the node that refuses
	// every fugaro below this release (update_version_stamp.go, D3260, R1). It
	// is registered unconditionally because the stage's own Check is what
	// decides whether this installation has a stamp to raise — a project whose
	// database is not this installation's, or that records no shared backend at
	// all, skips it with that reason rather than with a registration it does
	// not have.
	stages = append(stages, newVersionStampStage(e))
	// The workspace's own project's root BEFORE the record, and both after the
	// policy one: this stage creates the identity the workspace's own service
	// runs as — its own service account and the one grant that reaches the
	// workspace's database — and the record stage right after it publishes the
	// node that identity reads (workspace_create.go, W3). An installation that
	// declares no workspace is not a workspace's own and skips it without
	// opening a workdir.
	stages = append(stages, newWorkspaceProjectStage(e))
	// The workspace record after the policy one: both are documents a run of
	// `fugaro update` publishes from the local config, and this one is the
	// workspace OWNER's — the member list and the cap the workspace's own
	// service rolls up and admits against (update_workspace.go, D1292). A
	// member's run of the same command registers the stage and skips it without
	// opening a database: a member holds no grant on the workspace's project at
	// all.
	workspace := newWorkspaceStage(e)
	// The run's own local-config write drops the read this stage's plan is made
	// from (initRun.writeConfig), so the stage is reachable from there too: the
	// write is where a run that first names a budget backend gives this stage a
	// database to publish the record in.
	e.r.workspaceStage = workspace
	stages = append(stages, workspace)
	// The credential route right after the workspace record and before the
	// layer: it is the MEMBER's own published document, derived from the policy
	// node the run has just published (which accounts and forge credentials the
	// member's own policy admits) and from the membership key and pin the
	// workspace stage's own subjects declare (update_route.go, WS9). A project
	// in no workspace registers it and publishes nothing, removing whatever a
	// former membership left behind — which is what makes leaving a workspace
	// converge with no step of its own.
	stages = append(stages, newCredentialsRouteStage(e))
	// The layer stage after the policy one: the project layer this run would
	// publish is read under the node the policy stage just moved in place, so a
	// layer whose claims the older node could not carry is judged by the same
	// installation it is published for (init_layer_stage.go).
	//
	// The lift stage comes immediately before it: it names what each repository
	// of the project still writes that release B refuses — in an applying run
	// its lines print in the execution pass, after the repository stage has
	// held what it could not finish — and it writes nothing itself
	// (update_lift.go, L8, D3305).
	e.lift = newLiftStage(e)
	stages = append(stages, e.lift)
	e.layer = newLayerStage(e)
	stages = append(stages, e.layer)
	// The checkout's own steps (the cloud half; the pin and the plugin are
	// are a stage of this run too: fugaro update is the whole upgrade, so the
	// one command the user runs may not leave the checkout it runs in behind
	// (init_checkout_upgrade.go, the owner's rule of 2026-10-30).
	stages = append(stages, newCheckoutStage(e))
	// The login unit that runs the orchestrator daemon: `fugaro setup` writes
	// the first one (init_orchestrator_stage.go, the owner's Q2 answer of
	// 2026-11-04) and `fugaro update` installs one where a machine has none
	// and re-renders one already installed (update_unit_stage.go, T7's ruling
	// of 2026-11-05 as amended by D2700 of 2026-11-16).
	// The two are one stage — the loop takes one stage per name, and the
	// canonical order holds one slot for it — and the door is what decides
	// which of them this run gets, the way the door decides the project
	// stage's creation path above. It comes after the checkout's own steps
	// because the daemon it starts drives the project they leave behind.
	if e.r.o.door == updateDoor.name {
		stages = append(stages, newUpdateUnitStage(e))
	} else {
		stages = append(stages, newOrchestratorUnitStage(e))
	}
	// The Batch backend's provisioning. `setup` reaches the root by asking for
	// it: the first provisioning is registered under its own flag and is the
	// owner's step, never part of an update (design compute-backend §8.1 tasks
	// 6 and 9). `fugaro update` reaches the SAME root by the installation's own
	// fact instead (R2, D3110): where the block's opt-in says this installation
	// is on Batch, every operator's update
	// converges the root -- tightened like the installation's other roots -- and
	// a machine whose credential is not an operator's, or one whose root was
	// never provisioned, skips the moment with one line. Which machine is
	// updating, and what its own `backend:` says, decide nothing (F32).
	if e.r.o.provisionBatch {
		stages = append(stages, newComputeStage(e))
	} else if e.updatesComputeRoot() {
		stages = append(stages, newUpdateComputeStage(e))
	}
	// The project stage, which is the one stage that may create the GCP
	// project. `setup` registers it on every first run: a first run makes its
	// project Fugaro's (settleCreation sets the field the flag sets), and the
	// stage creates it, adopts one that is already there and holds nothing of
	// Fugaro's, and refuses one that holds anything of Fugaro's unless an
	// earlier run of setup made it Fugaro's. `update` never registers it,
	// and neither does a `setup` whose installation is already there: e.old is
	// the project config's file, and a run that has one converges as update
	// does (D11, reconciliation F24).
	if e.r.o.createProject || (e.r.o.door == setupDoor.name && e.firstRun()) {
		stages = append(stages, newProjectStage(e))
	}
	return stages
}

// stagesNamed is the named subset of the registered stages: the stages a
// command runs for the change it made, in place of the whole list `fugaro
// update` runs (spec §2.5 rule 2, D1561). accountsAddStages names its three
// through it, and `fugaro apply` runs the stages a pending entry names.
//
// The answer is in initflow's order and not the caller's — initflow.Names,
// which is the linear extension of initflow.Needs — so a stage of the subset is
// never handed to the loop before one it needs that is also in the subset.
// Getting that from the caller's own slice is the mistake this exists to make
// impossible: a subset is not a shorter update, it is a slice of one, and
// initflow.Run's Validate sorts and checks it either way, but a caller that
// built its own slice could hand the loop one it cannot order.
//
// unanswered is the names this door registered no stage under, and they come
// back rather than being dropped, for the reason apply.Order keeps the names it
// cannot place: a run that quietly did fewer steps than it was asked for is the
// one thing neither may do. Two kinds of name land there and they are one fact
// to a caller — a stage of initflow's this door did not register (the services
// slot, which no door fills; the Batch backend's compute and the project stage,
// which a door registers behind a flag or on the first run of setup) and a name
// that is no stage at all (apply.CatalogBuild, which is a step of the change
// table and not one of initflow's). A caller that names stages it knows are
// registered ignores it; a caller whose names come from a file it did not write
// reads it and says what it could not run. A name leaves `want` only when a
// stage really answered it, so "not a stage of this door" and "not a stage"
// are both answered here, and neither is lost.
func stagesNamed(e *initEngine, names ...string) (stages []initflow.Stage, unanswered []string) {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	byName := map[string]initflow.Stage{}
	for _, st := range initStages(e) {
		byName[st.Name()] = st
	}
	for _, name := range initflow.Names() {
		if !want[name] {
			continue
		}
		st, ok := byName[name]
		if !ok {
			continue
		}
		delete(want, name)
		stages = append(stages, st)
	}
	return stages, slices.Sorted(maps.Keys(want))
}

// converge runs the converge's default and --firebase-project modes through the
// loop and maps its result to what init returns.
//
// This is the apply phase (W3.5, reconciliation F12): the wizard's questions
// were the input phase, one run of the loop over wizard_stage.go's stage, and
// they are all answered by the time runInit gets here. What this run's order
// decides is what is applied and in what order — the canonical one
// (initflow.Names), not the order the questions were asked in.
func (e *initEngine) converge(ctx context.Context) error {
	e.openEarly()
	defer e.endEarly()
	e.reposState.count, e.reposState.countEnd = e.readingRepos, e.readingDone
	// TN1's stop, at the head of the engine and before anything of this run
	// touches the installation (F16): a project the managed read answers is not
	// managed is refused here, with the one command that flags it, and the
	// steps below — every one of which either reads the installation's own
	// files or writes them — are not reached at all.
	if err := e.requireManagedInstallation(); err != nil {
		return err
	}
	// A layer file that is broken, or that nothing says the origin of, refuses
	// the run here, before it writes anything (settleUnrecordedLayer).
	if _, _, _, err := localLayer(e.lc); err != nil {
		return err
	}
	if err := e.settleUnrecordedLayer(ctx); err != nil && !errors.Is(err, errReposMoveOwed) {
		return err
	}
	// D2215's rewrite, and R6's currency with it, in the same place and for the
	// same reason: an explicit --budget is a figure the record has to agree
	// with before this run's own apply carries it to the alert, and the figures
	// the plan is made from are settled before the first stage plans anything.
	// Only the two fences return from it, and each of them ends the run.
	if err := e.settleExplicitBudget(ctx); err != nil {
		return err
	}
	// The owner's own local config, read before anything else this run does and
	// before the first stage plans (update_catalog_guard.go): every image
	// catalog entry this release will refuse is named here, and the one entry
	// whose fix is unambiguous — a pin to a branch the repository no longer has
	// whose file the default branch also has — is fixed in the file itself. It
	// touches nothing in the installation's cloud (a rebuild stages the branch head
	// later, under its own lease) and it can fail nothing, so it is safe with
	// runs in flight and never a step the one command the upgrade
	// is can be stopped at.
	e.guardCatalogEntries(ctx)
	e.announceAlreadySetUp()
	stages := initStages(e)
	e.r.review = &runReview{cover: e.cover, firebase: e.firebaseVerified, owner: e.owner, screen: e.reviewScreen, access: e.accessOnScreen}
	e.gateEarly(ctx)
	// The repository this run is about to onboard joins the local config
	// before the first stage plans, so the installation stage's own apply
	// names its jobs in the credentials service's table (the same run grants
	// them roles/run.invoker on that service: makeOnboardingRepoEntry).
	e.makeOnboardingRepoEntry()
	// The project's published image catalog is read here, once, before the
	// first stage plans: the installation's profile jobs are composed from the
	// effective catalog, and that is the one the launcher resolves a launch
	// against, so the deployer's job set and the launcher's cannot come apart
	// (F13). It is before createDefaultJobShapes because that step composes the
	// spec this run holds, and after the guard above for the reason everything
	// here is after it: this is a read of the project, and the guard has
	// already refused a project this release may not write to.
	e.r.settlePublishedCatalog(ctx, e.lc)
	// The spec was built before the node was read: recompose its profile jobs
	// from the effective catalog, or the retirement deletes the node default's.
	if next, err := installOptions(e.r.o, e.lc); err == nil {
		e.spec.ProfileJobs, e.spec.EnableVertex = next.ProfileJobs, next.EnableVertex
	}
	// The default job shape of every provider this project's repositories
	// use joins the local config here, before the first stage plans, so that
	// the installation stage — the one that turns profiles into project jobs —
	// deploys their jobs in this same update (S5). It is after the onboarding
	// entry above so that the repository this run onboards is one of the
	// providers in use, and before the loop for the reason syncAccess is
	// below it: the config every stage of this run reads is the one this run
	// writes.
	e.createDefaultJobShapes(ctx)
	// The managed project's read, once for the whole run: it is what the run's
	// one confirmation and the steps the gate does not judge ask about
	// (update_managed.go's gateRun), and it is made before the first stage so
	// that a run whose gated stages all have nothing to do still has the
	// answer. Its error is the --ask refusal (a managed project's prompts asked
	// for where nobody can answer them): it stops the run here, before the
	// first stage, and it is never a fallback to the verdict.
	if err := e.gateRun(ctx); err != nil {
		return err
	}
	// The roles step, once for the whole run and before the first stage plans
	// (update_access.go, RS3): the installation's member lists and the grants
	// node are reconciled here, and the spec every stage below builds carries
	// the lists the node says. It is before the loop rather than a stage of its
	// own because it changes what the run's OWN applies carry — the
	// installation stage is the first of them, and a step that ran beside it
	// would leave that apply on the lists the file remembered.
	if err := e.syncAccess(ctx); err != nil {
		return err
	}
	// What this release stops, before anything of it is applied (R8): the
	// repository's three lines and the installation's two, printed here so that
	// they are on screen before the run's own confirmation and before any stage
	// writes. It refuses nothing, asks nothing and cannot fail the update.
	e.announceBudgetStops(ctx)
	// And R10's lines about the runs' identity, which this release moves onto
	// the credentials service: printed here, before the note about the runs in
	// flight and before any stage writes, so a person reads what changes for
	// the people who launch before the update makes the change (LM14).
	e.announceIdentityMove(ctx)
	// And the word that is not a budget mode any more leaves this machine's own
	// config here, in place and said out loud (D3022, F22): the loader lets the
	// file that says it load, so this write is where the word goes, and it is
	// before the first stage for the reason the catalog guard above is — every
	// stage of this run reads the config this run writes.
	e.rewriteLocalBudgetMode()
	// And the pause block's retired switch leaves it the same way, one member
	// over (T1 of docs/credsrv-on-exhausted/): `mode: off` becomes the
	// on_exhausted list the credentials service reads, so no file of a release
	// ahead keeps a setting this one retired.
	e.rewriteLocalPauseMode()
	// And the retired claude_account_aliases block leaves it.
	e.removeLocalAccountAliases()
	if e.lc != nil {
		if line := continueSpendLine(e.lc.Pause); line != "" {
			e.r.note(line)
		}
	}
	// And the Bitbucket proxy key, which admits nothing any more (D3905).
	e.removeProxyKey()
	// What the policy does not admit is named before P5 deletes a profile's
	// allow_repos, the last local trace of it.
	e.nameUnadmittedRepos(ctx)
	// And the profile keys a profile no longer has (job-model P5).
	e.removeRetiredLocalJobShapeKeys()
	// The routing migration's own report, and it is here for the reason the
	// lines above are: what each repository's runs go out on, and every change
	// the migration makes, are read before the update makes any of them. It is
	// asked here rather than by the stage that publishes the table because that
	// stage is not every run's — a config that names no database runs none at
	// all — and the tail that writes the table reads the answer this line
	// computed (update_routing_migrate.go).
	// A person's own pool goes first before the table is published or migrated.
	e.putLauncherPoolFirst(ctx)
	e.r.routingMigrationFor(e.lc)
	// The retired routing keys leave the published layer before any stage
	// resolves against it: this release refuses a layer that writes one
	// (update_layer_routing.go).
	if err := e.stripTheLayerFirst(ctx); err != nil {
		return err
	}
	// The door's note about the runs that are running while it converges, and
	// the last thing the run prints before its own confirmation and before any
	// stage writes: a person deciding whether it is safe to update now reads it
	// before the update starts rather than after. It refuses nothing, asks
	// nothing, and asks no run to finish first, and it is silent when there is
	// nothing running — the step before this one computes its node and leaves it
	// to the installation root's apply rather than writing it (syncAccess).
	if err := e.announceRunsInFlight(ctx); err != nil {
		return err
	}
	e.openEarly()
	// The record as this door finds it, read before the first stage: what
	// clearAnsweredSteps drops when the run ends are the entries still
	// identical to these, so a step queued while the run was going — which no
	// stage of this run published — stays owed (D1563).
	e.readOwedBefore()
	// The run's own heading, and the section its steps are read under: a first
	// run's header went out with its first question (printRunHeader prints it
	// once either way), and everything the converge says on its own way here —
	// the roles step's warnings, the budget stops, the runs in flight — is
	// above the heading in the block it belongs to, so what a reader sees under
	// it is the steps themselves.
	e.r.printRunHeader(e.lc.Name, "")
	fmt.Fprintln(e.r.w, e.r.qs.Header(convergeSection(e.r.o)))
	// The closing line is printed by outcome, after the tail steps have each
	// said their own line (D3474): the line counts what changed, and the steps
	// it counts include those.
	opts := e.options()
	opts.DeferClosingLine = true
	// Past the refusals: from here the update publishes the shared config at
	// its end, however it ends.
	e.r.sharedOwed = e.r.deferShared
	res, err := e.r.runStages(ctx, stages, opts)
	e.settleEarlyBuilds(ctx, res)
	// A run refused before its preview still has the early line up.
	e.endEarly()
	e.flushWarnRepeats()
	// The steps this run answered are steps nothing owes any more: `update`
	// runs every stage, and the entries of the stages it ran successfully are
	// cleared here and nowhere else (D1567). It is after the loop because the
	// answer is per stage — a stage that failed or that was blocked behind one
	// leaves its step owed — and it never touches a catalog build, which
	// `update` does not run (D1577).
	e.clearAnsweredSteps(res)
	// The write below is the project's, and a run whose update lease is another
	// machine's has none to make (UP1b, D3478): the stages' gate is behind it,
	// and the last stage's own Terraform command may be the one it lost the
	// lease under, so the check is asked once more here and the run carries on
	// without it. Nothing is lost by skipping it — the routing table is one the
	// next update migrates (update_routing_migrate.go).
	if lost := e.r.leaseHeld(ctx); lost != nil {
		fmt.Fprintln(e.r.notes(), lost)
		return e.outcome(ctx, res, err)
	}
	// MG2's own write: the routing table is what a repository's root is applied
	// with, so the run that migrates may not carry it in the config it plans
	// from. Every stage that plans an apply is behind this line
	// (update_routing_migrate.go has the whole argument).
	e.migrateRouting(res)
	if err == nil && res != nil && !res.PlanOnly && res.Failed == nil {
		e.settleGrades()
	}
	if err == nil && res != nil && e.r.o.planOnly && res.Failed == nil {
		e.planOnlyReview(ctx, res.Stages)
	}
	return e.outcome(ctx, res, err)
}

// convergeSection is the heading the converge's own steps are read under, and
// it follows what the run does: a run that applies says so, and --plan-only,
// which shows what would be applied and applies nothing, does not.
func convergeSection(o *initOptions) string {
	if o.planOnly {
		return "Planning"
	}
	return "Applying"
}

// tailStep runs one of the converge's tail steps and draws it as a step line
// (D3474). The loop's stage lines have all printed by the time these run, and
// the answer a repeat update owes the person reading it is which of them had
// anything left to write: a tail step that printed nothing reached its end
// with the world already what it derives, and it is drawn unchanged rather
// than left silent.
//
// The step runs with the run's own writer diverted, so the lines it printed
// stand under its own line, whole as the step wrote them (report.Step.Wrote),
// and a step that printed none ends unchanged. A warning is not a change: these
// steps warn when a write they meant to make did not land, so a step that
// recorded one ends warned, with its warning printed where it always was.
//
// Outside the update door there is no line to draw: every one of these steps
// is `update`'s own (each guards on the door itself), so a `setup` run would
// otherwise print a column of unchanged lines for steps that are not its to
// take at all. A run that planned is the same — it wrote nothing and its tail
// steps did nothing — and so is a run with no reporter.
func (e *initEngine) tailStep(name string, run func()) {
	r := e.r
	if r.rep == nil || r.o.planOnly || r.o.doorName() != updateDoor.name {
		run()
		return
	}
	defer e.flushWarnRepeats()
	step := r.rep.Step(name)
	held, warned := r.w, len(r.res.Warnings)
	res := tailResult{Name: name, State: initflow.Done}
	var out bytes.Buffer
	r.w = &out
	run()
	r.w = held
	lines := printedLines(out.String())
	if len(lines) == 0 || len(r.res.Warnings) > warned {
		// The warning, or whatever else the step said before it stopped, goes
		// where it was printed before, under the step line.
		fmt.Fprint(r.w, out.String())
		if len(r.res.Warnings) > warned {
			res.Warned = true
			e.tailResults = append(e.tailResults, res)
			step.Warned("")
			return
		}
		e.tailResults = append(e.tailResults, res)
		step.Unchanged("")
		return
	}
	res.State, res.Summary = initflow.Changed, tailSummaries[name]
	e.tailResults = append(e.tailResults, res)
	// What the step wrote is in the log; the screen keeps the lines a person
	// must read (screenLine) and otherwise the step's summary.
	var kept []string
	for _, l := range lines {
		if screenLine(l) {
			kept = append(kept, l)
		} else {
			fmt.Fprintln(r.progress(), "  "+l)
		}
	}
	if len(kept) > 0 {
		step.Wrote(kept)
		return
	}
	step.Done("")
}

// tailResult is what a tail step ended as, for the update summary block. A
// warned or unchanged step has no Summary, so the screen keeps its own words.
type tailResult struct {
	Name    string
	State   initflow.State
	Warned  bool
	Summary string
	Todo    []string
}

// tailSummaries is the summary of every tail step that can change something,
// at most 60 characters. A step that only warns or owes has none.
var tailSummaries = map[string]string{
	"Raising the budget mode":                          "raised the budget mode",
	mobileServiceStep:                                  "mobile service deployed",
	consumerKeyStep:                                    "published the phones' reply key",
	macSweepStep:                                       "retired unused phone keys",
	jobShapeKeysStep:                                   "removed retired policy keys",
	"Converging the creation fact":                     "recorded the creation fact",
	"Publishing the project's admins":                  "published the project's admins",
	"Copying workflow secrets":                         "copied workflow secrets",
	"Writing the installation's locations":             "data locations recorded",
	"Recording the credentials service's first deploy": "recorded the first service deploy",
	"Backfilling run summaries":                        "backfilled run summaries",
	"Folding the checkout's backlog":                   "folded the checkout's backlog",
	"Moving the orchestrator queue":                    "moved the orchestrator queue",
	"Rebuilding the run index":                         "rebuilt the run index",
	"Moving repository jobs":                           "moved repository jobs",
	"Filing resolved issues":                           "filed resolved issues",
}

// printedLines is what a tail step wrote on the run's writer, as the lines a
// step carries under it: one per non-blank line, trimmed.
func printedLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// outcome maps a loop result to init's error, keeping the exit codes the
// engines always had: an engine's own error is returned as it is (its
// ExitError code, else 1), a refusal before anything ran is a user error
// (1), and a run that is unfinished only because the user has to act is 1
// too. Only an engine's coded remote failures are 2. With --json the
// result is printed first, whatever the outcome, so CI gets the account.
//
// The creation fact is recorded here, at the top, and not after the loop
// returned: markCreated only ever warns (an unmarked project is the
// fail-closed direction), and a warning is appended to the result the print
// encodes — so a marker warning recorded after it would reach stderr alone,
// while a --json consumer updating its account read an empty warnings array
// (TestMarkCreatedWarningsAreInThePrintedResult). It is still after the loop's
// own stages, so the project stage has set r.res.Created by the time it runs,
// and it still never changes the outcome.
func (e *initEngine) outcome(ctx context.Context, res *initflow.Result, runErr error) error {
	r, o := e.r, e.r.o
	if res != nil {
		r.res.Stages, r.res.LeftForYou, r.res.Failed, r.res.Note = res.Stages, res.Left, res.Failed, res.Note
	}
	e.markCreated(ctx)
	if e.envErr != nil || runErr != nil || res.Failed != nil {
		if r.madeTheProject() {
			// Only a finished setup takes the roles back (removeDefaultAccountRoles).
			r.warn("Google's default service accounts may still hold a primitive role; fugaro doctor names the gcloud line that removes it")
		}
		r.flushShared(ctx)
		if e.envErr == nil {
			e.warnListsUnapplied() // before printResult, so that --json carries it
		}
	}
	switch {
	case e.envErr != nil:
		_ = r.printResult()
		return e.envErr // as init always refused: the problem and its fix
	case runErr != nil:
		_ = r.printResult()
		return userErr("%v", runErr)
	case res.Failed != nil:
		// Only this one is the error the account has just printed (its step
		// line, the log's path, the command that resumes the run), so only this
		// one is marked as read. A run that failed and then stopped for
		// something else returns that something else above, and it is the only
		// statement of how to unblock the run — a refusal's "needs a real
		// terminal … or pass --yes" — so it reaches the screen like any other
		// command's error (TestARefusalAfterAFailureStillSaysHowToUnblockIt).
		//
		// A run that only planned is neither: the loop prints its stages as rows
		// and opens no step at all (record answers while it is executing, and
		// only converge sets that), so its failure has no step line, no reason,
		// no log's path and no command that resumes the run anywhere on the
		// screen. Nothing printed it, so main's line is the only place it is
		// said (TestFailureLineIsPrintedOnlyUnderALog/a_failed_plan-only_run).
		_ = r.printResult()
		// The closing line the loop left here (DeferClosingLine): a stopped run
		// has no tail steps to wait for, and the line that says what it stopped
		// at is the run's last word as it always was.
		e.endScreen(res)
		if res.PlanOnly {
			return res.Cause
		}
		return r.failureShown(res.Cause)
	}
	// A setup that stops at the billing pause keeps the project it made, and a
	// created project's default accounts keep their primitive roles until the
	// resumed setup takes them back (removeDefaultAccountRoles is a finished
	// setup's, and this run is not one). The failed run above says so; this is
	// the pause's own line, and it is before printResult so --json carries it.
	if r.madeTheProject() && r.pausedForBilling() {
		r.warn("Google's default service accounts may still hold a primitive role; fugaro doctor names the gcloud line that removes it")
	}
	// And D1548's, on the same path and for the same reason: the converge has
	// applied everything it had, and the mode a managed project's runs read is
	// raised here or on no run at all (update_budget_mode.go). It returns no
	// error — every state that leaves the mode as it is is a warning or
	// silence, because nothing may fail an update the HARD RULE makes the
	// whole upgrade — so it is a statement and not a branch, and it is before
	// printResult for the reason the two above are: what it printed and
	// recorded belongs to this run's result.
	e.removeDefaultAccountRoles(ctx)
	e.tailStep("Raising the budget mode", func() { e.raiseBudgetMode(ctx) })
	if e.r.o.doorName() == updateDoor.name && !e.r.o.planOnly {
		e.capsStillUpdates(ctx)
	}
	// And U6a's: the two dead values a release behind this one left on an
	// enrolled repository's default branch — the plugin pin in
	// .claude/settings.json and budget.mode: off in fugaro.yaml — each get one
	// notice line naming the file and the exact edit (D3340). Nothing is
	// written: the diff offer and the line's removal are gone, and the value is
	// the repository's own change to make. It is here with the raise above
	// because both are steps of the update door's and neither may fail an
	// update (the HARD RULE).
	e.tailStep("Naming the values a release behind left", func() { e.noticeRepoValues(ctx) })
	// And X5's of docs/model-credentials-routing: the removal of the retired
	// routing keys offered, as a diff, out of every enrolled repository's file,
	// which its own owner commits or does not (update_layer_routing.go; the
	// layer's own documents were rewritten before the first stage). It is here
	// with the notices above because it is the same kind of step — one pass over
	// the enrolled list, and no state of it may fail an update (the HARD RULE).
	e.tailStep(layerRoutingStep, func() { e.rewriteLayerRouting(ctx) })
	// And P2's of docs/job-model (F8): the retired profile keys out of the
	// published policy in place, with no version bump, so a run and a service of
	// the release behind keep reading the node (update_profile_keys.go). It is
	// after the policy stage for the reason the notices above are — the node it
	// rewrites is the one this run already published — and it may not fail an
	// update either: the keys it could not remove are ones this release still
	// reads.
	e.tailStep(jobShapeKeysStep, func() { e.removeRetiredJobShapeKeys(ctx) })
	// And U4's of docs/fixes-after-0-43-0-followups (D4470): review-signing keys
	// a removed account left in the bundle, named from this run's own reading of
	// it (review_signing_orphans.go). It reads nothing more and writes nothing.
	e.tailStep(reviewSigningOrphansStep, func() { e.nameReviewSigningOrphans() })
	// And D1543's: the creation fact a release behind left at version 3 carries
	// the image build count this one no longer bounds a build by, and a fact is
	// migrated where it was written (update_marker_version.go). It converges
	// the installation this run reaches — nothing marks a project here any more
	// (TN1) — and the step itself does nothing where the fact is already this
	// release's. Like the two above it returns no error — a fact left behind is
	// one this build still reads — and it is before printResult for the same
	// reason.
	e.tailStep("Converging the creation fact", func() { e.convergeMarkerVersion(ctx) })
	// And D1940's: the roster's project-scoped admins, published for the intake
	// that admits a caller to the shared prefix and may hold no database role
	// (update.go's writeAdminList). It is here for the reason above — the
	// converge has applied everything it had, so the roster it reads is the one
	// this run leaves behind — and it returns no error either: the list is a derived
	// object, and failing an upgrade over one is what the HARD RULE forbids.
	e.tailStep("Publishing the project's admins", func() { e.writeAdminList(ctx) })
	// And the orchestrator state node's own size (update_orchestrator_size.go):
	// a node above 90% of its cap is the state the daemon stalls in, and the
	// update is the one run every installation has, so the line a person reads
	// before it stalls belongs here. It only reads, and like the step above it
	// returns no error — a node that could not be read is silence, and the
	// daemon's own compaction clears the ordinary case (the HARD RULE).
	e.tailStep("Checking the orchestrator state's size", func() { e.reportOrchestratorSize(ctx) })
	// And D2795's three, once the credentials service this run deployed exists
	// and has its address (update_mobile.go): none of them fails the upgrade.
	if e.mobileWanted() {
		e.tailStep(mobileServiceStep, func() { e.deployMobileService(ctx) })
		e.tailStep(consumerKeyStep, func() { e.publishConsumerKey(ctx) })
	}
	e.finishMobileChoice(ctx)
	e.tailStep(macSweepStep, func() { e.retireOrphanedMACKeys(ctx) })
	// And D3325's: every workflow secret's project copy moves into the
	// `fugaro_p_` grammar the intake writes and the credentials service serves,
	// as the operator (update_workflowsecrets.go's copyWorkflowSecretsToGrammar).
	// It is here for the reason the eight around it are — the converge has
	// applied everything it had, so the project-wide containers it reads are the
	// ones this run leaves behind — and it returns no error either: a name that
	// was not copied keeps its mount and its copy, and the next update copies it
	// (the HARD RULE, G4).
	e.tailStep("Copying workflow secrets", func() { e.copyWorkflowSecretsToGrammar(ctx) })
	// And D3087's: where the installation's located things are, read from the
	// cloud and written down in this machine's own config (LP14 of
	// docs/location-preference/, docs/location-preference/record.md). It is
	// here for the reason the seven above are — the converge has applied
	// everything it had, so what this reads is the installation this run
	// leaves behind — and it is receptive rather than authoritative: nothing
	// reads the block back as an input (R5), so a record that could not be
	// written or read is a warning and never a failed upgrade (the HARD RULE),
	// and it never asks a question. It is the one step here whose writer is
	// both doors — `fugaro setup` creates the installation whose record this
	// is, and `fugaro update` is the command that keeps it true.
	e.tailStep("Writing the installation's locations", func() { e.recordLocations(ctx) })
	// And R1's: the time this installation's credentials service first ran a
	// release that signs the repository claim, written into this machine's own
	// config for the release that drops the repository table to read (T13 of
	// docs/credentials-identity-repo). It is here for the reason the eight
	// above are — the converge has applied everything it had, so the service
	// the record dates is the one this run leaves behind — and it is here
	// rather than where the block is written because that write comes before
	// the apply: a record made there would date a deploy the apply may never
	// make. It never moves a value already there, and a record it could not
	// write is a warning and never a failed upgrade (the HARD RULE).
	e.tailStep("Recording the credentials service's first deploy", func() { e.recordRepoClaimDeploy() })
	// And D2966's: the run summaries the runs before this release have none of,
	// created in place so `runs ls` reads two objects a row instead of three
	// (update_summary.go). It is here for the reason above — the converge
	// applied everything it had, so the runs it walks are the ones this run
	// leaves behind — and it returns no error either: a summary is a derived
	// hint, and failing an upgrade over one is what the HARD RULE forbids.
	e.tailStep("Backfilling run summaries", func() { e.backfillRunSummary(ctx) })
	// And D2716's: the checkout's docs/backlog/ folder, folded into the
	// project's standing backlog once (update_backlog.go). It is here for the
	// reason the four above are — the converge has applied everything it had, so
	// the installation it writes into is the one this run leaves behind — and it
	// returns no error either: the folder is history the moment it is folded, and
	// a checkout whose folder could not be folded is a warning on a run that
	// otherwise converged, never a reason to fail one (the HARD RULE). It is the
	// one step here that reads the checkout this run was started in, and the one
	// that does nothing at all outside one.
	e.settleQueuePerson(ctx)
	e.tailStep("Folding the checkout's backlog", func() { e.foldBacklog(ctx) })
	e.tailStep("Moving the orchestrator queue", func() { e.moveOrchestratorQueue(ctx) })
	// And RI5's: the run index an installation of an earlier release has never
	// built, marked for a rebuild and started once (update_runindex.go). It is
	// here for the reason the six above are -- the converge has applied
	// everything it had, so the installation this run leaves behind is the one
	// whose index is walked -- and it returns no error either: the index is a
	// derived object, the mark it leaves is what every later sweep continues on
	// its own, and failing an upgrade over one is what the HARD RULE forbids.
	e.tailStep("Rebuilding the run index", func() { e.reindexRunIndex(ctx) })
	// And the read of every enrolled repository's spec (update_jobimages.go): it
	// moves no job any more, and what it could not read is a line, never a
	// failed upgrade (the HARD RULE).
	e.tailStep("Moving repository jobs", func() { e.reconcileRepoJobs(ctx) })
	// And T-RU5's, the sixth and last: what this release fixes about the
	// project's filed issues, which is a step of the run and not of the door
	// (update_resolved.go) because --json's document carries it and is printed
	// on the next line. It is reached on the same path the five above are —
	// the converge applied everything it had — and it is the one of the six
	// that no mode has to exclude twice: what it writes to the shared store is
	// the store's own guarded write, and what it prints is a line nobody has
	// to act on.
	e.tailStep("Filing resolved issues", func() { r.updateResolved(ctx) })
	// The run's closing line, and it is here rather than where the loop ends
	// (DeferClosingLine, D3474): the tail steps above are steps of this run,
	// each with its own line, and the line that counts what changed prints
	// once they have all ended. It is the run's own last word before the two
	// announcements below, exactly as it was when the loop printed it.
	r.flushShared(ctx)
	e.warnListsUnapplied()
	e.endScreen(res)
	if err := r.printResult(); err != nil {
		return err
	}
	// The run's last line, on the door whose job it is to say it: what filing
	// an issue on GitHub needs (`gh`), and that nothing else about issues does.
	e.announceGhHint()
	// And the other end-of-run line, for the installation set up outside any
	// checkout: how a repository is enrolled, which only a run that converged
	// says (announceEnrolNote). It is here rather than above the steps because
	// a run that fails was asked for no repository, and a line telling its
	// reader to enrol one belongs to no failure.
	e.announceEnrolNote()
	if len(res.Left) > 0 && !o.planOnly {
		return &notFinished{userErr("%s is not finished: %d step(s) left for you, listed above", o.doorProgram(), len(res.Left))}
	}
	return nil
}

// recordLocations is D3087's step: the converge reads where the installation's
// located things are and writes the answer into this machine's own project
// config as the `locations` block (docs/location-preference/record.md).
//
// It is a record and never an input. Every plan asks the cloud itself for the
// thing it is about (R5), so nothing here decides anything: a record that is
// wrong, stale or hand-edited changes no plan, no import and no apply, and a
// member the cloud could not be read for is left absent rather than guessed at.
// The one reader is `fugaro doctor` (LP12), which prints where the data is.
//
// Nothing here may fail the run, for the reason update.go's writeAdminList may
// not: this is a step of the upgrade, and a record that could not be written is
// a record the next `fugaro update` writes. Every state is therefore a warning
// or silence, and which of the two is the state's own answer. The states a
// recording never started in — no local config file of this machine's own (a
// shared selection), no cloud clients at all (a run that never opened the
// installation), no Firebase project, no Firestore client to read with — are
// silence: nothing was read and nothing failed, and a config that cannot reach
// its own project's cloud is the config the record would say nothing about. A
// read that WAS made and came back an error, and a file that refused the write,
// are warnings, because there the record is missing and a person is owed the
// reason. It asks nothing (docs/no-prompt-policy/): a run has already answered
// every step it was going to by the time the converge applies, and a question
// here would be asked at the one moment nobody is looking.
func (e *initEngine) recordLocations(ctx context.Context) {
	r, o := e.r, e.r.o
	// A run that planned wrote nothing at all, and one whose stages left
	// something for the person has not converged the installation: the record
	// is written by the run that applied everything (as writeAdminList's left
	// guard says), and the leftovers are named above so the next run is the one
	// that writes it.
	if o.planOnly || len(r.res.LeftForYou) > 0 {
		return
	}
	// The file this machine's own config is in, as the converge wrote it
	// (writeLocalConfig) — the path of the file the write below reads again,
	// and not the converge's copy of what is in it. A shared selection has
	// none, and an installation reached through one has no record of its own
	// to keep.
	path := r.res.Config
	if path == "" || e.lc == nil || e.c == nil {
		return
	}
	fp := e.firebaseProject()
	if fp == "" {
		return
	}
	// The Firestore client is the CLI's own REST client rather than one of
	// Clients' (internal/infra's ObserveInputs), so it is built the way the
	// Firebase stage builds it — one construction, so a fake endpoint and a
	// real credential resolve here exactly as they do there.
	//
	// Not building it is silence and not a warning, for the reason the guard
	// above is: this step's whole input is a read of the installation's cloud,
	// and a client Fugaro cannot build at all is a config with no Firestore to
	// read (a machine whose config carries no endpoint for it, or no
	// credential) — a run with nothing to say about where anything is rather
	// than a run whose recording failed. A converge that could not reach
	// Google's APIs fails long before this step, and doctor's own row says this
	// machine has no record yet, which is what is true of it.
	fs, err := r.firestoreStep(ctx, e.lc, fp)
	if err != nil {
		return
	}
	obs, err := infra.ObserveLocations(ctx, infra.ObserveInputs{Clients: e.c, Firestore: fs.FS, Spec: e.spec, FirebaseProject: fp})
	if err != nil {
		r.warn(fmt.Sprintf("the locations record was not written: the installation's located things could not be read (%s), so the config keeps the record it has", safetext.FieldErr(err)))
		return
	}
	record := recordedLocations(obs)
	changed, err := r.writeRecordedLocations(record, path)
	if err != nil {
		r.warn(fmt.Sprintf("the locations record was not written: %s", safetext.FieldErr(err)))
		return
	}
	// The line is the reason the file a person may open afterwards changed, so
	// it is said exactly then: a converge that read the same installation again
	// writes the same record, and repeating it every update would be a line
	// about nothing happening. It goes to the run's own writer, as the admin
	// list's line beside it does: the steps of the converge have all ended by
	// here, so a stage's detail writer is no longer a place a person reads.
	if changed {
		if line := recordLine(record); line != "" {
			fmt.Fprintf(r.w, "%s\n", line)
		}
	}
}

// writeRecordedLocations writes the record the converge just read off the cloud
// into this machine's config, through the one writer every local-config write
// goes through, and only when it changes the file. It says whether it did, which
// is what the caller's line about the record is owed to.
//
// The document is built from the file as it is at this moment and not from the
// engine's own copy of the config, for the reason init_compute.go's batch block
// is (the same read, the same parse, the same one member set): the file is
// written by more than one engine of a run, and the other writers write from
// copies that never reach this one. The repository stage resolves a checkout's
// entry and writes it from the config IT read (init.go's repoEngine,
// loadRepoConfig and writeRepoConfig — base_branch, the checkout's workflows,
// the flags an earlier run of the entry's own), and refreshLocalOptIn writes
// the batch block from a read of its own. initEngine's e.lc was loaded before
// any of them, so a record written from it would put the whole entry back to
// what the run found — silently undoing the repository stage's own write in the
// same command. Reading here is what makes the step a writer of one member.
//
// The unchanged check is the writer's own, made here so that the ordinary case
// is silent: an installation whose record this run rewrote with what it read is
// an installation whose file does not change, and a converge that printed a
// diff of the file twice for nothing would be noise on every update. It is the
// same comparison writeLocalConfig makes, for the same reason.
func (r *initRun) writeRecordedLocations(record *localcfg.Locations, path string) (bool, error) {
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return false, err
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return false, err
	}
	next := *cur
	next.Locations = record
	r.readFromCloud("locations")
	data, err := next.Marshal()
	if err != nil {
		return false, err
	}
	// old is the two halves joined, whose key order a fresh render does not have.
	if sameConfig(path, old, data) {
		return false, nil
	}
	if err := r.writeLocalConfig(&next, path, old, true); err != nil {
		return false, err
	}
	return true, nil
}

// firebaseProject is the Firebase project the installation's Firestore database
// and default Realtime Database live in: the one the config records, else the
// one this run was pointed at (--firebase-project), else the installation's own
// GCP project, which is the pair setup makes one project (D7). It is empty only
// for a config that names no project at all, and a run with no Firebase project
// is a run with no located thing to read.
func (e *initEngine) firebaseProject() string {
	if e.lc == nil {
		return ""
	}
	var recorded string
	if e.lc.Budget != nil {
		recorded = e.lc.Budget.FirebaseProject
	}
	return cmp.Or(recorded, e.r.o.firebaseProject(), e.lc.GCPProject)
}

// recordedLocations is one observation as the record's block. Every member the
// cloud answered for is written, and a thing that does not exist, a thing the
// read could not be made for and a thing this installation has none of all come
// out the same way: absent, which is what the block says for "not known yet".
func recordedLocations(obs infra.Observed) *localcfg.Locations {
	l := &localcfg.Locations{
		Firestore: obs.Firestore.Location,
		RTDB:      obs.Database.Location,
		LogBucket: obs.LogBucket.Location,
	}
	// The three answers the observation gives for a set of containers are the
	// two words the block spells and a list of regions (localcfg
	// .SecretsReplication, whose writer and reader hold the same three).
	switch obs.Secrets.Replication {
	case infra.ReplicationAutomatic:
		l.Secrets.Kind = localcfg.ReplicationAutomatic
	case infra.ReplicationMixed:
		l.Secrets.Kind = localcfg.ReplicationMixed
	default:
		l.Secrets.Regions = obs.Secrets.Regions
	}
	if l.IsZero() {
		// Nothing was read: the record says nothing, which is the same
		// statement the block absent from the file makes. A nil block is what
		// omitempty drops, so an installation this run could read nothing of
		// gets the file it had rather than a written `locations: {}`.
		return nil
	}
	return l
}

// recordLine is the record as the one line the run says it wrote, or "" when
// there is no record. A person who sees their config change at the end of an
// update is owed the sentence that says why.
func recordLine(l *localcfg.Locations) string {
	if l.IsZero() {
		return ""
	}
	var parts []string
	for _, m := range []struct{ name, at string }{
		{"firestore", l.Firestore}, {"rtdb", l.RTDB},
		{"secrets", l.Secrets.String()}, {"log bucket", l.LogBucket},
	} {
		if m.at != "" {
			parts = append(parts, m.name+" "+m.at)
		}
	}
	return "recorded where the installation's data is: " + strings.Join(parts, ", ")
}

// notFinished is a run's own end with steps left for the user: it applied
// everything it had, the steps that remain are the person's, and that is exit
// 1 and not a failure. It is a type of its own rather than a plain userErr
// because the event feed tells the two apart with it (setup_events.go): a run
// with steps left ends its feed `done` with exit 1 — the hand-off a wizard
// draws — where a refusal ends it `error`, and this error and the refusals
// above it are otherwise the same error with the same code.
type notFinished struct{ error }

func (e *notFinished) Unwrap() error { return e.error }

// planned is the one-line summary of the installation plan the engine
// just showed, if it showed one.
func (e *initEngine) planned(c *infra.PlanCounts) initflow.Plan {
	if c != nil && *c != (infra.PlanCounts{}) {
		return initflow.Plan{Detail: c.String()}
	}
	if c != nil {
		return initflow.Plan{NothingToDo: true, Detail: "No changes"}
	}
	return initflow.Plan{}
}

// preflightStage is the environment check (stage 0): read-only, nothing to
// apply, and a failing check stops the loop with the check's own message,
// problem and fix in one line.
type preflightStage struct{ e *initEngine }

func (preflightStage) Name() string { return initflow.Preflight }
func (s preflightStage) Check(context.Context) (initflow.Status, error) {
	if err := s.e.environment(); err != nil {
		lf := initflow.Left{Stage: initflow.Preflight, Kind: initflow.LeftConsole, Text: err.Error()}
		return initflow.Status{State: initflow.NeedsYou, Detail: "the environment is not ready", Left: &lf}, nil
	}
	return initflow.Status{State: initflow.Done}, nil
}
func (preflightStage) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{NothingToDo: true}, nil
}
func (preflightStage) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	return initflow.Outcome{}, errors.New("the environment check changes nothing")
}
func (preflightStage) Verify(context.Context) error { return nil }
func (s preflightStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.Preflight, Kind: initflow.LeftConsole, Text: "fix the environment problem named above, then rerun", Commands: []string{selfCommand() + " " + s.e.r.o.doorName()}}
}

// engineStage is a stage that calls one of init's engines. The engines read
// the run's options (r.o.yes, r.o.planOnly) directly, so the adapter, not
// the engine, is where the loop's decision is enforced: during Plan and
// Apply r.o.yes is what the loop said (env.Yes: never true for a stage
// --yes does not cover, whatever the flag says) and Plan forces the
// engine's own plan-only mode.
//
// It cannot know without planning whether anything is missing, so its
// check says it plans when applied, and an apply that finds nothing is
// reported "No changes". Verify has nothing more to read: the engines
// apply the plan they showed and read the outputs back, and a failure
// there is the apply's own error.
type engineStage struct {
	e    *initEngine
	name string
	// skip is why the stage does not apply to this run ("" when it does).
	skip func() string
	// check, when set, is the stage's Check instead of skip, for a reply that
	// costs a read and so cannot be given without one: the Firebase stage's,
	// whose skip holds only while the Firebase root's state carries the run
	// index's composite indexes (RI2). It answers the same two states skip can
	// answer (skipped, will-do) and never an error for a read that did not
	// answer — a plain update must not fail over one (firebaseSkip).
	check func(ctx context.Context) (initflow.Status, error)
	run   func(ctx context.Context) error
	left  initflow.Left
	// leftFor, when set, is the stage's left-for-you as a function of the run's
	// own arm instead of one fixed line: the installation-2 stage has two, and
	// the command they name differs (--firebase-project's history job, the
	// catalog check job a plain update deploys), so one of them would send the
	// user to a command that does not do what the prompt says.
	leftFor func() initflow.Left
	// isolate makes the stage judge "No changes" and its plan line by what
	// it did itself, not by what the stages before it left in the run's
	// result (the second installation apply, after the Firebase root's).
	// The run's result still accumulates both.
	isolate bool
	// did, when set, is what the engine did besides applying Terraform (the
	// installation stage's new-machine run writes the local config and applies
	// nothing): a non-empty line makes the stage "changed".
	did     func() string
	applied bool
	changes *infra.PlanCounts
	// unchanged is whether the stage's engine found the root's inputs equal to
	// a stored fingerprint and planned nothing at all (D3464): the stage's own
	// line says so rather than "No changes", which is a plan that really ran.
	unchanged bool
	// declined, when set and non-empty, is the one line a stage that did
	// nothing this run says instead of "No changes": why the step is left as it
	// is. It is the Firebase stage's, whose no-flag arm may reach its steps and
	// find that this run may not take them (R2's project owner, billing), and
	// it is a detail on a stage that is DONE: the rest of the run carries on,
	// which is the whole point of the line. A stage with something only the
	// user can give leaves it as a *initflow.NeedsYouError instead, and one
	// that changed something says it with did.
	declined func() string
	// held is the repositories the run held before this stage
	// (initflow.HeldReporter, D3644), which the loop hands it at the stage's
	// own Check (Held). It is the stage's own record of them because the set
	// is read before Check and used again in Apply, and only the
	// credentials-service stage reads it: every other engine stage leaves it
	// as the zero value and is unaffected.
	held []string
}

func (s *engineStage) Name() string                 { return s.name }
func (s *engineStage) SelfConfirming()              {}
func (s *engineStage) Verify(context.Context) error { return nil }

// Held is the repositories the run held before this stage (initflow.Held): the
// credentials-service stage leaves the shared project jobs of the profiles that
// serve them as the installation holds them (newCredentialsStage's run).
func (s *engineStage) Held(held []string) { s.held = slices.Clone(held) }
func (s *engineStage) Left() initflow.Left {
	if s.leftFor != nil {
		return s.leftFor()
	}
	return s.left
}

func (s *engineStage) Check(ctx context.Context) (initflow.Status, error) {
	if s.check != nil {
		return s.check(ctx)
	}
	if why := s.skip(); why != "" {
		return initflow.Status{State: initflow.Skipped, Detail: why, Idle: true}, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: "plans when applied"}, nil
}

// with runs the engine with the options the loop's env allows, restoring
// them after.
func (s *engineStage) with(ctx context.Context, env initflow.Env, planOnly bool) error {
	o := s.e.r.o
	yes, plan := o.yes, o.planOnly
	defer func() { o.yes, o.planOnly = yes, plan }()
	o.yes = env.Yes
	o.planOnly = o.planOnly || planOnly
	res := &s.e.r.res
	// The installation root's own answer, cleared before this stage's run: a
	// stage that never reaches that root has nothing to repeat, and the value
	// the stage before it left would make it say "unchanged" about a root it
	// never planned (D3464). The guard's deferral is the same kind of answer
	// and is cleared with it (D3450): a stage whose run returns before the
	// installation root — the Firebase stage's no-flag decline, which never
	// plans one — would otherwise report the previous root's deferral line in
	// place of the reason it declined.
	s.e.r.rootSkipped = false
	s.e.r.extraCounts = infra.PlanCounts{}
	defer s.addExtraCounts()
	s.e.r.rootDeferred, s.e.r.rootDeferredLine = false, ""
	if !s.isolate {
		err := s.run(ctx)
		s.applied, s.changes, s.unchanged = res.Applied, res.Changes, s.e.r.rootSkipped
		return err
	}
	prevApplied, prevChanges := res.Applied, res.Changes
	res.Applied, res.Changes = false, nil
	err := s.run(ctx)
	s.applied, s.changes, s.unchanged = res.Applied, res.Changes, s.e.r.rootSkipped
	res.Applied = res.Applied || prevApplied
	if res.Changes == nil {
		res.Changes = prevChanges
	}
	return err
}

// addExtraCounts adds the stage's applies that res.Changes does not hold to
// the stage's own copy of the counts.
func (s *engineStage) addExtraCounts() {
	x := s.e.r.extraCounts
	if x == (infra.PlanCounts{}) {
		return
	}
	if s.changes != nil {
		x.Imports += s.changes.Imports
		x.Creates += s.changes.Creates
		x.Updates += s.changes.Updates
		x.Deletes += s.changes.Deletes
		x.Replaces += s.changes.Replaces
	}
	s.changes = &x
}

func (s *engineStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	if err := s.with(ctx, env, true); err != nil {
		return initflow.Plan{}, err
	}
	// A root the guard left for a later update (D3450) says so rather than
	// "No changes": the plan held a removal, and the reader has to know which
	// job holds it. NothingToDo keeps the step from reading as work.
	if line := s.e.r.deferredLine(); line != "" {
		return initflow.Plan{NothingToDo: true, Detail: line}, nil
	}
	// A second root of the stage may have a plan of its own.
	if s.unchanged && (s.changes == nil || *s.changes == infra.PlanCounts{}) {
		return initflow.Plan{NothingToDo: true, Detail: "unchanged: nothing it plans with has moved"}, nil
	}
	return s.e.planned(s.changes), nil
}

func (s *engineStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	if err := s.e.newMachineGuard(s.name); err != nil {
		return initflow.Outcome{}, err
	}
	if err := s.with(ctx, env, false); err != nil {
		return initflow.Outcome{}, err
	}
	switch {
	// The guard's own line for a root it left for a later update (D3450): the
	// step changed nothing, and what it says is which job the removal waits
	// for — read before the arms below, whose "No changes" would hide it.
	// (The retirement paths that set the same flag print their line as a note
	// of their own, so their roots carry no line here.)
	case s.e.r.deferredLine() != "":
		return initflow.Outcome{Detail: s.e.r.deferredLine()}, nil
	// A declined stage applied nothing at all — the line is set on the two arms
	// that return before the first apply — so it is read FIRST: the run's own
	// result accumulates what the stages BEFORE this one did (a `setup` from
	// nothing applies the installation root before the Firebase stage is
	// reached), and a declined line that waited for those counters to be empty
	// would never be the one the stage says.
	case s.declined != nil && s.declined() != "":
		return initflow.Outcome{Detail: s.declined()}, nil
	case !s.applied && s.unchanged:
		return initflow.Outcome{Detail: "unchanged: nothing it plans with has moved"}, nil
	case !s.applied && s.did != nil && s.did() != "":
		return initflow.Outcome{Changed: true, Detail: s.did(), Summary: "set up this machine"}, nil
	case !s.applied:
		return initflow.Outcome{Detail: "No changes"}, nil
	case s.name == initflow.CredentialsService:
		detail := "applied"
		if s.changes != nil {
			detail += ": " + s.changes.String()
		}
		return initflow.Outcome{Changed: true, Detail: detail, Summary: "credentials service updated"}, nil
	case s.changes != nil:
		return initflow.Outcome{Changed: true, Detail: "applied: " + s.changes.String(), Summary: resourcesChanged(s.changes)}, nil
	}
	return initflow.Outcome{Changed: true, Detail: "applied", Summary: "applied"}, nil
}

// resourcesChanged counts a replace once, though the plan counts it as a
// create and a delete. Only a plan of in-place updates reads "updated".
func resourcesChanged(c *infra.PlanCounts) string {
	return resourcesText(c.Imports+c.Creates+c.Updates+c.Deletes-c.Replaces, c.Imports+c.Creates+c.Deletes > 0)
}

func resourcesText(n int, changed bool) string {
	noun, verb := "resources", "updated"
	if n == 1 {
		noun = "resource"
	}
	if changed {
		verb = "changed"
	}
	return fmt.Sprintf("%d cloud %s %s", n, noun, verb)
}

// ensureCredentialsService writes the installation's credentials service into
// the installation root's tfvars, before the stage that plans that root. It is
// the one writer of that variable's EXISTENCE: `fugaro update` deploys the
// service on every installation, with no flag and no typed confirmation of its
// own (the owner's ruling of 2026-11-05, docs/credentials-service/default-on.md),
// so the block is part of the state the installation stage's own confirmed
// apply converges and not an opt-in. The image inside an existing block is not
// this function's: moving it onto this release's is the credentials-service
// stage's own step (moveCredentialsImage), which runs AFTER the policy stage,
// because the service reads the published node per call and refuses a node its
// own binary does not understand (the owner's ruling of 2026-11-10;
// initflow.CredentialsService has the order).
//
// Three jobs meet here, and which one runs is what the tfvars already carry:
//
//   - An installation whose tfvars carry NO block gets one, built from
//     infra.Credentials: the service's account and bundle container, the
//     installation's own database, and the job accounts that may call it. The
//     image is this release's, resolved and pinned by digest — the same
//     resolve, so the very first apply that creates the service already runs
//     the released image. This half has to run where it does and no later: the
//     block is what the repository stage reads to decide whether a job mounts a
//     model credential at all, so an installation that has none gets one before
//     that stage, and the stage that would otherwise deploy it runs after it.
//   - An installation that already HAS one keeps it, byte for byte, with its
//     job tables brought up to date with this machine's config. The block is
//     the record of a service that exists — its URL is the audience every
//     caller's ID token is minted for, and nothing on this side knows it — so
//     it is carried as it is found (init.go's prepare,
//     CarriedCredentialsService) and the apply that follows deploys exactly
//     what the earlier release wrote, image and all. The image's move is the
//     later stage's, and that is what makes an ordinary `fugaro update` the
//     whole upgrade: without it the recorded reference keeps naming the release
//     the service was created with, and the module's own decisions that read
//     the release out of it — credentials.tf's credentials_image_release, which
//     names the Cloud Run container port h2c at and above the release that
//     serves HTTP/2 — stay where they were.
//
// The secrets intake's block is the third job, and it is the one this function
// does not gate on the service at all: an installation whose tfvars carry no
// service block gets the intake whether or not the facts above let the service
// be deployed (ensureIntakeBlock), because the intake is a subcommand of the
// same released image and needs neither the job table nor the database. That is
// what makes `fugaro secrets` work on the installations the service cannot be
// deployed on at all.
//
// Three things it deliberately does not do:
//
//   - It deploys nothing in a coding agent's session or a development build.
//     The engine stages are PLANNED there rather than skipped, so resolving an
//     image would reach cosign and the registry with the operator's ADC. The
//     service is the identity that holds every model credential the
//     installation has, so the deploy is the owner's own act. A fresh workdir
//     still gets the blocks at the images the services run now
//     (carryLiveBlocks), and the plan that follows may change neither service.
//   - It makes no database call. The verifier list the block carries is
//     prepare's own member, written from the effective list a few steps later
//     (effectiveVerifiers, which is the tolerant read this writer must not
//     duplicate), so nothing here has to reach the budget backend.
//   - It does not fail a run that cannot deploy the service. An installation
//     with no Firebase backend, or with no repository job for the service to
//     admit, cannot carry it at all (infra.Credentials), and a registry or
//     cosign this run cannot reach is not a reason to stop the rest of the
//     upgrade: the deploy is what is missing, nothing is left stale, and the
//     next run tries again.
func (e *initEngine) ensureCredentialsService(ctx context.Context) error {
	if m := agentMarker(os.Getenv, e.r.stdinTerminal()); m != "" {
		return e.carryLiveBlocks(ctx)
	}
	if releaseVersion() == "" {
		// A development build resolves no released image (resolveCredentialsImage
		// refuses it), so there is nothing here for it to deploy: the recorded
		// block is left as it stands rather than made an error of.
		return e.carryLiveBlocks(ctx)
	}
	doc, _, err := e.recordedCredentialsImage()
	if err != nil {
		return err
	}
	if doc == nil { // no credentials_service in the installation's tfvars: this run deploys it
		// The intake first, and whatever the service's own facts answer below:
		// the two are one released image, and the intake needs neither a
		// repository job nor a Firebase database (IntakeSpec), so an
		// installation that cannot carry the service still gets the intake.
		if err := e.ensureIntakeBlock(ctx); err != nil {
			return err
		}
		skipGate := false
		if e.credentialsServiceRecorded() {
			// A service the machine's config records is live, and a fresh
			// workdir must not plan it away: with runs in flight the block
			// carries the image the service runs, as an existing block does.
			if why, byRuns := e.credentialsClaimGate(ctx); byRuns {
				image, deployed, liveWhy := e.liveImage(ctx, infra.CredentialsServiceName)
				switch {
				case liveWhy != "":
					return e.notDeployed("the credentials service", true, liveWhy)
				case deployed && infra.CredentialsServiceImageRelease(image) != releaseVersion():
					// Not "older": a live image newer than this binary, or one whose
					// release cannot be read, is carried too, never rolled back.
					if err := e.writeCredentialsBlock(image); err != nil {
						return err
					}
					e.sayServiceHeld(why, byRuns)
					return nil
				}
				skipGate = deployed
			}
		}
		return e.deployCredentialsService(ctx, skipGate)
	}
	_, err = e.writeCarriedCredentials(ctx, doc)
	return err
}

// carryLiveBlocks is a run that deploys nothing on a fresh workdir (a coding
// agent's session, a development build): the blocks the installation's tfvars
// lack are written at the image each service runs now, because tfvars with no
// block plan the live service and its bundle away. No release is resolved and
// no cosign runs, and the apply path then refuses a plan that changes either
// service (carriedBlockPlanChange), so the block can deploy nothing.
func (e *initEngine) carryLiveBlocks(ctx context.Context) error {
	if !e.credentialsServiceRecorded() {
		return nil
	}
	carried, err := e.carryLiveIntake(ctx)
	if err != nil {
		return err
	}
	if doc, _, err := e.recordedCredentialsImage(); err == nil && doc == nil {
		image, deployed, why := e.liveImage(ctx, infra.CredentialsServiceName)
		switch {
		case why != "":
			return e.notDeployed("the credentials service", true, why)
		case deployed:
			if err := infra.CredentialsInstallationFacts(e.lc); err != nil {
				return e.notDeployed("the credentials service", true, err.Error())
			}
			if err := e.writeCredentialsBlock(image); err != nil {
				return err
			}
			carried = true
		}
	}
	e.r.carriedLiveBlock = e.r.carriedLiveBlock || carried
	return nil
}

// liveImage is the one image the named service serves now. A service whose
// traffic is split between images has no one image: carrying the oldest would
// roll the newer revision back, so it is named instead.
func (e *initEngine) liveImage(ctx context.Context, service string) (image string, deployed bool, why string) {
	images, deployed, why := servingImages(ctx, e.lc, service)
	if why != "" || !deployed {
		// Clipped so the refusal that carries it stays one short line.
		return "", deployed, safetext.Clip(why, 76)
	}
	if slices.ContainsFunc(images, func(i string) bool { return i != images[0] }) {
		return "", true, "its traffic is split between images: update once the roll-out ends"
	}
	return images[0], true, ""
}

// carryLiveIntake writes the intake's block at the image the intake runs, when
// this machine records the intake and the tfvars hold none.
func (e *initEngine) carryLiveIntake(ctx context.Context) (bool, error) {
	if !e.intakeDeployedHere() {
		return false, nil
	}
	base, err := e.installationVars()
	if err != nil {
		return false, err
	}
	if _, have, err := infra.IntakeOf(base); err != nil {
		return false, userErr("reading the installation's %s: %v", infra.VarsFile, err)
	} else if have {
		return false, nil
	}
	image, deployed, why := e.liveImage(ctx, infra.IntakeServiceName)
	switch {
	case why != "":
		return false, e.notDeployed("the secrets intake", true, why)
	case !deployed:
		return false, nil
	}
	next, err := infra.SetIntake(base, e.intakeBlock(image))
	if err != nil {
		return false, userErr("setting the secrets intake in the installation's %s: %v", infra.VarsFile, err)
	}
	if err := e.wd.WriteVars(next); err != nil {
		return false, userErr("writing the installation's %s: %v", infra.VarsFile, err)
	}
	return true, nil
}

// carriedBlockPlanChange names the first change the plan makes to the
// credentials service or the intake, or "": the block a held run carries holds
// more than the image (job tables, identity names), so it is judged by the plan
// it makes, not by the image it names.
func carriedBlockPlanChange(p *tf.Plan) string {
	for _, rc := range p.ResourceChanges {
		if !slices.ContainsFunc(rc.Change.Actions, func(a string) bool { return a != "no-op" && a != "read" }) {
			continue
		}
		_, name, _ := strings.Cut(strings.TrimPrefix(rc.Address, "module.installation."), ".")
		// Fail closed: any name that mentions either service, the mobile service
		// (it runs the credentials image) and the profile jobs' invoker grant.
		if strings.Contains(name, "credentials") || strings.Contains(name, "intake") ||
			strings.HasPrefix(name, "mobile") || strings.HasPrefix(name, "profile_job_invoker") {
			return strings.TrimPrefix(rc.Address, "module.installation.")
		}
	}
	return ""
}

// writeCarriedCredentials writes the carried block back into the installation
// root's tfvars, with the members this side composes out of the local config —
// the three job tables, and the identity half's three names — brought up to date,
// and returns the document it wrote.
//
// The document goes back on disk BEFORE anything that can fail and return.
// prepare (init.go) is what rewrites the installation's tfvars from this run's
// spec and carries the block forward, and it is steps away: PrepareWorkdir has
// already deleted the file, so a step in between that returned its error — the
// carries below reach for cosign, for the registry and for this machine's
// config, and either of them can fail — would leave an installation whose tfvars
// hold no block at all. The next run reads that as "no service yet", composes a
// fresh one from the local config alone, and applies it: the block's URL — the
// audience every caller's ID token is minted for, which only the tfvars and the
// module's outputs carry — is gone from the desired state, so the revision is
// left admitting nobody until the audience fill puts it back, and any member the
// deployed block carried beyond what this machine's config states is lost with
// it. Putting the document the carry is about to use back closes the window
// PrepareWorkdir opened, and costs one write of a file prepare rewrites a few
// steps later.
//
// A run that fails before that rewrite leaves the file on disk, and that is the
// point rather than a leak to clean up: nothing removes a workdir on the error
// path (the next run's PrepareWorkdir is what replaces the tree), and every
// reader of this file reads it AS the earlier run's document — prepare and
// --print-vars carry forward from it the keys this run's spec never holds, and
// installationFenceRecorded reads the managed deployer's fence out of it. What
// is written is those same bytes, the ones recordedCredentialsImage just read
// (Workdir.PrevVars in an ordinary update), so the file and the snapshot agree;
// deleting it here would put the block back out of reach and repeat the failure
// above.
//
// The refresh is not cosmetic: the deploy is the job tables' only other writer,
// and a repository onboarded after it would hold an invoker grant on a service
// whose table refuses its jobs (infra.RefreshCredentialsServiceJobAccounts).
// The repository this run onboards is in the config before the first stage
// plans (makeOnboardingRepoEntry), so the table names its jobs in the run that
// grants them the invoker: a row only a later run would add leaves this run's
// own repository refused by the service it was just switched onto. A refusal
// there is not a failure of the run: the block is written exactly as the
// workdir held it, which is the fail-closed direction — an installation whose
// config cannot describe the table keeps the table it has — and the same shape
// the deploy path answers a config that cannot carry the service with.
func (e *initEngine) writeCarriedCredentials(ctx context.Context, doc []byte) ([]byte, error) {
	next := doc
	if e.lc != nil {
		refreshed, err := infra.RefreshCredentialsServiceJobAccounts(doc, e.lc)
		if err != nil {
			fmt.Fprintf(e.r.w, "the credentials service's job table was not refreshed: %v\n", err)
		} else {
			next = refreshed
		}
		// And the identity half's three names, which no release before this one
		// wrote: the deploy is their only other writer, and every installation
		// that has the block carries one without them — byte for byte, so
		// nothing else ever adds them. Without this refresh the roster's
		// service accounts and the implicit admins never reach the service at
		// exactly the installations that have it, and the runs' signer never
		// reaches it either, which is the name LM14's probe reads to decide
		// whether the minter grant can move. Refreshed from `next` rather than
		// from the document the job-table refresh was handed, so a refusal
		// there does not also cost this one.
		if named, err := infra.RefreshCredentialsServiceIdentity(next, e.lc); err != nil {
			fmt.Fprintf(e.r.w, "the credentials service's identity names were not refreshed: %v\n", err)
		} else {
			next = named
		}
		// And the Batch opt-in switch (R17, D3112, BR22), from the same config
		// fact the launcher's own gate reads: an installation that opted in
		// gains the input on this update, and one that withdrew it has the
		// input taken off — which is the only way the service of an
		// installation that opted out stops admitting an ask that names a job,
		// since no run rewrites this member but this one and the deploy.
		// Refreshed from `next`, for the reason the identity names are.
		if switched, err := infra.RefreshCredentialsServiceBatchSwitch(next, e.lc); err != nil {
			fmt.Fprintf(e.r.w, "the credentials service's Batch switch was not refreshed: %v\n", err)
		} else {
			next = switched
		}
		// And the GitHub App ID table (D3813): the deploy is its only other
		// writer, and every installation that has the service carries a block
		// written before this release, so without this refresh the service
		// reads no App ID for any repository and refuses a person's read that
		// names none — at exactly the installations that have it. Refreshed
		// from `next`, for the reason the two above are: a refusal there does
		// not also cost this one.
		if apps, err := infra.RefreshCredentialsServiceGitHubAppIDs(next, e.lc); err != nil {
			fmt.Fprintf(e.r.w, "the credentials service's GitHub App ID table was not refreshed: %v\n", err)
		} else {
			next = apps
		}
	}
	// And the intake, which the same apply deploys and which no earlier release
	// wrote: an installation whose tfvars carry the service's block and no
	// intake's is every installation this release upgrades, and the two are
	// deployed by one run because they are one pin of one image — the intake is
	// a subcommand of it (IntakeSpec). It is added here, where the block the
	// run is about to apply is read, and never in an agent's session or a
	// development build: this function's callers have already refused those
	// (ensureCredentialsService, moveCredentialsImage).
	//
	// A document this run cannot read or write leaves the entry where it is,
	// which is the fail-closed direction and never a reason to stop the upgrade
	// (the job-table refresh above answers the same way): an installation whose
	// intake is not written keeps the one it has, and an installation that has
	// none is up to date about everything else.
	if withIntake, err := e.carriedIntake(ctx, next); err != nil {
		if err := e.notDeployed("the secrets intake", e.intakeDeployedHere(), err.Error()); err != nil {
			return nil, err
		}
	} else {
		next = withIntake
	}
	// And the voice hop is deliberately NOT added here, which is the whole of
	// its opt-in: the hop is a PUBLIC endpoint (voice.tf's allUsers binding), so
	// an installation that never wrote var.voice_service gets none of it — no
	// service, no account and no invoker binding — and nothing about the hop is
	// planned or deployed. The block is the opt-in itself, and prepare's carry
	// (init.go's CarriedVoiceService) is what keeps an installation that wrote
	// one, which is where the hop's opt-in differs from the
	// intake's above, the intake being a block this run deploys and the hop a
	// block only the installation's own edit turns on.
	if err := e.wd.WriteVars(next); err != nil {
		return nil, userErr("writing the installation's %s: %v", infra.VarsFile, err)
	}
	return next, nil
}

// carriedIntake is doc with the secrets intake's block added when it holds
// none, carrying the image the apply that follows will create the service from:
// this release's pin, when the recorded one is a release this binary is past.
//
// Why the recorded image is not good enough here, and why the pin cannot wait
// for the credentials-service stage a few steps later. This block is written
// before the apply that CREATES the intake's service, and the image in it is
// the binary that service runs: an installation that skipped the release the
// intake shipped in has a recorded image whose binary has no `intake serve`
// subcommand (intake.tf's own args), so the revision the apply creates exits on
// start and the apply fails — with the block already on disk, which is what
// every rerun then repeats. The credentials service's own process is a
// different question and keeps the recorded image until that stage: the node it
// reads per call may not be raised before the process that reads it is replaced
// (the owner's ruling of 2026-11-10), and the intake reads no such node.
//
// The resolve is the run's one (credentialsResolve, memoized): the policy
// stage's precondition and the credentials-service stage's move read this same
// answer, so pinning here costs no second registry read. A resolve that fails
// returns with the block unwritten — an installation keeps no intake rather
// than one whose revision cannot come up — and the failure is still the run's
// where it belongs: the policy stage's precondition refuses a stale recorded
// image before the node it reads moves, and a run whose node is already at this
// version meets the same memoized error at the credentials-service stage, whose
// move returns a resolve it cannot make.
//
// A document that carries no image for the service gets no intake: without one
// there is nothing for the module's container to run, and the block would be a
// revision that never comes up. A run with no release of its own — a
// development build, which this function's callers have already refused a
// deployment for — keeps the recorded image rather than resolving one.
func (e *initEngine) carriedIntake(ctx context.Context, doc []byte) ([]byte, error) {
	if _, have, err := infra.IntakeOf(doc); err != nil || have {
		return doc, err
	}
	image, ok, err := infra.CredentialsServiceImageOf(doc)
	if err != nil || !ok {
		return doc, err
	}
	if ver := releaseVersion(); ver != "" && credentialsImageStale(ver, image) {
		pinned, err := e.credentialsResolve(ctx)
		if err != nil {
			return doc, err
		}
		image = pinned
	}
	return infra.SetIntake(doc, infra.Intake(image))
}

// The two reasons a run deploys no credentials service at all: a coding agent's
// session deploys nothing (the service is the identity that holds every model
// credential the installation has, and the deploy is the owner's own act), and
// a development build resolves no released image to deploy. They are constants
// because two readers say them: the credentials-service stage, which skips on
// them, and the policy stage, which holds the published node's version with
// them (credentialsMoveHeld) — the sentence the node is held with and the
// sentence the stage skips with are one fact about the run.
const (
	credentialsSessionHeld  = "a coding agent's session deploys nothing"
	credentialsDevBuildHeld = "a development build resolves no released image"
)

// credentialsClaimHeld is T9's phase-2 gate, as the reason the credentials
// service's image is not moved (or the service not deployed), and "" when the
// move may go ahead: the release that drops the repository table (T8) may only
// replace the installation's service once no run that started before the last
// deploy of a claim-signing service is still in flight, because a run minted
// before that deploy carries no repository claim and the phase-2 service
// resolves a repository from nothing else (credsvc.ResolveRepo, R1).
//
// It is asked exactly where a phase-2 service would otherwise reach the
// installation — the image move (moveCredentialsImage) and the deploy that
// composes the block from the config (deployCredentialsService) — and it
// refuses neither the run nor the installation: the rest of the update
// converges, the service keeps the image and the block it has, and the next
// `fugaro update` asks again. Nothing here waits for a run, and nothing here
// touches what one holds (the HARD RULE; docs/design/update-in-flight.md).
//
// Three answers, and the third is why it returns a sentence rather than an
// error:
//
//   - No record: this machine has never run an update of a release that signs
//     the claim (a second machine of one installation, U6, or a service from
//     before 0.36.0 — the record is a fact of the machine that deployed, never
//     published). No run can then be dated, so every run in flight counts, and
//     with none the move goes ahead: recordRepoClaimDeploy stamps the record
//     once the service runs this release. Sending the operator to an older
//     release instead would be a step beyond `fugaro update`.
//   - Runs in flight started before the record: the count, and no wait of days
//     (D3820) — the check is exact and not a clock, because a run older than
//     the identity's own lifetime cannot exist.
//   - A count that could not be read is a refusal too: the runs in flight are
//     the whole of the evidence, so an installation whose registry, whose
//     paused walk's bucket, or whose launch records cannot be read is one this
//     run may not sign a run out of its repository over. One pause inside a
//     bucket that did open is not that: it is left out of the count and the
//     door says so (pauseUnreadProblem).
//
// The count is made of the runs in flight as the two documents this machine
// can read date them (runsBeforeTheClaimDeploy): the registry's entries —
// "running" — the runs bucket's launch records, which are the runs between
// their launch and their bootstrap's entry — "launching" — and the paused
// chains — "pending", less those whose resume never started or that only this
// release can start (pauseCounts.unstarted): such a pause can stand for good, and
// the release that ends it is the one this gate holds back (issue 6687). No one of the three is the count, and the launch record
// is the one that dates a run's claim: it is fixed when the run is launched
// (run.go's launchTicketFor) and not when the run's own bootstrap writes its
// registry entry.
func (e *initEngine) credentialsClaimHeld(ctx context.Context) string {
	why, _ := e.credentialsClaimGate(ctx)
	return why
}

// credentialsClaimGate is credentialsClaimHeld with whether the hold is a count
// of runs in flight, as against a record or a read that could not be used.
func (e *initEngine) credentialsClaimGate(ctx context.Context) (why string, byRuns bool) {
	// No record dates no run: the zero instant counts every run in flight, and
	// with none in flight there is no pre-claim run left to strand.
	var at time.Time
	if rec := e.repoClaimDeployRecord(); rec != "" {
		var err error
		if at, err = time.Parse(time.RFC3339, rec); err != nil {
			return "the recorded claim-signing deploy is not an RFC3339 instant: fix credentials_service.repo_claim_deployed_at", false
		}
	}
	if _, err := e.readRunsInFlight(ctx); err != nil {
		return runsUnreadable(err), false
	}
	if err := e.inFlightPausedErr; err != nil {
		return runsUnreadable(err), false
	}
	launched, err := e.runsLaunchedInFlight(ctx)
	if err != nil {
		return runsUnreadable(err), false
	}
	n := runsBeforeTheClaimDeploy(e.inFlightAgents, launched, at) + e.inFlightPauses.paused - e.inFlightPauses.unstarted
	switch {
	case n > 0 && at.IsZero():
		return fmt.Sprintf("%s in flight and no claim-signing deploy recorded: update once they end", runsPhrase(n)), true
	case n > 0:
		return fmt.Sprintf("%s in flight started before the claim-signing deploy", runsPhrase(n)), true
	}
	return "", false
}

// sayServiceHeld says the gate left the service's image where it is, and names
// the pause a person can end the wait by, or the hold that keeps one waiting.
func (e *initEngine) sayServiceHeld(why string, byRuns bool) {
	fmt.Fprintf(e.r.w, "the credentials service's image is not moved: %s\n", why)
	if line := pauseHoldingLine(e.inFlightPauses.overdue); line != "" {
		fmt.Fprintln(e.r.w, line)
	}
	if p := e.inFlightPauses; byRuns && p.heldScope != "" {
		lift, where := holdLiftFor(e.lc, p.heldSlug)
		fmt.Fprintln(e.r.w, "paused runs cannot resume while new runs are on hold: "+lift)
		if where != "" {
			fmt.Fprintln(e.r.w, "  run it "+where) // indented, so the screen keeps it with its line
		}
	}
}

// runsUnreadable is the gate's refusal when one of the reads it counts on
// could not be made — the registry, the paused walk's own bucket
// (inFlightPausedErr), or the runs bucket's launch records: the count is the
// whole of the evidence this gate has, and a count that could not be read is a
// refusal too (the function's own rule above).
func runsUnreadable(err error) string {
	return fmt.Sprintf("the runs in flight could not be read: %s", safetext.Clip(safetext.FieldErr(err).Error(), 40))
}

// repoClaimDeployRecord is the time T13 recorded in this machine's own config
// (localcfg.CredentialsService.RepoClaimDeployedAt): when this machine's
// update last found the installation served by a release whose credentials
// service signs the repository claim. Empty is "no such deploy is recorded
// here", in which the gate counts every run in flight rather than guess at
// their dates (U6), and it is read from the CONFIG and never from the installation's
// tfvars: the record dates one machine's deploy, and a second machine's copy
// of it would be a fact about a deploy that machine never made.
func (e *initEngine) repoClaimDeployRecord() string {
	if e.lc == nil || e.lc.CredentialsService == nil {
		return ""
	}
	return e.lc.CredentialsService.RepoClaimDeployedAt
}

// credentialsServiceRecorded is whether this machine's config says the
// installation HAS a credentials service: the block writeConfig writes from
// the installation root's outputs and clears when they carry none. It is the
// fact that tells the first deploy of a service (which no run can have been
// minted by, so the phase-2 gate has nothing to protect) from a run that
// composes the block for an installation another machine already deployed —
// the state in which this release's image is the phase-2 service arriving at
// an installation that has one.
func (e *initEngine) credentialsServiceRecorded() bool {
	return e.lc != nil && e.lc.CredentialsService != nil
}

// runsBeforeTheClaimDeploy counts the runs that started before at, each one
// counted once: the runs the registry still holds (agents) and the runs the
// runs bucket holds a launch record for (launched). Its caller adds the paused
// chains (credentialsClaimHeld) and this function reads no pause: a pause's own
// record carries no start, so there is nothing here to compare.
//
// Two sources because a run is dated from its two ends and either one alone
// misses a run the gate is about. A run's entry is written when it starts and
// removed when it ends, so the registry is the set of runs actually running
// (runsInFlight) and StartedAt is what it started at, in milliseconds since the
// epoch — the run's OWN bootstrap, which for a run launched before the
// claim-signing deploy may be after it. A run's repository claim, which is what
// the phase-2 service resolves a repository from (R1), is fixed when it is
// LAUNCHED (run.go's launchTicketFor), so the launch record's own time is the
// one this gate's question is dated by, and a run whose job is still queued has
// no registry entry at all. The union is the acceptance's "still running,
// launching or pending".
//
// A run that cannot be dated — an entry that names no start, or a launch
// record that carries none — is counted as before: the gate exists to keep from
// signing a run out of its repository, and a run that cannot be shown to be
// newer must not be read as one.
//
// The paused chains the caller adds are counted whole and not dated: a
// suspended run's execution has ended (R12), so it holds no registry entry,
// and a chain that resumes after this update mints nothing new — it runs on
// the identity it was launched with, which is exactly the identity this gate
// exists to keep resolvable.
func runsBeforeTheClaimDeploy(agents map[string]map[string]budget.AgentEntry, launched []launchedRun, at time.Time) int {
	n := 0
	seen := map[string]bool{}
	for slug, runs := range agents {
		for runID, entry := range runs {
			if !at.IsZero() && entry.StartedAt != 0 && !time.UnixMilli(entry.StartedAt).Before(at) {
				continue
			}
			seen[slug+"/"+runID] = true
			n++
		}
	}
	for _, l := range launched {
		if seen[l.slug+"/"+l.runID] {
			continue
		}
		if !at.IsZero() && !l.at.IsZero() && !l.at.Before(at) {
			continue
		}
		n++
	}
	return n
}

// credentialsMoveHeld is why a run may not write a node whose version rises:
// the installation's tfvars carry a credentials service, and this run is one
// that replaces nothing — a coding agent's session, or a development build (the
// two constants above).
//
// The service reads the published node on every cascade and Bitbucket-proxied
// call and refuses a node its own binary does not understand, so a node that
// moves while the process reading it stays where it is refuses every such call
// until a later update succeeds. The migration is held instead, and with it the
// whole write of the policy stage — a node written without the version it is
// behind is the same node the config half would rewrite on the next run, so the
// two halves of that write stay one — and the owner's own `fugaro update` does
// the pair together: its policy stage migrates the node, and the
// credentials-service stage immediately after it replaces the service.
//
// Nothing else holds it. An installation whose tfvars carry no block runs no
// service to refuse the node at all, and the other two runs answer "" here:
// the one whose recorded image is already this release's (the apply before the
// policy stage converges that service, and there is no stale process left) and
// the one that is about to move it (credentialsResolveBeforeRaise).
func (e *initEngine) credentialsMoveHeld() string {
	var why string
	switch {
	case agentMarker(os.Getenv, e.r.stdinTerminal()) != "":
		why = credentialsSessionHeld
	case releaseVersion() == "":
		why = credentialsDevBuildHeld
	default:
		return ""
	}
	doc, _, err := e.recordedCredentialsImage()
	if err != nil || doc == nil {
		return ""
	}
	return why
}

// credentialsResolveBeforeRaise resolves the image this run's own move of the
// credentials service will pin, and it is the policy stage's precondition for a
// write whose version rises. It is where the resolve's failure has to land: an
// image this run cannot reach is a move that will not happen, and after the
// write the same failure leaves a node at this version with the release
// behind's service deployed — a service that refuses every cascade and
// Bitbucket-proxied call until a later update succeeds (the owner's ruling of
// 2026-11-10; credentialsMoveHeld is the rule's other half).
//
// A tfvars this run cannot read is no move to resolve: the failure of that read
// is the run's at the stage that applies the file (the installation root, whose
// engines run before this one), and this precondition has nothing to answer
// about a document it cannot read.
//
// It asks servicesImageStale and not the credentials service's own image,
// because the move it is a precondition for is the four services' (the hop's
// and the resident orchestrator's are the two blocks a hand-written or
// once-written image is left behind in): a node this stage raises while a hop or
// a daemon on the release behind stays where it is is the same refusal one
// service over, and the resolve has to fail here rather than after the write.
func (e *initEngine) credentialsResolveBeforeRaise(ctx context.Context) error {
	ver := releaseVersion()
	if ver == "" {
		return nil
	}
	doc, _, err := e.recordedCredentialsImage()
	if err != nil || doc == nil {
		return nil
	}
	stale, err := servicesImageStale(ver, doc)
	if err != nil || !stale {
		return nil
	}
	_, err = e.credentialsResolve(ctx)
	return err
}

// credentialsResolve is the run's one resolve of the credentials service's
// image, memoized: the policy stage asks for it before it writes a node whose
// version moves, and the credentials-service stage pins the answer after that
// write. The failure of a resolve has to land before the node moves — a pinned
// image this run cannot reach is a move that will not happen, and the state it
// may not leave is a node at this version with the release behind's service
// deployed — and one answer is what keeps the two readers of it from spending
// the operator's ADC on the same read twice.
func (e *initEngine) credentialsResolve(ctx context.Context) (string, error) {
	if !e.credentialsRead {
		e.credentialsRead = true
		e.pinnedCredentials, e.credentialsErr = resolveCredentialsImage(ctx, e)
	}
	return e.pinnedCredentials, e.credentialsErr
}

// moveCredentialsImage moves the installation's recorded credentials image
// forward onto this release's, in the installation root's tfvars, and the
// intake's, the hop's and the resident orchestrator's beside it — the four are
// one pin of one image, and what this step has to do is read over all four
// (servicesImageStale), so an installation whose credentials image is already
// this release's is still a move when the hop's block, the one the run never
// writes, or the orchestrator's, the one the run writes once, names an older
// release. It is the credentials-service stage's step (newCredentialsStage):
// it runs after the policy stage, so the node every call of the service is read
// under is this release's before the process that reads it is replaced (the
// owner's ruling of 2026-11-10; initflow.CredentialsService has the order and
// the window it leaves). The resolve behind it is the policy stage's own read
// (credentialsResolve): the write is this stage's, and what it would fail on is
// already answered by the time it runs.
//
// It pins through resolveCredentialsImage: the release's signed "-pinned"
// image, its signature verified and its digest read back through the
// installation's remote repository. A digest nothing verified is never written.
//
// Unlike the deploy, a resolve it cannot make is returned rather than tolerated:
// an installation that already HAS the block has something to report as moved,
// and an update that cannot reach the registry cannot report it. (A run that
// does not apply — a plan-only run, or one whose confirmation the owner
// declines — leaves the tfvars naming this release's image while the deployed
// service is still the previous one. That is prepare's own plan-time write,
// unchanged by this: the tfvars ARE the desired state, and the next run that
// applies converges the service on them.)
func (e *initEngine) moveCredentialsImage(ctx context.Context) error {
	if m := agentMarker(os.Getenv, e.r.stdinTerminal()); m != "" {
		return nil
	}
	ver := releaseVersion()
	if ver == "" {
		return nil
	}
	doc, recImage, err := e.recordedCredentialsImage()
	if err != nil {
		return err
	}
	if doc == nil { // no block: nothing to move (the stage's own skip says why)
		return nil
	}
	next, err := e.writeCarriedCredentials(ctx, doc)
	if err != nil {
		return err
	}
	// The four images decide, not the credentials service's alone: an
	// installation whose credentials image is already this release's and whose
	// hop's or orchestrator's is not is a move with work to do
	// (servicesImageStale says why).
	stale, err := servicesImageStale(ver, next)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if !stale {
		return nil
	}
	// T9's phase-2 gate, before the resolve and before the write: this run may
	// not put this release's service on an installation whose claim-signing
	// deploy is not recorded on this machine, or one whose runs from before
	// that deploy are still in flight. The tfvars keep the image they have —
	// this write is the desired state, so writing it would deploy the service
	// on this run's own apply — and the run converges everything else.
	//
	// It is asked about the credentials service's OWN image and not about the
	// four the move re-pins: an installation whose service is already this
	// release's has the phase-2 service, so refusing here because the voice hop
	// or the daemon beside it is a release behind would hold back a step this
	// task is not about and leave that revision stale for as long as the hop
	// is.
	if credentialsImageStale(ver, recImage) {
		if why, byRuns := e.credentialsClaimGate(ctx); why != "" {
			e.sayServiceHeld(why, byRuns)
			return nil
		}
	}
	pinned, err := e.credentialsResolve(ctx)
	if err != nil {
		return err
	}
	updated, err := infra.SetCredentialsServiceImage(next, pinned)
	if err != nil {
		return userErr("setting the credentials service's image in the installation's %s: %v", infra.VarsFile, err)
	}
	// The intake moves with the block it shares the pin with, in one write: the
	// two are one released image (`fugaro intake serve` is its other
	// subcommand), and a run that replaced the credentials service's process
	// alone would leave the installation's two services running two releases.
	// Nothing holds the intake back the way the service is held back: it reads
	// no published node and no database at all, so its move has no order of its
	// own to respect — this stage is simply where the pin moves.
	if _, haveIntake, err := infra.IntakeOf(updated); err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	} else if haveIntake {
		if updated, err = infra.SetIntakeImage(updated, pinned); err != nil {
			return userErr("setting the secrets intake's image in the installation's %s: %v", infra.VarsFile, err)
		}
	}
	// And the voice hop, in the same write and for the intake's reason: it is
	// a subcommand of that pin, and it is the one reader of the
	// published voice policy (internal/voicesvc/policy.go, at
	// config/policy/voice) — a node the policy stage has just raised to this
	// release's version. A revision left on the release behind's binary reads a
	// node its reader may not understand, and internal/voicesvc refuses a node
	// it cannot decode, so what that leaves is an installation whose every
	// device call is refused — the owner's own admit-list not honored — until a
	// later update succeeds. The hop holds no address and no member to correct,
	// so its image is the whole of its move.
	spec, haveVoice, err := infra.VoiceServiceOf(updated)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if haveVoice {
		spec.Image = pinned
		if updated, err = infra.SetVoiceService(updated, spec); err != nil {
			return userErr("setting the voice hop's image in the installation's %s: %v", infra.VarsFile, err)
		}
	}
	// And the resident orchestrator, in the same write: `fugaro orchestrator
	// serve` is the fourth subcommand of that one pin, and the service the
	// installation root deploys runs it. A revision left on the release
	// behind's binary is a daemon that reads the mailbox and the installation's
	// nodes with a process this run's own state may have moved past — the same
	// lag the hop's own move is for, one service over. Nothing else in the
	// block moves: the account, its five bindings and the two names are the
	// installation's state, and an image is the whole of what a release
	// changes about them.
	if _, haveOrchestrator, err := infra.OrchestratorOf(updated); err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	} else if haveOrchestrator {
		if updated, err = infra.SetOrchestratorImage(updated, pinned); err != nil {
			return userErr("setting the resident orchestrator's image in the installation's %s: %v", infra.VarsFile, err)
		}
	}
	if err := e.wd.WriteVars(updated); err != nil {
		return userErr("writing the installation's %s: %v", infra.VarsFile, err)
	}
	return nil
}

// credentialsImageStale reports whether a recorded credentials-service
// reference is one this release's move replaces, ver being the release this
// binary is.
//
// A reference that names NO release is replaced rather than compared: it is an
// operator's hand-written digest, and there is no release in it to say the
// installation is ahead of this binary. The check is written out because the
// comparison alone answers the wrong way for it — newer splits both sides on
// "." and atoi's each part, so an empty operand reads as one zero part and
// compares equal to a release whose major is 0, which is every release this
// program has cut so far.
//
// The other direction is the rule the base image's own pin follows (newer,
// init_images.go): a CLI older than the release the recorded image names — two
// machines of one installation upgraded at different times — finds the recorded
// release newer than its own and leaves it alone. Re-pinning DOWN would put the
// previous release's process back, and those two machines would flip the
// service on every update.
//
// It is one function because two callers ask it: the move itself, and the
// credentials-service stage's own skip, which may not answer "nothing to do"
// about a block the move would rewrite. And it reads a reference of any of the
// four services this run writes, not only the credentials service's:
// servicesImageStale asks it about the intake's, the hop's and the resident
// orchestrator's images too, the four being one reference shape of one image.
func credentialsImageStale(ver, image string) bool {
	recorded := infra.CredentialsServiceImageRelease(image)
	return recorded == "" || newer(ver, recorded)
}

// servicesImageStale reports whether the installation's tfvars carry an image
// this release's move replaces: the credentials service's, the intake's, the
// voice hop's or the resident orchestrator's — the four services of one pin,
// which moveCredentialsImage re-pins in one write.
//
// It is wider than credentialsImageStale on purpose, and the two blocks the run
// does not write on every apply are why. The hop's block is the installation's
// own opt-in, hand-written into the installation root's tfvars, and the
// orchestrator's is the one the writer writes once (update_orchestrator.go's ensureOrchestratorBlock): either may name the
// release that wrote it while the
// credentials service's own image is already this release's. The hop's revision
// would then run a binary that may have no `voice serve` at all and whose reader
// is a release behind the policy node this run's policy stage has just raised —
// which internal/voicesvc refuses, so every device call of that installation is
// refused — and the daemon's is the same lag on the service that holds signJwt:
// every later update would answer "the recorded image is already this release's"
// and leave it there. The intake is read for the same reason one step weaker:
// the run writes its block, but a document whose intake image was hand-edited or
// left by an interrupted run has the same shape.
//
// The comparison is credentialsImageStale's, image by image: a reference that
// names NO release is replaced, and one that names a release NEWER than this
// binary is left alone, so two machines of one installation upgraded at
// different times do not flip the three services between their two releases on
// every update.
func servicesImageStale(ver string, doc []byte) (bool, error) {
	image, ok, err := infra.CredentialsServiceImageOf(doc)
	if err != nil {
		return false, err
	}
	if ok && credentialsImageStale(ver, image) {
		return true, nil
	}
	if spec, have, err := infra.IntakeOf(doc); err != nil {
		return false, err
	} else if have && credentialsImageStale(ver, spec.Image) {
		return true, nil
	}
	spec, have, err := infra.VoiceServiceOf(doc)
	if err != nil {
		return false, err
	}
	if have && credentialsImageStale(ver, spec.Image) {
		return true, nil
	}
	// And the resident orchestrator, the fourth service of the same pin and the
	// one the run writes only once: an installation that opted in keeps its
	// block with the image of the release that opted it in, so the credentials
	// service's own image being this release's says nothing about the daemon
	// beside it — and a daemon left on the release behind's binary is the same
	// lag the hop's image is, on the service that holds signJwt.
	ospec, haveOrch, err := infra.OrchestratorOf(doc)
	if err != nil {
		return false, err
	}
	return haveOrch && credentialsImageStale(ver, ospec.Image), nil
}

// installationVars is the newest installation-root document the workdir holds:
// the tfvars on disk, else the snapshot PrepareWorkdir took before it rebuilt
// the tree, else the empty document — which is what the first run on this
// machine has, and which prepare rewrites from this run's spec a few steps
// later. It is a read-modify-write's base, so the empty document is the only
// honest answer when there is nothing else: passing nil would be the EOF the
// writers refuse, and rebuilding the document from a spec would plan the
// run's own discovery away.
func (e *initEngine) installationVars() ([]byte, error) {
	base, err := e.wd.Vars()
	if err != nil {
		return nil, userErr("reading the installation's tfvars: %v", err)
	}
	if len(base) == 0 {
		base = e.wd.PrevVars
	}
	if len(base) == 0 {
		base = []byte("{}")
	}
	return base, nil
}

// ensureIntakeBlock writes the secrets intake's own block into the
// installation root's tfvars, whatever infra.CredentialsInstallationFacts
// answers: the intake is a subcommand of the same released image as the
// credentials service and holds no bundle and no database, so neither the
// repository job table nor the Firebase backend gates it (IntakeSpec). The run
// that deploys the service on an installation that has none is the run that
// deploys the intake beside it, and this is that step — taken before the
// service's own facts are asked, so an installation that cannot carry the
// service still gets the intake.
//
// It does one of three things, and the first is what keeps a converged
// installation off the network: a block whose image is already this release's
// resolves nothing and writes nothing; a block naming a release this binary is
// past gets this release's image (SetIntakeImage); a document with none gets a
// whole block (SetIntake), seeded with the address the local config records
// where this machine has one — a second machine of one installation holds no
// tfvars for the intake, and the block would otherwise name the module's
// unassigned placeholder for the apply that creates the revision.
//
// The resolve is the run's one (credentialsResolve, memoized): the policy
// stage's precondition and the credentials-service stage's move read the same
// answer, and the two services are one pin of one image. A resolve that fails
// leaves the block as it stands and prints one line, as the deploy path's own
// resolve does: nothing is left stale — an absent block stays absent — and the
// rest of the upgrade carries on, so the next run tries again.
func (e *initEngine) ensureIntakeBlock(ctx context.Context) error {
	if e.images == nil {
		// A run whose engine carries no images stage (a converge always builds
		// one) has no image source, no mirror and no reader grant to resolve
		// through: it carries the image the intake runs now, when it has no block.
		_, err := e.carryLiveIntake(ctx)
		return err
	}
	base, err := e.installationVars()
	if err != nil {
		return err
	}
	spec, have, err := infra.IntakeOf(base)
	if err != nil {
		return userErr("reading the installation's %s: %v", infra.VarsFile, err)
	}
	if have && !credentialsImageStale(releaseVersion(), spec.Image) {
		return nil
	}
	pinned, err := e.credentialsResolve(ctx)
	if err != nil {
		return e.notDeployed("the secrets intake", e.intakeDeployedHere(), err.Error())
	}
	next := base
	if have {
		if next, err = infra.SetIntakeImage(base, pinned); err != nil {
			return userErr("setting the secrets intake's image in the installation's %s: %v", infra.VarsFile, err)
		}
	} else {
		if next, err = infra.SetIntake(base, e.intakeBlock(pinned)); err != nil {
			return userErr("setting the secrets intake in the installation's %s: %v", infra.VarsFile, err)
		}
	}
	if err := e.wd.WriteVars(next); err != nil {
		return userErr("writing the installation's %s: %v", infra.VarsFile, err)
	}
	return nil
}

// intakeBlock is the intake's block for an installation that has none: the
// module's own names and account on this release's image (infra.Intake), and
// the address this machine's config records where it has one.
//
// The address is a second machine's: the machine that deployed the intake
// wrote it into this machine's config at the end of the run that read it back
// from the module's output, and a run that left it out would hand the module's
// unassigned placeholder to the apply that creates the revision — an audience
// no caller's ID token is minted for — until the fill of the same run put it
// back. The field is never published (R9), so it is this installation's own
// record and not something a project layer could point elsewhere.
func (e *initEngine) intakeBlock(image string) infra.IntakeSpec {
	spec := infra.Intake(image)
	if e.lc != nil && e.lc.Intake != nil {
		spec.URL = e.lc.Intake.URL
	}
	return spec
}

// intakeDeployedHere is whether this machine's config records the intake: its
// tfvars block may then never be left out.
func (e *initEngine) intakeDeployedHere() bool { return e.lc != nil && e.lc.Intake != nil }

// notDeployed says why a service block was not written. When this machine's
// config records the service as deployed, the run stops: tfvars with no block
// plan the live service, its bundle, mailbox key and pairing key away.
func (e *initEngine) notDeployed(what string, deployed bool, cause string) error {
	if !deployed {
		w := e.r.w
		noDatabase := e.lc == nil || e.lc.Budget == nil || e.lc.Budget.FirebaseProject == ""
		if (e.firstRun() || e.r.resumesOwnSetup) && (e.r.res.Outputs == nil || noDatabase) {
			// Nothing is deployed before the first apply and the database: not news.
			w = e.r.progress()
		}
		fmt.Fprintf(w, "%s is not deployed: %s\n", what, cause)
		return nil
	}
	if strings.Contains(cause, "cosign is not installed") {
		cause = "cosign is not installed (brew install cosign)"
	}
	return userErr("cannot update %s: %s; nothing was changed", what, oneLineCLI(cause))
}

// deployCredentialsService writes the block an installation that has none gets:
// the service's own facts, composed from this machine's local config by
// infra.Credentials, with this release's image resolved and pinned by digest.
//
// The document the block is set in is the newest one the workdir holds
// (installationVars): the write is a read-modify-write of the ONE key
// (infra.SetCredentialsService), so the keys of the document that is about to
// be carried into prepare's rewrite are there for every reader in between —
// the intake's own block among them, which this run wrote a moment before
// (ensureIntakeBlock) and this step must not disturb. In an ordinary update
// that document is the previous run's, which for an installation at the
// release before this one carries no credentials_service at all: the case this
// function exists for.
//
// A refusal from infra.Credentials is not a failure of the run. It says the
// installation cannot carry the service — no Firebase backend to read (its
// budget block names no project or database), which is the whole of what the
// service needs to exist in a project (T9: its repository table may be empty)
// — and the upgrade converges everything else exactly as it did before this
// task, the intake included: the intake's block is not written here, and never
// was gated on these facts, but by the step that ran before them
// (ensureIntakeBlock). The same for a resolve this run cannot make: nothing is
// left stale, and the next run tries again.
//
// Every one of these refusals STOPS the run where this machine's config records
// a service (a fresh workdir on a second machine, or one whose tfvars were
// lost): tfvars with no block plan the live service and its bundle away.
//
// The one refusal that is not about the installation's facts is T9's phase-2
// gate (credentialsClaimHeld), asked where this machine's config says the
// installation ALREADY has a service: the block this run composes then carries
// this release's image, so the apply would be the phase-2 service arriving at
// an installation where a run from before the claim-signing deploy may still
// be in flight. An installation that has no service yet is
// not gated at all: nothing was ever minted by it, so there is no run of it
// the dropped table could strand.
func (e *initEngine) deployCredentialsService(ctx context.Context, skipGate bool) error {
	// T9's gate first, and before the facts: it is the more specific refusal,
	// and an installation whose service another machine already deployed is
	// exactly the one this run must not replace the image of.
	if !skipGate && e.credentialsServiceRecorded() {
		if why := e.credentialsClaimHeld(ctx); why != "" {
			return e.notDeployed("the credentials service", true, why)
		}
	}
	// The installation's own facts, and before the resolve: an
	// installation that cannot carry the service at all spends no registry read
	// on its behalf. This is the same question infra.Credentials asks with its
	// own image in hand (CredentialsInstallationFacts), so the two agree.
	if err := infra.CredentialsInstallationFacts(e.lc); err != nil {
		return e.notDeployed("the credentials service", e.credentialsServiceRecorded(), err.Error())
	}
	// The run's one resolve (credentialsResolve, memoized) and not a second
	// read of the same question: the intake's block was written off it a moment
	// ago, the two services are one pin of one image, and resolveCredentialsImage
	// here would spend the operator's ADC — cosign and the registry — twice on
	// an answer this run already has.
	pinned, err := e.credentialsResolve(ctx)
	if err != nil {
		return e.notDeployed("the credentials service", e.credentialsServiceRecorded(), err.Error())
	}
	return e.writeCredentialsBlock(pinned)
}

// writeCredentialsBlock composes the block an installation with none gets, at
// the given image, and writes it.
func (e *initEngine) writeCredentialsBlock(pinned string) error {
	// The installation this run is turning into one that HAS the service, which
	// the local config does not say yet: it records the block from this run's
	// own outputs, at the end of the run (init.go's writeConfig). Both writers
	// below read that fact off the config's block, and this is the one run where
	// it is not there (credentialsServiceOptedIn).
	optedIn := credentialsServiceOptedIn(e.lc)
	// publishedVerifiers is nil on purpose, and it is not "nobody verifies":
	// the member it feeds is prepare's, written from the effective list a few
	// steps later (init.go's effectiveVerifiers through CarriedCredentialsService,
	// the tolerant read of the published node), so passing the node's list here
	// as well would be the same value read twice — and this writer makes no
	// database call (see its own doc comment).
	svc, err := infra.Credentials(optedIn, pinned, nil)
	if err != nil {
		return e.notDeployed("the credentials service", e.credentialsServiceRecorded(), err.Error())
	}
	// The address a previous run recorded, when this machine's config carries
	// one: a second machine of one installation holds no tfvars for the service
	// at all, and the block would otherwise name the module's unassigned
	// placeholder — an audience that admits nobody — for the apply that creates
	// the revision, which the audience fill then has to correct.
	if lc := e.lc; lc != nil && lc.CredentialsService != nil {
		svc.URL = lc.CredentialsService.URL
	}
	base, err := e.installationVars()
	if err != nil {
		return err
	}
	doc, err := infra.SetCredentialsService(base, svc)
	if err != nil {
		return userErr("setting the credentials service in the installation's %s: %v", infra.VarsFile, err)
	}
	// The intake is NOT written here: the step that ran before this function,
	// and before these facts were asked, wrote it (ensureIntakeBlock), and an
	// installation that already carried one keeps every member of it — its URL
	// and its people — because this write touches the credentials service's key
	// alone. Writing the block here would wipe them: infra.SetIntake replaces
	// the whole block, and an installation whose service arrives later than its
	// intake is exactly the one that has members to lose.
	//
	// The voice hop is deliberately NOT written here either, and that is its
	// opt-in: the run that deploys the credentials service on an installation
	// that has none is the run that deploys the intake beside it, and the hop —
	// a subcommand of the same image — only for an installation that asked
	// for it. The block is the ask (var.voice_service, off unless the
	// installation turns it on), nothing composes it from the local config the
	// way the service's own block is composed, and an installation that never
	// wrote one plans no hop at all: no service, no account and no public
	// invoker binding. An installation that HAS one keeps it through prepare's
	// carry (init.go's CarriedVoiceService) and has its image moved with the two
	// services beside it (moveCredentialsImage).
	if err := e.wd.WriteVars(doc); err != nil {
		return userErr("writing the installation's %s: %v", infra.VarsFile, err)
	}
	return nil
}

// credentialsServiceOptedIn is lc as the installation this run is about to
// deploy the credentials service into reads: the same config with an empty
// credentials_service block when it carries none, and lc itself otherwise.
//
// The block's PRESENCE is the opt-in every reader of it gates on — the
// deployment's own review-job table (infra.Credentials), the implicit default
// review job (infra's implicitReviewVariant) and, at launch time, the checks
// that refuse a review on an installation with no service — and the run that
// writes the block is the one run where the config does not hold it yet. A
// writer that read the config as it stands would compose an installation one
// run behind the deployment: a service that exists with no review job of the
// implicit kind, and a job that appears only on the next `fugaro update`. The
// owner's requirement of 2026-11-13 is that a review works out of the box on
// the installation the service was deployed for, so the two are written by the
// one run.
//
// The URL is deliberately left empty, and it is not a loss: Cloud Run assigns
// it, the audience fill writes it a few steps later in this same run
// (fillCredentialsAudience), and an empty one is the state every variant's
// environment is in until then (reviewVariant adds the address only when the
// config carries one).
func credentialsServiceOptedIn(lc *localcfg.Config) *localcfg.Config {
	if lc == nil || lc.CredentialsService != nil {
		return lc
	}
	next := *lc
	next.CredentialsService = &localcfg.CredentialsService{}
	return &next
}

// installationCredentialsImage is the installation root's tfvars as they stand
// on disk, and the image they carry for the credentials service: nil when they
// carry no block at all.
//
// It is recordedCredentialsImage's read for a caller that holds no workdir —
// the checks' own case: a check runs before the stage that prepares the
// workdir, so the file the last update left is the only document it has.
func installationCredentialsImage(lc *localcfg.Config) ([]byte, string, error) {
	dir, err := infra.InstallationWorkdir(os.Getenv, lc.GCPProject)
	if err != nil {
		return nil, "", userErr("%v", err)
	}
	doc, err := infra.ReadWorkdirVars(dir, "installation")
	if err != nil {
		return nil, "", userErr("%v", err)
	}
	image, ok, err := infra.CredentialsServiceImageOf(doc)
	if err != nil {
		return nil, "", userErr("reading the installation's tfvars: %v", err)
	}
	if !ok {
		return nil, "", nil
	}
	return doc, image, nil
}

// recordedCredentialsImage is the installation root's tfvars as they carry the
// credentials service, and the image in them: nil when they carry no block at
// all, which is the state this run deploys the service into.
//
// The document is the one prepare (init.go) reads its carry from — the tfvars
// the workdir holds NOW, else the snapshot PrepareWorkdir took before it
// rebuilt the tree — so the two agree about which entry this run is working
// on. In an ordinary update the workdir is fresh and only the snapshot has it;
// in the run that deploys the block the file on disk is this run's own write,
// and that is what the pin's second pass (the loop plans and then applies)
// reads: the block is there, its image is this release's, and nothing is
// resolved twice.
//
// A run with no workdir yet reads the installation's tfvars on disk instead,
// and that is the checks' own case rather than an edge: the loop checks every
// stage before the first one runs, and the workdir is what the FIRST stage's
// run prepares (setup), so a check that reached for it would take the run down
// before it printed its plan. The file on disk is what prepare is about to
// read and carry, so the two agree there as well — and a stage that has
// prepared its workdir uses it, because by then the file on disk may be the
// run's own newer write (deployCredentialsService) and the workdir is the
// document both the carry and the move are working on.
func (e *initEngine) recordedCredentialsImage() ([]byte, string, error) {
	var docs [][]byte
	switch {
	case e.wd != nil:
		now, err := e.wd.Vars()
		if err != nil {
			return nil, "", userErr("reading the installation's tfvars: %v", err)
		}
		docs = append(docs, now, e.wd.PrevVars)
	case e.lc != nil:
		doc, _, err := installationCredentialsImage(e.lc)
		if err != nil {
			return nil, "", err
		}
		docs = append(docs, doc)
	}
	for _, doc := range docs {
		image, ok, err := infra.CredentialsServiceImageOf(doc)
		if err != nil {
			return nil, "", userErr("reading the installation's tfvars: %v", err)
		}
		if ok {
			return doc, image, nil
		}
	}
	return nil, "", nil
}

// fillAudienceFirst writes the services' own URLs into the installation root's
// tfvars before its first plan, when the outputs of an earlier apply already
// carry them: that plan then carries the audience, and fillCredentialsAudience
// finds nothing to apply (D4443). An output it cannot read, or one with no URL,
// is left to fillCredentialsAudience, which refuses it with the reason.
func (e *initEngine) fillAudienceFirst(ctx context.Context) {
	if agentMarker(os.Getenv, e.r.stdinTerminal()) != "" || e.r.o.planOnly || e.r.declined != "" {
		return
	}
	vars, err := e.wd.Vars()
	if err != nil {
		return
	}
	_, haveBlock, err := infra.CredentialsServiceImageOf(vars)
	if err != nil {
		return
	}
	_, haveIntake, err := infra.IntakeOf(vars)
	if err != nil || (!haveBlock && !haveIntake) {
		return
	}
	// A repeat run's tfvars carry both URLs already: it reads no outputs here,
	// so a root the fingerprint covers is not touched (NU3).
	url, _ := infra.CredentialsServiceURLOf(vars)
	intakeURL, _ := infra.IntakeURLOf(vars)
	if (!haveBlock || url != "") && (!haveIntake || intakeURL != "") {
		return
	}
	raw, err := e.t.Output(ctx)
	if err != nil {
		return
	}
	outs, err := infra.DecodeOutputs(raw)
	if err != nil {
		return
	}
	updated := vars
	if haveBlock && outs.CredentialsService != nil && outs.CredentialsService.URL != "" {
		if updated, err = infra.SetCredentialsServiceURL(updated, outs.CredentialsService.URL); err != nil {
			return
		}
	}
	if haveIntake && outs.Intake != nil && outs.Intake.URL != "" {
		if updated, err = infra.SetIntakeURL(updated, outs.Intake.URL); err != nil {
			return
		}
	}
	if !bytes.Equal(updated, vars) {
		if err := e.wd.WriteVars(updated); err != nil {
			fmt.Fprintf(e.r.progress(), "the services' URLs are written after the first apply: %v\n", err)
			return
		}
		e.audienceFirst = true
	}
}

// fillCredentialsAudience writes the services' own URLs into the installation's
// tfvars from the module's outputs and applies it, when they differ — the
// credentials service's and the secrets intake's, each with or without the
// other. It reports whether it applied anything.
//
// This is the second half of the audience (C1.14), and it is a second apply
// because the first one cannot do it: Cloud Run assigns the URL, Terraform
// refuses an expression that reads google_cloud_run_v2_service.credentials[0]
// .uri from inside that resource (a self-referential block), and the URL
// carries the project NUMBER, which nothing in the module learns offline. So
// the apply that CREATES the service writes the module's unassigned
// placeholder (credentials.tf's local) and its revision admits nobody; the URL
// exists the moment that apply returns, the module's own output carries it
// back (outputs.tf), and this is the apply that puts it on the revision —
// inside the same stage, so an installation this run reports as converged is
// one that serves.
//
// It needs no confirmation of its own. What the owner confirmed is the
// installation's own apply, which is what creates the services and the
// revisions this fills in; this changes ONE environment value on a service
// that is already theirs and already unreachable, so asking again would be
// asking them to re-approve the same step. A run whose tfvars already carry
// the output's URL applies nothing at all — that is every run after the first,
// because prepare carries the URL forward.
//
// The two blocks are filled independently, and that is the intake's own half
// of this task (R2): an installation the credentials service cannot be
// deployed on carries the intake alone, and this is the only write that puts
// the URL Cloud Run assigned onto its revision. A run whose tfvars carry the
// intake and no service writes the intake's URL, refuses a plan that does not
// carry it (its own sentence, because the value it wrote is its own), and
// prints the intake's line alone.
//
// The intake's SECOND class list rides the same apply (renderIntakePeople,
// WC3/R5): a workspace's own project renders the roster's people into the
// intake's block here, and that alone is a reason to apply — a person the
// roster gained between two updates changes no URL, and an apply gated on the
// audience would leave them refused by the intake until the next release. On
// every other installation there is nothing of that list to write and this
// function is what it was.
//
// An output with no URL is refused rather than skipped: the module's output
// reads the service's own uri, so an empty one means the service in the state
// is not the one this run's apply made, and a revision whose audience is not
// its own URL admits no caller however healthy it looks. So is a document that
// claims a service the outputs know nothing about: that is the misspelling
// this write is the only reader of.
//
// The tfvars are read BEFORE the outputs, because they answer whether this
// function has anything to do at all: an installation whose tfvars carry
// neither block has no audience that could be missing, and a terraform call to
// be told so is one the run does not make.
//
// Two runs it does nothing in, and both are the same rule:
//
//   - A coding agent's session, where neither service is deployed (see
//     ensureCredentialsService): the agent's apply is a plan the owner has not
//     confirmed, and this one has no confirmation to keep it out.
//   - A run that applied nothing: --plan-only by its own definition, and the
//     Firebase stage's declined arm (r.declined). The intake has an audience
//     to have filled there too, and the line it gets instead is the plan's
//     (sayIntakePlanned) — the fill is the first step that could have said
//     whether it was deployed.
func (e *initEngine) fillCredentialsAudience(ctx context.Context) (bool, error) {
	if agentMarker(os.Getenv, e.r.stdinTerminal()) != "" {
		return false, nil
	}
	r := e.r
	// The installation's own tfvars answer the question first, and they are
	// read first on purpose: a run whose tfvars carry neither block has no
	// audience to fill, and the outputs of one are not worth a terraform call —
	// which is every installation that could carry neither service, and every
	// repository's own run. The two blocks are read independently: the intake
	// is deployed alone on the installations the credentials service cannot be
	// deployed on, and the fill of its audience is the whole reason this
	// function is reached there.
	vars, err := e.wd.Vars()
	if err != nil {
		return false, userErr("reading the installation's tfvars: %v", err)
	}
	_, haveBlock, err := infra.CredentialsServiceImageOf(vars)
	if err != nil {
		return false, userErr("reading the installation's tfvars: %v", err)
	}
	_, haveIntake, err := infra.IntakeOf(vars)
	if err != nil {
		return false, userErr("reading the installation's tfvars: %v", err)
	}
	if !haveBlock && !haveIntake {
		return false, nil
	}
	// A run that applied nothing says the intake is planned rather than
	// filling an audience that is not on any revision: --plan-only by its own
	// definition, and a Firebase stage whose no-flag arm found this run may
	// neither adopt nor create the installation's database (r.declined), so
	// the block is the plan's. The service's own line is the deploy's (it is
	// the step that knows it was skipped); this is the intake's, and it is
	// printed once per run, because two stages call this function.
	if r.o.planOnly || r.declined != "" {
		if haveIntake {
			e.sayIntakePlanned()
		}
		return false, nil
	}
	raw, err := e.t.Output(ctx)
	if err != nil {
		return false, remote(err)
	}
	outs, err := infra.DecodeOutputs(raw)
	if err != nil {
		return false, remote(err)
	}
	// Each block's URL is read only where the block exists: an installation
	// whose outputs name the credentials service while its tfvars carry none is
	// the state the repository roots read as "this installation has the
	// service", and a run of it must not be told otherwise — and an
	// installation whose service cannot be deployed publishes no such output at
	// all, which is every one this task is about.
	url := ""
	if haveBlock {
		if outs.CredentialsService == nil {
			return false, userErr("the installation's tfvars carry a credentials service and its outputs carry none: the tfvars key is not the variable the installation root reads, so nothing was deployed, and the repository roots read this output to decide whether their jobs mount a model credential at all — a run must not be told the service is there")
		}
		if url = outs.CredentialsService.URL; url == "" {
			return false, userErr("the installation's outputs carry the credentials service %s with no URL: the module's output reads the service's own uri, so an empty one means the state holds something other than the service this run's apply created, and a revision whose audience is not its own URL admits no caller", outs.CredentialsService.Name)
		}
	}
	// The intake's audience is the same write, on the same apply, and for the
	// same reason: it is a second Cloud Run service with its own URL, its own
	// unassigned placeholder on the apply that creates it and its own callers
	// whose ID tokens are minted for that URL — so a run that filled only the
	// service's would leave an intake that is healthy, reachable by IAM and
	// admits nobody. It is filled with or without the service's block: the
	// intake is deployed on its own, and this is the only write that puts its
	// real address on the revision.
	intakeURL := ""
	if haveIntake {
		if outs.Intake == nil {
			return false, userErr("the installation's tfvars carry a secrets intake and its outputs carry none: the tfvars key is not the variable the installation root reads, so nothing was deployed, and every caller of the intake mints an ID token for a URL that does not exist")
		}
		if intakeURL = outs.Intake.URL; intakeURL == "" {
			return false, userErr("the installation's outputs carry the secrets intake %s with no URL: the module's output reads the service's own uri, so an empty one means the state holds something other than the service this run's apply created, and a revision whose audience is not its own URL admits no caller", outs.Intake.Name)
		}
	}
	current, err := infra.CredentialsServiceURLOf(vars)
	if err != nil {
		return false, userErr("reading the installation's tfvars: %v", err)
	}
	currentIntake, err := infra.IntakeURLOf(vars)
	if err != nil {
		return false, userErr("reading the installation's tfvars: %v", err)
	}
	// And the intake's second class list, which is the same write for the same
	// reason one step over (WC3, R5, D3143): the people of the workspace's
	// roster, rendered from the roster itself and written into the intake's own
	// block. It rides this apply because this is the apply that carries the
	// install's own block onto the revision — the block the installation stage
	// wrote a few steps before — and because a person the roster gains between
	// two runs changes no URL at all: a step gated on the audience alone would
	// leave them refused until the next release.
	// An accounts command leaves the roster to `fugaro update`: a person it
	// dropped would hold this apply's URL back (F17).
	peopleChanged := false
	if !r.o.leavesRemovals() {
		if vars, peopleChanged, err = e.renderIntakePeople(ctx, vars); err != nil {
			return false, err
		}
	}
	if current == url && currentIntake == intakeURL && !peopleChanged {
		if e.audienceFirst {
			e.audienceFirst = false
			if haveBlock {
				fmt.Fprintf(r.w, "the credentials service's audience is its own URL: %s\n", url)
			}
			if haveIntake {
				e.sayIntakeAudience(intakeURL)
			}
		}
		return false, nil
	}
	updated := vars
	if haveBlock {
		if updated, err = infra.SetCredentialsServiceURL(vars, url); err != nil {
			return false, userErr("setting the credentials service's URL in the installation's %s: %v", infra.VarsFile, err)
		}
	}
	if haveIntake {
		if updated, err = infra.SetIntakeURL(updated, intakeURL); err != nil {
			return false, userErr("setting the secrets intake's URL in the installation's %s: %v", infra.VarsFile, err)
		}
	}
	if err := e.wd.WriteVars(updated); err != nil {
		return false, userErr("writing the installation's %s: %v", infra.VarsFile, err)
	}
	changed, err := e.t.Plan(ctx, infra.PlanFile)
	if err != nil {
		return false, remote(err)
	}
	if !changed {
		if !haveBlock {
			// An intake-only installation's plan: the same question about the
			// other service, and its own sentence, because the value a plan
			// that does nothing refuses is the one this run wrote.
			return false, userErr("the installation plans nothing with the secrets intake's url set to its own address: var.intake.url reaches no revision")
		}
		return false, userErr("the installation plans nothing with credentials_service.url set to the service's own URL: the module does not carry that value onto the revision, so no revision would ever carry the audience its callers' ID tokens are minted for (the secrets intake's url is written in the same apply, and one that plans nothing is just as wrong for it)")
	}
	plan, err := e.t.Show(ctx, infra.PlanFile)
	if err != nil {
		return false, remote(err)
	}
	r.planBlock(plan)
	if r.fenced(plan) {
		if err := e.wd.WriteVars(vars); err != nil {
			return false, userErr("putting the installation's %s back: %v", infra.VarsFile, err)
		}
		return false, nil
	}
	// The managed gate judges this plan exactly as it judges the installation
	// root's own: it is a second apply inside the same stage, and a session the
	// gate let through may not make one it never read. It is handed no imports
	// because this plan has none — every resource in it is in the state already,
	// and the cover consults that list only for a change that carries an import
	// (tf.Cover.NotCovered).
	gated, err := r.gateStep(ctx, e.t, nil, r.coverOf(r.coverReasons), nil, nil, nil)
	if err != nil {
		return false, err
	}
	if !gated {
		if err := r.guard(ctx, e.c, plan, nil); err != nil {
			return false, err
		}
	}
	if err := e.t.Apply(ctx, infra.PlanFile); err != nil {
		return false, remote(err)
	}
	r.res.Applied = true
	r.countExtra(infra.CountPlan(plan))
	if haveBlock {
		fmt.Fprintf(r.w, "the credentials service's audience is its own URL: %s\n", url)
	}
	if haveIntake {
		e.sayIntakeAudience(intakeURL)
	}
	return true, nil
}

// sayIntakePlanned is the intake's own line on a run that applied nothing
// (R4): the fill is the first step that could have said whether the intake was
// deployed, and a run whose apply never happened says it is planned instead.
// Once per run, because the installation stage and the Firebase stage are one
// run's two callers of the fill.
func (e *initEngine) sayIntakePlanned() {
	if e.intakeSaid {
		return
	}
	e.intakeSaid = true
	fmt.Fprintf(e.r.w, "the secrets intake is planned\n")
}

// sayIntakeAudience is the intake's own line after the apply that carried its
// address onto the revision: the audience, and once per run (intakeSaid).
func (e *initEngine) sayIntakeAudience(url string) {
	if e.intakeSaid {
		return
	}
	e.intakeSaid = true
	fmt.Fprintf(e.r.w, "the secrets intake's audience is its own URL: %s\n", url)
}

// renderIntakePeople is vars with the intake's second class list rendered from
// the workspace's roster, and whether it changed (WC3, R5).
//
// WHO IT IS FOR. The roster's people are the workspace's, and their tokens live
// in the workspace project's own intake (D3143): a person the roster names is
// admitted to that installation's `fugaro_u_` half under their own sub, and to
// nothing else of it. So this runs on ONE installation — a workspace's own
// project, which is the installation whose config declares the owner's half of
// the membership (workspaceDeclared) — and every other installation, every
// member's included, writes nothing here. A member holds no grant on the
// workspace's project at all (spec §5), so its run must not reach for the
// workspace's database: the predicate is asked before any database is opened,
// which is the workspace record stage's own rule (update_workspace.go).
//
// A read that fails leaves the list where it is and does not stop the upgrade,
// which is the fail-closed direction and this file's own rule for the intake's
// block (writeCarriedCredentials): an installation whose roster cannot be read
// keeps the people it admits, and the next run tries again. A roster that is
// NOT THERE is a different answer and an empty list: the node is what
// `fugaro workspace init` writes first (WU24), a workspace without one names
// nobody, and keeping the grants of a roster that is gone would be the widening
// nothing asks for.
//
// The write is omitted when the CLASS the module reads already says this: the
// block's people list is only half of it, because the module composes the class
// the revision is handed from the launchers and this list together
// (infra.IntakeClass, intake.tf's local.intake_accounts). So a roster that
// gained or lost a person the launchers already carry changes the list and not
// the class, and writing the block for one would leave the apply with no plan to
// make — which is the state the fill's own refusal reads as the module not
// carrying the class onto the revision at all, and blames the audience for. An
// ordinary update of a workspace's project writes nothing and applies nothing
// here, and so does one whose roster moved only over a launcher.
func (e *initEngine) renderIntakePeople(ctx context.Context, vars []byte) ([]byte, bool, error) {
	if e.lc == nil || !workspaceDeclared(e.lc) {
		return vars, false, nil
	}
	spec, have, err := infra.IntakeOf(vars)
	if err != nil || !have {
		return vars, false, nil
	}
	people, err := e.rosterPeople(ctx)
	if err != nil {
		fmt.Fprintf(e.r.w, "the secrets intake's people were not read from the workspace's roster: %v\n", err)
		return vars, false, nil
	}
	launchers, err := infra.LauncherAccountsOf(vars)
	if err != nil {
		return vars, false, nil
	}
	if slices.Equal(infra.IntakeClass(launchers, people), infra.IntakeClass(launchers, spec.People)) {
		return vars, false, nil
	}
	next, err := infra.SetIntakePeople(vars, people)
	if err != nil {
		return vars, false, userErr("setting the secrets intake's people in the installation's %s: %v", infra.VarsFile, err)
	}
	return next, true, nil
}

// rosterPeople is the workspace's roster as the intake's class list: the
// canonical addresses of its humans (infra.IntakePeople), read from the
// workspace's own database.
//
// The database is this installation's own budget backend, which for a
// workspace's own project IS the workspace's (the workspace is named after that
// project, F21/D1290): the roster is the node at workspaceRosters/<name> in it
// (workspace.PathRoster), and the name is the config's own (workspaceNameOf).
// The node is read rather than resolved through workspaceRosterAt, which
// REFUSES an absent one: a workspace whose roster is not written yet is a
// workspace with no people, and an update is not the command that fails over it.
func (e *initEngine) rosterPeople(ctx context.Context) ([]string, error) {
	roster, found, err := e.rosterOf(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		return []string{}, nil
	}
	return infra.IntakePeople(roster), nil
}

// rosterOf is the workspace's roster document itself, or found false for a
// workspace whose roster is not written yet — the state rosterPeople reads as
// no people, and the one every caller of it has to answer for rather than
// decode.
func (e *initEngine) rosterOf(ctx context.Context) (*workspace.Roster, bool, error) {
	lc, db, err := budgetDBFor(ctx, e.lc)
	if err != nil {
		return nil, false, err
	}
	store, err := workspace.NewRosterStore(db, workspaceNameOf(lc))
	if err != nil {
		return nil, false, err
	}
	node, found, err := store.Read(ctx)
	if err != nil {
		return nil, false, dbErr(lc, err, false)
	}
	if !found {
		return nil, false, nil
	}
	roster, err := workspace.DecodeRoster(node.Raw)
	if err != nil {
		return nil, false, userErr("%s: %v", store.Path(), err)
	}
	return roster, true, nil
}

// newInstallationStage is stage 3: init's installation engine. With
// --firebase-project the installation is the Firebase engine's first apply, so the
// stage is skipped.
func newInstallationStage(e *initEngine) *engineStage {
	return &engineStage{e: e, name: initflow.Installation, did: func() string { return e.newMachine },
		skip: func() string {
			if e.r.o.firebase != "" {
				return "applied as the first step of the firebase backend"
			}
			return ""
		},
		run: func(ctx context.Context) error {
			if err := e.setup(ctx); err != nil {
				return err
			}
			if e.firstRun() { // no local config yet (or one a paused setup wrote): is the installation already there (a new machine's update)?
				switch ok, err := e.r.installationExists(ctx, e.c, e.spec); {
				case err != nil:
					return err
				case !ok && e.r.projectFromCheckout:
					// The checkout's fugaro.yaml named the project alone, and a
					// project whose state bucket is not there or holds no
					// installation state has no installation: only `fugaro setup`
					// creates one, and a file a checkout carries must not steer a
					// whole first installation into the project it names (#6929).
					return userErr("only the checkout's fugaro.yaml named this project, and it has no installation: run fugaro setup")
				case ok:
					if resume, err := e.resumesFirstApply(ctx); err != nil {
						return err
					} else if !resume {
						return e.r.newMachineConfig(ctx, e)
					}
				}
				if err := e.defaultMembers(ctx); err != nil {
					return err
				}
				e.writeFirstApplyPending()
			}
			e.copyHistoryFirst(ctx)
			if err := e.ensureCredentialsService(ctx); err != nil {
				return err
			}
			// What the second apply and the audience fill would move, put in
			// this apply's spec and tfvars, so a version change plans the root
			// once before the policy node and once for the credentials image
			// after it (D4443).
			lc := e.lc
			pin := ""
			was := ""
			if lc != nil {
				was = lc.BaseImages[config.BaseKind]
			}
			next, pinFirst := e.pinBaseFirst(ctx)
			if pinFirst {
				if pinned, err := installOptions(e.r.o, next); err == nil {
					e.spec.CatalogCheck, e.spec.Reports, e.spec.ProfileJobs = pinned.CatalogCheck, pinned.Reports, pinned.ProfileJobs
				}
				// The jobs deploy on this pin, so the config records it with
				// the apply, as the images stage's record would (D4687).
				next.ImageSource = e.images.allow()[0]
				pin = next.BaseImages[config.BaseKind]
				lc = next
			}
			e.fillAudienceFirst(ctx)
			written, err := e.r.install(ctx, e.c, e.t, e.wd, lc, e.spec, e.path, e.old)
			if err != nil {
				return err
			}
			// The fill plans the same root again, and would apply what the fence
			// held or refuse a service that was never created (F11).
			if e.r.fenceHeld {
				return nil
			}
			if pinFirst && written {
				e.adoptFirstApplyPin(next, pin)
				if e.basePinRecorded && was != pin {
					host, _ := infra.RegistryHost(e.lc) // pinBaseFirst read it
					e.baseReplaced = []string{curVersion(was, host, config.BaseKind, baseOwner(e.lc))}
				}
			}
			_, err = e.fillCredentialsAudience(ctx)
			return err
		},
		left: promptLeft(initflow.Installation, "run the command below: it asks you nothing and the apply goes ahead", e.r.o.doorName()),
	}
}

// adoptFirstApplyPin makes the engine's config the one install wrote, with the
// base pin the first apply deployed.
func (e *initEngine) adoptFirstApplyPin(next *localcfg.Config, pin string) {
	// A publish in install wrote a newer generation to e.lc, and next is a copy
	// from before it (D4453).
	have, err1 := strconv.ParseInt(e.lc.ProjectConfigGeneration, 10, 64)
	mine, err2 := strconv.ParseInt(next.ProjectConfigGeneration, 10, 64)
	if err1 == nil && (err2 != nil || have > mine) {
		next.ProjectConfigGeneration = e.lc.ProjectConfigGeneration
	}
	*e.lc = *next
	// A config that moved under the write replaces next whole, pin included.
	e.basePinRecorded = next.BaseImages[config.BaseKind] == pin
}

// newOrchestratorGrantStage drops the hand-made job grant the orchestrator no
// longer needs, after the credentials service that launches for it runs this
// release's image: before that the route is not served and the direct path still
// needs the grant. It only removes, so a run in flight holds nothing it touches.
func newOrchestratorGrantStage(e *initEngine) *engineStage {
	return &engineStage{e: e, name: initflow.OrchestratorGrant, isolate: true,
		check: func(ctx context.Context) (initflow.Status, error) {
			if e.c == nil || e.c.Run == nil {
				return initflow.Status{State: initflow.Skipped, Detail: "no project to read the jobs of", Idle: true}, nil
			}
			// A read that fails is a stage still to run: its own warning says why.
			const probe = "row"
			if _, w := infra.RemoveOrchestratorJobGrant(ctx, e.c, e.lc.GCPProject, e.lc.Region, probe); len(w) == 0 {
				return initflow.Status{State: initflow.Skipped, Detail: "the orchestrator holds no job grant", Idle: true}, nil
			}
			return initflow.Status{State: initflow.Todo, Detail: "plans when applied"}, nil
		},
		run: func(ctx context.Context) error {
			if e.r.o.planOnly {
				return nil
			}
			n, warns := infra.RemoveOrchestratorJobGrant(ctx, e.c, e.lc.GCPProject, e.lc.Region, e.orchestratorGrantHold())
			for _, w := range warns {
				e.r.warn(w)
			}
			if n > 0 {
				fmt.Fprintf(e.r.screen(), "removed the orchestrator's hand-made job grant on %d jobs; launches go through the credentials service\n", n)
			}
			return nil
		},
		left: promptLeft(initflow.OrchestratorGrant, "run the command below: it asks you nothing and removes the grant", e.r.o.doorName()),
	}
}

// orchestratorGrantHold is why the grant stays this run, "" once the credentials
// service runs this release's image and serves the launch route. It is read
// when the stage runs: the move it waits for is an earlier stage's.
func (e *initEngine) orchestratorGrantHold() string {
	const kept = "the orchestrator's job grant stays: the credentials service is not on this release yet"
	ver := releaseVersion()
	doc, _, err := e.recordedCredentialsImage()
	if err != nil || doc == nil || ver == "" {
		return kept
	}
	if stale, err := servicesImageStale(ver, doc); err != nil || stale {
		return kept
	}
	return ""
}

// firebaseProjectWord is --firebase-project's value in a printed command: the
// installation's own GCP project id, the only value it takes.
func (e *initEngine) firebaseProjectWord() string {
	if e.lc == nil {
		return firebaseProjectIDWord("")
	}
	return firebaseProjectIDWord(e.lc.GCPProject)
}

// firebaseProjectIDWord is --firebase-project's value in a command printed
// anywhere else. The flag is a string flag with no default, so a message that
// stopped at the flag prints a command nobody can run; the id is what it
// takes, and a caller with none to read prints the placeholder to type.
func firebaseProjectIDWord(id string) string {
	if id == "" {
		return "<gcp-project-id>"
	}
	return quoteWord(id)
}

// historyJobOfThisRun reports whether the history job's own apply belongs to
// this run's second installation stage. It is true where this run has read the
// Firebase root's outputs — r.fb, which the flag's path sets and the no-flag
// path sets when it adopted or created the database (AB7, R2) — and where the
// flag asked for the history job, whose apply is the one that reads them.
//
// What it is NOT is "the installation has a budget backend": an installation
// whose config already records the database reaches the Firebase root in a
// plain update only while that root's state is still missing the run index's
// composite indexes (RI2, firebaseSkip), and the history job for every other
// such run is composed by the FIRST apply from the recorded backend
// (installOptionsCarrying) and deployed there.
func (e *initEngine) historyJobOfThisRun() bool {
	return e.r.fb != nil || e.r.o.firebase != ""
}

// budgetDatabaseKnown reports whether this machine's local config already
// records the installation's budget database: the realtime database's address,
// which is the whole of what "the database exists and it is ours" means on a
// machine (F6 — the address is what a run's session is opened against, and the
// Firebase project alone is what a config that has never seen one names). The
// stage that adopts or creates a database is skipped where this answers true
// (F34), which is every converged installation — except for the one thing such
// an installation can still owe, the Firebase root's run index composite
// indexes, which firebaseSkip decides on the state because nothing else can
// create them (RI2).
func (e *initEngine) budgetDatabaseKnown() bool {
	return e.lc.Budget != nil && e.lc.Budget.RTDBURL != ""
}

// installationRootCovered reports whether this run's own installation-root
// inputs are already covered by the fingerprint the installation's last
// converged run stored: the images stage may then submit its builds before the
// root is planned, because the root it would otherwise wait for plans nothing
// (D3475). It is the fingerprint match the plan asks for, and never the
// machine's mere record of a database: an upgrade moves the release, which is a
// fingerprint input, so a run whose root the record does not cover — one whose
// plan may add the registry repository, the deployer's grants or the outputs
// the builds read — waits for it as every other stage does.
//
// It refines this run's spec exactly as installRoot does (installationPlanInputs,
// retire false), writes the same tfvars through prepare, and asks the same store
// rootUnchanged asks (rootFingerprint, storedRootFingerprint). Any error — the
// spec that will not refine, the tfvars that will not write, the fingerprint
// that will not compute — answers false: planning a root that did not need it is
// cheap, and submitting builds before a root that then applies is the one thing
// not to do.
//
// The answer is memoized: every converge of the same run asks once, and the
// tfvars the probe writes are the ones installRoot's own prepare writes again.
func (e *initEngine) installationRootCovered(ctx context.Context) bool {
	if e.rootCovered != nil {
		return *e.rootCovered
	}
	covered := func() bool {
		if err := e.setup(ctx); err != nil {
			return false
		}
		spec, im, verifiers, _, err := e.r.installationPlanInputs(ctx, e.c, e.lc, e.spec, false)
		if err != nil {
			return false
		}
		if _, err := prepare(e.wd, spec, im, verifiers, false); err != nil {
			return false
		}
		if err := e.r.dropLegacyJobAxes(e.wd); err != nil {
			return false
		}
		vars, err := e.wd.Vars()
		if err != nil {
			return false
		}
		fp, err := e.r.rootFingerprint(e.wd, vars)
		if err != nil {
			return false
		}
		_, ok := e.r.storedRootFingerprint(ctx, e.c, spec.StateBucket, fp)
		return ok
	}()
	e.rootCovered = &covered
	return covered
}

// budgetBackendOn reports whether the installation has a budget backend at all:
// the switch the installation root's `enable_budget` is set from — this run's
// --firebase-project, or a config that records the backend, by its address or by
// the project it lives in. It is one door earlier than budgetDatabaseKnown: this
// machine may know only the project, while the installation has the database.
//
// It is installOptionsCarrying's own expression (init.go), respelled: the two
// must answer the same question, because one decides whether the history
// account is applied and the other who is shown as able to change a cap on it.
// It is one half of what the budget admins' review asks (init_review.go's
// budgetAdminsGetAccess), which also answers for a run that is about to build
// the backend and so grants those admins their role in this run's own applies.
func (e *initEngine) budgetBackendOn() bool {
	return e.r.o.firebase != "" || e.lc.Terraform.BudgetBackend ||
		(e.lc.Budget != nil && e.lc.Budget.FirebaseProject != "")
}

// newFirebaseStage is stage 4: update --firebase-project's engine, which is two
// confirmed applies (the installation's history account, the Firebase root)
// and the database steps. The installation again, for the history job, is
// the installation-2 stage, after the images stage has mirrored the image.
//
// With no flag it is the same engine with one decision in front of it (AB7,
// R2, init_firebase.go's noFlagBudgetDatabase): the stage acts only to adopt the
// database this installation already has or to create one where there is none,
// in the installation's own project, and where this run may not create one it
// changes nothing and says so in one line (r.declined, which the stage reports
// as what it has to say). It is skipped where this machine already records the
// database (F34) and where nothing would answer the confirmation a creation
// needs (F4, cannotCreateTheDatabase), and the flag's own path — the one value
// it could always take, the installation's own project — is untouched.
// The skip is the one that reads (Check and not skip): the run index's
// composite indexes are the Firebase root's and only its apply creates them
// (RI2, F10), and so is the workspace's read of a member's database (WS1,
// D2988), so a converged installation is still this stage's while the root's
// state does not carry them — and while the credential may make the IAM
// changes that root's apply makes, which is F34's own operator case. The
// second question is what makes a member's plain `fugaro update` the whole of
// its step: the pin `fugaro workspace add` wrote is not in any state yet, so
// the very next update is one this stage runs, with no flag and no second
// command.
//
// firebaseSkip answers it, and everything it cannot read leaves F34's line
// standing, because the update of a converged installation must not fail over
// a read the stage does not need to run: the indexes it does not create this
// time are created by the update that can read them.
func (e *initEngine) firebaseSkip(ctx context.Context) string {
	if e.r.o.firebase != "" {
		return ""
	}
	if e.budgetDatabaseKnown() {
		const known = "the project config already records the budget database: this stage with no --firebase-project only adopts or creates one, and there is one"
		// setup's own failure is the run's to report and not this check's: every
		// stage that, unlike this one, has to run calls it too.
		if err := e.setup(ctx); err != nil {
			return known
		}
		issuer := e.r.issuerAccount(ctx, e.c, e.t, e.wd, e.lc, e.spec)
		wait, why := e.r.firebaseRootWait(ctx, e.c, e.bin, e.spec.StateBucket, cmp.Or(e.r.o.firebaseProject(), e.lc.GCPProject), e.lc, e.spec, issuer)
		if !wait {
			return known + why
		}
		return ""
	}
	// F4/R2's answer is asked HERE and not in the stage's own arm,
	// because the arm is only reached by a run that can answer: the
	// loop leaves a stage whose steps nothing can confirm to the user,
	// which is the stop R2 replaces with one line and a run that
	// carries on.
	if why, yes := e.r.cannotCreateTheDatabase(); yes {
		return why
	}
	return ""
}

func newFirebaseStage(e *initEngine) *engineStage {
	return &engineStage{e: e, name: initflow.Firebase, did: func() string { return e.newMachine },
		check: func(ctx context.Context) (initflow.Status, error) {
			if why := e.firebaseSkip(ctx); why != "" {
				return initflow.Status{State: initflow.Skipped, Detail: why, Idle: true}, nil
			}
			return initflow.Status{State: initflow.Todo, Detail: "plans when applied"}, nil
		},
		run: func(ctx context.Context) error {
			// This run's own answer, cleared before the stage speaks: the plan
			// pass and the apply pass both run the engine, and a line left over
			// from the plan would be reported for an apply that did not say it.
			e.r.declined = ""
			if err := e.setup(ctx); err != nil {
				return err
			}
			// With no flag the installation stage has decided, and may have just
			// created the installation.
			if e.r.o.firebase != "" && e.firstRun() {
				ok, err := e.r.installationExists(ctx, e.c, e.spec)
				if err != nil {
					return err
				}
				if ok {
					// An apply from this machine's empty member lists would
					// remove everyone's roles (#6873).
					if resume, err := e.resumesFirstApply(ctx); err != nil {
						return err
					} else if !resume {
						return e.r.newMachineConfig(ctx, e)
					}
				}
				if err := e.defaultMembers(ctx); err != nil {
					return err
				}
				e.writeFirstApplyPending()
			}
			if err := e.ensureCredentialsService(ctx); err != nil {
				return err
			}
			// &e.spec and not e.spec: the stage sets the `enable_budget` switch
			// on the run's own spec once the database exists, so the stages
			// behind this one carry it too (initFirebase).
			if err := e.r.initFirebase(ctx, e.c, e.t, e.wd, e.bin, e.lc, &e.spec, e.path, e.old); err != nil {
				return err
			}
			_, err := e.fillCredentialsAudience(ctx)
			return err
		},
		declined: func() string { return e.r.declined },
		left:     promptLeft(initflow.Firebase, "run the command below: it asks you nothing and each apply goes ahead", e.r.o.doorName(), "--firebase-project", e.firebaseProjectWord()),
	}
}

// newInstallation2Stage is stage 6: the installation root once more, deploying
// what only the images stage's own work makes deployable — the history job,
// whose image that stage mirrors, the installation's two scheduled jobs, which
// run FROM the base image it pins: the catalog check job (#1843) and the
// reports job (R7) — and the shared project jobs, whose image is the project's
// catalog default and so the same base image (S10, D2305).
func newInstallation2Stage(e *initEngine) *engineStage {
	return &engineStage{e: e, name: initflow.Installation2, isolate: true,
		skip: func() string {
			switch {
			// F29: what deploys the history job is this run having the Firebase
			// root's outputs, not the flag that used to be the only way to get
			// them — the no-flag update that just adopted or created the
			// database reaches this stage with them.
			case e.historyJobOfThisRun(), e.catalogJobAwaitsItsBase(), e.reportsJobAwaitsItsBase():
				return ""
			case e.catalogBaseIsMissing():
				return "the project's image catalog builds its entries FROM base_images." + config.BaseKind + ", which this run does not pin: the catalog check job runs FROM that image and nothing else deploys it, so the catalog's entries are checked by nothing until a run that pins it is through"
			case infra.CatalogBuilds(e.lc):
				return "the first apply already deployed the scheduled jobs from the recorded base image: this stage has nothing of its own"
			}
			if e.budgetBackendOn() {
				return "the first apply deployed the history job from the budget backend the project config records: this stage has nothing of its own"
			}
			return "the installation has no budget backend, so there is no history job to deploy: run fugaro update once a project owner has created one"
		},
		run: func(ctx context.Context) error {
			if err := e.setup(ctx); err != nil {
				return err
			}
			// The installation's spec is read the run's own way again: it was
			// built before the images stage, and the base image both scheduled
			// jobs run FROM is one of the things that stage moves — a job this
			// apply left at the image the run started with would lag an entire
			// `fugaro update` behind. installSpec and not installOptions, for
			// the reason the repository stage reads it that way too: a config
			// this run cannot compose the default profile's job from must not
			// stop a stage of a converging update.
			next, err := installOptions(e.r.o, e.lc)
			if err != nil {
				return err
			}
			e.spec.CatalogCheck = next.CatalogCheck
			e.spec.Reports = next.Reports
			// The profile jobs run the same default entry's image, so they lag
			// the same way if left on the spec built before the pin.
			e.spec.ProfileJobs = next.ProfileJobs
			// F29: the history job is this stage's own apply where this run has
			// the Firebase root's outputs, whether the flag asked for them or
			// the no-flag arm adopted or created the database.
			if e.historyJobOfThisRun() {
				return e.r.firebaseHistory(ctx, e.c, e.t, e.wd, e.lc, e.spec)
			}
			return e.r.installCatalogCheck(ctx, e.c, e.t, e.wd, e.lc, e.spec)
		},
		leftFor: func() initflow.Left {
			if e.historyJobOfThisRun() {
				return promptLeft(initflow.Installation2, "run the command below: it asks you nothing and applies the history job", e.r.o.doorName(), "--firebase-project", e.firebaseProjectWord())
			}
			return promptLeft(initflow.Installation2, "run the command below: it asks you nothing and applies the scheduled jobs", e.r.o.doorName())
		},
	}
}

// newCredentialsStage is the stage immediately after the policy one: the
// installation root once more, with the credentials service's image moved onto
// this release's.
//
// It is here and nowhere else because the service reads the published node on
// every call and refuses a node its own binary does not understand, so a
// release whose node version moves has to move the node before the process
// that reads it is replaced (initflow.CredentialsService has the order and the
// window the order leaves; the owner's ruling of 2026-11-10). The block's
// EXISTENCE is still the installation stage's own work (ensureCredentialsService):
// this stage moves an image that is already there, and the two are one step
// apart in the tfvars — the block, then the image inside it.
//
// Its skip is what keeps a converged installation from planning the root a
// second time: a run whose four recorded images are already this release's, or
// whose tfvars carry no block at all, has nothing to move and answers with the
// sentence rather than an apply. It asks the same predicate the move does
// (servicesImageStale, which is credentialsImageStale over all four services),
// so the two can never disagree about whether there is anything to do — the
// disagreement that would leave a hop hand-written onto an older release where
// it is while the credentials service beside it is current.
func newCredentialsStage(e *initEngine) *engineStage {
	// Declared before its literal, not with it: the run closure below reads
	// the held set off the stage (Held), and a variable is not in scope
	// inside its own initializer.
	var st *engineStage
	st = &engineStage{e: e, name: initflow.CredentialsService, isolate: true,
		skip: func() string {
			if m := agentMarker(os.Getenv, e.r.stdinTerminal()); m != "" {
				return credentialsSessionHeld
			}
			ver := releaseVersion()
			if ver == "" {
				return credentialsDevBuildHeld
			}
			doc, image, err := e.recordedCredentialsImage()
			switch {
			case err != nil:
				// The run reports the read's own failure: a stage that could not
				// read the tfvars may not answer "nothing to move" about them.
				return ""
			case doc == nil && infra.CredentialsInstallationFacts(e.lc) != nil:
				return "the installation's tfvars carry no credentials service"
			case doc == nil:
				// A fresh setup: the first apply had no remote repository to
				// pin the image through and no Firebase database yet.
				return ""
			}
			stale, err := servicesImageStale(ver, doc)
			switch {
			case err != nil:
				// A document whose blocks the predicate cannot read is one this
				// stage may not answer "nothing to move" about either.
				return ""
			case stale:
				return ""
			}
			if write, _ := e.orchestratorVerdict(doc, image); write {
				// The block is this run's to write: the resident orchestrator
				// (update_orchestrator.go), which every installation that can carry
				// one gets from this one command.
				return ""
			}
			if e.minterGrantOwed() {
				// LM14: the runs' identity grant has not moved yet, and this
				// stage is the one that moves it — the probe runs after the
				// image move below and the apply that carries the switch after
				// the probe. A skipped stage would leave the people's rows on
				// every installation that ever converges again.
				return ""
			}
			return "the recorded image is already this release's" + e.orchestratorLeftOff(doc, image)
		},
		run: func(ctx context.Context) error {
			if err := e.setup(ctx); err != nil {
				return err
			}
			if doc, _, err := e.recordedCredentialsImage(); err != nil {
				return err
			} else if doc == nil {
				if infra.CredentialsInstallationFacts(e.lc) != nil {
					return nil
				}
				if e.credentialsErr != nil {
					e.credentialsRead = false // the remote repository exists by now
					if _, err := e.credentialsResolve(ctx); err != nil {
						e.r.warn(oneLineCLI("the credentials service is not deployed; run `fugaro update` to retry: " + err.Error()))
						return nil
					}
				}
				if err := e.ensureCredentialsService(ctx); err != nil {
					return err
				}
				if doc, _, err = e.recordedCredentialsImage(); err != nil || doc == nil {
					return err // still nothing to apply, and the reason was said
				}
			}
			if err := e.moveCredentialsImage(ctx); err != nil {
				return err
			}
			_, wrote, err := e.ensureOrchestratorBlock()
			if err != nil {
				return err
			}
			e.r.rootPlanEmpty, e.r.rootApplied = false, false
			e.r.installLabel = orchestratorInstallLabel(wrote)
			// LM14: the runs' identity grant moves here, after the image move
			// above and before the apply below. The probe is what licenses it
			// (R8), and the switch it turns off is what the apply below carries
			// into the installation root — the resident orchestrator's row. The
			// people's rows need no apply of their own since LM18: the Firebase
			// module declares neither them nor their switch, so the root's own
			// apply plans them away.
			moved, why := false, ""
			if e.minterGrantOwed() {
				moved, why = e.probeTheIssuer(ctx)
				switch {
				case moved:
					off := false
					e.spec.PeopleMinter = &off
				case why != "":
					// The cause reaches the run's log beside the screen, as
					// every other line this stage says does: a refusal whose
					// status and code were read back is the one fact an
					// operator reads afterwards.
					fmt.Fprintf(e.r.screen(), "the runs' identity grant stays where it is: %s\n", why)
				}
			}
			_, _, err = e.r.installRoot(ctx, e.c, e.t, e.wd, e.lc, e.spec)
			if err := e.orchestratorApplied(wrote, err); err != nil {
				return err
			}
			e.serviceMoves()
			if _, err := e.fillCredentialsAudience(ctx); err != nil {
				return err
			}
			if err := e.finishServices(ctx); err != nil {
				return err
			}
			if !moved {
				return nil
			}
			fmt.Fprintf(e.r.screen(), "the runs' identity grant moved to the credentials service: the people's minter rows and the resident orchestrator's are gone\n")
			return nil
		},
		left: promptLeft(initflow.CredentialsService, "run the command below: it asks you nothing and moves the credentials service onto this release's image", e.r.o.doorName()),
	}
	return st
}

// finishServices is what a run that just deployed the services still owes in
// the same run: the local config's blocks, which credentials-copy and every
// command read, and the issuer's grant on the token signer, which only the
// Firebase root makes and which ran before there was a service to name.
func (e *initEngine) finishServices(ctx context.Context) error {
	r := e.r
	if r.o.planOnly || r.declined != "" || agentMarker(os.Getenv, r.stdinTerminal()) != "" {
		return nil
	}
	raw, err := e.t.Output(ctx)
	if err != nil {
		return remote(err)
	}
	outs, err := infra.DecodeOutputs(raw)
	if err != nil {
		return remote(err)
	}
	if err := e.recordServices(ctx, outs); err != nil {
		return err
	}
	cs := outs.CredentialsService
	if cs == nil || cs.Account == "" || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return nil
	}
	fp := cmp.Or(r.o.firebaseProject(), e.lc.Budget.FirebaseProject, e.lc.GCPProject)
	managed, ok := r.firebaseIndexesInState(ctx, e.c, e.bin, e.spec.StateBucket, fp)
	if !ok {
		r.warn("the token signer's issuer_minter grant was not checked: the Firebase root's state could not be read")
		return nil
	}
	for a := range managed {
		if strings.HasPrefix(a, "module.firebase.google_service_account_iam_member.issuer_minter") {
			return nil
		}
	}
	if may, err := infra.CanMakeIAMChanges(ctx, e.c, fp); err != nil {
		r.warn(oneLineCLI("the token signer's issuer_minter grant is missing and your IAM rights could not be read: " + err.Error()))
		return nil
	} else if !may {
		r.warn("the token signer's issuer_minter grant is missing: it takes an account that may change the IAM of project " + fp)
		return nil
	}
	fmt.Fprintln(r.w, "The token signer lacks the issuer_minter grant for the credentials service: applying the Firebase root")
	return e.applyFirebaseAgain(ctx, firebaseRootInputs{fp: fp, outs: outs, issuer: cs.Account})
}

// applyFirebaseAgain applies the Firebase root once more in a run whose own
// stage for it has passed, for a grant that names what a later stage created.
func (e *initEngine) applyFirebaseAgain(ctx context.Context, in firebaseRootInputs) error {
	r := e.r
	admins, _, _, err := infra.ProjectAdmins(ctx, e.c, e.lc.GCPProject)
	if err != nil {
		return initErr(err)
	}
	if len(admins) == 0 && len(r.budgetAdmins(e.lc)) == 0 {
		return noBudgetAdmins(e.lc.GCPProject)
	}
	in.admins = admins
	_, _, err = r.applyFirebaseRoot(ctx, e.c, e.bin, e.lc, e.spec, in)
	return err
}

// recordServices adds the services' addresses to the local config. It edits the
// file as it is, never the engine's copy: a fresh setup's copy lacks what the
// stages before this one wrote.
func (e *initEngine) recordServices(ctx context.Context, outs infra.InstallationOutputs) error {
	service, intake := credentialsServiceBlock(outs.CredentialsService), intakeBlock(outs.Intake)
	if !(e.lc.CredentialsService == nil && service != nil) && !(e.lc.Intake == nil && intake != nil) {
		return nil
	}
	old, err := localcfg.ReadConfigFile(e.path)
	if err != nil {
		return userErr("recording the services: %v", err)
	}
	next, err := localcfg.ParseJoined(old)
	if err != nil {
		return userErr("recording the services: %v", err)
	}
	if next.CredentialsService == nil {
		next.CredentialsService = service
	}
	if next.Intake == nil {
		next.Intake = intake
	}
	if err := e.r.writeLocalConfig(next, e.path, old, true); err != nil {
		return err
	}
	e.lc.CredentialsService, e.lc.Intake = next.CredentialsService, next.Intake
	e.r.publishSharedConfig(ctx, next)
	return nil
}

// catalogJobAwaitsItsBase reports whether the catalog check job is what this
// stage's apply is for: the images stage is about to move the base image that
// job runs FROM, or this run has moved it already and the installation root
// the run planned carries no job from it. The catalog has to be one this
// installation builds either way — with nothing to check there is no job.
//
// The first arm is the images stage's own decision (pinsBase) and not a
// reading of the local config, which is the whole of #1843: the config a run's
// preview reads still holds the pin the run started with, so on a release
// upgrade — not only on the first pin — only the images stage can say whether
// base_images.base is about to move. The preview, the review screen built from
// it and the converge all ask this one function, so the second apply the user's
// confirmation covers is the one the preview said would happen. The second arm
// reads the base image the config will hold by the time this stage's apply
// happens (installBaseImage), not the one the preview read: a run whose own
// --base-image names base records it between the two applies.
func (e *initEngine) catalogJobAwaitsItsBase() bool {
	if !infra.CatalogBuilds(e.lc) {
		return false
	}
	if e.images != nil && e.images.pinsBase() {
		return true
	}
	img := e.installBaseImage()
	return img != "" && (e.spec.CatalogCheck == nil || e.spec.CatalogCheck.Image != img)
}

// reportsJobAwaitsItsBase reports whether the reports job is what this stage's
// apply is for: the images stage is about to move the base image the job runs
// FROM, or this run has moved it already and the installation root the run
// planned carries no job from it — or one whose image is not that base, which
// is the whole of the lag R7 exists to avoid. It is catalogJobAwaitsItsBase's
// question without the catalog, the reports job running FROM the base image and
// from nothing else, and the two are asked apart because either job can be the
// only reason this stage has anything to do.
func (e *initEngine) reportsJobAwaitsItsBase() bool {
	if e.images != nil && e.images.pinsBase() {
		return true
	}
	img := e.installBaseImage()
	return img != "" && (e.spec.Reports == nil || e.spec.Reports.Image != img)
}

// installBaseImage is the base image the installation's two scheduled jobs run
// FROM by the time the second apply happens: this run's own --base-image value
// for base when it names one, else what the local config records. The flag is
// what initRun.writeConfig writes into the config after the first apply (the
// flag wins there), so it is the only way a decision made before any apply —
// the preview and the review screen built from it — can see the base image
// that apply is about to give the project.
func (e *initEngine) installBaseImage() string {
	for _, v := range e.r.o.baseImages {
		if kind, ref, err := localcfg.ParseBaseImageFlag(v); err == nil && kind == config.BaseKind {
			return ref
		}
	}
	return e.lc.BaseImage(config.BaseKind)
}

// catalogBaseIsMissing reports the state no stage of this run can fix: the
// project's catalog is one this installation builds and no base image is
// recorded for its check job to run FROM, because this run pins none and
// names none — a development build pins nothing, and neither does a run that
// names the kinds it handles. Nothing deploys the job, so nothing checks the
// catalog's entries until a run that pins the base image is through, and the
// stage that would deploy it says so rather than reporting the run converged.
func (e *initEngine) catalogBaseIsMissing() bool {
	return infra.CatalogBuilds(e.lc) && e.installBaseImage() == ""
}

// installCatalogCheck applies the installation root again with the scheduled
// jobs the local config now names: the run that pinned the project's base
// image deploys them from it in the same run, so the catalog's entries are
// built — and the project's reports written — without a second command from
// the user.
func (r *initRun) installCatalogCheck(ctx context.Context, c *infra.Clients, t *tf.TF, wd *infra.Workdir, lc *localcfg.Config, spec infra.InstallationSpec) error {
	// The apply writes the whole installation root, and what that root holds is
	// what the label names: the catalog check job's own is named next to the
	// reports job's wherever the spec carries both (R7), and the confirmation a
	// run puts to the user is about the apply it is asking for. The catalog
	// check's job is the one that may be absent — a catalog built by nothing has
	// no job — and a label promising one the apply does not write is a
	// confirmation about another apply.
	r.installLabel = " (the reports job and its schedule)"
	if spec.CatalogCheck != nil {
		r.installLabel = " (the scheduled jobs and their schedules)"
	}
	_, stop, err := r.installRoot(ctx, c, t, wd, lc, spec)
	if err != nil || stop {
		return err
	}
	return nil
}
