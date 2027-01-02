package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// runStages runs the stage loop with the options a caller built, with the loop
// marked as running while it does: a stage reports its per-repository lines
// through the same entry point a step does, and this is what tells the two
// apart (reportRepos). Every loop this run drives goes through here — the
// converge, the wizard's questions, `apply`, `project enroll`, the accounts
// and the after-write door — so a stage's lines are a stage's wherever they
// were reported from.
func (r *initRun) runStages(ctx context.Context, stages []initflow.Stage, o initflow.Options) (*initflow.Result, error) {
	if r.agentViewErr != nil {
		return nil, r.agentViewErr
	}
	// The project's update lease, asked once more at the head of the loop for
	// the one session that could not take it at the door: in a coding agent's
	// session the lease is taken only under the managed gate, like every
	// other cloud write of that session (D1016), and the gate is read by the
	// converge just before the loop runs (gateRun). Every other run took the
	// lease at the door already, and for them this is a no-op
	// (holdUpdateLease).
	if r.lc != nil && stagesNeedLease(stages) {
		if err := r.holdUpdateLease(ctx, r.lc); err != nil {
			return nil, err
		}
	}
	prev := r.inStages
	r.inStages = true
	defer func() { r.inStages = prev }()
	return initflow.Run(ctx, stages, o)
}

// initRun is one run of the converge, whichever front door it is (task
// W2.1: the verb it used to name was `init`, which is a tombstone now).
type initRun struct {
	// verifierDerived is set where this run wrote verifier_accounts into the
	// config itself (#5928).
	verifierDerived bool
	// layerUnrecorded is set where this run published the repo settings and
	// failed to record that on this machine.
	layerUnrecorded bool
	// projects is this run's one Bitbucket project lookup (bbProjects).
	projects *bbProjects

	cmd *cobra.Command
	o   *initOptions
	w   io.Writer // the human-readable account: stdout, or stderr with --json
	// qs is the colour the run's own lines are drawn with before there is a
	// reporter to draw them: the wizard's questions are asked before the
	// converge builds one (gatherInputs runs before the run has a config to
	// redact a log with), and the two hands have to draw one screen
	// (report.NewStyle).
	qs report.Style
	// headed says the run's own `==> Setting up …` line is out. It is printed
	// with the first thing the run says — the first question, or the converge's
	// first block on a run that asks nothing — and never twice.
	headed bool
	// currencies is each billing account's own currency, as this run read it.
	currencies map[string]string
	// warnRepeats counts each warning text the run has said, so warn prints a
	// text once and a step's end can show how often it came.
	warnRepeats map[string]int
	// repoNotes are the per-repository notes the update screen has yet to print,
	// grouped by their text with the name taken out (warnRepo).
	repoNotes []repoNote
	// outageSaid is whether warnOutage has said its line.
	outageSaid bool
	// warnMu guards the result's warnings, warnRepeats and outageSaid: the catalog rebuild
	// warns from one goroutine per entry.
	warnMu sync.Mutex
	// early holds what the run wrote before its reporter opened, for the log
	// the reporter opens (flushEarly): the log is the reporter's, and a line
	// has no sink to go to until it exists.
	early   []heldLine
	earlyMu sync.Mutex
	// holdEarly is set by the doors that open a reporter (runInit,
	// runInitRepo): only they will flush what is held. A run built any other
	// way has no log to come, so its lines print as they always did.
	holdEarly bool
	// diverted holds the update screen's log-only lines since the last stage
	// ended, so a prompt or a failed step can show what led to it (G1, G8).
	diverted  []string
	keptDepth int
	owed      []string
	divMu     sync.Mutex
	// policyLanded: a later step published the policy an earlier one left owed.
	policyLanded bool
	// in is the run's own input, which the value entry reads through
	// (valueentry.go's readValue, which asks the command for the same reader)
	// and which a value question left over from an earlier shape of this file
	// still holds. Nothing here reads a *confirmation* from it: the policy's
	// confirmations are gone (docs/no-prompt-policy, T7).
	in io.Reader
	// rep is the run's account when the converge is its shape (CL5b): one line
	// per stage, the closing line, and the log a failure sends the user to. It
	// is built for the converge and left nil for the runs that do not go
	// through the loop (--forget, --config-only, --print-vars), which print as
	// they always have. repLog is the log it keeps, closed when the run ends.
	rep    *report.Reporter
	repLog report.Sink
	// repoDoor is whether this run is the standalone `--repo` door rather than
	// the converge. The converge's loop prints one line per stage and its plan
	// view is tf.Brief; the standalone door has no loop, so it prints the
	// repository's own line itself (planBlock) and its refusal is the one a
	// person reads rather than an agent's (guard) — both are the owner's
	// feedback of 2026-11-24, whose `fugaro update` printed two init
	// banners, a line per refreshed resource, Terraform's whole plan and an
	// instruction addressed to a coding agent, at the owner's own terminal.
	repoDoor bool
	// detail is where a run driven by another keeps its own account of itself,
	// and it is set only there: the refresh the converge's checkout stage runs
	// (refreshOptions.detail) writes its lines where that converge keeps its
	// own, instead of onto a screen that run has already accounted for (§9.2).
	detail io.Writer
	// inStages is whether the stage loop is running: a stage reports its
	// per-repository lines while it does and a step after the loop reports
	// them outside it, and only a step's are the run's notices
	// (reportRepos, runStages). It is the run's and not the engine's because
	// the wizard's questions are a loop of their own, asked before there is an
	// engine to drive them (gatherInputs).
	inStages bool
	// cover is the run's own cover (initEngine.cover), set by the one door that
	// has no review screen: `fugaro apply` converges the installation as it is
	// and asks nothing, so its steps' plans are judged by the cover the review
	// would have printed (init_review.go's coverOf). It is nil everywhere else,
	// where the review's own cover is what the gate reads.
	cover func() tf.Cover
	// questions counts the questions in flight (initRun.asking): while one is
	// open the run's own writer does not put the step's line back between the
	// lines of the block it prints, so a CONFIRM block and a prompt are shown
	// as one block rather than one line at a time.
	questions int
	// lc is the project config this run selected at its door, kept for the
	// two readers after the door that need it: the lease the loop takes in a
	// coding agent's session, and the run's own name for its project.
	lc *localcfg.Config
	// lease is the project's update lease while this run holds it
	// (updatelease.go, UP1b): the one lock two MACHINES share, taken at the
	// door beside the workdir locks and given back when the run ends. Nil is
	// every run that takes none — a door that is not `update`, --print-vars,
	// and a coding agent's session whose managed gate is shut — and a nil
	// lease is what tells the guard (leaseHeld) that it has nothing to check.
	lease *infra.UpdateLease
	// leaseCommand names the lease's holder where the door's own name is not the
	// command (image refresh runs as no door of its own).
	leaseCommand string
	// gcpProject is the GCP project ID every Google call uses;
	// projectName is the project's name, shown and typed to confirm; region is
	// the region its Cloud Run jobs live in, which is what the in-flight read
	// asks about the job a plan removes (D3450).
	gcpProject, projectName, region string
	res                             initResult
	// deferShared holds every publish of the shared config for flushShared (an
	// update); sharedOwed is that one is due, sharedPath the config file to
	// publish when the run wrote none, sharedOutcome how it ended.
	deferShared, sharedOwed   bool
	sharedPath, sharedOutcome string
	// sharedAsked is that a step asked for that publish.
	sharedAsked bool

	// update --firebase-project: the Firebase root's outputs once known (the history
	// job's environment), a change to the local config the run makes, the
	// text appended to the installation apply's confirmation, whether the
	// history job's missing image has been said, and whether the
	// coordinator's missing App ID has.
	fb           *infra.FirebaseOutputs
	mutate       func(*localcfg.Config)
	installLabel string
	// applying is set while confirmPlanned confirms a plan (askBanner).
	applying bool
	// mobileStep is the mobile service's own apply under way, the only one that
	// plans that service whole; mobileDrops are the deletes every other apply of
	// the root may make of it (infra.SettleMobileService).
	mobileStep  bool
	mobileDrops []string
	// signerDrops are the deletes the Firebase root's apply may make of what an
	// earlier release let that service sign with.
	signerDrops []string
	// servicesRetry makes the apply under way start a new revision of each of these
	// services (releaseService.key) at the image its state already holds.
	servicesRetry []string
	// servicesMoved are those the last plan of the installation root moved to an
	// image its state did not hold.
	servicesMoved []string
	// credentialsStuck is a retry that did not bring the credentials service up, or
	// was of other services alone, so the stage does not say it was updated.
	credentialsStuck bool
	// mobileAccount is the apply that makes that service's account ahead of it, and
	// mobileReached the one that takes its database role away.
	mobileAccount    bool
	mobileReached    bool
	mobileChoice     mobileChoice
	historyNoted     bool
	coordinatorNoted bool
	// profileReads is what the converge read about the profile jobs' images.
	profileReads profileJobReads
	// leftoversDone is whether the failed-create leftovers were looked for.
	leftoversDone bool
	// declined is the Firebase stage's one line when its no-flag arm found that
	// this run may neither adopt nor create the installation's budget database
	// (R2): the stage changed nothing, says why in this line, and the rest of
	// the run carries on. It is "" on every other run, and the stage clears it
	// before it runs so that a plan pass and an apply pass of the same run do
	// not report two different things.
	declined string
	// carriedLiveBlock is set when a run that deploys nothing wrote a
	// credentials block at the live image: the installation plan must then
	// change neither service (carriedBlockPlanChange).
	carriedLiveBlock bool
	printed          bool // the --json result has been printed
	// events is the --events feed (setup_events.go), or nil for every run
	// that did not ask for one — which is what keeps a run without the flag
	// byte for byte the run it was: no line is written, and the loop's three
	// hooks (initEngine.options) stay nil.
	events   *setupEvents
	ideNoted bool // the IDE-terminal notice has been said, once per run
	// repoNotices is the lines the run's steps after the stage loop reported
	// (update_repos.go's reportRepos, read off the engine's memo), and nil on a
	// run that has no engine — a refusal, --check — which
	// reported none. collectNotices is what reads it.
	repoNotices func() []initflow.Notice
	// enrolmentNote is what the repo engine did for a repository a deployed
	// profile admits, in one line (M7): the engine prints it where there is no
	// stage of its own to carry it (the update door), and the converge's
	// repository stage reports it as what the run changed instead of an apply
	// (repositoryStage's did). "" on every other path, which is every path that
	// applied a root.
	enrolmentNote string
	// localWrites, rootsRetired and repoEdits are what the repository stage
	// reads to tell a change from a re-run: local config writes, repository
	// roots retired, and each repository entry "added", "removed" or "updated".
	localWrites  int
	rootsRetired int
	repoEdits    map[string]string
	// licence is the licence renewal job as the installation root's last
	// completion decided it (licenceJob): the block that root's plan is written
	// from, and nil where this installation deploys no coordinator job. It is
	// recorded on the run because the plan review reads it — the cover the
	// stages are judged by is built off the run's own facts (init_review.go's
	// cover) — and the completion happens on installRoot's COPY of the spec the
	// engine holds, so the engine's own spec is not where the answer is: that
	// one carries the block internal/infra's door filled in whether or not the
	// job is deployed, and the two differ on exactly the installations
	// licenceJob drops it for.
	licence *infra.LicenceSpec
	// budgetAccount is the billing account this run's budget block is on, once
	// the run's variables are written: --billing-account where it was given, and
	// the account the carry took out of the installation's own state where it was
	// not (carriedBudget, R7 of
	// docs/managed-flag-ergonomics/reconciliation.md). It is recorded on the run
	// for the reason licence is: the review screen shows this account and the
	// cover admits the plan's budget resource on it (init_review.go), and the
	// account a carried block names comes from no flag — a cover reading only
	// --billing-account would refuse, as a plan the run never announced, the
	// create or update of the alert this run carried the account for.
	budgetAccount string
	// routingMig and routingAsked are the once-per-run guard on the routing
	// migration (update_routing_migrate.go): its answer is asked for twice — by
	// the policy stage, which publishes the table, and by the converge's tail,
	// which writes it into this machine's config — and the report, the warning
	// and MG1's own computation belong to the run and not to the write.
	routingMig   *routingMigrationDone
	routingAsked bool
	// gradeMig is the policy stage's grade migration, which the converge's
	// tail reads to drop the blocks it came from (update_grades_migrate.go).
	gradeMig *gradeMigration
	// notedCatalogSecrets is the once-per-run guard on the warning about a
	// published catalog entry that asks for a secret of its own (D2311): the
	// fact is the entry's and not a repository's, and a converge that reaches
	// several repositories that run one entry says it once
	// (doctor_catalog.go's warnCatalogSecrets).
	notedCatalogSecrets map[string]bool

	// appKeyMem is the GitHub App's key the user typed at this run's secrets
	// stage, held in memory for the pre-check and cleared when the run ends.
	appKeyMem []byte

	// resumedCreation is the origin label (infra.CreatedLabelKey's value) of
	// the project the project stage resumed: infra.CreatedLabelValue for a
	// creation an earlier run of fugaro setup made, infra.AdoptedLabelValue
	// for a project an earlier run adopted. Both are labels only a run of
	// fugaro setup writes (projectStage.read), and markCreated marks the
	// project as it marks a creation. "" is every other run: one that made the
	// project Fugaro's itself (Created, Adopted) and one that made nothing.
	resumedCreation string
	// resumesOwnSetup is whether the project stage read this machine's config
	// recording an unfinished setup over that project (setup_pending).
	resumesOwnSetup bool

	// pending is the paused config a resumed first run selected, where the
	// answers the pause carried are read from (askRigor, askBudget).
	pending *localcfg.Config

	// projectFromCheckout is whether this run's project came from the
	// checkout's fugaro.yaml or a join alone (takeCheckoutInstallation): no local config
	// and no flag named it, so nothing confirmed it. The installation stage
	// refuses such a run where the installation does not exist — a file in a
	// checkout must not steer a whole first installation into the project it
	// names (#6929).
	projectFromCheckout bool

	// resumeConfirmed is whether the person typed the resumed project's ID to
	// have it marked managed (confirmResumedMark).
	resumeConfirmed bool

	// billingUnlisted is whether the wizard's billing question found no
	// account to offer: the list could not be read (the API off on the quota
	// project, a missing permission) or it was empty. The project stage says
	// so before the creation's confirmation (billingHeadsUp) and goes on.
	billingUnlisted bool

	// projectExisted is whether the project this run installs into was
	// already there when the project stage read it (projectStage.read). It
	// is what the created account's Existed needs and r.res.Created cannot
	// give: an empty Created says this run created no project, which
	// is what resuming an earlier run's creation leaves behind — and also what --plan-only, a declined
	// or unaskable typed confirmation, an environment refusal and a failure
	// before the project stage leave behind.
	projectExisted bool

	// review is the run's one confirmation, set only by the converge
	// (init_review.go).
	review *runReview

	// gate is this run's read of the managed project's marks, made only in a
	// coding agent's session and only by the door that has a gate
	// (update_managed.go). A nil one is every run whose steps keep the
	// confirmations they always had.
	gate *initGate

	// gateRead is that same read where the run made one, whatever the door
	// (update_managed.go's readUpdateGate memoizes it here): the head of every
	// run that converges an installation reads the marks for its own stop
	// (requireManagedInstallation, update_selfflag.go), and the run's gate and
	// every reader of it — the marker step's factVersion — are that read rather
	// than a second one (D1015). It is kept apart from gate on purpose: a run
	// whose own arguments shape the installation reads the marks and still has
	// no gate, so nothing a gate stands in for moves on it.
	gateRead *initGate

	// accessDerive is the roles step's derive, taken again by the installation
	// root for itself just before its own tfvars are written (F29a): the step
	// that runs before the loop reconciles the node and hands the run its two
	// lists, and this is the same derive read as late as the run can read one —
	// immediately before the terraform whose plan takes the state lock — so a
	// grant or a revoke that landed in between is applied rather than
	// overwritten from the list the earlier read held. The engine sets it
	// (update_access.go, deriveAccessAgain); this struct cannot read the node
	// itself, the database client being the engine's, and it is nil in every run
	// whose roles step found no node.
	accessDerive func(ctx context.Context) (operators, admins, viewers []string, ok bool, err error)

	// accessHeld are the IAM members the installation's own outputs held AT THE
	// ROLE THIS RUN'S OWN LISTS PLACE THEM AT, plus the ones this run named on
	// its own flags: the people this terminal was told about, and the only ones
	// the review screen announces and its one confirmation may cover. A member
	// of the grants node that is not among them is a grant nobody here made
	// (update_access.go's heldAccess) — either a member the outputs held at no
	// role, or one they held at the other role, which the node raised. The cover
	// the screen builds is members and cannot see a role, so a raised member
	// announced under the role the outputs hold them at would carry the admin's
	// roles inside one --yes. accessHeldRead says whether the outputs could be
	// read at all — a run that could not read them filters nothing, says so, and
	// covers the node's whole roster as it did before this read existed.
	accessHeld     []string
	accessHeldRead bool
	// accessHeldUnreadable is a run that tried to read them and could not
	// (confirmPlanned).
	accessHeldUnreadable bool

	// accessHeldOperators and accessHeldAdmins are what accessHeld is made of:
	// the members the installation's own outputs hold at each of the two roles,
	// this run's own flags included (update_access.go's heldAccess). They are
	// kept because the announcement is taken twice — the installation root takes
	// it again off the node its own apply carries, whose read is later than the
	// roles step's (announceHeld, deriveAccessAgain) — and the second take is the
	// same question asked of lists that have changed, not a second read of the
	// outputs, which do not change while a run is in flight. A revoked member
	// stays in them: their absence from the run's lists is what says the run
	// applies a revocation, and nothing announces or admits a removal by it.
	accessHeldOperators []string
	accessHeldAdmins    []string
	accessHeldViewers   []string

	// landFlags writes the roles step's two nodes into the cloud — the
	// migration's, and this run's own --operator/--admin folded into it — and it
	// is what the installation root calls once the run is past its confirmation
	// and about to apply (update_access.go, landFlagLists). The roles step does
	// not write either: the write is worth nothing before the confirmation the
	// user may still decline, and its own comment says why the node is written
	// before the apply rather than after. It is nil in every run whose roles step
	// found no node; it writes nothing in a run that named no list and migrated
	// nothing.
	landFlags func(ctx context.Context) error

	// refresh is `fugaro image refresh`'s own read of the same marks
	// (openRefreshManaged), set by runImageRefresh and nil in every other run.
	// It is what the refresh's steps that are not builds — the base pin, the
	// daily image check job's config and the clone workflow's job move — ask
	// whether the gate has taken their confirmation
	// (refreshManaged.asksNothing): they judge no document of the gate's, and
	// their confirmation is the ruling of 2026-11-01 rather than a verdict.
	refresh *refreshManaged

	// credsRead, credsNames and credsRecord are the credentials service's
	// bundle as this run read it (readCredentialsBundle, init_credentials.go):
	// the model credentials it holds, by the name each is served under, read
	// once and judged for the repository entry the run writes. Names rather
	// than one yes/no answer because the question is per repository — the
	// provider entries and the git credential its runs need
	// (credentialsBundleServes) — while the
	// READING is one, and the run's two doors (the installation's backfill
	// and the repository stage) must answer from it rather than read it twice.
	// A read that FAILED answers nothing at all — the entry keeps the record
	// the last reading left on it, and credsRecord is what carries that answer
	// to this run's second door — and the warning it prints is why.
	// credsBitbucket is the same reading's other answer, whether the bundle
	// holds the upstream Bitbucket token. credsBitbucketTyped is the
	// same question about the named token family (D2350), which the proxy
	// serves as readily (T15): S6's flip asks the two together
	// (bundleHoldsBitbucketToken).
	//
	// credsRepoCredentials is the reading's last answer, the members of C1's
	// named-provider family the document holds, by their own document keys
	// (withoutRepoCredentials): R12's first fact asks whether the entry this
	// repository's own slug and a provider it names is among them, and it is a
	// question about the document just read rather than a second read of the
	// secret. It is nil wherever the family is absent and wherever no document
	// was read at all, which are two states the fact's reader asks no
	// difference of (neither holds an entry).
	credsRead            bool
	credsNames           map[string]bool
	credsAppKey          bool
	credsRecord          bool
	credsBitbucket       bool
	credsBitbucketTyped  bool
	credsRepoCredentials map[string]bool
	// credsProviderKey is the same reading's answer for the project's provider
	// key (config.ProviderKeySecret), which is the one model credential that is
	// not an account: credsNames cannot carry it, because a caller reaches it
	// under the account name config.ProviderKeyAccount rather than under the
	// credential's own name. The credential-route stage reads it, since a
	// project whose model calls ride the provider key serves its own model kind
	// (update_route.go's modelServes).
	credsProviderKey bool
	// credsReviewSigning is the same reading's review-signing entry names
	// (config.ReviewSigningKeySecret), which credsNames does not carry: they
	// are no model credential. reviewSigningOrphans reads them.
	credsReviewSigning []string

	// managed is true once this run read that the project it installs into
	// is managed (managedProject): a guard refusal's text is then the managed
	// one. Only true is remembered; false and an error are read again.
	managed bool

	// policy is the project's published policy, read at most once per run
	// through the operator's own credentials (policyReadOnce.read). Readiness's
	// D11 gate turns on whether one exists.
	policy policyReadOnce
	// pin is what an update read at its plan (pinConfig). The agent* fields are
	// an agent session's view of the project document (pullAgentView): the
	// parsed document with its generation and bytes, this machine's file as it
	// was before the overlay, a failed read the door refuses, and whether the
	// bucket holds no document yet.
	pin *configPin
	// pubBatch is the published project config's word on Batch, as an update
	// pinned it or setup and apply read it; nil is a run that read none or a
	// project with none published.
	pubBatch     *publishedBatch
	agentPub     *localcfg.Config
	agentFile    *localcfg.Config
	agentData    []byte
	agentGen     int64
	agentViewErr error
	// publishedNamesRead: refuseOldPublishedNames read both published documents
	// in this run and neither has an old name.
	publishedNamesRead bool
	agentNoDoc         bool

	// policyStage is the converge's policy stage, set when this run registered
	// one (initStages). It is held here as well as on the engine because the
	// other half of what that stage's plan is made of — this machine's local
	// config — is written by this struct (writeConfig), from stages that all run
	// before the policy stage applies.
	policyStage *policyMigrateStage
	// workspaceStage is the converge's workspace stage, held for the same reason
	// and by the same write: the record it publishes names the database this
	// struct writes into the local config, so a run that first names a backend
	// gives the stage its database after the stage's read-only pass is over.
	workspaceStage *workspaceStage
	// rootPlanEmpty and rootApplied are the LAST install-root call's own
	// outcome: whether the plan it made changed nothing, and whether it reached
	// an apply at all. installRoot's cycle sets them, and the one stage that
	// asks — the credentials-service stage, around the call that carries the
	// resident orchestrator's block — resets them first, because every earlier
	// stage plans that same root and a plan of theirs says nothing about the
	// orchestrator. The pair is what decides whether the block that stage's
	// writer has already put in the workdir has become a fact about the
	// installation or has to be taken back out (update_orchestrator.go's
	// unsetOrchestratorBlock).
	rootPlanEmpty bool
	rootApplied   bool
	// reachedApply is whether any root of this run reached an apply, one that
	// failed too: what nothingApplied may still say.
	reachedApply bool
	// servicesApplied is whether a call of this run left the installation
	// matching the service images its tfvars name. The stage that moves an image
	// clears it, and a later call that applies nothing does not.
	servicesApplied bool
	// beforeFirstApply runs once, after the confirmation and before the
	// installation root's first apply: a creating first run records its
	// members there, so a failed apply resumes (writeFirstApplyPending).
	beforeFirstApply func() error
	// rootSkipped is whether the last install-root call found its inputs equal
	// to a stored fingerprint and planned nothing at all (D3464). It is that
	// call's own outcome beside the pair above, and what the stage says
	// "unchanged" for.
	rootSkipped bool
	// extraCounts is what a stage's applies changed outside res.Changes, which
	// is --json's and stays the installation root's: the summary adds the two.
	extraCounts infra.PlanCounts
	// appliedRoster is the two lists as a root last derived them, which is what
	// the config records (rosterOfNow). nil is a run with no roster.
	appliedRoster *infra.InstallationSpec

	// listsWritten and listsReached are whether the config was given this run's
	// --operator/--admin, and whether a root got as far as applying them
	// (warnListsUnapplied).
	listsWritten, listsReached bool
	// rosterUnread is whether the budget database could not be asked whether it is
	// this installation's, so the grants node was left out of the run.
	rosterUnread bool

	// rootDeferred is whether this root's call left a change for a later
	// update: a retired project job or a retired project copy that could not be
	// taken down (D3450, D3456), or a plan the guard left because a run is
	// executing on a job it removes (D3450). Nothing may be recorded as settled
	// then — a fingerprint written here would make the next run skip past the
	// step that finishes the removal — so this call writes none
	// (settleRootFingerprint).
	rootDeferred bool
	// rootDeferredLine is the one line that call reports as the reason it
	// changed nothing, "" when nothing was deferred: the job a run is executing
	// on, which is what its reader has to wait for (initRun.guard).
	rootDeferredLine string
	// fenceHeld is whether an accounts command left a plan of the installation
	// root to `fugaro update` because it removes something (fenced). Unlike the
	// pair above it outlives the stage: the command's last line reads it.
	fenceHeld bool
	// rootTFVars is, per root, the digest of the tfvars this run last computed a
	// fingerprint from. A stage that plans the same root again inside one run
	// reads it to say WHICH input moved rather than planning it blind (D3477):
	// a different digest is the tfvars a step between wrote, an equal one means
	// no input moved at all — within one run the embedded tree, the release and
	// the terraform binary are the same bytes.
	rootTFVars map[string]string
	// rootConverged is, per root, what this run's own plan of it left when that
	// plan had nothing to apply: the outputs it read, and the digest of the
	// tfvars it was made from. A stage between two entries of the same root can
	// write the tfvars back with the bytes the entry before already planned — a
	// writer whose change is nothing — and then that entry has nothing of its
	// own to plan: it serves this pair instead, with no init, no plan and no
	// "moved" line (D3477). Bytes that moved are the other case: the root is
	// planned once more and the log names the input. The pair is dropped the
	// moment the root is planned again, because the outputs of a plan that had
	// changes to apply are the state before that apply.
	rootConverged map[string]convergedRoot
	// tfBin and tfVersion are the terraform on PATH and its own version, read
	// once per run: the version is one of a fingerprint's inputs (NU1), and a
	// plan made by another one is not the plan a fingerprint stands for.
	tfBin     string
	tfVersion string
	// The retirement (init_retire.go): what the run read before its first
	// plan -- the state's addresses, the retirement set of design §3.1a and
	// the notes Orphans returned -- and whether its flow ran and applied, so
	// the API delete is attempted once, after the last apply.
	retireState   []string
	retireSet     []infra.Retirement
	retireNotes   []infra.Retirement
	retired       bool     // the flow was entered (a later plan must not re-enter it)
	retireLooked  bool     // the read saw the state and the labels: an empty set is "nothing to retire" (see readRetirements)
	retireSkipped bool     // the read could not see the labels, so this run retires nothing (readRetirements)
	retireNone    bool     // the read found nothing to retire: recorded when this run's own plan is through (recordRetiredNothing)
	retireApplied bool     // it applied: the jobs it removed from state still need deleting
	retireRemoved []string // what the state removal took out: what a stop before the API delete owes (M-B)
	retireClean   bool     // the resume's plan changed nothing: no apply is left, only the API delete
	// retireAuto is the managed project's own retirement (init_retire.go,
	// issue #1794): plain `fugaro update` retires the derived addresses the
	// configuration stopped producing with no confirmation asked at all, and
	// the flow's two typed confirmations are the gate's admission in their
	// place. False -- every other case, including every unmanaged project and
	// every coding agent's session -- is the flow as it has always run.
	retireAuto bool
	// retireWholeRoot makes retirePlan's plan the destruction of the ROOT
	// itself rather than the set difference of one configuration change (M2,
	// D2303): every address the state holds goes, so the plan is a destroy
	// plan (tf.PlanDestroy), and a workdir copy of the module that still
	// carries the registry's lifecycle.prevent_destroy has it lifted for that
	// one plan and apply (infra.LiftRegistryPreventDestroy; the tree itself
	// ships none since DG3, D3430). It is set only by
	// retireSharedRoot, which is the one caller that retires a root whole.
	retireWholeRoot bool
	// retireFromStateOnly is true when this run's whole-root retirement has no
	// copy of the release behind's tree and plans the destroy from a root of
	// its own (infra.PrepareRepoDestroyWorkdir, #5124). That root carries no
	// module and so no lifecycle block to lift, which is the one thing the
	// plan's own configuration does for the copy (retirePlan).
	retireFromStateOnly bool
	// convergeRead names the project keys this run set from what it read from
	// the cloud: the publish resolves a conflict under one to ours (R5).
	convergeRead map[string]bool
}

// initResult is what --json prints.
type initResult struct {
	Project    string            `json:"project"`
	GCPProject string            `json:"gcp_project"`
	Repo       string            `json:"repo,omitempty"`
	Workdir    string            `json:"workdir,omitempty"`
	Changes    *infra.PlanCounts `json:"changes,omitempty"`
	// ConfigGenerations is the generation of each published config document
	// the update pinned at its plan, by document name.
	ConfigGenerations map[string]int64           `json:"config_generations,omitempty"`
	Applied           bool                       `json:"applied"`
	Outputs           *infra.InstallationOutputs `json:"outputs,omitempty"`
	Config            string                     `json:"config,omitempty"`
	Backup            string                     `json:"backup,omitempty"`
	Forgotten         bool                       `json:"forgotten,omitempty"`
	Deleted           []string                   `json:"deleted,omitempty"`
	Enabled           []string                   `json:"enabled,omitempty"`
	Created           string                     `json:"created_project,omitempty"`
	Undelete          string                     `json:"undelete,omitempty"`
	Builds            []string                   `json:"builds,omitempty"`
	Missing           []string                   `json:"missing,omitempty"`
	Warnings          []string                   `json:"warnings,omitempty"`
	// Retire is the retirement set the run predicted -- the summary's own
	// rows, with the state's and the labels' fields filled in -- so --json
	// carries the same thing the run printed (design §3.2). It is set by
	// every run that reads the state, --plan-only and --retire alike.
	Retire []infra.Retirement `json:"retire,omitempty"`
	// Stages and LeftForYou are the converge's account (initflow): each
	// stage's state, and what only the user can do.
	Stages     []initflow.StageResult `json:"stages,omitempty"`
	LeftForYou []initflow.Left        `json:"left_for_you"`
	// Notices are the lines the run reported outside its stages: the steps
	// after the stage loop, and the admit patterns the reader could not expand
	// into names (R12, R19). It is the additive member U13 adds, and the event
	// feed carries the same lines as `notice` events.
	Notices []initflow.Notice `json:"notices,omitempty"`
	// Failed is the stage the converge stopped at, with the one-line fix;
	// Note says why a run only planned.
	Failed *initflow.Failure `json:"failed,omitempty"`
	Note   string            `json:"note,omitempty"`
	// Error is why a run refused before any stage ran (missing inputs, bad
	// flags), so --json prints an object on every outcome.
	Error string `json:"error,omitempty"`
	// Firebase and RTDBURL are set by update --firebase-project.
	Firebase string `json:"firebase_project,omitempty"`
	RTDBURL  string `json:"rtdb_url,omitempty"`
	// Adopted is the existing project this run adopted (the owner's ruling of
	// 2026-11-22): it was there, held nothing of Fugaro's, and the run used it
	// as if it had created it. Created and Adopted are never both set — a run
	// makes at most one project Fugaro's, and it either made it or found it.
	Adopted string `json:"adopted_project,omitempty"`
	// ResolvedIssues is what `fugaro update` found this release fixes about
	// the project's filed issues (update_resolved.go, T-RU5): the additive
	// field the console, the mobile app and the history read, so its entries
	// carry new names and no field here changes meaning (U4). It is absent
	// when the update fixes none of them.
	ResolvedIssues []resolvedIssueJSON `json:"resolved_issues,omitempty"`
}

func newInitRun(cmd *cobra.Command, o *initOptions) *initRun {
	r := &initRun{cmd: cmd, o: o}
	r.w = runWriter{r: r, out: cmd.OutOrStdout()}
	if o.asJSON {
		r.w = runWriter{r: r, out: cmd.ErrOrStderr()}
	}
	if o.events && o.asJSON {
		// The event feed takes the one --json document's place on stdout
		// (setup_events.go): a run that asked for lines gets lines and not a
		// document, and its own progress is where --json already puts it,
		// which is stderr. Both flags are needed, and a run with only --events
		// is refused before this run exists: without --json stdout is where
		// the run's own account goes, so there is no place a line of a feed
		// could be written — which is why the refusal is the whole of what
		// --events alone does, and it leaves the run byte for byte what it was.
		r.events = newSetupEvents(cmd.OutOrStdout())
	}
	r.in = cmd.InOrStdin()
	r.qs = questionStyle(cmd, cmd.OutOrStdout())
	return r
}

// runWriter is the run's own writer (initRun.w): every line a person has
// to read goes through it. The reporter's line in flight is taken down before
// its first byte, because a frame drawn on the line a prompt is written on
// swallows the prompt and the answer typed under it (G1) — and the rule is
// the same one for every other line the run prints: nothing is drawn over
// something the person is meant to read.
type runWriter struct {
	r   *initRun
	out io.Writer
	// keep puts every line on the screen: a warning, an in-flight line, a note
	// the run's own header is (see logOnly for the lines that are not).
	keep bool
}

// heldLine is a line written before the reporter opened: out is where it goes
// if there turns out to be no log, and nil for a line already printed or one
// that was only ever the log's, so it is never printed twice.
type heldLine struct {
	out io.Writer
	p   []byte
}

func (w runWriter) Write(p []byte) (int, error) {
	r := w.r
	divert := !w.keep && r.logOnly(p)
	if r.teeLog(p, w.out, divert) && divert {
		r.divert(p)
		return len(p), nil
	}
	if !w.keep && r.quietScreen() && (!endsLine(p) || strings.HasPrefix(string(p), applyingLine) || strings.Contains(strings.ToUpper(string(p)), "CONFIRM")) {
		r.replayDiverted(w.out)
	}
	if r.rep != nil {
		r.rep.Pause()
	}
	n, err := w.out.Write(p)
	if r.rep != nil && r.questions == 0 && endsLine(p) {
		// A complete line leaves the cursor at the start of the next one, so
		// the step in flight is put back as soon as the line is out: a stage
		// that prints its own result lines mid-apply is still one somebody
		// watches. A write that leaves the cursor mid-line is a prompt, and
		// the line stays down until the answer is in.
		r.rep.Resume()
	}
	return n, err
}

// teeLog writes p to the run's log, or holds it until the reporter opens one.
// It answers whether the line has a log to be read in: a run whose log could
// not be opened keeps every line on the screen (G5, G8), since nothing else
// holds it, and a held line is the log's only until flushEarly finds none.
func (r *initRun) teeLog(p []byte, out io.Writer, divert bool) bool {
	if r.rep == nil {
		r.earlyMu.Lock()
		defer r.earlyMu.Unlock()
		if !r.holdEarly {
			return false
		}
		if !divert {
			out = nil
		}
		r.early = append(r.early, heldLine{out, bytes.Clone(p)})
		return true
	}
	if r.repLog == nil {
		return false
	}
	_, _ = r.rep.Log().Write(p)
	return true
}

// quietScreen is whether this run keeps its plain lines off the screen:
// `fugaro update` always, and `fugaro setup` once its questions are over (the
// reporter is open), whose tables a person answers from.
func (r *initRun) quietScreen() bool {
	return r.o.doorName() == updateDoor.name || (r.o.door == setupDoor.name && r.rep != nil && !r.repoDoor)
}

// logOnly reports whether the update screen leaves p to the log (D4448): a
// plain line of the run, which no step surrounds or whose step summary says it.
// What a person must read stays: screenLine names it (warnings, left-for-you,
// stops, in-flight notes), and a prompt (a write that leaves the cursor
// mid-line) never matches.
func (r *initRun) logOnly(p []byte) bool {
	if !r.quietScreen() || r.o.planOnly || !endsLine(p) {
		return false
	}
	s := string(p)
	depth := len(s) - len(strings.TrimLeft(s, " ")) + 1
	r.divMu.Lock()
	defer r.divMu.Unlock()
	// A kept line keeps the lines indented deeper under it: its block.
	if screenLine(s) {
		if r.keptDepth == 0 || depth <= r.keptDepth {
			r.keptDepth = depth
		}
		return false
	}
	if r.keptDepth > 0 && depth > r.keptDepth {
		return false
	}
	r.keptDepth = 0
	return true
}

// divertedMax bounds what a long step can hold for a replay.
const divertedMax = 200

func (r *initRun) divert(p []byte) {
	r.divMu.Lock()
	defer r.divMu.Unlock()
	if len(r.diverted) < divertedMax {
		r.diverted = append(r.diverted, string(p))
	}
}

// replayDiverted writes the lines held since the last stage ended to out, for
// the prompt or the failed step they explain; they reach the log already.
func (r *initRun) replayDiverted(out io.Writer) {
	r.divMu.Lock()
	lines := r.diverted
	r.diverted = nil
	r.divMu.Unlock()
	for _, l := range lines {
		_, _ = io.WriteString(out, l)
	}
}

// stageEnded clears what the stage diverted, and for a failed stage shows it
// first: an agent with a read-only home cannot read the log (G8).
func (r *initRun) stageEnded(s initflow.StageResult) {
	switch s.State {
	case initflow.Failed, initflow.NeedsYou, initflow.Blocked, initflow.BillingPending, initflow.WaitingForBilling:
		if w, ok := r.w.(runWriter); ok {
			r.replayDiverted(w.out)
		}
	}
	r.divMu.Lock()
	r.diverted = nil
	r.divMu.Unlock()
}

// screen is r.w with its lines kept on the screen, for the lines a person must
// read whatever the door (warnings, the runs in flight). A run whose r.w is
// not the run's own writer (a tail step captures it) writes where it is told.
func (r *initRun) screen() io.Writer {
	if w, ok := r.w.(runWriter); ok {
		w.keep = true
		return w
	}
	return r.w
}

// flushEarly hands the lines held before the reporter opened to its log, which
// redacts them as it does every line. A run with no log prints them instead,
// the ones that were meant for the screen.
func (r *initRun) flushEarly() {
	r.earlyMu.Lock()
	held := r.early
	r.early, r.holdEarly = nil, false
	r.earlyMu.Unlock()
	for _, h := range held {
		if r.repLog != nil {
			_, _ = r.rep.Log().Write(h.p)
		} else if h.out != nil {
			_, _ = h.out.Write(h.p)
		}
	}
}

// earlyLog is where progress writes before the reporter opens: the log's, held.
type earlyLog struct{ r *initRun }

func (w earlyLog) Write(p []byte) (int, error) {
	w.r.earlyMu.Lock()
	if w.r.holdEarly {
		w.r.early = append(w.r.early, heldLine{nil, bytes.Clone(p)})
	}
	w.r.earlyMu.Unlock()
	return len(p), nil
}

// notes is the run's stderr for the lines a stage prints itself rather than
// through its own writer: the project header every cloud command starts with
// and the notes a selection carries. They are the same rule as the run's own
// lines (runWriter) because they land on the same terminal: a stage of a
// converge selects the config for its own checkout while a step is in flight,
// and on stdout the frame is drawn at the start of a line it never ends, so a
// header written between two frames reads as the stage's name run into it.
// They stay on the screen and reach the log too.
func (r *initRun) notes() io.Writer {
	return runWriter{r: r, out: r.cmd.ErrOrStderr(), keep: true}
}

// endsLine reports whether a write left the cursor at the start of a line.
func endsLine(p []byte) bool { return len(p) > 0 && p[len(p)-1] == '\n' }

// asking runs a question the run puts through the command rather than through
// its own writer: a stage's own confirmation, and the hidden prompt a secret's
// value is typed at. The helpers that ask those hold the command and not the
// run — they are the same ones the budget and project doors ask with — so the
// line in flight is taken down around the whole question and drawn again once
// the answer is in: neither the CONFIRM block, nor the prompt under it, nor
// the answer typed under that is drawn over (G1), where a stage opened its own
// step and asks in the middle of its minutes.
func (r *initRun) asking(f func() error) error {
	if r.rep == nil || r.cmd == nil {
		return f()
	}
	r.rep.Pause()
	r.questions++
	// The helpers write to the command, not to r.w, so the lines a stage kept
	// off the screen (its diff) are shown by this writer before the question.
	cmd, held := r.cmd, r.cmd.OutOrStdout()
	cmd.SetOut(questionWriter{r: r, out: held})
	defer func() {
		cmd.SetOut(held)
		r.questions--
		// Only the last question puts the line back: a question asked inside
		// another one (a stage that confirms by name and then asks something
		// else) keeps the screen down to the end of the outer one.
		if r.questions == 0 {
			r.rep.Resume()
		}
	}()
	return f()
}

// questionWriter replays what the run diverted to the log when a CONFIRM line
// or a prompt is written, as runWriter does for the run's own writer.
type questionWriter struct {
	r   *initRun
	out io.Writer
}

// settingRemoved is a diff line that takes a value away.
var settingRemoved = regexp.MustCompile(`(?m)^\s*- `)

func (w questionWriter) Write(p []byte) (int, error) {
	// setup shares its helpers with doors that print to stdout: its notes and
	// additions are the log's, a warning, a question or a removed value stays.
	if s := string(p); w.r.o.door == setupDoor.name && !strings.HasPrefix(s, "⚠") && !settingRemoved.MatchString(s) &&
		(strings.HasPrefix(s, "note: ") && !strings.Contains(s, "loosens") || w.r.logOnly(p)) && w.r.quietScreen() && w.r.teeLog(p, w.out, true) {
		w.r.divert(p)
		return len(p), nil
	}
	// Setup's first policy replaces nothing, so its warning needs no diff.
	warns := strings.HasPrefix(string(p), "⚠") && w.r.o.door != setupDoor.name
	if !endsLine(p) || warns || strings.Contains(strings.ToUpper(string(p)), "CONFIRM") {
		w.r.replayDiverted(w.out)
	}
	return w.out.Write(p)
}

// lockTheDoor takes this run's locks and returns the function that gives them
// back: the project's update lease (D3465) first, then the workdir locks of
// the Terraform roots this run will enter.
//
// The order is the lease first because it is the one lock another MACHINE
// holds, so a second update that would wait either way waits on the thing it
// can see across the network and before it has touched anything local. The
// lease is taken under the door's own gate (holdUpdateLease).
//
// Every lock is taken here, at the door and nowhere else: a refusal raised
// where a workdir is prepared — or by cancelling the context so the run stops
// at once — is recorded as the failure of whatever stage the loop had reached,
// preflight first, and the cause (a second converge) is then reported as that
// stage's problem. Here it is one line and one exit code.
func (r *initRun) lockTheDoor(ctx context.Context, lc *localcfg.Config) (func(), error) {
	if !r.o.printVars {
		if err := refuseHostileEnv(lc); err != nil {
			return nil, err
		}
		if err := r.gateTerraform(); err != nil {
			return nil, err
		}
		if err := r.gateCosign(lc); err != nil {
			return nil, err
		}
	}
	return r.lockDoor(ctx, lc, true)
}

// leaseFreeSteps are the steps that take no lease (R14): they write the layer
// or the project's published documents and change no infrastructure, so they
// may run beside an update, which pinned the generations it applies. A step
// this table does not name takes the lease.
var leaseFreeSteps = map[string]bool{initflow.Layer: true, initflow.ReposMove: true, initflow.Policy: true, apply.ConfigMirror: true}

// stepsNeedLease reports whether any of names is off the lease-free list.
func stepsNeedLease(names []string) bool {
	for _, n := range names {
		if !leaseFreeSteps[n] {
			return true
		}
	}
	return false
}

func stagesNeedLease(stages []initflow.Stage) bool {
	names := make([]string, len(stages))
	for i, st := range stages {
		names[i] = st.Name()
	}
	return stepsNeedLease(names)
}

// lockDoor is lockTheDoor for a door that may owe only lease-free steps: with
// lease false it takes the workdir locks alone and, when an update is running,
// says once that the change needs an update after it (R18).
func (r *initRun) lockDoor(ctx context.Context, lc *localcfg.Config, lease bool) (func(), error) {
	if r.agentViewErr != nil {
		return nil, r.agentViewErr
	}
	if r.agentNoDoc {
		r.agentNoDoc = false
		fmt.Fprintln(r.w, "no project config is published yet: the owner's own fugaro update creates it; this run reads your file")
	}
	if !lease {
		unlock, err := r.lockRoots(ctx, lc.GCPProject)
		if err == nil {
			r.noteHeldLease(ctx, lc)
		}
		return unlock, err
	}
	if err := r.holdUpdateLease(ctx, lc); err != nil {
		return nil, err
	}
	unlock, err := r.lockRoots(ctx, lc.GCPProject)
	if err != nil {
		r.releaseUpdateLease(ctx)
		return nil, err
	}
	return func() { unlock(); r.releaseUpdateLease(ctx) }, nil
}

// repoLock is the repository door's lock: a plan takes the workdirs only, a
// forget and a real run take the lease too.
func (r *initRun) repoLock() func(context.Context, *localcfg.Config) (func(), error) {
	if r.o.planOnly {
		return r.lockPlanOnly
	}
	return r.lockTheDoor
}

// lockPlanOnly is the door of a plan: the workdirs and no lease, but an agent
// whose published view could not be read is refused as at every other door,
// not planned from its own file.
func (r *initRun) lockPlanOnly(ctx context.Context, lc *localcfg.Config) (func(), error) {
	if r.agentViewErr != nil {
		return nil, r.agentViewErr
	}
	return r.lockRoots(ctx, lc.GCPProject)
}

// noteHeldLease says, when an update holds the project's lease, that a publish
// made now needs an update after it. It waits for nothing and any
// failure to look is silence: the line is a courtesy, not a gate.
func (r *initRun) noteHeldLease(ctx context.Context, lc *localcfg.Config) {
	if r.o.printVars || refuseHostileEnv(lc) != nil {
		return
	}
	c, err := newInitClients(ctx, lc)
	if err != nil {
		return
	}
	store := infra.NewUpdateLeaseStore(c.Storage, infra.StateBucketName(r.o.stateBucket, lc))
	if h, held, err := store.Live(ctx, updateLeaseWait.TTL); err == nil && held {
		fmt.Fprintf(r.notes(), "%s is updating project %s from earlier settings; run `fugaro update` after it ends to apply this change\n", h.Who(), lc.GCPProject)
	}
}

// lockRoots takes the workdir locks of the roots this run will enter.
//
// `fugaro update` waits for them (UP1b): two updates that hold different roots
// do not touch each other's trees, so a second one is a queue to join rather
// than a run to refuse, and it says so once a minute while it waits (D3436).
// Every other caller of LockWorkdirs keeps its refusal — `setup`, the accounts
// converges, the repository door, `apply` — because none of them is a second
// update of the same installation: what they are refused by is another run
// rebuilding a tree they are about to rebuild.
func (r *initRun) lockRoots(ctx context.Context, project string) (func(), error) {
	if r.o.doorName() != updateDoor.name {
		return r.lockWorkdirs(project)
	}
	locks, err := infra.LockRoots(ctx, os.Getenv, project, updateRoots(r.o), r.o.doorProgram(), r.updateWaitLine)
	if err != nil {
		return nil, userErr("%v", err)
	}
	return func() { _ = locks.Release() }, nil
}

// lockWorkdirs takes the whole project's workdir lock for a door that is not
// `update`, and returns the function that gives it back. A run that cannot
// have it is refused here, in the one line that says which command is running,
// in which project, and — when the holder's lock file named one — with which
// pid (UP1b keeps this refusal for every caller but the second update).
//
// Nothing waits: a converge on one installation is not a run to queue behind
// another, it is the run whose PrepareWorkdir rebuilds the tree the other
// one's terraform is planning in.
func (r *initRun) lockWorkdirs(project string) (func(), error) {
	lock, err := infra.LockWorkdirs(os.Getenv, project, r.o.doorProgram())
	if err != nil {
		return nil, userErr("%v", err)
	}
	// The run's own stages may have taken the lease at the head of the loop
	// (runStages), and a door that locks only here would strand it for five minutes.
	return func() { _ = lock.Release(); r.releaseUpdateLease(context.Background()) }, nil
}

// updateRoots is the Terraform root of every workdir an update may enter: the
// installation's, the Firebase root's, the compute root's, the workspace's and
// the repository workdirs the retirement reads (infra.RootLockPath names them).
// All of them, always: the stages this run applies are decided by what it FINDS
// — a project that declares no workspace has no workspace stage, and one whose
// Firebase is another project's skips the workspace root's own — so a door that
// guessed from the flags would leave a root it then enters unlocked. Taking a
// lock opens no workdir: the lock file is the root's, beside it, not inside it.
// Sorted order is LockRoots' own (F37).
//
// The repository root is still one of them after ground-rules UO6: no stage
// rebuilds a repository workdir any more, but the retirement runs terraform in
// the one a release behind left behind, so it keeps the lock it always had.
func updateRoots(*initOptions) []string {
	return []string{"compute", "firebase", "installation", "repo", "workspace"}
}

// updateWaitLine is what a waiting run says on its own stream while it waits
// for another update's lock: a line, not a warning, and never on stdout, which
// belongs to --json.
func (r *initRun) updateWaitLine(line string) {
	fmt.Fprintln(r.notes(), line)
}

// updateLeaseWait is what this door waits with while another update holds the
// project's lease (D3465). It is a variable for the same reason
// internal/report's spinInterval is one: a test can put the wait out of its
// own way.
var updateLeaseWait = infra.DefaultUpdateLeaseWait()

// updateLeaseStateLockTimeout is Terraform's -lock-timeout while this run
// holds the project's update lease: fifteen minutes rather than the sixty
// seconds every other command uses. The lease says no other update of this
// project is running anywhere, so a state lock still held is a run's own
// terraform or a machine that died holding one, and neither clears in a
// minute; the wait is not silent — tf.TF's lock-wait line says which state
// lock Terraform is waiting for, so a person sees a run that is waiting
// rather than a run that hung.
const updateLeaseStateLockTimeout = 15 * time.Minute

// holdUpdateLease takes the project's update lease for this run, waiting for
// whoever holds it, and keeps it until releaseUpdateLease. It is asked at the
// door (lockTheDoor) and again at the head of the stage loop, and it is a
// no-op the second time: the lease is taken once.
//
// Whether this run takes one at all is the door's and the session's:
//
//   - every converging door takes it, and only `update` waits (--wait): the
//     others are refused at once while another run holds it (R22);
//   - --print-vars touches no cloud and writes nothing, and a lease is a cloud
//     write;
//   - in a coding agent's session, only under the managed gate, like every
//     other cloud write of that session (D1016): the gate is read by the loop
//     (gateRun), so an agent's update takes its lease at the head of the loop
//     rather than at the door, and a session whose gate is shut takes none.
//
// A project with no state bucket at all has no installation: there is nothing
// to serialise, and infra.AcquireUpdateLease says so without writing. Every
// other failure to take one WARNS and carries on, because the alternative is
// an update that will not move a project because a lock could not be written:
// the workdir locks still hold on this machine, and the run's own steps report
// what is really wrong with the bucket.
func (r *initRun) holdUpdateLease(ctx context.Context, lc *localcfg.Config) error {
	if r.lease != nil || r.o.printVars {
		return nil
	}
	// An agent's refresh has no stage loop to ask again, and its gate is the
	// refresh's own (r.refresh), so it takes the lease at the door or never.
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway() && r.refresh == nil {
		return nil
	}
	if err := refuseHostileEnv(lc); err != nil {
		return err
	}
	c, err := newInitClients(ctx, lc)
	if err != nil {
		r.warn(fmt.Sprintf("no update lease (%v); a second update of this project would not wait", err))
		return nil
	}
	holder := infra.UpdateLeaseHolder{Host: hostName(), PID: os.Getpid(), Command: cmp.Or(r.leaseCommand, r.o.doorProgram())}
	wait := updateLeaseWait
	wait.Wait = r.o.wait
	lease, err := infra.AcquireUpdateLease(ctx, infra.NewUpdateLeaseStore(c.Storage, infra.StateBucketName(r.o.stateBucket, lc)), lc.GCPProject, holder, wait, r.updateWaitLine)
	switch {
	case errors.Is(err, infra.ErrNoUpdateLease), err == nil && lease == nil:
		return nil
	case err != nil:
		if busy, ok := err.(*infra.UpdateLeaseBusyError); ok {
			if r.o.doorName() != updateDoor.name {
				return userErr("%s holds the update lease of project %s; rerun when it finishes", busy.Holder.Who(), busy.Project)
			}
			return userErr("%v", err)
		}
		r.warn(fmt.Sprintf("no update lease (%v); a second update of this project would not wait", err))
		return nil
	}
	r.lease = lease
	return nil
}

// releaseUpdateLease gives the project's update lease back, and is safe on a
// run that never took one. A release that fails is not the run's failure: the
// lease expires five minutes after its last renewal, so the worst it costs is
// that wait, and a run that ended its work must not end in an error about a
// lock.
func (r *initRun) releaseUpdateLease(ctx context.Context) {
	if r.lease == nil {
		return
	}
	// The release outlives the run's own context: a run stopped by a timeout
	// or by Ctrl-C is exactly the run whose lease the next one would otherwise
	// wait five minutes for, and the delete carries the generation this run
	// holds, so it can only ever delete its own lease.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_ = r.lease.Release(rctx)
	r.lease = nil
}

// leaseHeld is the run's guard on the lease: nil while this run holds it and
// the lease is still its own, and the *infra.UpdateLeaseLostError naming the
// new holder once it is not. It is asked before every stage (the loop's
// StageGate), before every Terraform command (the guard tf.TF runs), before
// every fingerprint write (settleRootFingerprint) and before the writes that
// follow the loop (init_stages.go), which is what makes a run that lost the
// lease finish the command in hand and start nothing new (D3478). A run with
// no lease — every other door — has nothing to check and pays nothing.
func (r *initRun) leaseHeld(ctx context.Context) error {
	if r.lease == nil {
		return nil
	}
	return r.lease.Held(ctx)
}

// hostName is this machine, as the update lease names its holder: the name a
// person recognises the other update by when it is another machine. A machine
// that cannot say its name says "another machine", which is still the answer
// the reader needs — the pid beside it is this project's other update, not
// this machine's.
func hostName() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return ""
	}
	return host
}

// markTheUpdateReads makes this run's every read of a checkout's fugaro.yaml
// the read of the file with the dead word taken out: budget.mode: off is not a
// budget mode any more, and this run's answer to it is a notice naming the line
// to delete rather than a write (repo_notices.go, U6a, D3340), so the bytes are
// read through the word before anything judges them
// (fugaroYAMLWithoutRemovedMode, AB8b, F22). The published node's own read is
// the converge's, marked by policyMemo rather than here.
//
// It is marked once, at the door, and not at each read, because the readers of
// a checkout's file along an update's way are many — the repository and
// checkout stages, the image refresh, the image check, the image stage, the
// job resolution — and a flag each of them has to remember is a flag one of
// them is found without. Both entry points of the door mark it, because both
// converge a checkout: runInit and runInitRepo (--repo). `fugaro setup` is not
// marked, and neither is `fugaro update --check`: setting up creates an
// installation rather than moving one, and a check writes nothing, which is
// the difference rewriteLocalBudgetMode draws for the word's own door. Every
// other door reads the bytes as they are and refuses a file that still says
// the word (D3022).
func (r *initRun) markTheUpdateReads() {
	if r.o.doorName() != updateDoor.name {
		return
	}
	r.cmd.SetContext(theUpdateLeavesTheRemoval(r.cmd.Context()))
}

// policyMemo is the converge's read of the published policy node, and the one
// way a run that converges reaches the memo: the node is read as the policy
// stage of this same run is about to write it (policyReadOnce.carry), because
// that stage is what rewrites a node the release behind published — a
// predecessor's version, or the word the budget mode's vocabulary dropped
// (projectpolicy.Migrate, AB8a, D3025).
//
// Read strictly, a stage that asks the node a question — where a secret is
// stored for the repository, what the spec's bitbucket_proxied fact is, whether
// the project published at all (Readiness's D11 gate) — answers "no policy" over
// the node the operator does hold, and the run stops on it: the second command
// CLAUDE.md's HARD RULE forbids.
//
// Every reader of this memo inside the converge goes through here, so a launch's
// strict read (cloudEnv.policy, read directly) and this one are never confused:
// `git grep -n 'r\.policy\.\|&r\.policy\|&e\.r\.policy'` inside internal/cli
// finds the converge's reads, and each one names this function.
func (r *initRun) policyMemo() *policyReadOnce {
	r.policy.carry = true
	return &r.policy
}

func runInit(r *initRun) error {
	cmd, o := r.cmd, r.o
	r.holdEarly = true
	defer r.flushEarly()
	defer func() { clear(r.appKeyMem) }()
	r.markTheUpdateReads()

	// The answers file, before anything is checked or asked: it fills the
	// wizard's questions' flags, so a run that reads one is a run that was
	// passed them (setup_answers.go).
	if err := r.applySetupAnswers(); err != nil {
		return err
	}
	// The place answer becomes the region before anything is checked or asked
	// (R2, D3080): a --location and a --region that name different places are
	// refused at once, here, and a place with no region beside it takes the
	// place's default region — so every later reader, the questions included,
	// sees the one answer the installation stores (settleLocation).
	if err := o.settleLocation(); err != nil {
		return err
	}
	if o.checkApp {
		if err := refuseAppKeyReadInAgent(os.Getenv, checkGitHubAppFlag); err != nil {
			return err
		}
	}
	// --plan-only creates and changes nothing: --yes confirms nothing under
	// it, in any path (the converge, --firebase-project, --repo, the embedded repo
	// engine). What a plan needs made first takes the typed confirmation.
	if o.planOnly {
		o.yes = false
	}
	if err := o.check(); err != nil {
		return err
	}
	if o.coordinator {
		if err := r.refuseCoordinatorUnattended(); err != nil {
			return err
		}
	}
	r.warnTempXDG()
	if !o.printVars {
		// Refused before anything else: every later step talks to Google.
		if err := refuseHTTP2Debug(os.Getenv); err != nil {
			return err
		}
	}
	if err := r.gatherInputs(cmd.Context()); err != nil {
		return err
	}
	lc, path, old, err := loadInitConfig(cmd.Context(), o)
	if err != nil {
		return err
	}
	r.setProject(lc)
	if err := r.refuseOldPublishedNames(cmd.Context(), lc); err != nil {
		return err
	}
	if !o.printVars {
		// A first run's config did not exist at the door's own check.
		if err := checkGoogleLogin(cmd.Context(), lc); err != nil {
			return err
		}
	}
	if o.doorName() == updateDoor.name && !o.planOnly && !o.printVars {
		if dir, err := localcfg.ProjectsDir(os.Getenv); err == nil {
			for _, w := range pruneBackups(dir, "") {
				r.warn(w)
			}
		}
	}
	// The project is known and this run has touched none of its workdirs yet:
	// it takes the project's update lease and its workdirs for itself here,
	// before the first PrepareWorkdir, and keeps them until it ends (the
	// kernel gives the locks back if it does not, and the lease expires five
	// minutes after its last renewal).
	unlock, err := r.lockTheDoor(cmd.Context(), lc)
	if err != nil {
		return err
	}
	defer unlock()
	if err := checkFirebaseProject(o.firebase, lc.GCPProject); err != nil {
		return err
	}
	if !o.printVars && !o.planOnly {
		if err := renameThisMachinesFiles(r.w, path, lc.Name); err != nil {
			return err
		}
	}
	if o.publishConfig {
		if old == nil {
			return userErr("--publish-config publishes an existing project config, and there is none: run fugaro setup first")
		}
		var why []string
		written, publishedOptIn, err := publishSharedWarn(cmd.Context(), lc, func(m string) { why = append(why, m); r.warn(m) })
		if err != nil {
			return remote(err)
		}
		if !written {
			// An explicit publish request that publishes nothing is a failure.
			reason := "it was skipped"
			if len(why) > 0 {
				reason = why[len(why)-1]
			} else if fakeEndpointsOnGS(lc, lc.BucketURL()) {
				reason = "the local config's endpoints are fakes, so the real bucket is not opened"
			}
			return userErr("nothing was published: %s", reason)
		}
		fmt.Fprintf(r.stageDetail(), "published the shared config to %s/%s\n", lc.BucketURL(), infra.SharedConfigObject)
		// The publish the person asked for is what writes the fact down here too
		// (R15): their own file follows the copy the installation now holds, and
		// the diff is printed as this run writes it.
		r.refreshLocalOptIn(path, publishedOptIn)
		return r.printResult()
	}
	if o.doorName() == updateDoor.name && !o.printVars && !o.configOnly && !o.forget {
		if err := r.pinConfig(cmd.Context()); err != nil {
			return err
		}
		// A list only the bucket changed is taken before a stage applies the old
		// one. The pin has refused a list changed on both sides.
		if r.pin != nil && r.pin.projectGen != 0 && !r.pin.projectPulled && !o.planOnly {
			if old, err = r.settleAccess(cmd.Context(), lc, path, old, []string{initflow.Installation}); err != nil {
				r.warn("the published access lists were not taken: " + oneLineCLI(err.Error()))
			}
		}
	} else if old != nil && !o.printVars && !o.configOnly && !o.forget {
		r.readBatchOptIn(cmd.Context(), lc)
	}
	spec, err := installOptions(o, lc)
	if err != nil {
		return err
	}
	if o.printVars {
		// --print-vars reads no cloud, so the local file is the only answer for
		// the schedules: a file this run cannot read is refused rather than
		// printed over with the defaults (schedulesReadable).
		if err := schedulesReadable(spec, lc); err != nil {
			return err
		}
		// The run's own lines go through the reporter like every other shape's
		// (D3438), so what it says beside the document is in its log too. It is
		// the log alone that is asked for here and not the reporter's stream: a
		// warning is a warning whether or not --verbose was passed, and stdout
		// is the document — loggedOut is the writer these lines went to before
		// there was a reporter, with the run's log beside it.
		_, sink := convergeReporter(cmd, o.doorName(), nil)
		if sink != nil {
			defer func() { _ = sink.Close() }()
		}
		said := loggedOut(cmd.ErrOrStderr(), sink)
		data, err := infra.InstallationVars(spec)
		if err != nil {
			return err
		}
		// The printed variables are the installation as it STANDS, so the keys
		// this spec never carries are carried forward from the workdir — the
		// same carry a real run makes (prepare). Without it, --print-vars on
		// an installation that has opted in (or that uses managed projects,
		// whose fence the spec never carries either) prints a document that
		// drops them, which is a reading of it the owner cannot trust. It is
		// read, never written: --print-vars changes nothing, and a missing or
		// unreadable workdir is "no key", not an error to print a warning
		// about (this path touches no cloud and no Terraform by design).
		if dir, derr := infra.InstallationWorkdir(os.Getenv, lc.GCPProject); derr == nil {
			if prev, perr := infra.ReadWorkdirVars(dir, "installation"); perr == nil {
				// As found, verifier_accounts included: this path reads no
				// cloud, so it has no effective list to write, and the
				// alternative — the config's own, which is nil whenever the
				// config is silent — is a nil that DELETES the member and
				// prints the owner's list away (CarriedCredentialsServiceAsFound).
				if data, err = infra.CarriedCredentialsServiceAsFound(data, prev); err != nil {
					return err
				}
				if data, err = infra.CarriedManagedDeployerScoped(data, prev); err != nil {
					return err
				}
			}
		}
		// Printed without a cloud call, so without discovery: stdout stays
		// the tfvars alone.
		fmt.Fprintln(said, "warning: "+printVarsUngatedInstallation)
		if spec.Budget == nil {
			fmt.Fprintln(said, "warning: "+printVarsNoBudget)
		}
		if o.firebase != "" {
			if data, err = r.firebaseVars(data, spec, lc); err != nil {
				return err
			}
			fmt.Fprintln(said, "warning: "+printVarsUngatedFirebase)
			// The database's row of the mapping, and the one thing this
			// document cannot answer: an instance that is already there keeps
			// the location it was created in (LP2, D3091). Discovery, which
			// would find it, is exactly what --print-vars does not run.
			fmt.Fprintln(said, "note: "+databaseRegionNote(spec.Region))
		}
		_, err = cmd.OutOrStdout().Write(data)
		return err
	}

	if o.doorName() == updateDoor.name && !o.planOnly {
		r.deferShared, r.sharedPath = true, path
		// Deferred after the lease's unlock, so it runs before it.
		defer r.flushShared(cmd.Context())
	}
	e := &initEngine{r: r, lc: lc, spec: spec, path: path, old: old}
	// The lines the steps after the stage loop report are the engine's memo's
	// (update_repos.go), and the result reads them where it is printed
	// (collectNotices): this is where the run is handed the way to.
	r.repoNotices = e.notices
	// This run's account and log are one reporter's (CL5b), and every shape
	// that reaches a stage has it (D3438): the converge prints the steps the
	// loop hands it, and --forget and --config-only plan and apply the
	// installation root themselves, so their Terraform progress needs the log
	// for the same reason — there is nowhere else it may go. The log is closed
	// here, on the run's way out, so its last partial line is written.
	r.rep, r.repLog = convergeReporter(cmd, o.doorName(), e.redaction())
	r.flushEarly()
	if r.repLog != nil {
		defer func() { _ = r.repLog.Close() }()
	}
	if !o.forget && !o.configOnly {
		// The default and --firebase-project modes: the converge loop over the
		// engines (init_stages.go), whose own outcome records the creation
		// fact before it prints the result (markCreated, called from
		// outcome), whatever the loop's outcome — which the run still
		// returns.
		//
		// The run's stderr is the reporter's too, from here on: a stage that
		// selects the project config for its own checkout prints the header and
		// the selection's notes while a step is in flight, and a frame and a
		// header written on one terminal without the line coming down first
		// read as one run-together line (see initRun.notes).
		o.cloud.stderr = r.notes
		return e.converge(cmd.Context())
	}

	// Both records of a managed installation are asked HERE, at the door,
	// before the setup below prepares the workdir — because that preparation is
	// a deletion: it rebuilds the tree afresh, and the first thing in the tree
	// it deletes is the installation's tfvars (Workdir.PrevVars is that same
	// read, taken by PrepareWorkdir itself). A refused run must change nothing
	// on disk, so the refusal may not be decided from anything the preparation
	// has already taken.
	//
	// The installation's own document is read first, since it is local and free
	// (installationFenceRecorded). The project's live creation fact needs the
	// clients and the Resource Manager readiness setup builds, so it is read
	// through setupCloud — the cloud half of setup, done once, whose work the
	// later setup reuses — and still before anything touches the workdir. The
	// fact is the record a document cannot outlive: label and marker are the
	// project's and the runs bucket's, and any later converge writes the key
	// back into the document from them.
	ctx := cmd.Context()
	if o.forget {
		recorded, err := installationFenceRecorded(lc)
		if err != nil {
			return err
		}
		if recorded {
			return managedForgetRefusal(spec.Project, holdsFenceRecorded, fmt.Sprintf("The installation's own tfvars say so — %s = true, which every rewrite carries forward", infra.ManagedDeployerScopedKey))
		}
		if err := e.setupCloud(ctx); err != nil {
			return err
		}
		marked, err := r.managedScope(ctx, e.c)
		if err != nil {
			return err
		}
		if marked {
			return managedForgetRefusal(spec.Project, holdsFlaggedManaged, fmt.Sprintf("The project's own creation fact says so — the %s label on %s, with the runs bucket's %s", managed.ProjectLabelKey, spec.Project, managed.MarkerObject))
		}
	}

	// 1. The environment, 2. the workdir, the clients and Cloud Resource
	// Manager.
	if err := e.setup(ctx); err != nil {
		return err
	}
	c, t, wd := e.c, e.t, e.wd
	if o.forget {
		err = r.forget(ctx, c, t, wd, spec)
	} else {
		err = r.configOnly(ctx, c, t, wd, lc, spec, path, old)
	}
	if err != nil {
		return err
	}
	r.flushShared(ctx)
	return r.printResult()
}

// creation is the project this run made Fugaro's, or the one it resumed and
// whose mark the person confirmed by typing its ID (resumeConfirmed): the
// project markCreated marks. "" when it did neither. Making a project
// Fugaro's is creating it or adopting an existing one that held nothing of
// Fugaro's (the owner's ruling of 2026-11-22, projectStage.Apply), and the two
// are the same fact to everything downstream: the project is this
// installation's, and the run that made it that writes its creation fact.
func (r *initRun) creation() string {
	if r.res.Created != "" {
		return r.res.Created
	}
	if r.res.Adopted != "" {
		return r.res.Adopted
	}
	if r.resumedCreation != "" && r.resumeConfirmed {
		return r.gcpProject
	}
	return ""
}

// confirmResumedMark is the confirmation a resumed project is marked managed
// behind. The origin label says an earlier run of fugaro setup made the
// project Fugaro's — created it (fugaro_created=true) or adopted it
// (fugaro_created=adopted) — but it is a label anyone with
// resourcemanager.projects.update can set, so it is never enough on its own:
// the run must be one a person is at, the bar fugaro managed flag keeps
// (stepConfirmation(false): a real terminal, no --json, no --non-interactive,
// no coding agent's session, and no answer a run carries stands in for it),
// and the banner above the mark is what that reader reads.
// Nothing is typed: the policy's confirmations are gone (T7), and --ask is the
// flag that puts the question back. Where no person is at the terminal, and
// under --yes, nothing is marked and the run says how to mark it.
func (r *initRun) confirmResumedMark() bool {
	id := r.gcpProject
	// How the project became Fugaro's, in the two sentences the reader acts
	// on: the label's own value says which of the two it was.
	made, says := "an earlier run of fugaro setup created it", "which says fugaro setup created it"
	if r.resumedCreation == infra.AdoptedLabelValue {
		made, says = "an earlier run of fugaro setup adopted it", "which says fugaro setup adopted it"
	}
	later := fmt.Sprintf("project %s carries %s=%s (%s) and this run finished its setup, but it is not marked as managed: marking it takes a run a person is at, at your own terminal. Rerun fugaro setup there, or run fugaro managed flag",
		id, infra.CreatedLabelKey, r.resumedCreation, made)
	if r.stepConfirmation(false) != stepTyped {
		r.warn(later)
		return false
	}
	fmt.Fprintf(r.screen(), "⚠ this MARKS project %s as Fugaro-managed: its applies then need no confirmation\n", id)
	fmt.Fprintf(r.stageDetail(), "  gs://fugaro-runs-%s/%s and the label %s=%s; it carries %s=%s, %s\n",
		id, managed.MarkerObject, managed.ProjectLabelKey, managed.ProjectLabelValue, infra.CreatedLabelKey, r.resumedCreation, says)
	ok, err := r.confirmNow("mark project " + id + " as Fugaro-managed?")
	if err != nil || !ok {
		r.warn(later)
		return false
	}
	return true
}

// progress is where a stage's own raw output goes: Terraform's progress, and
// the children that print like it. It is the run's log and nothing else
// (D3438): the screen carries one line per step and the plan in plain words,
// and a raw stream on it is what the owner ruled out in every state it used to
// reach one — under --verbose, under --plan-only, for a run with no reporter
// and for one whose log could not be opened. A run with no log has nowhere to
// keep it, so it is dropped: what explains a failure on the screen is the
// failure block, which names the log when there is one (G5, G8). --plan-only
// prints the plan in plain words and the path of the log the rest of it is in,
// which is what replaced the stream it used to take.
func (r *initRun) progress() io.Writer {
	if r.rep == nil {
		return earlyLog{r}
	}
	return r.rep.Log()
}

// stageDetail is where a refresh stage's own lines go: the lines reporting what
// the stage did — the base it pinned, the check job it moved — are the run's
// own output, so with a reporter they take the reporter's stream (the log
// always, the terminal under --verbose: D1352, D1354) and without one the
// run's writer, where they have always gone. A refresh a caller drives prints
// through the caller's run, and a run whose log could not be opened prints
// what it always printed rather than swallowing it (streamOut, G5).
func (r *initRun) stageDetail() io.Writer {
	if r.detail != nil {
		// A refresh a caller drives is one step of that run, and its own lines
		// are that run's account: they go where the caller keeps it
		// (refreshOptions.detail), whose own writer is the fallback for a run
		// with no log (G5).
		return r.detail
	}
	if r.repoDoor && r.repLog != nil {
		// The standalone --repo door is not a stage of a converge: these lines
		// are its whole account of the checkout, and the step above them is one
		// line among many rather than the converge's own list, so they stay on
		// the terminal where they have always been and land in the log beside
		// it (loggedOut). Terraform's own stream is not one of them: progress
		// keeps that in the log alone.
		return loggedOut(r.w, r.repLog)
	}
	return streamOut(r.rep, r.repLog, r.w)
}

// afterWriteLog is the run's log when it publishes after a config command, and
// nil for every other door, so a stage that asks keeps printing as it did.
func (r *initRun) afterWriteLog() io.Writer {
	if !r.o.afterWrite {
		return nil
	}
	return r.stageDetail()
}

// configWriteAccount is where the prose of a config write goes — the diff of
// the file and the path its backup landed at: the log always, and the terminal
// only where the run has no log to keep it in (G5's read-only state directory,
// and the runs built outside the converge). A write's own line, one per
// repository, is a step's line and goes to stageDetail; this is everything
// under it.
func (r *initRun) configWriteAccount() io.Writer {
	if r.rep != nil {
		// A converge stage's own writer: the log always, the terminal under
		// --verbose, exactly as stageDetail has it.
		return streamOut(r.rep, r.repLog, r.w)
	}
	if r.repLog != nil {
		return r.repLog
	}
	return r.w
}

// failureShown marks a failed stage's error as one the screen has already read:
// the step line and the account under it are the whole of that error on the
// terminal, so main's top-level line would be the same failure a second time
// (the owner's feedback of 2026-11-13). It keeps the log's own copy: what the
// step printed is the reason cut to a clause, and the log holds it whole. It
// answers for the error the account carries and no other: a run that failed and
// then stopped for something else returns that something else untouched, and so
// does a run that only planned, whose account is rows and never a step (outcome,
// init_stages.go) — nothing printed either one of them.
func (r *initRun) failureShown(err error) error {
	if err == nil || r.rep == nil || !r.rep.KeepsLog() {
		return err
	}
	return &shownError{err: err}
}

// accountWriter is stageDetail for the loop's own plan view, and nil where
// there is no log to keep it in: a run whose log could not be opened has
// nowhere to hide the table (G5), so the loop keeps it on screen there
// (initflow hides it in Detail alone).
func (r *initRun) accountWriter() io.Writer {
	if r.repLog == nil {
		return nil
	}
	return r.stageDetail()
}

// planBlock prints a plan for the person who has to confirm it, and keeps the
// whole of it for the run's own record: the counts and the changes they must
// look at first, in Fugaro's words, on the terminal (tf.Brief), and Terraform's
// own account of every change — its addresses and the attribute paths an
// update moves — in the log alone (D3438).
//
// So no `module.` address, no attribute path and no resource type reaches the
// terminal from a plan, in any state and refused or not: what a person reads
// there names the thing ("the catalog check job's configuration changes"), and
// the address they may need is in the log beside what refused it (the owner's
// feedback of 2026-11-09).
//
// A run with no log has nowhere to keep Terraform's own account: it could not
// open one (CL3's OpenLog: a state directory that is a link, foreign-owned or
// read-only, G5), or it never had a reporter at all (an engine a test drove by
// hand). There only the brief plan prints — the counts and the changes to look
// at first, which is what the person is confirming (D3438) — and the addresses
// go with the stream, which no state puts on a screen any more.
func (r *initRun) planBlock(plan *tf.Plan) {
	if r.gateStandsIn() {
		// Nobody confirms this plan, so there is no review to ask for: "⚠ Review
		// these first" is a heading for a person about to answer, and under the
		// gate the answer is already the marks' (the owner's feedback of
		// 2026-11-28). The screen gets what the plan holds — one line — and the
		// log the whole of it, the review lines included (D3438).
		if plan == nil {
			fmt.Fprint(r.screen(), tf.Brief(plan))
			return
		}
		fmt.Fprintf(r.screen(), "Plan: %s.\n", tf.Counts(plan))
		if r.rep != nil && r.repLog != nil {
			fmt.Fprint(r.rep.Log(), tf.Brief(plan)+tf.Summary(plan))
		}
		return
	}
	if r.rep == nil || r.repLog == nil {
		fmt.Fprint(r.screen(), tf.Brief(plan))
		return
	}
	if r.repoDoor {
		// The standalone --repo door has no converge loop, so the plan IS the
		// step: one line with what the plan holds and the log the whole of it —
		// Terraform's own account, every address and attribute path — is in
		// (the owner's feedback of 2026-11-24). tf.Brief's plain-words view
		// goes to the log beside Summary rather than the screen, because a
		// refusal this door stops on prints its own short block in those words
		// (guard), and a plan that is not refused is confirmed by the counts
		// this line carries.
		r.rep.Step("repository " + r.res.Repo).DoneWhole(tf.Counts(plan) + " (log: " + r.repLog.Path() + ")")
		fmt.Fprint(r.rep.Log(), tf.Brief(plan)+tf.Summary(plan))
		return
	}
	fmt.Fprint(r.screen(), tf.Brief(plan))
	fmt.Fprint(r.rep.Log(), tf.Summary(plan))
}

// planOnlyLine is the line a --plan-only run stops on: that it applied
// nothing, where the plan Terraform saved is, and — when the run kept one —
// the path of its log. The log is named because the plan's own account, every
// `module.` address and attribute path, is in it and on no screen any more
// (D3438): the person who wants to read the plan whole is sent to the file
// that holds it.
func (r *initRun) planOnlyLine(plan string) string {
	line := "--plan-only: nothing applied; the plan is " + plan
	if r.repLog != nil {
		line += "; the log is " + r.repLog.Path()
	}
	return line
}

// initErr maps an error of infra: a *infra.UserError (a refusal, an
// ownership check) is exit 1, anything else (an API or Terraform failure)
// exit 2.
func initErr(err error) error {
	var ee *ExitError
	var ue *infra.UserError
	switch {
	case err == nil || errors.As(err, &ee):
		return err
	case errors.As(err, &ue):
		return &ExitError{Code: ExitUserError, Err: err}
	}
	return remote(err)
}

// warn is the run's own line about something it has to say and that is not a
// failure: the message in the result, unchanged, and the same message on the
// screen under the Warning label the whole CLI draws one with (report.Style).
//
// A text prints once per run: a repeat (the same line from each repository's
// plan) lands in the result and is counted in warnRepeats, not drawn again (D4449).
func (r *initRun) warn(msg string) {
	defer r.warnOutage(msg) // runs after the unlock below: it warns too
	r.warnMu.Lock()
	defer r.warnMu.Unlock()
	r.res.Warnings = append(r.res.Warnings, msg)
	if r.warnRepeats == nil {
		r.warnRepeats = map[string]int{}
	}
	if r.warnRepeats[msg]++; r.warnRepeats[msg] > 1 {
		return
	}
	fmt.Fprintln(r.w, r.qs.Warning(msg))
}

// googleOutage finds a Google 5xx in a warning's text, as googleapi.Error and
// rtdb.Error print it: a warning carries its cause as text only.
var googleOutage = regexp.MustCompile(`googleapi: (?:Error|got HTTP response code) 50[0234]\b|rtdb: [A-Z]+ /\S*: 50[0234]\b`)

// warnOutage follows the run's first warning about a Google outage with the
// line a failed step gets.
func (r *initRun) warnOutage(msg string) {
	// A run with no options (doctor's) reports through its caller.
	if r.o == nil || !googleOutage.MatchString(msg) {
		return
	}
	r.warnMu.Lock()
	said := r.outageSaid
	r.outageSaid = true
	r.warnMu.Unlock()
	if !said {
		r.warn(initflow.OutageFix(r.o.doorProgram()))
	}
}

// repoNote is one group of warnRepo's notes: the first one whole, the shared
// text, and every repository's name and line.
type repoNote struct {
	key, first   string
	repos, lines []string
}

// warnRepo is warn for a note about one repository. The update screen holds it
// until the step ends (flushWarnRepeats), so a cause every repository shares is
// one line there; the result keeps each repository's own.
func (r *initRun) warnRepo(repo, msg string) {
	if r.repLog == nil || r.repoDoor || r.o.planOnly || r.o.doorName() != updateDoor.name {
		r.warn(msg) // nothing would flush a held line, or no log would keep the names
		return
	}
	name := oneLineCLI(repo)
	key := strings.ReplaceAll(msg, "repos."+name+".", "repos.<name>.")
	key = strings.ReplaceAll(key, name, "each repository")
	r.warnMu.Lock()
	defer r.warnMu.Unlock()
	r.res.Warnings = append(r.res.Warnings, msg)
	for i := range r.repoNotes {
		if n := &r.repoNotes[i]; n.key == key {
			if !slices.Contains(n.repos, name) {
				n.repos, n.lines = append(n.repos, name), append(n.lines, msg)
			}
			return
		}
	}
	r.repoNotes = append(r.repoNotes, repoNote{key: key, first: msg, repos: []string{name}, lines: []string{msg}})
}

// detailOnly is warn's other half: a fact the run found and can do nothing about.
// It is in the result's warnings, which is what --json carries, and in the
// run's log, and it is deliberately not printed at the terminal: the operator
// reads that screen for what is left for them to do, and a line asking for
// work nobody needs is worse than no line at all (docs/no-prompt-policy). What
// keeps such a fact out of a person's output is this method, so a caller that
// passes one here has to have nothing for them to do, or state that work
// through owe.
func (r *initRun) detailOnly(msg string) {
	r.res.Warnings = append(r.res.Warnings, msg)
	fmt.Fprintln(r.progress(), msg)
}

// withheld is a write this run did not make: one line, what happened and what
// is left for the operator, on the screen and in the result's warnings (the
// field a reader outside this binary consumes), and the reason whole in the
// run's log (D1352), which is where a reader who needs the repositories, the
// workflow or the error the line cut goes — the short view and the whole
// reason in the log is the converge's own rule (report.Options.Brief). A run
// whose log could not be opened keeps the reason on the screen beside the line
// rather than swallowing it (G5).
func (r *initRun) withheld(line, why string) {
	r.warn(line)
	fmt.Fprintln(r.stageDetail(), why)
}

// printWorkflowWarnings prints what the workflows' deploy-time specs carry
// for a person: D1146's pin warning, which only the job's own spec can
// compute — a repository pinning a catalog entry its needs have outgrown is
// told in the run that moves the job, which is this one. The spec's text is
// printed as it is, and once: every account a workflow may choose among gets
// its own WorkflowSpec, and the same warning in each.
func printWorkflowWarnings(r *initRun, spec infra.RepoSpec) {
	printed := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(spec.Workflows)) {
		for _, w := range spec.Workflows[key].Warnings {
			if printed[w] {
				continue
			}
			printed[w] = true
			r.warn(w)
		}
	}
}

// conditions is what this run says about who is there.
func (r *initRun) conditions() initflow.Conditions {
	o := r.o
	return initflow.Conditions{Yes: o.yes && !o.planOnly, NonInteractive: o.nonInteractive, JSON: o.asJSON,
		Terminal: r.stdinTerminal(), Agent: agentMarker(os.Getenv, r.stdinTerminal()), Ask: o.ask}
}

// stdinTerminal reports whether this run's own input is a real terminal, the
// one fact both the marker classification and every confirmation read: it is
// read from the command the run is already holding, so the two cannot disagree
// about whether a person is there.
func (r *initRun) stdinTerminal() bool {
	return r.cmd != nil && stdinIsTerminal(r.cmd.InOrStdin())
}

// noteIDETerminal prints, once per run, the one line that says a confirmation
// was accepted from the Claude Code IDE extension's own terminal
// (CLAUDE_CODE_SSE_PORT alone, at a real terminal) rather than refused. It is
// said only where a run is about to accept a typed confirmation, and only
// once: the classification is asked many times per run and the fact about who
// is there is one.
func (r *initRun) noteIDETerminal() {
	if r.ideNoted || !agentenv.IDETerminal(os.Getenv, r.stdinTerminal()) {
		return
	}
	r.ideNoted = true
	fmt.Fprintln(r.w, ideNotice)
}

// confirm shows the ⚠ CONFIRM banner for what, and returns nil once it is
// confirmed (confirmNow: --yes, or a person at their own terminal, or the y/N
// --ask puts back). Without a terminal and without --yes it refuses; undone
// says what that leaves. A coding agent's session confirms nothing, --yes
// included.
func (r *initRun) confirm(what, undone string) error {
	ok, err := r.ask(what)
	if err != nil {
		return err
	}
	if !ok {
		return r.notConfirmed(undone)
	}
	return nil
}

// willDo prints the note of a step that no confirmation is asked for, in the
// words the run has for exactly that: "will do" is the converge's own status
// for a stage with work to do that nobody is asked about (initflow's
// stateLabel). The ⚠ CONFIRM banner is what a question is shown under, so the
// two may not be printed for one step — a managed project's own sentence says
// no confirmation is taken, two lines under a banner that announced one (the
// owner's feedback of 2026-11-10).
func (r *initRun) willDo(what string) {
	// The note is the run's own account of a step nobody is asked about, so
	// under the gate it goes where that account goes (§9.2); where the gate does
	// not stand in it is what the person at the terminal reads beside the
	// confirmation it sits behind, and it stays there — as the review screen and
	// the local config's diff do.
	w := r.w
	if r.gateStandsIn() || r.quietScreen() {
		w = r.stageDetail()
	}
	fmt.Fprintf(w, "will do (project %s, GCP project %s): %s\n", r.projectName, r.gcpProject, what)
}

// confirmNow is the confirmation a step of this run asks now, and it asks
// nothing: the policy removes the confirmations a person had to type
// (docs/no-prompt-policy, D1540 and T7), and what answers for the step is what
// the run already carries. --ask is the one sanctioned exemption (T1,
// managed_ask.go), and it is the only arm that reads: it puts the step's own
// [y/N] back at an owner terminal and refuses where nobody can answer it.
//
// It puts back only what the gate took away, so the arm is reached only where
// the run's own read of the marks answered managed (r.gateRestores: `update`'s
// gate or the one `fugaro image refresh` makes for itself): in a project whose
// marks did not answer
// "managed" there were no confirmations for the flag to restore, and its own
// rule is the no-op line gateRun already printed (initflow.AskDecision, and
// the flag's help) — asking there would put a question to a run that behaves
// exactly as it always has, and refusing it in a session that cannot answer
// would stop a command that reads nothing.
//
// The other three arms are the answer a step that used to ask gets, in the
// order that keeps the two ways of running told apart:
//
//   - --yes stands in, exactly as it always did, and --plan-only never does.
//   - a coding agent's session is refused before anything is printed: the
//     marker is the whole of what keeps an agent out of a write, and it is the
//     same refusal the confirmations gave (initflow.AgentError).
//   - nobody at the terminal — a pipe, --json, --non-interactive — leaves the
//     step for the user, as it did before. Removing a prompt is not the same
//     as applying a step nobody asked for: the run was not given a word for it
//     and there is no prompt left to take one, so the step is the user's.
//
// question is what --ask asks, and it must carry its own "?": askConfirm
// prints it as it is given and adds the [y/N] itself.
func (r *initRun) confirmNow(question string) (bool, error) {
	if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" {
		return false, &initflow.AgentError{Marker: m}
	}
	if r.o.ask && r.gateRestores() {
		return askConfirm(r.cmd, question)
	}
	if r.o.yes && !r.o.planOnly {
		return true, nil
	}
	return r.canType(), nil
}

// notConfirmed is the refusal of a step that was not confirmed. Nothing is
// typed at a confirmation any more (T7, docs/no-prompt-policy), so the three
// ways a step comes back unconfirmed are told apart by what the session itself
// is: --ask's own question, answered no; --json, which confirms nothing; and
// everything else that has no terminal — a pipe, --non-interactive — where the
// step is the user's and the sentence names the flag that reaches it.
func (r *initRun) notConfirmed(undone string) error {
	return userErr("%s; %s", r.unconfirmedWhy(), undone)
}

// nothingApplied is what a step that is not applied leaves, true also where this run
// applied something before it: a root can be planned more than once in one run.
func (r *initRun) nothingApplied() string {
	if r.reachedApply {
		return "nothing more was applied"
	}
	return "nothing was applied"
}

// unconfirmedWhy is that sentence's own clause, for the one caller whose
// refusal runs on past it rather than naming what was left undone
// (resourceManager, which names the gcloud command to run instead). It is one
// function so the two refusals cannot come to say different things about the
// same session.
func (r *initRun) unconfirmedWhy() string {
	switch {
	// --ask is asked only where the run's own read of the marks answered
	// managed (confirmNow), so a step that came back unconfirmed in a project
	// that is not managed was not asked about: the sentence below it names the
	// session instead, which is what this step was left by.
	case r.o.ask && r.gateRestores():
		return "not confirmed (the question was answered no)"
	case r.o.asJSON:
		return "not confirmed (--json confirms no step: run this one in your own terminal window, without --json)"
	case r.o.nonInteractive || !stdinIsTerminal(r.cmd.InOrStdin()):
		return initflow.NeedsTerminal("the confirmation of this step") + r.yesRoute()
	}
	return "not confirmed (this step was not confirmed)"
}

// yesRoute is what follows "needs a real terminal" when a step cannot be
// confirmed: --yes, except under --plan-only, which never takes it.
func (r *initRun) yesRoute() string {
	if r.o.planOnly {
		return " (--plan-only creates nothing on any word)"
	}
	return ""
}

// ask reports whether the step is confirmed, under the banner a question is
// shown under; without a terminal and without --yes it isn't. In a coding
// agent's session it is an *initflow.AgentError before anything is shown as
// confirmed: nothing a run applies is confirmed there.
//
// The one session that is asked nothing at all is the owner's own, in a managed
// project, at the step of the one command whose gate is its own: `fugaro image
// refresh`'s non-build steps (r.refresh). What the owner reads there is the diff
// above, the step's own note under the run's words for exactly that (willDo),
// and the sentence that says why — and the step goes on. It is the ruling of
// 2026-11-01, and the same shape the plugin wiring's y/N and the IAM removals
// already have (gateUnderway). Nothing else moves: a project that is not
// managed, a mark that did not answer and a session with no terminal or with
// --yes reach the lines below exactly as they always did.
func (r *initRun) ask(what string) (bool, error) {
	// The banner and the name typed under it are one question: the line in
	// flight is down across both (initRun.asking), or the frame drawn when the
	// banner's own line ends lands between the banner and the prompt (G1).
	var ok bool
	err := r.asking(func() error {
		var err error
		ok, err = r.askBanner(what)
		return err
	})
	return ok, err
}

// applyingLine opens the line of a plan that is applied with nobody asked. The
// quiet screen keeps it and replays the plan above it, as it does a banner.
const applyingLine = "applying: "

// askBanner is ask's question, asked between the pause and the resume. The
// banner is a note now, not a prompt: what answers for the step is the reader
// of it (confirmNow), and the only arm that reads is --ask's, which asks the
// step's own [y/N] through the one sanctioned confirmation helper.
//
// The banner is printed only where something follows it that answers for the
// step: a question, a flag, or a person whose presence is the answer. An arm
// that asks nothing at all prints the step's note under willDo instead
// (refreshManaged.asksNothing) — and it is only the refresh's own document-free
// steps that reach one: a step carrying a document the gate did not admit keeps
// its banner, which is what says it is outside what the run announced
// (TestUpdateManagedRetirementDoesNotCarryALooseningIn).
func (r *initRun) askBanner(what string) (bool, error) {
	if m := agentMarker(os.Getenv, r.stdinTerminal()); m != "" {
		return false, &initflow.AgentError{Marker: m}
	}
	if r.refresh.asksNothing(r) {
		r.willDo(what)
		fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.GateOrdinary())
		return true, nil
	}
	// A plan that is applied with nobody asked is announced as that: the
	// banner's sign and word say that something waits.
	if asks := r.o.ask && r.gateRestores(); r.applying && !asks && (r.canType() || r.o.yes && !r.o.planOnly || r.updateNobodyAt()) {
		fmt.Fprintf(r.w, "%s%s\n", applyingLine, what)
	} else {
		fmt.Fprintf(r.w, "⚠ CONFIRM (project %s, GCP project %s): %s\n", r.projectName, r.gcpProject, what)
	}
	ok, err := r.confirmNow(what + "?")
	if err != nil {
		return false, err
	}
	// Not in confirmNow: setup, init and image refresh share it and keep their refusal.
	ok = ok || r.updateNobodyAt()
	if !ok {
		return false, nil
	}
	switch {
	case r.o.ask:
		// askConfirm printed the question and the answer's own line.
	case r.o.yes && !r.o.planOnly:
		fmt.Fprintln(r.stageDetail(), "  confirmed by this run's own answer")
	case r.updateNobodyAt():
		// No person is there for the owner's sentence below to be true of.
	case r.gateStandsIn():
		fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.OwnerProceeded())
	}
	return true, nil
}

// confirmStageWrite is the confirmation of a stage's own write for the sessions
// the managed owner's note does not reach: the local layer file this run seeds,
// publishes or re-seeds (layerStage.confirmWrite) and the policy node it
// rewrites (policyMigrationConfirm, confirmReseed). A person at their own
// terminal answers it by being there — the banner and whatever stands above it
// are the whole of what they read, and nothing is typed (T7,
// docs/no-prompt-policy) — --yes answers it where the flag reaches the stage,
// and --ask is the flag that puts the question back, in askConfirm's own [y/N]
// and with askConfirm's own refusal where nobody can answer it. A session that
// can do none of the three is refused, naming the one thing that reaches it
// from there, and nothing is written.
//
// c is the run's own conditions with --ask taken as the flag's own rule has it
// (restoreAsk): the question is back only where the gate replaced one, so a
// project whose marks did not answer "managed" reads here as a run that never
// passed the flag — Conditions.Ask set, as conditions() gives it, would put the
// [y/N] to a session with nothing to restore and take the person at the
// terminal, who is the whole of the confirmation (PersonAtTheTerminal reads
// Ask), out of it.
//
// It is for the two writes that lose no data and take no secret value:
// the layer's three writes keep what they replace beside it or write against
// the generation the run read, and the policy node is written from the
// operator's own local config behind the diff this caller prints first.
//
// The line goes to the command's own output, and to the run's writer only
// through it: a --json run prints its document on stdout, and the refusal below
// is the error cobra reports. Only --ask prints the banner and asks.
//
// managed is whether the gate stands in for this write (initRun.gateStandsIn).
// Where it does, the write is no question and no warning: the step's own record
// is one plain line, and neither the banner nor the sentence saying nothing is
// typed is printed (the owner's feedback of 2026-11-28 — a finished step read as
// a question).
func confirmStageWrite(cmd *cobra.Command, lc *localcfg.Config, c initflow.Conditions, managed, yes bool, what string) error {
	out := cmd.OutOrStdout()
	if managed && initflow.PersonAtTheTerminal(c) {
		fmt.Fprintf(out, "note: %s\n", what)
		fmt.Fprintf(out, "  %s\n", initflow.OwnerProceeded())
		return nil
	}
	switch {
	case c.Ask:
		// The owner asked for this step's question back: askConfirm asks it
		// below and refuses in its own sentence where nobody can answer one.
		fmt.Fprintf(out, "⚠ CONFIRM (project %s): %s\n", safetext.Field(lc.Name), what)
	case yes, initflow.PersonAtTheTerminal(c):
		fmt.Fprintf(out, "note: %s\n", what)
		return nil
	default:
		return userErr("%s", initflow.NeedsTerminal("the confirmation of this step"))
	}
	ok, err := askConfirm(cmd, what+"?")
	if err != nil {
		return err
	}
	if !ok {
		return userErr("not confirmed (the answer was no); nothing was written")
	}
	return nil
}

// confirmOwnWrite is confirmStageWrite for a write that widens nothing: one
// from the owner's own local config, as the caller's classifier reads it, or one
// of update's own stages that admits nobody (D4846). With
// nobody at the session (cron, a pipe: no terminal, no coding agent's marker)
// it is written with one line instead of refused (the owner's ruling of
// 2026-12-18); a coding agent's session and a terminal keep confirmStageWrite.
func confirmOwnWrite(cmd *cobra.Command, lc *localcfg.Config, c initflow.Conditions, managed, yes bool, what string) error {
	if initflow.NobodyIsAtTheSession(c) {
		fmt.Fprintf(cmd.OutOrStdout(), "note: %s\n", what)
		return nil
	}
	return confirmStageWrite(cmd, lc, c, managed, yes, what)
}

// stepConfirmation is how a money-or-permanent step of this door is confirmed
// now: the run's own answer, which only a run a command opened on an answer the
// person already gave carries, or the person at this run's own terminal, who
// types nothing (T7) — being there is the confirmation.
type stepConfirmation int

const (
	stepLeave stepConfirmation = iota // nothing was asked: the caller leaves the step
	stepByYes                         // the run carries its own answer: show no prompt
	stepTyped                         // the person at the terminal is the confirmation
)

// stepConfirmation says which of the three this run is at, for a step the run's
// own answer reaches (ownAnswer) or does not.
//
// A coding agent's session is settled first: the marker is the whole of what
// keeps an agent out of a write, and no answer a run carries reaches past it —
// the rule this function replaces refused a marked session in every one
// of its branches, whatever it had been given.
//
// What is left is the run's own answer, which decides the whole answer, and
// ownAnswer is what keeps it from widening a step: creating the project and
// linking the billing account are the person's alone (D12, 2026-10-20), and
// only a billable first image build and replacing a registry tag are covered
// by the answer the command was opened with. The Firestore database's location
// is neither: no step confirms it (D3090 of docs/location-preference).
//
// The run's own answer is r.o.yes, which no flag sets any more (T11): what
// still carries one is an internal converge a command opens on an answer the
// person already gave — `fugaro accounts add`'s own apply — and --plan-only is
// not given it, so such a run applies nothing whatever it is passed.
func (r *initRun) stepConfirmation(ownAnswer bool) stepConfirmation {
	switch {
	case agentMarker(os.Getenv, r.stdinTerminal()) != "":
		return stepLeave
	case r.o.yes && !r.o.planOnly:
		if ownAnswer {
			return stepByYes
		}
		return stepLeave
	case r.canType():
		return stepTyped
	}
	return stepLeave
}

// neverConfirmsBuild is the parenthetical that follows "it needs the person at
// a real terminal" in the warning a run that could not confirm a billable image
// build prints: which ways of running do not give that confirmation. No flag
// gives it (T11, docs/no-prompt-policy removed the --yes that did), and the
// sentence is the same in a coding agent's session as anywhere else: it names
// no route to take, which is what a line read by an agent has to be
// (AgentAdvice).
const neverConfirmsBuild = "no terminal, --json, a pipe and a coding agent never confirm it"

// askClass is the confirmation of a step that is money or permanent: ownAnswer is
// whether the run's own answer reaches it. It shows the banner, and
// reachable says whether it could be asked at all; when it could not, nothing
// was asked and the caller leaves the step for the user. What answers for it is
// confirmNow: the person at the terminal, who types nothing, and the y/N --ask
// puts back.
//
// The banner stays for every step this reaches, whatever the gate's verdict
// was: a money or permanent step is the owner's own, and the step that reads it
// is one the run's one confirmation did not cover
// (TestManagedBillableFirstBuildKeepsTheOwnersTerminal, and askClass's own
// ruling of 2026-10-20).
func (r *initRun) askClass(what string, ownAnswer bool) (confirmed, reachable bool, err error) {
	fmt.Fprintf(r.w, "⚠ CONFIRM (project %s, GCP project %s): %s\n", r.projectName, r.gcpProject, what)
	switch r.stepConfirmation(ownAnswer) {
	case stepLeave:
		return false, false, nil
	case stepByYes:
		fmt.Fprintln(r.w, "  confirmed by this run's own answer")
		return true, true, nil
	}
	ok, err := r.confirmNow(what + "?")
	return ok, true, err
}

// askTyped is askClass for a step the run's own answer never reaches: creating
// the project and linking the billing account in `setup` are the person's alone
// (D12, 2026-10-20). A pipe, --json, --non-interactive or a coding agent's
// session answers them no more than it answers anything else.
func (r *initRun) askTyped(what string) (confirmed, reachable bool, err error) {
	return r.askClass(what, false)
}

// askCovered is askClass for a step D12's answer of 2026-10-20 covers in BOTH
// front doors — a billable first image build and replacing a registry tag. The
// door is not asked: only two things stay the person's (creating the project
// and linking the billing account), and neither of these is one of them.
func (r *initRun) askCovered(what string) (confirmed, reachable bool, err error) {
	return r.askClass(what, true)
}

// collectNotices is the lines the run's steps after the stage loop reported,
// locked into the result (initflow.Notice, R12, R19): the engine's memo holds
// them and this is where the document and the feed read it. A run with no
// engine, or one that reported none, is the result as it stands.
func (r *initRun) collectNotices() {
	if r.repoNotices == nil {
		return
	}
	r.res.Notices = r.repoNotices()
}

// printResult is the --json document, or nothing when the run asked for the
// event feed instead.
func (r *initRun) printResult() error {
	if !r.o.asJSON {
		return nil
	}
	// The lines the steps after the loop reported (update_repos.go): the memo
	// they were recorded in is the engine's, and this is the one place both
	// answers read it — the document below, and the feed the door writes when
	// the command ends (setup_events.go) — so the two cannot come to say
	// different things.
	r.collectNotices()
	if r.events != nil {
		// --events replaced the document with the feed (setup_events.go): this
		// run's account is the lines already written, and its last one is
		// written where the command ends (RunE), which is the only place the
		// exit code is known. Printing the object here as well would put two
		// answers on one stdout.
		return nil
	}
	if r.res.LeftForYou == nil {
		r.res.LeftForYou = []initflow.Left{} // an array, never null
	}
	r.printed = true
	enc := json.NewEncoder(r.cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(r.res)
}
