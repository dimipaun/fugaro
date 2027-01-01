package cli

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/managed"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mirror"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// stdinIsTerminal reports whether in is a terminal, where a confirmation
// can be typed. Tests replace it.
var stdinIsTerminal = func(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// processTerminal reports whether the process's own stdin is a real terminal,
// for the marker classification sites that hold no command: init's own flag
// validation (checkOnboardRepo, checkRepo) reads the environment before a run
// exists, and its terminal fact is the process's. Tests replace
// stdinIsTerminal, so this follows them.
func processTerminal() bool { return stdinIsTerminal(os.Stdin) }

// noteIDETerminalCmd is noteIDETerminal for a confirmation path that holds a
// command rather than an initRun: it prints the one IDE-terminal line when the
// command's own stdin is a real terminal and only the IDE extension's marker is
// set. It is called once, at the point one typed confirmation is accepted.
func noteIDETerminalCmd(cmd *cobra.Command, out io.Writer) {
	if agentenv.IDETerminal(os.Getenv, stdinIsTerminal(cmd.InOrStdin())) {
		fmt.Fprintln(out, ideNotice)
	}
}

type initOptions struct {
	// afterWrite is set by the after-write hook alone: the run publishes what
	// a command's own line already consented to.
	afterWrite bool
	// afterWriteKey is the key that write set: the one change the person has
	// seen, so the layer stage keeps any other difference on the screen.
	afterWriteKey string
	// wroteOver is the local config the calling command replaced (#5928).
	wroteOver, wrote []byte
	named            []*namedPool
	// approvedEnv is the plain values the calling command's person typed: the
	// only executable changes this run may publish.
	approvedEnv []envApproval
	// strictCreate and created are fugaro restore's, and nothing else sets
	// them: no flag reaches either (restore.go builds the child with
	// newInitCmdWith). strictCreate makes the creation FAIL on a project
	// that already exists, even one an earlier run of fugaro setup created
	// and a plain first run would resume; created, when set, is
	// filled with what this run did, for the caller to check.
	strictCreate bool
	created      *initCreation
	// publishedPolicy is the project's published policy node, settled by
	// settlePublishedCatalog before a spec is built: the installation's profile
	// jobs are composed from the effective catalog and repo_images, and a spec
	// built without it would deploy a job set the launcher does not resolve a
	// launch against (F13). nil: the node was not read or its read failed.
	publishedPolicy *projectpolicy.Policy
	// vertexUnknown is set by initEngine.settleVertex, never by a flag: the
	// published routes could not be read, so no spec of this run drops Vertex.
	vertexUnknown                  bool
	cloud                          cloudOptions
	schedulerRegion                string
	runsBucket, stateBucket        string
	baseImages                     []string
	baseKinds                      []string // --base: base kinds to mirror now
	imageSource                    string   // --image-source: a fork's own release registry/owner
	expectDigests                  []string // --expect-digest KIND=sha256:...: the digest a release tag must resolve to
	replaceImages                  []string // --replace-image KIND: kinds (history) whose tag in your registry may be replaced, each an ordinary covered step (askCovered: D12's answer of 2026-10-20 covers it in both doors, and a person at a real terminal confirms it there, typing nothing); a base kind is refused there, since nothing is copied for it any more
	operators, admins              []string
	budget                         int64
	budgetCurrency, billingAccount string
	// currencyAnswered: the answers file, or the paused run, names the currency itself, so it is
	// refused where it is wrong, as the flag is, and never replaced.
	currencyAnswered                bool
	alertEmail                      string
	noLogIsolation                  bool
	registryCleanup                 string
	planOnly, printVars, configOnly bool
	// checkOnly is --check, the update door's read-only mode (D948, U4 of
	// docs/plugin-user-scope/implementation-plan.md): it prints what each
	// step of the converge would do from the checkout's own files, writes
	// nothing, and exits 1 when anything is stale (runUpdateCheck,
	// update_check.go). It is the update door's alone — setup refuses it by
	// name (setupDoor.foreign) — and it was the half of the retired
	// `fugaro upgrade` that was not a converge at all.
	checkOnly bool

	// repoHint is the repository this run's working directory is a checkout of
	// ("" when it is not one, or when the door never looked): the hint the
	// human output orders a stage's per-repository lines by, and nothing else
	// (spec §Output, hintFirst). It is read once, where the run's selection
	// already read this checkout, and no stage reads a working directory for
	// it (R10).
	repoHint string

	// planning is whether this run plans an installation, which is what makes a
	// --region that is not the installation's own a refusal (LP8, D3088 as
	// amended). Only the runs that plan set it: repoEngine, which is
	// `fugaro update` and the converge's repository stage both. The
	// loaders are shared with commands that read a checkout's config without
	// planning anything — `update --check` (through resolveCloudRepo) and
	// `image refresh` — and those keep --region as the per-invocation override
	// it is.
	planning bool

	// layerMerge is apply's --ours and --theirs: how the layer stage settles a
	// key another publisher changed too.
	layerMerge configmerge.Resolution

	publishConfig       bool // --publish-config: publish the shared config to the runs bucket and stop
	forget, yes, asJSON bool
	nonInteractive      bool
	// ask is --ask (the owner's rule of 2026-11-04): the symmetric half of
	// --yes, and fugaro update's flag alone (setup refuses it by name). In a
	// managed project it puts back the confirmations the gate would have
	// stood in for; where the marks did not answer "managed" it is a no-op
	// that says so; and where nobody can answer a prompt it refuses the run
	// (managed_ask.go, initflow.AskDecision).
	ask                                 bool
	wait                                bool
	provisionBatch                      bool   // --provision-batch: provision the Batch backend's installation-level root (owner-run, typed confirmation)
	coordinator                         bool   // --coordinator: opt the installation in to the coordinator's aggregation job (owner-run, at a terminal, and no flag stands in for one)
	onboardRepo                         string // --onboard-repo owner/name: the explicit opt-in to onboard the checkout's repository
	operatorsChanged, adminsChanged     bool
	alertEmailChanged, baseImageChanged bool

	// --bake-repos answers the wizard's bake question without a terminal (IS7
	// of docs/image-setup-skill/implementation-plan.md; D1901): whether a
	// repository the build can read is baked into the image its job runs. The
	// switch is the project's, so the answer is written into the local config
	// (writeConfig) and published from it by the same run. bakeReposChanged is
	// the flag's own "it was passed", and it has to be separate: an absent key
	// and a written true are one statement to every reader (localcfg's
	// BakeRepos) and two different runs to the question, which is asked only
	// where nobody has answered it.
	bakeRepos        bool
	bakeReposChanged bool

	// --firebase-project names a separate Firebase project to build the budget
	// backend in; empty means the installation's own GCP project, which is the
	// default (firebaseProject, D7). --budget-mode seeds the mode and
	// --budget-admin adds admins to the owners and editors.
	firebase            string
	budgetMode          string
	budgetAdmins        []string
	budgetAdminsChanged bool

	// --create-project creates the GCP project --gcp-project names (and adds
	// Firebase to it), behind its own typed confirmation; --link-billing
	// links that billing account to it, behind a second one. --yes covers
	// neither (internal/initflow, init_project.go).
	createProject                    bool
	displayName, parent, linkBilling string

	// name is the project's name, for a project config fugaro setup
	// creates; with one, it must be that config's name.
	name string

	// --rigor answers the wizard's rigor question without a terminal (task W
	// of docs/rigor-command/implementation-plan.md; D900): the project's
	// default mode, as `defaults.rigor.default` of the project layer. It is
	// the flag of a FIRST RUN of `fugaro setup` and of nothing else: a run
	// with a project config refuses it by name, because the one command that
	// changes a project's default is `fugaro rigor set` (setupRigorRefusal,
	// setup.go). The answer is recorded here and written by the Layer stage,
	// which is the one stage that edits the one local layer file — the
	// question phase applies nothing.
	rigor string

	// --location is the wizard's place question answered without a terminal
	// (LP4 of docs/location-preference; R2, D3081): us or eu, and nothing
	// else, because a region typed in full is --region's own answer to the
	// same question (D3080). It is not stored anywhere: settleLocation
	// (init_inputs.go) turns it into the region this run carries, which is the
	// one setting an installation keeps, and refuses one that disagrees with
	// --region.
	location string

	// answersFile is --answers-file: the wizard's questions answered as
	// one document, whose members fill the fields above and nothing else
	// (setup_answers.go, D2904 of docs/console-improvements). "-" reads it from
	// stdin, which is what a surface with no file of its own passes.
	answersFile string

	// events is --events: write the run to stdout as the newline-delimited
	// event feed of setup_events.go in place of the one --json document, so a
	// surface driving the CLI draws each stage as it settles. It is the other
	// half of the same task's contract (ST2, D2904) and it needs --json,
	// because stdout is where the document goes: the feed takes its place and
	// the run's own progress stays on stderr, where --json already puts it.
	events bool

	// --repo: converge the repository of a checkout. The flag is hidden and
	// deprecated since UO4a (D3461) -- plain `fugaro update` covers every
	// repository of the project -- and still works.
	repo bool
	// noBuild keeps the first image builds off. It is no flag any more (UO4a):
	// only the project's own enrolment sets it, which must not offer a build
	// for a repository the user is not looking at
	// (project_enroll_converge.go).
	noBuild     bool
	githubAppID string
	checkApp    bool // --check-github-app

	// door is the front door this run is: "setup" or "update". It is set by
	// the constructor that built the command (setup.go, update.go) and read
	// by loopProgram, so that every line the converge loop prints names the
	// command the user is actually running rather than one that no longer
	// exists, and by updateNobodyAt, askBanner's arm and gateStep's fallback:
	// only update applies with no terminal. Never confirmNow or canType.
	door string
	// machineOnly is set when a non-admin's update left the project alone.
	machineOnly bool
	// onSession is who a signed-in update acts as where gcloud's login does not
	// answer (updateOnSession): that run updates this machine alone.
	onSession *callerRoleAnswer

	// resolvedPrinted is what this run has already said about its own issues,
	// by the pair that names one project's issue (F8): the ones whose fixed
	// line the resolved-issues step printed from this machine's own file
	// (update_resolved.go). The retry offer below the step says the same
	// sentence about the same issue, and one run says it once — the two
	// memories that would otherwise say so are both writes, and neither is
	// made in a coding agent's session (F16d). It is the run's own, so it is
	// read by the offer and reset by nothing: a door's options live for one
	// run.
	resolvedPrinted map[resolvedKey]bool
}

// convergeDoor is one of the two front doors of the converge (setup.go,
// update.go): everything about a door that is not the converge itself. The
// engine, the flags and the run are shared — the doors differ in what they
// say, what they are called and what they may create.
type convergeDoor struct {
	name string // the command's name, as a user types it: setup or update
	use  string // cobra's Use, without the program
	// short and long are the door's own help. The retired command's Long was
	// one text; W1.2 splits it, because a command that creates and a command
	// that re-converges cannot share one description.
	short, long string
	// foreign are the flags this door declares but does not take: the other
	// door's. They are declared (so the flag set is one flag set and a
	// converge is driven the same way from either door), hidden (so the help
	// does not offer what the door refuses) and refused by name when a run
	// actually passes one.
	foreign []foreignFlag
}

// takes is whether this door takes the named flag: the foreign list, for the
// help a door has to word for itself. A usage string that says what a flag
// does may not name one the door refuses — setup's --non-interactive told the
// reader what --forget does on the door that rejects --forget by name
// (TestNoDoorsHelpOffersAFlagItRefuses).
func (d convergeDoor) takes(name string) bool {
	for _, ff := range d.foreign {
		if ff.name == name {
			return false
		}
	}
	return true
}

// passedForeign is the first foreign flag the run actually passed, if any: the
// one decision that comes before anything is read, prompted for or applied.
func (d convergeDoor) passedForeign(cmd *cobra.Command) (foreignFlag, bool) {
	for _, ff := range d.foreign {
		if cmd.Flags().Changed(ff.name) {
			return ff, true
		}
	}
	return foreignFlag{}, false
}

// foreignFlag is a flag one door declares and the other takes, with the door
// that owns it and why. The refusal it drives is a sentence that names both —
// `fugaro update does not take --create-project: that is fugaro setup's (...)`
// — because cobra's own answer to a flag a command does not have is "unknown
// flag", which leaves the user to guess which of the two commands to run.
type foreignFlag struct {
	name  string
	owner string // the door that takes it, as the refusal names it
	hint  string // why it is that door's
}

// loopProgram is the command every line the converge loop prints names
// (initflow's Options.Program, task W1.1): the front door this run is. The
// loop is behind both doors and cannot know which one is running (O2), so the
// door's name is passed in here — and a fix that reads "rerun fugaro" is one
// nobody can act on, which is why it is set and not left empty.
//
// The doors are the only constructors that set the name. A hand-built
// initOptions — a test's — has no door, and then the loop prints its own bare
// default rather than a command that does not exist.
func (o *initOptions) loopProgram() string {
	if o.door == "" {
		return ""
	}
	return "fugaro " + o.door
}

// doorName is the verb the engine's own lines name — a left-for-you command
// line a stage builds, the refusal a step prints — where loopProgram names it
// for the loop's lines. The reason is the same one: setup and update run this
// one engine, and a line that named one door to a user of the other is the
// failure loop_program_test.go exists for. The verb used to be `init`, which
// is a tombstone now; no line of this package says it any more (task W2.1).
//
// A run with no door is a hand-built initOptions — a test's, never a user's,
// because the two constructors are the only things that set it (newSetupCmdWith
// and newUpdateCmdWith). Such a run is named `setup`, the door every run of
// this engine began as, rather than a command nobody can type.
func (o *initOptions) doorName() string {
	if o.door == "" {
		return "setup"
	}
	return o.door
}

// runsUpdatePreamble is whether this door plans from the document `update`
// plans from: the enrolment applies the installation too, and an apply from a
// config without the default profiles deletes their jobs at the next update.
func (o *initOptions) runsUpdatePreamble() bool {
	return o.doorName() == updateDoor.name || o.doorName() == reposAddDoorName
}

// doorProgram is doorName with the program in front, for the sentences that
// spell a whole command line.
func (o *initOptions) doorProgram() string { return "fugaro " + o.doorName() }

// enrolling is whether this run may enrol a repository the local config does
// not list by asking for it: with the typed owner/name, or with --onboard-repo.
// `setup` may, in both of its modes — it owns that question (D5) — and `update`
// may only in its --repo mode, where the user named the checkout to converge.
// `update`'s converge never asks: no typed owner/name, no --onboard-repo, and a
// checkout whose repository the config does not list is left with the line that
// names `fugaro setup`. That is its asking, not its covering — `--yes` covers
// onboarding an unlisted repository in either door's converge (D12's answer of
// 2026-10-20, authState/onboardCovered), so this is what a run that gave no such
// confirmation falls back on (W5.1).
//
// `fugaro apply` is the third door that does not ask either: it runs the steps
// a change already saved and its input is nobody's, so an owed redeploy of an
// unlisted repository is left for the user with the `fugaro setup` line exactly
// as `update` leaves it. The row's other half — the answer — is where those two
// doors part, and that is enrolsByAnswer's.
func (o *initOptions) enrolling() bool {
	switch o.door {
	case updateDoor.name, applyName:
		return o.repo
	}
	return true
}

// enrolsByAnswer is whether the run's own answer may cover onboarding an
// unlisted repository in this door (authState/onboardCovered). The two front
// doors may: D12's answer of 2026-10-20 covers the row in both of them and in
// both of their modes, and a run of either that carries the answer is one a
// command opened on the person's own — `update` has no flag that sets one
// (T11), so in practice it is setup's and an internal converge's.
//
// `fugaro apply` may not, and that is the whole of the difference: the answer
// it carries is its own rather than anybody's, and a pipe, a script, `--json`
// and the console all reach that door (D1572). The step is one that creates
// cloud resources and writes the checkout, so what a context can make happen by
// running a command is not this; the repository is left for the user with the
// line naming `fugaro setup` (enrolLeft) — the door that owns the question
// (D5), and the one place a person is asked.
func (o *initOptions) enrolsByAnswer() bool { return o.door != applyName }

// initCreation is what a run of setup --create-project did, as the run itself
// knows it (not inferred from the cloud afterwards): the project it created,
// whether the project was already there when it was read, and how much of the
// mark it wrote.
//
// The mark is TWO writes (Task 3.0) and both are kept apart here, because the
// half state is real and its recovery differs: Fact is the creation fact in
// the runs bucket, written with managed.WriteMarker's create-only
// precondition, so a fact someone else put there first is never this run's;
// Marked is both halves — Fact and the fugaro_managed label on the project —
// which is what the read requires and so the only thing that makes the
// project managed. A run that wrote Fact and not the label (the label needs
// resourcemanager.projects.update, which the credentials init runs on may
// lack) has created a project the read answers "not managed" for, and the
// owner-run label write is its way back.
type initCreation struct {
	Created string
	Existed bool
	Fact    bool // the creation fact is in the runs bucket: this run wrote it
	Marked  bool // and the project carries the label: both halves, so managed
}

// newInitCmdWith is the shared converge-command constructor: the command both
// front doors are built by (newSetupCmdWith, newUpdateCmdWith), over options
// the caller holds. fugaro restore's child sets strictCreate and created on
// them before the flags are parsed into the same value, and runs the setup
// door.

// retiredFirebaseFlag is the flag --firebase-project replaced (D7), written
// once: the SetFlagErrorFunc below refuses that spelling by name, and the test
// that pins the rename (init_firebase_test.go's TestOldFirebaseFlagIsGone)
// reads it from here. A retired name that a sentence and a scan each spell out
// separately is two names that drift.
const retiredFirebaseFlag = "firebase"

// retiredCredentialsFlag is the flag DON1 removed: `fugaro update` deploys the
// credentials service on every installation now, so there is no opt-in left
// for a flag to be (docs/credentials-service/default-on.md, the owner's ruling
// of 2026-11-05). It is REMOVED rather than aliased, and the SetFlagErrorFunc
// below is what says so by name instead of letting pflag's bare "unknown flag"
// leave a user who read an older document guessing whether they mistyped it.
// Written once, like retiredFirebaseFlag: the test that pins the removal reads
// it from here.
const retiredCredentialsFlag = "provision-credentials"

// retiredManagedFlag is the flag R3 removed (D2214): every creating run records
// its budget, so there is nothing left for an opt-in to say, and `--managed`
// joins --firebase and --provision-credentials as a name the SetFlagErrorFunc
// below refuses with a sentence rather than pflag's bare "unknown flag".
// Written once, and read by the tests that pin the removal and by the scan that
// keeps the retired name out of the help.
const retiredManagedFlag = "managed"

// The three flags UO4a removes (D3420, D3421): the escape hatches of the
// per-repository update. A plain `fugaro update` moves every repository's jobs
// to the shared ones, converges its records and retires the roots those replace
// (UO2), so --no-build and --allow-job-delete have nothing left to switch and
// --retire nothing left to ask for. They join the retired names above: each is
// REMOVED rather than aliased, and the SetFlagErrorFunc below answers its own
// spelling with a sentence naming what does the job now instead of letting
// pflag's bare "unknown flag" leave a reader guessing whether they mistyped it.
// Written once each, and read by the test that pins the removal.
const (
	retiredNoBuildFlag        = "no-build"
	retiredAllowJobDeleteFlag = "allow-job-delete"
	retiredRetireFlag         = "retire"
)

// repoFlagNote is the one line `--repo` prints (UO4a, D3461): the flag is
// hidden and deprecated, still works, and the reader is told which command
// covers the whole project rather than one checkout of it. It is the door's
// stderr, not its stdout: --print-vars' variables and --json's document own
// stdout, and a note about a flag is not either of them.
const repoFlagNote = "--repo is deprecated: plain `fugaro update` covers every repository of the project, their records and the retirement of their old roots"

// budgetFlagHelp is --budget's help, and on `fugaro update` it carries the two
// things that door does with the budget besides recording it: an installation
// the managed read answers is not managed is refused, with the one command that
// flags a project (TN1, update_selfflag.go), and on a managed installation the
// amount replaces the one the creation fact records, printed on both sides of
// the write, with --budget-currency defaulting to the currency that fact
// records where nobody named one (D2215, R6). The flag that changes what a
// project records says so, before the run, rather than only in the run's own
// output.
//
// It is a function of the door for the reason the sentences beside it are: the
// help of a flag on the door the reader is running must be true of that door —
// on `fugaro setup` the trio is only the budget the installation records,
// because setup flags nothing it did not create.
func budgetFlagHelp(d convergeDoor) string {
	help := "a monthly budget on the project, in whole units of --budget-currency"
	if d.name != updateDoor.name {
		return help
	}
	return help + ". On an installation that is already there, the amount replaces the one the creation fact records — the run prints the figure it recorded and the one it records afterwards, and --budget-currency defaults to the currency that fact records. An installation that is not managed is refused: `fugaro managed flag`, run by its owner at their own terminal, is the command that flags it"
}

// adminFlagPeople is who --admin may add to an installation that is there.
func adminFlagPeople(d convergeDoor) string {
	if d.name != updateDoor.name {
		return "; on an existing installation a new admin must be a person, user:<email>"
	}
	return "; a new admin must be a person, user:<email>"
}

func newInitCmdWith(o *initOptions, d convergeDoor) *cobra.Command {
	o.door = d.name
	cmd := &cobra.Command{
		Use:   d.use,
		Short: d.short,
		Long:  d.long,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			defer config.ReadOldNames()()
			f := cmd.Flags()
			o.operatorsChanged, o.adminsChanged = f.Changed("operator"), f.Changed("admin")
			o.alertEmailChanged, o.baseImageChanged = f.Changed("alert-email"), f.Changed("base-image")
			o.budgetAdminsChanged = f.Changed("budget-admin")
			o.bakeReposChanged = f.Changed("bake-repos")
			r := newInitRun(cmd, o)
			// A flag that belongs to the other door: refused here, by name,
			// before anything is read, prompted for or applied, so a script
			// that re-converges with a creating flag gets a sentence naming the
			// door that takes it and not a converge that half-happened.
			//
			// It is the first decision the run makes, and it is made on the run
			// rather than before the run exists: building the run reads
			// nothing, and a refusal is an outcome like any other — the check
			// below prints the one --json object for it, as it does for every
			// other refusal that stops a run before a stage
			// (TestInitJSONOnARefusalBeforeAnyStage). Deciding it before the
			// run existed left --json printing nothing at all for this one
			// path, so a machine consumer got a document or an empty stdout
			// depending on which refusal fired.
			ff, foreign := d.passedForeign(cmd)
			var err error
			switch {
			case foreign:
				err = userErr("fugaro %s does not take --%s: that is %s's (%s)", d.name, ff.name, ff.owner, ff.hint)
			case o.events && !o.asJSON:
				// The feed and the document are the same answer on the same
				// writer, so --events without --json is refused rather than
				// guessed at: the run that asked for lines is told which flag
				// makes them an answer instead of a mixture with the account
				// --json keeps on stderr (setup_events.go).
				err = userErr("--events writes the run to stdout as newline-delimited events, and stdout is where the run's own account goes without --json: pass --json with it (fugaro %s --json --events)", d.name)
			case o.checkOnly:
				// --check is the one mode of this door that is not a
				// converge: it reads the checkout's own files, writes
				// nothing and prints each step's verdict (update_check.go).
				// It is decided here, before --repo, because the checkout is
				// this mode's argument rather than the run's: `fugaro update
				// --check PATH`, and a converge flag passed beside it is
				// refused by name (refuseConvergeFlags) rather than ignored.
				err = runUpdateCheck(cmd, o, args)
			case o.repo:
				// The door's own fence (T4, D3266, R8), on both of the arms
				// that write: an installation a newer fugaro updated refuses
				// an older binary here, before its first write, whatever mode
				// it was asked for. --check above and --print-vars (inside the
				// two arms' own runs) make no cloud call and are not fenced.
				//
				// The installation is the checkout at PATH, which is the one
				// runInitRepo acts on and not the working directory's.
				fmt.Fprintln(cmd.ErrOrStderr(), repoFlagNote)
				if err = refuseUpdateBelowTheStamp(cmd, o, stampDoor{dir: repoDir(args)}); err == nil {
					err = runInitRepo(r, args)
				}
			case len(args) > 0:
				err = userErr("a checkout path is for --repo; fugaro %s takes no argument", d.name)
			default:
				// The converge and `setup` act on the working directory's
				// checkout and select a project config the way loadInitConfig
				// does: the door is starting one if there is none, and --name
				// chooses among several.
				if err = refuseUpdateBelowTheStamp(cmd, o, stampDoor{creating: true, name: o.name}); err == nil {
					var done bool
					if d.name == updateDoor.name {
						done, err = runUpdateMachineOnly(r)
					}
					if !done {
						err = runInit(r)
					}
				}
			}
			if r.events != nil {
				// The run asked for lines instead of the document
				// (setup_events.go): the stage each step reached, the stage
				// each one settled and the steps left for the user have gone
				// out as they happened, and what is left to say is how the run
				// ended — `done` with the exit code the process exits with, or
				// `error` for the stage it stopped at. It is written here,
				// where the command's own outcome is decided and nowhere else,
				// so the feed cannot come to say something the process does
				// not do.
				r.events.finish(&r.res, err)
			} else if err != nil && o.asJSON && !r.printed {
				// A refusal before any stage ran: --json still prints one
				// object, with the reason (the exit code is the error's).
				r.res.Error = err.Error()
				_ = r.printResult()
			}
			// The staleness line waits for the run that clears it (fugaro
			// update, skillwarn.go): said here, after the pin and the plugin
			// have moved, it reports only what is still stale, and a door that
			// is itself the remedy never sends the reader to itself over work
			// it is about to do. Every other door prints it before it runs,
			// which this call leaves alone.
			// A --check run reports the plugin's own state as its first
			// step, so the closing staleness line would say the same thing a
			// second time: it is the converge's last line and stays there.
			if !o.checkOnly {
				warnStaleSkillsAfter(cmd)
			}
			return err
		},
	}
	// --firebase is gone, not aliased (D2's reasoning applies to a flag too,
	// D7): a script that still passes it gets a sentence naming the flag that
	// replaced it instead of pflag's bare "unknown flag: --firebase", which
	// says what changed but not what to type. Only that one spelling is
	// answered — the comparison is on pflag's whole message, so --firebase-db
	// and every other unknown flag keep cobra's own error, as the comment
	// above says.
	//
	// This refusal prints no --json object, and that is the one place it
	// differs from the refusals the run makes (the door's foreign flag, check,
	// the missing inputs above): it is raised by pflag while the flags are
	// parsed, before there is a run to answer with, so it is an unknown-flag
	// error like any other in that respect — `fugaro setup --json
	// --no-such-flag` prints the same bare sentence. Its exit code is the
	// user's (ExitUserError), which is the half a script can act on, and
	// TestOldFirebaseFlagIsGone holds the two spellings to the same shape so
	// neither drifts into a document the other does not print.
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		if err.Error() == "unknown flag: --"+retiredFirebaseFlag {
			return userErr("--%s is --firebase-project now: pass --firebase-project <gcp-project-id> to build the budget backend in the installation's own GCP project, the only project Fugaro uses for it (fugaro %s --help)", retiredFirebaseFlag, c.Name())
		}
		if err.Error() == "unknown flag: --"+retiredCredentialsFlag {
			return userErr("--%s is gone: fugaro update deploys the credentials service on every installation now, so there is no opt-in for the flag to be, and passing it does nothing a plain fugaro update does not do (fugaro update --help)", retiredCredentialsFlag)
		}
		// The three flags UO4a removed answer with one shape (D3421): each is
		// gone because the update covers every repository whole, and what it
		// used to switch is what a plain `fugaro update` does now.
		if err.Error() == "unknown flag: --"+retiredNoBuildFlag {
			return userErr("--%s is gone: fugaro update converges every repository's records, and no per-repository build is left to skip (fugaro update --help)", retiredNoBuildFlag)
		}
		if err.Error() == "unknown flag: --"+retiredAllowJobDeleteFlag {
			return userErr("--%s is gone: the update's own retirement deletes the jobs the configuration dropped, and lowers no protection (fugaro update --help)", retiredAllowJobDeleteFlag)
		}
		if err.Error() == "unknown flag: --"+retiredRetireFlag {
			return userErr("--%s is gone: fugaro update retires the roots a shared job shape replaced, at your own terminal's confirmations (fugaro update --help)", retiredRetireFlag)
		}
		if err.Error() == "unknown flag: --"+retiredManagedFlag {
			// One sentence for both doors (R3): the flag was fugaro setup's,
			// so where the reason sends the reader is that door whichever one
			// they typed, and neither door can say more than "gone".
			return userErr("--%s is gone: every project fugaro setup creates records its budget, so there is nothing left for the flag to do (fugaro setup --help)", retiredManagedFlag)
		}
		return err
	})
	addCloudFlags(cmd, &o.cloud)
	f := cmd.Flags()
	f.StringVar(&o.name, "name", "", "the project's name: for a project config "+d.name+" creates, and what names an installation that has no name yet (with a config, it must be its name; an installation's name never changes; with several project configs it names the one to create or use; on a machine with no config for an installation that exists, it defaults to the installation's)")
	// The rigor question (task W of docs/rigor-command/implementation-plan.md;
	// D900). It names no door: the question is a first run's, and what says so
	// is the run's own state (a project config, or not) rather than the verb
	// the reader typed. `fugaro run --mode hotfix` is named here because it is
	// the one door hotfix has, and it is not a layer's to set (D834).
	// The place question (LP4 of docs/location-preference; R2, D3080, D3081,
	// D3086). It names no door: what says the question is a first run's is the
	// run's own state (a project config, or not).
	f.StringVar(&o.location, "location", "", "answer the wizard's place question without a terminal: where the installation lives, us or eu. US is the suggestion and its region is us-east5; EU's is europe-west1. The region is what the installation stores and the place is read back from it (D3080), so --region answers this same question precisely — a region typed in full, such as europe-west4 — and the two given together must agree: a run whose --location and --region name different places is refused at once, naming both. Like every question of the first run, a run that cannot ask and was given neither is refused with both flags. It is a first run's flag: a run that creates no installation — an update, a forget, a run that selects a project config, --config-only, --print-vars and --publish-config — refuses it by name, and the region itself (--region <region>) is what such a run names")
	f.StringVar(&o.rigor, "rigor", "", "answer the wizard's rigor question without a terminal: the project's default rigor mode, written as defaults.rigor.default of the project layer this run writes and publishes. One of poc, startup, pro or critical; Without it, a run that cannot ask takes startup, the suggestion Enter takes at the question. hotfix is not a mode a layer sets: it is an operator's own per-run mode, `fugaro run --mode hotfix`. It is a first run's flag: on a project that already has a config it is refused by name, and the one command that changes a project's default is fugaro rigor set")
	// --answers-file answers every question the wizard asks from one document
	// (setup_answers.go, D2904 of docs/console-improvements): the surface that
	// drives the CLI — the console's first-run wizard — has no terminal, and
	// this is where its answers travel. The help names the members because the
	// file is the reader's whole contract, and it says what the file is not: an
	// answer is not a confirmation.
	f.StringVar(&o.answersFile, "answers-file", "", "answer the wizard's questions from one JSON document: "+strings.Join(setupAnswerKeys(), ", ")+" — the questions a first run asks (--gcp-project, --location or its precise form --region, --name, --rigor, --budget with --budget-currency, and --bake-repos), with the document's version. PATH is a file, or - for stdin (what the console passes: the document reaches the child on its stdin, so no file exists for another process to change between a check and the read). A flag given beside the file wins over it, and the run says which. The file answers questions and confirms nothing: the steps that are a person's — creating the GCP project, linking its billing, every secret value — have no member here and are still taken at a real terminal without --json, so a --json run with a whole answers file applies only what needs no confirmation")
	// --events writes the same account --json prints as a stream of lines
	// instead of one document (setup_events.go, D2904 of
	// docs/console-improvements). The help names every kind of line, because
	// the feed is the reader's whole contract, and it says what the flag is
	// not: an event is not a confirmation, and a step that needs one arrives
	// as left_for_you like every step a --json run cannot confirm.
	f.BoolVar(&o.events, "events", false, "write the run to stdout as newline-delimited events instead of the one --json document: one `step` line as the run reaches a stage, one `stage` line as a stage settles (its name, state, detail and the stage it waited for), one `left_for_you` line for each thing only you can do — with the one line to run — and one last line that ends the feed: `done` with the run's exit code, or `error` naming the stage the run stopped at. A run that ends with steps left for you ends `done` with exit code 1 — it did not fail, and the steps are the left_for_you lines above it — which is the hand-off a surface draws rather than an error. It needs --json: the feed takes the document's place on stdout, and the run's own progress stays on stderr where --json already puts it. Nothing here confirms a step: --json confirms none, so every step that needs a confirmation arrives as left_for_you for you to run in your own terminal window")
	f.StringVar(&o.schedulerRegion, "scheduler-region", "", "Cloud Scheduler region of the daily image checks (default: the region, or the nearest one Scheduler offers)")
	f.StringVar(&o.runsBucket, "runs-bucket", "", "the runs bucket (default: the project config's, else fugaro-runs-<gcp-project>)")
	f.StringVar(&o.stateBucket, "state-bucket", "", "the Terraform state bucket (default: the project config's, else fugaro-tfstate-<gcp-project>)")
	f.StringArrayVar(&o.baseImages, "base-image", nil, "a base image the image checks run and builds start from, recorded in the local config under its base kind (repeatable; KIND=IMAGE, or just IMAGE when its repository is named fugaro-<kind>; the kinds you don't name keep theirs)")
	f.StringSliceVar(&o.baseKinds, "base", nil, "copy the release's base image (the only kind: base) into the project's registry now, besides what the checkout's fugaro.yaml needs (comma-separated or repeated)")
	f.StringVar(&o.imageSource, "image-source", "", "the registry and owner the release images come from: a base kind is resolved and signature-verified there and pinned through the installation's remote repository, a history image is copied from it (default ghcr.io/dimipaun; a fork names its own, such as ghcr.io/acme)")
	f.StringArrayVar(&o.expectDigests, "expect-digest", nil, "pin the digest of a release image, KIND=sha256:<hex> (KIND is base or history; repeatable): the digest of the source tag's manifest (the index), obtained out of band such as from the release notes. A base kind is cross-checked against it: its digest is verified against the release's cosign signature either way, and the two must agree. For history it is the trust anchor: without it "+d.name+" trusts what the release tag in ghcr.io resolves to now, which is whoever can write that tag")
	f.StringArrayVar(&o.replaceImages, "replace-image", nil, "KIND (history; repeatable): let the converge replace that image's tag in your registry when it names an image the release source never published (a customised or hand-pushed history:latest needs it once; the image of an earlier release needs no flag, and is moved on its own). A base kind is refused: it is pinned by digest through the remote repository, so nothing of it is ever copied over. It names the intent only: replacing is an ordinary covered step, so a person at a real terminal confirms it by being there (a pipe, --json and a coding agent's session confirm nothing)")
	// The bake switch (IS7, D1901). Its usage is read on both doors, so it
	// names no door: what it says about where the question is asked is about
	// the run that creates the installation, which is the one whose answer is
	// a project's own.
	f.BoolVar(&o.bakeRepos, "bake-repos", false, "answer the bake question without a terminal: whether a repository the build can read is baked into the image its job runs (the default is yes, and an absent key means the same). --bake-repos says yes, --bake-repos=false says no, and either one writes the value into the local config this run writes, which the same run publishes. Passing neither asks the question where it can be asked — on a run that creates the installation, and nowhere else: a run with a project config keeps the answer the project's own (the published policy's) and is never asked, which is the rule for a managed project. Either way the answer takes effect in the images built from then on: the build is what bakes a repository in, so the images already built keep what they have until they are rebuilt")
	f.StringArrayVar(&o.operators, "operator", nil, "an IAM member who may start and watch runs (the operator role; repeatable: replaces the whole list, so name every operator; default: the current list, and for a new config you, the authenticated user)")
	f.StringArrayVar(&o.admins, "admin", nil, "an IAM member who may onboard repositories, apply Terraform and submit builds (the admin role; repeatable: replaces the whole list, so name every admin; default: the current list, and for a new config you, the authenticated user)"+adminFlagPeople(d))
	f.Int64Var(&o.budget, "budget", 0, budgetFlagHelp(d))
	f.StringVar(&o.budgetCurrency, "budget-currency", "", "the budget's currency, such as USD")
	f.StringVar(&o.billingAccount, "billing-account", "", "the billing account the budget is on")
	f.StringVar(&o.alertEmail, "alert-email", "", "where failed image checks and rebuilds are reported (default: the local config's)")
	f.BoolVar(&o.noLogIsolation, "no-log-isolation", false, "leave Fugaro job logs in _Default instead of their own log bucket")
	f.StringVar(&o.registryCleanup, "registry-cleanup", "", "Artifact Registry cleanup: dry-run (the default), on or off")
	f.StringVar(&o.firebase, "firebase-project", "", "turn the shared budget on: the value is the installation's own GCP project id (the default; the flag is only needed to turn the shared budget on), and any other id is refused. It is the flag that asks for the backend — a run without it builds none — and that backend is three applies: the database's rules and mark, the Firestore history database (the run creates it in the installation's own region where Firestore offers it, and otherwise in the place's default region, and its location is permanent: where the run creates the database it prints where, and that the location can never be changed, and creates it, asking nothing — nothing is typed, and --json, a pipe and a coding agent's session are no different; it is already there on a run that re-converges an installation that has it) and the config")
	f.StringVar(&o.budgetMode, "budget-mode", "", "with --firebase-project: observe or enforce: the jobs' budget mode in the project config, and the project-wide mode in the database (an absent one is seeded observe)")
	f.StringArrayVar(&o.budgetAdmins, "budget-admin", nil, "with --firebase-project: an IAM member who may change caps and kill switches besides the GCP project's owners and editors (repeatable: replaces the whole list, so name every budget admin; default: the local config's terraform.budget_admins)")
	f.BoolVar(&o.createProject, "create-project", false, "create the GCP project --gcp-project names and add Firebase to it, as you, at your own real terminal (never with --json; nothing is typed there, being at it is what confirms the step). A first run of "+d.name+" always creates its project, so the flag only says so explicitly. An ID that already exists is refused unless an earlier run of "+d.name+" made it Fugaro's (the resume), and one that holds nothing of Fugaro's is adopted instead: "+d.name+" uses it as if it had created it. Billing is not linked unless --link-billing is also given; without it "+d.name+" prints the one gcloud command that links it, unless the run asks the billing question (no --json and no coding agent's session) and has no terminal, where it is refused there at once instead, in the sentence naming --link-billing")
	f.StringVar(&o.displayName, "display-name", "", "on a first run, which creates the project: its display name (default: its ID)")
	f.StringVar(&o.parent, "parent", "", "on a first run, which creates the project: organizations/<number> or folders/<number> to create it under (default: no parent; an organization is never guessed)")
	f.StringVar(&o.linkBilling, "link-billing", "", "on a first run, which creates the project: link this billing account (an ID such as 0123AB-4567CD-89EF01) to the project, at your own real terminal, where being at it is what confirms the step. This may incur charges on that account, and no flag confirms it. It never changes a project's existing billing link")
	// --check is the update door's alone (D948): the read-only half of the
	// retired `fugaro upgrade`, and the mode the skills ask for, because it
	// promises no cloud call where a stage's own plan may make one. Its help
	// is worded for the door that reads it — setup declares it, hides it and
	// refuses it by name (setupDoor.foreign), the shape --forget has on that
	// door.
	f.BoolVar(&o.checkOnly, "check", false, "read-only: write nothing, run no claude command and read each repository through the credentials service, print what each step of "+d.name+" would do, and exit 1 when anything is stale. fugaro "+d.name+" --check takes no PATH, and the converge's own flags are refused rather than ignored, because this mode runs none of them. The rules and the policy steps are skipped with a note naming the command that answers them: the deployed rules generation and the published policy node live in the cloud, and reading either is the call this flag does not make")
	f.BoolVar(&o.planOnly, "plan-only", false, "stop after showing the plan (it creates nothing)")
	f.BoolVar(&o.printVars, "print-vars", false, "print the Terraform variables and exit, with no cloud calls and no Terraform (ungated: no discovery, and with --repo no readiness gates)")
	f.BoolVar(&o.configOnly, "config-only", false, "only write the local config, from the installation's outputs (else the flags)")
	f.BoolVar(&o.publishConfig, "publish-config", false, "publish the shared config to the runs bucket and stop ("+d.name+" does it after it writes the local config)")
	f.BoolVar(&o.forget, "forget", false, "roll back: turn log isolation and registry cleanup off, then remove every address from Terraform's state. An installation that holds the managed deployer's fence has no rollback and this is refused there: the state removal would leave the seven scoped roles and their seven conditioned bindings live in the project, accounted for by nothing, and taking the project out of managed mode does not remove them (docs/managed-projects/spec.md §10.2, \"Rolling back\")")
	f.BoolVar(&o.provisionBatch, "provision-batch", false, "after the installation's ordinary steps, provision the Batch compute backend into a state of its own (design docs/compute-backend/spec.md §8.1 task 6): the Compute and Batch APIs, the run accounts' IAM, the launcher's, reaper's and preload accounts and roles, a Cloud NAT and router, and a preloaded boot image rebuilt on a schedule. It is money (a billable build, a NAT's hours) and permanent, so it takes a person at a real terminal; nothing runs it by default, and an installation reaches the backend only after this has run and `doctor` passes its gate. It excludes --repo and the flags that only read or only stop (--forget, --print-vars, --config-only, --publish-config)")
	// The agent clause is about what leaves this machine, and about how far
	// such a session actually gets: the writes on this machine's own files are
	// the only ones an apply there may make, and the stage that has them is the
	// plugin's — the plugin installed in the user's own Claude Code at user
	// scope, with nothing written in the checkout since the settings merge was
	// deleted (U1 and U2 of docs/plugin-user-scope/implementation-plan.md). It
	// is LocalUnderAgent for exactly that reason, so a stale plugin is applied
	// in such a session rather than left for the user — the #1836 claim the
	// stage was moved for
	// (TestInitPluginStageMovesInAgentSessionAheadOfARepositoryStop). The
	// checkout stage is LocalUnderAgent too, and what that buys there is the
	// run's own account of its cloud half: the plan drops the image refresh,
	// whose writes are not this machine's, and the apply leaves it for the user
	// as a named step rather than one line naming the door and nothing of what
	// became of the images (checkoutStage.placeFor's repositoryStopped;
	// the repository stop it applies past is #1836's, initflow's RunsPastStop).
	// The help has to say that rather than promise a session a write it may not
	// get to.
	f.StringVar(&o.onboardRepo, "onboard-repo", "", "owner/name of the checkout's origin repository (compared case-insensitively, without .git): the one opt-in that needs no terminal to wire and onboard a repository the project does not list yet, on github.com or bitbucket.org with an origin git config does not rewrite (neither it nor this flag is honoured in a coding agent's session; any other origin takes the confirmation of a person at the terminal)")
	f.BoolVar(&o.coordinator, "coordinator", false, "with --firebase-project, opt the installation in to the coordinator's aggregation job (docs/coordinator, P5): the fugaro-coordinator service account, its roles/firebasedatabase.admin on the Firebase project (IAM cannot scope it to the coordinator's subtree; the job's own code does), roles/storage.objectViewer on the runs bucket, and — once the history image exists and the local config records a GitHub App ID — the Cloud Run job and a Scheduler job that runs it every 15 minutes. Nothing creates any of it by default. The opt-in is recorded in the local config (terraform.coordinator) once the apply has created the account, so later runs keep it. No flag covers it, it is confirmed at a real terminal, and a coding agent's session is refused. It excludes --repo and the flags that only read or only stop (--forget, --print-vars, --config-only, --publish-config)")
	f.BoolVar(&o.wait, "wait", false, "wait for another update of the project to finish (up to 30 minutes) instead of refusing at once")
	f.BoolVar(&o.ask, "ask", false, "ask for the confirmations a managed project's gate would have stood in for, one step at a time: without it a managed project takes no confirmation at all (the ruling of 2026-11-01), and this is the flag that puts them back for one run — the review's own question, and each step's own, the billable builds included. It never weakens the gate, which judges every document and refuses in its own sentence before any prompt, and it never stands in for a confirmation: the step's own question is asked, and a no is a no. In a project whose marks do not answer \"managed\" it changes nothing and says so, and where no prompt can be answered — a coding agent's session, --json, no terminal — it refuses the run rather than letting the gate's verdict stand in: a confirmation nobody can answer is never a silent proceed. `fugaro update --ask` turns on one thing more, on any project: it asks for each repository's missing secret values by name with a hidden prompt, where without the flag the stage prints the `fugaro secrets set` line for each and asks nothing — a coding agent's session and --json ask for none there either, and with no terminal it fails at once with that line rather than waiting for a value.")
	f.BoolVar(&o.asJSON, "json", false, "print the result as JSON on stdout (progress goes to stderr)")
	// --repo is hidden and deprecated (UO4a, D3461): plain `fugaro update`
	// covers every repository of the project -- their job moves, their records
	// and the retirement of the roots a shared job shape replaced -- so the
	// flag is left for the reader standing in the one checkout and says so in
	// one line when it is passed (repoFlagNote). It keeps its meaning: PATH's
	// repository's own records, and no project-level Terraform.
	f.BoolVar(&o.repo, "repo", false, "with PATH: converge the repository of the checkout at PATH (default: the current directory) instead of the installation")
	f.BoolVar(&o.checkApp, "check-github-app", false, "no effect on setup/update (refused in a coding agent's session): run `fugaro doctor --check-github-app`")
	f.StringVar(&o.githubAppID, "github-app-id", "", "the GitHub App's ID, for a GitHub repository (not a secret; recorded in the local config; "+d.name+" asks once at a terminal)")
	// The other door's flags are declared above and hidden here: a user
	// reading this door's help must not be offered a flag it refuses, and
	// --non-interactive's own list of what a run needs must not gain one.
	for _, ff := range d.foreign {
		_ = f.MarkHidden(ff.name)
	}
	// --repo is hidden too, and for the same reason the retired names above
	// are refused by name: the help must send a reader to the command that
	// covers the whole project rather than offer the one checkout's own
	// (UO4a, D3461).
	_ = f.MarkHidden("repo")
	return cmd
}

func (o *initOptions) registryCleanupSet() bool { return o.registryCleanup != "" }

// checkAppID validates --github-app-id where it is given, not only where it
// is used.
func (o *initOptions) checkAppID() error {
	if o.githubAppID != "" && !appIDRE.MatchString(o.githubAppID) {
		return userErr("--github-app-id %q is not a GitHub App ID (1 to 20 digits)", o.githubAppID)
	}
	return nil
}

// checkOnboardRepo validates --onboard-repo. It opts a repository the project
// does not list in to cloud changes, and a coding agent's session may pass it
// (D3425): what the opt-in writes is a step the managed gate judges like any
// other, and an unmanaged project's own refusal is that project's answer.
func (o *initOptions) checkOnboardRepo() error {
	if o.onboardRepo == "" {
		return nil
	}
	if _, err := task.CanonicalRepo(o.onboardRepo); err != nil {
		return userErr("--onboard-repo %q is not owner/name", o.onboardRepo)
	}
	return nil
}

// firebaseProject is the id of the Firebase project this run works in: the one
// --firebase-project names, and the run's own --gcp-project when the flag names
// a separate one — or, the identity case, the same id again (D7, C2: "one id
// for Google Cloud and Firebase by default", so --firebase-project is not a
// second value at all unless it says so). That is what makes
// checkCreateProject's pairing rule (a created project is its own Firebase
// project) the ordinary path rather than a special case.
//
// It is the *id*, not an ask. Whether the budget backend is in the run at all
// is the flag's own presence (init_stages.go's newFirebaseStage and
// newInstallation2Stage, init_review.go's firebaseVerified), which is why the
// default is not a way to request the backend without naming a project: the
// flag takes a value, and a run that wants the backend names the project it
// goes in — its own, or a separate one. An empty `--firebase-project=` is
// pflag's empty value, which reads as no flag at all, deliberately: a script
// whose variable is unset names no project, and three applies against the
// installation's own project (one of them a Firestore database whose location
// can never be changed) must not be what an empty string buys.
//
// Every site that resolves the id — the flag's validation here, the pairing
// rule, the Firebase engine and the commands it prints, the review screen —
// reads it from here, so the one default has one definition.
func (o *initOptions) firebaseProject() string {
	return cmp.Or(o.firebase, o.cloud.gcpProject)
}

// checkFirebaseProject refuses a Firebase project other than the
// installation's own GCP project. The budget backend goes in the project
// fugaro setup made Fugaro's for the installation — one it created, or one it
// adopted (the owner's ruling of 2026-11-22) — and nowhere else, so
// --firebase-project, which asks for the backend, names that project or is
// refused before anything is read.
func checkFirebaseProject(fp, gcpProject string) error {
	if fp == "" || gcpProject == "" || fp == gcpProject {
		return nil
	}
	return userErr("--firebase-project %s is not the installation's GCP project %s: Fugaro builds the budget backend only in the project fugaro setup created or adopted for the installation, and uses no Firebase project of its own; pass --firebase-project %s", fp, gcpProject, gcpProject)
}

// check refuses flag combinations that mean nothing.
//
// One feature was once refused here before any cloud call, and is not any
// more: --provision-batch until 0.9.5, when the compute module's reaper role
// stopped naming a permission Google does not have (batchProvisionShipped).
// The flag itself stays: it still selects what it always selected. The other,
// --managed until 0.10.0 (managedDeployerShipped), went with the flag (T2c,
// D2214), because every creating run records its budget now.
func (o *initOptions) check() error {
	if err := o.checkAppID(); err != nil {
		return err
	}
	if err := o.checkOnboardRepo(); err != nil {
		return err
	}
	if o.onboardRepo != "" {
		if o.forget || o.configOnly || o.printVars {
			return userErr("--onboard-repo opts the checkout's repository in to the converge; it excludes --forget, --config-only and --print-vars")
		}
	}
	if o.githubAppID != "" && (o.forget || o.configOnly || o.printVars) {
		return userErr("--github-app-id is for the repository stage of the converge (or --repo); it has no use with --forget, --config-only and --print-vars")
	}
	if o.location != "" && (o.forget || o.configOnly || o.printVars || o.publishConfig || o.door == updateDoor.name) {
		// The place is the first run's own question (setupCreates): these four
		// stop before the stages that write it and the update door creates
		// nothing at all, so the flag has no reader here — and left on the run's
		// options it is not inert, it becomes the place's default region
		// (settleLocation) and then meets the region-move guard in the region's
		// own words. Refused by name here, before anything is read, ahead of
		// --rigor below because the place is the question the wizard reaches
		// first (setupQuestions). A run that selects a project config is refused
		// by the same sentence where that is known (wizard_stage.go), because
		// whether it creates is not known until its config has been looked for.
		return setupLocationRefusal(o.location)
	}
	if o.rigor != "" && (o.forget || o.configOnly || o.printVars || o.publishConfig) {
		// These four stop before the converge's stages — forgetting, writing
		// this machine's config, printing the variables, publishing the shared
		// config — and the Layer stage, the flag's only reader, is one of
		// them: accepted, the mode would be dropped with exit 0, and the
		// user's explicit answer to the wizard's question would be lost with
		// no error. Refused by name here, as the two flags above are.
		return userErr("--rigor is the mode of the project a first run creates, written by that run's Layer stage; it has no use with --forget, --config-only, --print-vars and --publish-config")
	}
	if o.rigor != "" && o.door == updateDoor.name {
		// The question belongs to the run that creates the installation, and
		// this door never does (setupCreates): its Layer stage asks nothing and
		// writes nothing, so a value here has no reader at all. Left alone it
		// rides the run's options into that stage, which would splice it into
		// defaults.rigor.default and publish it — the hole the wizard's own
		// refusal does not cover, because the walk that settles the name from
		// the installation returns before the question, and the walk with
		// --name never enters that branch. Refused by name here, before
		// anything is read, and after the one-shot refusal above so the flag
		// that stops before the stages keeps the sentence that names it.
		return updateRigorRefusal(o.rigor)
	}
	n := 0
	for _, b := range []bool{o.planOnly, o.printVars, o.configOnly, o.forget, o.publishConfig} {
		if b {
			n++
		}
	}
	if n > 1 {
		return userErr("--plan-only, --print-vars, --config-only, --forget and --publish-config exclude one another")
	}
	if o.provisionBatch {
		// It is an apply of the installation's own root, confirmed by typing
		// the project's name, so a flag that only reads or only stops has no
		// room beside it: a run that named it and printed vars would look like
		// it had provisioned something.
		var set []string
		for _, f := range []struct {
			name string
			on   bool
		}{{"--repo", o.repo}, {"--forget", o.forget}, {"--print-vars", o.printVars},
			{"--config-only", o.configOnly}, {"--publish-config", o.publishConfig}} {
			if f.on {
				set = append(set, f.name)
			}
		}
		if len(set) > 0 {
			return userErr("--provision-batch provisions the installation's Batch compute backend, which is an apply: it excludes %s", strings.Join(set, ", "))
		}
	}
	if o.coordinator {
		if err := o.checkCoordinator(); err != nil {
			return err
		}
	}
	for _, v := range o.baseImages {
		if _, _, err := localcfg.ParseBaseImageFlag(v); err != nil {
			return userErr("%v", err)
		}
	}
	for _, k := range o.baseKinds {
		if !slices.Contains(config.Bases, k) {
			if slices.Contains(config.LegacyBaseKinds, k) {
				return userErr("--base %q is not a base kind (%s): %s was removed in 0.7.0 (%s)", k, strings.Join(config.Bases, ", "), k, config.MigrationDoc)
			}
			return userErr("--base %q is not a base kind (%s)", k, strings.Join(config.Bases, ", "))
		}
	}
	if _, err := parseExpectDigests(o.expectDigests); err != nil {
		return userErr("%v", err)
	}
	for _, k := range o.replaceImages {
		if k != "history" && !slices.Contains(config.Bases, k) {
			return userErr("--replace-image %q is not an image kind (history, %s)", k, strings.Join(config.Bases, ", "))
		}
	}
	if o.imageSource != "" {
		if err := mirror.ValidSourcePrefix(o.imageSource); err != nil {
			return userErr("--image-source: %v", err)
		}
	}
	// The account a creating run's budget alert is on is the one the run links
	// (takeLinkedBudgetAccount), where --create-project says this run creates.
	// A first run of fugaro setup creates without the flag, and its creation is
	// settled in the wizard's settleCreation, which takes the account there.
	if o.createProject {
		o.takeLinkedBudgetAccount()
	}
	// The creation's own flags are checked here only where --create-project
	// says this run creates: whether a run without it creates (a first run of
	// fugaro setup does) is known once its project config was looked for, and
	// the wizard's settleCreation checks them there, either way.
	if o.createProject {
		if err := o.checkCreateProject(); err != nil {
			return err
		}
	}
	if o.firebase == "" && (o.budgetMode != "" || o.budgetAdminsChanged) {
		// Door-relative: --firebase-project is both doors' flag
		// (init_firebase.go's prompts already name the reader's door), so a
		// setup user who passed --budget-mode is told to add it to the run
		// they are in.
		return userErr("--budget-mode and --budget-admin are for %s --firebase-project <gcp-project-id>", o.doorProgram())
	}
	// fp is the Firebase project the run works in: --firebase-project when it
	// is given, the run's own --gcp-project otherwise (firebaseProject, D7).
	if fp := o.firebaseProject(); o.firebase != "" {
		switch {
		case o.forget || o.configOnly:
			return userErr("--firebase-project builds the budget backend; it excludes --forget and --config-only")
		case !infra.ValidProjectID(fp):
			return userErr("--firebase-project %q is not a project ID (6 to 30 of a-z, 0-9 and '-', starting with a letter)", fp)
		case checkFirebaseProject(fp, o.cloud.gcpProject) != nil:
			return checkFirebaseProject(fp, o.cloud.gcpProject)
		case policy.Mode(o.budgetMode).Removed():
			// The old word is refused with the vocabulary's own text, not with a
			// list of the words that are left: a person who wrote it is told why
			// it is gone and what to write instead (AB3, C1, D3009).
			return userErr("--budget-mode: %s", policy.ModeOffRefusal)
		case o.budgetMode != "" && !slices.Contains([]string{policy.ModeObserve, policy.ModeEnforce}, o.budgetMode):
			return userErr("--budget-mode %q must be observe or enforce", o.budgetMode)
		}
	}
	// A budget is declared by --budget and --budget-currency together, and the
	// billing account with them wherever the run cannot take the carried one
	// (carriesBudget): an explicit --budget with no --billing-account takes the
	// account the installation's own state records (R7,
	// docs/managed-flag-ergonomics/reconciliation.md), which is what lets the
	// owner change the amount without knowing the account by heart. A run that
	// reads no cloud has nothing to take it from, so there the three are still
	// required together.
	//
	// The currency has the same answer on `fugaro update` (recordedCurrency, R6
	// of the same document, D2211): a run that converges an installation which
	// is already there takes it from the installation's own creation fact, and
	// from the default where that records none — settled at the head of the
	// engine, when the run has read the fact
	// (settleExplicitBudget, update_selfflag.go). Every other run reads no fact
	// before its own check, so for it the two are still one pair.
	if o.budget != 0 || o.budgetCurrency != "" || o.billingAccount != "" {
		if o.budget <= 0 || (o.budgetCurrency == "" && !o.recordedCurrency()) {
			return userErr("a budget needs --budget (more than 0) and --budget-currency together")
		}
		if o.billingAccount == "" && !o.carriesBudget() {
			return userErr("a budget needs --billing-account: this run reads no cloud, so it cannot take the account the installation's state records")
		}
	}
	return nil
}

// carriesBudget is whether this run reads the installation's own budget
// records, which is what an explicit --budget without --billing-account takes
// the account from (R7). Two modes do not, and for a reason each:
// --print-vars reads no cloud by design, so it has no state to read the
// account out of, and --forget is the rollback, which carries nothing forward
// at all.
func (o *initOptions) carriesBudget() bool { return !o.printVars && !o.forget }

// recordedCurrency is whether an explicit --budget without --budget-currency
// takes its currency from the installation's creation fact instead of being
// refused (R6, D2211): a run of the update door that converges an installation
// the door did not create, where that fact is read at the head of the engine
// whatever the run was given. Every other run reads no fact before its own
// check, so the amount and the currency stay one pair there — --config-only
// included, which rewrites the workdir's own document from the config without
// converging and would write an empty currency into the tfvars.
func (o *initOptions) recordedCurrency() bool {
	if o.door != updateDoor.name || o.configOnly || !o.carriesBudget() {
		return false
	}
	return !o.createProject
}

// budgetFigures is the amount and the currency a creating run's budget is
// created with and recorded by: what --budget and --budget-currency settled (or
// the wizard's question, or the answers file), and the defaults where nobody
// chose one (T2a of docs/managed-flag-ergonomics, D2211, D2212). An amount and
// its currency arrive together or not at all — the door's trio check is what
// says so — which is why there is one branch and not two. The readers are the
// installation's own budget block (installOptionsCarrying) and the creation
// fact (markCreated): a creating run has figures even where it creates no
// alert, so that a later run's carry can keep one alive (R5, R7).
func (o *initOptions) budgetFigures() (int64, string) {
	if o.budget > 0 {
		return o.budget, o.budgetCurrency
	}
	return managed.DefaultBudgetAmount, cmp.Or(o.budgetCurrency, managed.DefaultBudgetCurrency)
}

// takeLinkedBudgetAccount points a creating run's budget at the account it
// links (D2216 of docs/managed-flag-ergonomics): --billing-account where the
// caller gave one, --link-billing otherwise, so a caller names the account once
// instead of twice. It lands on the flag's own field only where the run also
// named the amount, because that is what the checks read: the door's trio check
// is the caller's flags and nothing else (R2, so a default never trips it), and
// checkCreateProject refuses an explicit amount with no account — a run that
// named no amount leaves the field empty, its figures being the defaults
// (budgetFigures) and the link where they are created (creationBudgetAccount).
//
// The callers are the two places a run's creation is settled, and there are two
// because a first run of fugaro setup creates without --create-project: the
// door, for a run that names the creation (check), and the wizard's
// settleCreation, for the creation it settles there. Both come before the
// checkCreateProject that refuses an amount with no account to put an alert on.
func (o *initOptions) takeLinkedBudgetAccount() {
	if o.budget > 0 && o.billingAccount == "" {
		o.billingAccount = o.linkBilling
	}
}

// creationBudgetAccount is the account a creating run's budget alert is on
// (D2216 of docs/managed-flag-ergonomics), which is the one the run links:
// --billing-account where it was given, --link-billing where it was not, and
// the wizard's own pick by way of the first of the two (billing_prompt,
// settleBudget). "" is a creating run that links none: it creates no alert —
// the module refuses a budget with no account — and the amount it has is
// recorded in the creation fact with the one command that adds the alert
// (markCreated, budgetFigures). The flag's own field first is not a
// preference between the two: a run that named both named the account its
// alert is on, and the link is what the run does to the project.
func (o *initOptions) creationBudgetAccount() string {
	if o.billingAccount != "" {
		return o.billingAccount
	}
	return o.linkBilling
}

// checkCoordinator refuses the --coordinator opt-in where it cannot be what
// the owner reads and confirms. Like --provision-batch, it is an apply of the
// installation's own root, never covered by --yes, and it excludes the flags
// that only read or only stop. It also needs --firebase-project, because the
// account's one database grant is the Firebase root's and the job is deployed
// by that run.
func (o *initOptions) checkCoordinator() error {
	if o.firebase == "" {
		return userErr("--coordinator needs --firebase-project: run fugaro update --firebase-project <id> --coordinator")
	}
	if o.yes {
		return userErr("--yes does not cover --coordinator, which holds the database's admin: drop it and run from a terminal")
	}
	var set []string
	for _, f := range []struct {
		name string
		on   bool
	}{{"--repo", o.repo}, {"--forget", o.forget}, {"--print-vars", o.printVars},
		{"--config-only", o.configOnly}, {"--publish-config", o.publishConfig}} {
		if f.on {
			set = append(set, f.name)
		}
	}
	if len(set) > 0 {
		return userErr("--coordinator turns the coordinator's aggregation job on, which is an apply: it excludes %s", strings.Join(set, ", "))
	}
	return nil
}

// refuseCoordinatorUnattended is the rest of --coordinator's gate, the part
// that reads the environment: a coding agent's session is admitted (D3425) —
// the opt-in is an apply of the installation's own root and the installation
// stage's own gate step is what judges it there — and a run with no terminal to
// confirm at is refused.
func (r *initRun) refuseCoordinatorUnattended() error {
	if agentMarker(os.Getenv, r.stdinTerminal()) == "" && (r.cmd == nil || !stdinIsTerminal(r.cmd.InOrStdin())) {
		return userErr("--coordinator is confirmed at a real terminal: run it from one")
	}
	return nil
}

// checkRepo refuses flag combinations that mean nothing for --repo.
func (o *initOptions) checkRepo() error {
	if o.coordinator {
		return userErr("--coordinator excludes --repo: run fugaro update --firebase-project <id> --coordinator without it")
	}
	if o.provisionBatch {
		// This run validates here and never reaches check(), so the pair has
		// to be refused here as well: --repo onboards a repository's own root
		// and --provision-batch applies the installation's compute root, which
		// is why the flag's help says it excludes --repo. Accepted, it would
		// onboard the repository and drop the provisioning the user named.
		return userErr("--provision-batch provisions the installation's Batch compute backend, which is an apply of the installation's own root: it excludes --repo (run fugaro setup --provision-batch for the installation, then fugaro update for the repository)")
	}
	if err := o.checkAppID(); err != nil {
		return err
	}
	if err := o.checkOnboardRepo(); err != nil {
		return err
	}
	n := 0
	for _, b := range []bool{o.planOnly, o.printVars, o.forget} {
		if b {
			n++
		}
	}
	if n > 1 {
		return userErr("--plan-only, --print-vars and --forget exclude one another")
	}
	if set := o.installationFlags(); len(set) > 0 {
		return userErr("%s set(s) up the installation, not a repository: run fugaro setup with it, then fugaro update", strings.Join(set, ", "))
	}
	return nil
}

// installationFlags are the flags set that only mean something for the
// installation, sorted.
func (o *initOptions) installationFlags() []string {
	var set []string
	for f, v := range o.installationFlagSet() {
		if v.set {
			set = append(set, f)
		}
	}
	slices.Sort(set)
	return set
}

// shapingFlags are the installation flags that decide what the installation IS
// or who may act on it, sorted: the set a run is refused the managed gate for
// (initRun.shapesTheInstallation), because what the gate would judge is a
// document that argument just wrote.
//
// The two sides of the table are docs/ground-rules/agent-flags.md, and the
// table is the exact list: an installation flag that is not in the shaping set
// is one a person's plan decides like any other flag's, and a coding agent's
// session may pass it (D3425 as amended; O3).
func (o *initOptions) shapingFlags() []string {
	var set []string
	for f, v := range o.installationFlagSet() {
		if v.set && v.shaping {
			set = append(set, f)
		}
	}
	slices.Sort(set)
	return set
}

// installationFlag is one flag that only means something for the installation:
// whether this run set it, and whether a run carrying it shapes the
// installation rather than converging it as it is. A flag of the first kind
// that is not of the second is refused to nobody — the --repo walk still names
// it (it would be dropped by that run), and the managed gate judges the run it
// is on like any other.
type installationFlag struct {
	set     bool
	shaping bool
}

// installationFlagSet is the table both readers above use: every flag of a
// converge that means something only for the installation, with the shaping
// ones marked. The reasons for the shaping side are in
// docs/ground-rules/agent-flags.md, one line per flag.
func (o *initOptions) installationFlagSet() map[string]installationFlag {
	flags := map[string]installationFlag{
		"--config-only":     {set: o.configOnly, shaping: true},
		"--publish-config":  {set: o.publishConfig},
		"--budget":          {set: o.budget != 0, shaping: true},
		"--budget-currency": {set: o.budgetCurrency != "", shaping: true},
		"--budget-mode":     {set: o.budgetMode != "", shaping: true},
		"--budget-admin":    {set: o.budgetAdminsChanged, shaping: true},
		"--alert-email":     {set: o.alertEmailChanged, shaping: true},
		"--billing-account": {set: o.billingAccount != "", shaping: true},
		"--link-billing":    {set: o.linkBilling != "", shaping: true},
		"--operator":        {set: o.operatorsChanged, shaping: true},
		"--admin":           {set: o.adminsChanged, shaping: true},
		// The image-source flags decide what code every job runs, and --base
		// names the image a first provisioning starts from (D3425, O3).
		"--base-image":    {set: o.baseImageChanged, shaping: true},
		"--base":          {set: len(o.baseKinds) > 0, shaping: true},
		"--image-source":  {set: o.imageSource != "", shaping: true},
		"--expect-digest": {set: len(o.expectDigests) > 0, shaping: true},
		"--replace-image": {set: len(o.replaceImages) > 0, shaping: true},
		// A bucket is data the installation keeps, and the project flags decide
		// which project it is.
		"--runs-bucket":      {set: o.runsBucket != "", shaping: true},
		"--create-project":   {set: o.createProject, shaping: true},
		"--display-name":     {set: o.displayName != "", shaping: true},
		"--parent":           {set: o.parent != "", shaping: true},
		"--firebase-project": {set: o.firebase != "", shaping: true},
		// The image-source list above is D3425's, whole: the flags that decide
		// what code every job runs. These name a setting of the installation —
		// its logs, the repositories baked into the runner image, its rigor mode,
		// its place — and the repository the config-only mode writes for.
		"--no-log-isolation": {set: o.noLogIsolation, shaping: true},
		"--bake-repos":       {set: o.bakeReposChanged, shaping: true},
		"--rigor":            {set: o.rigor != "", shaping: true},
		"--location":         {set: o.location != "", shaping: true},
		// Two flags a run converges under the gate (D3425, O3). --publish-config
		// writes the project layer and leaves the installation as it is, which is
		// the publish the gate judges elsewhere; --registry-cleanup and
		// --scheduler-region are the two installation-scoped settings the decision
		// lifts by name, and neither changes what the installation is.
		"--registry-cleanup": {set: o.registryCleanup != ""},
		"--scheduler-region": {set: o.schedulerRegion != ""},
	}
	return flags
}
